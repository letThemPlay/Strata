package buildjournal

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const id = "hb-20261129T120000Z-abcdef"

func clock() func() time.Time {
	t := time.Unix(1_800_000_000, 0)
	return func() time.Time { t = t.Add(time.Second); return t }
}

func newJournal(t *testing.T) (*Journal, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "builds", id)
	j, err := Create(dir, Registration{BuildID: id, OutPath: "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-x"}, clock(), "boot-1")
	if err != nil {
		t.Fatal(err)
	}
	return j, dir
}

func fill(t *testing.T, j *Journal, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if _, err := j.Append("STATE", "s", int64(i), map[string]any{"from": "A", "to": "B", "n": i, "ok": true, "links": []string{"/a", "/b"}}); err != nil {
			t.Fatal(err)
		}
	}
}

func reopen(t *testing.T, dir string) (*Journal, Verification) {
	t.Helper()
	j, v, err := Open(dir, clock(), "boot-2")
	if err != nil {
		t.Fatal(err)
	}
	return j, v
}

func TestRoundTrip(t *testing.T) {
	j, dir := newJournal(t)
	fill(t, j, 3)
	j2, v := reopen(t, dir)
	if v.Records != 3 || v.Corrupt != "" || v.Quarantined != "" {
		t.Fatalf("%+v", v)
	}
	r := j2.Records()[2]
	if r.Seq != 3 || r.Str("to") != "B" || r.Payload["n"] != int64(2) || !r.Bool("ok") || len(r.Strs("links")) != 2 || r.BootID != "boot-1" {
		t.Errorf("%+v", r)
	}
	if _, err := j2.Append("TERMINAL", "t", 0, map[string]any{"state": "FAILED"}); err != nil {
		t.Fatal(err)
	}
	if _, v := reopen(t, dir); v.Records != 4 {
		t.Errorf("%+v", v)
	}
	if reg, err := j2.Registration(); err != nil || reg.BuildID != id {
		t.Errorf("%+v %v", reg, err)
	}
}

func TestAppendRefusals(t *testing.T) {
	j, dir := newJournal(t)
	if _, err := j.Append("NOT_A_TYPE", "", 0, nil); err == nil {
		t.Error("unknown type accepted")
	}
	if _, err := j.Append("STATE", "", 0, map[string]any{"f": 1.5}); !errors.Is(err, ErrPayload) {
		t.Error("float payload accepted")
	}
	fill(t, j, 1)
	// Size drift: something else appended to the file.
	f, _ := os.OpenFile(filepath.Join(dir, JournalFile), os.O_WRONLY|os.O_APPEND, 0)
	_, _ = f.WriteString("x")
	_ = f.Close()
	if _, err := j.Append("STATE", "", 0, nil); !errors.Is(err, ErrSizeDrift) {
		t.Errorf("size drift not refused: %v", err)
	}
}

func TestTornTail(t *testing.T) {
	j, dir := newJournal(t)
	fill(t, j, 2)
	p := filepath.Join(dir, JournalFile)
	data, _ := os.ReadFile(p)
	// A torn final line: the first half of a third record.
	if err := os.WriteFile(p, append(append([]byte{}, data...), []byte(`{"seq":3,"prev":"ab`)...), 0o600); err != nil { //nolint:gosec // test directory
		t.Fatal(err)
	}
	j2, v := reopen(t, dir)
	if v.Records != 2 || v.Quarantined == "" || v.Corrupt != "" {
		t.Fatalf("%+v", v)
	}
	after, _ := os.ReadFile(p)
	if !bytes.Equal(after, data) {
		t.Error("not truncated to the last valid record")
	}
	q, _ := os.ReadFile(filepath.Join(dir, v.Quarantined))
	if string(q) != `{"seq":3,"prev":"ab` {
		t.Errorf("quarantine %q", q)
	}
	if _, err := j2.Append("STATE", "", 0, nil); err != nil {
		t.Errorf("append after truncation: %v", err)
	}
}

func damage(t *testing.T, mut func([]string) []string) Verification {
	t.Helper()
	j, dir := newJournal(t)
	fill(t, j, 4)
	p := filepath.Join(dir, JournalFile)
	data, _ := os.ReadFile(p)
	ls := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if err := os.WriteFile(p, []byte(strings.Join(mut(ls), "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	damaged, _ := os.ReadFile(p)
	j2, v := reopen(t, dir)
	if v.Corrupt != "" {
		if _, err := j2.Append("STATE", "", 0, nil); !errors.Is(err, ErrCorrupt) {
			t.Errorf("append to a corrupt journal: %v", err)
		}
		if after, _ := os.ReadFile(p); !bytes.Equal(after, damaged) || v.Quarantined != "" {
			t.Error("a corrupt journal was truncated or quarantined")
		}
	}
	return v
}

func TestDamageDetected(t *testing.T) {
	cases := map[string]func([]string) []string{
		"modified record": func(l []string) []string { l[1] = strings.Replace(l[1], `"to":"B"`, `"to":"C"`, 1); return l },
		"missing record":  func(l []string) []string { return append(l[:1], l[2:]...) },
		"reordered":       func(l []string) []string { l[1], l[2] = l[2], l[1]; return l },
		"duplicated":      func(l []string) []string { return append(l[:2], l[1:]...) },
		"lost trailing":   func(l []string) []string { return l[:2] }, // head.json says 4
		"non-canonical": func(l []string) []string {
			l[1] = strings.Replace(l[1], `{"seq":2,`, `{ "seq":2,`, 1)
			return l
		},
	}
	for name, mut := range cases {
		if v := damage(t, mut); v.Corrupt == "" {
			t.Errorf("%s: not detected (%+v)", name, v)
		}
	}
}

func TestAlteredRegistration(t *testing.T) {
	j, dir := newJournal(t)
	fill(t, j, 2)
	p := filepath.Join(dir, RegistrationFile)
	b, _ := os.ReadFile(p)
	if err := os.WriteFile(p, bytes.Replace(b, []byte("-x\""), []byte("-y\""), 1), 0o600); err != nil { //nolint:gosec // test directory
		t.Fatal(err)
	}
	if _, v := reopen(t, dir); v.Corrupt == "" {
		t.Errorf("altered registration not detected: %+v", v)
	}
}

func TestHeadLagByOne(t *testing.T) {
	j, dir := newJournal(t)
	fill(t, j, 3)
	// Crash between the record's fsync and head.json: head names record 2.
	recs := j.Records()
	if err := os.WriteFile(filepath.Join(dir, HeadFile), []byte(`{"seq":2,"hash":"`+recs[1].Hash+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, v := reopen(t, dir); v.Corrupt != "" || v.Records != 3 {
		t.Errorf("lag by one refused: %+v", v)
	}
	if err := os.WriteFile(filepath.Join(dir, HeadFile), []byte(`{"seq":1,"hash":"`+recs[0].Hash+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, v := reopen(t, dir); v.Corrupt == "" {
		t.Error("lag by two accepted")
	}
}

// A final record whose body is valid JSON with a correct hash but is not
// in the one canonical encoding is invalid (here: a torn tail, since
// nothing valid follows it).
func TestNonCanonicalBodyRejected(t *testing.T) {
	j, dir := newJournal(t)
	fill(t, j, 4)
	p := filepath.Join(dir, JournalFile)
	data, _ := os.ReadFile(p)
	ls := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	body, _, _ := splitLine([]byte(ls[3]))
	odd := strings.Replace(string(body), `{"seq":4,`, `{ "seq":4,`, 1)
	h := sha([]byte(odd))
	ls[3] = odd + " sha256:" + h
	if err := os.WriteFile(p, []byte(strings.Join(ls, "\n")+"\n"), 0o600); err != nil { //nolint:gosec // test directory
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, HeadFile), []byte(`{"seq":4,"hash":"`+h+`"}`), 0o600); err != nil { //nolint:gosec // test directory
		t.Fatal(err)
	}
	_, v := reopen(t, dir)
	if v.Records == 4 {
		t.Fatalf("non-canonical record accepted: %+v", v)
	}
}

// Durability states a crash or power loss can leave, given the ordering
// write → fsync → head.json (§12.2). Each must open without corruption,
// except a head ahead of the journal (impossible under the ordering).
func TestDurabilityStates(t *testing.T) {
	setup := func(t *testing.T) (*Journal, string, []string) {
		j, dir := newJournal(t)
		fill(t, j, 3)
		data, _ := os.ReadFile(filepath.Join(dir, JournalFile))
		return j, dir, strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	}
	writeState := func(t *testing.T, dir string, lines []string, headSeq int, recs []Record) {
		t.Helper()
		body := ""
		if len(lines) > 0 {
			body = strings.Join(lines, "\n") + "\n"
		}
		if err := os.WriteFile(filepath.Join(dir, JournalFile), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		hp := filepath.Join(dir, HeadFile)
		if headSeq == 0 {
			_ = os.Remove(hp)
			return
		}
		if err := os.WriteFile(hp, []byte(`{"seq":`+strconv.Itoa(headSeq)+`,"hash":"`+recs[headSeq-1].Hash+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("record write lost entirely (before write or before writeback)", func(t *testing.T) {
		j, dir, ls := setup(t)
		writeState(t, dir, ls[:2], 2, j.Records())
		if _, v := reopen(t, dir); v.Corrupt != "" || v.Records != 2 {
			t.Errorf("%+v", v)
		}
	})
	t.Run("record written, fsync not reached: present and complete", func(t *testing.T) {
		j, dir, ls := setup(t)
		writeState(t, dir, ls, 2, j.Records())
		if _, v := reopen(t, dir); v.Corrupt != "" || v.Records != 3 {
			t.Errorf("%+v", v)
		}
	})
	t.Run("record partially written back (torn)", func(t *testing.T) {
		j, dir, ls := setup(t)
		writeState(t, dir, append(ls[:2], ls[2][:len(ls[2])/3]), 2, j.Records())
		j2, v := reopen(t, dir)
		if v.Corrupt != "" || v.Records != 2 || v.Quarantined == "" {
			t.Errorf("%+v", v)
		}
		if _, err := j2.Append("STATE", "", 0, nil); err != nil {
			t.Errorf("append after recovery: %v", err)
		}
	})
	t.Run("fsynced, head.json not updated (lags by one)", func(t *testing.T) {
		j, dir, ls := setup(t)
		writeState(t, dir, ls, 2, j.Records())
		if _, v := reopen(t, dir); v.Corrupt != "" || v.Records != 3 {
			t.Errorf("%+v", v)
		}
	})
	t.Run("head.json ahead of the journal: corrupt", func(t *testing.T) {
		j, dir, ls := setup(t)
		writeState(t, dir, ls[:2], 3, j.Records())
		if _, v := reopen(t, dir); v.Corrupt == "" {
			t.Errorf("%+v", v)
		}
	})
	t.Run("first record lost, no head", func(t *testing.T) {
		_, dir, _ := setup(t)
		writeState(t, dir, nil, 0, nil)
		if _, v := reopen(t, dir); v.Corrupt != "" || v.Records != 0 {
			t.Errorf("%+v", v)
		}
	})
}

// TestAppendFaultInjection: the test-only fault hook fails Append exactly
// at its stage: before-write leaves the file and the records unchanged
// (not committed); after-commit returns an error for a record that is
// durable (and replayed at reopen, head.json one behind); removed, Append
// is unchanged.
func TestAppendFaultInjection(t *testing.T) {
	dir := filepath.Join(t.TempDir(), id)
	j, err := Create(dir, Registration{BuildID: id, OutPath: "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-x"}, time.Now, "boot")
	if err != nil {
		t.Fatal(err)
	}
	injected := errors.New("injected")
	stage := FaultBeforeWrite
	restore := SetAppendFaultForTest(func(d, typ, s string) error {
		if d == dir && typ == "STATE" && s == stage {
			return injected
		}
		return nil
	})
	defer restore()
	before, _ := os.ReadFile(filepath.Join(dir, JournalFile))
	if _, err := j.Append("STATE", "s", 0, map[string]any{"to": "X"}); !errors.Is(err, injected) {
		t.Fatalf("before-write: %v", err)
	}
	after, _ := os.ReadFile(filepath.Join(dir, JournalFile))
	if !bytes.Equal(before, after) || len(j.Records()) != 0 {
		t.Fatalf("before-write wrote: %d records", len(j.Records()))
	}
	stage = FaultAfterCommit
	rec, err := j.Append("STATE", "s", 0, map[string]any{"to": "Y"})
	if !errors.Is(err, injected) || rec.Seq != 1 || len(j.Records()) != 1 {
		t.Fatalf("after-commit: %v %+v %d", err, rec, len(j.Records()))
	}
	restore()
	// R-S slice 3: the post-fsync failure refused the object; a later
	// append writes nothing. (Before slice 3 it succeeded.)
	mid, _ := os.ReadFile(filepath.Join(dir, JournalFile))
	if _, err := j.Append("STATE", "s", 0, map[string]any{"to": "Z"}); !errors.Is(err, ErrJournalRefused) {
		t.Fatalf("after refusal: %v", err)
	}
	if end, _ := os.ReadFile(filepath.Join(dir, JournalFile)); !bytes.Equal(mid, end) || j.State() != StateRefused {
		t.Fatalf("refused append wrote or state %v", j.State())
	}
	j2, _, err := Open(dir, time.Now, "boot")
	if err != nil || len(j2.Records()) != 1 || j2.Corrupt() != "" || j2.State() != StateMetadataDegraded {
		t.Fatalf("reopen: %v %d %q %v", err, len(j2.Records()), j2.Corrupt(), j2.State())
	}
	if _, err := j2.Append("STATE", "s", 0, map[string]any{"to": "Z"}); err != nil || j2.State() != StateUsable {
		t.Fatalf("append after reopen: %v %v", err, j2.State())
	}
}
