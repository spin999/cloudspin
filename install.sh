#!/bin/sh
# Installs getSpin for the current user, on macOS or Linux:
#
#   curl -fsSL https://github.com/spin999/cloudspin/releases/latest/download/install.sh | sh
#
# GETSPIN_VERSION chooses another version, such as 0.1.0, and GETSPIN_INSTALL_DIR another
# folder than ~/.local/bin.
set -eu

fail() { echo "Error: $*" >&2; exit 1; }

download() { curl --proto '=https' --tlsv1.2 -fsSL -o "$2" "$1" || fail "cannot download $1"; }

checksum() {
  if command -v sha256sum >/dev/null; then sha256sum "$1"; else shasum -a 256 "$1"; fi | cut -d ' ' -f 1
}

# Everything is in a function, so that a download that breaks off runs nothing.
main() {
  case $(uname -s) in
    Darwin) os=darwin ;;
    Linux) os=linux ;;
    *) fail "getSpin runs on macOS and Linux. On Windows, use it inside WSL." ;;
  esac
  case $(uname -m) in
    arm64 | aarch64) arch=arm64 ;;
    x86_64 | amd64) arch=amd64 ;;
    *) fail "getSpin does not support the processor $(uname -m)" ;;
  esac
  # A shell for Intel programs on a Mac with Apple silicon.
  if [ "$os" = darwin ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null)" = 1 ]; then arch=arm64; fi

  from=https://github.com/spin999/cloudspin/releases/latest/download
  if [ -n "${GETSPIN_VERSION:-}" ]; then from=https://github.com/spin999/cloudspin/releases/download/v${GETSPIN_VERSION#v}; fi
  to=${GETSPIN_INSTALL_DIR:-$HOME/.local/bin}
  archive=getspin_${os}_$arch.tar.gz
  work=$(mktemp -d)
  trap 'rm -rf "$work"' EXIT

  echo "Downloading getSpin for $os/$arch..."
  download "$from/$archive" "$work/$archive"
  download "$from/SHA256SUMS" "$work/SHA256SUMS"
  want=$(awk -v name="$archive" '$2 == name { print $1 }' "$work/SHA256SUMS")
  [ -n "$want" ] || fail "the release has no checksum for $archive"
  [ "$(checksum "$work/$archive")" = "$want" ] || fail "the download is damaged: its checksum is wrong. Nothing was installed."

  tar -xzf "$work/$archive" -C "$work" ./getspin
  mkdir -p "$to"
  # A move replaces the program in one step, even while it runs.
  cp "$work/getspin" "$to/.getspin.new"
  chmod 755 "$to/.getspin.new"
  mv -f "$to/.getspin.new" "$to/getspin"
  echo "Installed $("$to/getspin" --version) in $to"
  case :$PATH: in
    *":$to:"*) echo "Next: run getspin doctor in your project." ;;
    *) echo "Next: add $to to your PATH, open a new terminal, then run getspin doctor in your project." ;;
  esac
}

main
