// Package buildjournal is the host build journal (host-build-design-addendum
// §12; encoding host-lifecycle.md §12.2–12.3): an append-only, hash-chained
// record of every step of one build, anchored to its registration.json.
//
// One record per line: `<body> SP sha256:<hex> LF`. The body is canonical
// JSON with keys seq, prev, at, bootId, type, step, attempt, payload (payload
// keys sorted), integers only. A record is durable when its fsync returns;
// head.json ({seq, hash}) is then replaced atomically, and a record beyond
// head.json found at Open is adopted by RepairHead (R-S slice 4). Recovery verifies the
// whole file: a torn tail (nothing valid after the first invalid line) is
// quarantined and truncated; an invalid line followed by valid ones marks
// the journal corrupt, and nothing is ever appended to a corrupt journal.
package buildjournal

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/letthemplay/Strata/internal/faultpoint"
)

// RegistrationSchema is the schema of registration.json.
const RegistrationSchema = "strata-host-build-registration/1"

// File names in a build directory (§12.1).
const (
	RegistrationFile = "registration.json"
	JournalFile      = "journal"
	HeadFile         = "head.json"
)

// Registration is the build's immutable anchor (§12.1): the exact build
// identity (§3), written once at admission. Identity, RequesterUID,
// ControllerInvocation and StrataVersion are written by the controller
// integration (5b-7); test drivers of earlier stages write only the root
// lifecycle's fields.
type Registration struct {
	Schema    string `json:"schema"`
	BuildID   string `json:"buildId"`
	OutPath   string `json:"outPath"`
	NixClient string `json:"nixClient"`
	CreatedAt int64  `json:"createdAt"`

	Identity             *Identity `json:"identity,omitempty"`
	RequesterUID         *int64    `json:"requesterUid,omitempty"`
	ControllerInvocation string    `json:"controllerInvocation,omitempty"`
	StrataVersion        string    `json:"strataVersion,omitempty"`
}

// Identity is the exact build identity of §3: the source, the node and
// attribute evaluated, the controller's target epoch and generation at
// admission, the evaluated derivation and output, and the Nix executable
// that evaluated them (N48).
type Identity struct {
	Repository       string `json:"repository"`
	Branch           string `json:"branch"`
	Pinned           bool   `json:"pinned"`
	Commit           string `json:"commit"`
	Tree             string `json:"tree"`
	FlakeLock        string `json:"flakeLock"`
	Node             string `json:"node"`
	EvaluationTarget string `json:"evaluationTarget"`
	TargetEpoch      string `json:"targetEpoch"`
	TargetGeneration uint64 `json:"targetGeneration"`
	DrvPath          string `json:"drvPath"`
	OutPath          string `json:"outPath"`
	EvaluationClient string `json:"evaluationClient"`
}

// knownType reports whether t is a record type of §12.2. Anything else is
// invalid.
func knownType(t string) bool {
	switch t {
	case "ADMITTED", "STATE", "PLAN", "ROOT_INTENT", "ROOT_CREATED", "ROOT_FAILED", "DRYRUN",
		"FINAL_CHECK", "GATE", "GATE_RELEASED", "MONITOR", "CLIENT_EXIT", "PATH_B", "EVIDENCE",
		"TERMINAL", "ROOTS_RELEASE_INTENT", "ROOTS_RELEASED", "ROOT_REREGISTERED", "ROOT_MISSING",
		"ROOT_TARGET_INVALID", "ROOT_MISMATCH", "RESOLVE_REFUSED", "RESOLVE_INTERRUPTED", "RESOLUTION", "ROOT_RECOVERED",
		"ROOT_RECOVERY_REFUSED", "RECOVERY", "TMP_CLEANUP", "NOOP":
		return true
	}
	return false
}

// Record is one journal record. Payload values are strings, booleans,
// integers (int64) or lists of strings.
type Record struct {
	Seq     int64
	Prev    string
	At      int64 // Unix nanoseconds
	BootID  string
	Type    string
	Step    string
	Attempt int64
	Payload map[string]any
	Hash    string
}

// Str returns a string payload value ("" if absent or not a string).
func (r Record) Str(k string) string {
	s, _ := r.Payload[k].(string)
	return s
}

// Strs returns a string-list payload value.
func (r Record) Strs(k string) []string {
	s, _ := r.Payload[k].([]string)
	return s
}

// Bool returns a boolean payload value.
func (r Record) Bool(k string) bool {
	b, _ := r.Payload[k].(bool)
	return b
}

// Errors.
var (
	ErrCorrupt   = errors.New("journal-corrupt")
	ErrSizeDrift = errors.New("journal size differs from the expected size; refusing to append")
	ErrPayload   = errors.New("invalid payload value")
)

// Verification describes what Open found.
type Verification struct {
	Records     int
	Quarantined string // quarantine file of a torn tail, "" if none
	Corrupt     string // reason, "" if not corrupt
}

// Journal is an open build journal. Its methods are safe for concurrent
// use: mu is the per-build journal mutex jmu of §2.1/§12.2, a leaf lock
// (held only inside these methods; it takes no other lock).
type Journal struct {
	mu      sync.Mutex
	dir     string
	regHash string
	records []Record
	size    int64
	corrupt string
	// refused is why this object refuses every append (StateRefused), ""
	// if it doesn't. Set by an indeterminate outcome or a size drift;
	// never cleared and never persisted (outcome.go).
	refused string
	// headStale: head.json doesn't name the last record
	// (StateMetadataDegraded when found by Open: exactly one behind);
	// cleared by a successful head.json update or repair.
	headStale bool
	now       func() time.Time
	bootID    string
	// repairSyncHook, if non-nil, is called with the journal file
	// immediately before the repair's real fsync of it (j.mu held). Test
	// only (SetRepairSyncHookForTest, test binaries): nil in production. It
	// can't skip or replace the fsync, which always runs after it; a test
	// uses it to see when the fsync is reached and to make the real
	// fsync(2) fail.
	repairSyncHook func(f *os.File)
	// ident is the journal file's identity (device and inode) as Create
	// made it or Open read it: an append writes only to a regular file
	// with this identity (R-S slice 5a). nil if Open found no regular
	// file there: every append is then refused.
	ident os.FileInfo
	// appendHooks, if non-nil, are test seams on the record write and the
	// failed-append cleanup (SetAppendHooksForTest, test binaries only;
	// nil in production).
	appendHooks *appendHooks
}

// Dir returns the build directory.
func (j *Journal) Dir() string { return j.dir }

// Records returns the verified records.
func (j *Journal) Records() []Record {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]Record(nil), j.records...)
}

// Corrupt returns the corruption reason, or "".
func (j *Journal) Corrupt() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.corrupt
}

// Registration reads the build's registration.
func (j *Journal) Registration() (Registration, error) {
	return readRegistration(j.dir)
}

var buildIDPattern = regexp.MustCompile(`^hb-[0-9]{8}T[0-9]{6}Z-[0-9a-f]{6}$`)

// Create creates a build directory with its registration and an empty
// journal. dir must not exist.
func Create(dir string, reg Registration, now func() time.Time, bootID string) (*Journal, error) {
	reg.Schema = RegistrationSchema
	if !buildIDPattern.MatchString(reg.BuildID) || filepath.Base(dir) != reg.BuildID {
		return nil, fmt.Errorf("build directory %s does not match build ID %q", dir, reg.BuildID)
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return nil, fmt.Errorf("creating %s: %w", filepath.Dir(dir), err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, fmt.Errorf("creating %s: %w", dir, err)
	}
	b, err := json.Marshal(reg)
	if err != nil {
		return nil, fmt.Errorf("encoding registration: %w", err)
	}
	if err := writeAtomic(dir, RegistrationFile, b); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, JournalFile), os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600) //nolint:gosec // build directory
	if err != nil {
		return nil, fmt.Errorf("creating journal: %w", err)
	}
	ident, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("stat journal: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("fsync journal: %w", err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("closing journal: %w", err)
	}
	if err := syncDir(dir); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(b)
	return &Journal{dir: dir, regHash: hex.EncodeToString(sum[:]), now: now, bootID: bootID, ident: ident}, nil
}

func readRegistration(dir string) (Registration, error) {
	b, err := os.ReadFile(filepath.Join(dir, RegistrationFile)) //nolint:gosec // build directory
	if err != nil {
		return Registration{}, fmt.Errorf("reading registration: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var reg Registration
	if err := dec.Decode(&reg); err != nil || reg.Schema != RegistrationSchema || !buildIDPattern.MatchString(reg.BuildID) {
		return Registration{}, fmt.Errorf("registration.json is invalid")
	}
	if reg.Identity != nil && reg.Identity.OutPath != reg.OutPath {
		return Registration{}, fmt.Errorf("registration.json is invalid: the identity's output is not the registered output")
	}
	return reg, nil
}

// Open verifies a build's journal from the start (§12.3).
func Open(dir string, now func() time.Time, bootID string) (*Journal, Verification, error) {
	regBytes, err := os.ReadFile(filepath.Join(dir, RegistrationFile)) //nolint:gosec // build directory
	if err != nil {
		return nil, Verification{}, fmt.Errorf("reading registration: %w", err)
	}
	reg, err := readRegistration(dir)
	if err != nil {
		return nil, Verification{}, err
	}
	if filepath.Base(dir) != reg.BuildID {
		return nil, Verification{}, fmt.Errorf("registration is for %s, not %s", reg.BuildID, filepath.Base(dir))
	}
	sum := sha256.Sum256(regBytes)
	j := &Journal{dir: dir, regHash: hex.EncodeToString(sum[:]), now: now, bootID: bootID}
	path := filepath.Join(dir, JournalFile)
	data, err := os.ReadFile(path) //nolint:gosec // build directory
	if err != nil {
		return nil, Verification{}, fmt.Errorf("reading journal: %w", err)
	}
	var v Verification
	prev, off := j.regHash, 0
	for off < len(data) {
		nl := bytes.IndexByte(data[off:], '\n')
		var rec Record
		var perr error
		if nl < 0 {
			perr = errors.New("no final newline")
		} else {
			rec, perr = parseLine(data[off:off+nl], int64(len(j.records)+1), prev)
		}
		if perr != nil {
			if validAfter(data, off) {
				j.corrupt = fmt.Sprintf("invalid record at offset %d (%v) followed by valid records", off, perr)
				v.Corrupt = j.corrupt
				v.Records = len(j.records)
				return j, v, nil
			}
			q, err := quarantine(dir, data[off:], now)
			if err != nil {
				return nil, v, err
			}
			if err := truncate(path, int64(off)); err != nil {
				return nil, v, err
			}
			v.Quarantined = q
			data = data[:off]
			break
		}
		j.records = append(j.records, rec)
		prev = rec.Hash
		off += nl + 1
	}
	j.size = int64(len(data))
	if fi, err := os.Lstat(path); err == nil && fi.Mode().IsRegular() {
		j.ident = fi // anything else (a symlink, a device): appends refused
	}
	v.Records = len(j.records)
	reason, stale := j.checkHead()
	if reason != "" {
		j.corrupt = reason
		v.Corrupt = reason
	}
	j.headStale = stale && reason == ""
	return j, v, nil
}

// validAfter reports whether any complete line after the one at off is a
// record whose own hash verifies (chain position aside).
func validAfter(data []byte, off int) bool {
	nl := bytes.IndexByte(data[off:], '\n')
	if nl < 0 {
		return false
	}
	for _, l := range bytes.Split(data[off+nl+1:], []byte("\n")) {
		if len(l) == 0 {
			continue
		}
		if body, hash, ok := splitLine(l); ok && sha(body) == hash {
			return true
		}
	}
	return false
}

// checkHead verifies head.json against the records: a corruption reason,
// or "" with stale set when head.json is exactly one record behind (or
// missing with exactly one record), which Open accepts.
func (j *Journal) checkHead() (reason string, stale bool) {
	b, err := os.ReadFile(filepath.Join(j.dir, HeadFile))
	n := int64(len(j.records))
	if errors.Is(err, os.ErrNotExist) {
		if n <= 1 {
			return "", n == 1 // head lags by at most one record
		}
		return "head.json is missing", false
	}
	if err != nil {
		return "head.json can't be read", false
	}
	var h struct {
		Seq  int64  `json:"seq"`
		Hash string `json:"hash"`
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&h); err != nil {
		return "head.json is invalid", false
	}
	switch {
	case h.Seq > n:
		return fmt.Sprintf("head.json names record %d, beyond the last valid record %d (lost records)", h.Seq, n), false
	case h.Seq < n-1:
		return fmt.Sprintf("head.json names record %d, more than one behind %d", h.Seq, n), false
	case h.Seq >= 1 && j.records[h.Seq-1].Hash != h.Hash:
		return "head.json hash differs from its record", false
	}
	return "", h.Seq == n-1
}

var hashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func splitLine(l []byte) ([]byte, string, bool) {
	i := bytes.LastIndex(l, []byte(" sha256:"))
	if i < 0 {
		return nil, "", false
	}
	h := string(l[i+len(" sha256:"):])
	return l[:i], h, hashPattern.MatchString(h)
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

type wireRecord struct {
	Seq     int64          `json:"seq"`
	Prev    string         `json:"prev"`
	At      int64          `json:"at"`
	BootID  string         `json:"bootId"`
	Type    string         `json:"type"`
	Step    string         `json:"step"`
	Attempt int64          `json:"attempt"`
	Payload map[string]any `json:"payload"`
}

func parseLine(l []byte, seq int64, prev string) (Record, error) {
	body, hash, ok := splitLine(l)
	if !ok {
		return Record{}, errors.New("not `<body> sha256:<hex>`")
	}
	if sha(body) != hash {
		return Record{}, errors.New("hash mismatch")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	var w wireRecord
	if err := dec.Decode(&w); err != nil {
		return Record{}, fmt.Errorf("body: %w", err)
	}
	payload, err := normalise(w.Payload)
	if err != nil {
		return Record{}, err
	}
	rec := Record{
		Seq: w.Seq, Prev: w.Prev, At: w.At, BootID: w.BootID, Type: w.Type, Step: w.Step,
		Attempt: w.Attempt, Payload: payload, Hash: hash,
	}
	canon, err := encodeBody(rec)
	if err != nil || !bytes.Equal(canon, body) {
		return Record{}, errors.New("body is not canonical")
	}
	switch {
	case rec.Seq != seq:
		return Record{}, fmt.Errorf("seq %d, want %d", rec.Seq, seq)
	case rec.Prev != prev:
		return Record{}, errors.New("prev does not continue the chain")
	case !knownType(rec.Type):
		return Record{}, fmt.Errorf("unknown record type %q", rec.Type)
	}
	return rec, nil
}

func normalise(p map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(p))
	for k, v := range p {
		switch x := v.(type) {
		case string, bool:
			out[k] = x
		case json.Number:
			i, err := strconv.ParseInt(x.String(), 10, 64)
			if err != nil {
				return nil, fmt.Errorf("%w: %s is not an integer", ErrPayload, k)
			}
			out[k] = i
		case []any:
			ss := make([]string, len(x))
			for i, e := range x {
				s, ok := e.(string)
				if !ok {
					return nil, fmt.Errorf("%w: %s", ErrPayload, k)
				}
				ss[i] = s
			}
			out[k] = ss
		default:
			return nil, fmt.Errorf("%w: %s", ErrPayload, k)
		}
	}
	return out, nil
}

func checkPayload(p map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(p))
	for k, v := range p {
		switch x := v.(type) {
		case string, bool, int64:
			out[k] = x
		case int:
			out[k] = int64(x)
		case []string:
			out[k] = append([]string{}, x...)
		default:
			return nil, fmt.Errorf("%w: %s has type %T", ErrPayload, k, v)
		}
	}
	return out, nil
}

// encodeBody is the one encoder (§12.2).
func encodeBody(r Record) ([]byte, error) {
	keys := make([]string, 0, len(r.Payload))
	for k := range r.Payload {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var p strings.Builder
	p.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			p.WriteByte(',')
		}
		kb, _ := json.Marshal(k)
		vb, err := json.Marshal(r.Payload[k])
		if err != nil {
			return nil, fmt.Errorf("encoding payload: %w", err)
		}
		p.Write(kb)
		p.WriteByte(':')
		p.Write(vb)
	}
	p.WriteByte('}')
	str := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	return []byte(fmt.Sprintf(`{"seq":%d,"prev":%s,"at":%d,"bootId":%s,"type":%s,"step":%s,"attempt":%d,"payload":%s}`,
		r.Seq, str(r.Prev), r.At, str(r.BootID), str(r.Type), str(r.Step), r.Attempt, p.String())), nil
}

// Append durably appends one record (§12.2) and classifies the attempt
// (outcome.go). The sequence, R-S slice 4:
//
//  1. validation (journal state, type, payload, encoding); nothing written;
//  2. repair before append: if head.json lags (StateMetadataDegraded),
//     RepairHead's repair runs first; if it fails, nothing of this record
//     is written and the journal is refused (OutcomeRefused);
//  3. the record's write, then 4. its fsync: the record's durability
//     point (§12.2). From here the record is part of the journal: never
//     rewritten, never written again, adopted by a later Open;
//  5. head.json's update (temporary file write, fsync, close, rename,
//     directory fsync); if it fails, 6. one synchronous repair (as
//     RepairHead: the file verified against the validated records, the
//     journal fsynced, head.json written the same way);
//  7. the return: OutcomeCommitted (the record, nil) only when steps 4 and
//     5, or 4 and 6, succeeded: the record is durable and head.json
//     durably names it.
//
// Every other outcome is an *AppendError:
//
//   - OutcomeRefused, nothing of this record written: the journal is
//     corrupt, refused earlier, its file's size differs from the expected
//     size, or the repair before the append failed (the last two refuse it
//     from now on).
//   - OutcomeNotCommitted, nothing written, the journal unchanged: an
//     unknown type, an invalid payload, an encoding error, the file
//     couldn't be opened or stat'ed, or a test fault before the write.
//   - OutcomeIndeterminate, the journal refused from now on: the write or
//     the fsync failed (bytes may be in the file), or head.json's update
//     and its synchronous repair both failed after the fsync (Durable: the
//     record is durable and returned; head.json is not known to name it).
//
// A COMMITTED Append always leaves the journal StateUsable: no caller
// receives COMMITTED while head.json lags.
func (j *Journal) Append(typ, step string, attempt int64, payload map[string]any) (Record, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.writableLocked(typ); err != nil {
		return Record{}, err
	}
	seq := int64(len(j.records) + 1)
	fail := func(o Outcome, stage string, cause error) *AppendError {
		if o == OutcomeIndeterminate || o == OutcomeRefused {
			j.refuseLocked(fmt.Sprintf("%s append of %s (seq %d) at %s: %v", o, typ, seq, stage, cause))
		}
		return &AppendError{Outcome: o, Type: typ, Seq: seq, Stage: stage, Cause: cause}
	}
	if !knownType(typ) {
		return Record{}, fail(OutcomeNotCommitted, "validate", fmt.Errorf("unknown record type %q", typ))
	}
	p, err := checkPayload(payload)
	if err != nil {
		return Record{}, fail(OutcomeNotCommitted, "validate", err)
	}
	prev := j.regHash
	if n := len(j.records); n > 0 {
		prev = j.records[n-1].Hash
	}
	rec := Record{
		Seq: seq, Prev: prev, At: j.now().UnixNano(), BootID: j.bootID,
		Type: typ, Step: step, Attempt: attempt, Payload: p,
	}
	body, err := encodeBody(rec)
	if err != nil {
		return Record{}, fail(OutcomeNotCommitted, "validate", err)
	}
	rec.Hash = sha(body)
	line := append(append(body, []byte(" sha256:"+rec.Hash)...), '\n')

	if err := fault(j.dir, typ, FaultBeforeWrite); err != nil {
		return Record{}, fail(OutcomeNotCommitted, "validate", err)
	}
	if j.headStale {
		// Repair before append (R-S slice 4): no record is written while
		// head.json lags; a failed repair refuses the journal.
		if err := j.repairLocked(); err != nil {
			return Record{}, fail(OutcomeRefused, "repair", fmt.Errorf("head.json repair before the append: %w", err))
		}
	}
	// One read-write descriptor for the write, its fsync and, should
	// either fail, the cleanup (R-S slice 5a). O_NOFOLLOW: a symlink is
	// never written through.
	path := filepath.Join(j.dir, JournalFile)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND|syscall.O_NOFOLLOW, 0) //nolint:gosec // build directory
	if errors.Is(err, syscall.ELOOP) {
		return Record{}, fail(OutcomeRefused, "open", fmt.Errorf("the journal is a symbolic link: %w", err))
	}
	if err != nil {
		return Record{}, fail(OutcomeNotCommitted, "open", fmt.Errorf("opening journal: %w", err))
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return Record{}, fail(OutcomeRefused, "stat", fmt.Errorf("stat journal: %w", err))
	}
	if err := j.sameJournal(st); err != nil {
		return Record{}, fail(OutcomeRefused, "identity", err)
	}
	if st.Size() != j.size {
		return Record{}, fail(OutcomeRefused, "size", ErrSizeDrift)
	}
	s0 := j.size
	// Fault-injection builds only (R-S slice 5b): a configured cleanup
	// crash point for this record type makes its write ("write": half the
	// line written for real, then an error) or its fsync ("fsync": not
	// called, an error) fail, so the cleanup runs to that point and the
	// process is killed there. faultpoint.Enabled is a constant false in
	// production builds: this is dead code there.
	trigger := ""
	if faultpoint.Enabled {
		trigger = cleanupCrashTrigger(typ)
	}
	faultpoint.Hit("journal-before-write:" + typ)
	if faultpoint.Is("journal-torn:" + typ) {
		_, _ = f.Write(line[:len(line)/2])
		_ = f.Sync()
		faultpoint.Hit("journal-torn:" + typ)
	}
	var n int
	switch h := j.appendHooks; {
	case trigger == "write":
		n, err = f.Write(line[:len(line)/2])
		if err == nil {
			err = errCrashTrigger
		}
	case h != nil && h.write != nil:
		n, err = h.write(f, line) // test only (SetAppendHooksForTest)
	default:
		n, err = f.Write(line)
	}
	if err != nil {
		return Record{}, j.failedAppend(f, typ, s0, line, n, "write", fmt.Errorf("writing journal: %w", err), fail)
	}
	faultpoint.Hit("journal-after-write:" + typ)
	err = fault(j.dir, typ, FaultRecordFsync) // test only: the record written, its fsync failing
	if err == nil && trigger == "fsync" {
		err = errCrashTrigger
	}
	if err == nil {
		err = f.Sync()
	}
	if err != nil {
		return Record{}, j.failedAppend(f, typ, s0, line, len(line), "fsync", fmt.Errorf("fsync journal: %w", err), fail)
	}
	// Durability point (§12.2): the record is durable and part of the
	// journal; head.json lags until it is updated.
	j.size += int64(len(line))
	j.records = append(j.records, rec)
	j.headStale = true
	faultpoint.Hit("journal-after-fsync:" + typ)
	if err := fault(j.dir, typ, FaultAfterCommit); err != nil {
		e := fail(OutcomeIndeterminate, "head", err)
		e.Durable = true
		return rec, e
	}
	if err := j.writeHead("head", rec); err != nil {
		// One synchronous repair; COMMITTED only if it succeeds.
		if rerr := j.repairLocked(); rerr != nil {
			e := fail(OutcomeIndeterminate, "head", fmt.Errorf("%w; synchronous repair: %w", err, rerr))
			e.Durable = true
			return rec, e
		}
	}
	j.headStale = false
	return rec, nil
}

// sameJournal checks that fi (an fstat of the descriptor about to be
// written, or being cleaned up) is a regular file and the journal file
// this object verified (same device and inode).
func (j *Journal) sameJournal(fi os.FileInfo) error {
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("the journal is not a regular file (%s)", fi.Mode().Type())
	}
	if j.ident == nil || !os.SameFile(fi, j.ident) {
		return errors.New("the journal file is not the one this object verified (identity changed)")
	}
	return nil
}

// failedAppend is an append whose record write or record fsync failed
// (stage "write" or "fsync", cause its error), before the record's
// durability point (R-S slice 5a). n is how many bytes the write reported
// (len(line) after an fsync error). It returns NOT_COMMITTED, the journal
// usable, only if cleanupLocked proves the attempted bytes absent; every
// other result is INDETERMINATE and refuses the journal. j.records,
// j.size and head.json are never changed here.
func (j *Journal) failedAppend(f *os.File, typ string, s0 int64, line []byte, n int, stage string, cause error, fail func(Outcome, string, error) *AppendError) *AppendError {
	seq := int64(len(j.records) + 1)
	q, cstage, err := j.cleanupLocked(f, typ, s0, line, n, stage, seq)
	if err != nil {
		e := fail(OutcomeIndeterminate, stage, fmt.Errorf("%w; cleanup failed at %s: %w", cause, cstage, err))
		e.Cleanup = "failed at " + cstage
		e.Quarantine = q
		return e
	}
	e := fail(OutcomeNotCommitted, stage, cause)
	e.Cleanup = "verified"
	e.Quarantine = q
	return e
}

// cleanupLocked removes the bytes of a failed append, and only them,
// proving the append absent (R-S slice 5a; j.mu held, the controller's
// owner lock held by its caller, f the append's own read-write
// descriptor):
//
//  1. fstat: still a regular file, the same journal file, of exactly the
//     size the attempt can have produced (s0+n after a write error,
//     s0+len(line) after an fsync error);
//  2. read back [s0, s1) through f; the bytes must be exactly line's
//     prefix of that length;
//  3. if any: a forensic copy (journal.append-<seq>-<ns>.quarantine,
//     created exclusively, mode 0600), written, fsynced, closed, and the
//     directory fsynced: the copy is durable before anything is removed;
//  4. truncate f to exactly s0, then fsync f (also when nothing was
//     written: the verification fsync);
//  5. fstat again: size s0, the same file; and the bytes below s0 are
//     exactly the validated records.
//
// Any error or inconsistency returns the stage it stopped at (and the
// quarantine file, if made); nothing below s0 is ever written and nothing
// is truncated unless steps 1–3 succeeded. The forensic copy is evidence
// only: no code reads it, and it never decides anything about the
// journal.
func (j *Journal) cleanupLocked(f *os.File, typ string, s0 int64, line []byte, n int, stage string, seq int64) (quarantine, cstage string, err error) {
	step := func(name string, fd *os.File) error {
		cstage = name
		if h := j.appendHooks; h != nil && h.stage != nil {
			h.stage(name, fd)
		}
		return fault(j.dir, typ, name)
	}
	// Crash points (fault-injection builds only; no-ops otherwise), R-S
	// slice 5b: journal-cleanup-<point>:<typ> after a record fsync error,
	// journal-wcleanup-<point>:<typ> after a record write error, each
	// immediately after the operation it names.
	pt := func(point string) string { return cleanupCrashPoint(stage, point, typ) }
	faultpoint.Hit(pt("begin"))
	// 1. What the file is now.
	if err := step(FaultCleanupStat, f); err != nil {
		return "", cstage, err
	}
	st, err := f.Stat()
	if err != nil {
		return "", cstage, fmt.Errorf("stat journal: %w", err)
	}
	if err := j.sameJournal(st); err != nil {
		return "", cstage, err
	}
	if n < 0 || n > len(line) {
		return "", cstage, fmt.Errorf("the write reported %d bytes of %d", n, len(line))
	}
	want := s0 + int64(n)
	if stage == "fsync" {
		want = s0 + int64(len(line))
	}
	s1 := st.Size()
	if s1 != want {
		return "", cstage, fmt.Errorf("the journal is %d bytes; the attempt can only have made it %d", s1, want)
	}
	faultpoint.Hit(pt("after-stat"))
	k := int(s1 - s0)
	// 2. Exactly the attempted bytes.
	if err := step(FaultCleanupRead, f); err != nil {
		return "", cstage, err
	}
	got := make([]byte, k)
	if k > 0 {
		m, err := f.ReadAt(got, s0)
		if m != k {
			return "", cstage, fmt.Errorf("read back %d of %d bytes: %w", m, k, err)
		}
	}
	if !bytes.Equal(got, line[:k]) {
		return "", cstage, errors.New("the bytes after the journal's end are not the attempted record")
	}
	faultpoint.Hit(pt("after-read"))
	// 3. A durable forensic copy before anything is removed.
	if k > 0 {
		quarantine, err = j.quarantineAppend(seq, got, step, pt)
		if err != nil {
			return quarantine, cstage, err
		}
	}
	// 4. Remove them, durably.
	if err := step(FaultCleanupTruncate, f); err != nil {
		return quarantine, cstage, err
	}
	if err := f.Truncate(s0); err != nil {
		return quarantine, cstage, fmt.Errorf("truncating journal: %w", err)
	}
	faultpoint.Hit(pt("after-truncate"))
	if err := step(FaultCleanupFsync, f); err != nil {
		return quarantine, cstage, err
	}
	if err := f.Sync(); err != nil {
		return quarantine, cstage, fmt.Errorf("fsync journal: %w", err)
	}
	faultpoint.Hit(pt("after-truncate-fsync"))
	// 5. The journal is exactly the validated records again.
	if err := step(FaultCleanupVerify, f); err != nil {
		return quarantine, cstage, err
	}
	st, err = f.Stat()
	if err != nil {
		return quarantine, cstage, fmt.Errorf("stat journal: %w", err)
	}
	if err := j.sameJournal(st); err != nil {
		return quarantine, cstage, err
	}
	if st.Size() != s0 {
		return quarantine, cstage, fmt.Errorf("the journal is %d bytes after truncation, not %d", st.Size(), s0)
	}
	var w bytes.Buffer
	for _, r := range j.records {
		l, err := encodeLine(r)
		if err != nil {
			return quarantine, cstage, err
		}
		w.Write(l)
	}
	if int64(w.Len()) != s0 {
		return quarantine, cstage, fmt.Errorf("validated records are %d bytes, expected %d", w.Len(), s0)
	}
	below := make([]byte, s0)
	if m, err := f.ReadAt(below, 0); int64(m) != s0 {
		return quarantine, cstage, fmt.Errorf("read back %d of %d bytes: %w", m, s0, err)
	}
	if !bytes.Equal(below, w.Bytes()) {
		return quarantine, cstage, errors.New("the journal's bytes differ from the validated records")
	}
	faultpoint.Hit(pt("after-verify"))
	return quarantine, "", nil
}

// errCrashTrigger is the failure a cleanup crash point's trigger injects
// (fault-injection builds only).
var errCrashTrigger = errors.New("injected for a cleanup crash point (fault-injection build)")

// cleanupCrashPoint names a failed-append cleanup crash point (R-S slice
// 5b): stage is the failed operation ("fsync" or "write").
func cleanupCrashPoint(stage, point, typ string) string {
	p := "journal-cleanup-"
	if stage == "write" {
		p = "journal-wcleanup-"
	}
	return p + point + ":" + typ
}

// cleanupCrashTrigger reports which failure ("fsync", "write" or none) the
// configured fault point needs for typ: a cleanup crash point is reached
// only after the record's write or fsync fails. Called only in
// fault-injection builds.
func cleanupCrashTrigger(typ string) string {
	for _, p := range [...]string{
		"begin", "after-stat", "after-read",
		"after-quarantine-create", "quarantine-partial", "after-quarantine-write",
		"after-quarantine-fsync", "after-quarantine-close", "after-quarantine-dirsync",
		"after-truncate", "after-truncate-fsync", "after-verify",
	} {
		for _, stage := range [...]string{"fsync", "write"} {
			if faultpoint.Is(cleanupCrashPoint(stage, p, typ)) {
				return stage
			}
		}
	}
	return ""
}

// quarantineAppend makes the durable forensic copy of a failed append's
// bytes (cleanupLocked step 3): created exclusively (never over an
// existing file), mode 0600, written, fsynced, closed, then the build
// directory fsynced. It returns the file's name, also when a later step
// failed (the file then exists, possibly incomplete).
func (j *Journal) quarantineAppend(seq int64, b []byte, step func(string, *os.File) error, pt func(string) string) (string, error) {
	name := fmt.Sprintf("journal.append-%d-%d.quarantine", seq, j.now().UnixNano())
	if err := step(FaultQuarantineCreate, nil); err != nil {
		return "", err
	}
	q, err := os.OpenFile(filepath.Join(j.dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600) //nolint:gosec // build directory
	if err != nil {
		return "", fmt.Errorf("creating quarantine: %w", err)
	}
	faultpoint.Hit(pt("after-quarantine-create"))
	if err := step(FaultQuarantineWrite, q); err != nil {
		_ = q.Close()
		return name, err
	}
	if faultpoint.Is(pt("quarantine-partial")) {
		// Fault injection only: half the copy written and fsynced, then
		// the kill (the journal-torn precedent).
		_, _ = q.Write(b[:len(b)/2])
		_ = q.Sync()
		faultpoint.Hit(pt("quarantine-partial"))
	}
	if _, err := q.Write(b); err != nil {
		_ = q.Close()
		return name, fmt.Errorf("writing quarantine: %w", err)
	}
	faultpoint.Hit(pt("after-quarantine-write"))
	if err := step(FaultQuarantineFsync, q); err != nil {
		_ = q.Close()
		return name, err
	}
	if err := q.Sync(); err != nil {
		_ = q.Close()
		return name, fmt.Errorf("fsync quarantine: %w", err)
	}
	faultpoint.Hit(pt("after-quarantine-fsync"))
	if err := step(FaultQuarantineClose, q); err != nil {
		_ = q.Close()
		return name, err
	}
	if err := q.Close(); err != nil {
		return name, fmt.Errorf("closing quarantine: %w", err)
	}
	faultpoint.Hit(pt("after-quarantine-close"))
	d, err := os.Open(j.dir)
	if err != nil {
		return name, fmt.Errorf("opening %s: %w", j.dir, err)
	}
	defer func() { _ = d.Close() }()
	if err := step(FaultQuarantineDirSync, d); err != nil {
		return name, err
	}
	if err := d.Sync(); err != nil {
		return name, fmt.Errorf("fsync %s: %w", j.dir, err)
	}
	faultpoint.Hit(pt("after-quarantine-dirsync"))
	return name, nil
}

// RepairHead adopts the journal's last record into head.json when
// head.json lags (StateMetadataDegraded: Open found exactly one valid
// record beyond it, or none with one record), R-S slice 4. It returns nil
// exactly when the journal is StateUsable afterwards; nothing to repair
// (StateUsable) is nil, a refused or corrupt journal its OutcomeRefused
// error, having written nothing.
//
// The repair writes no record and changes no journal byte: it verifies
// that the journal file is exactly the records Open validated (size and
// every byte, re-encoded), fsyncs the journal file (the adopted record is
// durable before anything names it), then replaces head.json atomically
// (temporary file, fsync, rename, directory fsync) naming the last
// validated record, never a later one. If any step fails the journal is
// refused (OutcomeRefused, permanent for this object; a new Open retries
// the same repair). Idempotent: a crash at any point leaves head.json
// naming the previous or the last record, and the next Open repairs again
// or finds it current.
//
// Under the journal's mutex, as Append: no caller observes the journal
// during a repair, and no append runs while head.json lags.
func (j *Journal) RepairHead() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.writableLocked(""); err != nil {
		return err
	}
	if !j.headStale {
		return nil
	}
	if err := j.repairLocked(); err != nil {
		reason := fmt.Sprintf("head.json repair failed: %v", err)
		j.refuseLocked(reason)
		return &AppendError{Outcome: OutcomeRefused, Seq: int64(len(j.records) + 1), Stage: "repair", Cause: err}
	}
	return nil
}

// repairLocked is RepairHead's repair (j.mu held). On success head.json
// durably names the last validated record and headStale is cleared; on
// failure headStale stays set (the caller refuses the journal).
func (j *Journal) repairLocked() error {
	n := len(j.records)
	if n == 0 {
		return errors.New("no record to name")
	}
	last := j.records[n-1]
	if err := j.verifyFile(); err != nil {
		return err
	}
	f, err := os.Open(filepath.Join(j.dir, JournalFile))
	if err != nil {
		return fmt.Errorf("opening journal: %w", err)
	}
	defer func() { _ = f.Close() }()
	if err := fault(j.dir, last.Type, FaultRepairJournalFsync); err != nil {
		return err
	}
	if h := j.repairSyncHook; h != nil {
		h(f)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("fsync journal: %w", err)
	}
	faultpoint.Hit("journal-repair-after-fsync:" + last.Type)
	if err := j.writeHead("repair", last); err != nil {
		return err
	}
	j.headStale = false
	faultpoint.Hit("journal-repair-after-head:" + last.Type)
	return nil
}

// verifyFile checks that the journal file's bytes are exactly the
// validated records (their canonical encoding, in order): a repair never
// names a record that isn't in the file as validated.
func (j *Journal) verifyFile() error {
	var want bytes.Buffer
	for _, r := range j.records {
		l, err := encodeLine(r)
		if err != nil {
			return err
		}
		want.Write(l)
	}
	if int64(want.Len()) != j.size {
		return fmt.Errorf("validated records are %d bytes, expected %d", want.Len(), j.size)
	}
	got, err := os.ReadFile(filepath.Join(j.dir, JournalFile))
	if err != nil {
		return fmt.Errorf("reading journal: %w", err)
	}
	if int64(len(got)) != j.size {
		return ErrSizeDrift
	}
	if !bytes.Equal(got, want.Bytes()) {
		return errors.New("journal bytes differ from the validated records")
	}
	return nil
}

// encodeLine is r's journal line (§12.2).
func encodeLine(r Record) ([]byte, error) {
	body, err := encodeBody(r)
	if err != nil {
		return nil, err
	}
	if sha(body) != r.Hash {
		return nil, fmt.Errorf("record %d does not re-encode to its hash", r.Seq)
	}
	return append(append(body, []byte(" sha256:"+r.Hash)...), '\n'), nil
}

// writeHead replaces head.json atomically with {seq, hash} of rec:
// temporary file write, fsync, close, rename, directory fsync. stage is
// "head" (an Append's update) or "repair"; each step has a test fault
// (FaultHead*, FaultRepair*) and the rename a crash point.
func (j *Journal) writeHead(stage string, rec Record) error {
	b, _ := json.Marshal(map[string]any{"seq": rec.Seq, "hash": rec.Hash})
	tmp, err := os.CreateTemp(j.dir, "."+HeadFile+".tmp-*")
	if err != nil {
		return fmt.Errorf("creating %s: %w", HeadFile, err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := fault(j.dir, rec.Type, stage+"-write"); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing %s: %w", HeadFile, err)
	}
	if err := fault(j.dir, rec.Type, stage+"-fsync"); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("fsync %s: %w", HeadFile, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("closing %s: %w", HeadFile, err)
	}
	if err := fault(j.dir, rec.Type, stage+"-rename"); err != nil {
		return err
	}
	faultpoint.Hit("journal-" + stage + "-before-rename:" + rec.Type)
	if err := os.Rename(tmp.Name(), filepath.Join(j.dir, HeadFile)); err != nil {
		return fmt.Errorf("renaming %s: %w", HeadFile, err)
	}
	faultpoint.Hit("journal-" + stage + "-after-rename:" + rec.Type)
	if err := fault(j.dir, rec.Type, stage+"-dirsync"); err != nil {
		return err
	}
	return syncDir(j.dir)
}

func writeAtomic(dir, name string, b []byte) error {
	tmp, err := os.CreateTemp(dir, "."+name+".tmp-*")
	if err != nil {
		return fmt.Errorf("creating %s: %w", name, err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("writing %s: %w", name, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("fsync %s: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("closing %s: %w", name, err)
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, name)); err != nil {
		return fmt.Errorf("renaming %s: %w", name, err)
	}
	return syncDir(dir)
}

func syncDir(dir string) error {
	d, err := os.Open(dir) //nolint:gosec // build directory
	if err != nil {
		return fmt.Errorf("opening %s: %w", dir, err)
	}
	defer func() { _ = d.Close() }()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("fsync %s: %w", dir, err)
	}
	return nil
}

func quarantine(dir string, tail []byte, now func() time.Time) (string, error) {
	name := fmt.Sprintf("journal.tail-%d.quarantine", now().UnixNano())
	p := filepath.Join(dir, name)
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec // build directory
	if err != nil {
		return "", fmt.Errorf("creating quarantine: %w", err)
	}
	if _, err := f.Write(tail); err != nil {
		_ = f.Close()
		return "", fmt.Errorf("writing quarantine: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return "", fmt.Errorf("fsync quarantine: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("closing quarantine: %w", err)
	}
	return name, syncDir(dir)
}

func truncate(path string, size int64) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0) //nolint:gosec // build directory
	if err != nil {
		return fmt.Errorf("opening journal: %w", err)
	}
	defer func() { _ = f.Close() }()
	if err := f.Truncate(size); err != nil {
		return fmt.Errorf("truncating journal: %w", err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("fsync journal: %w", err)
	}
	return nil
}

// BootID reads the kernel's boot ID.
func BootID() (string, error) {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", fmt.Errorf("reading boot ID: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}
