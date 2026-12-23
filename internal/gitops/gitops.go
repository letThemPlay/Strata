// Package gitops reads the configuration repository (M3, ADR-0025): it
// fetches the tracked branch into a bare repository with the git binary,
// and checks a commit before it may be evaluated: signed by a trusted key,
// and not a rewind of what was applied.
//
// git runs with fixed arguments and no shell, without the system or user
// Git configuration, without prompts and with only the https and ssh
// protocols. The repository is bare: nothing is checked out and no hooks
// run. Credentials never appear on a command line.
package gitops

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Errors returned by the trust checks.
var (
	// ErrUntrusted: the commit is not signed by a trusted key.
	ErrUntrusted = errors.New("not signed by a trusted key")
	// ErrRewound: the commit does not descend from the last applied
	// commit (the branch was rewound or force-pushed).
	ErrRewound = errors.New("does not descend from the last applied commit")
)

var (
	shaPattern    = regexp.MustCompile(`^[0-9a-f]{40}$`)
	branchPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,199}$`)
	// principalUnsafe matches characters not allowed in a signer's name.
	principalUnsafe = regexp.MustCompile(`[^A-Za-z0-9._1190 1190-]`)
)

// Repo is the local copy of the configuration repository.
type Repo struct {
	// Dir is the bare repository; it is created if missing.
	Dir string
	// URL is https://... or ssh://...
	URL    string
	Branch string
	// SSHKeyFile and KnownHostsFile are used for ssh:// URLs.
	SSHKeyFile     string
	KnownHostsFile string
	// TokenFile holds an access token for https:// URLs (optional).
	TokenFile string
	// AllowedSignersFile lists the trusted signing keys (OpenSSH
	// allowed_signers format).
	AllowedSignersFile string
	// Git and SSH are the binaries (defaults: "git", "ssh" from PATH).
	Git, SSH string
	// Timeout bounds each git command (default 2 minutes).
	Timeout time.Duration
	// Log receives the recovery decisions about lock files (optional).
	Log *slog.Logger

	// allowFile permits file:// remotes (tests only).
	allowFile bool
	// killGrace and reapTimeout bound a command's termination (git);
	// zero means the defaults.
	killGrace, reapTimeout time.Duration

	// mu serializes the operations that change the repository (Fetch);
	// reading commands run concurrently with them, as git allows.
	mu sync.Mutex
	// owner is the open ownership lock (prepare).
	owner *os.File
}

// Check validates the configuration.
func (r *Repo) Check() error {
	u, err := url.Parse(r.URL)
	if r.allowFile && err == nil && u.Scheme == "file" {
		return nil
	}
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "ssh") || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("repository %q: must be an https:// or ssh:// URL", r.URL)
	}
	if u.Scheme == "ssh" && (r.SSHKeyFile == "" || r.KnownHostsFile == "") {
		return fmt.Errorf("repository %q: ssh needs a key and known hosts", r.URL)
	}
	if u.Scheme == "https" && u.User != nil {
		return fmt.Errorf("repository %q: put credentials in the token file, not the URL", r.URL)
	}
	if !branchPattern.MatchString(r.Branch) || strings.Contains(r.Branch, "..") {
		return fmt.Errorf("branch %q is not a valid branch name", r.Branch)
	}
	if r.AllowedSignersFile == "" {
		return errors.New("no allowed signers file: commits cannot be verified")
	}
	return nil
}

// init creates the bare repository if needed.
func (r *Repo) init(ctx context.Context) error {
	if _, err := os.Stat(filepath.Join(r.Dir, "HEAD")); err == nil {
		return nil
	}
	if err := os.MkdirAll(r.Dir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", r.Dir, err)
	}
	return r.mutate(ctx, opInit, nil, "init", "--quiet", "--bare")
}

// fetchEnv returns the environment carrying the credentials.
func (r *Repo) fetchEnv() ([]string, error) {
	u, err := url.Parse(r.URL)
	if err != nil {
		return nil, fmt.Errorf("repository URL: %w", err)
	}
	switch u.Scheme {
	case "ssh":
		ssh := r.SSH
		if ssh == "" {
			ssh = "ssh"
		}
		for _, p := range []string{ssh, r.SSHKeyFile, r.KnownHostsFile} {
			if strings.ContainsAny(p, " \t\n'\"\\$`") {
				return nil, fmt.Errorf("path %q must not contain spaces or shell characters", p)
			}
		}
		return []string{"GIT_SSH_COMMAND=" + ssh + " -F /dev/null -i " + r.SSHKeyFile +
			" -o IdentitiesOnly=yes -o BatchMode=yes -o StrictHostKeyChecking=yes -o UserKnownHostsFile=" + r.KnownHostsFile}, nil
	case "file":
		return nil, nil
	case "https":
		if r.TokenFile == "" {
			return nil, nil
		}
		token, err := os.ReadFile(r.TokenFile)
		if err != nil {
			return nil, fmt.Errorf("read token: %w", err)
		}
		// Passed as configuration in the environment, never as an argument.
		auth := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + strings.TrimSpace(string(token))))
		return []string{
			"GIT_CONFIG_COUNT=1",
			"GIT_CONFIG_KEY_0=http.extraHeader",
			"GIT_CONFIG_VALUE_0=Authorization: Basic " + auth,
		}, nil
	}
	return nil, fmt.Errorf("repository %q: unsupported scheme", r.URL)
}

// Fetch fetches the tracked branch and returns its head commit.
//
// The commands that change the repository run one at a time, after
// prepare has established that no other process changes it and that any
// lock file left by an interrupted operation may be removed. An
// interrupted fetch returns ErrInterrupted, and no head.
func (r *Repo) Fetch(ctx context.Context) (string, error) {
	if err := r.Check(); err != nil {
		return "", err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.prepare(ctx); err != nil {
		return "", err
	}
	if err := r.init(ctx); err != nil {
		return "", err
	}
	env, err := r.fetchEnv()
	if err != nil {
		return "", err
	}
	// The branch is fetched as itself, and HEAD names it, so the bare
	// repository is a well-formed source for Nix. Maintenance runs as a
	// step of its own, below, not within the fetch.
	ref := "refs/heads/" + r.Branch
	if err := r.mutate(ctx, opFetch, env, "fetch", "--quiet", "--no-tags", "--force", "--no-auto-maintenance", "--", r.URL, "+refs/heads/"+r.Branch+":"+ref); err != nil {
		return "", err
	}
	if err := r.mutate(ctx, opSymbolicRef, nil, "symbolic-ref", "HEAD", ref); err != nil {
		return "", err
	}
	out, err := r.query(ctx, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("branch %s: %w", r.Branch, err)
	}
	// Housekeeping (git gc --auto and the like), in the foreground. Its
	// own failure doesn't fail the fetch; an interruption, or processes
	// left running, does.
	if err := r.mutate(ctx, opMaintenance, nil, "maintenance", "run", "--auto", "--quiet", "--no-detach"); err != nil {
		if errors.Is(err, ErrInterrupted) || errors.Is(err, errLeftRunning) || errors.Is(err, errUnterminated) || errors.Is(err, ErrRepoBusy) {
			return "", err
		}
		r.log().WarnContext(ctx, "git repository maintenance failed", "repository", r.Dir, "error", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// HasCommit reports whether the repository has the commit (fetched
// earlier, e.g. for pinning).
func (r *Repo) HasCommit(ctx context.Context, sha string) bool {
	if !shaPattern.MatchString(sha) {
		return false
	}
	_, err := r.query(ctx, "cat-file", "-e", sha+"^{commit}")
	return err == nil
}

// Verify checks that sha is signed by a trusted key and returns the
// signer's name (the principal in the allowed signers file). If
// lastApplied is set, sha must descend from it (or be it).
func (r *Repo) Verify(ctx context.Context, sha, lastApplied string) (string, error) {
	if !shaPattern.MatchString(sha) {
		return "", fmt.Errorf("commit %q: not a full commit ID", sha)
	}
	// Only SSH signatures are verified: git would run gpg (or gpgsm) for
	// the others, which the controller neither has nor trusts.
	kind, err := r.signatureKind(ctx, sha)
	if err != nil {
		return "", err
	}
	switch kind {
	case sigNone:
		return "", fmt.Errorf("commit %s: %w (the commit is not signed)", sha[:12], ErrUntrusted)
	case sigOpenPGP:
		return "", fmt.Errorf("commit %s: %w (it has an OpenPGP signature; only SSH signatures are trusted. "+
			"Commits made on a Git host's website are signed by the host's key: push a commit signed with your SSH key on top)", sha[:12], ErrUntrusted)
	case sigOther:
		return "", fmt.Errorf("commit %s: %w (it has an X.509 or unknown signature; only SSH signatures are trusted)", sha[:12], ErrUntrusted)
	}
	// --raw prints the ssh-keygen result on stderr; git reports it as an
	// error when the signature is not trusted.
	if _, err := r.query(ctx, "verify-commit", "--raw", sha); err != nil {
		return "", fmt.Errorf("commit %s: %w (%w)", sha[:12], ErrUntrusted, err)
	}
	signer, err := r.signer(ctx, sha)
	if err != nil {
		return "", err
	}
	if lastApplied != "" && lastApplied != sha {
		if !shaPattern.MatchString(lastApplied) {
			return "", fmt.Errorf("last applied commit %q: not a full commit ID", lastApplied)
		}
		if _, err := r.query(ctx, "merge-base", "--is-ancestor", lastApplied, sha); err != nil {
			return "", fmt.Errorf("commit %s %w %s; pin a commit explicitly to roll back", sha[:12], ErrRewound, lastApplied[:12])
		}
	}
	return signer, nil
}

// Signature kinds of a commit.
const (
	sigNone = iota
	sigSSH
	sigOpenPGP
	sigOther
)

// signatureKind reads the signature header of commit sha (gpgsig, or
// gpgsig-sha256 in a SHA-256 repository) and returns its kind.
func (r *Repo) signatureKind(ctx context.Context, sha string) (int, error) {
	out, err := r.query(ctx, "cat-file", "commit", sha)
	if err != nil {
		return sigNone, err
	}
	header, _, _ := strings.Cut(string(out), "\n\n")
	for line := range strings.SplitSeq(header, "\n") {
		name, value, ok := strings.Cut(line, " ")
		if !ok || (name != "gpgsig" && name != "gpgsig-sha256") {
			continue
		}
		switch strings.TrimSpace(value) {
		case "-----BEGIN SSH SIGNATURE-----":
			return sigSSH, nil
		case "-----BEGIN PGP SIGNATURE-----":
			return sigOpenPGP, nil
		default:
			return sigOther, nil
		}
	}
	return sigNone, nil
}

// signer returns the principal whose key signed sha.
func (r *Repo) signer(ctx context.Context, sha string) (string, error) {
	out, err := r.query(ctx, "log", "-1", "--format=%GS", sha)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// FileID returns the blob ID of path at commit sha, or "" if the commit
// has no such file.
func (r *Repo) FileID(ctx context.Context, sha, path string) (string, error) {
	if !shaPattern.MatchString(sha) {
		return "", fmt.Errorf("commit %q: not a full commit ID", sha)
	}
	out, err := r.query(ctx, "ls-tree", "--object-only", sha, "--", path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// Tree returns the ID of commit sha's tree: what the commit contains,
// recorded with each evaluation.
func (r *Repo) Tree(ctx context.Context, sha string) (string, error) {
	if !shaPattern.MatchString(sha) {
		return "", fmt.Errorf("commit %q: not a full commit ID", sha)
	}
	out, err := r.query(ctx, "rev-parse", "--verify", "--quiet", sha+"^{tree}")
	if err != nil {
		return "", fmt.Errorf("commit %s: no tree: %w", sha[:12], err)
	}
	tree := strings.TrimSpace(string(out))
	if !shaPattern.MatchString(tree) {
		return "", fmt.Errorf("commit %s: unexpected tree ID %q", sha[:12], tree)
	}
	return tree, nil
}

// FlakeURL is the flake reference of commit sha in the local repository.
func (r *Repo) FlakeURL(sha string) string {
	return "git+file://" + r.Dir + "?rev=" + sha
}

// AllowedSigners renders trusted keys ("TYPE KEY [NAME]") in the OpenSSH
// allowed_signers format; a key without a name is called signerN.
func AllowedSigners(keys []string) (string, error) {
	var b strings.Builder
	for i, k := range keys {
		f := strings.Fields(k)
		if len(f) < 2 {
			return "", fmt.Errorf("trusted signer %d: want \"TYPE KEY [NAME]\"", i+1)
		}
		name := fmt.Sprintf("signer%d", i+1)
		if len(f) > 2 {
			if n := principalUnsafe.ReplaceAllString(strings.Join(f[2:], "_"), "_"); n != "" {
				name = n
			}
		}
		fmt.Fprintf(&b, "%s namespaces=\"git\" %s %s\n", name, f[0], f[1])
	}
	return b.String(), nil
}

var prefixPattern = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// Resolve returns the full ID of a commit in the fetched history, given
// its ID or a prefix of at least 7 hex digits.
func (r *Repo) Resolve(ctx context.Context, ref string) (string, error) {
	if !prefixPattern.MatchString(ref) {
		return "", fmt.Errorf("%q is not a commit ID", ref)
	}
	out, err := r.query(ctx, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("commit %s is not in the fetched history (or the prefix is ambiguous)", ref)
	}
	return strings.TrimSpace(string(out)), nil
}

// ---- Running git: cancellation and process groups.

// Errors returned when a git command does not run to completion.
var (
	// ErrInterrupted: the command was stopped before it finished (the
	// operation was cancelled or timed out). Its result is not used.
	ErrInterrupted = errors.New("git operation interrupted")
	// errLeftRunning: git exited, but processes it started were still
	// running; they were terminated, and the command is not trusted.
	errLeftRunning = errors.New("git left processes running")
	// errUnterminated: processes git started did not exit even after
	// SIGKILL within the bound.
	errUnterminated = errors.New("processes started by git did not terminate")
)

// Default bounds of a command's termination (the cancellation policy of
// Repo.git).
const (
	defaultKillGrace   = 5 * time.Second
	defaultReapTimeout = 5 * time.Second
	groupPoll          = 5 * time.Millisecond
)

// result is the outcome of one git process.
type result struct {
	out []byte
	err error
	// clean: git exited by itself (with any status, not by a signal) and
	// no process it started remained. Git removes its lock files on such
	// an exit; on any other outcome it may have left them.
	clean bool
}

// git runs git with the given arguments and environment, and returns
// when git and every process it started have exited.
//
// Cancellation policy. git runs as the leader of its own process group;
// the processes it starts (upload-pack, ssh, rev-list, maintenance) stay
// in that group. When ctx is done (the controller is stopping, or the
// command's timeout expired), the whole group is sent SIGTERM: git
// removes its lock files on SIGTERM before exiting. A group that has not
// exited after killGrace is sent SIGKILL, and git waits, at most
// reapTimeout more, until no member of the group is running. So
// cancellation takes at most killGrace+reapTimeout, and a command never
// returns while a process it started may still be changing the
// repository; if one is still running after that bound, the command
// fails with errUnterminated (and token, if given, stays held by it: see
// Repo.prepare).
//
// token, if not nil, is passed to git as an inherited file (fd 3); every
// process git starts inherits it too, which is how a later Repo.prepare
// proves that none of them is still running.
func (r *Repo) git(ctx context.Context, token *os.File, extraEnv []string, args ...string) result {
	timeout := r.Timeout
	if timeout == 0 {
		timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	bin := r.Git
	if bin == "" {
		bin = "git"
	}
	full := append([]string{
		"-c", "protocol.allow=never",
		"-c", "protocol.https.allow=always",
		"-c", "protocol.ssh.allow=always",
		"-c", "protocol.file.allow=" + map[bool]string{true: "always", false: "never"}[r.allowFile],
		"-c", "core.hooksPath=/dev/null",
		"-c", "gpg.format=ssh",
		"-c", "gpg.ssh.allowedSignersFile=" + r.AllowedSignersFile,
		// Maintenance never detaches into its own session, out of the
		// command's process group and lifetime.
		"-c", "maintenance.autoDetach=false",
		"-c", "gc.autoDetach=false",
		"--git-dir", r.Dir,
	}, args...)
	cmd := exec.CommandContext(ctx, bin, full...) //nolint:gosec // Fixed arguments; values are validated (Check) or commit IDs.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if token != nil {
		cmd.ExtraFiles = []*os.File{token}
	}
	grace, reap := r.killGrace, r.reapTimeout
	if grace == 0 {
		grace = defaultKillGrace
	}
	if reap == 0 {
		reap = defaultReapTimeout
	}
	var cancelled atomic.Int64 // when the group was sent SIGTERM (UnixNano)
	cmd.Cancel = func() error {
		cancelled.CompareAndSwap(0, time.Now().UnixNano())
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
			return fmt.Errorf("signal git: %w", err)
		}
		return nil
	}
	// After the grace, exec kills git itself and stops waiting for its
	// output; the rest of the group is handled below.
	cmd.WaitDelay = grace
	cmd.Env = append([]string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + r.Dir,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=/bin/false",
		"SSH_ASKPASS=/bin/false",
		"LC_ALL=C",
	}, extraEnv...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return result{err: fmt.Errorf("git %s: %w (%w)", args[0], ErrInterrupted, ctx.Err())}
		}
		return result{err: fmt.Errorf("git %s: %w", args[0], err)}
	}
	pgid := cmd.Process.Pid
	waitErr := cmd.Wait()

	// No process of the group may outlive the command.
	leftRunning, unterminated := false, false
	if groupRunning(pgid) {
		leftRunning = true
		at := cancelled.Load()
		if at == 0 {
			// git exited by itself but left processes behind.
			at = time.Now().UnixNano()
			_ = syscall.Kill(-pgid, syscall.SIGTERM)
		}
		if !waitGroup(pgid, time.Unix(0, at).Add(grace)) {
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			unterminated = !waitGroup(pgid, time.Now().Add(reap))
		}
	}

	msg := strings.TrimSpace(stderr.String())
	if len(msg) > 2000 {
		msg = msg[len(msg)-2000:]
	}
	var exitErr *exec.ExitError
	bySignal := errors.As(waitErr, &exitErr) && exitErr.Sys().(syscall.WaitStatus).Signaled()
	res := result{out: stdout.Bytes(), clean: waitErr == nil || (exitErr != nil && !bySignal)}
	switch {
	case cancelled.Load() != 0:
		// Interrupted, whatever git's exit status: its outcome is not used.
		res.clean = false
		res.err = fmt.Errorf("git %s: %w (%w)", args[0], ErrInterrupted, ctx.Err())
	case leftRunning:
		res.clean = false
		res.err = fmt.Errorf("git %s: %w (terminated)", args[0], errLeftRunning)
	case waitErr != nil:
		res.err = fmt.Errorf("git %s: %w: %s", args[0], waitErr, msg)
	}
	if unterminated {
		res.clean = false
		res.err = errors.Join(res.err, fmt.Errorf("git %s: process group %d: %w", args[0], pgid, errUnterminated))
	}
	return res
}

// query runs a git command that does not change the repository.
func (r *Repo) query(ctx context.Context, args ...string) ([]byte, error) {
	res := r.git(ctx, nil, nil, args...)
	return res.out, res.err
}

// waitGroup waits until no member of process group pgid is running, or
// until the deadline; it reports whether the group is gone.
func waitGroup(pgid int, deadline time.Time) bool {
	for groupRunning(pgid) {
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(groupPoll)
	}
	return true
}

// groupRunning reports whether a process of group pgid is running. A
// zombie (exited, waiting for its parent or init to reap it) runs nothing
// and does not count. When /proc can't be read, the answer is yes.
func groupRunning(pgid int) bool {
	if err := syscall.Kill(-pgid, 0); errors.Is(err, syscall.ESRCH) {
		return false
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return true
	}
	want := strconv.Itoa(pgid)
	for _, e := range entries {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		data, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue // exited meanwhile
		}
		// pid (comm) state ppid pgrp ...; comm may contain spaces and ")".
		i := bytes.LastIndexByte(data, ')')
		if i < 0 {
			continue
		}
		f := strings.Fields(string(data[i+1:]))
		if len(f) >= 3 && f[2] == want && f[0] != "Z" && f[0] != "X" {
			return true
		}
	}
	return false
}

// ---- Repository ownership and lock recovery.

// Errors returned before a git command that changes the repository is
// started.
var (
	// ErrRepoBusy: ownership of the repository could not be established:
	// another process holds it, or a git process started earlier for it
	// (by this controller or a previous one) is still running. Nothing was
	// changed; a later attempt may succeed.
	ErrRepoBusy = errors.New("the repository is in use")
	// ErrRepoLocked: the repository holds lock files that cannot be proven
	// to be left by an interrupted operation of this controller. Nothing
	// was changed; an operator must inspect them (see the message).
	ErrRepoLocked = errors.New("the repository is locked")
)

// Files next to the repository (in its parent, the controller's state
// directory), named after it.
const (
	ownerSuffix    = ".owner"    // flock held by the Repo for its lifetime
	inflightSuffix = ".inflight" // flock inherited by every changing git process
	markerSuffix   = ".op"       // the changing operation in progress
)

// lockSlack allows for the coarse clock of file timestamps.
const lockSlack = time.Second

// marker records a git operation that changes the repository, before it
// starts; it is removed only after the operation's git process (and every
// process it started) exited by itself. A marker found later means the
// operation was interrupted, when it started, and which of its lock files
// may have been left.
type marker struct {
	Op      string    `json:"op"`
	Started time.Time `json:"started"`
	PID     int       `json:"pid"`
}

// Operations that change the repository, and the lock files each can
// leave when interrupted. Every one is a file of git's lockfile protocol:
// the new content is written to NAME.lock, which is then renamed over
// NAME (or, for the mutual-exclusion locks maintenance.lock and
// gc.pid.lock, removed). Removing such a file that no running process
// holds abandons an uncommitted change: NAME keeps its previous content.
const (
	opInit        = "init"
	opFetch       = "fetch"
	opSymbolicRef = "symbolic-ref"
	opMaintenance = "maintenance"
)

func recoverable(op, branch string) []string {
	ref := "refs/heads/" + branch + ".lock"
	switch op {
	case opInit:
		return []string{"config.lock", "HEAD.lock"}
	case opFetch:
		// HEAD.lock: updating the branch HEAD names locks HEAD too.
		return []string{ref, "HEAD.lock"}
	case opSymbolicRef:
		return []string{"HEAD.lock"}
	case opMaintenance:
		return []string{
			"objects/maintenance.lock", "gc.pid.lock", "packed-refs.lock", ref,
			"objects/info/commit-graph.lock", "objects/info/commit-graphs/commit-graph-chain.lock",
			"objects/pack/multi-pack-index.lock",
		}
	}
	return nil
}

// looseFanout matches the loose object directories (objects/xx), where
// git keeps no lock files.
var looseFanout = regexp.MustCompile(`^objects/[0-9a-f]{2}$`)

func (r *Repo) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.New(slog.DiscardHandler)
}

// prepare establishes that the repository may be changed, before an
// operation that changes it; r.mu is held.
//
//  1. Ownership: the Repo holds an exclusive lock on DIR.owner for its
//     lifetime, so no other Repo (in this process or another) changes
//     the repository at the same time.
//  2. No running git: every changing git process and every process it
//     starts inherits a shared lock on DIR.inflight; an exclusive lock on
//     it is granted only when none of them, from this controller or an
//     earlier one, is still running.
//  3. Lock files: if the repository holds lock files, they are removed
//     only when an operation marker shows that a changing operation of
//     this controller was interrupted, and each lock file is one that
//     operation can leave, a regular file owned by the controller's user,
//     written no earlier than the operation started. Otherwise nothing is
//     removed and ErrRepoLocked is returned.
func (r *Repo) prepare(ctx context.Context) error {
	if err := r.own(); err != nil {
		return err
	}
	free, err := r.inflightFree()
	if err != nil {
		return err
	}
	if !free {
		return fmt.Errorf("%w: a git process started for %s is still running; synchronization resumes once it exits", ErrRepoBusy, r.Dir)
	}
	return r.recoverLocks(ctx)
}

// own takes the repository's ownership lock, once.
func (r *Repo) own() error {
	if r.owner != nil {
		return nil
	}
	f, err := os.OpenFile(r.Dir+ownerSuffix, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("repository ownership: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return fmt.Errorf("%w: another process holds %s (is a second controller using this state directory?)", ErrRepoBusy, r.Dir+ownerSuffix)
		}
		return fmt.Errorf("repository ownership: %w", err)
	}
	r.owner = f
	return nil
}

// Close releases the repository's ownership (the process's exit does
// too).
func (r *Repo) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.owner == nil {
		return nil
	}
	err := r.owner.Close()
	r.owner = nil
	if err != nil {
		return fmt.Errorf("release repository ownership: %w", err)
	}
	return nil
}

// inflightToken opens DIR.inflight with a shared lock, to be inherited by
// a changing git process.
func (r *Repo) inflightToken() (*os.File, error) {
	f, err := os.OpenFile(r.Dir+inflightSuffix, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("repository token: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("repository token: %w", err)
	}
	return f, nil
}

// inflightFree reports whether no process holds DIR.inflight: no changing
// git process, nor any process one started, is running.
func (r *Repo) inflightFree() (bool, error) {
	f, err := os.OpenFile(r.Dir+inflightSuffix, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return false, fmt.Errorf("repository token: %w", err)
	}
	defer func() { _ = f.Close() }()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return false, nil
		}
		return false, fmt.Errorf("repository token: %w", err)
	}
	return true, nil
}

// mutate runs a git command that changes the repository: the operation
// is recorded first, git runs holding the inflight token, and the record
// is removed only when git and everything it started exited by
// themselves. r.mu is held and prepare succeeded.
func (r *Repo) mutate(ctx context.Context, op string, extraEnv []string, args ...string) error {
	if err := r.writeMarker(marker{Op: op, Started: time.Now(), PID: os.Getpid()}); err != nil {
		return err
	}
	token, err := r.inflightToken()
	if err != nil {
		return err
	}
	res := r.git(ctx, token, extraEnv, args...)
	_ = token.Close()
	if !res.clean {
		// The marker stays: the next prepare inspects what was left.
		return res.err
	}
	free, err := r.inflightFree()
	if err != nil || !free {
		return errors.Join(res.err, err,
			fmt.Errorf("git %s: %w: a process it started still holds %s", args[0], ErrRepoBusy, r.Dir+inflightSuffix))
	}
	if err := r.clearMarker(); err != nil {
		return errors.Join(res.err, err)
	}
	return res.err
}

func (r *Repo) writeMarker(m marker) error {
	data, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("operation marker: %w", err)
	}
	tmp := r.Dir + markerSuffix + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) //nolint:gosec // G304: the marker beside the controller's repository.
	if err != nil {
		return fmt.Errorf("operation marker: %w", err)
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, r.Dir+markerSuffix)
	}
	if err == nil {
		err = syncDir(filepath.Dir(r.Dir))
	}
	if err != nil {
		return fmt.Errorf("operation marker: %w", err)
	}
	return nil
}

func (r *Repo) readMarker() (*marker, error) {
	data, err := os.ReadFile(r.Dir + markerSuffix)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("operation marker: %w", err)
	}
	var m marker
	if err := json.Unmarshal(data, &m); err != nil || recoverable(m.Op, r.Branch) == nil || m.Started.IsZero() {
		return nil, fmt.Errorf("operation marker %s: unreadable: %q", r.Dir+markerSuffix, data)
	}
	return &m, nil
}

func (r *Repo) clearMarker() error {
	if err := os.Remove(r.Dir + markerSuffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("operation marker: %w", err)
	}
	if err := syncDir(filepath.Dir(r.Dir)); err != nil {
		return fmt.Errorf("operation marker: %w", err)
	}
	return nil
}

// lockFiles lists the lock files (*.lock) in the repository, relative to
// it.
func (r *Repo) lockFiles() ([]string, error) {
	var locks []string
	err := filepath.WalkDir(r.Dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		rel, _ := filepath.Rel(r.Dir, path)
		if d.IsDir() && looseFanout.MatchString(filepath.ToSlash(rel)) {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.HasSuffix(d.Name(), ".lock") {
			locks = append(locks, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scan %s for lock files: %w", r.Dir, err)
	}
	return locks, nil
}

// recoverLocks applies step 3 of prepare.
func (r *Repo) recoverLocks(ctx context.Context) error {
	locks, err := r.lockFiles()
	if err != nil {
		return err
	}
	m, merr := r.readMarker()
	if len(locks) == 0 {
		if m != nil || merr != nil {
			r.log().InfoContext(ctx, "git repository: an interrupted operation left no lock file", "repository", r.Dir, "operation", opName(m))
			return r.clearMarker()
		}
		return nil
	}
	refuse := func(reason string) error {
		r.log().ErrorContext(ctx, "git repository: lock files not removed", "repository", r.Dir, "locks", locks,
			"operation", opName(m), "reason", reason)
		return fmt.Errorf("%w: %s holds %s, and %s. Nothing was removed. If no git process is using the repository "+
			"(stop the controller; check that no process of its user remains), remove those files, or the whole "+
			"repository directory (it is fetched again; history checks then use the fetched history), and start the controller",
			ErrRepoLocked, r.Dir, strings.Join(locks, ", "), reason)
	}
	if merr != nil {
		return refuse(merr.Error())
	}
	if m == nil {
		return refuse("no interrupted operation of this controller is recorded")
	}
	allowed := recoverable(m.Op, r.Branch)
	uid := os.Geteuid()
	for _, l := range locks {
		if !slices.Contains(allowed, l) {
			return refuse(fmt.Sprintf("%s is not a lock file the interrupted %s can leave", l, m.Op))
		}
		info, err := os.Lstat(filepath.Join(r.Dir, filepath.FromSlash(l)))
		if err != nil {
			return refuse(fmt.Sprintf("%s: %v", l, err))
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		switch {
		case !info.Mode().IsRegular():
			return refuse(l + " is not a regular file")
		case !ok || int(st.Uid) != uid:
			return refuse(l + " is not owned by the controller's user")
		case info.ModTime().Before(m.Started.Add(-lockSlack)):
			return refuse(fmt.Sprintf("%s predates the interrupted %s (%s, started %s)", l, m.Op,
				info.ModTime().UTC().Format(time.RFC3339Nano), m.Started.UTC().Format(time.RFC3339Nano)))
		}
	}
	dirs := map[string]bool{}
	for _, l := range locks {
		path := filepath.Join(r.Dir, filepath.FromSlash(l))
		content, _ := os.ReadFile(path) //nolint:gosec // A lock file in the controller's repository, listed above.
		if len(content) > 100 {
			content = content[:100]
		}
		if err := os.Remove(path); err != nil {
			return fmt.Errorf("remove stale lock file %s: %w", path, err)
		}
		dirs[filepath.Dir(path)] = true
		r.log().WarnContext(ctx, "git repository: removed a lock file left by an interrupted operation", "repository", r.Dir,
			"lock", l, "operation", m.Op, "operationStarted", m.Started, "operationPID", m.PID, "content", strings.TrimSpace(string(content)))
	}
	for d := range dirs {
		if err := syncDir(d); err != nil {
			return fmt.Errorf("remove stale lock files: %w", err)
		}
	}
	return r.clearMarker()
}

func opName(m *marker) string {
	if m == nil {
		return ""
	}
	return m.Op
}

func syncDir(dir string) error {
	f, err := os.Open(dir) //nolint:gosec // The repository's own directories.
	if err != nil {
		return err //nolint:wrapcheck // Wrapped by the callers.
	}
	defer func() { _ = f.Close() }()
	return f.Sync() //nolint:wrapcheck // Wrapped by the callers.
}
