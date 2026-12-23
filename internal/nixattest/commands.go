package nixattest

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strconv"

	"github.com/letthemplay/Strata/internal/cli"
)

func parseFlags(name string, fset *flag.FlagSet, args []string) (int, bool) {
	if err := fset.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return cli.ExitOK, false
		}
		return cli.ExitUsage, false
	}
	if fset.NArg() != 0 {
		_, _ = fmt.Fprintf(fset.Output(), "%s: no arguments are accepted\n", name)
		return cli.ExitUsage, false
	}
	return 0, true
}

// ProducerCommand is `strata-host nix-attest`, run by nix-daemon.service as
// root: `ExecStartPost=-… nix-attest` publishes, `ExecStopPost=-…
// nix-attest --invalidate` withdraws. It never publishes a partial or
// failed attestation; a failure leaves no attestation and exits 1 (the
// `-` prefix keeps the daemon running, and the controller refuses).
func ProducerCommand() cli.Subcommand {
	return cli.Subcommand{
		Name:    "nix-attest",
		Usage:   "--nix-package PATH --systemctl PATH [--dir DIR] [--group NAME] [--invalidate]",
		Summary: "Publish (or withdraw) the nix-daemon configuration attestation (nix-daemon.service only)",
		Run: func(_ context.Context, args []string, _, stderr io.Writer) int {
			fset := flag.NewFlagSet("nix-attest", flag.ContinueOnError)
			fset.SetOutput(stderr)
			pkg := fset.String("nix-package", "", "the daemon's Nix package")
			systemctl := fset.String("systemctl", "", "systemctl binary")
			dir := fset.String("dir", DefaultDir, "attestation directory")
			group := fset.String("group", "strata-controller", "group that may read the attestation")
			inval := fset.Bool("invalidate", false, "only remove the attestation (ExecStopPost)")
			if code, ok := parseFlags("nix-attest", fset, args); !ok {
				return code
			}
			if os.Geteuid() != 0 {
				_, _ = fmt.Fprintln(stderr, "nix-attest: must run as root")
				return cli.ExitError
			}
			g, err := user.LookupGroup(*group)
			if err != nil {
				_, _ = fmt.Fprintf(stderr, "nix-attest: group %s: %v\n", *group, err)
				return cli.ExitError
			}
			gid, err := strconv.Atoi(g.Gid)
			if err != nil {
				return cli.ExitError
			}
			pub := Publisher{Dir: *dir, UID: 0, GID: gid}
			// Step 1, and all of ExecStopPost.
			if err := pub.Invalidate(); err != nil {
				_, _ = fmt.Fprintf(stderr, "nix-attest: %v\n", err)
				return cli.ExitError
			}
			if *inval {
				return cli.ExitOK
			}
			if *pkg == "" || *systemctl == "" {
				_, _ = fmt.Fprintln(stderr, "nix-attest: --nix-package and --systemctl are required")
				return cli.ExitUsage
			}
			mainPID, _ := strconv.Atoi(os.Getenv("MAINPID"))
			host := Host{Systemctl: *systemctl}
			doc, err := Produce(host, ProducerConfig{
				NixPackage:   *pkg,
				InvocationID: os.Getenv("INVOCATION_ID"),
				MainPID:      mainPID,
			})
			if err == nil {
				err = pub.Publish(doc, VerifyCurrent(host.UnitProperties))
			}
			if err != nil {
				_ = pub.Invalidate()
				_, _ = fmt.Fprintf(stderr, "nix-attest: no attestation published: %v\n", err)
				return cli.ExitError
			}
			_, _ = fmt.Fprintf(stderr, "nix-attest: published for invocation %s\n", doc.InvocationID)
			return cli.ExitOK
		},
	}
}

// CheckResult is the reader's verdict, as printed by CheckCommand.
type CheckResult struct {
	Accepted     bool   `json:"accepted"`
	Reason       string `json:"reason,omitempty"`
	InvocationID string `json:"invocationId,omitempty"`
	// MainPID is the attested daemon's main PID (the T2/T3 idle rule).
	MainPID int `json:"mainPid,omitempty"`
}

// CheckCommand is `strata-controller check-nix-attestation`: the
// controller-side reader as a diagnostic. It changes nothing; host builds
// will call the reader directly (5b-7). Exit 0 if accepted, 1 if refused.
func CheckCommand() cli.Subcommand {
	return cli.Subcommand{
		Name:    "check-nix-attestation",
		Usage:   "--nix-package PATH --systemctl PATH [--path FILE] [--group NAME]",
		Summary: "Verify the nix-daemon configuration attestation as the controller would",
		Run: func(_ context.Context, args []string, stdout, stderr io.Writer) int {
			fset := flag.NewFlagSet("check-nix-attestation", flag.ContinueOnError)
			fset.SetOutput(stderr)
			pkg := fset.String("nix-package", "", "the expected Nix package")
			systemctl := fset.String("systemctl", "", "systemctl binary")
			path := fset.String("path", filepath.Join(DefaultDir, FileName), "attestation file")
			group := fset.String("group", "strata-controller", "the attestation file's group")
			if code, ok := parseFlags("check-nix-attestation", fset, args); !ok {
				return code
			}
			if *pkg == "" || *systemctl == "" {
				_, _ = fmt.Fprintln(stderr, "check-nix-attestation: --nix-package and --systemctl are required")
				return cli.ExitUsage
			}
			res := check(*pkg, *systemctl, *path, *group)
			_ = json.NewEncoder(stdout).Encode(res)
			if !res.Accepted {
				return cli.ExitError
			}
			return cli.ExitOK
		},
	}
}

// Check reads and verifies the attestation as the controller does (the
// running user is the controller identity; the file is root:group). It is
// what `check-nix-attestation` reports.
func Check(pkg, systemctl, path, group string) CheckResult { return check(pkg, systemctl, path, group) }

func check(pkg, systemctl, path, group string) CheckResult {
	id, gid, err := controllerIdentity(group)
	if err != nil {
		return CheckResult{Reason: err.Error()}
	}
	doc, err := Read(Host{Systemctl: systemctl, Nix: filepath.Join(pkg, "bin", "nix")}, ReaderConfig{
		Path: path, UID: 0, GID: gid, NixPackage: pkg, Controller: id,
	})
	if err != nil {
		return CheckResult{Reason: err.Error()}
	}
	return CheckResult{Accepted: true, InvocationID: doc.InvocationID, MainPID: doc.MainPID}
}

// controllerIdentity is the running user's name and group names, and the
// attestation group's ID.
func controllerIdentity(group string) (Identity, int, error) {
	u, err := user.Current()
	if err != nil {
		return Identity{}, 0, fmt.Errorf("current user: %w", err)
	}
	gids, err := u.GroupIds()
	if err != nil {
		return Identity{}, 0, fmt.Errorf("current user's groups: %w", err)
	}
	id := Identity{User: u.Username}
	for _, g := range gids {
		if grp, err := user.LookupGroupId(g); err == nil {
			id.Groups = append(id.Groups, grp.Name)
		}
	}
	g, err := user.LookupGroup(group)
	if err != nil {
		return Identity{}, 0, fmt.Errorf("group %s: %w", group, err)
	}
	gid, err := strconv.Atoi(g.Gid)
	if err != nil {
		return Identity{}, 0, fmt.Errorf("group %s: %w", group, err)
	}
	return id, gid, nil
}
