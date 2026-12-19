package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
)

// PCIe attributes live directly under the PCI function. They are PCIe-only;
// conventional PCI functions have no link group and no AER statistics.
const (
	maxLinkSpeedAttr     = "max_link_speed"
	maxLinkWidthAttr     = "max_link_width"
	currentLinkSpeedAttr = "current_link_speed"
	currentLinkWidthAttr = "current_link_width"

	aerCorrectableAttr = "aer_dev_correctable"
	aerFatalAttr       = "aer_dev_fatal"
	aerNonFatalAttr    = "aer_dev_nonfatal"

	aerCorrectableTotal = "TOTAL_ERR_COR"
	aerFatalTotal       = "TOTAL_ERR_FATAL"
	aerNonFatalTotal    = "TOTAL_ERR_NONFATAL"

	maxAERCategories = 32
)

// maxPCIeAdapters bounds the per-adapter enrichment. It is a variable so tests
// can prove the cap and its diagnostic are applied.
var maxPCIeAdapters = 64

// PCIe link state values. "limited" is an observation about the adapter's own
// negotiated link, not a fault verdict.
const (
	pcieLinkOK      = "ok"
	pcieLinkLimited = "limited"
	pcieLinkDown    = "down"
	pcieLinkUnknown = "unknown"
)

// Delta state and trend values for AER counters.
const (
	aerDeltaBaseline    = "baseline"
	aerDeltaOK          = "ok"
	aerDeltaReset       = "reset"
	aerDeltaUnavailable = "unavailable"

	aerTrendBaseline    = "baseline"
	aerTrendClean       = "clean"
	aerTrendSticky      = "sticky"
	aerTrendRising      = "rising"
	aerTrendReset       = "reset"
	aerTrendUnavailable = "unavailable"
)

// PCIeInfo is the per-adapter PCIe evidence. It is always present on an adapter;
// missing evidence is represented by field states, never by omitting the object.
type PCIeInfo struct {
	Link PCIeLink `json:"link"`
	AER  PCIeAER  `json:"aer"`
}

// PCIeLink keeps capability and negotiated state as independent fields. The
// unexported numbers are parsed from the same values for comparison only.
type PCIeLink struct {
	MaxSpeed     Field  `json:"max_speed"`
	MaxWidth     Field  `json:"max_width"`
	CurrentSpeed Field  `json:"current_speed"`
	CurrentWidth Field  `json:"current_width"`
	State        string `json:"state"` // ok | limited | down | unknown
	Detail       string `json:"detail,omitempty"`
	Changed      bool   `json:"changed"`
	Previous     string `json:"previous,omitempty"`
	ChangedAt    string `json:"changed_at,omitempty"`
	Baseline     bool   `json:"baseline,omitempty"`

	maxSpeedGT        float64
	maxWidthLanes     int
	currentSpeedGT    float64
	currentWidthLanes int
}

// PCIeAERClass is one class of AER statistics. Total is the kernel's
// TOTAL_ERR_* count; Errors keeps every category count as evidence. Delta is nil
// whenever no numeric delta is meaningful.
type PCIeAERClass struct {
	Total      Field            `json:"total"`
	Errors     map[string]int64 `json:"errors,omitempty"`
	Delta      *int64           `json:"delta,omitempty"`
	DeltaState string           `json:"delta_state"` // baseline | ok | reset | unavailable
	Trend      string           `json:"trend"`       // baseline | clean | sticky | rising | reset | unavailable
	PreviousAt string           `json:"previous_at,omitempty"`
}

// PCIeAER exposes both uncorrectable classes separately and their aggregate.
type PCIeAER struct {
	Correctable   PCIeAERClass `json:"correctable"`
	Fatal         PCIeAERClass `json:"fatal"`
	NonFatal      PCIeAERClass `json:"nonfatal"`
	Uncorrectable PCIeAERClass `json:"uncorrectable"`
}

// readPCIe captures all seven per-adapter attributes. It performs no writes and
// never substitutes a zero for an unavailable file.
func readPCIe(reader sysfsReader, address string) PCIeInfo {
	base := pciDevicesDir + "/" + address

	maxSpeed, maxSpeedGT := readLinkSpeed(reader, base+"/"+maxLinkSpeedAttr)
	maxWidth, maxWidthLanes := readLinkWidth(reader, base+"/"+maxLinkWidthAttr)
	currentSpeed, currentSpeedGT := readLinkSpeed(reader, base+"/"+currentLinkSpeedAttr)
	currentWidth, currentWidthLanes := readLinkWidth(reader, base+"/"+currentLinkWidthAttr)

	link := PCIeLink{
		MaxSpeed:     maxSpeed,
		MaxWidth:     maxWidth,
		CurrentSpeed: currentSpeed,
		CurrentWidth: currentWidth,

		maxSpeedGT:        maxSpeedGT,
		maxWidthLanes:     maxWidthLanes,
		currentSpeedGT:    currentSpeedGT,
		currentWidthLanes: currentWidthLanes,
	}
	link.State, link.Detail = evaluateLink(link)

	aer := PCIeAER{
		Correctable: readAERClass(reader, base, aerCorrectableAttr, aerCorrectableTotal),
		Fatal:       readAERClass(reader, base, aerFatalAttr, aerFatalTotal),
		NonFatal:    readAERClass(reader, base, aerNonFatalAttr, aerNonFatalTotal),
	}
	aer.Uncorrectable = aggregateAER(aer.Fatal, aer.NonFatal)

	return PCIeInfo{Link: link, AER: aer}
}

// readLinkSpeed preserves the kernel's text even when it cannot be parsed, so
// malformed evidence remains visible instead of becoming an empty field.
func readLinkSpeed(reader sysfsReader, name string) (Field, float64) {
	field := readField(reader, name, nil)
	if !field.Available() {
		return field, 0
	}
	speed, ok := parseLinkSpeed(field.Value)
	if !ok {
		field.State = stateMalformed
		return field, 0
	}
	return field, speed
}

func readLinkWidth(reader sysfsReader, name string) (Field, int) {
	field := readField(reader, name, nil)
	if !field.Available() {
		return field, 0
	}
	width, ok := parseLinkWidth(field.Value)
	if !ok {
		field.State = stateMalformed
		return field, 0
	}
	return field, width
}

// parseLinkSpeed accepts the kernel's human-readable speed form, with or
// without a decimal and with an optional PCIe suffix.
func parseLinkSpeed(value string) (float64, bool) {
	fields := strings.Fields(value)
	if len(fields) < 2 || len(fields) > 3 {
		return 0, false
	}
	if fields[1] != "GT/s" {
		return 0, false
	}
	if len(fields) == 3 && fields[2] != "PCIe" {
		return 0, false
	}
	speed, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || speed <= 0 || math.IsNaN(speed) || math.IsInf(speed, 0) {
		return 0, false
	}
	return speed, true
}

// parseLinkWidth accepts the decimal lane count the kernel prints. A zero is
// meaningful: it means the link is not trained.
func parseLinkWidth(value string) (int, bool) {
	value = strings.TrimSpace(value)
	if value == "" || !decimalDigits(value) {
		return 0, false
	}
	width, err := strconv.Atoi(value)
	if err != nil || width < 0 || width > 32 {
		return 0, false
	}
	return width, true
}

// evaluateLink compares the negotiated link only with the adapter's own
// capability. The port above the adapter can be the real ceiling, so a limited
// result is never turned into a fault.
func evaluateLink(link PCIeLink) (string, string) {
	if link.CurrentWidth.Available() && link.currentWidthLanes == 0 {
		return pcieLinkDown, "link is not trained"
	}
	for _, item := range []struct {
		name  string
		field Field
	}{
		{maxLinkSpeedAttr, link.MaxSpeed},
		{maxLinkWidthAttr, link.MaxWidth},
		{currentLinkSpeedAttr, link.CurrentSpeed},
		{currentLinkWidthAttr, link.CurrentWidth},
	} {
		if !item.field.Available() {
			return pcieLinkUnknown, "link evidence unavailable: " + item.name + "=" + fieldState(item.field)
		}
	}

	if link.currentSpeedGT > link.maxSpeedGT || link.currentWidthLanes > link.maxWidthLanes {
		return pcieLinkUnknown, "negotiated link exceeds reported adapter capability"
	}
	if link.currentSpeedGT < link.maxSpeedGT || link.currentWidthLanes < link.maxWidthLanes {
		return pcieLinkLimited, fmt.Sprintf(
			"negotiated %s is below adapter capability %s; the port above may set the link ceiling",
			negotiatedLinkText(link), capabilityLinkText(link))
	}
	return pcieLinkOK, ""
}

func fieldState(field Field) string {
	if field.State == "" {
		return stateMissing
	}
	return field.State
}

func generationOf(speedGT float64) string {
	switch int64(math.Round(speedGT * 10)) {
	case 25:
		return "Gen1"
	case 50:
		return "Gen2"
	case 80:
		return "Gen3"
	case 160:
		return "Gen4"
	case 320:
		return "Gen5"
	case 640:
		return "Gen6"
	default:
		return ""
	}
}

func speedWidthText(speed Field, speedGT float64, width int) string {
	if generation := generationOf(speedGT); generation != "" {
		return fmt.Sprintf("%s x%d", generation, width)
	}
	label := speed.Value
	if label == "" {
		label = strconv.FormatFloat(speedGT, 'f', 1, 64) + " GT/s"
	}
	return fmt.Sprintf("%s x%d", label, width)
}

func capabilityLinkText(link PCIeLink) string {
	return speedWidthText(link.MaxSpeed, link.maxSpeedGT, link.maxWidthLanes)
}

func negotiatedLinkText(link PCIeLink) string {
	if link.CurrentWidth.Available() && link.currentWidthLanes == 0 {
		return "down"
	}
	return speedWidthText(link.CurrentSpeed, link.currentSpeedGT, link.currentWidthLanes)
}

// readAERClass reads and parses one aer_dev_* file. A present file with zero
// counters is ok; a missing or unreadable file keeps its state and is never
// represented as zero.
func readAERClass(reader sysfsReader, base, attr, totalName string) PCIeAERClass {
	data, err := reader.ReadFile(base + "/" + attr)
	if err != nil {
		return unavailableAERClass(stateForError(err))
	}
	categories, total, ok := parseAERStats(data, totalName)
	if !ok {
		return unavailableAERClass(stateMalformed)
	}
	return PCIeAERClass{
		Total:      Field{Value: strconv.FormatInt(total, 10), State: stateOK},
		Errors:     categories,
		DeltaState: aerDeltaBaseline,
		Trend:      aerTrendBaseline,
	}
}

func unavailableAERClass(state string) PCIeAERClass {
	return PCIeAERClass{
		Total:      Field{State: state},
		DeltaState: aerDeltaUnavailable,
		Trend:      aerTrendUnavailable,
	}
}

// parseAERStats parses the kernel's "Name count" lines. The final non-empty
// line must be the matching TOTAL_ERR_* line. The total is authoritative and is
// not replaced with the sum of category counts.
func parseAERStats(data []byte, totalName string) (map[string]int64, int64, bool) {
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	last := -1
	for index, line := range lines {
		if strings.TrimSpace(line) != "" {
			last = index
		}
	}
	if last < 0 {
		return nil, 0, false
	}

	categories := map[string]int64{}
	var total int64
	totalSeen := false
	for index, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		name, rawCount, ok := splitAERLine(line)
		if !ok {
			return nil, 0, false
		}
		count, ok := parseAERCount(rawCount)
		if !ok {
			return nil, 0, false
		}
		if name == totalName {
			if totalSeen || index != last {
				return nil, 0, false
			}
			totalSeen = true
			total = count
			continue
		}
		if totalSeen {
			return nil, 0, false
		}
		if strings.HasPrefix(name, "TOTAL_ERR_") || len(categories) >= maxAERCategories {
			return nil, 0, false
		}
		categories[name] = count
	}
	if !totalSeen {
		return nil, 0, false
	}
	return categories, total, true
}

func splitAERLine(line string) (string, string, bool) {
	index := strings.LastIndexAny(line, " \t")
	if index < 1 {
		return "", "", false
	}
	name := strings.TrimSpace(line[:index])
	count := strings.TrimSpace(line[index+1:])
	if name == "" || count == "" {
		return "", "", false
	}
	return name, count, true
}

func parseAERCount(value string) (int64, bool) {
	if value == "" || !decimalDigits(value) {
		return 0, false
	}
	unsigned, err := strconv.ParseUint(value, 10, 64)
	if err != nil || unsigned > uint64(maxInt64Value) {
		return 0, false
	}
	return int64(unsigned), true
}

const maxInt64Value = int64(^uint64(0) >> 1)

// aerTotalValue returns the parsed cumulative total and whether it is usable.
func aerTotalValue(class PCIeAERClass) (int64, bool) {
	if !class.Total.Available() || class.Total.Value == "" {
		return 0, false
	}
	total, err := strconv.ParseInt(class.Total.Value, 10, 64)
	if err != nil || total < 0 {
		return 0, false
	}
	return total, true
}

// aggregateAER combines fatal and nonfatal counters. A partial total is never
// fabricated: if either component is unavailable, the aggregate is unavailable.
// The combined delta is equally strict: both classes must cover the same
// observation window. One class can miss a pass while the other keeps advancing,
// leaving their previous_at timestamps different; adding those deltas would mix
// intervals and attribute errors to the wrong window.
func aggregateAER(fatal, nonFatal PCIeAERClass) PCIeAERClass {
	fatalTotal, fatalOK := aerTotalValue(fatal)
	nonFatalTotal, nonFatalOK := aerTotalValue(nonFatal)
	if !fatalOK || !nonFatalOK {
		state := fieldState(fatal.Total)
		if !fatalOK && fatal.Total.Available() {
			state = stateMalformed
		}
		if fatalOK {
			state = fieldState(nonFatal.Total)
			if !nonFatalOK && nonFatal.Total.Available() {
				state = stateMalformed
			}
		}
		return PCIeAERClass{
			Total:      Field{State: state},
			DeltaState: aerDeltaUnavailable,
			Trend:      aerTrendUnavailable,
		}
	}
	if fatalTotal > maxInt64Value-nonFatalTotal {
		return PCIeAERClass{
			Total:      Field{State: stateMalformed},
			DeltaState: aerDeltaUnavailable,
			Trend:      aerTrendUnavailable,
		}
	}

	total := fatalTotal + nonFatalTotal
	aggregate := PCIeAERClass{
		Total: Field{Value: strconv.FormatInt(total, 10), State: stateOK},
	}
	switch {
	case fatal.DeltaState == aerDeltaReset || nonFatal.DeltaState == aerDeltaReset:
		aggregate.DeltaState = aerDeltaReset
		aggregate.Trend = aerTrendReset
	case fatal.DeltaState == aerDeltaBaseline && nonFatal.DeltaState == aerDeltaBaseline:
		aggregate.DeltaState = aerDeltaBaseline
		aggregate.Trend = aerTrendBaseline
	case fatal.DeltaState == aerDeltaOK && nonFatal.DeltaState == aerDeltaOK &&
		fatal.PreviousAt != "" && fatal.PreviousAt == nonFatal.PreviousAt &&
		fatal.Delta != nil && nonFatal.Delta != nil &&
		*fatal.Delta <= maxInt64Value-*nonFatal.Delta:
		delta := *fatal.Delta + *nonFatal.Delta
		aggregate.Delta = &delta
		aggregate.DeltaState = aerDeltaOK
		aggregate.PreviousAt = fatal.PreviousAt
		aggregate.Trend = trendFor(total, delta)
	default:
		aggregate.DeltaState = aerDeltaUnavailable
		aggregate.Trend = aerTrendUnavailable
	}
	return aggregate
}

func trendFor(total, delta int64) string {
	switch {
	case delta > 0:
		return aerTrendRising
	case total > 0:
		return aerTrendSticky
	default:
		return aerTrendClean
	}
}

// unavailablePCIeInfo is used when the adapter cap or the pass deadline prevents
// evidence from being read. The reason is a field state, not a made-up zero.
func unavailablePCIeInfo(state, detail string) PCIeInfo {
	class := unavailableAERClass(state)
	return PCIeInfo{
		Link: PCIeLink{
			MaxSpeed:     Field{State: state},
			MaxWidth:     Field{State: state},
			CurrentSpeed: Field{State: state},
			CurrentWidth: Field{State: state},
			State:        pcieLinkUnknown,
			Detail:       detail,
		},
		AER: PCIeAER{
			Correctable:   class,
			Fatal:         class,
			NonFatal:      class,
			Uncorrectable: class,
		},
	}
}

// capturePCIe enriches identified adapters after discovery has done the PCI
// scan. It adds no source, goroutine or reader method: seven bounded reads per
// adapter, under the same deadline as the rest of the pass.
func (p *discoveryPass) capturePCIe(adapters []Adapter) {
	if len(adapters) == 0 {
		return
	}
	limit := len(adapters)
	if limit > maxPCIeAdapters {
		limit = maxPCIeAdapters
		p.note("pcie: adapter cap of %d reached; %d adapter(s) were not sampled", maxPCIeAdapters, len(adapters)-limit)
	}
	for index := 0; index < limit; index++ {
		if time.Now().After(p.deadline) {
			p.note("pcie: discovery time budget exhausted before all adapters were sampled")
			for rest := index; rest < len(adapters); rest++ {
				adapters[rest].PCIe = unavailablePCIeInfo(stateTruncated, "PCIe sampling did not run")
			}
			return
		}
		adapters[index].PCIe = readPCIe(p.reader, adapters[index].PCIAddress)
	}
	for index := limit; index < len(adapters); index++ {
		adapters[index].PCIe = unavailablePCIeInfo(stateTruncated, "PCIe adapter cap reached")
	}
}

// pcieTracker keeps only process-local comparison state. Raw counters are never
// overwritten; losing this state produces a fresh baseline, not zeroed evidence.
type pcieTracker struct {
	mu      sync.Mutex
	pass    uint64
	entries map[string]*pcieTracked
}

type pcieTracked struct {
	lastSeen      uint64
	linkValid     bool
	linkSignature string
	linkText      string
	aer           [3]pcieAERBaseline
}

type pcieAERBaseline struct {
	total int64
	at    time.Time
	valid bool
}

const (
	aerCorrectableIndex = iota
	aerFatalIndex
	aerNonFatalIndex
)

func newPCIeTracker() *pcieTracker {
	return &pcieTracker{entries: map[string]*pcieTracked{}}
}

// observe annotates one collection pass. It is safe for a future background
// collection loop to call alongside the on-demand collector.
func (t *pcieTracker) observe(adapters []Adapter, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.pass++
	for address, entry := range t.entries {
		if t.pass-entry.lastSeen >= 2 {
			delete(t.entries, address)
		}
	}

	for index := range adapters {
		adapter := &adapters[index]
		entry := t.entries[adapter.PCIAddress]
		if entry == nil {
			entry = &pcieTracked{}
			t.entries[adapter.PCIAddress] = entry
		}
		entry.lastSeen = t.pass

		observeLink(entry, &adapter.PCIe.Link, now)
		observeAER(&adapter.PCIe.AER.Correctable, &entry.aer[aerCorrectableIndex], now)
		observeAER(&adapter.PCIe.AER.Fatal, &entry.aer[aerFatalIndex], now)
		observeAER(&adapter.PCIe.AER.NonFatal, &entry.aer[aerNonFatalIndex], now)
		adapter.PCIe.AER.Uncorrectable = aggregateAER(adapter.PCIe.AER.Fatal, adapter.PCIe.AER.NonFatal)
	}
}

func observeLink(entry *pcieTracked, link *PCIeLink, now time.Time) {
	if !link.CurrentSpeed.Available() || !link.CurrentWidth.Available() {
		link.Changed = false
		link.Previous = ""
		link.ChangedAt = ""
		return
	}

	signature := link.CurrentSpeed.Value + "|" + link.CurrentWidth.Value
	text := negotiatedLinkText(*link)
	switch {
	case !entry.linkValid:
		link.Baseline = true
		link.Changed = false
		link.Previous = ""
		link.ChangedAt = ""
	case signature != entry.linkSignature:
		link.Baseline = false
		link.Changed = true
		link.Previous = entry.linkText
		link.ChangedAt = now.UTC().Format(time.RFC3339)
	default:
		link.Baseline = false
		link.Changed = false
		link.Previous = ""
		link.ChangedAt = ""
	}
	entry.linkValid = true
	entry.linkSignature = signature
	entry.linkText = text
}

func observeAER(class *PCIeAERClass, baseline *pcieAERBaseline, now time.Time) {
	current, ok := aerTotalValue(*class)
	if !ok {
		if class.Total.Available() {
			class.Total = Field{State: stateMalformed}
		} else if class.Total.State == "" {
			class.Total.State = stateMissing
		}
		class.Delta = nil
		class.DeltaState = aerDeltaUnavailable
		class.Trend = aerTrendUnavailable
		class.PreviousAt = ""
		return
	}

	switch {
	case !baseline.valid:
		class.Delta = nil
		class.DeltaState = aerDeltaBaseline
		class.Trend = aerTrendBaseline
		class.PreviousAt = ""
		*baseline = pcieAERBaseline{total: current, at: now, valid: true}
	case current < baseline.total:
		class.Delta = nil
		class.DeltaState = aerDeltaReset
		class.Trend = aerTrendReset
		class.PreviousAt = ""
		*baseline = pcieAERBaseline{total: current, at: now, valid: true}
	default:
		delta := current - baseline.total
		class.Delta = &delta
		class.DeltaState = aerDeltaOK
		class.Trend = trendFor(current, delta)
		class.PreviousAt = baseline.at.UTC().Format(time.RFC3339)
		*baseline = pcieAERBaseline{total: current, at: now, valid: true}
	}
}

func pcieFieldText(field Field) string {
	if field.Available() {
		if field.Value != "" {
			return field.Value
		}
		return "unavailable (malformed)"
	}
	return "unavailable (" + fieldState(field) + ")"
}

func pcieCapabilityText(link PCIeLink) string {
	if !link.MaxSpeed.Available() {
		return pcieFieldText(link.MaxSpeed)
	}
	if !link.MaxWidth.Available() {
		return pcieFieldText(link.MaxWidth)
	}
	return capabilityLinkText(link)
}

func pcieNegotiatedText(link PCIeLink) string {
	if link.CurrentWidth.Available() && link.currentWidthLanes == 0 {
		return "down"
	}
	if !link.CurrentSpeed.Available() {
		return pcieFieldText(link.CurrentSpeed)
	}
	if !link.CurrentWidth.Available() {
		return pcieFieldText(link.CurrentWidth)
	}
	return negotiatedLinkText(link)
}

func pcieDeltaText(class PCIeAERClass) string {
	if class.Delta != nil && class.DeltaState == aerDeltaOK {
		return fmt.Sprintf("%d (%s)", *class.Delta, class.Trend)
	}
	switch class.DeltaState {
	case aerDeltaBaseline, aerDeltaReset, aerDeltaUnavailable:
		return class.DeltaState
	default:
		return aerDeltaUnavailable
	}
}

func pcieAERUnavailable(aer PCIeAER) bool {
	return !aer.Correctable.Total.Available() && !aer.Fatal.Total.Available() && !aer.NonFatal.Total.Available()
}
