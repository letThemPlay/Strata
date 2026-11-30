package hostbuild

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
)

// Root registration client contract (§5.3 guard 3; K5 accepted
// 2026-11-29, verification document §17). The pinned Nix 2.35.6 client
// registering a valid opaque path emits exactly this activity set; the
// contract is verified only for that client (guard 6).

// RegistrationActivities is the K5 allowlist: activity types 0, 102, 103
// and 104, each exactly once.
func RegistrationActivities() []int {
	return []int{actUnknown, actRealise, actCopyPaths, actBuilds}
}

// ErrRegistrationStream is a stream that violates the K5 contract.
var ErrRegistrationStream = errors.New("registration stream violates the K5 contract")

// CheckRegistrationStream checks the registration client's complete
// internal-json stream (lines without their LF; the stream must have ended
// with a complete line) against the K5 contract: exactly one `start` each
// of types 0, 102, 103 and 104, each with parent 0 and no `fields`, each
// stopped exactly once; no `result` record; no `msg` record when the client
// exited 0. Every line must be a well-formed `@nix` record. Anything else
// is a violation. A non-zero exit is refused by the caller (guard 4) in
// any case; msg records are then permitted (Nix reports the failure).
func CheckRegistrationStream(lines [][]byte, exitCode int, complete bool) error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s", ErrRegistrationStream, fmt.Sprintf(format, a...))
	}
	if !complete {
		return bad("stream did not end with a complete line")
	}
	want := map[int]bool{}
	for _, t := range RegistrationActivities() {
		want[t] = true
	}
	seen := map[int]int{}
	open := map[uint64]int{}
	for i, line := range lines {
		if len(line) > MaxRecordBytes {
			return bad("line %d longer than %d bytes", i+1, MaxRecordBytes)
		}
		body, ok := bytes.CutPrefix(line, []byte("@nix "))
		if !ok {
			return bad("line %d without the @nix prefix", i+1)
		}
		v, err := strictDecode(body)
		if err != nil {
			return bad("line %d: %v", i+1, err)
		}
		obj, ok := v.(map[string]any)
		if !ok {
			return bad("line %d is not an object", i+1)
		}
		switch obj["action"] {
		case "start":
			if !keysExactly(obj, "action", "id", "level", "type", "text", "parent") {
				return bad("line %d: start with keys %v (fields are not permitted)", i+1, sortedKeys(obj))
			}
			id, ok := jsonUint(obj["id"])
			if !ok || id == 0 {
				return bad("line %d: invalid id", i+1)
			}
			if p, ok := jsonUint(obj["parent"]); !ok || p != 0 {
				return bad("line %d: parent is not 0", i+1)
			}
			if !validLevel(obj["level"]) {
				return bad("line %d: invalid level", i+1)
			}
			if _, ok := obj["text"].(string); !ok {
				return bad("line %d: text is not a string", i+1)
			}
			typ, ok := jsonInt(obj["type"])
			if !ok || !want[int(typ)] {
				return bad("line %d: activity type %v not permitted", i+1, obj["type"])
			}
			if _, dup := open[id]; dup {
				return bad("line %d: activity %d started twice", i+1, id)
			}
			seen[int(typ)]++
			if seen[int(typ)] > 1 {
				return bad("line %d: activity type %d repeated", i+1, typ)
			}
			open[id] = int(typ)
		case "stop":
			if !keysExactly(obj, "action", "id") {
				return bad("line %d: stop with keys %v", i+1, sortedKeys(obj))
			}
			id, ok := jsonUint(obj["id"])
			if !ok {
				return bad("line %d: invalid id", i+1)
			}
			if _, ok := open[id]; !ok {
				return bad("line %d: stop of activity %d, which is not running", i+1, id)
			}
			delete(open, id)
		case "result":
			return bad("line %d: result record", i+1)
		case "msg":
			if exitCode == 0 {
				return bad("line %d: msg record on a successful registration", i+1)
			}
		default:
			return bad("line %d: unknown action %v", i+1, obj["action"])
		}
	}
	if len(open) > 0 {
		ids := make([]int, 0, len(open))
		for _, t := range open {
			ids = append(ids, t)
		}
		sort.Ints(ids)
		return bad("activities of types %v never stopped", ids)
	}
	if exitCode == 0 {
		for t := range want {
			if seen[t] != 1 {
				return bad("activity type %d seen %d times, want exactly 1", t, seen[t])
			}
		}
	}
	return nil
}
