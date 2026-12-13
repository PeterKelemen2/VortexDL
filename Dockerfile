# syntax=docker/dockerfile:1.7
#
# VortexDL image (docs/go-rewrite-plan.md §7): one static binary (Go, with
# SQLite linked in) with the embedded SPA, a minimal static ffmpeg/ffprobe,
# on an empty (scratch) base with a few files from distroless, and a static
# busybox for a shell when debugging. No package manager, no Python, no nginx.
# yt-dlp isn't in the image; the app downloads and verifies it at run time
# (§3.10).
#
# Build (BuildKit is required; it is the default builder in Docker 23+):
#   make docker
#   docker build --build-arg VERSION="$(cat VERSION)" -t vortex-dl:"$(cat VERSION)" .
# The image is built for the CPU of the machine that builds it.
# Only the ffmpeg feature test matrix:
#   make ffmpeg-matrix
#
# Run: see docker-compose.example.yml. The container listens on 8080, keeps
# its state in /app/data and runs as UID 10001 unless `user:` says otherwise.
#
# Stages:
#   web          builds frontend/ (Vite)                  -> /src/frontend/dist
#   build        builds the Go binary with the SPA embedded,
#                statically linked against Alpine's SQLite  -> /out/vortexdl
#                (also /out/root/tmp and /out/app/data, as scratch has no
#                shell)
#   ffmpeg       builds minimal static ffmpeg + ffprobe   -> /out
#   ffmpeg-test  runs docker/ffmpeg/test-matrix.sh on them; the final stage
#                copies the binaries from here, so a failing matrix fails the
#                build
#   glibc        the glibc files and libz.so.1 from Debian 12 that
#                yt-dlp_linux loads from the system
#   distroless   gcr.io/distroless/static-debian12:nonroot, only as a source
#                of the CA certificates and the files in /etc
#   busybox      the static (musl) busybox, for sh and the basic tools
#   (final)      scratch

ARG ALPINE_VERSION=3.24
# Must match the go directive in go.mod.
ARG GO_VERSION=1.27.5
ARG NODE_VERSION=22
ARG BUSYBOX_VERSION=1.37

# ---------------------------------------------------------------------------
# web: the Vue/Vite frontend.
# ---------------------------------------------------------------------------
FROM node:${NODE_VERSION}-alpine${ALPINE_VERSION} AS web
WORKDIR /src/frontend
COPY frontend/package.json frontend/package-lock.json ./
# The build tools are in "dependencies"; "devDependencies" holds only the
# linter and formatter, which the image does not need.
RUN --mount=type=cache,target=/root/.npm \
    npm ci --omit=dev --no-audit --no-fund
COPY frontend/ ./
RUN npm run build

# ---------------------------------------------------------------------------
# build: the Go binary with web/dist embedded. CGO links Alpine's SQLite
# (sqlite-static) into a fully static musl binary, which runs without any
# shared library. The build tags are the Makefile's TAGS plus timetzdata:
# the image has no /usr/share/zoneinfo, so the time zone database (about
# 450 kB) is built into the binary and TZ still works.
# ---------------------------------------------------------------------------
FROM golang:${GO_VERSION}-alpine${ALPINE_VERSION} AS build
RUN apk add --no-cache gcc musl-dev sqlite-dev sqlite-static
WORKDIR /src
ENV CGO_ENABLED=1 \
    GOTOOLCHAIN=local
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download
COPY VERSION ./
COPY cmd/ cmd/
COPY internal/ internal/
COPY web/ web/
COPY --from=web /src/frontend/dist/ web/dist/
# Empty: use the VERSION file.
ARG VERSION=
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build <<'EOF'
set -eu
version=${VERSION:-$(tr -d '[:space:]' < VERSION)}
go build -trimpath \
    -tags "libsqlite3 sqlite_omit_load_extension netgo osusergo nethttpomithttp2 timetzdata" \
    -ldflags "-s -w -linkmode external -extldflags -static -X github.com/PeterKelemen2/VortexDL/internal/version.Version=${version}" \
    -o /out/vortexdl ./cmd/vortexdl
# The data directory and /tmp, created here because the final image has
# no shell.
# /tmp is copied as part of /out/root, so it keeps mode 1777: copying the
# folder's own contents would create it 0755, and a tmpfs mounted there
# (docker-compose.example.yml) takes the mode of the folder it covers.
mkdir -p /out/app/data /out/root/tmp
chmod 0700 /out/app/data
chmod 1777 /out/root/tmp
EOF

# ---------------------------------------------------------------------------
# ffmpeg: minimal static ffmpeg + ffprobe (plan §7, "Minimal ffmpeg").
# Cached until a version, checksum, build.sh or the components list changes.
#
# Checksums: every tarball is checked against its SHA-256 before use. To
# bump a version, get the new checksum from a source you trust, for example:
#   curl -fLO https://ffmpeg.org/releases/ffmpeg-X.Y.tar.xz
#   curl -fLO https://ffmpeg.org/releases/ffmpeg-X.Y.tar.xz.asc
#   gpg --verify ffmpeg-X.Y.tar.xz.asc     (ffmpeg's release signing key)
#   sha256sum ffmpeg-X.Y.tar.xz
# then pass it with --build-arg FFMPEG_SHA256=... or update the default here.
# The feature test matrix must pass with the new version.
# ---------------------------------------------------------------------------
FROM alpine:${ALPINE_VERSION} AS ffmpeg
ARG FFMPEG_VERSION=9.1
ARG FFMPEG_SHA256=1a4d394ae63d190a526cd052eb4415c156b5c5e2df37efab41a7de0b8fde2433
# Alpine's lame-dev/opus-dev ship no static libraries, so these two are
# built from source as well.
ARG LAME_VERSION=3.100
ARG LAME_SHA256=ddfe36cab873794038ae2c1210557ad34857a4b6bdc515785d1da9e175b1da1e
ARG OPUS_VERSION=1.6.1
ARG OPUS_SHA256=6ffcb593207be92584df15b32466ed64bbec99109f007c82205f0194572411a1
RUN <<'EOF'
set -eu
apk add --no-cache build-base coreutils curl pkgconf xz zlib-dev zlib-static
# nasm is only used (and only needed) for ffmpeg's x86 assembly.
case "$(apk --print-arch)" in
x86 | x86_64) apk add --no-cache nasm ;;
esac
EOF
COPY docker/ffmpeg/build.sh docker/ffmpeg/components /usr/local/src/ffmpeg-build/
RUN sh /usr/local/src/ffmpeg-build/build.sh

# ---------------------------------------------------------------------------
# ffmpeg-test: the feature test matrix. A full ffmpeg from Alpine (only in
# this stage) makes the test media; the minimal build must handle every
# postprocessor command yt-dlp issues for VortexDL's options.
# ---------------------------------------------------------------------------
FROM alpine:${ALPINE_VERSION} AS ffmpeg-test
RUN apk add --no-cache ffmpeg
COPY --from=ffmpeg /out/ /opt/ffmpeg/
COPY docker/ffmpeg/components docker/ffmpeg/test-matrix.sh /opt/ffmpeg-test/
RUN MIN_FFMPEG=/opt/ffmpeg/ffmpeg \
    MIN_FFPROBE=/opt/ffmpeg/ffprobe \
    FULL_FFMPEG=/usr/bin/ffmpeg \
    COMPONENTS=/opt/ffmpeg-test/components \
    sh /opt/ffmpeg-test/test-matrix.sh /tmp/ffmpeg-matrix /opt/ffmpeg/ffmpeg-matrix.txt \
    && rm -rf /tmp/ffmpeg-matrix

# ---------------------------------------------------------------------------
# glibc: the standalone yt-dlp build (yt-dlp_linux.zip) is a PyInstaller bundle
# that brings its own Python, OpenSSL, libgcc_s and libffi, but loads these
# from the system: the glibc loader, libc, libdl, libm, libpthread, librt,
# libutil, and libz. Measured with LD_DEBUG=libs on yt-dlp 2026.12.12 making
# HTTPS requests. Nothing else of distroless cc (libssl, libstdc++, libgomp,
# most of libc6) was used, so the runtime is distroless static plus these
# files. Without one of them yt-dlp exits 127 ("error while loading shared
# libraries") and the first-run install fails its smoke test.
#
# Taken from the Debian release that the runtime image is built from
# (debian12 = bookworm). glibc 2.36 has the files and DNS lookups (NSS) and
# the C.UTF-8 locale built in, so no NSS module or locale file is needed.
# ---------------------------------------------------------------------------
FROM debian:12-slim AS glibc
RUN <<'EOF'
set -eu
dir=$(ls -d /usr/lib/*-linux-gnu)
triplet=${dir##*/}
case "$(uname -m)" in
x86_64) loader=/lib64/ld-linux-x86-64.so.2 ;;
aarch64) loader=/lib/ld-linux-aarch64.so.1 ;;
*) echo "unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac
mkdir -p "/out/lib/$triplet" "/out$(dirname "$loader")" \
    /out/usr/share/licenses/glibc /out/usr/share/licenses/zlib
for lib in libc.so.6 libdl.so.2 libm.so.6 libpthread.so.0 librt.so.1 libutil.so.1 libz.so.1; do
    cp -L "$dir/$lib" "/out/lib/$triplet/$lib"
done
cp -L "$loader" "/out$loader"
cp /usr/share/doc/libc6/copyright /out/usr/share/licenses/glibc/copyright
cp /usr/share/doc/zlib1g/copyright /out/usr/share/licenses/zlib/copyright
EOF

# ---------------------------------------------------------------------------
# distroless: the files the runtime takes from distroless static, so they
# keep coming from the same Debian release, and are updated with it:
#   /etc/ssl/certs/ca-certificates.crt  for the HTTPS client (yt-dlp brings
#                                       its own certifi bundle)
#   /etc/passwd, /etc/group             the nonroot and root entries
#   /etc/nsswitch.conf, /etc/services,  host and service lookups, for Go's
#   /etc/protocols                      resolver and yt-dlp's glibc
# Left out: tzdata (1265 small files; the Go binary has its own copy, and
# yt-dlp and ffmpeg only use UTC times), /etc/mime.types (the server maps
# media types itself), os-release and the dpkg status files.
# ---------------------------------------------------------------------------
FROM gcr.io/distroless/static-debian12:nonroot AS distroless

# ---------------------------------------------------------------------------
# busybox: a static shell and the basic tools (ls, cat, ps, wget, ...) for
# `docker exec -it <container> sh`. /bin/busybox is one statically linked
# file (about 1.2 MB); the other entries in /bin are hard links to it.
# ---------------------------------------------------------------------------
FROM busybox:${BUSYBOX_VERSION}-musl AS busybox

# ---------------------------------------------------------------------------
# Runtime: scratch. No package manager; busybox is the only shell. The glibc
# stage adds what yt-dlp needs.
# ---------------------------------------------------------------------------
FROM scratch

ARG VERSION=
LABEL org.opencontainers.image.title="VortexDL" \
      org.opencontainers.image.description="Self-hosted yt-dlp web front end" \
      org.opencontainers.image.source="https://github.com/PeterKelemen2/VortexDL" \
      org.opencontainers.image.version="${VERSION}"
# The app icon for Dozzle (https://dozzle.dev/guide/app-icons):
# frontend/public/favicon.svg as a base64 data URI. web/icon_test.go fails if
# the two differ. To update it after a favicon change:
#   echo "data:image/svg+xml;base64,$(base64 -w0 frontend/public/favicon.svg)"
LABEL dev.dozzle.icon="data:image/svg+xml;base64,PHN2ZyB4bWxucz0iaHR0cDovL3d3dy53My5vcmcvMjAwMC9zdmciIHZpZXdCb3g9IjAgMCAyNCAyNCI+PHJlY3Qgd2lkdGg9IjI0IiBoZWlnaHQ9IjI0IiByeD0iNCIgZmlsbD0iIzBlMGYxMiIvPjxyZWN0IHg9IjIuNSIgeT0iMi41IiB3aWR0aD0iOC43NSIgaGVpZ2h0PSI4Ljc1IiByeD0iMS41IiBmaWxsPSIjMWU0ZmE4Ii8+PHJlY3QgeD0iMTIuNzUiIHk9IjIuNSIgd2lkdGg9IjguNzUiIGhlaWdodD0iOC43NSIgcng9IjEuNSIgZmlsbD0iI2U4YTMxNyIvPjxyZWN0IHg9IjIuNSIgeT0iMTIuNzUiIHdpZHRoPSI4Ljc1IiBoZWlnaHQ9IjguNzUiIHJ4PSIxLjUiIGZpbGw9IiNhMzEyMmEiLz48cmVjdCB4PSIxMi43NSIgeT0iMTIuNzUiIHdpZHRoPSI4Ljc1IiBoZWlnaHQ9IjguNzUiIHJ4PSIxLjUiIGZpbGw9IiNmM2YxZWMiLz48L3N2Zz4K"

COPY --from=distroless /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=distroless \
     /etc/passwd /etc/group /etc/nsswitch.conf /etc/services /etc/protocols \
     /etc/
COPY --from=distroless /usr/share/doc/netbase/copyright /usr/share/licenses/netbase/copyright
COPY --from=busybox /bin/ /bin/
COPY --from=build /out/root/ /
COPY --from=glibc /out/ /
COPY --from=build /out/vortexdl /usr/local/bin/vortexdl
# The ffmpeg binaries come from the test stage, so the image only builds
# when the feature test matrix has passed on exactly these files.
COPY --from=ffmpeg-test /opt/ffmpeg/ffmpeg /opt/ffmpeg/ffprobe /usr/local/bin/
COPY --from=ffmpeg-test \
     /opt/ffmpeg/FFMPEG-LICENSE \
     /opt/ffmpeg/ffmpeg-configure.txt \
     /opt/ffmpeg/LAME-COPYING \
     /opt/ffmpeg/OPUS-COPYING \
     /opt/ffmpeg/ffmpeg-matrix.txt \
     /usr/share/licenses/ffmpeg/
COPY --from=build --chown=10001:10001 /out/app/ /app/

# DATABASE_PATH also places the other state: device downloads, the yt-dlp
# versions, yt-dlp's cache and (when /tmp is noexec) yt-dlp's TMPDIR all go
# next to the database, in /app/data.
# DATABASE_PATH isn't set here: its default is already /app/data/app.db, and
# setting it would hide a Python-era SQLALCHEMY_DATABASE_URI that points
# elsewhere (that variable is read only when DATABASE_PATH is empty).
ENV LISTEN_ADDR=:8080 \
    FFMPEG_PATH=/usr/local/bin/ffmpeg

WORKDIR /app
# Default only; compose `user:` can set the owner of the media folders.
USER 10001:10001
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=30s --retries=3 \
    CMD ["/usr/local/bin/vortexdl", "healthcheck"]

ENTRYPOINT ["/usr/local/bin/vortexdl"]
CMD ["serve"]
