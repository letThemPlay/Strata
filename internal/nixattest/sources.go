package nixattest

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path"
	"strings"
)

// Configuration source tracking (§10.3). Includes follow the pinned Nix
// exactly ([C] libutil/configuration.cc:110-170): comments start at '#';
// lines are split on whitespace; `include P` and `!include P` resolve P
// lexically against the including file's directory; an existing path that
// can't be read is silently skipped by Nix, which the producer treats as
// incomplete; a missing `include` makes Nix fail (incomplete here), a
// missing `!include` is recorded as missing.

// StatInfo is the lstat result the tracker needs.
type StatInfo struct {
	Mode    fs.FileMode
	Dev     uint64
	Ino     uint64
	Size    int64
	MtimeNs int64
	CtimeNs int64
}

// FS is the filesystem as the producer (root) sees it.
type FS interface {
	Lstat(p string) (StatInfo, error) // errors wrap fs.ErrNotExist when absent
	Readlink(p string) (string, error)
	ReadFile(p string, limit int64) ([]byte, error)
}

const (
	maxLinkHops     = 40
	maxIncludeDepth = 16
	maxConfBytes    = 1 << 20
	storePrefix     = "/nix/store/"
)

// NixConfFile is the system configuration file ($NIX_CONF_DIR is absent).
const NixConfFile = "/etc/nix/nix.conf"

// UserConfFiles are Nix's candidate user files for the daemon's
// environment (no NIX_USER_CONF_FILES, NIX_CONFIG_HOME, XDG_CONFIG_HOME,
// XDG_CONFIG_DIRS or HOME): $HOME from passwd ([C] libutil/users.cc).
func UserConfFiles(home string) []string {
	return []string{path.Join(home, ".config/nix/nix.conf"), "/etc/xdg/nix/nix.conf"}
}

// CollectSources records every source the daemon's configuration loader
// would read, in Nix's order.
func CollectSources(fsys FS, home string) ([]Source, error) {
	if !path.IsAbs(home) {
		return nil, incomplete("home directory %q is not absolute", home)
	}
	var out []Source
	if err := collect(fsys, NixConfFile, RoleNixConf, "", 0, &out); err != nil {
		return nil, err
	}
	files := UserConfFiles(home)
	for i := len(files) - 1; i >= 0; i-- { // Nix applies them in reverse
		if err := collect(fsys, files[i], RoleUser, "", 0, &out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func collect(fsys FS, p, role, from string, depth int, out *[]Source) error {
	if depth > maxIncludeDepth {
		return incomplete("includes nested more than %d deep", maxIncludeDepth)
	}
	src, err := resolveSource(fsys, p)
	if err != nil {
		return err
	}
	src.Role, src.IncludedFrom = role, from
	*out = append(*out, src)
	if src.Missing != nil && len(src.Links) > 0 {
		// Nix's pathExists uses lstat: a dangling link "exists", and its
		// read then fails and is silently skipped. Existing but unreadable
		// is incomplete (§10.3).
		return incomplete("source %s is a dangling symbolic link", p)
	}
	if src.Missing != nil {
		switch role {
		case RoleInclude:
			return incomplete("mandatory include %s (from %s) is missing", p, from)
		case RoleNixConf, RoleUser, RoleOptionalInclude:
			return nil
		}
	}
	data, err := fsys.ReadFile(p, maxConfBytes)
	if err != nil {
		return incomplete("source %s exists but can't be read: %v", p, err)
	}
	includes, err := ParseIncludes(string(data), p)
	if err != nil {
		return err
	}
	for _, inc := range includes {
		r := RoleInclude
		if inc.Optional {
			r = RoleOptionalInclude
		}
		if err := collect(fsys, inc.Path, r, p, depth+1, out); err != nil {
			return err
		}
	}
	return nil
}

// Include is one include directive.
type Include struct {
	Path     string
	Optional bool
}

// ParseIncludes returns the include directives of a configuration file in
// order, failing on lines the pinned Nix would refuse.
func ParseIncludes(contents, file string) ([]Include, error) {
	var out []Include
	for _, line := range strings.Split(contents, "\n") {
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		tokens := strings.FieldsFunc(line, func(r rune) bool {
			return r == ' ' || r == '\t' || r == '\n' || r == '\r'
		})
		if len(tokens) == 0 {
			continue
		}
		if len(tokens) < 2 {
			return nil, incomplete("syntax error in a line of %s", file)
		}
		if tokens[0] == "include" || tokens[0] == "!include" {
			if len(tokens) != 2 {
				return nil, incomplete("syntax error in an include line of %s", file)
			}
			p := tokens[1]
			if !path.IsAbs(p) {
				p = path.Join(path.Dir(file), p)
			}
			out = append(out, Include{Path: path.Clean(p), Optional: tokens[0] == "!include"})
			continue
		}
		if tokens[1] != "=" {
			return nil, incomplete("syntax error in a line of %s", file)
		}
	}
	return out, nil
}

// resolveSource walks p component by component, recording every symbolic
// link, and either the final real path (with metadata for a non-store
// file) or the nearest existing ancestor of a missing path.
func resolveSource(fsys FS, p string) (Source, error) {
	src := Source{Path: p, Links: []Link{}}
	if !path.IsAbs(p) {
		return src, incomplete("source path %q is not absolute", p)
	}
	rem := splitPath(p)
	cur := "/"
	hops := 0
	for len(rem) > 0 {
		c := rem[0]
		rem = rem[1:]
		if c == ".." {
			cur = path.Dir(cur)
			continue
		}
		next := path.Join(cur, c)
		st, err := fsys.Lstat(next)
		if errors.Is(err, fs.ErrNotExist) {
			a, err := fsys.Lstat(cur)
			if err != nil {
				return src, incomplete("ancestor %s of %s: %v", cur, p, err)
			}
			src.Missing = &Missing{Ancestor: cur, Dev: a.Dev, Ino: a.Ino, CtimeNs: a.CtimeNs, FirstMissing: next}
			return src, nil
		}
		if err != nil {
			return src, incomplete("lstat %s: %v", next, err)
		}
		if st.Mode&fs.ModeSymlink != 0 {
			if hops++; hops > maxLinkHops {
				return src, incomplete("too many symbolic links resolving %s", p)
			}
			t, err := fsys.Readlink(next)
			if err != nil {
				return src, incomplete("readlink %s: %v", next, err)
			}
			src.Links = append(src.Links, Link{Path: next, Dev: st.Dev, Ino: st.Ino, CtimeNs: st.CtimeNs, Target: t})
			if path.IsAbs(t) {
				cur = "/"
			}
			rem = append(splitPath(t), rem...)
			continue
		}
		if len(rem) > 0 && !st.Mode.IsDir() {
			return src, incomplete("%s is not a directory", next)
		}
		cur = next
	}
	src.Real = cur
	if strings.HasPrefix(cur, storePrefix) {
		src.Store = true
		return src, nil
	}
	st, err := fsys.Lstat(cur)
	if err != nil {
		return src, incomplete("lstat %s: %v", cur, err)
	}
	if !st.Mode.IsRegular() {
		return src, incomplete("source %s is not a regular file", cur)
	}
	src.File = &FileMeta{Dev: st.Dev, Ino: st.Ino, Size: st.Size, MtimeNs: st.MtimeNs, CtimeNs: st.CtimeNs}
	return src, nil
}

func splitPath(p string) []string {
	var out []string
	for _, c := range strings.Split(p, "/") {
		if c != "" && c != "." {
			out = append(out, c)
		}
	}
	return out
}

// CheckUnchanged applies §10.2 step 5: every non-store source file, every
// recorded symbolic link and every missing source's ancestor directory has
// ctime ≤ the daemon's start (wall clock, µs).
func CheckUnchanged(sources []Source, startRealtimeUS uint64) error {
	if startRealtimeUS > math.MaxInt64/1000 {
		return incomplete("start timestamp out of range")
	}
	limit := int64(startRealtimeUS) * 1000
	for _, s := range sources {
		for _, l := range s.Links {
			if l.CtimeNs > limit {
				return incomplete("symbolic link %s changed after the daemon started", l.Path)
			}
		}
		if s.File != nil && s.File.CtimeNs > limit {
			return incomplete("source %s changed after the daemon started", s.Real)
		}
		if s.Missing != nil && s.Missing.CtimeNs > limit {
			return incomplete("directory %s (ancestor of missing %s) changed after the daemon started", s.Missing.Ancestor, s.Path)
		}
		if s.Real == "" && s.Missing == nil {
			return fmt.Errorf("%w: source %s has neither a real path nor a missing record", ErrIncomplete, s.Path)
		}
	}
	return nil
}
