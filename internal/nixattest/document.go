// Package nixattest implements the daemon-effective configuration
// attestation of PR 5b (docs/architecture/host-build-design-addendum.md
// §10, stage 5b-5): a root-run producer, started by nix-daemon.service as
// ExecStartPost, derives the running daemon's settings from its exact
// startup context and publishes an allowlisted summary; the controller-side
// reader treats that file as untrusted until every check passes.
//
// The attestation states derived values (§10.1): nothing reads the daemon's
// memory. Client-side `nix config show` is never authoritative and is never
// used as a fallback.
package nixattest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Schema is the attestation document schema.
const Schema = "strata-nix-attest/1"

// Publication.
const (
	DefaultDir = "/run/strata-nix-attest"
	FileName   = "config.json"
	// MaxBytes bounds the document the reader accepts (§10.5).
	MaxBytes = 64 << 10
	// Unit is the attested service.
	Unit = "nix-daemon.service"
)

// Document is the published attestation. Only allowlisted values are
// recorded: no raw `nix config show` output, no environment values, no
// file contents (§10.5).
type Document struct {
	Schema string `json:"schema"`

	// Daemon identity (§10.2 step 2, §10.4; N19 contract, IdentityMatches).
	// Observed by the root producer: systemd's unit properties, and the
	// process start time from /proc/<MainPID>/stat with the clock offset
	// it was converted with. The reader compares the systemd values with
	// the current unit and never reads the daemon's /proc entry.
	InvocationID             string   `json:"invocationId"`
	MainPID                  int      `json:"mainPid"`
	ExecMainPID              int      `json:"execMainPid"`
	ExecMainStartMonotonicUS uint64   `json:"execMainStartMonotonicUs"`
	ExecMainStartRealtimeUS  uint64   `json:"execMainStartRealtimeUs"`
	StartTicks               uint64   `json:"startTicks"`
	BootMinusMonoUS          int64    `json:"bootMinusMonoUs"`
	BootID                   string   `json:"bootId"`
	Argv                     []string `json:"argv"`
	// NixPackage is the configured package (nix.package); DaemonNix is
	// the daemon's actual binary, realpath(NixPackage/bin/nix) (the
	// package may be a wrapper over a component package).
	NixPackage string `json:"nixPackage"`
	DaemonNix  string `json:"daemonNix"`

	// EnvNames are the daemon's environment variable names (no values).
	EnvNames []string `json:"envNames"`

	// Sources are the configuration sources and their metadata (§10.3).
	Sources []Source `json:"sources"`

	// Settings are the derived, allowlisted values (§10.5).
	Settings Settings `json:"settings"`

	Complete bool `json:"complete"`
}

// Source roles.
const (
	RoleNixConf         = "nix.conf"
	RoleUser            = "user"
	RoleInclude         = "include"
	RoleOptionalInclude = "!include"
)

// Source is one configuration source with its resolution chain.
type Source struct {
	Path string `json:"path"` // as named: candidate path or resolved include
	Role string `json:"role"`
	// IncludedFrom is the path of the including file (includes only).
	IncludedFrom string `json:"includedFrom,omitempty"`
	// Links are the symbolic links met while resolving Path, in order.
	Links []Link `json:"links"`
	// Real is the final real path; "" if the source is missing.
	Real string `json:"real,omitempty"`
	// Store is true when Real is in /nix/store (immutable content).
	Store bool `json:"store"`
	// File is the metadata of a non-store final file.
	File *FileMeta `json:"file,omitempty"`
	// Missing describes a missing source.
	Missing *Missing `json:"missing,omitempty"`
}

// Link is a symbolic link met while resolving a source.
type Link struct {
	Path    string `json:"path"`
	Dev     uint64 `json:"dev"`
	Ino     uint64 `json:"ino"`
	CtimeNs int64  `json:"ctimeNs"`
	Target  string `json:"target"`
}

// FileMeta is the metadata of a non-store source file.
type FileMeta struct {
	Dev     uint64 `json:"dev"`
	Ino     uint64 `json:"ino"`
	Size    int64  `json:"size"`
	MtimeNs int64  `json:"mtimeNs"`
	CtimeNs int64  `json:"ctimeNs"`
}

// Missing is the nearest existing ancestor of a missing source.
type Missing struct {
	Ancestor     string `json:"ancestor"`
	Dev          uint64 `json:"dev"`
	Ino          uint64 `json:"ino"`
	CtimeNs      int64  `json:"ctimeNs"`
	FirstMissing string `json:"firstMissing"`
}

// Settings are the allowlisted derived values (§10.5). Values that could
// carry host details (builders, hooks, store URL) are reduced to booleans.
type Settings struct {
	// Sandbox is "true", "false" or "relaxed".
	Sandbox                    string        `json:"sandbox"`
	SandboxFallback            bool          `json:"sandboxFallback"`
	UseCgroups                 bool          `json:"useCgroups"`
	StoreDefault               bool          `json:"storeDefault"`
	BuildersEmpty              bool          `json:"buildersEmpty"`
	ExternalBuildersEmpty      bool          `json:"externalBuildersEmpty"`
	PreBuildHookEmpty          bool          `json:"preBuildHookEmpty"`
	PostBuildHookEmpty         bool          `json:"postBuildHookEmpty"`
	BuildHookIsDefault         bool          `json:"buildHookIsDefault"`
	RunDiffHook                bool          `json:"runDiffHook"`
	ImpureEnvEmpty             bool          `json:"impureEnvEmpty"`
	AllowedImpureHostDepsEmpty bool          `json:"allowedImpureHostDepsEmpty"`
	SandboxPaths               []SandboxPath `json:"sandboxPaths"`
	ExperimentalFeatures       []string      `json:"experimentalFeatures"`
	TrustedUsers               []string      `json:"trustedUsers"`
}

// SandboxPath is one `sandbox-paths` entry.
type SandboxPath struct {
	Target   string `json:"target"`
	Source   string `json:"source"`
	Optional bool   `json:"optional"`
}

// Encode returns the document's encoding.
func Encode(d *Document) ([]byte, error) {
	b, err := json.Marshal(d)
	if err != nil {
		return nil, fmt.Errorf("encoding attestation: %w", err)
	}
	return b, nil
}

// Decode strictly decodes a document: size bound, known fields only,
// exactly one value, the expected schema. It doesn't judge the values.
func Decode(data []byte) (*Document, error) {
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("attestation is %d bytes, more than %d", len(data), MaxBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var d Document
	if err := dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("decoding attestation: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("decoding attestation: trailing data")
	}
	if d.Schema != Schema {
		return nil, fmt.Errorf("attestation schema %q, want %q", d.Schema, Schema)
	}
	return &d, nil
}

// IdentityMatches is the N19 identity contract, shared by the producer's
// pre-publication check and the reader. Every value must be present; the
// recorded systemd identity must equal the current unit's (InvocationID,
// MainPID, ExecMainPID, ExecMainStartTimestampMonotonic and
// ExecMainStartTimestamp, with MainPID = ExecMainPID); and the recorded
// process start (start ticks, converted with the recorded offset) must lie
// in the §10.4 window around the recorded monotonic start. Monotonic and
// wall-clock values are never compared with each other.
func IdentityMatches(d *Document, p UnitProps) error {
	switch {
	case d.InvocationID == "" || d.MainPID <= 0 || d.ExecMainPID <= 0 || d.ExecMainStartMonotonicUS == 0 ||
		d.ExecMainStartRealtimeUS == 0 || d.StartTicks == 0 || d.BootID == "":
		return errors.New("recorded daemon identity is incomplete")
	case p.InvocationID == "" || p.MainPID <= 0 || p.ExecMainPID <= 0 || p.ExecMainStartMonoUS == 0 || p.ExecMainStartRealtimeUS == 0:
		return errors.New("the unit's identity properties are missing (daemon not running?)")
	case d.InvocationID != p.InvocationID:
		return errors.New("attestation is for another nix-daemon invocation (stale)")
	case d.MainPID != d.ExecMainPID || p.MainPID != p.ExecMainPID:
		return errors.New("MainPID differs from ExecMainPID")
	case d.MainPID != p.MainPID:
		return errors.New("attested MainPID differs from the unit's MainPID")
	case d.ExecMainPID != p.ExecMainPID:
		return errors.New("attested ExecMainPID differs from the unit's ExecMainPID")
	case d.ExecMainStartMonotonicUS != p.ExecMainStartMonoUS:
		return errors.New("attested ExecMainStartTimestampMonotonic differs from the unit's")
	case d.ExecMainStartRealtimeUS != p.ExecMainStartRealtimeUS:
		return errors.New("attested ExecMainStartTimestamp differs from the unit's")
	case !StartMatches(d.StartTicks, d.ExecMainStartMonotonicUS, d.BootMinusMonoUS):
		return errors.New("attested process start time is inconsistent with the unit's start")
	}
	return nil
}
