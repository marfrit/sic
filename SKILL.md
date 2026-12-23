---
name: sic
description: Run a command on a remote host without shell quoting bugs. Lighter than a per-host MCP server.
---

# sic — remote command execution

`sic <host> <command> [arg ...]` runs the command on `<host>`. Arguments go to
`sicd` on the host as length-prefixed netstrings and are passed to `execvp`
directly, so no shell re-parses them. `ssh host touch 'a b'` makes two files;
`sic host touch 'a b'` makes one file named `a b`.

## Usage

```
sic <target> <command> [arg ...]        # exec mode (default)
sic --sh <target> '<shell string>'      # sh -c on the target
sic -- <target> -- <command> [arg ...]  # explicit separators for leading '-' or single-arg paths with spaces
```

Pass each argument as a separate argument to `sic`. Do not construct netstrings;
`sic` frames them.

```
sic host1 echo hello world
sic host1 touch 'my file.txt'
sic host1 echo '$HOME'                                  # literal, no expansion
sic host1 python3 -c 'import sys; print(sys.argv)' a 'b c'
sic --sh host1 'grep foo *.log | wc -l'
sic host1/app cat /etc/os-release                       # nested container hop
```

## exec vs --sh

- Default (exec): a program with arguments. Quoting cannot break, but there are
  no pipes, redirects, or globs.
- `--sh`: use only when you need a pipe, redirect, or glob. The single string is
  parsed by `sh -c` on the host.

## --kill: never shoot your own session

`pkill -f <pattern>` matches the caller too — the pattern is in the caller's own
command line. Over ssh that is `exit 255` and a dead session; over an MCP shell
tool it kills the `sh -c '(...)'` wrapper and its forks. **Never reach for
`pkill -f` / `pgrep -f` on a remote host.**

```
sic --kill host llama-server           # list, signal nothing (the default)
sic --kill host llama-server --force   # SIGTERM the listed pids
sic --kill host llama-server -x        # argv[0] basename, pgrep -x semantics
sic --kill host 'port 8095' -s KILL --force
```

Excluded by construction: this process, its descendants, its ancestors below
PID 1, and any fork carrying a matching ancestor's exact command line. Needs
`python3` on the target, nothing installed. Exit `0` = matches (listed or all
signalled), `1` = none, `2` = error/permission refused.

## Deploy sicd to a new host

Build the static Go binary (`CGO_ENABLED=0 go build -o bin/sicd ./cmd/sicd`) and
install it on the host (and inside any container you hop into):

```
scp bin/sicd <host>:/tmp/sicd
ssh <host> 'sudo install -m755 /tmp/sicd /usr/local/bin/sicd'
sic <host> id                                # verify
```

For long-running commands, use the background skill (`SKILL-bg.md`).
