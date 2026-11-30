//go:build linux && (amd64 || arm64)

// Command rootprobe is a test-only driver for the K6 slice of stage 5b-4:
// it calls the production packages (internal/hostroots, buildjournal,
// nixexec) so that the VM test can run them as strata-controller.service
// itself, with crash injection (built with -tags faultinject). It is not
// part of the strata package and is not used by production code. Every
// result is one JSON line on stdout.
//
//	rootprobe [-state DIR] [-client PATH] create ID
//	rootprobe ... register ID STORE-PATH
//	rootprobe ... append ID TYPE JSON-PAYLOAD
//	rootprobe ... recover ID
//	rootprobe ... release ID KIND...
//	rootprobe ... status ID
//	rootprobe ... admission ID...
//	rootprobe ... verify LINK STORE-PATH
//	rootprobe ... autoname LINK
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/letthemplay/Strata/internal/buildjournal"
	"github.com/letthemplay/Strata/internal/faultpoint"
	"github.com/letthemplay/Strata/internal/hostroots"
	"github.com/letthemplay/Strata/internal/nixexec"
)

func main() {
	state := flag.String("state", "/var/lib/strata-controller", "controller state directory")
	nix := flag.String("client", nixexec.DefaultClient, "the Nix client binary")
	flag.Parse()
	a := flag.Args()
	if len(a) < 1 {
		fail("usage")
	}
	runner := &nixexec.Runner{Nix: *nix, Home: *state, Gate: &nixexec.Gate{}}
	m := &hostroots.Manager{StateDir: *state, AutoDir: "/nix/var/nix/gcroots/auto", UID: os.Getuid(), Nix: runner}
	ctx := context.Background()
	boot, err := buildjournal.BootID()
	if err != nil {
		fail(err.Error())
	}
	dir := func(id string) string { return filepath.Join(*state, "builds", id) }
	open := func(id string) *buildjournal.Journal {
		j, v, err := buildjournal.Open(dir(id), time.Now, boot)
		if err != nil {
			fail(err.Error())
		}
		if v.Quarantined != "" {
			fmt.Fprintln(os.Stderr, "rootprobe: torn tail quarantined:", v.Quarantined)
		}
		return j
	}
	out := map[string]any{"faultinject": faultpoint.Enabled}
	switch a[0] {
	case "create":
		j, err := buildjournal.Create(dir(a[1]), buildjournal.Registration{BuildID: a[1]}, time.Now, boot)
		if err != nil {
			fail(err.Error())
		}
		for _, r := range []struct {
			t string
			p map[string]any
		}{{"ADMITTED", map[string]any{"uid": int64(0)}}, {"STATE", map[string]any{"from": "PENDING", "to": "PLANNING"}}} {
			if _, err := j.Append(r.t, "probe", 0, r.p); err != nil {
				fail(err.Error())
			}
		}
		out["created"] = a[1]
	case "register":
		err := m.RegisterInput(ctx, open(a[1]), a[2])
		out["link"] = m.InputLink(a[1], a[2])
		if err != nil {
			out["error"] = err.Error()
		}
	case "append":
		var p map[string]any
		dec := json.NewDecoder(bytes.NewReader([]byte(a[3])))
		dec.UseNumber()
		if err := dec.Decode(&p); err != nil {
			fail(err.Error())
		}
		for k, v := range p {
			switch x := v.(type) {
			case json.Number:
				i, err := x.Int64()
				if err != nil {
					fail(err.Error())
				}
				p[k] = i
			case []any:
				ss := make([]string, len(x))
				for i, e := range x {
					ss[i], _ = e.(string)
				}
				p[k] = ss
			}
		}
		if _, err := open(a[1]).Append(a[2], "probe", 0, p); err != nil {
			out["error"] = err.Error()
		}
	case "recover":
		rep, err := m.Recover(ctx, open(a[1]))
		out["report"] = rep
		if err != nil {
			out["error"] = err.Error()
		}
	case "release":
		res, err := m.Release(open(a[1]), a[2:]...)
		out["release"] = res
		if err != nil {
			out["error"] = err.Error()
		}
	case "status":
		j := open(a[1])
		rep, err := m.Status(j)
		out["report"] = rep
		var recs []string
		for _, r := range j.Records() {
			recs = append(recs, r.Type)
		}
		out["records"] = recs
		if err != nil {
			out["error"] = err.Error()
		}
	case "admission":
		var js []*buildjournal.Journal
		for _, id := range a[1:] {
			js = append(js, open(id))
		}
		adm, err := m.Admission(js)
		out["admission"] = adm
		if err != nil {
			out["error"] = err.Error()
		}
	case "verify":
		if err := m.Verify(ctx, a[1], a[2]); err != nil {
			out["error"] = err.Error()
		} else {
			out["verified"] = true
		}
	case "autoname":
		out["name"] = hostroots.AutoEntryName(a[1])
	default:
		fail("unknown command " + a[0])
	}
	b, _ := json.Marshal(out)
	fmt.Println(string(b))
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "rootprobe:", msg)
	os.Exit(2)
}
