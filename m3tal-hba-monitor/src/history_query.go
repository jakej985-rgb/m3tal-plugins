package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const (
	defaultHistoryQueryLimit  = 50
	maxHistoryQueryLimit      = 200
	maxHistoryQueryOffset     = 100000
	maxHistoryFilterKeyLength = 192
)

var (
	historyFilterTokenPattern = regexp.MustCompile(`^[a-zA-Z0-9_:./=\-+]+$`)
	historyPHYNamePattern     = regexp.MustCompile(`^phy-([0-9]+):[0-9]+$`)
	historyHostTokenPattern   = regexp.MustCompile(`^host[0-9]+$`)
)

// HistoryQueryResponse is the bounded, read-only response envelope for history
// list actions. It stays schema-v3 compatible and never returns bulk dumps.
type HistoryQueryResponse struct {
	Success       bool        `json:"success"`
	Available     bool        `json:"available"`
	SchemaVersion int         `json:"schema_version"`
	Items         interface{} `json:"items"`
	Limit         int         `json:"limit"`
	Offset        int         `json:"offset"`
	HasMore       bool        `json:"has_more"`
	Error         string      `json:"error,omitempty"`
}

// HistoryEventItem is one persisted kernel/controller event row.
type HistoryEventItem struct {
	ID            string   `json:"id"`
	DedupeKey     string   `json:"dedupe_key"`
	ObservedAt    string   `json:"observed_at"`
	Type          string   `json:"type"`
	Severity      string   `json:"severity"`
	Source        string   `json:"source"`
	ControllerKey string   `json:"controller_key,omitempty"`
	DeviceKey     string   `json:"device_key,omitempty"`
	Message       string   `json:"message"`
	Availability  string   `json:"availability"`
	Evidence      []string `json:"evidence"`
}

// HistoryFindingItem is one persisted diagnostic finding row.
type HistoryFindingItem struct {
	ID                string   `json:"id"`
	PassID            *int64   `json:"pass_id,omitempty"`
	ObservedAt        string   `json:"observed_at"`
	Domain            string   `json:"domain"`
	Code              string   `json:"code"`
	Severity          string   `json:"severity"`
	SubjectKey        string   `json:"subject_key,omitempty"`
	Confidence        string   `json:"confidence"`
	Message           string   `json:"message"`
	Evidence          []string `json:"evidence"`
	Alternatives      []string `json:"alternatives"`
	RecommendedChecks []string `json:"recommended_checks"`
	WindowStart       string   `json:"window_start,omitempty"`
	WindowEnd         string   `json:"window_end,omitempty"`
	RuleVersion       string   `json:"rule_version"`
}

// HistoryAlertItem is one active or resolved alert row.
type HistoryAlertItem struct {
	ID          string   `json:"id"`
	DedupeKey   string   `json:"dedupe_key"`
	Domain      string   `json:"domain"`
	SubjectKey  string   `json:"subject_key,omitempty"`
	Code        string   `json:"code"`
	Severity    string   `json:"severity"`
	Message     string   `json:"message"`
	FirstSeen   string   `json:"first_seen"`
	LastSeen    string   `json:"last_seen"`
	Active      bool     `json:"active"`
	ResolvedAt  string   `json:"resolved_at,omitempty"`
	Occurrences int      `json:"occurrences"`
	Evidence    []string `json:"evidence"`
	RuleVersion string   `json:"rule_version"`
}

// HistoryDrivePassItem is one persisted drive observation for a single pass.
// Unavailable telemetry remains nil (JSON null), never zero.
type HistoryDrivePassItem struct {
	PassID        int64    `json:"pass_id"`
	ObservedAt    string   `json:"observed_at"`
	PassStatus    string   `json:"pass_status"`
	DeviceKey     string   `json:"device_key"`
	ControllerKey string   `json:"controller_key,omitempty"`
	Protocol      string   `json:"protocol"`
	LinuxPath     string   `json:"linux_path,omitempty"`
	SASStatus     string   `json:"sas_status"`
	TemperatureC  *float64 `json:"temperature_c"`
	MediaErrors   *int64   `json:"media_errors"`
	GrownDefects  *int64   `json:"grown_defects"`
}

// HistoryPCIePassItem is one persisted PCIe link observation keyed by stable
// controller identity so controller replacements never merge.
type HistoryPCIePassItem struct {
	PassID                int64    `json:"pass_id"`
	ObservedAt            string   `json:"observed_at"`
	PassStatus            string   `json:"pass_status"`
	ControllerKey         string   `json:"controller_key"`
	LinkState             string   `json:"link_state"`
	CurrentSpeed          *float64 `json:"current_speed"`
	CurrentWidth          *int64   `json:"current_width"`
	AERCorrectableTotal   *int64   `json:"aer_correctable_total"`
	AERUncorrectableTotal *int64   `json:"aer_uncorrectable_total"`
	Changed               bool     `json:"changed"`
}

type historyQueryParams struct {
	controllerKey string
	deviceKey     string
	phy           string
	domain        string
	subjectKey    string
	severity      string
	eventType     string
	active        *bool
	since         string
	until         string
	limit         int
	offset        int
}

func allowedFilterKeys(action string) map[string]bool {
	switch action {
	case "list_events":
		return map[string]bool{
			"controller_key": true, "device_key": true, "phy": true,
			"severity": true, "type": true, "since": true, "until": true,
			"limit": true, "offset": true,
		}
	case "list_findings":
		return map[string]bool{
			"domain": true, "subject_key": true, "severity": true,
			"since": true, "until": true, "limit": true, "offset": true,
		}
	case "list_alerts":
		return map[string]bool{
			"active": true, "domain": true, "subject_key": true,
			"severity": true, "limit": true, "offset": true,
		}
	case "list_drive_history":
		return map[string]bool{
			"device_key": true, "since": true, "until": true,
			"limit": true, "offset": true,
		}
	case "list_pcie_history":
		return map[string]bool{
			"controller_key": true, "since": true, "until": true,
			"limit": true, "offset": true,
		}
	default:
		return nil
	}
}

func parseHistoryQueryParams(action string, raw map[string]interface{}) (historyQueryParams, error) {
	allowed := allowedFilterKeys(action)
	if allowed == nil {
		return historyQueryParams{}, fmt.Errorf("unsupported history query: %s", action)
	}
	for key := range raw {
		if !allowed[key] {
			return historyQueryParams{}, fmt.Errorf("unsupported filter %q for %s", key, action)
		}
	}

	params := historyQueryParams{
		limit:  defaultHistoryQueryLimit,
		offset: 0,
	}

	readToken := func(key string) (string, error) {
		val, ok := raw[key]
		if !ok || val == nil {
			return "", nil
		}
		str, ok := val.(string)
		if !ok {
			return "", fmt.Errorf("%s must be a string", key)
		}
		str = strings.TrimSpace(str)
		if str == "" {
			return "", nil
		}
		if len(str) > maxHistoryFilterKeyLength {
			return "", fmt.Errorf("%s exceeds %d characters", key, maxHistoryFilterKeyLength)
		}
		if !historyFilterTokenPattern.MatchString(str) {
			return "", fmt.Errorf("%s contains unsupported characters", key)
		}
		return str, nil
	}

	readTime := func(key string) (string, error) {
		val, ok := raw[key]
		if !ok || val == nil {
			return "", nil
		}
		str, ok := val.(string)
		if !ok {
			return "", fmt.Errorf("%s must be an RFC3339 timestamp string", key)
		}
		str = strings.TrimSpace(str)
		if str == "" {
			return "", nil
		}
		parsed, err := time.Parse(time.RFC3339, str)
		if err != nil {
			parsed, err = time.Parse(time.RFC3339Nano, str)
		}
		if err != nil {
			return "", fmt.Errorf("%s must be a valid RFC3339 timestamp", key)
		}
		return parsed.UTC().Format(time.RFC3339), nil
	}

	var err error
	if params.controllerKey, err = readToken("controller_key"); err != nil {
		return params, err
	}
	if params.deviceKey, err = readToken("device_key"); err != nil {
		return params, err
	}
	if params.phy, err = readToken("phy"); err != nil {
		return params, err
	}
	if params.domain, err = readToken("domain"); err != nil {
		return params, err
	}
	if params.subjectKey, err = readToken("subject_key"); err != nil {
		return params, err
	}
	if params.severity, err = readToken("severity"); err != nil {
		return params, err
	}
	params.severity = strings.ToLower(params.severity)
	if params.eventType, err = readToken("type"); err != nil {
		return params, err
	}
	if params.since, err = readTime("since"); err != nil {
		return params, err
	}
	if params.until, err = readTime("until"); err != nil {
		return params, err
	}
	if params.since != "" && params.until != "" && params.since > params.until {
		return params, errors.New("since must not be after until")
	}

	if val, ok := raw["active"]; ok && val != nil {
		flag, ok := val.(bool)
		if !ok {
			return params, errors.New("active must be a boolean")
		}
		params.active = &flag
	}
	if val, ok := raw["limit"]; ok && val != nil {
		limit, ok := settingInt(val)
		if !ok || limit < 1 {
			return params, fmt.Errorf("limit must be an integer between 1 and %d", maxHistoryQueryLimit)
		}
		if limit > maxHistoryQueryLimit {
			limit = maxHistoryQueryLimit
		}
		params.limit = limit
	}
	if val, ok := raw["offset"]; ok && val != nil {
		offset, ok := settingInt(val)
		if !ok || offset < 0 || offset > maxHistoryQueryOffset {
			return params, fmt.Errorf("offset must be an integer between 0 and %d", maxHistoryQueryOffset)
		}
		params.offset = offset
	}
	return params, nil
}

// phyEvidenceMatches returns the exact evidence tags permitted to match a PHY
// filter without guessing from unstructured message text.
func phyEvidenceMatches(raw string) []string {
	if raw == "" {
		return nil
	}
	if strings.HasPrefix(raw, "phy_host=") {
		return []string{raw}
	}
	if historyHostTokenPattern.MatchString(raw) {
		return []string{"phy_host=" + raw}
	}
	if match := historyPHYNamePattern.FindStringSubmatch(raw); len(match) == 2 {
		return []string{raw, "phy=" + raw, "phy_host=host" + match[1]}
	}
	return []string{raw, "phy=" + raw}
}

func decodeStringSliceJSON(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []string{}
	}
	return out
}

func historyQueryFailure(available bool, limit, offset int, message string) HistoryQueryResponse {
	return HistoryQueryResponse{
		Success:       false,
		Available:     available,
		SchemaVersion: historySchemaVersion,
		Items:         []interface{}{},
		Limit:         limit,
		Offset:        offset,
		Error:         message,
	}
}

func handleHistoryQuery(action string, raw map[string]interface{}) HistoryQueryResponse {
	params, err := parseHistoryQueryParams(action, raw)
	if err != nil {
		return historyQueryFailure(hbaHistory.status().Available, defaultHistoryQueryLimit, 0, err.Error())
	}
	store := hbaHistory.ensure(time.Now(), currentHbaSettings().RetentionDays)
	if store == nil {
		message := hbaHistory.status().LastError
		if message == "" {
			message = "history store is unavailable"
		}
		return historyQueryFailure(false, params.limit, params.offset, message)
	}
	return store.query(action, params)
}

func (s *historyStore) query(action string, params historyQueryParams) HistoryQueryResponse {
	s.readMu.RLock()
	defer s.readMu.RUnlock()
	if s.db == nil {
		return historyQueryFailure(false, params.limit, params.offset, "history store is closed")
	}

	var (
		items   interface{}
		hasMore bool
		err     error
	)
	switch action {
	case "list_events":
		items, hasMore, err = queryHistoryEvents(s.db, params)
	case "list_findings":
		items, hasMore, err = queryHistoryFindings(s.db, params)
	case "list_alerts":
		items, hasMore, err = queryHistoryAlerts(s.db, params)
	case "list_drive_history":
		items, hasMore, err = queryHistoryDrives(s.db, params)
	case "list_pcie_history":
		items, hasMore, err = queryHistoryPCIe(s.db, params)
	default:
		return historyQueryFailure(true, params.limit, params.offset, fmt.Sprintf("unsupported action: %s", action))
	}
	if err != nil {
		return historyQueryFailure(false, params.limit, params.offset, err.Error())
	}
	return HistoryQueryResponse{
		Success:       true,
		Available:     true,
		SchemaVersion: historySchemaVersion,
		Items:         items,
		Limit:         params.limit,
		Offset:        params.offset,
		HasMore:       hasMore,
	}
}

func queryHistoryEvents(db *sql.DB, params historyQueryParams) ([]HistoryEventItem, bool, error) {
	where := []string{"1=1"}
	args := []interface{}{}
	if params.controllerKey != "" {
		where = append(where, "controller_key = ?")
		args = append(args, params.controllerKey)
	}
	if params.deviceKey != "" {
		where = append(where, "device_key = ?")
		args = append(args, params.deviceKey)
	}
	if tags := phyEvidenceMatches(params.phy); len(tags) > 0 {
		placeholders := make([]string, len(tags))
		for i, tag := range tags {
			placeholders[i] = "?"
			args = append(args, tag)
		}
		where = append(where, fmt.Sprintf(
			"EXISTS (SELECT 1 FROM json_each(CASE WHEN json_valid(events.evidence_json) THEN events.evidence_json ELSE '[]' END) WHERE value IN (%s))",
			strings.Join(placeholders, ","),
		))
	}
	if params.severity != "" {
		where = append(where, "LOWER(severity) = ?")
		args = append(args, params.severity)
	}
	if params.eventType != "" {
		where = append(where, "type = ?")
		args = append(args, params.eventType)
	}
	if params.since != "" {
		where = append(where, "observed_at >= ?")
		args = append(args, params.since)
	}
	if params.until != "" {
		where = append(where, "observed_at <= ?")
		args = append(args, params.until)
	}
	args = append(args, params.limit+1, params.offset)

	query := fmt.Sprintf(`SELECT event_id, dedupe_key, observed_at, type, severity, source,
		controller_key, device_key, message, availability, evidence_json
		FROM events WHERE %s ORDER BY observed_at DESC, event_id DESC LIMIT ? OFFSET ?`,
		strings.Join(where, " AND "))
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, false, fmt.Errorf("query events: %w", err)
	}
	defer rows.Close()

	items := []HistoryEventItem{}
	for rows.Next() {
		var item HistoryEventItem
		var evidenceJSON string
		if err := rows.Scan(
			&item.ID, &item.DedupeKey, &item.ObservedAt, &item.Type, &item.Severity,
			&item.Source, &item.ControllerKey, &item.DeviceKey, &item.Message,
			&item.Availability, &evidenceJSON,
		); err != nil {
			return nil, false, fmt.Errorf("scan event: %w", err)
		}
		item.Evidence = decodeStringSliceJSON(evidenceJSON)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate events: %w", err)
	}
	hasMore := len(items) > params.limit
	if hasMore {
		items = items[:params.limit]
	}
	return items, hasMore, nil
}

func queryHistoryFindings(db *sql.DB, params historyQueryParams) ([]HistoryFindingItem, bool, error) {
	where := []string{"1=1"}
	args := []interface{}{}
	if params.domain != "" {
		where = append(where, "domain = ?")
		args = append(args, params.domain)
	}
	if params.subjectKey != "" {
		where = append(where, "subject_key = ?")
		args = append(args, params.subjectKey)
	}
	if params.severity != "" {
		where = append(where, "LOWER(severity) = ?")
		args = append(args, params.severity)
	}
	if params.since != "" {
		where = append(where, "observed_at >= ?")
		args = append(args, params.since)
	}
	if params.until != "" {
		where = append(where, "observed_at <= ?")
		args = append(args, params.until)
	}
	args = append(args, params.limit+1, params.offset)

	query := fmt.Sprintf(`SELECT finding_id, pass_id, observed_at, domain, code, severity,
		subject_key, confidence, message, evidence_json, alternatives_json, checks_json,
		window_start, window_end, rule_version
		FROM findings WHERE %s ORDER BY observed_at DESC, finding_id DESC LIMIT ? OFFSET ?`,
		strings.Join(where, " AND "))
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, false, fmt.Errorf("query findings: %w", err)
	}
	defer rows.Close()

	items := []HistoryFindingItem{}
	for rows.Next() {
		var item HistoryFindingItem
		var passID sql.NullInt64
		var evidenceJSON, alternativesJSON, checksJSON string
		if err := rows.Scan(
			&item.ID, &passID, &item.ObservedAt, &item.Domain, &item.Code, &item.Severity,
			&item.SubjectKey, &item.Confidence, &item.Message, &evidenceJSON, &alternativesJSON,
			&checksJSON, &item.WindowStart, &item.WindowEnd, &item.RuleVersion,
		); err != nil {
			return nil, false, fmt.Errorf("scan finding: %w", err)
		}
		if passID.Valid {
			v := passID.Int64
			item.PassID = &v
		}
		item.Evidence = decodeStringSliceJSON(evidenceJSON)
		item.Alternatives = decodeStringSliceJSON(alternativesJSON)
		item.RecommendedChecks = decodeStringSliceJSON(checksJSON)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate findings: %w", err)
	}
	hasMore := len(items) > params.limit
	if hasMore {
		items = items[:params.limit]
	}
	return items, hasMore, nil
}

func queryHistoryAlerts(db *sql.DB, params historyQueryParams) ([]HistoryAlertItem, bool, error) {
	where := []string{"1=1"}
	args := []interface{}{}
	if params.active != nil {
		where = append(where, "active = ?")
		args = append(args, boolInt(*params.active))
	}
	if params.domain != "" {
		where = append(where, "domain = ?")
		args = append(args, params.domain)
	}
	if params.subjectKey != "" {
		where = append(where, "subject_key = ?")
		args = append(args, params.subjectKey)
	}
	if params.severity != "" {
		where = append(where, "LOWER(severity) = ?")
		args = append(args, params.severity)
	}
	args = append(args, params.limit+1, params.offset)

	query := fmt.Sprintf(`SELECT alert_id, dedupe_key, domain, subject_key, code, severity,
		message, first_seen, last_seen, active, resolved_at, occurrences, evidence_json, rule_version
		FROM alerts WHERE %s ORDER BY active DESC, last_seen DESC, alert_id DESC LIMIT ? OFFSET ?`,
		strings.Join(where, " AND "))
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, false, fmt.Errorf("query alerts: %w", err)
	}
	defer rows.Close()

	items := []HistoryAlertItem{}
	for rows.Next() {
		var item HistoryAlertItem
		var active int
		var evidenceJSON string
		if err := rows.Scan(
			&item.ID, &item.DedupeKey, &item.Domain, &item.SubjectKey, &item.Code,
			&item.Severity, &item.Message, &item.FirstSeen, &item.LastSeen, &active,
			&item.ResolvedAt, &item.Occurrences, &evidenceJSON, &item.RuleVersion,
		); err != nil {
			return nil, false, fmt.Errorf("scan alert: %w", err)
		}
		item.Active = active != 0
		item.Evidence = decodeStringSliceJSON(evidenceJSON)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate alerts: %w", err)
	}
	hasMore := len(items) > params.limit
	if hasMore {
		items = items[:params.limit]
	}
	return items, hasMore, nil
}

func queryHistoryDrives(db *sql.DB, params historyQueryParams) ([]HistoryDrivePassItem, bool, error) {
	where := []string{"1=1"}
	args := []interface{}{}
	if params.deviceKey != "" {
		where = append(where, "d.device_key = ?")
		args = append(args, params.deviceKey)
	}
	if params.since != "" {
		where = append(where, "p.observed_at >= ?")
		args = append(args, params.since)
	}
	if params.until != "" {
		where = append(where, "p.observed_at <= ?")
		args = append(args, params.until)
	}
	args = append(args, params.limit+1, params.offset)

	query := fmt.Sprintf(`SELECT d.pass_id, p.observed_at, p.status, d.device_key, d.controller_key,
		d.protocol, d.linux_path, d.sas_status, d.temperature_c, d.media_errors, d.grown_defects
		FROM storage_devices d
		JOIN passes p ON p.id = d.pass_id
		WHERE %s
		ORDER BY p.observed_at DESC, d.pass_id DESC, d.device_key ASC
		LIMIT ? OFFSET ?`, strings.Join(where, " AND "))
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, false, fmt.Errorf("query drive history: %w", err)
	}
	defer rows.Close()

	items := []HistoryDrivePassItem{}
	for rows.Next() {
		var item HistoryDrivePassItem
		var temp sql.NullFloat64
		var media, defects sql.NullInt64
		if err := rows.Scan(
			&item.PassID, &item.ObservedAt, &item.PassStatus, &item.DeviceKey,
			&item.ControllerKey, &item.Protocol, &item.LinuxPath, &item.SASStatus,
			&temp, &media, &defects,
		); err != nil {
			return nil, false, fmt.Errorf("scan drive history: %w", err)
		}
		if temp.Valid {
			v := temp.Float64
			item.TemperatureC = &v
		}
		if media.Valid {
			v := media.Int64
			item.MediaErrors = &v
		}
		if defects.Valid {
			v := defects.Int64
			item.GrownDefects = &v
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate drive history: %w", err)
	}
	hasMore := len(items) > params.limit
	if hasMore {
		items = items[:params.limit]
	}
	return items, hasMore, nil
}

func queryHistoryPCIe(db *sql.DB, params historyQueryParams) ([]HistoryPCIePassItem, bool, error) {
	where := []string{"1=1"}
	args := []interface{}{}
	if params.controllerKey != "" {
		where = append(where, "l.controller_key = ?")
		args = append(args, params.controllerKey)
	}
	if params.since != "" {
		where = append(where, "p.observed_at >= ?")
		args = append(args, params.since)
	}
	if params.until != "" {
		where = append(where, "p.observed_at <= ?")
		args = append(args, params.until)
	}
	args = append(args, params.limit+1, params.offset)

	query := fmt.Sprintf(`SELECT l.pass_id, p.observed_at, p.status, l.controller_key,
		l.link_state, l.current_speed, l.current_width, l.aer_correctable_total,
		l.aer_uncorrectable_total, l.changed
		FROM pcie_links l
		JOIN passes p ON p.id = l.pass_id
		WHERE %s
		ORDER BY p.observed_at DESC, l.pass_id DESC, l.controller_key ASC
		LIMIT ? OFFSET ?`, strings.Join(where, " AND "))
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, false, fmt.Errorf("query PCIe history: %w", err)
	}
	defer rows.Close()

	items := []HistoryPCIePassItem{}
	for rows.Next() {
		var item HistoryPCIePassItem
		var speed sql.NullFloat64
		var width, correctable, uncorrectable sql.NullInt64
		var changed int
		if err := rows.Scan(
			&item.PassID, &item.ObservedAt, &item.PassStatus, &item.ControllerKey,
			&item.LinkState, &speed, &width, &correctable, &uncorrectable, &changed,
		); err != nil {
			return nil, false, fmt.Errorf("scan PCIe history: %w", err)
		}
		if speed.Valid {
			v := speed.Float64
			item.CurrentSpeed = &v
		}
		if width.Valid {
			v := width.Int64
			item.CurrentWidth = &v
		}
		if correctable.Valid {
			v := correctable.Int64
			item.AERCorrectableTotal = &v
		}
		if uncorrectable.Valid {
			v := uncorrectable.Int64
			item.AERUncorrectableTotal = &v
		}
		item.Changed = changed != 0
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate PCIe history: %w", err)
	}
	hasMore := len(items) > params.limit
	if hasMore {
		items = items[:params.limit]
	}
	return items, hasMore, nil
}
