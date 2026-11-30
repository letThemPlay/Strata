package hostbuild

import (
	"fmt"
	"strings"
	"testing"
)

var (
	drvA  = "/nix/store/" + strings.Repeat("a", 32) + "-spike-mo-s6.drv"
	drvB  = "/nix/store/" + strings.Repeat("c", 32) + "-spike-c-dev-s6.drv"
	drvX  = "/nix/store/" + strings.Repeat("d", 32) + "-unapproved.drv"
	recID = 100
)

func nextID() int { recID++; return recID }

func msgRec(s string) string {
	return fmt.Sprintf(`@nix {"action":"msg","level":3,"msg":%q}`, s)
}

func startRec(id, typ int, text string, fields string) string {
	if fields == "" {
		return fmt.Sprintf(`@nix {"action":"start","id":%d,"level":4,"parent":0,"text":%q,"type":%d}`, id, text, typ)
	}
	return fmt.Sprintf(`@nix {"action":"start","fields":%s,"id":%d,"level":3,"parent":0,"text":%q,"type":%d}`, fields, id, text, typ)
}

func buildStart(id int, drv, machine string) string {
	return startRec(id, 105, "building '"+drv+"'", fmt.Sprintf(`[%q,%q,1,1]`, drv, machine))
}

func stopRec(id int) string { return fmt.Sprintf(`@nix {"action":"stop","id":%d}`, id) }

func resultRec(id, typ int, fields string) string {
	return fmt.Sprintf(`@nix {"action":"result","fields":%s,"id":%d,"type":%d}`, fields, id, typ)
}

// missing returns the client's "will be built" msg records for drvs.
func missing(drvs ...string) []string {
	if len(drvs) == 0 {
		return nil
	}
	h := oneHeader
	if len(drvs) > 1 {
		h = fmt.Sprintf("these %d derivations will be built:", len(drvs))
	}
	r := []string{msgRec(h)}
	for _, d := range drvs {
		r = append(r, msgRec("  "+d))
	}
	return r
}

// stream builds a typical build-client stream (the shape of the S6 logs:
// key sets and types 0, 102, 103, 104, 105) for the given build starts.
func stream(list []string, builds ...string) []string {
	r := append([]string(nil), list...)
	top, builds104, copies := nextID(), nextID(), nextID()
	r = append(r,
		startRec(top, 102, "", ""),
		startRec(builds104, 104, "", ""),
		startRec(copies, 103, "", ""),
	)
	for _, d := range builds {
		id := nextID()
		r = append(r, buildStart(id, d, ""),
			resultRec(id, 104, `["buildPhase"]`),
			resultRec(id, 101, `["building"]`),
			resultRec(builds104, 105, `[1,1,0,0]`),
			stopRec(id))
	}
	unk := nextID()
	r = append(r, startRec(unk, 0, "querying info", ""), stopRec(unk),
		stopRec(copies), stopRec(builds104), stopRec(top))
	return r
}

func run(cfg MonitorConfig, lines []string, end StreamEnd) (Monitor, *StreamMonitor) {
	m := NewStreamMonitor(cfg)
	for _, l := range lines {
		m.Record([]byte(l))
	}
	return m.Finish(end), m
}

var clean = StreamEnd{EOF: true, LastLineComplete: true}

func buildCfg(approved ...string) MonitorConfig {
	return MonitorConfig{Activities: BuildClientActivities(), Approved: approved, CheckMissingList: true}
}

func TestMonitorCompleteStreams(t *testing.T) {
	cases := []struct {
		name     string
		approved []string
		lines    []string
		starts   int
	}{
		{"one approved build", []string{drvA}, stream(missing(drvA), drvA), 1},
		{"two approved builds", []string{drvA, drvB}, stream(missing(drvB, drvA), drvA, drvB), 2},
		{"empty build set, nothing printed", nil, stream(nil), 0},
		{"failed build with an error record", []string{drvA}, append(stream(missing(drvA), drvA),
			`@nix {"action":"msg","column":null,"file":null,"level":0,"line":null,"msg":"\u001b[31;1merror:\u001b[0m Cannot build","raw_msg":"Cannot build"}`), 1},
	}
	for _, c := range cases {
		mon, m := run(buildCfg(c.approved...), c.lines, clean)
		if mon.Status != MonitorComplete || mon.Violation != "" || *mon.BuildStarts != c.starts ||
			*mon.UnbalancedStarts != 0 || !*mon.MissingListMatches || mon.Records != len(c.lines) {
			t.Errorf("%s: %+v (starts %d, unbalanced %d, list %v; invalid %q)", c.name, mon,
				*mon.BuildStarts, *mon.UnbalancedStarts, *mon.MissingListMatches, m.Invalid())
		}
	}
}

func TestMonitorInvalidRecords(t *testing.T) {
	bad := map[string]string{
		"no prefix":               `{"action":"stop","id":1}`,
		"plain text":              "building '/nix/store/x'...",
		"malformed JSON":          `@nix {"action":"stop","id":1`,
		"not an object":           `@nix [1,2]`,
		"unknown action":          `@nix {"action":"progress","id":1}`,
		"duplicate key":           `@nix {"action":"msg","level":3,"msg":"a","msg":"b"}`,
		"extra key in msg":        `@nix {"action":"msg","level":3,"msg":"a","x":1}`,
		"level out of range":      `@nix {"action":"msg","level":8,"msg":"a"}`,
		"fractional id":           `@nix {"action":"start","id":1.5,"level":3,"parent":0,"text":"","type":0}`,
		"negative id":             `@nix {"action":"start","id":-1,"level":3,"parent":0,"text":"","type":0}`,
		"zero id":                 `@nix {"action":"start","id":0,"level":3,"parent":0,"text":"","type":0}`,
		"start without parent":    `@nix {"action":"start","id":7,"level":3,"text":"","type":0}`,
		"empty fields array":      `@nix {"action":"start","fields":[],"id":7,"level":3,"parent":0,"text":"","type":0}`,
		"object in fields":        `@nix {"action":"start","fields":[{}],"id":7,"level":3,"parent":0,"text":"","type":0}`,
		"stop of unknown id":      stopRec(424242),
		"result of unknown id":    resultRec(424243, 101, `["x"]`),
		"build start, 3 fields":   startRec(9001, 105, "", fmt.Sprintf(`[%q,"",1]`, drvA)),
		"build start, int drv":    startRec(9002, 105, "", `[1,"",1,1]`),
		"trailing data":           `@nix {"action":"stop","id":1} {}`,
		"line too long":           msgRec(strings.Repeat("x", MaxRecordBytes)),
		"error record bad line":   `@nix {"action":"msg","column":null,"file":null,"level":0,"line":"x","msg":"e","raw_msg":"e"}`,
		"error record with trace": `@nix {"action":"msg","column":null,"file":null,"level":0,"line":null,"msg":"e","raw_msg":"e","trace":[]}`,
	}
	for name, line := range bad {
		lines := stream(missing(drvA), drvA)
		lines = append(lines[:len(lines)-1], line, lines[len(lines)-1])
		mon, m := run(buildCfg(drvA), lines, clean)
		if mon.Status != MonitorInvalid || m.Invalid() == "" {
			t.Errorf("%s: status %s, want invalid", name, mon.Status)
		}
	}
	// A duplicate start ID.
	lines := []string{startRec(5, 102, "", ""), startRec(5, 102, "", "")}
	if mon, _ := run(buildCfg(), lines, clean); mon.Status != MonitorInvalid {
		t.Errorf("duplicate start id: %s", mon.Status)
	}
}

func TestMonitorIncomplete(t *testing.T) {
	lines := stream(missing(drvA), drvA)
	for name, end := range map[string]StreamEnd{
		"truncated (no EOF; exit 0 with the pipe held open)": {EOF: false, LastLineComplete: true},
		"missing final newline":                              {EOF: true, LastLineComplete: false},
	} {
		if mon, _ := run(buildCfg(drvA), lines, end); mon.Status != MonitorIncomplete {
			t.Errorf("%s: %s", name, mon.Status)
		}
	}
	// A build start without its stop.
	cut := stream(missing(drvA), drvA)
	var kept []string
	for _, l := range cut {
		if !strings.Contains(l, `"action":"stop"`) {
			kept = append(kept, l)
		}
	}
	mon, _ := run(buildCfg(drvA), kept, clean)
	if *mon.UnbalancedStarts != 1 {
		t.Errorf("unbalanced: %d", *mon.UnbalancedStarts)
	}
}

func TestMonitorViolations(t *testing.T) {
	cases := map[string]struct {
		approved []string
		lines    []string
	}{
		"unexpected derivation first": {[]string{drvA}, stream(missing(drvA), drvX, drvA)},
		"unexpected derivation last":  {[]string{drvA}, stream(missing(drvA), drvA, drvX)},
		"unexpected derivation after planned ones": {
			[]string{drvA, drvB},
			append(stream(missing(drvA, drvB), drvA, drvB), buildStart(7777, drvX, ""), stopRec(7777)),
		},
		"remote build":                    {[]string{drvA}, append(missing(drvA), buildStart(7001, drvA, "builder.example"), stopRec(7001))},
		"type 101 file transfer":          {[]string{drvA}, append(stream(missing(drvA), drvA), startRec(7002, 101, "", ""), stopRec(7002))},
		"type 108 substitute":             {[]string{drvA}, append(stream(missing(drvA), drvA), startRec(7003, 108, "", ""), stopRec(7003))},
		"type 100 copy path":              {[]string{drvA}, append(stream(missing(drvA), drvA), startRec(7004, 100, "", ""), stopRec(7004))},
		"type 110 post-build hook":        {[]string{drvA}, append(stream(missing(drvA), drvA), startRec(7005, 110, "", ""), stopRec(7005))},
		"type 112 fetch tree":             {[]string{drvA}, append(stream(missing(drvA), drvA), startRec(7006, 112, "", ""), stopRec(7006))},
		"unknown type 999":                {[]string{drvA}, append(stream(missing(drvA), drvA), startRec(7007, 999, "", ""), stopRec(7007))},
		"missing list differs":            {[]string{drvA}, stream(missing(drvB), drvA)},
		"missing list has an extra":       {[]string{drvA}, stream(missing(drvA, drvB), drvA)},
		"missing list lacks one":          {[]string{drvA, drvB}, stream(missing(drvA), drvA, drvB)},
		"no missing list":                 {[]string{drvA}, stream(nil, drvA)},
		"list printed, empty set":         {nil, stream(missing(drvA))},
		"second missing list":             {[]string{drvA}, stream(append(missing(drvA), missing(drvA)...), drvA)},
		"fetch section":                   {[]string{drvA}, stream(append(missing(drvA), msgRec("this path will be fetched (1 MiB download, 2 MiB unpacked):"), msgRec("  /nix/store/"+strings.Repeat("e", 32)+"-x")), drvA)},
		"unknown section":                 {[]string{drvA}, stream(append(missing(drvA), msgRec("don't know how to build these paths:")), drvA)},
		"list interrupted":                {[]string{drvA, drvB}, stream(missing(drvA, drvB)[:2], drvA, drvB)},
		"singular count in plural header": {[]string{drvA}, stream([]string{msgRec("these 1 derivations will be built:"), msgRec("  " + drvA)}, drvA)},
	}
	for name, c := range cases {
		m := NewStreamMonitor(buildCfg(c.approved...))
		first := -1
		for i, l := range c.lines {
			if m.Record([]byte(l)) && first < 0 {
				first = i
			}
		}
		mon := m.Finish(clean)
		if mon.Violation == "" {
			t.Errorf("%s: no violation (%+v)", name, mon)
			continue
		}
		if mon.Status != MonitorComplete {
			t.Errorf("%s: status %s; a violation alone keeps the stream complete", name, mon.Status)
		}
		// Classification of the resulting monitor evidence never succeeds.
		e := success()
		e.Monitor = &mon
		if got := Classify(e); got.State == StateSucceeded {
			t.Errorf("%s: classified SUCCEEDED", name)
		}
	}
}

// TestMonitorAttribution: only approved, local build starts count; an
// unapproved start is never counted and is a violation (N1).
func TestMonitorAttribution(t *testing.T) {
	mon, _ := run(buildCfg(drvA), stream(missing(drvA), drvA, drvX), clean)
	if *mon.BuildStarts != 1 || mon.Violation == "" {
		t.Errorf("approved + unapproved: starts %d, violation %q", *mon.BuildStarts, mon.Violation)
	}
	// Only unapproved starts: count 0, but never already-present.
	mon, _ = run(buildCfg(drvA), stream(missing(drvA), drvX), clean)
	if *mon.BuildStarts != 0 || mon.Violation == "" {
		t.Errorf("unapproved only: starts %d, violation %q", *mon.BuildStarts, mon.Violation)
	}
	e := success()
	e.Monitor = &mon
	if got := Classify(e); got.Outcome == OutcomeAlreadyPresent || got.State == StateSucceeded {
		t.Errorf("unapproved only: classified %+v", got)
	}
	// Non-build activities (types 0, 102, 103, 104) never count.
	mon, _ = run(buildCfg(), stream(nil), clean)
	if *mon.BuildStarts != 0 || mon.Violation != "" {
		t.Errorf("no builds: %+v", mon)
	}
}

// TestRegistrationProfile: a monitor with no allowlist (MonitorConfig{})
// permits no activity at all; any start is a violation (fail closed). The
// registration client itself is checked by CheckRegistrationStream (K5).
func TestRegistrationProfile(t *testing.T) {
	cfg := MonitorConfig{}
	mon, _ := run(cfg, nil, clean)
	if mon.Status != MonitorComplete || mon.Violation != "" || !*mon.MissingListMatches {
		t.Errorf("empty registration stream: %+v", mon)
	}
	for _, typ := range []int{0, 100, 101, 102, 103, 104, 105, 108, 110, 111, 112} {
		lines := []string{startRec(1, typ, "", ""), stopRec(1)}
		if typ == 105 {
			lines = []string{buildStart(1, drvA, ""), stopRec(1)}
		}
		if mon, _ := run(cfg, lines, clean); mon.Violation == "" {
			t.Errorf("registration stream with type %d: no violation", typ)
		}
	}
}

func TestMonitorFirstViolationReported(t *testing.T) {
	m := NewStreamMonitor(buildCfg(drvA))
	lines := stream(missing(drvA), drvX, drvA)
	n := 0
	for _, l := range lines {
		if m.Record([]byte(l)) {
			n++
		}
	}
	if n != 1 {
		t.Errorf("Record reported a new violation %d times, want 1", n)
	}
}

func TestParseDryRun(t *testing.T) {
	two := fmt.Sprintf("these 2 derivations will be built:\n  %s\n  %s\n", drvB, drvA)
	ok := map[string]struct {
		out  string
		want []string
	}{
		"empty: nothing to build": {"", []string{}},
		"one":                     {"this derivation will be built:\n  " + drvA + "\n", []string{drvA}},
		"two":                     {two, []string{drvA, drvB}},
	}
	for name, c := range ok {
		got, err := ParseDryRun([]byte(c.out), 0)
		if err != nil || !SameSet(got, c.want) || got == nil {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
	bad := map[string]string{
		"whitespace only":            " \n",
		"newline only":               "\n",
		"partial (no final newline)": "this derivation will be built:\n  " + drvA,
		"count mismatch":             fmt.Sprintf("these 3 derivations will be built:\n  %s\n  %s\n", drvA, drvB),
		"truncated list":             "these 2 derivations will be built:\n  " + drvA + "\n",
		"header only":                "this derivation will be built:\n",
		"plural header for one":      "these 1 derivations will be built:\n  " + drvA + "\n",
		"leading zero count":         fmt.Sprintf("these 02 derivations will be built:\n  %s\n  %s\n", drvA, drvB),
		"fetch section":              "this path will be fetched (1 MiB download, 2 MiB unpacked):\n  /nix/store/" + strings.Repeat("e", 32) + "-x\n",
		"fetch after build":          "this derivation will be built:\n  " + drvA + "\nthis path will be fetched (1 MiB download, 2 MiB unpacked):\n  /nix/store/" + strings.Repeat("e", 32) + "-x\n",
		"unknown section":            "don't know how to build these paths:\n  /nix/store/" + strings.Repeat("e", 32) + "-x\n",
		"warning line":               "warning: ignoring untrusted substituter\n",
		"output path, not .drv":      "this derivation will be built:\n  /nix/store/" + strings.Repeat("e", 32) + "-x\n",
		"one-space indent":           "this derivation will be built:\n " + drvA + "\n",
		"duplicate derivation":       fmt.Sprintf("these 2 derivations will be built:\n  %s\n  %s\n", drvA, drvA),
		"CRLF":                       "this derivation will be built:\r\n  " + drvA + "\r\n",
		"trailing blank line":        "this derivation will be built:\n  " + drvA + "\n\n",
		"invalid store hash":         "this derivation will be built:\n  /nix/store/" + strings.Repeat("e", 31) + "-x.drv\n",
	}
	for name, out := range bad {
		if _, err := ParseDryRun([]byte(out), 0); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := ParseDryRun(nil, 1); err == nil {
		t.Error("non-zero exit with empty output accepted")
	}
	// The parsed set must equal B exactly (the caller's comparison).
	got, _ := ParseDryRun([]byte(two), 0)
	if SameSet(got, []string{drvA}) || SameSet(got, []string{drvA, drvB, drvX}) || !SameSet(got, []string{drvB, drvA}) {
		t.Error("SameSet")
	}
}

func TestStrictDecode(t *testing.T) {
	for name, s := range map[string]string{
		"duplicate nested key": `{"a":{"b":1,"b":2}}`,
		"trailing":             `{} []`,
		"too deep":             strings.Repeat("[", maxJSONDepth+2) + strings.Repeat("]", maxJSONDepth+2),
		"empty":                ``,
	} {
		if _, err := strictDecode([]byte(s)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := strictDecode([]byte(`{"a":[1,"x",{"b":null}],"c":true}`)); err != nil {
		t.Error(err)
	}
}

// TestParseDryRunSpikeOutputs uses verbatim outputs of the pinned Nix
// (spike log, S6, S1 and T-FOD; combined stdout and stderr, plain format).
// Every warning the spikes saw from the dry-run command refuses (N8).
func TestParseDryRunSpikeOutputs(t *testing.T) {
	ok := map[string]struct {
		out string
		n   int
	}{
		"S6 mo!out (all wanted outputs valid)": {"", 0},
		"S6 cOut!out": {"this derivation will be built:\n" +
			"  /nix/store/ip476ismngil157g7bx0vf60n6m7cryj-spike-c-out-s6.drv\n", 1},
		"S6 cDev!out": {"these 2 derivations will be built:\n" +
			"  /nix/store/d3mgrhv6dn5i6f4bpvl9dl4yb5v27cwy-spike-mo-s6.drv\n" +
			"  /nix/store/63vwv27l5p53bsyjdbzg94k26snm3pr4-spike-c-dev-s6.drv\n", 2},
		"S1 nonce-changed NixOS system": {"these 4 derivations will be built:\n" +
			"  /nix/store/cdkm3zr8qmmxs7yk5pw6dd8y348cijmn-etc-strata-s1-nonce.drv\n" +
			"  /nix/store/c8s7gr6dd1fgzvyp5517bliirbgdc39r-etc.drv\n" +
			"  /nix/store/mkgn0ibbdq13zgnr6kd7xan19ffi2xy3-activate.drv\n" +
			"  /nix/store/623957fi37hnssizillrx54piy61lnc4-nixos-system-s1-26.11pre-git.drv\n", 4},
	}
	for name, c := range ok {
		got, err := ParseDryRun([]byte(c.out), 0)
		if err != nil || len(got) != c.n {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
	quick := "this derivation will be built:\n  /nix/store/r9vjx80w2gxdwlmzzzi7b8wrfybn94w2-spike-quick-subst.drv\n"
	refused := map[string]string{
		"T-FOD positive control: substituter warning": "warning: 'http://127.0.0.1:8081' does not appear to be a binary cache\n" + quick,
		"T-FOD untrusted substituter warning": "warning: ignoring untrusted substituter 'http://127.0.0.1:8083', you are not a trusted user.\n" +
			"Run `man nix.conf` for more information on the `substituters` configuration option.\n" + //nolint:misspell // Verbatim Nix output.
			"warning: 'http://127.0.0.1:8081' does not appear to be a binary cache\n" + quick,
		"warning after the list": quick + "warning: you did not specify '--add-root'; the result might be removed by the garbage collector\n",
		"evaluation warning":     "evaluation warning: something\n" + quick,
		"ANSI-colored error":     "\x1b[31;1merror:\x1b[0m Cannot build\n",
	}
	for name, out := range refused {
		if _, err := ParseDryRun([]byte(out), 0); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
