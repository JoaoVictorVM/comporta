#!/usr/bin/env bash
# Regenerates the demo recording with the pinned VHS. The VHS release is
# downloaded once into bin/ and checked against the checksum published with
# it before it ever runs; ttyd and ffmpeg come from the system. The binary
# recorded is built from this checkout.
#
# With --check the tape is rendered in a temporary directory (or in
# DEMO_RECORDINGS_DIR when set) and the run fails if a milestone never
# appears or the GIF is missing or invalid. The GIF is never compared byte by
# byte: it shows the random admin token of its own run.
set -euo pipefail

root="$(cd "$(dirname "$0")/.." && pwd)"
cd "$root"
vhs_version=0.12.1

case "$(uname -s)-$(uname -m)" in
  Linux-x86_64) asset=vhs_${vhs_version}_Linux_x86_64; sum=eb33787a5b1cebf91fe0b18bd231e2d71d36c1ff4babd99ddac1a6ab411efd10 ;;
  Linux-aarch64 | Linux-arm64) asset=vhs_${vhs_version}_Linux_arm64; sum=0b27029809fcc2ca2c381cceb854cbe03479a0f229b963e9bc3a2f2c36ffd3e7 ;;
  Darwin-arm64) asset=vhs_${vhs_version}_Darwin_arm64; sum=b5b524ed60c949eb80dfb685a18eeb135eb863c97f7279689b4e153363cd27c5 ;;
  Darwin-x86_64) asset=vhs_${vhs_version}_Darwin_x86_64; sum=24596d14673251496e37f5cd984ad0a1d864f3d1c4ec1f2eca251f6b9fe6367d ;;
  *) echo "no pinned VHS for $(uname -s) $(uname -m); run this on Linux or macOS (WSL works on Windows)" >&2; exit 1 ;;
esac

for dependency in ttyd ffmpeg; do
  if ! command -v "$dependency" >/dev/null 2>&1; then
    echo "VHS needs $dependency on the PATH; install it and run again" >&2
    exit 1
  fi
done

checksum() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | cut -d' ' -f1
  else
    shasum -a 256 "$1" | cut -d' ' -f1
  fi
}

tools="bin/vhs-$vhs_version"
archive="$tools/$asset.tar.gz"
if [ ! -f "$archive" ]; then
  mkdir -p "$tools"
  curl -fsSL -o "$archive.part" "https://github.com/charmbracelet/vhs/releases/download/v$vhs_version/$asset.tar.gz"
  mv "$archive.part" "$archive"
fi
if [ "$(checksum "$archive")" != "$sum" ]; then
  echo "the VHS archive in $archive does not match the pinned checksum; delete it and run again" >&2
  exit 1
fi
tar -xzf "$archive" -C "$tools"
vhs="$(find "$tools" -type f -name vhs | head -n 1)"
if [ -z "$vhs" ]; then
  echo "the VHS archive holds no vhs binary" >&2
  exit 1
fi
chmod +x "$vhs"

recorded="bin/demo-recordings"
mkdir -p "$recorded"
CGO_ENABLED=0 go build -o "$recorded/comporta" ./cmd/comporta
export PATH="$root/$recorded:$PATH"

tape=docs/recordings/demo.tape
if [ "${1:-}" != "--check" ]; then
  "$vhs" "$tape"
  exit 0
fi

out="${DEMO_RECORDINGS_DIR:-$(mktemp -d)}"
mkdir -p "$out"
# VHS reads an unquoted absolute path as commands, so the path is quoted.
sed "s#^Output docs/assets/demo.gif\$#Output \"$out/demo.gif\"#" "$tape" > "$out/demo.tape"
if ! grep -qF "Output \"$out/demo.gif\"" "$out/demo.tape"; then
  echo "the tape does not write docs/assets/demo.gif" >&2
  exit 1
fi
"$vhs" "$out/demo.tape"
if [ ! -s "$out/demo.gif" ] || [ "$(head -c 6 "$out/demo.gif")" != "GIF89a" ]; then
  echo "the rendered recording is not a GIF" >&2
  exit 1
fi
echo "rendered $out/demo.gif"
