package hostbuild

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Fixtures (testdata/derivations): the six single-derivation files are the
// pinned Nix client's `nix derivation show` output for each output kind
// (S6 spike, fixtures/f.nix). mes-src-closure.json is the closed
// 58-derivation sub-closure of mes-src-0.27.1 extracted from the real
// 3,503-derivation NixOS closure of the S1/S6 spike (pinned Nix), re-encoded
// with sorted keys; its content is unchanged.
const mesTop = "/nix/store/h6pi2cyw7j5liy0fbzq8i1ippcqwdjd3-mes-src-0.27.1.drv"

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "derivations", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func onlyKey(t *testing.T, data []byte) string {
	t.Helper()
	var w struct{ Derivations map[string]json.RawMessage }
	if err := json.Unmarshal(data, &w); err != nil || len(w.Derivations) != 1 {
		t.Fatalf("fixture: %v", err)
	}
	for k := range w.Derivations {
		return storeDir + k
	}
	return ""
}

func TestDecodeRealClosure(t *testing.T) {
	c, err := DecodeClosure(fixture(t, "mes-src-closure.json"), mesTop)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Derivations) != 58 {
		t.Errorf("%d derivations, want 58", len(c.Derivations))
	}
	kinds := map[string]int{}
	multi, srcs := 0, 0
	for _, d := range c.Derivations {
		for _, o := range d.Outputs {
			kinds[o.Kind]++
		}
		if len(d.Outputs) > 1 {
			multi++
		}
		srcs += len(d.InputSrcs)
	}
	if kinds[OutputInputAddressed] == 0 || kinds[OutputFixed] == 0 || multi == 0 || srcs == 0 ||
		kinds[OutputFloating]+kinds[OutputDeferred]+kinds[OutputImpure] != 0 {
		t.Errorf("unexpected shape: kinds %v, multi-output %d, srcs %d", kinds, multi, srcs)
	}
	top := c.Derivations[mesTop]
	if top == nil || top.Name != "mes-src-0.27.1" {
		t.Fatalf("top: %+v", top)
	}
}

// TestDecodeFullSpikeClosure runs over the full 3,503-derivation closure
// when it is available (14 MB, not committed): set STRATA_DRV_CLOSURE to
// the JSON file and STRATA_DRV_CLOSURE_TOP to its top-level .drv path.
func TestDecodeFullSpikeClosure(t *testing.T) {
	path, top := os.Getenv("STRATA_DRV_CLOSURE"), os.Getenv("STRATA_DRV_CLOSURE_TOP")
	if path == "" || top == "" {
		t.Skip("STRATA_DRV_CLOSURE and STRATA_DRV_CLOSURE_TOP not set")
	}
	data, err := os.ReadFile(path) //nolint:gosec // Test fixture path chosen by the developer.
	if err != nil {
		t.Fatal(err)
	}
	c, err := DecodeClosure(data, top)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d derivations decoded", len(c.Derivations))
}

func TestDecodeOutputKinds(t *testing.T) {
	cases := []struct {
		name     string
		data     []byte
		top      string
		kind     string
		noChroot bool
		features []string
	}{
		{"fetchurl (fixed, flat)", fixture(t, "fetchurl.json"), "", OutputFixed, false, nil},
		{"__noChroot in env", fixture(t, "nochroot.json"), "", OutputInputAddressed, true, nil},
		{"structured attrs", fixture(t, "structured.json"), "", OutputInputAddressed, true, []string{"kvm"}},
	}
	for _, c := range cases {
		top := c.top
		if top == "" {
			top = onlyKey(t, c.data)
		}
		cl, err := DecodeClosure(c.data, top)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		d := cl.Derivations[top]
		if d.Outputs["out"].Kind != c.kind || d.NoChroot != c.noChroot || strings.Join(d.RequiredSystemFeatures, ",") != strings.Join(c.features, ",") {
			t.Errorf("%s: %+v", c.name, d)
		}
	}
	fx, _ := DecodeClosure(fixture(t, "fetchurl.json"), onlyKey(t, fixture(t, "fetchurl.json")))
	for _, d := range fx.Derivations {
		if o := d.Outputs["out"]; o.Method != "flat" || o.Hash != "sha256-LXEWQrcmsEQBYnyp+6wy9chTD7GQPMTbAiWHF5IaSIE=" {
			t.Errorf("fixed output: %+v", o)
		}
	}
}

// mutate decodes the real closure, applies f and re-encodes it.
func mutate(t *testing.T, f func(drvs map[string]any)) []byte {
	t.Helper()
	var w map[string]any
	if err := json.Unmarshal(fixture(t, "mes-src-closure.json"), &w); err != nil {
		t.Fatal(err)
	}
	f(w["derivations"].(map[string]any))
	b, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

const mesTopKey = "h6pi2cyw7j5liy0fbzq8i1ippcqwdjd3-mes-src-0.27.1.drv"

// pick returns a derivation of the closure satisfying cond.
func pick(drvs map[string]any, cond func(map[string]any) bool) map[string]any {
	for _, v := range drvs {
		if d := v.(map[string]any); cond(d) {
			return d
		}
	}
	panic("no derivation matches")
}

func hasFixed(d map[string]any) bool {
	o, ok := d["outputs"].(map[string]any)["out"].(map[string]any)
	return ok && o["hash"] != nil
}

func hasInputs(d map[string]any) bool {
	return len(d["inputs"].(map[string]any)["drvs"].(map[string]any)) > 0
}

func isIA(d map[string]any) bool {
	o, ok := d["outputs"].(map[string]any)["out"].(map[string]any)
	return ok && o["path"] != nil
}

func TestDecodeClosureRefusals(t *testing.T) {
	top := func(d map[string]any) map[string]any { return d[mesTopKey].(map[string]any) }
	cases := map[string]func(map[string]any){
		"unknown derivation key":   func(d map[string]any) { top(d)["outputChecks"] = map[string]any{} },
		"missing derivation key":   func(d map[string]any) { delete(top(d), "args") },
		"name differs from key":    func(d map[string]any) { top(d)["name"] = "mes-src" },
		"derivation version 3":     func(d map[string]any) { top(d)["version"] = 3 },
		"derivation version \"4\"": func(d map[string]any) { top(d)["version"] = "4" },
		"derivation version 4.5":   func(d map[string]any) { top(d)["version"] = 4.5 },
		"system not a string":      func(d map[string]any) { top(d)["system"] = 1 },
		"args item not a string":   func(d map[string]any) { top(d)["args"] = []any{"-c", 1} },
		"env value not a string":   func(d map[string]any) { top(d)["env"].(map[string]any)["x"] = true },
		"structuredAttrs array":    func(d map[string]any) { top(d)["structuredAttrs"] = []any{} },
		"inputs extra key":         func(d map[string]any) { top(d)["inputs"].(map[string]any)["x"] = []any{} },
		"inputs.srcs not store paths": func(d map[string]any) {
			top(d)["inputs"].(map[string]any)["srcs"] = []any{"/nix/store/abc"}
		},
		"input drvs value as array (older schema)": func(d map[string]any) {
			dd := pick(d, hasInputs)
			for k := range dd["inputs"].(map[string]any)["drvs"].(map[string]any) {
				dd["inputs"].(map[string]any)["drvs"].(map[string]any)[k] = []any{"out"}
			}
		},
		"dynamic outputs": func(d map[string]any) {
			dd := pick(d, hasInputs)
			for _, v := range dd["inputs"].(map[string]any)["drvs"].(map[string]any) {
				v.(map[string]any)["dynamicOutputs"] = map[string]any{"out": map[string]any{"outputs": []any{"x"}, "dynamicOutputs": map[string]any{}}}
			}
		},
		"input uses a nonexistent output": func(d map[string]any) {
			dd := pick(d, hasInputs)
			for _, v := range dd["inputs"].(map[string]any)["drvs"].(map[string]any) {
				v.(map[string]any)["outputs"] = []any{"nonexistent"}
			}
		},
		"input with no outputs": func(d map[string]any) {
			dd := pick(d, hasInputs)
			for _, v := range dd["inputs"].(map[string]any)["drvs"].(map[string]any) {
				v.(map[string]any)["outputs"] = []any{}
			}
		},
		"dependency missing from output": func(d map[string]any) {
			for k := range top(d)["inputs"].(map[string]any)["drvs"].(map[string]any) {
				delete(d, k)
				return
			}
		},
		"extra derivation outside the closure": func(d map[string]any) {
			extra := map[string]any{}
			for k, v := range top(d) {
				extra[k] = v
			}
			extra["name"] = "extra"
			d["0000000000000000000000000000000z-extra.drv"] = extra
		},
		"input-addressed output with an extra key": func(d map[string]any) {
			pick(d, isIA)["outputs"].(map[string]any)["out"].(map[string]any)["hashAlgo"] = "sha256"
		},
		"input-addressed output path is a .drv": func(d map[string]any) {
			o := pick(d, isIA)["outputs"].(map[string]any)["out"].(map[string]any)
			o["path"] = o["path"].(string) + ".drv"
		},
		"input-addressed output path with store dir": func(d map[string]any) {
			o := pick(d, isIA)["outputs"].(map[string]any)["out"].(map[string]any)
			o["path"] = storeDir + o["path"].(string)
		},
		"fixed output method text": func(d map[string]any) {
			pick(d, hasFixed)["outputs"].(map[string]any)["out"].(map[string]any)["method"] = "text"
		},
		"fixed output method git": func(d map[string]any) {
			pick(d, hasFixed)["outputs"].(map[string]any)["out"].(map[string]any)["method"] = "git"
		},
		"fixed output hash in hex": func(d map[string]any) {
			pick(d, hasFixed)["outputs"].(map[string]any)["out"].(map[string]any)["hash"] = "2d711642b726b04401627ca9fbac32f5c8530fb1903cc4db02258717921a4881"
		},
		"fixed output SRI sha1": func(d map[string]any) {
			pick(d, hasFixed)["outputs"].(map[string]any)["out"].(map[string]any)["hash"] = "sha1-2jmj7l5rSw0yVb/vlWAYkK/YBwk="
		},
		"fixed output SRI wrong length": func(d map[string]any) {
			pick(d, hasFixed)["outputs"].(map[string]any)["out"].(map[string]any)["hash"] = "sha256-LXEWQrcmsEQBYnyp+6wy9chTD7GQ"
		},
		"fixed output with a second output": func(d map[string]any) {
			o := pick(d, hasFixed)["outputs"].(map[string]any)
			o["dev"] = o["out"]
		},
		"mixed output kinds": func(d map[string]any) {
			pick(d, isIA)["outputs"].(map[string]any)["extra"] = map[string]any{}
		},
		"unknown output form": func(d map[string]any) {
			pick(d, isIA)["outputs"].(map[string]any)["out"] = map[string]any{"path": "x", "method": "nar"}
		},
		"no outputs": func(d map[string]any) { top(d)["outputs"] = map[string]any{} },
		"structured __noChroot not a boolean": func(d map[string]any) {
			top(d)["structuredAttrs"] = map[string]any{"__noChroot": "1"}
		},
		"structured requiredSystemFeatures a string": func(d map[string]any) {
			top(d)["structuredAttrs"] = map[string]any{"requiredSystemFeatures": "kvm"}
		},
		"structured requiredSystemFeatures non-string item": func(d map[string]any) {
			top(d)["structuredAttrs"] = map[string]any{"requiredSystemFeatures": []any{1}}
		},
	}
	for name, f := range cases {
		_, err := DecodeClosure(mutate(t, f), mesTop)
		if !errors.Is(err, ErrSchema) {
			t.Errorf("%s: err = %v, want refused-schema", name, err)
		}
		t.Logf("%s: %v", name, err)
	}

	good := string(fixture(t, "mes-src-closure.json"))
	text := map[string]string{
		"duplicate key in a derivation": strings.Replace(good, `"name":"mes-src-0.27.1",`, `"name":"mes-src-0.27.1","name":"mes-src-0.27.1",`, 1),
		"duplicate derivation key":      strings.Replace(good, `{"derivations":{`, `{"derivations":{"`+mesTopKey+`":{},`, 1),
		"wrapper version 3":             strings.Replace(good, `,"version":4}`+"", `,"version":3}`, 1),
		"wrapper extra key":             strings.Replace(good, `{"derivations":`, `{"extra":1,"derivations":`, 1),
		"trailing data":                 good + "{}",
		"not JSON":                      good[:len(good)/2],
	}
	if !strings.HasSuffix(good, `,"version":4}`) {
		t.Fatal("fixture layout changed")
	}
	text["wrapper version 3"] = strings.TrimSuffix(good, `,"version":4}`) + `,"version":3}`
	for name, s := range text {
		if _, err := DecodeClosure([]byte(s), mesTop); !errors.Is(err, ErrSchema) {
			t.Errorf("%s: err = %v, want refused-schema", name, err)
		}
	}
	for _, top := range []string{"", mesTopKey, "/nix/store/" + strings.Repeat("e", 32) + "-x", "/nix/store/../x.drv"} {
		if _, err := DecodeClosure([]byte(good), top); !errors.Is(err, ErrSchema) {
			t.Errorf("top %q: err = %v", top, err)
		}
	}
	// A valid closure for another top: its key set isn't that top's closure.
	if _, err := DecodeClosure([]byte(good), "/nix/store/"+strings.Repeat("e", 32)+"-other.drv"); !errors.Is(err, ErrSchema) {
		t.Errorf("other top: %v", err)
	}
}

// TestDerivationOptions: __noChroot and requiredSystemFeatures are read as
// the pinned Nix reads them (derivation-options.cc:36-68).
func TestDerivationOptions(t *testing.T) {
	cases := []struct {
		name     string
		env      map[string]string
		attrs    map[string]any
		noChroot bool
		features string
	}{
		{"env 1", map[string]string{"__noChroot": "1"}, nil, true, ""},
		{"env empty", map[string]string{"__noChroot": ""}, nil, false, ""},
		{"env true", map[string]string{"__noChroot": "true"}, nil, false, ""},
		{"env features", map[string]string{"requiredSystemFeatures": " kvm\tbig-parallel\nkvm "}, nil, false, "big-parallel,kvm"},
		{"env recursive-nix", map[string]string{"requiredSystemFeatures": "recursive-nix"}, nil, false, "recursive-nix"},
		{"structured true", nil, map[string]any{"__noChroot": true}, true, ""},
		{"structured false", nil, map[string]any{"__noChroot": false}, false, ""},
		{"structured ignores env", map[string]string{"__noChroot": "1", "requiredSystemFeatures": "kvm"}, map[string]any{}, false, ""},
		{"structured features", nil, map[string]any{"requiredSystemFeatures": []any{"recursive-nix", "kvm"}}, false, "kvm,recursive-nix"},
	}
	for _, c := range cases {
		d := &Derivation{Path: mesTop}
		if err := d.decodeOptions(c.env, c.attrs); err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if d.NoChroot != c.noChroot || strings.Join(d.RequiredSystemFeatures, ",") != c.features {
			t.Errorf("%s: noChroot %v features %v", c.name, d.NoChroot, d.RequiredSystemFeatures)
		}
	}
}

// TestUnsupportedOutputKindsRefused (N14): floating, deferred and impure
// outputs are recognized, then refused `refused-schema` by the decoder,
// wherever they are in the closure, so that no such derivation reaches
// planning or the build. The refusal is a decoder error, not a build
// classification: nothing has started.
func TestUnsupportedOutputKindsRefused(t *testing.T) {
	// ca.json and deferred.json are merged: the deferred derivation's input
	// is the floating one, so neither alone is a closed closure.
	var ca, def map[string]any
	_ = json.Unmarshal(fixture(t, "ca.json"), &ca)
	_ = json.Unmarshal(fixture(t, "deferred.json"), &def)
	for k, v := range ca["derivations"].(map[string]any) {
		def["derivations"].(map[string]any)[k] = v
	}
	merged, _ := json.Marshal(def)
	deferredTop := "/nix/store/bqy5z0pn4yw4j0ji1p56s6kv190dah2g-fx-deferred.drv"

	cases := []struct {
		name, kind string
		data       []byte
		top        string
	}{
		{"floating (pinned fixture)", OutputFloating, fixture(t, "ca.json"), ""},
		{"impure (pinned fixture)", OutputImpure, fixture(t, "impure.json"), ""},
		{"deferred top over a floating input", "", merged, deferredTop},
	}
	for _, c := range cases {
		top := c.top
		if top == "" {
			top = onlyKey(t, c.data)
		}
		cl, err := DecodeClosure(c.data, top)
		if !errors.Is(err, ErrSchema) || cl != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if c.kind != "" && !strings.Contains(err.Error(), c.kind+" outputs are not supported") {
			t.Errorf("%s: reason %v", c.name, err)
		}
		if !strings.HasPrefix(err.Error(), RefusedSchema+":") {
			t.Errorf("%s: code %v", c.name, err)
		}
	}
	// The kinds are recognized as such (not as unknown forms).
	for kind, out := range map[string]any{
		OutputFloating: map[string]any{"method": "nar", "hashAlgo": "sha256"},
		OutputDeferred: map[string]any{},
		OutputImpure:   map[string]any{"method": "nar", "hashAlgo": "sha256", "impure": true},
	} {
		if o, err := decodeOutput(out); err != nil || o.Kind != kind {
			t.Errorf("%s: %+v %v", kind, o, err)
		}
	}
	// A deferred or floating output deep in the real closure is refused.
	data := mutate(t, func(d map[string]any) {
		outs := pick(d, isIA)["outputs"].(map[string]any)
		for name := range outs {
			outs[name] = map[string]any{}
		}
	})
	if _, err := DecodeClosure(data, mesTop); !errors.Is(err, ErrSchema) || !strings.Contains(err.Error(), "deferred outputs are not supported") {
		t.Errorf("deferred in the real closure: %v", err)
	}
}
