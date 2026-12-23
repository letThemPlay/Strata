package hostbuild

import (
	"encoding/json"
	"errors"
	"testing"
)

// An activity type outside the int32 range is refused, never converted:
// with a 32-bit int, 2^32+105 would otherwise wrap onto 105 (a build).
// The lines are literals so the test also compiles and runs with a 32-bit
// int (GOARCH=386).
func TestJSONActivityType(t *testing.T) {
	for _, c := range []struct {
		in   any
		want int
		ok   bool
	}{
		{json.Number("105"), 105, true},
		{json.Number("0"), 0, true},
		{json.Number("2147483647"), 2147483647, true},
		{json.Number("-2147483648"), -2147483648, true},
		{json.Number("2147483648"), 0, false},
		{json.Number("-2147483649"), 0, false},
		{json.Number("4294967401"), 0, false}, // 2^32+105
		{json.Number("4294967398"), 0, false}, // 2^32+102
		{json.Number("9223372036854775807"), 0, false},
		{json.Number("1.5"), 0, false},
		{json.Number("1e2"), 0, false},
		{"105", 0, false},
		{nil, 0, false},
	} {
		got, ok := jsonActivityType(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("jsonActivityType(%#v) = %d, %v; want %d, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestMonitorRefusesOutOfRangeActivityType(t *testing.T) {
	for name, line := range map[string]string{
		"2^32+105 (wraps onto build)":  `@nix {"action":"start","fields":["` + drvA + `","",1,1],"id":9301,"level":3,"parent":0,"text":"","type":4294967401}`,
		"2^32+102 (wraps onto builds)": `@nix {"action":"start","id":9302,"level":4,"parent":0,"text":"","type":4294967398}`,
		"above int32":                  `@nix {"action":"start","id":9303,"level":4,"parent":0,"text":"","type":2147483648}`,
	} {
		lines := stream(missing(drvA), drvA)
		lines = append(lines[:len(lines)-1], line, lines[len(lines)-1])
		mon, m := run(buildCfg(drvA), lines, clean)
		if mon.Status != MonitorInvalid || m.Invalid() == "" {
			t.Errorf("%s: status %s (invalid %q), want invalid", name, mon.Status, m.Invalid())
		}
	}
}

func TestRegistrationStreamRefusesOutOfRangeActivityType(t *testing.T) {
	// The K5 stream with its type-102 activity started as 2^32+102.
	s := append(without(k5Stream, 2, 7),
		`@nix {"action":"start","id":9,"level":0,"parent":0,"text":"","type":4294967398}`,
		`@nix {"action":"stop","id":9}`)
	if err := CheckRegistrationStream(lines(s), 0, true); !errors.Is(err, ErrRegistrationStream) {
		t.Errorf("out-of-range activity type accepted (%v)", err)
	}
}
