# sic

Run a command on a remote host — or inside a container several hops deep —
without a shell re-parsing its arguments.

`ssh host touch 'a b'` creates two files: `ssh` joins its arguments with spaces
and hands the result to the remote login shell, which splits it again. `sic host
touch 'a b'` creates one file named `a b`. `sic` sends the argument vector to a
daemon on the host as length-prefixed netstrings, and the daemon calls `execvp`
on it directly. No shell parses the arguments.

## Components

- **`sic`** (`cmd/sic`) — client. Frames argv (and any nested container hops) as
  v2 netstrings, pipes the frame plus stdin over `ssh` to `sicd`.
- **`sicd`** (`cmd/sicd`) — daemon on the target host (and inside nested
  containers). Peels one frame, execs argv directly, and forwards payload +
  trailing stdin.

Both are single static Go binaries.

## Wire format (v2)

Each hop is one binary frame:

```
0x00 || be32(len(ns)) || ns
ns      = netstring(content)
content = netstring(argc) || netstring(argv[0]) || ... || netstring(argv[argc-1]) || payload
```

where `netstring(b)` is `<decimal_len>:<bytes>,` (canonical decimal, no leading
zeros). The explicit `argc` preserves empty `""` arguments and arbitrary binary
bytes; `payload` is either empty or the full v2 frame for the next nested hop.
Everything arriving on stdin after the outer frame is forwarded verbatim to the
exec'd command.

(`sicd` also retains dual-read support for legacy v1 frames starting with an
ASCII digit during migration.)

## Usage

```
sic [--sh | --kill] [--] <target> [--] <command> [arg ...]
```

```
sic host1 echo hello world
sic host1 touch 'a b'                    # one file named "a b"
sic host1 echo '$HOME'                   # literal, no expansion
sic host1 -- '/path/with space/tool'     # -- bypasses the single-arg shell-line guard
sic --sh host1 'echo hi | wc -c'         # explicit shell line via sh -c
```

## --kill: killing by pattern without killing yourself

```
sic --kill <target> <pattern> [-x] [--force] [-s SIGNAL]
```

`pkill -f <pattern>` cannot avoid matching the caller, because the caller's own
command line contains the pattern — they just typed it. Over ssh that kills the
session (`exit 255`); through an MCP shell tool it kills the `sh -c '(...)'`
wrapper and its forks.

`--kill` ships an embedded Python script to the far end over stdin (nothing to
install there) and excludes the caller's own process tree by construction:
self, descendants, ancestors below PID 1, and any fork sharing a **matching**
ancestor's command line (invocation wrappers only — unrelated sibling shells
and background jobs stay killable).

```
sic --kill host1 llama-server            # list matches; signals nothing
sic --kill host1 llama-server --force    # send SIGTERM to the listed pids
sic --kill host1 llama-server -x         # match argv[0]'s basename exactly
sic --kill host1 'port 8095' -s KILL --force
```

Exit status is `0` when matches were listed or all signalled, `1` when none
matched, and `2` on usage/runtime/permission errors. Requires `python3` on the
target.

## Nesting

A target is a host followed by container hops separated by `/`:

```
sic host1/app cat /etc/os-release       # into the 'app' guest on host1
sic host2/ct/svc touch 'a b'            # host -> ct -> svc, ONE file, three layers deep
```

Each host's hop runtimes come from `/etc/sic/hosts.toml`, one stanza per host
(also matched after stripping `user@` or domain suffix):

```toml
[host1]
nest = ["incus"]            # host1/app     ->  incus exec app -- sicd

[host2]
nest = ["pct", "docker"]    # host2/ct/svc  ->  pct exec ct -- sicd -> docker exec -i svc sicd
```

## Build

```
CGO_ENABLED=0 go build -o bin/sic  ./cmd/sic
CGO_ENABLED=0 go build -o bin/sicd ./cmd/sicd
```

## Install

Client:

```
sudo install -m755 bin/sic /usr/bin/sic
```

Daemon on each target host (and inside containers you hop into):

```
scp bin/sicd host:/tmp/sicd
ssh host 'sudo install -m755 /tmp/sicd /usr/local/bin/sicd'
# Optional dedicated SSH key restriction in ~/.ssh/authorized_keys:
# command="sicd",no-port-forwarding,no-pty ssh-ed25519 AAAA...
```

Do not expose `sicd` on an unauthenticated network port.

## Contrib helpers

- `contrib/sicwrite <path> [<content>]` — atomic file write from `argv[2]` or
  stdin (unlimited size).
- `contrib/sicedit <path> <old> <new>` — atomic single-occurrence text replace.
- `lmcp-tool` moved to `marfrit/lmcp` (`bin/lmcp-tool`, packaged by `lmcp`).

## See also

- `docs/design.md` — wire format, exec modes, transport and security, prior art.
- `docs/design-nested.md` — how nested container hops resolve.
- `demos/quoting-hell.py` — six cases run both ways, plain `ssh` versus `sic`.
- `SKILL.md`, `SKILL-bg.md` — agent skill definitions (foreground and background).
