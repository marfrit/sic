#!/usr/bin/env python3
"""sickill — kill processes by command-line pattern without shooting yourself.

`pkill -f <pattern>` matches the FULL command line of every process, and the
caller's own command line contains the pattern -- because the caller just typed
it. So `ssh host 'pkill -f foo'` kills the ssh session, and an MCP shell tool
kills its own `sh -c '(...)'` wrapper. Measured on 2026-09-13: one self-hit over
ssh, three over lmcp (wrapper, subshell fork, command substitution).

The fix is not "be careful with the pattern". It is to make the caller's own
process tree unkillable by construction:

    taboo = self
            + descendants(self)
            + ancestors(self) below PID 1
            + any fork carrying the exact command line of a MATCHING ancestor
              (an invocation wrapper whose cmdline contains the pattern) and
              its descendants

Generic non-matching ancestors (e.g. sshd, bash) are excluded by PID only, so
unrelated sibling sessions and background jobs launched from other shells stay
killable.

Default is to LIST, not to kill. Killing needs --force.

Exit codes:
    0  matches found (listed, or all signalled with --force)
    1  no match
    2  usage / runtime / permission error
"""

import argparse
import os
import re
import signal
import sys

PROC = "/proc"


def read_raw_cmdline(pid):
    """Raw /proc/<pid>/cmdline bytes, or None if gone / kernel thread."""
    try:
        with open(f"{PROC}/{pid}/cmdline", "rb") as fh:
            raw = fh.read()
    except OSError:
        return None
    if not raw:
        return None
    return raw


def read_cmdline(pid):
    """Full command line of pid with NULs turned into spaces, or None if gone."""
    raw = read_raw_cmdline(pid)
    if raw is None:
        return None
    return raw.replace(b"\0", b" ").decode("utf-8", "replace").strip()


def read_argv0(pid):
    """Raw argv[0] before the first NUL byte, or None if gone."""
    raw = read_raw_cmdline(pid)
    if raw is None:
        return None
    return raw.split(b"\0", 1)[0].decode("utf-8", "replace")


def read_ppid(pid):
    """Parent pid, read from stat's 4th field. Robust against spaces in comm."""
    try:
        with open(f"{PROC}/{pid}/stat", "rb") as fh:
            data = fh.read().decode("utf-8", "replace")
    except OSError:
        return None
    # comm is in parentheses and may itself contain spaces AND parentheses,
    # so split after the LAST ')' rather than on whitespace.
    close = data.rfind(")")
    if close == -1:
        return None
    fields = data[close + 2:].split()
    if len(fields) < 2:
        return None
    try:
        return int(fields[1])
    except ValueError:
        return None


def all_pids():
    return [int(e) for e in os.listdir(PROC) if e.isdigit()]


def build_tree(pids):
    """Return {pid: ppid} and {ppid: [child, ...]}."""
    parent = {}
    children = {}
    for pid in pids:
        ppid = read_ppid(pid)
        if ppid is None:
            continue
        parent[pid] = ppid
        children.setdefault(ppid, []).append(pid)
    return parent, children


def ancestors(pid, parent):
    """Ancestor chain of pid, excluding PID 1 and excluding pid itself.

    PID 1 is excluded on purpose: taking it as a taboo root would make the whole
    machine taboo and the tool would never match anything.
    """
    out = []
    seen = {pid}
    cur = parent.get(pid)
    while cur and cur != 1 and cur not in seen:
        out.append(cur)
        seen.add(cur)
        cur = parent.get(cur)
    return out


def descendants(pid, children):
    out = set()
    stack = [pid]
    while stack:
        cur = stack.pop()
        for kid in children.get(cur, ()):
            if kid not in out:
                out.add(kid)
                stack.append(kid)
    return out


def taboo_set(me, parent, children, matcher=None):
    """Every pid that must survive.

    Spares self, self's descendants, and self's ancestors (below PID 1).
    Additionally spares forks of an invocation wrapper (e.g. an MCP
    `sh -c '(...)'` subshell) whose cmdline matches an ancestor that ITSELF
    matches the target pattern -- never generic non-matching ancestors like
    `/bin/sh`, `bash`, or `sshd`, which would otherwise shield unrelated
    sibling shells and their background jobs.
    """
    taboo = {me}
    taboo |= descendants(me, children)

    anc = ancestors(me, parent)
    taboo.update(anc)

    anc_cmdlines = set()
    for a in anc:
        cmd = read_cmdline(a)
        if not cmd:
            continue
        if matcher is None or matcher(a, cmd):
            anc_cmdlines.add(cmd)

    if anc_cmdlines:
        seen_pids = set(parent.keys()) | set(children.keys())
        for pid in seen_pids:
            if pid in taboo:
                continue
            cmd = read_cmdline(pid)
            if cmd and cmd in anc_cmdlines:
                taboo.add(pid)
                taboo |= descendants(pid, children)
    return taboo


def resolve_signal(spec):
    """Resolve signal name or number into (signal_int, display_name)."""
    if spec.isdigit():
        num = int(spec)
        try:
            s = signal.Signals(num)
            return int(s), s.name
        except ValueError:
            raise SystemExit(f"sickill: unknown signal: {spec}")
    name = "SIG" + spec.upper().removeprefix("SIG")
    sig = getattr(signal, name, None)
    if sig is None:
        raise SystemExit(f"sickill: unknown signal: {spec}")
    return int(sig), name


def find_matches(pattern, exact_name=False):
    """Return [(pid, cmdline)] matching pattern, with our own tree removed."""
    me = os.getpid()
    pids = all_pids()
    parent, children = build_tree(pids)

    rx = None
    if not exact_name:
        try:
            rx = re.compile(pattern)
        except re.error as exc:
            raise SystemExit(f"sickill: bad pattern: {exc}")

    def matches(pid, cmd):
        if exact_name:
            argv0 = read_argv0(pid)
            return argv0 is not None and os.path.basename(argv0) == pattern
        return rx.search(cmd) is not None

    taboo = taboo_set(me, parent, children, matcher=matches)

    hits = []
    for pid in sorted(pids):
        if pid in taboo or pid == 1:
            continue
        cmd = read_cmdline(pid)
        if cmd is None:
            continue
        if not matches(pid, cmd):
            continue
        hits.append((pid, cmd))
    return hits


def main():
    ap = argparse.ArgumentParser(
        prog="sickill",
        description="Kill by command-line pattern without matching your own process tree.",
    )
    ap.add_argument("pattern", help="regex matched against the full command line")
    ap.add_argument("-x", "--exact", action="store_true",
                    help="match argv[0] basename exactly instead of a regex over the full line")
    ap.add_argument("-f", "--force", action="store_true",
                    help="actually send the signal (without this, matches are only listed)")
    ap.add_argument("-s", "--signal", default="TERM",
                    help="signal name or number to send with --force (default TERM)")
    ap.add_argument("--width", type=int, default=110, help="truncate listed command lines")
    args = ap.parse_args()

    sig, sig_name = resolve_signal(args.signal)

    hits = find_matches(args.pattern, exact_name=args.exact)
    if not hits:
        print(f"sickill: no match for {args.pattern!r} (own process tree excluded)")
        return 1

    for pid, cmd in hits:
        print(f"  {pid:>8}  {cmd[:args.width]}")

    if not args.force:
        print(f"sickill: {len(hits)} match(es), nothing signalled. Add --force to send {sig_name}.")
        return 0

    killed, failed = 0, 0
    for pid, _ in hits:
        try:
            os.kill(pid, sig)
            killed += 1
        except ProcessLookupError:
            pass  # exited between listing and signalling -- not an error
        except PermissionError:
            failed += 1
            print(f"sickill: no permission for pid {pid}", file=sys.stderr)
        except OSError as exc:
            failed += 1
            print(f"sickill: failed to signal pid {pid}: {exc}", file=sys.stderr)
    print(f"sickill: sent {sig_name} to {killed} process(es)"
          + (f", {failed} refused" if failed else ""))
    return 2 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
