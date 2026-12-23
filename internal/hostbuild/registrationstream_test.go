package hostbuild

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// The K5 raw stream (verification document §17, case A).
var k5Stream = []string{
	`@nix {"action":"start","id":4733053960192,"level":6,"parent":0,"text":"querying info about missing paths","type":0}`,
	`@nix {"action":"stop","id":4733053960192}`,
	`@nix {"action":"start","id":4733053960193,"level":0,"parent":0,"text":"","type":102}`,
	`@nix {"action":"start","id":4733053960194,"level":0,"parent":0,"text":"","type":104}`,
	`@nix {"action":"start","id":4733053960195,"level":0,"parent":0,"text":"","type":103}`,
	`@nix {"action":"stop","id":4733053960195}`,
	`@nix {"action":"stop","id":4733053960194}`,
	`@nix {"action":"stop","id":4733053960193}`,
}

func lines(ss []string) [][]byte {
	out := make([][]byte, len(ss))
	for i, s := range ss {
		out[i] = []byte(s)
	}
	return out
}

func without(ss []string, drop ...int) []string {
	var out []string
	for i, s := range ss {
		skip := false
		for _, d := range drop {
			skip = skip || d == i
		}
		if !skip {
			out = append(out, s)
		}
	}
	return out
}

func TestRegistrationStreamK5(t *testing.T) {
	if err := CheckRegistrationStream(lines(k5Stream), 0, true); err != nil {
		t.Fatalf("K5 stream refused: %v", err)
	}
	start := func(id, typ int, extra string) string {
		return fmt.Sprintf(`@nix {"action":"start","id":%d,"level":0,"parent":0,"text":""%s,"type":%d}`, id, extra, typ)
	}
	stop := func(id int) string { return fmt.Sprintf(`@nix {"action":"stop","id":%d}`, id) }
	bad := map[string][]string{
		"type 0 missing":         without(k5Stream, 0, 1),
		"type 102 missing":       without(k5Stream, 2, 7),
		"type 103 missing":       without(k5Stream, 4, 5),
		"type 104 missing":       without(k5Stream, 3, 6),
		"type 102 repeated":      append(append([]string{}, k5Stream...), start(9, 102, ""), stop(9)),
		"type 105 (build)":       append(append([]string{}, k5Stream...), start(9, 105, ""), stop(9)),
		"type 100 (copy path)":   append(append([]string{}, k5Stream...), start(9, 100, ""), stop(9)),
		"type 101 (file transf)": append(append([]string{}, k5Stream...), start(9, 101, ""), stop(9)),
		"type 108 (substitute)":  append(append([]string{}, k5Stream...), start(9, 108, ""), stop(9)),
		"fields":                 append(without(k5Stream, 2, 7), start(9, 102, `,"fields":[1]`), stop(9)),
		"non-zero parent": append(without(k5Stream, 2, 7),
			`@nix {"action":"start","id":9,"level":0,"parent":4733053960192,"text":"","type":102}`, stop(9)),
		"result record":      append(append([]string{}, k5Stream[:3]...), append([]string{`@nix {"action":"result","id":4733053960193,"type":105}`}, k5Stream[3:]...)...),
		"msg on success":     append(append([]string{}, k5Stream...), `@nix {"action":"msg","level":0,"msg":"hello"}`),
		"missing stop":       k5Stream[:len(k5Stream)-1],
		"stop of unknown":    append(append([]string{}, k5Stream...), stop(77)),
		"not @nix":           append(append([]string{}, k5Stream...), "warning: something"),
		"unknown action":     append(append([]string{}, k5Stream...), `@nix {"action":"setPhase","id":1}`),
		"duplicate key":      append(without(k5Stream, 2, 7), `@nix {"action":"start","id":9,"id":9,"level":0,"parent":0,"text":"","type":102}`, stop(9)),
		"started twice id":   append(append([]string{}, k5Stream...), k5Stream[2]),
		"level out of range": append(without(k5Stream, 2, 7), `@nix {"action":"start","id":9,"level":9,"parent":0,"text":"","type":102}`, stop(9)),
	}
	for name, s := range bad {
		if err := CheckRegistrationStream(lines(s), 0, true); !errors.Is(err, ErrRegistrationStream) {
			t.Errorf("%s: accepted (%v)", name, err)
		}
	}
	if err := CheckRegistrationStream(lines(k5Stream), 0, false); err == nil {
		t.Error("incomplete stream accepted")
	}
	// The N1 control (the rejected nix-store mechanism) emitted 105: refused.
	n1 := append(append([]string{}, k5Stream...), start(10, 105, `,"fields":["/nix/store/x.drv","",1,1]`), stop(10))
	if err := CheckRegistrationStream(lines(n1), 0, true); err == nil {
		t.Error("N1 stream accepted")
	}
	// D/E: a failing registration (exit 1) reports its error as msg
	// records; the stream isn't a violation, the exit status refuses it.
	failing := append(append([]string{}, k5Stream...), `@nix {"action":"msg","level":0,"msg":"error: path is required, but there is no substituter that can build it"}`)
	if err := CheckRegistrationStream(lines(failing), 1, true); err != nil {
		t.Errorf("failing registration stream: %v", err)
	}
	if got := fmt.Sprint(RegistrationActivities()); got != "[0 102 103 104]" {
		t.Errorf("allowlist %s", got)
	}
	_ = strings.TrimSpace
}
