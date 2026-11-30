package hostbuild

import (
	"bytes"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Monitor of a Nix client's `--log-format internal-json` stream (§6).
//
// This is the pure record parser and stream state. The caller reads the
// client's stderr, splits it into lines (MaxRecordBytes), feeds each
// complete line to Record, kills the client when Record reports a new
// violation, keeps reading to EOF, and calls Finish. Status `crashed`
// (monitor panic) and `interrupted` (controller killed) are set by the
// caller, since only it can observe them.

// MaxRecordBytes is the longest accepted line, without its LF (§6).
const MaxRecordBytes = 1 << 20

// Activity types ([C] libutil/include/nix/util/logging.hh).
const (
	actUnknown        = 0
	actRealise        = 102
	actCopyPaths      = 103
	actBuilds         = 104
	actBuild          = 105
	actBuildWaiting   = 111
	maxVerbosityLevel = 7 // lvlVomit
)

// BuildClientActivities returns the activity types permitted in the build
// client's stream (§6). Any other type is a violation.
func BuildClientActivities() []int {
	return []int{actUnknown, actRealise, actCopyPaths, actBuilds, actBuild, actBuildWaiting}
}

// MonitorConfig selects what a stream may contain.
type MonitorConfig struct {
	// Activities is the allowlist of activity types; a start of any other
	// type is a violation. For the root registration client (§5.3) it is
	// the set K5 observes; until K5 is run, callers pass none, so any
	// activity is a violation (fail closed).
	Activities []int
	// Approved is the approved build set B (`.drv` paths). Only a build
	// start (type 105) of a derivation in Approved, on the local machine,
	// counts as a build start; any other build start is a violation and is
	// not counted. Empty for the registration client.
	Approved []string
	// CheckMissingList: the client prints its "will be built" list, which
	// must equal Approved exactly (§6). True for the build client.
	CheckMissingList bool
}

// StreamMonitor holds the state of one stream. Not safe for concurrent use.
type StreamMonitor struct {
	cfg       MonitorConfig
	allowed   map[int]bool
	approved  map[string]bool
	records   int
	invalid   string // first invalid record, "" if none
	violation string // first violation, "" if none

	open        map[uint64]int // started, not stopped: id → type
	buildStarts int            // approved build starts
	buildOpen   map[uint64]bool

	// Missing list (CheckMissingList): listWant is the announced count
	// while collecting, list the lines so far, listDone once complete.
	listWant     int
	list         []string
	listDone     bool
	listMismatch string
}

// NewStreamMonitor returns a monitor for one client stream.
func NewStreamMonitor(cfg MonitorConfig) *StreamMonitor {
	m := &StreamMonitor{
		cfg:       cfg,
		allowed:   map[int]bool{},
		approved:  map[string]bool{},
		open:      map[uint64]int{},
		buildOpen: map[uint64]bool{},
	}
	for _, a := range cfg.Activities {
		m.allowed[a] = true
	}
	for _, d := range cfg.Approved {
		m.approved[d] = true
	}
	return m
}

// Record processes one complete line (without its LF). It returns true if
// this record caused the stream's first violation (the caller kills the
// client and keeps reading). After the first invalid record the stream is
// invalid; later records are counted but not interpreted.
func (m *StreamMonitor) Record(line []byte) bool {
	m.records++
	if m.invalid != "" {
		return false
	}
	before := m.violation
	if err := m.record(line); err != nil {
		m.invalid = fmt.Sprintf("record %d: %v", m.records, err)
	}
	return before == "" && m.violation != ""
}

func (m *StreamMonitor) violate(format string, a ...any) {
	if m.violation == "" {
		m.violation = fmt.Sprintf("record %d: ", m.records) + fmt.Sprintf(format, a...)
	}
}

func (m *StreamMonitor) record(line []byte) error {
	if len(line) > MaxRecordBytes {
		return fmt.Errorf("line longer than %d bytes", MaxRecordBytes)
	}
	body, ok := bytes.CutPrefix(line, []byte("@nix "))
	if !ok {
		return fmt.Errorf("line without the @nix prefix")
	}
	v, err := strictDecode(body)
	if err != nil {
		return err
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("record is not an object")
	}
	if obj["action"] != "msg" {
		m.listInterrupted()
	}
	switch obj["action"] {
	case "msg":
		return m.msg(obj)
	case "start":
		return m.start(obj)
	case "stop":
		return m.stop(obj)
	case "result":
		return m.result(obj)
	}
	return fmt.Errorf("unknown action %v", obj["action"])
}

// msg: `{action, level, msg}` (log), or with `raw_msg, line, column, file`
// (an error, logEI; position fields may be null) ([C] logging.cc:284-321).
// Traces (show-trace) are not expected and are refused.
func (m *StreamMonitor) msg(obj map[string]any) error {
	plain := keysExactly(obj, "action", "level", "msg")
	if !plain && !keysExactly(obj, "action", "level", "msg", "raw_msg", "line", "column", "file") {
		return fmt.Errorf("msg record with unexpected keys %v", sortedKeys(obj))
	}
	if !validLevel(obj["level"]) {
		return fmt.Errorf("msg record with invalid level")
	}
	text, ok := obj["msg"].(string)
	if !ok {
		return fmt.Errorf("msg record without a string msg")
	}
	if !plain {
		if _, ok := obj["raw_msg"].(string); !ok {
			return fmt.Errorf("error record without a string raw_msg")
		}
		for _, k := range []string{"line", "column"} {
			if obj[k] != nil {
				if _, ok := jsonUint(obj[k]); !ok {
					return fmt.Errorf("error record with invalid %s", k)
				}
			}
		}
		if obj["file"] != nil {
			if _, ok := obj["file"].(string); !ok {
				return fmt.Errorf("error record with invalid file")
			}
		}
	}
	if m.cfg.CheckMissingList {
		m.missingListMsg(text)
	}
	return nil
}

// missingListMsg follows the client's "will be built" list, printed once
// before building as consecutive msg records ([C] nix-store.cc:169-170,
// libmain/shared.cc:61-110). It must equal Approved exactly; otherwise
// that is a violation (§6) and MissingListMatches is false.
func (m *StreamMonitor) missingListMsg(text string) {
	if m.listWant > 0 { // collecting
		m.list = append(m.list, text)
		if len(m.list) == m.listWant+1 {
			m.listWant = 0
			m.listDone = true
			set, err := parseMissingList(m.list)
			switch {
			case err != nil:
				m.mismatch("malformed missing list: %v", err)
			case !SameSet(set, m.cfg.Approved):
				m.mismatch("missing list %v differs from the approved build set", set)
			}
		}
		return
	}
	switch {
	case text == oneHeader || manyHeader.MatchString(text):
		if m.listDone {
			m.mismatch("a second missing list")
			return
		}
		n := 1
		if sm := manyHeader.FindStringSubmatch(text); sm != nil {
			v, err := strconv.Atoi(sm[1])
			if err != nil || v < 2 {
				m.mismatch("missing list header %q", text)
				return
			}
			n = v
		}
		m.listWant, m.list = n, []string{text}
	case isOtherMissingHeader(text):
		m.mismatch("client would fetch or can't build paths: %q", text)
	}
}

func (m *StreamMonitor) mismatch(format string, a ...any) {
	if m.listMismatch == "" {
		m.listMismatch = fmt.Sprintf(format, a...)
	}
	m.violate(format, a...)
}

// listInterrupted is called on every non-msg record.
func (m *StreamMonitor) listInterrupted() {
	if m.cfg.CheckMissingList && m.listWant > 0 {
		m.listWant = 0
		m.listDone = true
		m.mismatch("missing list interrupted after %d of its lines", len(m.list)-1)
	}
}

// start: `{action, id, level, type, text, parent}` plus `fields` when
// non-empty ([C] logging.cc:323-337).
func (m *StreamMonitor) start(obj map[string]any) error {
	withFields := keysExactly(obj, "action", "id", "level", "type", "text", "parent", "fields")
	if !withFields && !keysExactly(obj, "action", "id", "level", "type", "text", "parent") {
		return fmt.Errorf("start record with unexpected keys %v", sortedKeys(obj))
	}
	id, ok := jsonUint(obj["id"])
	if !ok || id == 0 {
		return fmt.Errorf("start record with invalid id")
	}
	if _, ok := jsonUint(obj["parent"]); !ok {
		return fmt.Errorf("start record with invalid parent")
	}
	if !validLevel(obj["level"]) {
		return fmt.Errorf("start record with invalid level")
	}
	typ, ok := jsonInt(obj["type"])
	if !ok {
		return fmt.Errorf("start record with invalid type")
	}
	if _, ok := obj["text"].(string); !ok {
		return fmt.Errorf("start record without a string text")
	}
	var fields []any
	if withFields {
		if fields, ok = obj["fields"].([]any); !ok || len(fields) == 0 || !validFields(fields) {
			return fmt.Errorf("start record with invalid fields")
		}
	}
	if _, dup := m.open[id]; dup {
		return fmt.Errorf("activity %d started twice", id)
	}
	m.open[id] = int(typ)

	if !m.allowed[int(typ)] {
		m.violate("activity type %d not permitted", typ)
	}
	if typ == actBuild {
		// fields: drvPath, machine, curRound, nrRounds
		// ([C] derivation-building-goal.cc:709-711, 889-891).
		if len(fields) != 4 {
			return fmt.Errorf("build start with %d fields, want 4", len(fields))
		}
		drv, ok1 := fields[0].(string)
		machine, ok2 := fields[1].(string)
		_, ok3 := jsonUint(fields[2])
		_, ok4 := jsonUint(fields[3])
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return fmt.Errorf("build start with invalid fields")
		}
		m.buildOpen[id] = true
		if m.cfg.CheckMissingList && !m.listDone && len(m.cfg.Approved) > 0 {
			m.listDone = true
			m.mismatch("build started before the client printed its missing list")
		}
		switch {
		case machine != "":
			m.violate("build of %s on remote machine %q", drv, machine)
		case !m.approved[drv]:
			m.violate("build start of %s, not in the approved build set", drv)
		default:
			m.buildStarts++
		}
	}
	return nil
}

// stop: `{action, id}` of a started activity.
func (m *StreamMonitor) stop(obj map[string]any) error {
	if !keysExactly(obj, "action", "id") {
		return fmt.Errorf("stop record with unexpected keys %v", sortedKeys(obj))
	}
	id, ok := jsonUint(obj["id"])
	if !ok {
		return fmt.Errorf("stop record with invalid id")
	}
	if _, ok := m.open[id]; !ok {
		return fmt.Errorf("stop of activity %d, which is not running", id)
	}
	delete(m.open, id)
	delete(m.buildOpen, id)
	return nil
}

// result: `{action, id, type}` plus `fields` when non-empty
// ([C] logging.cc:347-355), for a running activity.
func (m *StreamMonitor) result(obj map[string]any) error {
	withFields := keysExactly(obj, "action", "id", "type", "fields")
	if !withFields && !keysExactly(obj, "action", "id", "type") {
		return fmt.Errorf("result record with unexpected keys %v", sortedKeys(obj))
	}
	id, ok := jsonUint(obj["id"])
	if !ok {
		return fmt.Errorf("result record with invalid id")
	}
	if _, ok := jsonInt(obj["type"]); !ok {
		return fmt.Errorf("result record with invalid type")
	}
	if withFields {
		if f, ok := obj["fields"].([]any); !ok || len(f) == 0 || !validFields(f) {
			return fmt.Errorf("result record with invalid fields")
		}
	}
	if _, ok := m.open[id]; !ok {
		return fmt.Errorf("result for activity %d, which is not running", id)
	}
	return nil
}

func validLevel(v any) bool {
	l, ok := jsonUint(v)
	return ok && l <= maxVerbosityLevel
}

// validFields: each field is a string or an integer (Logger::Field).
func validFields(fields []any) bool {
	for _, f := range fields {
		if _, ok := f.(string); ok {
			continue
		}
		if _, ok := jsonInt(f); ok {
			continue
		}
		if _, ok := jsonUint(f); ok {
			continue
		}
		return false
	}
	return true
}

func sortedKeys(obj map[string]any) []string {
	k := make([]string, 0, len(obj))
	for key := range obj {
		k = append(k, key)
	}
	sort.Strings(k)
	return k
}

// StreamEnd is how the stream ended, as observed by the caller.
type StreamEnd struct {
	// EOF: the stream reached end of file after the client was reaped.
	EOF bool
	// LastLineComplete: the final bytes before EOF ended in LF (no partial
	// line was left over).
	LastLineComplete bool
}

// Finish returns the monitor's evidence (§2 `monitor`) for a stream that
// ended as described. EvidenceSha256 (of the raw stream) is filled by the
// caller. Status is `invalid` if any record was invalid, `incomplete` if
// the stream did not reach EOF with a complete last line, otherwise
// `complete`. A violation is reported independently of the status.
func (m *StreamMonitor) Finish(end StreamEnd) Monitor {
	unbalanced := len(m.buildOpen)
	starts := m.buildStarts
	mon := Monitor{
		Records:          m.records,
		BuildStarts:      &starts,
		UnbalancedStarts: &unbalanced,
		Violation:        m.violation,
	}
	switch {
	case m.invalid != "":
		mon.Status = MonitorInvalid
	case !end.EOF || !end.LastLineComplete:
		mon.Status = MonitorIncomplete
	default:
		mon.Status = MonitorComplete
	}
	if m.cfg.CheckMissingList {
		switch {
		case m.listWant > 0:
			m.mismatch("stream ended inside the missing list")
		case !m.listDone && len(m.cfg.Approved) > 0:
			m.mismatch("the client printed no missing list")
		}
		mon.Violation = m.violation
	}
	matches := m.listMismatch == ""
	mon.MissingListMatches = &matches
	return mon
}

// Invalid returns the first invalid record's description, or "".
func (m *StreamMonitor) Invalid() string { return m.invalid }

// isOtherMissingHeader: printMissing's substitution and unknown sections.
func isOtherMissingHeader(s string) bool {
	return strings.HasPrefix(s, "this path will be fetched") ||
		(strings.HasPrefix(s, "these ") && strings.Contains(s, " paths will be fetched")) ||
		strings.HasPrefix(s, "don't know how to build these paths")
}
