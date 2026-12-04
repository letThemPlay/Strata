// Package buildjournal is the host build journal (host-build-design-addendum
// §12; encoding host-lifecycle.md §12.2–12.3): an append-only, hash-chained
// record of every step of one build, anchored to its registration.json.
//
// One record per line: `<body> SP sha256:<hex> LF`. The body is canonical
// JSON with keys seq, prev, at, bootId, type, step, attempt, payload (payload
// keys sorted), integers only. A record is durable when its fsync returns;
// head.json ({seq, hash}) is then replaced atomically. Recovery verifies the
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
	now     func() time.Time
	bootID  string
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
	f, err := os.OpenFile(filepath.Join(dir, JournalFile), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec // build directory
	if err != nil {
		return nil, fmt.Errorf("creating journal: %w", err)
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
	return &Journal{dir: dir, regHash: hex.EncodeToString(sum[:]), now: now, bootID: bootID}, nil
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
	v.Records = len(j.records)
	if reason := j.checkHead(); reason != "" {
		j.corrupt = reason
		v.Corrupt = reason
	}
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

func (j *Journal) checkHead() string {
	b, err := os.ReadFile(filepath.Join(j.dir, HeadFile))
	n := int64(len(j.records))
	if errors.Is(err, os.ErrNotExist) {
		if n <= 1 {
			return "" // head lags by at most one record
		}
		return "head.json is missing"
	}
	if err != nil {
		return "head.json can't be read"
	}
	var h struct {
		Seq  int64  `json:"seq"`
		Hash string `json:"hash"`
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&h); err != nil {
		return "head.json is invalid"
	}
	switch {
	case h.Seq > n:
		return fmt.Sprintf("head.json names record %d, beyond the last valid record %d (lost records)", h.Seq, n)
	case h.Seq < n-1:
		return fmt.Sprintf("head.json names record %d, more than one behind %d", h.Seq, n)
	case h.Seq >= 1 && j.records[h.Seq-1].Hash != h.Hash:
		return "head.json hash differs from its record"
	}
	return ""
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

// Append durably appends one record (§12.2). It refuses on a corrupt
// journal and when the file's size differs from the expected size.
func (j *Journal) Append(typ, step string, attempt int64, payload map[string]any) (Record, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.corrupt != "" {
		return Record{}, fmt.Errorf("%w: %s", ErrCorrupt, j.corrupt)
	}
	if !knownType(typ) {
		return Record{}, fmt.Errorf("unknown record type %q", typ)
	}
	p, err := checkPayload(payload)
	if err != nil {
		return Record{}, err
	}
	prev := j.regHash
	if n := len(j.records); n > 0 {
		prev = j.records[n-1].Hash
	}
	rec := Record{
		Seq: int64(len(j.records) + 1), Prev: prev, At: j.now().UnixNano(), BootID: j.bootID,
		Type: typ, Step: step, Attempt: attempt, Payload: p,
	}
	body, err := encodeBody(rec)
	if err != nil {
		return Record{}, err
	}
	rec.Hash = sha(body)
	line := append(append(body, []byte(" sha256:"+rec.Hash)...), '\n')

	path := filepath.Join(j.dir, JournalFile)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0) //nolint:gosec // build directory
	if err != nil {
		return Record{}, fmt.Errorf("opening journal: %w", err)
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return Record{}, fmt.Errorf("stat journal: %w", err)
	}
	if st.Size() != j.size {
		return Record{}, ErrSizeDrift
	}
	faultpoint.Hit("journal-before-write:" + typ)
	if faultpoint.Is("journal-torn:" + typ) {
		_, _ = f.Write(line[:len(line)/2])
		_ = f.Sync()
		faultpoint.Hit("journal-torn:" + typ)
	}
	if _, err := f.Write(line); err != nil {
		return Record{}, fmt.Errorf("writing journal: %w", err)
	}
	faultpoint.Hit("journal-after-write:" + typ)
	if err := f.Sync(); err != nil {
		return Record{}, fmt.Errorf("fsync journal: %w", err)
	}
	j.size += int64(len(line))
	j.records = append(j.records, rec)
	faultpoint.Hit("journal-after-fsync:" + typ)
	head, _ := json.Marshal(map[string]any{"seq": rec.Seq, "hash": rec.Hash})
	if err := writeAtomic(j.dir, HeadFile, head); err != nil {
		return rec, err
	}
	return rec, nil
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
