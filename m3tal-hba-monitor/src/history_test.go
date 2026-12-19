package main

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func historyTestFound(observedAt string) DiscoveryResult {
	return DiscoveryResult{
		Timestamp:  observedAt,
		Status:     discoveryOK,
		DurationMS: 12,
		Sources:    []SourceReport{{Name: "pci", State: stateOK}},
		Adapters: []Adapter{{
			PCIAddress: "0000:03:00.0",
			Family:     familySAS2308,
			Supported:  true,
			SASAddress: Field{Value: "0x56c92bf000048d31", State: stateOK},
			Hosts:      []string{"host0"},
		}},
		Devices: []BlockDevice{{
			KernelName:  "sdb",
			SCSIAddress: "0:0:0:0",
			HostName:    "host0",
			PCIAddress:  "0000:03:00.0",
			DeviceType:  Field{Value: "0", State: stateOK},
			DriveEvidence: DriveEvidence{
				Attachment: driveAttachmentHBA,
				Protocol:   driveProtocolSAS,
			},
			WWID:       Field{Value: "5000c500a1b2c3d4", State: stateOK},
			SASAddress: Field{Value: "0x5000c500a1b2c3d4", State: stateOK},
		}},
	}
}

func historyTestRecord(observedAt string) historyRecord {
	found := historyTestFound(observedAt)
	event := ControllerEvent{
		ID: "event:test", DedupeKey: "cursor-1", Type: eventTypeControllerReset,
		Severity: eventSeverityHigh, Source: eventSourceJournal, Message: "reset",
		ObservedAt: observedAt, Availability: AvailabilityOK,
	}
	observations := buildObservationSetWithHealthAndEvents(found, nil, []ControllerEvent{event})
	return historyRecord{
		ObservedAt:    observedAt,
		Found:         found,
		Observations:  observations,
		Events:        observations.Events,
		EventSource:   EventSourceReport{Source: eventSourceJournal, State: stateOK, Events: 1},
		Findings:      observations.Findings,
		Counters:      counterRecordsFromObservations(observations),
		RetentionDays: 30,
	}
}

func historyRowCount(t *testing.T, db *sql.DB, table string) int {
	t.Helper()
	var query string
	switch table {
	case "passes":
		query = `SELECT COUNT(*) FROM passes`
	case "events":
		query = `SELECT COUNT(*) FROM events`
	case "controllers":
		query = `SELECT COUNT(*) FROM controllers`
	case "storage_devices":
		query = `SELECT COUNT(*) FROM storage_devices`
	case "collection_health":
		query = `SELECT COUNT(*) FROM collection_health`
	case "counter_samples":
		query = `SELECT COUNT(*) FROM counter_samples`
	case "pcie_links":
		query = `SELECT COUNT(*) FROM pcie_links`
	case "sas_phys":
		query = `SELECT COUNT(*) FROM sas_phys`
	case "findings":
		query = `SELECT COUNT(*) FROM findings`
	case "alerts":
		query = `SELECT COUNT(*) FROM alerts`
	default:
		t.Fatalf("unexpected table %q", table)
	}
	var count int
	if err := db.QueryRow(query).Scan(&count); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return count
}

// forceHistoryDiskFull caps the SQLite database at its current size. SQLite
// enforces the cap in the production WAL mode as well as in rollback mode.
func forceHistoryDiskFull(t *testing.T, store *historyStore) {
	t.Helper()
	var pages int
	if err := store.db.QueryRow(`PRAGMA page_count`).Scan(&pages); err != nil {
		t.Fatalf("read page count: %v", err)
	}
	if _, err := store.db.Exec(fmt.Sprintf(`PRAGMA max_page_count = %d`, pages)); err != nil {
		t.Fatalf("set page cap: %v", err)
	}
}

// historyDiskFullRecord has enough events that the pass and its first child
// rows are inserted before the page cap stops the transaction at an event.
func historyDiskFullRecord(observedAt string) historyRecord {
	record := historyTestRecord(observedAt)
	for index := 0; index < 512; index++ {
		record.Events = append(record.Events, ControllerEvent{
			ID: fmt.Sprintf("event:full:%d", index), DedupeKey: fmt.Sprintf("cursor-full-%d", index),
			Type: eventTypeSCSITimeout, Severity: eventSeverityWarning, Source: eventSourceJournal,
			Message: strings.Repeat("x", 256), ObservedAt: observedAt, Availability: AvailabilityOK,
		})
	}
	record.Observations.Events = record.Events
	return record
}

func queueHistoryDiskFullWrite(t *testing.T, store *historyStore, observedAt string) HistoryStatus {
	t.Helper()
	if !store.Record(historyDiskFullRecord(observedAt)) {
		t.Fatal("full-disk record was not queued")
	}
	if !store.flush(historyFlushTimeout) {
		t.Fatal("full-disk write did not finish")
	}
	return store.Status()
}

func assertHistoryTablesEmpty(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, table := range []string{
		"passes", "events", "controllers", "pcie_links", "sas_phys",
		"storage_devices", "findings", "alerts", "collection_health", "counter_samples",
	} {
		if rows := historyRowCount(t, db, table); rows != 0 {
			t.Fatalf("%s has %d rows after a failed transaction", table, rows)
		}
	}
}

func TestHistoryStoreFullDiskErrorIsSurfaced(t *testing.T) {
	path := filepath.Join(t.TempDir(), historyFileName)
	store, err := openHistoryStore(path, 30)
	if err != nil {
		t.Fatalf("open history: %v", err)
	}
	defer store.Close()
	forceHistoryDiskFull(t, store)
	status := queueHistoryDiskFullWrite(t, store, "2026-12-09T12:00:00Z")
	if status.Available {
		t.Fatalf("full disk was reported as available: %#v", status)
	}
	if !strings.Contains(strings.ToLower(status.LastError), "full") {
		t.Fatalf("last error = %q, want a full-disk error", status.LastError)
	}
	// The event insert runs after the pass and its earlier child rows. A failure
	// there proves the transaction reached child writes before it rolled back.
	if !strings.Contains(status.LastError, "insert event") {
		t.Fatalf("last error = %q, want a failure after the pass insert", status.LastError)
	}
	if status.Writes != 0 || status.Dropped != 0 {
		t.Fatalf("failed write counters = %#v, want zero", status)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("full-disk error deleted the database: %v", err)
	}
	assertHistoryTablesEmpty(t, store.db)
}

func TestHistoryStoreRecoversAfterInterruptedWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), historyFileName)
	store, err := openHistoryStore(path, 30)
	if err != nil {
		t.Fatalf("open history: %v", err)
	}
	defer store.Close()
	forceHistoryDiskFull(t, store)
	failed := queueHistoryDiskFullWrite(t, store, "2026-12-09T12:00:00Z")
	if failed.Available || !strings.Contains(failed.LastError, "insert event") {
		t.Fatalf("interrupted write status = %#v", failed)
	}
	assertHistoryTablesEmpty(t, store.db)
	store.Close()

	reopened, err := openHistoryStore(path, 30)
	if err != nil {
		t.Fatalf("reopen history after interruption: %v", err)
	}
	defer reopened.Close()
	assertHistoryTablesEmpty(t, reopened.db)

	if !reopened.Record(historyTestRecord("2026-12-09T12:10:00Z")) {
		t.Fatal("recovery record was not queued")
	}
	if !reopened.flush(historyFlushTimeout) {
		t.Fatal("recovery write did not finish")
	}
	status := reopened.Status()
	if !status.Available || status.Writes != 1 {
		t.Fatalf("status after recovery = %#v, want one available write", status)
	}
	if historyRowCount(t, reopened.db, "passes") != 1 {
		t.Fatal("recovery write did not create exactly one pass")
	}
	if historyRowCount(t, reopened.db, "events") != 1 {
		t.Fatalf("recovery events = %d, want 1", historyRowCount(t, reopened.db, "events"))
	}
	if historyRowCount(t, reopened.db, "controllers") != 1 {
		t.Fatalf("recovery controllers = %d, want 1", historyRowCount(t, reopened.db, "controllers"))
	}
	var interruptedEvents int
	if err := reopened.db.QueryRow(`SELECT COUNT(*) FROM events WHERE event_id LIKE 'event:full:%'`).Scan(&interruptedEvents); err != nil {
		t.Fatalf("count interrupted events: %v", err)
	}
	if interruptedEvents != 0 {
		t.Fatalf("interrupted events = %d, want 0", interruptedEvents)
	}
}

func TestHistoryStoreMigratesWritesAndPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), historyFileName)
	store, err := openHistoryStore(path, 30)
	if err != nil {
		t.Fatalf("open history store: %v", err)
	}
	if !store.Record(historyTestRecord("2026-12-09T12:00:00Z")) {
		t.Fatalf("record was not queued")
	}
	if !store.flush(historyFlushTimeout) {
		t.Fatalf("history flush timed out")
	}
	status := store.Status()
	if !status.Available || status.Writes != 1 {
		t.Fatalf("status = %#v, want one available write", status)
	}
	if status.SchemaVersion != historySchemaVersion {
		t.Fatalf("schema version = %d, want %d", status.SchemaVersion, historySchemaVersion)
	}
	if historyRowCount(t, store.db, "passes") != 1 {
		t.Fatalf("pass row was not written")
	}
	if historyRowCount(t, store.db, "events") != 1 {
		t.Fatalf("event row was not written")
	}
	if historyRowCount(t, store.db, "controllers") != 1 {
		t.Fatalf("controller row was not written")
	}
	if historyRowCount(t, store.db, "storage_devices") != 1 {
		t.Fatalf("device row was not written")
	}
	if historyRowCount(t, store.db, "collection_health") != 8 {
		t.Fatalf("collection health rows were not written")
	}
	if historyRowCount(t, store.db, "counter_samples") == 0 {
		t.Fatalf("counter samples were not written")
	}
	store.Close()

	reopened, err := openHistoryStore(path, 30)
	if err != nil {
		t.Fatalf("reopen history store: %v", err)
	}
	defer reopened.Close()
	if historyRowCount(t, reopened.db, "passes") != 1 {
		t.Fatalf("pass did not survive a restart")
	}
	var migrations int
	if err := reopened.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&migrations); err != nil {
		t.Fatalf("read migrations: %v", err)
	}
	if migrations != historySchemaVersion {
		t.Fatalf("migrations = %d, want %d", migrations, historySchemaVersion)
	}
}

func TestHistoryStoreMigratesAVersionOneDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), historyFileName)
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open raw database: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)`); err != nil {
		t.Fatalf("create migration table: %v", err)
	}
	for _, statement := range historyMigrations[0].statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("create version one schema: %v", err)
		}
	}
	if _, err := db.Exec(`INSERT INTO schema_migrations(version, applied_at) VALUES(1, ?)`, "2026-01-01T00:00:00Z"); err != nil {
		t.Fatalf("record version one: %v", err)
	}
	db.Close()

	store, err := openHistoryStore(path, 30)
	if err != nil {
		t.Fatalf("upgrade version one database: %v", err)
	}
	defer store.Close()
	if store.Status().SchemaVersion != 3 {
		t.Fatalf("schema version = %d, want 3", store.Status().SchemaVersion)
	}
	if historyRowCount(t, store.db, "counter_samples") != 0 {
		t.Fatalf("counter_samples table was not created")
	}
}

func TestHistoryStorePersistsAlertDetails(t *testing.T) {
	path := filepath.Join(t.TempDir(), historyFileName)
	store, err := openHistoryStore(path, 30)
	if err != nil {
		t.Fatalf("open history: %v", err)
	}
	defer store.Close()
	record := historyTestRecord(alertTestTime(0))
	record.Alerts = []Alert{{
		ID: "alert:test", DedupeKey: "phy_crc_growth|controller:1", Domain: DomainSASPHY,
		SubjectKey: "controller:1", Code: "phy_crc_growth", Severity: "warning",
		Message: "CRC growth", FirstSeen: alertTestTime(0), LastSeen: alertTestTime(0),
		Active: true, Occurrences: 3, Evidence: []string{"counter=3"}, RuleVersion: alertRuleVersion,
	}}
	if !store.Record(record) {
		t.Fatal("record history was rejected")
	}
	if !store.flush(5 * time.Second) {
		t.Fatal("history write did not finish")
	}
	var occurrences int
	var evidence, ruleVersion string
	if err := store.db.QueryRow(`SELECT occurrences, evidence_json, rule_version FROM alerts WHERE alert_id = 'alert:test'`).Scan(&occurrences, &evidence, &ruleVersion); err != nil {
		t.Fatalf("read alert: %v", err)
	}
	if occurrences != 3 || evidence != `["counter=3"]` || ruleVersion != alertRuleVersion {
		t.Fatalf("stored alert = %d %s %s", occurrences, evidence, ruleVersion)
	}
}

func TestHistoryStoreConcurrentWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), historyFileName)
	store, err := openHistoryStore(path, 30)
	if err != nil {
		t.Fatalf("open history: %v", err)
	}
	defer store.Close()
	const writers = 8
	var group sync.WaitGroup
	for index := 0; index < writers; index++ {
		group.Add(1)
		go func(index int) {
			defer group.Done()
			at := time.Date(2026, 12, 9, 12, 0, index, 0, time.UTC).Format(time.RFC3339)
			if !store.Record(historyTestRecord(at)) {
				t.Errorf("record %d was rejected", index)
			}
		}(index)
	}
	group.Wait()
	if !store.flush(5 * time.Second) {
		t.Fatal("concurrent writes did not finish")
	}
	if historyRowCount(t, store.db, "passes") != writers {
		t.Fatalf("passes = %d, want %d", historyRowCount(t, store.db, "passes"), writers)
	}
}

func TestHistoryStoreAppliesRetentionWithoutDeletingTheDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), historyFileName)
	store, err := openHistoryStore(path, 30)
	if err != nil {
		t.Fatalf("open history store: %v", err)
	}
	defer store.Close()

	if !store.Record(historyTestRecord("2026-01-01T00:00:00Z")) {
		t.Fatalf("old record was not queued")
	}
	if !store.Record(historyTestRecord("2026-12-09T12:00:00Z")) {
		t.Fatalf("new record was not queued")
	}
	if !store.flush(historyFlushTimeout) {
		t.Fatalf("history flush timed out")
	}
	if historyRowCount(t, store.db, "passes") != 2 {
		t.Fatalf("passes before retention != 2")
	}

	store.cleanup(time.Date(2026, 12, 9, 13, 0, 0, 0, time.UTC), 1)
	if historyRowCount(t, store.db, "passes") != 1 {
		t.Fatalf("retention did not remove the old pass")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("retention deleted the database: %v", err)
	}
}

func TestHistoryStoreCorruptFileIsNotDeleted(t *testing.T) {
	path := filepath.Join(t.TempDir(), historyFileName)
	if err := os.WriteFile(path, []byte("this is not a database"), historyDatabaseFilePerm); err != nil {
		t.Fatalf("write corrupt database: %v", err)
	}
	store, err := openHistoryStore(path, 30)
	if err == nil {
		store.Close()
		t.Fatalf("opening a corrupt database succeeded")
	}
	if _, statErr := os.Stat(path); statErr != nil {
		t.Fatalf("corrupt database was deleted: %v", statErr)
	}
}

func TestHistoryStoreRecordAfterCloseIsRejected(t *testing.T) {
	store, err := openHistoryStore(filepath.Join(t.TempDir(), historyFileName), 30)
	if err != nil {
		t.Fatalf("open history store: %v", err)
	}
	store.Close()
	if store.Record(historyTestRecord("2026-12-09T12:00:00Z")) {
		t.Fatalf("record after close was queued")
	}
}

func TestHistoryStoreQueueDropIsCounted(t *testing.T) {
	store := &historyStore{
		db:    &sql.DB{},
		queue: make(chan historyRecord, 1),
	}
	if !store.Record(historyRecord{}) {
		t.Fatalf("first record was not queued")
	}
	if store.Record(historyRecord{}) {
		t.Fatalf("second record was queued into a full queue")
	}
	if status := store.Status(); status.Dropped != 1 {
		t.Fatalf("dropped = %d, want 1", status.Dropped)
	}
}

func TestHistoryManagerUsesTheConfiguredDataDirectory(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("M3TAL_HBA_DATA_DIR", dir)
	manager := newHistoryManager()
	store := manager.ensure(time.Now(), 30)
	if store == nil {
		t.Fatalf("history store was not opened: %s", manager.status().LastError)
	}
	defer manager.close()
	status := manager.status()
	want := filepath.Join(dir, historyFileName)
	if status.Path != want {
		t.Fatalf("path = %q, want %q", status.Path, want)
	}
	if !status.Available {
		t.Fatalf("history store is not available: %#v", status)
	}
}

func TestHistoryRecordCarriesEventsAndAllHealthDomains(t *testing.T) {
	path := filepath.Join(t.TempDir(), historyFileName)
	store, err := openHistoryStore(path, 30)
	if err != nil {
		t.Fatalf("open history store: %v", err)
	}
	defer store.Close()

	record := historyTestRecord("2026-12-09T12:00:00Z")
	record.Observations.Events = append(record.Observations.Events, ControllerEvent{
		ID: "event:second", DedupeKey: "cursor-2", Type: eventTypeDeviceRemoved,
		Severity: eventSeverityHigh, Source: eventSourceJournal, Message: "removed",
		ObservedAt: "2026-12-09T12:00:01Z", Availability: AvailabilityOK,
	})
	record.Events = record.Observations.Events
	if !store.Record(record) {
		t.Fatalf("record was not queued")
	}
	if !store.flush(historyFlushTimeout) {
		t.Fatalf("history flush timed out")
	}
	if historyRowCount(t, store.db, "events") != 2 {
		t.Fatalf("events were not all persisted")
	}
	if historyRowCount(t, store.db, "collection_health") != 8 {
		t.Fatalf("health domains were not all persisted")
	}
}
