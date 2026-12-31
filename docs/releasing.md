# Releasing getSpin

Releases are made on a developer's machine, not by GitHub Actions. You need Go, and `gh` signed in with write access to the repository.

```bash
make dist VERSION=0.1.0      # try it: only writes to dist/
make publish VERSION=0.1.0   # check, build, and create a draft on GitHub
```

`make publish` stops unless you are on the newest commit of `main` without local changes, and runs `make check`. The draft is not public. Look at it on GitHub, then publish it there. That also creates the tag. A version with a suffix, such as `0.1.0-beta.1`, must be marked as a pre-release there, so that the installer does not take it as the newest. Afterwards, put its version in the install command of the README. From the first full release on, that command can use `releases/latest/download/install.sh` without a version.

A release contains the program for macOS and Linux, on arm64 and amd64, with the licenses of everything in it, plus `install.sh` and `SHA256SUMS`.

## Before a release

- `make check-sandbox`. It needs Docker.
- `make check-aws`. It creates and deletes real resources, which can cost money.
- Deploy a small site through Claude Code, and approve it once in Claude and once on the dashboard.
- When a plugin changed, raise `version` in `plugins/claude-code/.claude-plugin/plugin.json`, `plugins/agents/plugin.json` and `.github/plugin/marketplace.json`.
- Try `plugins/agents` in the tools that its README names.

## Not done yet

- **Signatures.** The checksums find a damaged download. They do not protect against somebody who can change the release itself.
- **Homebrew.** It needs a repository of its own, `homebrew-getspin`.
- **Windows.** getSpin runs there only inside WSL.
