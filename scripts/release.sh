#!/bin/bash
# Builds getSpin for every supported computer, and publishes it as a draft on GitHub.
#
#   scripts/release.sh build 0.1.0      writes the downloads to dist/
#   scripts/release.sh sign 0.1.0       signs what is in dist/
#   scripts/release.sh publish 0.1.0    also checks everything and creates the draft
#
# See docs/releasing.md.
set -euo pipefail
cd "$(dirname "$0")/.."

readonly TARGETS="darwin/arm64 darwin/amd64 linux/arm64 linux/amd64"
readonly REPOSITORY="spin999/cloudspin"
# Who may sign, for ssh-keygen. The private key stays with the person who releases.
readonly SIGNERS="release-signers"
readonly KEY="${GETSPIN_SIGNING_KEY:-$HOME/.getspin-signing/key}"
export COPYFILE_DISABLE=1 # Keeps macOS attributes out of the archives.

fail() { echo "Error: $*" >&2; exit 1; }

checksums() { if command -v sha256sum >/dev/null; then sha256sum "$@"; else shasum -a 256 "$@"; fi; }

# licenses prints the license of every package that is part of the program. A package
# without one stops the release.
licenses() {
  echo "getSpin contains the following software."
  printf '\n==== The Go standard library ====\n\n'
  file="$(go env GOROOT)/LICENSE"
  [ -f "$file" ] || file="$(go env GOROOT)/../LICENSE" # Homebrew keeps it there.
  cat "$file"
  local module dir file found
  for target in $TARGETS; do
    GOOS=${target%/*} GOARCH=${target#*/} CGO_ENABLED=0 \
      go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}	{{.Dir}}{{end}}{{end}}' ./cmd/getspin
  done | sort -u | while IFS=$'\t' read -r module dir; do
    [ -n "$module" ] || continue
    found=
    for file in "$dir"/LICENSE* "$dir"/COPYING* "$dir"/NOTICE* "$dir"/PATENTS*; do
      [ -f "$file" ] || continue
      case $file in *LICENSE*|*COPYING*) found=yes ;; esac
      printf '\n==== %s: %s ====\n\n' "$module" "$(basename "$file")"
      cat "$file"
    done
    [ -n "$found" ] || fail "$module has no license file"
  done
  printf '\n==== Familjen Grotesk, the font of the dashboard ====\n\n'
  cat internal/dashboard/page/familjen-grotesk-LICENSE.txt
}

# pack writes an archive without the name of the user who made it.
pack() {
  if tar --version | grep -q bsdtar; then
    tar --uid 0 --gid 0 --uname root --gname root -czf "$1" -C "$2" .
  else
    tar --owner=root:0 --group=root:0 -czf "$1" -C "$2" .
  fi
}

build() {
  local work
  work=$(mktemp -d)
  # shellcheck disable=SC2064
  trap "rm -rf '$work'" EXIT
  rm -rf dist
  mkdir dist
  licenses > "$work/THIRD-PARTY-LICENSES.txt"
  for target in $TARGETS; do
    local os=${target%/*} arch=${target#*/}
    local folder="$work/$os-$arch"
    mkdir "$folder"
    GOOS=$os GOARCH=$arch CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$folder/getspin" ./cmd/getspin
    cp LICENSE README.md "$work/THIRD-PARTY-LICENSES.txt" "$folder/"
    pack "dist/getspin_${os}_$arch.tar.gz" "$folder"
    echo "Built $os/$arch"
  done
  cp install.sh dist/
  (cd dist && checksums getspin_*.tar.gz > SHA256SUMS)

  local own="$work/$(go env GOHOSTOS)-$(go env GOHOSTARCH)/getspin"
  if [ -x "$own" ]; then
    "$own" --version | grep -qF "$VERSION" || fail "the program does not report version $VERSION"
  fi
}

can_sign() {
  [ -f "$SIGNERS" ] || fail "$SIGNERS is missing. See docs/releasing.md."
  [ -f "$KEY" ] || fail "the signing key $KEY is missing. See docs/releasing.md."
}

# sign signs the checksums, and tells the installer whose signature to accept.
sign() {
  can_sign
  rm -f dist/SHA256SUMS.sig
  ssh-keygen -Y sign -f "$KEY" -n getspin-release dist/SHA256SUMS
  ssh-keygen -Y verify -f "$SIGNERS" -I releases@getspin -n getspin-release -s dist/SHA256SUMS.sig < dist/SHA256SUMS ||
    fail "$KEY is not the key in $SIGNERS"
  sed "s|@SIGNERS@|$(cat "$SIGNERS")|" install.sh > dist/install.sh
}

# ready refuses to publish anything that is not exactly what is on GitHub.
ready() {
  can_sign
  [ -z "$(git status --porcelain)" ] || fail "there are uncommitted changes"
  git fetch --quiet origin main
  [ "$(git rev-parse HEAD)" = "$(git rev-parse origin/main)" ] || fail "check out the newest commit of main first"
  if gh release view "v$VERSION" --repo "$REPOSITORY" >/dev/null 2>&1; then fail "v$VERSION exists already"; fi
}

publish() {
  ready
  make check
  build
  sign
  gh release create "v$VERSION" dist/* --repo "$REPOSITORY" --target "$(git rev-parse HEAD)" \
    --title "getSpin $VERSION" --generate-notes --draft
  echo "The draft is ready. Check it on GitHub, then publish it there."
}

readonly VERSION=${2:-}
[[ $VERSION =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] || fail "give a version, such as 0.1.0"
case ${1:-} in
  build) build ;;
  sign) sign ;;
  publish) publish ;;
  *) fail "use build, sign or publish" ;;
esac
