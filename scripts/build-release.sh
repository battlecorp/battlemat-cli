#!/bin/sh
# Build every release target into a folder: an archive each, and their
# checksums. Usage: scripts/build-release.sh <version> [folder]
set -eu

version="${1:?usage: build-release.sh <version> [folder]}"
out="${2:-dist}"
version="${version#v}"

mkdir -p "$out"

for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
  os="${target%/*}"
  arch="${target#*/}"
  name="battlemat_${version}_${os}_${arch}"
  stage="$out/$name"
  mkdir -p "$stage"
  binary="battlemat"
  [ "$os" = "windows" ] && binary="battlemat.exe"

  # No cgo: the binary is static and needs nothing from the machine it runs on.
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath \
    -ldflags "-s -w -X main.version=${version}" -o "$stage/$binary" ./cmd/battlemat
  cp LICENSE README.md "$stage/"

  if [ "$os" = "windows" ]; then
    (cd "$out" && zip -q -r "$name.zip" "$name")
  else
    tar -C "$out" -czf "$out/$name.tar.gz" "$name"
  fi
  # Only the folder this loop made is removed: its name is built above.
  rm -r "$out/battlemat_${version}_${os}_${arch}"
  echo "built $name"
done

# sha256sum on Linux, shasum on macOS: both write "<hash>  <file>".
if command -v sha256sum >/dev/null 2>&1; then
  (cd "$out" && sha256sum battlemat_*.tar.gz battlemat_*.zip > checksums.txt)
else
  (cd "$out" && shasum -a 256 battlemat_*.tar.gz battlemat_*.zip > checksums.txt)
fi
echo "checksums in $out/checksums.txt"
