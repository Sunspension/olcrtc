// ai-generated: vkteams spike repro client - subcommands: chain, joinloop.
// Local spike artifact (spike-captures is git-ignored); not part of the olcrtc module.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	mathrand "math/rand"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "chain":
		err = cmdChain(os.Args[2:])
	case "joinloop":
		err = cmdJoinLoop(os.Args[2:])
	case "fb":
		err = cmdFB(os.Args[2:])
	case "create":
		err = cmdCreate(os.Args[2:])
	case "dial":
		err = cmdDial(os.Args[2:])
	case "redial":
		err = cmdRedial(os.Args[2:])
	case "media":
		err = cmdMedia(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage:
  repro.exe chain    -link <hash|url> -name <n> -observe <sec> -action hangup|abrupt|close -frames <file> -save <dir> [-nolinkinfo]
  repro.exe joinloop -link <hash|url> -name-prefix <p> -count <n> -interval <sec> -jitter <sec> -observe <sec> -out <file> [-nolinkinfo]
  repro.exe fb       -method <vchat.x> -params <json> [-params-file f] -link <hash> -session=true|false -v
  repro.exe create   -link <hash> -name <n> -session=true|false [-nolinkinfo]
  repro.exe dial     -url <ws> [-url-file f] [-extra <query>] -observe <sec> -action close|hangup|abrupt -frames <file>
  repro.exe redial   -link <hash|url> -name <n> -hold <sec> -gap <sec> -observe2 <sec> -frames <file>
  repro.exe media    -link <hash|url> | -mint -name <n> -order after-allocate|after-connection -variants <list> -frames <file>`)
	os.Exit(2)
}

func cmdChain(args []string) error {
	fs := flag.NewFlagSet("chain", flag.ContinueOnError)
	link := fs.String("link", "", "join link hash or url")
	name := fs.String("name", "olcrtc-probe-"+randHex(4), "guest display name")
	observe := fs.Int("observe", 30, "seconds to observe the WS before acting")
	action := fs.String("action", "hangup", "hangup | abrupt (process exit, no close frame) | close (anything else)")
	frames := fs.String("frames", "", "append WS frames as JSONL to this file")
	save := fs.String("save", "", "directory to save sanitized step fixtures")
	noLinkInfo := fs.Bool("nolinkinfo", false, "skip step 4 callLinkInfo (probe self-created links)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	skipLinkInfo = *noLinkInfo
	if *link == "" {
		return fmt.Errorf("-link is required")
	}
	c, err := chain(*link, *name)
	if err != nil {
		return err
	}
	fmt.Printf("chain ok: sn=%s conv=%s token.len=%d\n", c.GuestSn, c.ConvID, len(c.WSEndpoint))
	if *save != "" {
		if err := saveFixtures(*save, c); err != nil {
			fmt.Fprintln(os.Stderr, "warn: fixtures:", err)
		}
	}
	return observeWS(c.WSEndpoint, wsOpts{
		name:       *name,
		observe:    time.Duration(*observe) * time.Second,
		action:     *action,
		framesFile: *frames,
	})
}

func cmdJoinLoop(args []string) error {
	fs := flag.NewFlagSet("joinloop", flag.ContinueOnError)
	link := fs.String("link", "", "join link hash or url")
	prefix := fs.String("name-prefix", "olcrtc-loop", "guest name prefix")
	count := fs.Int("count", 8, "number of joins")
	interval := fs.Int("interval", 420, "seconds between joins")
	jitter := fs.Int("jitter", 60, "random extra seconds per join")
	observe := fs.Int("observe", 20, "seconds per join observation")
	out := fs.String("out", "", "append result rows to this file")
	noLinkInfo := fs.Bool("nolinkinfo", false, "skip step 4 callLinkInfo")
	if err := fs.Parse(args); err != nil {
		return err
	}
	skipLinkInfo = *noLinkInfo
	if *jitter < 0 {
		*jitter = 0 // mathrand.Intn panics on n <= 0
	}
	if *link == "" {
		return fmt.Errorf("-link is required")
	}
	for i := 0; i < *count; i++ {
		name := fmt.Sprintf("%s-%02d", *prefix, i)
		row := map[string]any{"i": i, "name": name, "t": time.Now().UTC().Format(time.RFC3339)}
		t0 := time.Now()
		c, err := chain(*link, name)
		if err != nil {
			row["join_err"] = err.Error()
			emitRow(*out, row)
			fmt.Println("join FAIL:", err)
		} else {
			row["sn"] = c.GuestSn
			row["conv"] = c.ConvID
			row["chain_ms"] = time.Since(t0).Milliseconds()
			obsErr := observeWS(c.WSEndpoint, wsOpts{
				name:    name,
				observe: time.Duration(*observe) * time.Second,
				action:  "hangup",
			})
			if obsErr != nil {
				row["ws_err"] = obsErr.Error()
			}
			row["ok"] = true
			emitRow(*out, row)
			fmt.Printf("join %d ok: sn=%s\n", i, c.GuestSn)
		}
		if i == *count-1 {
			break
		}
		wait := time.Duration(*interval)*time.Second + time.Duration(mathrand.Intn(*jitter+1))*time.Second
		fmt.Printf("sleep %s\n", wait.Round(time.Second))
		time.Sleep(wait)
	}
	return nil
}

// cmdDial dials a prebuilt WS URL (token TTL / retry probes).
func cmdDial(args []string) error {
	fs := flag.NewFlagSet("dial", flag.ContinueOnError)
	url := fs.String("url", "", "full WS URL to dial")
	urlFile := fs.String("url-file", "", "read the WS URL from a file (avoids shell quoting)")
	extra := fs.String("extra", "", "extra query string appended")
	observe := fs.Int("observe", 15, "observation seconds")
	frames := fs.String("frames", "", "frames JSONL file")
	action := fs.String("action", "close", "close | hangup | abrupt")
	if err := fs.Parse(args); err != nil {
		return err
	}
	target := *url
	if *urlFile != "" {
		b, err := os.ReadFile(*urlFile)
		if err != nil {
			return err
		}
		target = strings.Trim(strings.TrimPrefix(string(b), "\uFEFF"), " \r\n\t")
	}
	if target == "" {
		return fmt.Errorf("-url or -url-file is required")
	}
	return observeWS("", wsOpts{
		rawURL:     target,
		extraQuery: *extra,
		observe:    time.Duration(*observe) * time.Second,
		action:     *action,
		framesFile: *frames,
	})
}

// cmdRedial tests the reconnect path: fresh chain join, brief WS, close, then
// immediately redial the same endpoint (with and without tgt=retry) to see
// whether the participant slot survives a WS drop within activityTimeout.
func cmdRedial(args []string) error {
	fs := flag.NewFlagSet("redial", flag.ContinueOnError)
	link := fs.String("link", "", "join link hash or url")
	name := fs.String("name", "olcrtc-redial-"+randHex(4), "guest name")
	hold := fs.Int("hold", 8, "seconds to stay connected in phase 1")
	gap := fs.Int("gap", 1, "seconds between close and redial")
	observe2 := fs.Int("observe2", 10, "phase 2 observation seconds")
	frames := fs.String("frames", "", "frames JSONL file")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *link == "" {
		return fmt.Errorf("-link is required")
	}
	c, err := chain(*link, *name)
	if err != nil {
		return err
	}
	fmt.Printf("phase1: joined sn=%s\n", c.GuestSn)
	_ = observeWS(c.WSEndpoint, wsOpts{
		observe:    time.Duration(*hold) * time.Second,
		action:     "close",
		framesFile: *frames,
	})
	time.Sleep(time.Duration(*gap) * time.Second)
	fmt.Println("phase2: redial same endpoint, tgt=retry")
	_ = observeWS(c.WSEndpoint, wsOpts{
		rawURL:     wsURL(c.WSEndpoint),
		extraQuery: "tgt=retry",
		observe:    time.Duration(*observe2) * time.Second,
		action:     "close",
		framesFile: *frames,
	})
	return nil
}

func emitRow(path string, row map[string]any) {
	if path == "" {
		return
	}
	b, err := json.Marshal(row)
	if err != nil {
		fmt.Fprintln(os.Stderr, "warn: emit row marshal:", err)
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		fmt.Fprintln(os.Stderr, "warn: emit row open:", err)
		return
	}
	defer f.Close()
	if _, err := f.Write(append(b, '\n')); err != nil {
		fmt.Fprintln(os.Stderr, "warn: emit row write:", err)
	}
}

// saveFixtures writes sanitized per-step response fixtures for provider tests.
func saveFixtures(dir string, c *creds) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	names := map[string]string{
		"rapi/auth/guest":                    "01-auth-guest.json",
		"wim/aim/startSession":               "02-startsession.json",
		"rapi/okcalls/getAuthToken":          "03-getauthtoken.json",
		"rapi/okcalls/callLinkInfo":          "04-calllinkinfo.json",
		"fb.do:anonymLogin":                  "05-anonymlogin.json",
		"fb.do:vchat.joinConversationByLink": "06-join.json",
	}
	for _, s := range steps {
		file, ok := names[s.Step]
		if !ok {
			continue
		}
		sanitized := sanitizeJSON(s.Raw)
		if err := os.WriteFile(filepath.Join(dir, file), []byte(sanitized), 0o644); err != nil {
			return err
		}
	}
	return nil
}
