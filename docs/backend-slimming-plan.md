# Backend slimming plan

Status: done · 2026-12-13 · items 1–5 are commits `9f7dc53` to `11cf374` on `go-rewrite`; item 6 was added later

## Result

Measured the same way as the starting point below, with the build tags from the Makefile.

| What | Before | After |
|---|---|---|
| Module download (`go mod download`) | 438 MB | 58 MB |
| Cold build (empty caches) | 11.1 s wall, 56 s CPU | 5.8 s wall, 34 s CPU |
| Cold build on top of a built standard library | 7.9 s wall, 28 s CPU | 2.8 s wall, 12.3 s CPU |
| Build cache after a cold build | 214 MB | 136 MB |
| Docker image (`docker image ls`) | 74.4 MB before item 6 | 48.1 MB |
| Binary in the image (static) | 15.8 MB | 11.8 MB, SQLite included |
| Local binary (links the system `libsqlite3`) | 15.8 MB | 10.2 MB |
| Server start to first `/health` (new database) | 16 ms | 14 ms |
| Idle memory (RSS) | 24.5 MB | 20.5 MB |
| Modules in `go.mod` | 8 direct, 12 indirect | 6 direct, none indirect |

Database speed, from a store benchmark through the real pools (not committed; median of 3 runs):

| Operation | `modernc.org/sqlite` | system SQLite |
|---|---|---|
| Write transaction with one `INSERT` | 18.2 µs | 13.5 µs |
| Single-row lookup by primary key | 7.3 µs | 5.3 µs |
| Read 100 rows of 7 columns | 76 µs | 92 µs |

Writes and single-row reads are faster. Long result sets are slower, because `mattn/go-sqlite3` makes a C call for each column of each row. All of these are microseconds, and the server's work is waiting for yt-dlp and the disk, so neither direction is visible in use.

Checks beyond the tests: the new migrator and the old goose binary read each other's history; `vortexdl ytdlp install` installed the real yt-dlp 2026.12.12 from GitHub over HTTP/1.1 and verified it with `internal/pgp`; the image builds, passes its health check, and installs yt-dlp on first start.

Goal: a Go backend that is faster to build, smaller to ship, and no heavier to run. Fewer modules to download and compile, and a smaller binary. Each item below can be done and committed on its own.

## Constraints

- The behaviour stays the same: the same API, the same database format, the same checks on yt-dlp releases.
- Databases that the current Go backend has already migrated keep working. The migration history stays in `goose_db_version`, in goose's format.
- The image binary stays fully static, so distroless needs no extra shared library.
- A small amount of local code is better than a dependency, if the code stays simple. Security-relevant code (the release signature check) is tested against yt-dlp's real signature and against forged ones.

## Starting point

Measured on a 12-thread x86-64 machine, Go 1.27, `CGO_ENABLED=0`, with empty module and build caches.

| What | Value |
|---|---|
| Module download (`go mod download`) | 438 MB, of which `modernc.org/sqlite` + `modernc.org/libc` are 248 MB and `cloudflare/circl` is 52 MB |
| Cold build (`go build`, empty cache) | 11.1 s wall, 56 s CPU |
| Cold build on top of a built standard library | 7.9 s wall, 28 s CPU, of which `modernc.org/sqlite` is 6.4 s wall, 18.5 s CPU |
| Build cache after a cold build | 214 MB |
| Binary (`-s -w`) | 15.8 MB |
| Server start to first `/health` (new database) | 16 ms |
| Idle memory (RSS) | 24.5 MB |
| Modules in `go.mod` | 8 direct, 12 indirect |

The server is already light at run time: it starts in milliseconds and does not wake up when idle. Most of the weight is in the build and the binary.

What each dependency adds to a cold build on top of the standard library:

| Module | Wall | CPU | Used for |
|---|---|---|---|
| `modernc.org/sqlite` | 6.4 s | 18.5 s | the database driver (C translated to Go) |
| `ProtonMail/go-crypto` (+ `cloudflare/circl`) | 0.65 s | 3.5 s | checking one RSA signature on yt-dlp's checksum file |
| `golang.org/x/term` | 0.32 s | 0.73 s | the no-echo password prompt |
| `golang.org/x/sys/unix` | 0.29 s | 0.63 s | `statfs`, `prctl` |
| `pressly/goose` | 0.25 s | 1.0 s | applying 7 embedded SQL files |
| `golang.org/x/image` | 0.23 s | 0.78 s | WebP decoding, image scaling |
| `golang.org/x/crypto` | 0.12 s | 0.24 s | argon2id, bcrypt |
| `golang.org/x/time` | 0.04 s | 0.08 s | one token bucket |

## 1. Link the system SQLite instead of `modernc.org/sqlite`

Decided on 2026-12-13. This replaces the "pure Go, CGO-free" choice in `go-rewrite-plan.md` §3.2.

- Use `mattn/go-sqlite3` with the `libsqlite3` build tag, so it links the system SQLite and does not compile its bundled copy. Also `sqlite_omit_load_extension` (the app never loads extensions) and `netgo osusergo` (keep the pure-Go DNS and user lookup with CGO on). The Makefile's `TAGS` holds the list; the Dockerfile and CI use the same tags.
- The Docker build stage installs `gcc musl-dev sqlite-dev sqlite-static` and links with `-linkmode external -extldflags -static`. The result is a static musl binary, so distroless needs no `libsqlite3.so`.
- The DSN parameters (`_busy_timeout`, `_foreign_keys`, `_journal_mode`, `_synchronous`, `_txlock`, `_query_only`) have the same names in both drivers. `IsBusy` and `IsUniqueViolation` use `sqlite3.Error`. Timestamps go through `store.Time`, so the stored text does not change.
- Local builds and tests need a C compiler and the SQLite headers. `go test -race` already needed CGO.
- The SQLite version now comes from Alpine (in the image) or from the system (local builds). The weekly image rebuild picks up SQLite fixes.

## 2. Replace goose with a small migrator

`internal/store` uses goose only to apply the embedded SQL files in order and to report their state. goose also brings `text/template`, `regexp`, `multierr`, `mfridman/interpolate`, and `modernc.org/sqlite` as a module requirement.

- Keep the `goose_db_version` table and its format (`id`, `version_id`, `is_applied`, `tstamp`, and the version 0 row that goose writes when it makes the table). Databases migrated by goose stay correct, and a migrated database can still go back to an older build.
- Keep the `-- +goose Up` line in the SQL files. The migrator runs the text after it.
- Each migration runs in one write transaction, together with its `goose_db_version` row.

## 3. Replace `ProtonMail/go-crypto` with a small signature check

The app checks one thing: a binary OpenPGP v4 signature, made with yt-dlp's RSA key, over `SHA2-256SUMS`. The real signature uses SHA-512.

- Add `internal/pgp`: read an armored v4 RSA public key, compute its fingerprint, and verify a detached v4 signature (type 0x00, binary document) with `crypto/rsa`. Accept SHA-256, SHA-384 and SHA-512 only. Refuse unknown critical subpackets and expired signatures. The embedded key stays pinned by its fingerprint.
- `managertest` signs its fake releases with RSA keys through the same package.
- Test against the real 2026.11.23 signature in `testdata`, and against changed data, a changed signature, another key, and malformed packets.

This removes `ProtonMail/go-crypto` and `cloudflare/circl` (55 MB of module download).

## 4. Replace `x/time/rate` with a local token bucket

`auth.Limiter` uses `rate.Limiter` only for a token bucket per key. A float token count and a timestamp per bucket do the same.

## 5. Build without HTTP/2

The server speaks plain HTTP (TLS is the reverse proxy's job), and the only HTTP client downloads yt-dlp releases from GitHub. Neither uses HTTP/2. The `nethttpomithttp2` build tag removes the bundled HTTP/2 code: 590 kB of binary.

## 6. Run on distroless static instead of distroless cc

Added after items 1–5, when the base image (about 28 MB) had become the largest part of the image.

The Go binary and ffmpeg are static. Only the standalone yt-dlp build (a PyInstaller bundle) needs glibc. It brings its own Python, OpenSSL, libgcc_s and libffi. Traced with `LD_DEBUG=libs` while yt-dlp 2026.12.12 made HTTPS requests, it loads only the glibc loader, `libc`, `libdl`, `libm`, `libpthread`, `librt`, `libutil`, and `libz` from the system.

- The runtime is `gcr.io/distroless/static-debian12:nonroot` (CA certificates, tzdata, `/etc/passwd`).
- A `glibc` stage copies those eight files from `debian:12-slim`, the release distroless is built from, with the glibc and zlib copyright files. It replaces the `zlib` stage.
- glibc 2.36 has the files and DNS lookups (NSS) and the C.UTF-8 locale built in, so no NSS module or locale file is needed.

Checked in the new image: `yt-dlp --version`; HTTPS requests with no loader errors; a real download converted to MP3 by ffmpeg with metadata; and a fresh container that installs yt-dlp on first start, passes its health check, and uses `TZ`.

If a later yt-dlp build loads another system library, the first-run install fails its smoke test with exit code 127. Trace it again with `LD_DEBUG=libs`, and add the library to the `glibc` stage.

## Not done, on purpose

- **`golang.org/x/sys` and `golang.org/x/term`.** `x/crypto` (argon2) needs `x/sys` anyway, so the module stays. Calling `syscall` directly would save about 0.5 s of a cold build, but needs separate code for each OS.
- **`golang.org/x/image`.** WebP thumbnails need its decoder.
- **`golang.org/x/crypto`.** argon2id and bcrypt are not in the standard library.
- **UPX or other binary packers.** They make the file smaller but the process larger and slower to start, and virus scanners often flag packed binaries.
- **`GOAMD64=v3`.** It makes the binary unusable on older CPUs, for very little gain in an I/O-bound server.
- **`ncruces/go-sqlite3` (SQLite in WebAssembly).** No CGO, but it adds a WebAssembly runtime and compiles SQLite when the server starts. It is not lighter than item 1.
