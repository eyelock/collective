#!/usr/bin/env bash
# Installs the two ynh releases e2e chapter 41 runs `ynh install` with, both
# pinned by version and sha256: <dir>/0.18.2/ynh and <dir>/0.19.0/ynh. Point
# E2E_YNH_DIR at <dir>. CI runs this; so can you.
# Usage: tools/dev/install-ynh.sh <dir>
set -euo pipefail

[ $# -eq 1 ] || { echo "usage: $0 <dir>" >&2; exit 2; }
mkdir -p "$1"
DIR=$(cd "$1" && pwd)

# The digests are those in each release's checksums.txt.
case "$(uname -s)_$(uname -m)" in
  Linux_x86_64)
    asset=linux_amd64
    sha_0_18_2=94e7a4448d8d728abe4013b509b44593f540146623e94bea079c59e0225a9b68
    sha_0_19_0=fd20d604da56c480ff88ca70426a8d4b6c7932dc729670836e2220c4695377be ;;
  Linux_aarch64)
    asset=linux_arm64
    sha_0_18_2=81d16f68c4244abac9e34ea13993d01b6396dbc7a53266b41495bacd7dc2b746
    sha_0_19_0=362024ee209025428ed2f24e91f5eceee2193a35057729b96f121aad9e4c1c6b ;;
  Darwin_arm64)
    asset=darwin_arm64
    sha_0_18_2=dd18a0cabcf16df9c3ab40e28099d6e544e1b1c5357ccd13cbd33aa90162f8cb
    sha_0_19_0=d5df09dcac34c01567bdf8fac05d7b4a03a571dbd586ffa83f3aa6ba34d3c2a0 ;;
  Darwin_x86_64)
    asset=darwin_amd64
    sha_0_18_2=dd7abbc10512ccea2f4376f379a64911c6935446c36b159b2f99bb8249418fbe
    sha_0_19_0=aa80d1b36b7dd2f4d88eee2fc8864eaa31026d316a8beea50d582a154672b462 ;;
  *) echo "no pinned ynh for $(uname -s) $(uname -m)" >&2; exit 1 ;;
esac

# install <version> <sha256>
install_ynh() {
  local version="$1" sha="$2" tarball="$DIR/$1/ynh.tar.gz"
  mkdir -p "$DIR/$version"
  curl -fsSL -o "$tarball" \
    "https://github.com/eyelock/ynh/releases/download/v${version}/ynh_${version}_${asset}.tar.gz"
  if command -v sha256sum >/dev/null; then
    echo "$sha  $tarball" | sha256sum -c - >/dev/null
  else
    echo "$sha  $tarball" | shasum -a 256 -c - >/dev/null
  fi
  tar -xzf "$tarball" -C "$DIR/$version" ynh
  "$DIR/$version/ynh" version
}

install_ynh 0.18.2 "$sha_0_18_2"
install_ynh 0.19.0 "$sha_0_19_0"
