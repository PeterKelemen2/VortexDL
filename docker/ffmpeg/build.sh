#!/bin/sh
# Builds the minimal static ffmpeg and ffprobe for the VortexDL image
# (docs/go-rewrite-plan.md §7, "Minimal ffmpeg"). Runs in the Dockerfile's
# `ffmpeg` stage on Alpine, so the binaries are static musl executables that
# run on any Linux base image.
#
# Environment (the Dockerfile's build ARGs):
#   FFMPEG_VERSION FFMPEG_SHA256   ffmpeg release tarball (.tar.xz)
#   LAME_VERSION   LAME_SHA256     LAME source tarball (libmp3lame)
#   OPUS_VERSION   OPUS_SHA256     libopus source tarball
#   FFMPEG_URL, LAME_URL, OPUS_URL (optional) override the download URLs.
#   COMPONENTS (optional) the components list; default: next to this script.
#
# Output in /out: ffmpeg, ffprobe, FFMPEG-LICENSE, ffmpeg-configure.txt,
# LAME-COPYING, OPUS-COPYING.
#
# Alpine's lame-dev and opus-dev packages contain shared libraries only, so
# LAME and libopus are built here as static libraries first. zlib (needed by
# the PNG decoder and encoder) comes from Alpine's zlib-static package.
set -eu

: "${FFMPEG_VERSION:?}" "${FFMPEG_SHA256:?}"
: "${LAME_VERSION:?}" "${LAME_SHA256:?}"
: "${OPUS_VERSION:?}" "${OPUS_SHA256:?}"
FFMPEG_URL=${FFMPEG_URL:-https://ffmpeg.org/releases/ffmpeg-$FFMPEG_VERSION.tar.xz}
LAME_URL=${LAME_URL:-https://downloads.sourceforge.net/project/lame/lame/$LAME_VERSION/lame-$LAME_VERSION.tar.gz}
OPUS_URL=${OPUS_URL:-https://ftp.osuosl.org/pub/xiph/releases/opus/opus-$OPUS_VERSION.tar.gz}

here=$(cd "$(dirname "$0")" && pwd)
components=${COMPONENTS:-$here/components}
deps=/opt/ffdeps
src=/tmp/ffsrc
out=/out
jobs=$(nproc)

# fetch URL SHA256 FILE: download over HTTPS and check the SHA-256.
# A mirror connection can crawl at a few KB/s for minutes. curl aborts one
# that stays under 50 KB/s for 30 s; that is a timeout, which --retry
# retries on a new connection.
fetch() {
    printf 'Downloading %s\n' "$1"
    curl -fsSL --retry 3 --connect-timeout 20 --speed-limit 51200 --speed-time 30 \
        --proto '=https' --proto-redir '=https' -o "$3" "$1"
    actual=$(sha256sum "$3" | cut -d' ' -f1)
    if [ "$actual" != "$2" ]; then
        printf '\nSHA-256 mismatch for %s\n  expected %s\n  actual   %s\n' "$1" "$2" "$actual" >&2
        printf 'Check the file independently (for ffmpeg: gpg --verify against the .asc signature)\n' >&2
        printf 'before you change the checksum build ARG.\n' >&2
        exit 1
    fi
}

mkdir -p "$src" "$out" "$deps"

# Size: every function and variable gets its own section, so the final
# static link (-Wl,--gc-sections) drops what ffmpeg doesn't reach, also in
# LAME, libopus and musl. Used with ffmpeg's --enable-lto and --enable-small.
SIZE_CFLAGS="-ffunction-sections -fdata-sections"

# --- LAME (libmp3lame), static ---------------------------------------------
cd "$src"
fetch "$LAME_URL" "$LAME_SHA256" lame.tar.gz
tar -xzf lame.tar.gz
cd "lame-$LAME_VERSION"
# LAME 3.100 is from 2017; -std=gnu17 keeps a newer GCC (C23 by default)
# from rejecting old-style code. $SIZE_CFLAGS: see below.
CFLAGS="-O2 -std=gnu17 $SIZE_CFLAGS" ./configure --prefix="$deps" \
    --enable-static --disable-shared --disable-frontend --disable-gtktest \
    --disable-dependency-tracking
make -j"$jobs"
make install
cp COPYING "$out/LAME-COPYING"

# --- libopus, static ---------------------------------------------------------
cd "$src"
fetch "$OPUS_URL" "$OPUS_SHA256" opus.tar.gz
tar -xzf opus.tar.gz
cd "opus-$OPUS_VERSION"
CFLAGS="-O2 $SIZE_CFLAGS" ./configure --prefix="$deps" \
    --enable-static --disable-shared --disable-doc --disable-extra-programs \
    --disable-dependency-tracking
make -j"$jobs"
make install
cp COPYING "$out/OPUS-COPYING"

# --- ffmpeg --------------------------------------------------------------------
cd "$src"
fetch "$FFMPEG_URL" "$FFMPEG_SHA256" ffmpeg.tar.xz
tar -xJf ffmpeg.tar.xz
cd "ffmpeg-$FFMPEG_VERSION"

# Plan §7 flags, plus:
#  --enable-pthreads: the ffmpeg program needs threads (ffmpeg_deps), and
#    --disable-autodetect would otherwise leave them off, silently dropping
#    the ffmpeg program from the build.
#  --enable-zlib: the PNG decoder and encoder depend on zlib, which is
#    autodetected (and so off) by default.
#  --pkg-config-flags=--static and -static: link everything statically.
#  --enable-lto, $SIZE_CFLAGS and -Wl,--gc-sections: a smaller binary.
set -- \
    --pkg-config-flags=--static \
    --extra-cflags="-I$deps/include $SIZE_CFLAGS" \
    --extra-ldflags="-L$deps/lib -static -Wl,--gc-sections" \
    --enable-lto \
    --extra-libs=-lm \
    --disable-everything --disable-autodetect --disable-network \
    --disable-doc --disable-debug \
    --enable-small --enable-static --disable-shared \
    --enable-pthreads --enable-zlib \
    --enable-ffmpeg --enable-ffprobe --disable-ffplay \
    --enable-libmp3lame --enable-libopus

# configure ignores a component name it doesn't know, without an error, so
# check every name against configure's own lists before the long build.
unknown=0
while read -r kind names; do
    case $kind in '' | '#'*) continue ;; esac
    known=$(./configure "--list-${kind}s" | tr -s ' \t' '\n')
    for name in $names; do
        if ! printf '%s\n' "$known" | grep -qx "$name"; then
            echo "components: configure has no $kind named '$name' (see ./configure --list-${kind}s)" >&2
            unknown=1
        fi
    done
done <"$components"
[ "$unknown" = 0 ] || exit 1

while read -r kind names; do
    case $kind in '' | '#'*) continue ;; esac
    # shellcheck disable=SC2086 # split the names on purpose
    list=$(echo $names | tr ' ' ',')
    set -- "$@" "--enable-$kind=$list"
done <"$components"

printf 'configure'
printf ' \\\n    %s' "$@"
printf '\n\n'

if ! PKG_CONFIG_PATH="$deps/lib/pkgconfig" ./configure "$@" >configure.out 2>&1; then
    cat configure.out
    echo '--- tail of ffbuild/config.log ---'
    tail -n 60 ffbuild/config.log || true
    exit 1
fi
cat configure.out
# The names were checked above, and the test matrix checks that every
# listed component is in the binary, so warnings are a hint, not a gate.
if grep -i 'warning' configure.out; then
    echo '^^^ configure warnings: check them if the feature test matrix fails' >&2
fi

make -j"$jobs"

for prog in ffmpeg ffprobe; do
    if readelf -l "$prog" | grep -q 'program interpreter'; then
        echo "$prog is dynamically linked; expected a static binary" >&2
        exit 1
    fi
    install -m 0755 "$prog" "$out/$prog"
done
strip "$out/ffmpeg" "$out/ffprobe"

# LGPL v2.1 or later: ffmpeg's license summary plus the full license text.
{
    cat LICENSE.md
    printf '\n\n----------------------------------------------------------------------\n\n'
    cat COPYING.LGPLv2.1
} >"$out/FFMPEG-LICENSE"

{
    echo "ffmpeg $FFMPEG_VERSION"
    echo "  source: $FFMPEG_URL"
    echo "  sha256: $FFMPEG_SHA256"
    echo "LAME (libmp3lame) $LAME_VERSION"
    echo "  source: $LAME_URL"
    echo "  sha256: $LAME_SHA256"
    echo "libopus $OPUS_VERSION"
    echo "  source: $OPUS_URL"
    echo "  sha256: $OPUS_SHA256"
    echo "zlib $(pkg-config --modversion zlib) (Alpine zlib-static)"
    echo "musl libc (Alpine)"
    echo
    echo "configure arguments:"
    printf '  %s\n' "$@"
    echo
    "$out/ffmpeg" -hide_banner -buildconf
} >"$out/ffmpeg-configure.txt"

ls -l "$out"
