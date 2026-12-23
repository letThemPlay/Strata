package hostbuild

import (
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Strict decoder for raw `nix derivation show --recursive` output (§4).
// Strata validates the raw output and keeps no normalised copy; this
// decoder only checks it and extracts what planning needs. It recognizes
// every output kind of the pinned schema (derivation-v4.yaml), then refuses
// floating, deferred and impure outputs categorically (N14: §4 "recognized
// then refused", §5.1), so that no such derivation reaches planning, root
// registration or the build. Anything the schema doesn't define is
// refused too. Every refusal here is `refused-schema`, before any build.

// RefusedSchema is the refusal code for derivation JSON that doesn't match
// the strict schema (§4).
const RefusedSchema = "refused-schema"

// ErrSchema wraps every decoder refusal.
var ErrSchema = errors.New(RefusedSchema)

// MaxDerivationJSONBytes bounds the input (the real 3,503-derivation NixOS
// closure of the S6 spike was 14 MB).
const MaxDerivationJSONBytes = 256 << 20

const storeDir = "/nix/store/"

// Output kinds (derivation-v4.yaml `output/overall`).
const (
	OutputInputAddressed = "input-addressed"
	OutputFixed          = "fixed"
	OutputFloating       = "floating"
	OutputDeferred       = "deferred"
	OutputImpure         = "impure"
)

var (
	// Store path base name (store-path-v1.yaml, restricted to Nix's name
	// grammar as in §5.3 guard 1).
	baseNamePattern = regexp.MustCompile(`^[0-9abcdfghijklmnpqrsvwxyz]{32}-[0-9A-Za-z+._?=-]+$`)
	// Output names: Nix's store-path name characters.
	outputNamePattern = regexp.MustCompile(`^[0-9A-Za-z+._?=-]+$`)
)

// DrvOutput is one output of a derivation.
type DrvOutput struct {
	Kind string
	// Path is the full store path (input-addressed outputs only).
	Path string
	// Method is the content-address method (fixed, floating, impure).
	Method string
	// Hash is the SRI hash (fixed outputs only).
	Hash string
	// HashAlgo is the hash algorithm (floating and impure outputs).
	HashAlgo string
}

// Derivation is the planning-relevant content of one derivation.
type Derivation struct {
	Path    string // full store path of the .drv
	Name    string
	System  string
	Builder string
	Outputs map[string]DrvOutput
	// InputDrvs maps the full path of each input derivation to the output
	// names used.
	InputDrvs map[string][]string
	// InputSrcs are the full store paths of the input sources.
	InputSrcs []string
	// StructuredAttrs is true when the derivation has structured attrs.
	StructuredAttrs bool
	// NoChroot and RequiredSystemFeatures are parsed as the pinned Nix
	// parses them ([C] libstore/derivation-options.cc:36-68).
	NoChroot               bool
	RequiredSystemFeatures []string
}

// Closure is a validated `derivation show --recursive` result.
type Closure struct {
	Top         string // full path of the top-level .drv
	Derivations map[string]*Derivation
}

func schemaErr(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrSchema, fmt.Sprintf(format, a...))
}

// DecodeClosure validates the raw output of
// `nix derivation show --recursive <top>` for the full store path top:
//
//   - wrapper exactly {version, derivations}, version 4;
//   - the key set equals the .drv closure of top through inputs.drvs (no
//     extra key, none missing); each key's name matches its `name`;
//   - each derivation has exactly the schema keys (+ optional
//     structuredAttrs) with the schema types; inputs exactly {srcs, drvs};
//     inputs.drvs values exactly {outputs, dynamicOutputs: {}};
//   - each output is one of the five schema kinds; anything else, and
//     duplicate object keys anywhere, are refused.
func DecodeClosure(data []byte, top string) (*Closure, error) {
	if len(data) > MaxDerivationJSONBytes {
		return nil, schemaErr("derivation JSON larger than %d bytes", MaxDerivationJSONBytes)
	}
	topBase, ok := strings.CutPrefix(top, storeDir)
	if !ok || !isDrvBase(topBase) {
		return nil, schemaErr("top-level derivation %q is not a .drv store path", top)
	}
	v, err := strictDecode(data)
	if err != nil {
		return nil, schemaErr("%v", err)
	}
	wrapper, ok := v.(map[string]any)
	if !ok || !keysExactly(wrapper, "version", "derivations") {
		return nil, schemaErr("wrapper is not exactly {version, derivations}")
	}
	if !isVersion4(wrapper["version"]) {
		return nil, schemaErr("wrapper version is not 4")
	}
	drvs, ok := wrapper["derivations"].(map[string]any)
	if !ok {
		return nil, schemaErr("derivations is not an object")
	}

	c := &Closure{Top: top, Derivations: map[string]*Derivation{}}
	keys := make([]string, 0, len(drvs))
	for k := range drvs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		d, err := decodeDerivation(k, drvs[k])
		if err != nil {
			return nil, err
		}
		c.Derivations[d.Path] = d
	}

	// The key set must equal the closure of top.
	reached := map[string]bool{}
	stack := []string{top}
	for len(stack) > 0 {
		p := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if reached[p] {
			continue
		}
		d, ok := c.Derivations[p]
		if !ok {
			return nil, schemaErr("derivation %s is in the closure but not in the output", p)
		}
		reached[p] = true
		for in, outs := range d.InputDrvs {
			dep, ok := c.Derivations[in]
			if ok {
				for _, o := range outs {
					if _, ok := dep.Outputs[o]; !ok {
						return nil, schemaErr("%s uses output %q, which %s does not have", p, o, in)
					}
				}
			}
			stack = append(stack, in)
		}
	}
	if len(reached) != len(c.Derivations) {
		for _, k := range keys {
			if !reached[storeDir+k] {
				return nil, schemaErr("derivation %s is not in the closure of %s", storeDir+k, top)
			}
		}
	}
	return c, nil
}

func isDrvBase(b string) bool {
	return baseNamePattern.MatchString(b) && strings.HasSuffix(b, ".drv")
}

func isVersion4(v any) bool {
	n, ok := jsonUint(v)
	return ok && n == 4
}

func decodeDerivation(key string, v any) (*Derivation, error) {
	if !isDrvBase(key) {
		return nil, schemaErr("key %q is not a .drv store path", key)
	}
	path := storeDir + key
	obj, ok := v.(map[string]any)
	if !ok {
		return nil, schemaErr("%s: not an object", path)
	}
	common := []string{"name", "version", "outputs", "inputs", "system", "builder", "args", "env"}
	_, structured := obj["structuredAttrs"]
	if structured {
		common = append(common, "structuredAttrs")
	}
	if !keysExactly(obj, common...) {
		return nil, schemaErr("%s: keys %v", path, sortedKeys(obj))
	}
	d := &Derivation{Path: path, StructuredAttrs: structured}
	var s bool
	if d.Name, s = obj["name"].(string); !s || key != key[:33]+d.Name+".drv" {
		return nil, schemaErr("%s: name does not match the key", path)
	}
	if !isVersion4(obj["version"]) {
		return nil, schemaErr("%s: version is not 4", path)
	}
	if d.System, s = obj["system"].(string); !s {
		return nil, schemaErr("%s: system is not a string", path)
	}
	if d.Builder, s = obj["builder"].(string); !s {
		return nil, schemaErr("%s: builder is not a string", path)
	}
	args, ok := obj["args"].([]any)
	if !ok {
		return nil, schemaErr("%s: args is not an array", path)
	}
	for _, a := range args {
		if _, ok := a.(string); !ok {
			return nil, schemaErr("%s: args has a non-string item", path)
		}
	}
	envObj, ok := obj["env"].(map[string]any)
	if !ok {
		return nil, schemaErr("%s: env is not an object", path)
	}
	env := make(map[string]string, len(envObj))
	for k, ev := range envObj {
		if env[k], ok = ev.(string); !ok {
			return nil, schemaErr("%s: env %q is not a string", path, k)
		}
	}
	var attrs map[string]any
	if structured {
		if attrs, ok = obj["structuredAttrs"].(map[string]any); !ok {
			return nil, schemaErr("%s: structuredAttrs is not an object", path)
		}
	}
	if err := d.decodeOptions(env, attrs); err != nil {
		return nil, err
	}
	if err := d.decodeOutputs(obj["outputs"]); err != nil {
		return nil, err
	}
	if err := d.decodeInputs(obj["inputs"]); err != nil {
		return nil, err
	}
	return d, nil
}

// decodeOptions reads __noChroot and requiredSystemFeatures exactly as the
// pinned Nix does: from structuredAttrs when the derivation has them (a
// boolean; an array of strings), otherwise from env ("1"; whitespace-
// separated). A value of the wrong type is refused-schema.
func (d *Derivation) decodeOptions(env map[string]string, attrs map[string]any) error {
	if attrs != nil {
		if v, ok := attrs["__noChroot"]; ok {
			b, ok := v.(bool)
			if !ok {
				return schemaErr("%s: structuredAttrs.__noChroot is not a boolean", d.Path)
			}
			d.NoChroot = b
		}
		if v, ok := attrs["requiredSystemFeatures"]; ok {
			arr, ok := v.([]any)
			if !ok {
				return schemaErr("%s: structuredAttrs.requiredSystemFeatures is not an array", d.Path)
			}
			for _, f := range arr {
				s, ok := f.(string)
				if !ok {
					return schemaErr("%s: requiredSystemFeatures has a non-string item", d.Path)
				}
				d.RequiredSystemFeatures = append(d.RequiredSystemFeatures, s)
			}
		}
	} else {
		d.NoChroot = env["__noChroot"] == "1"
		// tokenizeString's default separators exactly ([C]
		// libutil/include/nix/util/strings.hh:28), not strings.Fields,
		// which also splits on \v, \f and Unicode spaces.
		d.RequiredSystemFeatures = strings.FieldsFunc(env["requiredSystemFeatures"], func(r rune) bool {
			return r == ' ' || r == '\t' || r == '\n' || r == '\r'
		})
	}
	sort.Strings(d.RequiredSystemFeatures)
	d.RequiredSystemFeatures = compactStrings(d.RequiredSystemFeatures)
	return nil
}

func compactStrings(s []string) []string {
	out := s[:0]
	for i, v := range s {
		if i == 0 || v != s[i-1] {
			out = append(out, v)
		}
	}
	return out
}

func (d *Derivation) decodeOutputs(v any) error {
	outs, ok := v.(map[string]any)
	if !ok || len(outs) == 0 {
		return schemaErr("%s: outputs is not a non-empty object", d.Path)
	}
	d.Outputs = make(map[string]DrvOutput, len(outs))
	kinds := map[string]bool{}
	for name, ov := range outs {
		if !outputNamePattern.MatchString(name) {
			return schemaErr("%s: output name %q", d.Path, name)
		}
		o, err := decodeOutput(ov)
		if err != nil {
			return schemaErr("%s: output %q: %v", d.Path, name, err)
		}
		d.Outputs[name] = o
		kinds[o.Kind] = true
	}
	// All outputs of a derivation have one kind, and a fixed-output
	// derivation has exactly the output `out` (Nix's derivation types).
	if len(kinds) != 1 {
		return schemaErr("%s: outputs of different kinds", d.Path)
	}
	if kinds[OutputFixed] {
		if _, ok := d.Outputs["out"]; !ok || len(d.Outputs) != 1 {
			return schemaErr("%s: fixed-output derivation without exactly the output out", d.Path)
		}
	}
	for _, k := range []string{OutputFloating, OutputDeferred, OutputImpure} {
		if kinds[k] {
			return schemaErr("%s: %s outputs are not supported", d.Path, k)
		}
	}
	return nil
}

// caMethod: content-address methods (content-address-v1.yaml).
func caMethod(m string) bool {
	switch m {
	case "flat", "nar", "text", "git":
		return true
	}
	return false
}

// hashAlgo: hash algorithms (hash-v1.yaml).
func hashAlgo(a string) bool {
	switch a {
	case "blake3", "md5", "sha1", "sha256", "sha512":
		return true
	}
	return false
}

// sriDigestBytes: SRI algorithms accepted for fixed outputs (§4) and their
// digest lengths; 0 for anything else.
func sriDigestBytes(algo string) int {
	switch algo {
	case "sha256":
		return 32
	case "sha512":
		return 64
	}
	return 0
}

func decodeOutput(v any) (DrvOutput, error) {
	o, ok := v.(map[string]any)
	if !ok {
		return DrvOutput{}, errors.New("not an object")
	}
	str := func(k string) (string, bool) { s, ok := o[k].(string); return s, ok }
	switch {
	case keysExactly(o, "path"):
		p, ok := str("path")
		if !ok || !baseNamePattern.MatchString(p) || strings.HasSuffix(p, ".drv") {
			return DrvOutput{}, errors.New("invalid input-addressed path")
		}
		return DrvOutput{Kind: OutputInputAddressed, Path: storeDir + p}, nil
	case keysExactly(o, "method", "hash"):
		m, ok1 := str("method")
		h, ok2 := str("hash")
		if !ok1 || !ok2 || (m != "flat" && m != "nar") {
			return DrvOutput{}, fmt.Errorf("fixed output with method %q (want flat or nar)", m)
		}
		if !validSRI(h) {
			return DrvOutput{}, fmt.Errorf("fixed output hash %q is not SRI sha256 or sha512", h)
		}
		return DrvOutput{Kind: OutputFixed, Method: m, Hash: h}, nil
	case keysExactly(o, "method", "hashAlgo"):
		m, ok1 := str("method")
		a, ok2 := str("hashAlgo")
		if !ok1 || !ok2 || !caMethod(m) || !hashAlgo(a) {
			return DrvOutput{}, errors.New("invalid floating output")
		}
		return DrvOutput{Kind: OutputFloating, Method: m, HashAlgo: a}, nil
	case len(o) == 0:
		return DrvOutput{Kind: OutputDeferred}, nil
	case keysExactly(o, "method", "hashAlgo", "impure"):
		m, ok1 := str("method")
		a, ok2 := str("hashAlgo")
		if imp, ok := o["impure"].(bool); !ok1 || !ok2 || !ok || !imp || !caMethod(m) || !hashAlgo(a) {
			return DrvOutput{}, errors.New("invalid impure output")
		}
		return DrvOutput{Kind: OutputImpure, Method: m, HashAlgo: a}, nil
	}
	return DrvOutput{}, fmt.Errorf("unknown output form %v", sortedKeys(o))
}

// validSRI: `sha256-<base64>` or `sha512-<base64>` whose standard base64
// decodes to exactly the digest length.
func validSRI(h string) bool {
	algo, b64, ok := strings.Cut(h, "-")
	n := sriDigestBytes(algo)
	if !ok || n == 0 {
		return false
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(b64)
	return err == nil && len(raw) == n
}

func (d *Derivation) decodeInputs(v any) error {
	in, ok := v.(map[string]any)
	if !ok || !keysExactly(in, "srcs", "drvs") {
		return schemaErr("%s: inputs is not exactly {srcs, drvs}", d.Path)
	}
	srcs, ok := in["srcs"].([]any)
	if !ok {
		return schemaErr("%s: inputs.srcs is not an array", d.Path)
	}
	seen := map[string]bool{}
	for _, s := range srcs {
		b, ok := s.(string)
		if !ok || !baseNamePattern.MatchString(b) || seen[b] {
			return schemaErr("%s: invalid or duplicate input source %v", d.Path, s)
		}
		seen[b] = true
		d.InputSrcs = append(d.InputSrcs, storeDir+b)
	}
	drvs, ok := in["drvs"].(map[string]any)
	if !ok {
		return schemaErr("%s: inputs.drvs is not an object", d.Path)
	}
	d.InputDrvs = make(map[string][]string, len(drvs))
	for k, dv := range drvs {
		if !isDrvBase(k) {
			return schemaErr("%s: input derivation key %q", d.Path, k)
		}
		obj, ok := dv.(map[string]any)
		if !ok || !keysExactly(obj, "outputs", "dynamicOutputs") {
			return schemaErr("%s: input %s is not exactly {outputs, dynamicOutputs}", d.Path, k)
		}
		if dyn, ok := obj["dynamicOutputs"].(map[string]any); !ok || len(dyn) != 0 {
			return schemaErr("%s: input %s has dynamic outputs", d.Path, k)
		}
		outs, ok := obj["outputs"].([]any)
		if !ok || len(outs) == 0 {
			return schemaErr("%s: input %s outputs is not a non-empty array", d.Path, k)
		}
		names := make([]string, 0, len(outs))
		dup := map[string]bool{}
		for _, o := range outs {
			s, ok := o.(string)
			if !ok || !outputNamePattern.MatchString(s) || dup[s] {
				return schemaErr("%s: input %s has an invalid or duplicate output name", d.Path, k)
			}
			dup[s] = true
			names = append(names, s)
		}
		sort.Strings(names)
		d.InputDrvs[storeDir+k] = names
	}
	return nil
}
