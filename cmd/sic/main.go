// sic — preserve argv boundaries across ssh (and nested container hops) by framing
// the command as length-delimited netstrings and piping it to sicd on the far end.
//
// The whole point: `sic host touch 'a b'` creates ONE file, never two. No argument is
// ever space-joined or re-split on the way to the remote exec (the one exception is
// --sh, where the user explicitly asked for a shell line).
//
// Usage:
//
//	sic [--sh | --kill] [--] <target> [--] <command> [<arg> ...]
//
// A target is a host, optionally followed by container hops separated by '/':
//
//	sic host echo hi                       # run on the host
//	sic host touch 'a b'                   # ONE file
//	sic host1/app cat /etc/os-release       # into the 'app' guest on host1
//	sic host2/ct/svc id                     # host -> pct ct -> docker svc (two hops)
//	sic --sh host 'echo hi | wc -c'        # shell line (space-join is intended here)
//	sic --kill host llama-server           # list matches, never touching our own tree
//	sic --kill host llama-server --force   # and signal them
//
// Hop runtimes come from /etc/sic/hosts.toml, one stanza per host:
//
//	[host1]
//	nest = ["incus"]
//	[host2]
//	nest = ["pct", "docker"]
package main

import (
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// sickill runs on the far end as `python3 -`, so it needs no installation there.
// It exists because `pkill -f <pattern>` cannot avoid matching the caller: the
// caller's own command line contains the pattern, because the caller just typed
// it. Over ssh that kills this very session (exit 255); over an MCP shell tool it
// kills the `sh -c '(...)'` wrapper and its forks (measured: 1 self-hit over ssh,
// 3 over lmcp, 2026-09-13).
//
//go:embed sickill.py
var sickillPy []byte

const (
	maxOuterNetstringBytes = 1 << 24
	maxArgvBytes           = 1 << 20
	maxArgvCount           = 4096
)

func fatal(format string, a ...interface{}) {
	fmt.Fprintf(os.Stderr, "sic: "+format+"\n", a...)
	os.Exit(1)
}

func usage(code int) {
	out := os.Stderr
	if code == 0 {
		out = os.Stdout
	}
	fmt.Fprintln(out, "Usage: sic [--sh | --kill] [--] <target> [--] <command> [<arg> ...]")
	fmt.Fprintln(out, "  --sh                                                   run via sh -c on the target")
	fmt.Fprintln(out, "  --kill <target> <pattern> [-x] [--force] [-s SIGNAL]   kill by pattern, never your own tree")
	os.Exit(code)
}

// loadNest returns the runtime nest for a host from /etc/sic/hosts.toml. Only called when
// the target actually has hops — a bare host never needs the config file.
func loadNest(host string) ([]string, error) {
	const path = "/etc/sic/hosts.toml"
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("target has hops but %s is unreadable: %w", path, err)
	}
	cfg, err := parseHostsConfig(string(data))
	if err != nil {
		return nil, err
	}
	nest, ok := lookupHostNest(cfg, host)
	if !ok {
		return nil, fmt.Errorf("no [%s] stanza in %s (needed to resolve hops)", host, path)
	}
	return nest, nil
}

func main() {
	args := os.Args[1:]

	// Leading flags. `--` ends flag parsing so a target starting with '-' can still be named.
	shMode, killMode := false, false
	for len(args) > 0 {
		switch args[0] {
		case "-h", "--help":
			usage(0)
		case "--sh":
			shMode = true
			args = args[1:]
		case "--kill":
			killMode = true
			args = args[1:]
		case "--":
			args = args[1:]
			goto flagsDone
		default:
			if strings.HasPrefix(args[0], "-") {
				fatal("unknown flag %q (use -- before a target starting with '-')", args[0])
			}
			goto flagsDone
		}
	}
flagsDone:
	if shMode && killMode {
		fatal("--sh and --kill are mutually exclusive")
	}
	if len(args) < 1 {
		usage(1)
	}

	target := args[0]
	rest := args[1:]
	// Optional explicit separator so a command whose first token looks like a flag or
	// contains spaces survives verbatim.
	explicitSep := false
	if len(rest) > 0 && rest[0] == "--" {
		explicitSep = true
		rest = rest[1:]
	}
	if len(rest) == 0 {
		fatal("missing command")
	}
	// A whole command line quoted into one word can only fail, and it fails in a
	// way that blames the far end. Say so here, where the intent is still visible.
	// Skipped when the user explicitly passed `--`, or in --sh / --kill mode.
	if !shMode && !killMode && !explicitSep && looksLikeShellLine(rest) {
		fatal("%s", shellLineHint(rest[0]))
	}

	// Build the command argv, boundary-preserved. --sh is the sole place a space-join is
	// correct: the user asked for a shell line, not an argv.
	var cmdArgv [][]byte
	if killMode {
		// The far end runs the embedded script from stdin; the pattern and any
		// flags travel as argv, so they keep their boundaries like everything else.
		cmdArgv = [][]byte{[]byte("python3"), []byte("-")}
		for _, a := range rest {
			cmdArgv = append(cmdArgv, []byte(a))
		}
	} else if shMode {
		cmdArgv = [][]byte{[]byte("sh"), []byte("-c"), []byte(strings.Join(rest, " "))}
	} else {
		cmdArgv = make([][]byte, len(rest))
		for i, a := range rest {
			cmdArgv[i] = []byte(a)
		}
	}

	// Validate argv bounds locally so oversized commands fail clearly before opening ssh.
	if len(cmdArgv) > maxArgvCount {
		fatal("too many arguments (%d > %d)", len(cmdArgv), maxArgvCount)
	}
	argvTotal := 0
	for _, a := range cmdArgv {
		argvTotal += len(a)
	}
	if argvTotal > maxArgvBytes {
		fatal("command argv too large (%d bytes > %d); pipe large data over stdin instead", argvTotal, maxArgvBytes)
	}

	host, hops := parseTarget(target)
	if host == "" {
		fatal("empty host in target %q", target)
	}

	var verbs []string
	if len(hops) > 0 {
		nest, err := loadNest(host)
		if err != nil {
			fatal("%v", err)
		}
		verbs, err = resolveVerbs(hops, nest)
		if err != nil {
			fatal("%v", err)
		}
	}

	frame := buildChain(verbs, cmdArgv, nil)
	if len(frame)-5 > maxOuterNetstringBytes {
		fatal("framed request too large (%d bytes > %d)", len(frame)-5, maxOuterNetstringBytes)
	}

	// ssh -T: never a pty — the frame is binary and a pty would mangle it (CR/LF, echo).
	// BatchMode=yes prevents hanging on interactive password prompts when invoked non-interactively.
	cmd := exec.Command("ssh", "-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=accept-new", host, "sicd")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		fatal("stdin pipe: %v", err)
	}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		fatal("ssh: %v", err)
	}

	// Write the onion, THEN forward our own stdin (the v1 client set Stdin to the frame alone
	// and dropped everything after — so `sic host 'cat >f' <local` wrote a zero-byte file).
	if _, err := stdin.Write(frame); err != nil {
		fatal("write frame: %v", err)
	}
	var copyDone chan error
	if killMode {
		// The script IS the far end's stdin -- our own stdin stays untouched, so
		// `sic --kill` works from a terminal without blocking on a read that never EOFs.
		if _, err := stdin.Write(sickillPy); err != nil {
			fatal("write sickill: %v", err)
		}
		stdin.Close()
	} else {
		copyDone = make(chan error, 1)
		go func() {
			_, copyErr := io.Copy(stdin, os.Stdin)
			stdin.Close()
			copyDone <- copyErr
		}()
	}

	waitErr := cmd.Wait()
	// Surface genuine local stdin read errors instead of silently returning 0 on truncated input.
	if copyDone != nil {
		select {
		case copyErr := <-copyDone:
			if copyErr != nil && !errors.Is(copyErr, syscall.EPIPE) && !errors.Is(copyErr, os.ErrClosed) {
				fmt.Fprintf(os.Stderr, "sic: forward stdin: %v\n", copyErr)
				os.Exit(1)
			}
		default:
		}
	}
	if waitErr != nil {
		if ee, ok := waitErr.(*exec.ExitError); ok {
			if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
				os.Exit(128 + int(ws.Signal()))
			}
			os.Exit(ee.ExitCode())
		}
		fatal("ssh: %v", waitErr)
	}
}
