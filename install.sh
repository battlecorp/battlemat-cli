#!/bin/sh
# Install the Battlemat CLI: download the release for this machine, check it
# against the release's checksums, and put the binary on the PATH.
#
#   curl -fsSL https://battlemat.app/cli/install.sh | sh
#
# That address sends curl here, to this file on the main branch.
#
# BATTLEMAT_VERSION installs that version rather than the latest (0.1.0).
# BATTLEMAT_INSTALL_DIR is where the binary goes (~/.local/bin).
# BATTLEMAT_NO_ALIAS, when set, leaves out the short name bm.
set -eu

repo="battlecorp/battlemat-cli"
dir="${BATTLEMAT_INSTALL_DIR:-$HOME/.local/bin}"

fail() {
  echo "install: $1" >&2
  exit 1
}

case "$(uname -s)" in
  Linux) os="linux" ;;
  Darwin) os="darwin" ;;
  *) fail "this script installs on Linux and macOS; on Windows download the zip from https://github.com/$repo/releases" ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch="amd64" ;;
  arm64 | aarch64) arch="arm64" ;;
  *) fail "there is no release for $(uname -m)" ;;
esac

command -v curl >/dev/null 2>&1 || fail "curl is needed"
command -v tar >/dev/null 2>&1 || fail "tar is needed"

version="${BATTLEMAT_VERSION:-}"
if [ -z "$version" ]; then
  # The latest release's address ends in its tag.
  latest="$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$repo/releases/latest")" ||
    fail "cannot reach GitHub to find the latest release"
  version="${latest##*/}"
fi
version="${version#v}"
[ -n "$version" ] && [ "$version" != "latest" ] && [ "$version" != "releases" ] ||
  fail "cannot tell which release is the latest; set BATTLEMAT_VERSION"

name="battlemat_${version}_${os}_${arch}"
# BATTLEMAT_DOWNLOAD_BASE is for testing the script against archives served
# from somewhere else.
base="${BATTLEMAT_DOWNLOAD_BASE:-https://github.com/$repo/releases/download/v${version}}"
work="$(mktemp -d)"
cleanup() {
  # Only the folder mktemp made above.
  [ -n "$work" ] && [ -d "$work" ] && rm -r "$work"
}
trap cleanup EXIT

echo "Downloading battlemat $version for $os/$arch"
curl -fsSL -o "$work/$name.tar.gz" "$base/$name.tar.gz" || fail "there is no release $version for $os/$arch"
curl -fsSL -o "$work/checksums.txt" "$base/checksums.txt" || fail "the release has no checksums"

# The download must be the file the release says it is.
wanted="$(grep " $name.tar.gz\$" "$work/checksums.txt" | cut -d ' ' -f 1)"
[ -n "$wanted" ] || fail "the release's checksums do not list $name.tar.gz"
if command -v sha256sum >/dev/null 2>&1; then
  got="$(sha256sum "$work/$name.tar.gz" | cut -d ' ' -f 1)"
elif command -v shasum >/dev/null 2>&1; then
  got="$(shasum -a 256 "$work/$name.tar.gz" | cut -d ' ' -f 1)"
else
  fail "sha256sum or shasum is needed to check the download"
fi
[ "$got" = "$wanted" ] || fail "the download does not match the release's checksum; nothing was installed"

tar -C "$work" -xzf "$work/$name.tar.gz"
mkdir -p "$dir"
install -m 0755 "$work/$name/battlemat" "$dir/battlemat"
echo "Installed $dir/battlemat"

# bm is a short name for people, added only when nothing else has it: not
# another program on the PATH, and not a file already in the install folder,
# unless that file is the link an earlier install made.
if [ -z "${BATTLEMAT_NO_ALIAS:-}" ]; then
  existing="$(command -v bm 2>/dev/null || true)"
  ours=""
  if [ -L "$dir/bm" ]; then
    case "$(readlink "$dir/bm")" in
      battlemat | "$dir/battlemat") ours="yes" ;;
    esac
  fi
  if [ -n "$ours" ]; then
    echo "The short name bm is already there"
  elif [ -e "$dir/bm" ] || [ -L "$dir/bm" ]; then
    echo "Left bm alone: $dir/bm is something else"
  elif [ -n "$existing" ]; then
    echo "Left bm alone: $existing has that name"
  else
    ln -s battlemat "$dir/bm"
    echo "Added the short name bm"
  fi
fi

case ":$PATH:" in
  *":$dir:"*) ;;
  *) echo "Add $dir to your PATH to run it by name." ;;
esac
echo "Next: battlemat auth login"
