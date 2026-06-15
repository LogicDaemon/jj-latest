# jj-latest

`jj-latest` is a Go wrapper for [Jujutsu (`jj`)](https://github.com/jj-vcs/jj), an emerging version control system.

Instead of manually installing or updating Jujutsu, `jj-latest` automatically checks for new releases on GitHub and downloads the latest official binaries for Linux. It then transparently replaces its process with `jj`, passing all arguments and standard I/O along.

## Features

- **Automatic Updates:** Checks for a new `jj` release every 12 hours.
- **Transparent Execution:** Behaves exactly like the real `jj` binary. It forwards standard input, standard output, and arguments directly.
- **Zero Configuration:** Downloads binaries to `~/.local/jj-latest` by default and seamlessly replaces the running executable using `syscall.Exec`.

## Supported Platforms

Currently, the auto-download matches Linux binaries:
* `x86_64-unknown-linux-musl`
* `aarch64-unknown-linux-musl`

*(Support for macOS can be added by tweaking the release asset matching regex in `main.go`, Windows needs more work but may be completely unnecessary considering existence of [scoop](https://scoop.sh/))*

## Installation

```sh
go install github.com/LogicDaemon/jj-latest@latest
```

After installation, you can create an alias so typing `jj` executes `jj-latest`:

```sh
alias jj='jj-latest'
```

Alternatively, you can build the binary yourself and name it `jj`:
```sh
go build -o jj .
```
Place this binary into a folder that's early in your `PATH`.

## How it works

1. Runs and detects your `GOARCH`.
2. If 12 hours have passed since the last update check, it queries the [jj-vcs/jj](https://github.com/jj-vcs/jj) GitHub release API.
3. If a new version tag is found, it downloads and extracts the `.tar.gz` to `~/.local/jj-latest`.
4. Executes `~/.local/jj-latest/jj` seamlessly using `syscall.Exec`.
