# Releasing getSpin

Releases are made on a developer's machine, not by GitHub Actions. You need Go, and `gh` signed in with write access to the repository.

```bash
make dist VERSION=0.1.0      # try it: only writes to dist/
make publish VERSION=0.1.0   # check, build, sign, and create a draft on GitHub
```

`make publish` stops unless you are on the newest commit of `main` without local changes, and runs `make check`. The draft is not public. Look at it on GitHub, then publish it there. That also creates the tag. A version with a suffix, such as `0.1.0-beta.1`, must be marked as a pre-release there, so that the installer does not take it as the newest. Afterwards, put its version in the install command of the README. From the first full release on, that command can use `releases/latest/download/install.sh` without a version.

A release contains the program for macOS and Linux, on arm64 and amd64, with the licenses of everything in it, plus `install.sh`, `SHA256SUMS` and its signature `SHA256SUMS.sig`.

## The signing key

`release-signers` has the public key. The private key belongs to the person who releases, and is never in the repository. `make publish` asks for its passphrase, so run it in your own terminal.

To make a key, once:

```bash
mkdir -m 700 ~/.getspin-signing
ssh-keygen -t ed25519 -C "getSpin releases" -f ~/.getspin-signing/key
```

Choose a passphrase, and keep a copy of the key and the passphrase in a password manager. Then write the public key into `release-signers`, on one line:

```text
releases@getspin namespaces="getspin-release" ssh-ed25519 AAAA...
```

To replace the key, change that line. Each installer accepts only the key it was released with. If the key was stolen, also delete the releases that the thief could have made, and tell the users.

Anybody can check a download by hand, with `release-signers` from this repository:

```bash
ssh-keygen -Y verify -f release-signers -I releases@getspin -n getspin-release -s SHA256SUMS.sig < SHA256SUMS
shasum -a 256 --ignore-missing -c SHA256SUMS
```

**What this does not cover:** the installer comes from the same release. Somebody who can replace every file of a release can also replace the installer and the key in it. Only the check by hand, with a key you already had, finds that.

## Before a release

- `make check-sandbox`. It needs Docker.
- `make check-aws`. It creates and deletes real resources, which can cost money.
- Deploy a small site through Claude Code, and approve it once in Claude and once on the dashboard.
- When a plugin changed, raise `version` in `plugins/claude-code/.claude-plugin/plugin.json`, `plugins/agents/plugin.json` and `.github/plugin/marketplace.json`.
- Try `plugins/agents` in the tools that its README names.

## Not done yet

- **Apple signing.** macOS can block the program when somebody downloads it in a browser. The installer is not affected.
- **Homebrew.** It needs a repository of its own, `homebrew-getspin`.
- **Windows.** getSpin runs there only inside WSL.
