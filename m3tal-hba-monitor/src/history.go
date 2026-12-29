package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const (
	historyFileName         = "history.db"
	historyQueueSize        = 8
	historyRetryInterval    = time.Minute
	historyCleanupInterval  = time.Hour
	historyRetentionBatch   = 500
	historyFlushTimeout     = 5 * time.Second
	historySchemaVersion    = 3
	historyDatabaseFilePerm = 0o600
	historyDatabaseDirPerm  = 0o700
)

// HistoryStatus is the collector-visible state of the local history store. A
// failed store never stops monitoring; it is reported and retried.
type HistoryStatus struct {
	Available     bool   `json:"available"`
	Path          string `json:"path,omitempty"`
	SchemaVersion int    `json:"schema_version"`
	Writes        uint64 `json:"writes"`
	Dropped       uint64 `json:"dropped"`
	LastError     string `json:"last_error,omitempty"`
	LastWriteAt   string `json:"last_write_at,omitempty"`
}

// historyRecord is one collection pass prepared for durable storage. The
// normalized observations are the source of truth; the raw discovery result is
// kept for source health and pass metadata.
type historyRecord struct {
	ObservedAt    string
	Found         DiscoveryResult
	Observations  ObservationSet
	Events        []ControllerEvent
	EventSource   EventSourceReport
	Findings      []DiagnosticFinding
	Alerts        []Alert
	Counters      []CounterRecord
	RetentionDays int
}

type historyMigration struct {
	version    int
	statements []string
}

// historyMigrations are applied in order inside one transaction each. A
// migration is never edited after release; a change appends a new version.
var historyMigrations = []historyMigration{
	{version: 1, statements: []string{
		`CREATE TABLE IF NOT EXISTS schema_migrations (
			version INTEGER PRIMARY KEY,
			applied_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS passes (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			observed_at TEXT NOT NULL,
			status TEXT NOT NULL,
			healthy INTEGER NOT NULL,
			duration_ms INTEGER NOT NULL,
			source_summary TEXT NOT NULL,
			event_source_state TEXT NOT NULL,
			event_source_detail TEXT NOT NULL,
			created_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS passes_observed_at ON passes(observed_at)`,
		`CREATE TABLE IF NOT EXISTS controllers (
			pass_id INTEGER NOT NULL REFERENCES passes(id) ON DELETE CASCADE,
			controller_key TEXT NOT NULL,
			family TEXT NOT NULL,
			model TEXT NOT NULL,
			supported INTEGER NOT NULL,
			driver_state TEXT NOT NULL,
			firmware_state TEXT NOT NULL,
			sas_address TEXT NOT NULL,
			PRIMARY KEY (pass_id, controller_key)
		)`,
		`CREATE INDEX IF NOT EXISTS controllers_key ON controllers(controller_key)`,
		`CREATE TABLE IF NOT EXISTS pcie_links (
			pass_id INTEGER NOT NULL REFERENCES passes(id) ON DELETE CASCADE,
			controller_key TEXT NOT NULL,
			link_state TEXT NOT NULL,
			current_speed REAL,
			current_width INTEGER,
			aer_correctable_total INTEGER,
			aer_uncorrectable_total INTEGER,
			changed INTEGER NOT NULL,
			PRIMARY KEY (pass_id, controller_key)
		)`,
		`CREATE TABLE IF NOT EXISTS sas_phys (
			pass_id INTEGER NOT NULL REFERENCES passes(id) ON DELETE CASCADE,
			phy_key TEXT NOT NULL,
			controller_key TEXT NOT NULL,
			port_key TEXT NOT NULL,
			link_state TEXT NOT NULL,
			invalid_dwords INTEGER,
			disparity_errors INTEGER,
			loss_of_sync INTEGER,
			reset_problems INTEGER,
			link_failures INTEGER,
			PRIMARY KEY (pass_id, phy_key)
		)`,
		`CREATE INDEX IF NOT EXISTS sas_phys_controller ON sas_phys(controller_key)`,
		`CREATE TABLE IF NOT EXISTS storage_devices (
			pass_id INTEGER NOT NULL REFERENCES passes(id) ON DELETE CASCADE,
			device_key TEXT NOT NULL,
			controller_key TEXT NOT NULL,
			protocol TEXT NOT NULL,
			linux_path TEXT NOT NULL,
			sas_status TEXT NOT NULL,
			temperature_c REAL,
			media_errors INTEGER,
			grown_defects INTEGER,
			PRIMARY KEY (pass_id, device_key)
		)`,
		`CREATE INDEX IF NOT EXISTS storage_devices_key ON storage_devices(device_key)`,
		`CREATE TABLE IF NOT EXISTS events (
			event_id TEXT PRIMARY KEY,
			dedupe_key TEXT NOT NULL,
			observed_at TEXT NOT NULL,
			type TEXT NOT NULL,
			severity TEXT NOT NULL,
			source TEXT NOT NULL,
			controller_key TEXT NOT NULL,
			device_key TEXT NOT NULL,
			message TEXT NOT NULL,
			availability TEXT NOT NULL,
			evidence_json TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS events_observed_at ON events(observed_at)`,
		`CREATE INDEX IF NOT EXISTS events_controller ON events(controller_key)`,
		`CREATE TABLE IF NOT EXISTS findings (
			finding_id TEXT PRIMARY KEY,
			pass_id INTEGER REFERENCES passes(id) ON DELETE CASCADE,
			observed_at TEXT NOT NULL,
			domain TEXT NOT NULL,
			code TEXT NOT NULL,
			severity TEXT NOT NULL,
			subject_key TEXT NOT NULL,
			confidence TEXT NOT NULL,
			message TEXT NOT NULL,
			evidence_json TEXT NOT NULL,
			alternatives_json TEXT NOT NULL,
			checks_json TEXT NOT NULL,
			window_start TEXT NOT NULL,
			window_end TEXT NOT NULL,
			rule_version TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS findings_observed_at ON findings(observed_at)`,
		`CREATE TABLE IF NOT EXISTS alerts (
			alert_id TEXT PRIMARY KEY,
			dedupe_key TEXT NOT NULL UNIQUE,
			domain TEXT NOT NULL,
			subject_key TEXT NOT NULL,
			code TEXT NOT NULL,
			severity TEXT NOT NULL,
			message TEXT NOT NULL,
			first_seen TEXT NOT NULL,
			last_seen TEXT NOT NULL,
			active INTEGER NOT NULL,
			resolved_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS alerts_active ON alerts(active)`,
		`CREATE TABLE IF NOT EXISTS collection_health (
			pass_id INTEGER NOT NULL REFERENCES passes(id) ON DELETE CASCADE,
			domain TEXT NOT NULL,
			status TEXT NOT NULL,
			availability TEXT NOT NULL,
			summary TEXT NOT NULL,
			PRIMARY KEY (pass_id, domain)
		)`,
		`CREATE TABLE IF NOT EXISTS meta (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		)`,
	}},
	{version: 2, statements: []string{
		`CREATE TABLE IF NOT EXISTS counter_samples (
			pass_id INTEGER NOT NULL REFERENCES passes(id) ON DELETE CASCADE,
			counter_key TEXT NOT NULL,
			source TEXT NOT NULL,
			observed_at TEXT NOT NULL,
			raw REAL,
			state TEXT NOT NULL,
			delta REAL,
			rate REAL,
			samples INTEGER NOT NULL,
			coverage_seconds REAL NOT NULL,
			gap INTEGER NOT NULL,
			PRIMARY KEY (pass_id, counter_key)
		)`,
		`CREATE INDEX IF NOT EXISTS counter_samples_key ON counter_samples(counter_key, observed_at)`,
	}},
	{version: 3, statements: []string{
		`ALTER TABLE alerts ADD COLUMN occurrences INTEGER NOT NULL DEFAULT 1`,
		`ALTER TABLE alerts ADD COLUMN evidence_json TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE alerts ADD COLUMN rule_version TEXT NOT NULL DEFAULT ''`,
	}},
}

// historyStore owns one SQLite database and a bounded writer queue. Record never
// blocks the caller: a full queue drops the pass and increments a counter.
type historyStore struct {
	mu            sync.Mutex
	readMu        sync.RWMutex
	db            *sql.DB
	path          string
	queue         chan historyRecord
	done          chan struct{}
	idle          chan struct{}
	pending       int
	closeOnce     sync.Once
	closed        bool
	status        HistoryStatus
	retentionDays int
	lastCleanup   time.Time
	now           func() time.Time
}

func openHistoryStore(path string, retentionDays int) (*historyStore, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("history database path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(path), historyDatabaseDirPerm); err != nil {
		return nil, fmt.Errorf("create history directory: %w", err)
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open history database: %w", err)
	}
	db.SetMaxOpenConns(1)
	if err := migrateHistory(db); err != nil {
		db.Close()
		return nil, err
	}
	idle := make(chan struct{})
	close(idle)
	store := &historyStore{
		db:            db,
		path:          path,
		queue:         make(chan historyRecord, historyQueueSize),
		done:          make(chan struct{}),
		idle:          idle,
		retentionDays: retentionDays,
		now:           time.Now,
		status: HistoryStatus{
			Available:     true,
			Path:          path,
			SchemaVersion: historySchemaVersion,
		},
	}
	if err := os.Chmod(path, historyDatabaseFilePerm); err != nil && !errors.Is(err, os.ErrNotExist) {
		store.status.LastError = "set history file permissions: " + err.Error()
	}
	store.cleanup(store.now(), retentionDays)
	go store.writer()
	return store, nil
}

func migrateHistory(db *sql.DB) error {
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		applied_at TEXT NOT NULL
	)`); err != nil {
		return fmt.Errorf("create migration table: %w", err)
	}
	var current int
	if err := db.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_migrations`).Scan(&current); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	for _, migration := range historyMigrations {
		if migration.version <= current {
			continue
		}
		tx, err := db.Begin()
		if err != nil {
			return fmt.Errorf("begin migration %d: %w", migration.version, err)
		}
		for _, statement := range migration.statements {
			if _, err := tx.Exec(statement); err != nil {
				tx.Rollback()
				return fmt.Errorf("migration %d: %w", migration.version, err)
			}
		}
		if _, err := tx.Exec(`INSERT INTO schema_migrations(version, applied_at) VALUES(?, ?)`,
			migration.version, time.Now().UTC().Format(time.RFC3339)); err != nil {
			tx.Rollback()
			return fmt.Errorf("record migration %d: %w", migration.version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration %d: %w", migration.version, err)
		}
	}
	return nil
}

// Record queues one pass. It returns false when the queue is full or the store
// is closed; the caller keeps monitoring either way.
func (s *historyStore) Record(record historyRecord) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return false
	}
	if s.pending == 0 {
		s.idle = make(chan struct{})
	}
	s.pending++
	select {
	case s.queue <- record:
		return true
	default:
		s.pending--
		if s.pending == 0 {
			close(s.idle)
		}
		s.status.Dropped++
		return false
	}
}

func (s *historyStore) writer() {
	defer close(s.done)
	for record := range s.queue {
		err := s.write(record)
		s.mu.Lock()
		if err != nil {
			s.status.LastError = err.Error()
			s.status.Available = false
		} else {
			s.status.LastError = ""
			s.status.Available = true
			s.status.Writes++
			s.status.LastWriteAt = s.now().UTC().Format(time.RFC3339)
		}
		s.pending--
		if s.pending == 0 {
			close(s.idle)
		}
		s.mu.Unlock()
	}
}

func (s *historyStore) write(record historyRecord) error {
	if s.db == nil {
		return errors.New("history database is not open")
	}
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin history write: %w", err)
	}
	defer tx.Rollback()

	healthy := 0
	if record.Found.Status == discoveryOK {
		healthy = 1
	}
	result, err := tx.Exec(`INSERT INTO passes(
		observed_at, status, healthy, duration_ms, source_summary,
		event_source_state, event_source_detail, created_at
	) VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
		record.ObservedAt, record.Found.Status, healthy, record.Found.DurationMS,
		sourceSummary(record.Found.Sources), record.EventSource.State,
		record.EventSource.Detail, s.now().UTC().Format(time.RFC3339))
	if err != nil {
		return fmt.Errorf("insert pass: %w", err)
	}
	passID, err := result.LastInsertId()
	if err != nil {
		return fmt.Errorf("read pass id: %w", err)
	}

	for _, controller := range record.Observations.Controllers {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO controllers(
			pass_id, controller_key, family, model, supported, driver_state, firmware_state, sas_address
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
			passID, controller.Key, controller.Family, controller.Model, boolInt(controller.Supported),
			string(controller.Driver.Availability), string(controller.Firmware.Availability),
			controller.SASAddress.Text); err != nil {
			return fmt.Errorf("insert controller: %w", err)
		}
	}
	for _, link := range record.Observations.PCIeLinks {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO pcie_links(
			pass_id, controller_key, link_state, current_speed, current_width,
			aer_correctable_total, aer_uncorrectable_total, changed
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?)`,
			passID, link.ControllerKey, link.State,
			nullableFloat(link.Negotiated.Speed.Value), nullableInt(link.Negotiated.Width.Value),
			nullableInt(link.AER.Correctable.Total.Value), nullableInt(link.AER.Uncorrectable.Total.Value),
			boolInt(link.Changed)); err != nil {
			return fmt.Errorf("insert PCIe link: %w", err)
		}
	}
	for _, phy := range record.Observations.SASPHYs {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO sas_phys(
			pass_id, phy_key, controller_key, port_key, link_state,
			invalid_dwords, disparity_errors, loss_of_sync, reset_problems, link_failures
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			passID, phy.Key, phy.ControllerKey, phy.PortKey, phy.LinkState,
			nullableInt(phy.InvalidDWORDs.Value), nullableInt(phy.DisparityErrors.Value),
			nullableInt(phy.LossOfSync.Value), nullableInt(phy.ResetProblems.Value),
			nullableInt(phy.LinkFailures.Value)); err != nil {
			return fmt.Errorf("insert SAS PHY: %w", err)
		}
	}
	for _, device := range record.Observations.StorageDevices {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO storage_devices(
			pass_id, device_key, controller_key, protocol, linux_path, sas_status,
			temperature_c, media_errors, grown_defects
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			passID, device.Key, device.ControllerKey, device.Protocol, device.LinuxPath,
			string(device.Health.SASSCSI.Status), nullableFloat(device.Health.SASSCSI.Temperature.Value),
			nullableInt(device.Health.SASSCSI.MediaErrors.Value),
			nullableInt(device.Health.SASSCSI.GrownDefects.Value)); err != nil {
			return fmt.Errorf("insert storage device: %w", err)
		}
	}
	for _, counter := range record.Counters {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO counter_samples(
			pass_id, counter_key, source, observed_at, raw, state, delta, rate,
			samples, coverage_seconds, gap
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			passID, counter.Key, counter.Source, counter.ObservedAt, nullableFloat(counter.Raw),
			counter.State, nullableFloat(counter.Delta), nullableFloat(counter.Rate), counter.Samples,
			counter.CoverageSeconds, boolInt(counter.Gap)); err != nil {
			return fmt.Errorf("insert counter sample: %w", err)
		}
	}
	for _, event := range record.Events {
		evidence, _ := json.Marshal(event.Evidence)
		if _, err := tx.Exec(`INSERT OR IGNORE INTO events(
			event_id, dedupe_key, observed_at, type, severity, source,
			controller_key, device_key, message, availability, evidence_json
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			event.ID, event.DedupeKey, event.ObservedAt, event.Type, event.Severity,
			event.Source, event.ControllerKey, event.DeviceKey, event.Message,
			string(event.Availability), string(evidence)); err != nil {
			return fmt.Errorf("insert event: %w", err)
		}
	}
	for _, finding := range record.Findings {
		evidence, _ := json.Marshal(finding.Evidence)
		alternatives, _ := json.Marshal(finding.Alternatives)
		checks, _ := json.Marshal(finding.RecommendedChecks)
		if _, err := tx.Exec(`INSERT OR REPLACE INTO findings(
			finding_id, pass_id, observed_at, domain, code, severity, subject_key,
			confidence, message, evidence_json, alternatives_json, checks_json,
			window_start, window_end, rule_version
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			finding.ID, passID, finding.ObservedAt, string(finding.Domain), finding.Code,
			finding.Severity, finding.SubjectKey, finding.Confidence, finding.Message,
			string(evidence), string(alternatives), string(checks), finding.WindowStart, finding.WindowEnd,
			finding.RuleVersion); err != nil {
			return fmt.Errorf("insert finding: %w", err)
		}
	}
	for _, alert := range record.Alerts {
		alertEvidence, _ := json.Marshal(alert.Evidence)
		if _, err := tx.Exec(`INSERT INTO alerts(
			alert_id, dedupe_key, domain, subject_key, code, severity, message,
			first_seen, last_seen, active, resolved_at, occurrences, evidence_json, rule_version
		) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(dedupe_key) DO UPDATE SET
			severity = excluded.severity,
			message = excluded.message,
			last_seen = excluded.last_seen,
			active = excluded.active,
			resolved_at = excluded.resolved_at,
			occurrences = excluded.occurrences,
			evidence_json = excluded.evidence_json,
			rule_version = excluded.rule_version`,
			alert.ID, alert.DedupeKey, string(alert.Domain), alert.SubjectKey, alert.Code,
			alert.Severity, alert.Message, alert.FirstSeen, alert.LastSeen,
			boolInt(alert.Active), alert.ResolvedAt, alert.Occurrences,
			string(alertEvidence), alert.RuleVersion); err != nil {
			return fmt.Errorf("insert alert: %w", err)
		}
	}
	for _, health := range healthDomains(record.Observations.Health) {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO collection_health(
			pass_id, domain, status, availability, summary
		) VALUES(?, ?, ?, ?, ?)`,
			passID, string(health.Domain), string(health.Status), string(health.Availability),
			health.Summary); err != nil {
			return fmt.Errorf("insert collection health: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit history write: %w", err)
	}
	return nil
}

func healthDomains(snapshot HealthSnapshot) []DomainHealth {
	return []DomainHealth{
		snapshot.Collector, snapshot.Controller, snapshot.PCIe, snapshot.SASPHY,
		snapshot.Device, snapshot.SASSCSI, snapshot.ATASMART, snapshot.NVMe,
	}
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func nullableFloat(value *float64) interface{} {
	if value == nil {
		return nil
	}
	return *value
}

func nullableInt(value *float64) interface{} {
	if value == nil {
		return nil
	}
	return int64(*value)
}

// cleanup removes passes and records older than the retention window in bounded
// batches. The database is never deleted, even when every row is expired.
func (s *historyStore) cleanup(now time.Time, retentionDays int) {
	if s.db == nil {
		return
	}
	if retentionDays < minRetentionDays {
		retentionDays = minRetentionDays
	}
	cutoff := now.AddDate(0, 0, -retentionDays).UTC().Format(time.RFC3339)
	tx, err := s.db.Begin()
	if err != nil {
		s.setError(fmt.Errorf("begin retention cleanup: %w", err))
		return
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM passes WHERE id IN (
		SELECT id FROM passes WHERE observed_at < ? ORDER BY id LIMIT ?
	)`, cutoff, historyRetentionBatch); err != nil {
		s.setError(fmt.Errorf("delete expired passes: %w", err))
		return
	}
	if _, err := tx.Exec(`DELETE FROM events WHERE observed_at < ?`, cutoff); err != nil {
		s.setError(fmt.Errorf("delete expired events: %w", err))
		return
	}
	if _, err := tx.Exec(`DELETE FROM findings WHERE observed_at < ?`, cutoff); err != nil {
		s.setError(fmt.Errorf("delete expired findings: %w", err))
		return
	}
	if _, err := tx.Exec(`DELETE FROM alerts WHERE active = 0 AND last_seen < ?`, cutoff); err != nil {
		s.setError(fmt.Errorf("delete expired alerts: %w", err))
		return
	}
	if err := tx.Commit(); err != nil {
		s.setError(fmt.Errorf("commit retention cleanup: %w", err))
		return
	}
	s.mu.Lock()
	s.lastCleanup = now
	s.mu.Unlock()
}

func (s *historyStore) setError(err error) {
	s.mu.Lock()
	s.status.LastError = err.Error()
	s.status.Available = false
	s.mu.Unlock()
}

// maybeCleanup runs retention at most once per interval.
func (s *historyStore) maybeCleanup(now time.Time, retentionDays int) {
	s.mu.Lock()
	last := s.lastCleanup
	s.mu.Unlock()
	if !last.IsZero() && now.Sub(last) < historyCleanupInterval {
		return
	}
	s.cleanup(now, retentionDays)
}

func (s *historyStore) Status() HistoryStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// flush waits for queued writes. Tests use it; production shutdown uses Close.
func (s *historyStore) flush(timeout time.Duration) bool {
	s.mu.Lock()
	idle := s.idle
	s.mu.Unlock()
	select {
	case <-idle:
		return true
	case <-time.After(timeout):
		return false
	}
}

// Close drains the queue and closes the database. It is safe to call twice.
func (s *historyStore) Close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		close(s.queue)
		s.mu.Unlock()
		<-s.done
		s.readMu.Lock()
		if s.db != nil {
			s.db.Close()
			s.db = nil
		}
		s.readMu.Unlock()
	})
}

// historyManager lazily opens the store and retries a failed open at most once
// per minute. A closed store is reopened on the next record.
type historyManager struct {
	mu            sync.Mutex
	store         *historyStore
	path          string
	lastAttempt   time.Time
	lastErr       string
	retentionDays int
}

func newHistoryManager() *historyManager {
	return &historyManager{retentionDays: defaultHbaSettings().RetentionDays}
}

func hbaHistoryPath() string {
	if dir := strings.TrimSpace(os.Getenv("M3TAL_HBA_DATA_DIR")); dir != "" {
		return filepath.Join(dir, historyFileName)
	}
	if dir := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); dir != "" {
		return filepath.Join(dir, "m3tal", "plugins", "hba-monitor", historyFileName)
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".local", "share", "m3tal", "plugins", "hba-monitor", historyFileName)
}

func (m *historyManager) ensure(now time.Time, retentionDays int) *historyStore {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.store != nil {
		return m.store
	}
	if m.path == "" {
		m.path = hbaHistoryPath()
	}
	if m.path == "" {
		m.lastErr = "cannot locate the user data directory"
		return nil
	}
	if m.lastErr != "" && !m.lastAttempt.IsZero() && now.Sub(m.lastAttempt) < historyRetryInterval {
		return nil
	}
	m.lastAttempt = now
	if retentionDays < minRetentionDays {
		retentionDays = minRetentionDays
	}
	store, err := openHistoryStore(m.path, retentionDays)
	if err != nil {
		m.lastErr = err.Error()
		return nil
	}
	m.store = store
	m.lastErr = ""
	m.retentionDays = retentionDays
	return store
}

func (m *historyManager) record(record historyRecord) {
	store := m.ensure(time.Now(), record.RetentionDays)
	if store == nil {
		return
	}
	store.Record(record)
	store.maybeCleanup(time.Now(), record.RetentionDays)
}

func (m *historyManager) status() HistoryStatus {
	m.mu.Lock()
	store := m.store
	lastErr := m.lastErr
	path := m.path
	m.mu.Unlock()
	if store != nil {
		return store.Status()
	}
	if path == "" {
		path = hbaHistoryPath()
	}
	return HistoryStatus{Path: path, LastError: lastErr, SchemaVersion: historySchemaVersion}
}

func (m *historyManager) close() {
	m.mu.Lock()
	store := m.store
	m.store = nil
	m.mu.Unlock()
	if store != nil {
		store.Close()
	}
}

// hbaHistory is the process-wide history manager. Tests can replace it.
var hbaHistory = newHistoryManager()

func historyRecordFromCollect(
	settings hbaSettings,
	found DiscoveryResult,
	events []ControllerEvent,
	eventReport EventSourceReport,
	observations ObservationSet,
) historyRecord {
	return historyRecord{
		ObservedAt:    observations.ObservedAt,
		Found:         found,
		Observations:  observations,
		Events:        events,
		EventSource:   eventReport,
		Findings:      observations.Findings,
		Alerts:        observations.Alerts,
		Counters:      counterRecordsFromObservations(observations),
		RetentionDays: settings.RetentionDays,
	}
}

func hbaHistoryMetrics(status HistoryStatus) []map[string]interface{} {
	available := 0.0
	if status.Available {
		available = 1
	}
	return []map[string]interface{}{
		hbaMetric("hba_history_available", available, "count"),
		hbaMetric("hba_history_schema_version", float64(status.SchemaVersion), "count"),
		hbaMetric("hba_history_writes_total", float64(status.Writes), "count"),
		hbaMetric("hba_history_dropped_total", float64(status.Dropped), "count"),
	}
}

func hbaHistoryRow(status HistoryStatus) [][]string {
	available := "no"
	if status.Available {
		available = "yes"
	}
	return [][]string{{
		available, status.Path, fmt.Sprintf("%d", status.SchemaVersion),
		fmt.Sprintf("%d", status.Writes), fmt.Sprintf("%d", status.Dropped), status.LastError,
	}}
}
