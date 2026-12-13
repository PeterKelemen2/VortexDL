# VortexDL: Go backend rewrite plan

Status: decisions agreed (see §10) · 2026-12-03 · based on `main` @ `e732b69`

---

## 1. What the application does today

VortexDL is a self-hosted, multi-user web front end for **yt-dlp**. Users paste a URL, choose format options, and the server downloads the media in the background. Each finished file can go to one of three places: the user's browser (stored on the server for later download), a remote machine over SFTP, or both.

### 1.1 Runtime shape

```
┌──────────────────────── one container (supervisord) ─────────────────────────┐
│ nginx :80 ── static Vue SPA                                                  │
│    └── /auth /admin /jobs /api-keys /remote-machines /uploads /health ──┐   │
│ uvicorn :8000 (FastAPI, async SQLAlchemy + aiosqlite)  ◄────────────────┘   │
│    ├── in-process asyncio job queue (N workers) ── yt-dlp (Python lib, thread)│
│    ├── in-process SSE bus (per-user asyncio.Queue)                            │
│    └── asyncssh connection pool ── SFTP upload / browse                       │
│ alembic migrations run on every start                                         │
└──────────────────────────────────────────────────────────────────────────────┘
volumes: /app/data (SQLite) · /app/downloads/<user_id>/ · /app/uploads/profile_images/<user_id>/
```

### 1.2 Feature map

| Area | What it does | Key code |
|---|---|---|
| **Downloads** | Queues a yt-dlp job with these options: quality (best/1080/720/480/360/audio-only), audio codec, container, embed subs/metadata/thumbnail, playlist on/off. A Bearer token or an `X-API-Key` header can submit a job. | `services/download_service.py`, `services/job_service.py` |
| **Job lifecycle** | States are queued → running → finished/failed/canceled. You can list jobs (paged, with a status filter), get one job, cancel, retry, and download the file. Jobs left in progress at shutdown go back on the queue when the app starts. | `core/job_queue.py` |
| **Live progress** | An SSE stream at `/jobs/stream?token=<JWT>` sends `job_update` events. The frontend can auto-download a job when it finishes. | `core/sse_bus.py`, `routes/jobs.py` |
| **Remote delivery** | Admins set up SSH targets (password or key file). Users must be assigned to a target. Files go over SFTP into a confined subfolder. Users can browse the remote folders (read-only). Host keys are pinned on first use (TOFU). | `services/remote_machine_service.py`, `core/ssh_pool.py` |
| **Auth** | Register and log in. The JWT access token lasts 15 min and is kept in memory. The refresh token lasts 14 days in an HttpOnly cookie with path `/auth`. A double-submit CSRF cookie protects requests. A session list lets users revoke one session or all of them. | `services/auth_service.py`, `core/dependencies.py` |
| **2FA** | TOTP enrolment shows a QR code. There are 10 backup codes (bcrypt-hashed). Turning 2FA off needs the password. | `services/totp_service.py`, `twofactor_service.py` |
| **Account flows** | Email verification (can be made mandatory) and password reset. Only hashed tokens are stored, and the responses don't reveal whether an account exists. SMTP falls back to console logging when it isn't configured. | `services/account_service.py`, `email_service.py` |
| **API keys** | Users create named keys (`ytk_…`) with an optional expiry. The DB stores a SHA-256 hash. Keys only work on `POST /jobs/downloads` and `GET /auth/me`. | `services/api_key_service.py` |
| **Profile images** | Upload JPG/PNG/WEBP up to 5 MB. Crops are made on the client. The server makes avatar, thumbnail and preview sizes. The originals and all sizes are served publicly from `/uploads`. | `services/user_image_service.py` |
| **Admin** | User list, rename, role change, forced password change (confirmed by email), user delete, audit log viewer, remote machine CRUD, assignments. | `routes/admin.py`, `routes/remote_machines.py` |
| **Bootstrap** | Env vars `INITIAL_ADMIN_*` create the first admin when the app starts. | `auth_service.bootstrap_initial_admin` |
| **Rate limits** | slowapi limits per IP on login, register, refresh, reset, verify and download. | `core/rate_limit.py` |

Data model: 10 tables (`users`, `roles`, `refresh_tokens`, `user_images`, `jobs`, `api_keys`, `audit_logs`, `remote_machines`, `user_remote_machines`, `alembic_version`). The latest migration is `0014`.

---

## 2. Problems in the current backend

I confirmed each item below in the code. These problems are the reasons for the redesign choices in §3.

> **Scope changes:**
> - The rewrite drops **remote machines** (SSH/SFTP delivery). Downloads go into folders on the host, mounted into the container (§3.6). Because of that, S2, S10 and P6 no longer apply. They stay in the tables below to record why the feature's code goes away.
> - The rewrite also drops **API keys**. The browser session is the only way to sign in (§3.4).
> - The rewrite also drops **2FA** (TOTP and backup codes). S6 and S7 no longer apply. With no TOTP secrets left to protect, the plan has no encryption-at-rest key either.

### 2.1 Security

| # | Issue | Where | Impact |
|---|---|---|---|
| S1 | **SSRF via download URL.** The only check is that the URL starts with `http(s)://`. yt-dlp's generic extractor then fetches any host, including `127.0.0.1:8000`, the LAN and cloud metadata (`169.254.169.254`), and it follows redirects. | `schemas/job.py` | Any registered user can probe or read internal services. |
| S2 | **Remote host key not pinned on the job path.** `_connect` checks a fingerprint only if one is already stored. Only the admin "Test" button saves one. A machine that nobody has tested accepts **any** host key, every time. | `ssh_pool.py`, `remote_machine_service.py:190` | Man-in-the-middle attack on SFTP delivery, which also exposes the SSH password. |
| S3 | **Access JWT in the SSE query string.** | `routes/jobs.py`, `api.js:246` | Tokens end up in proxy and access logs. |
| S4 | **Open registration with no off switch.** | `routes/auth.py` | Anyone who can reach the instance can use its bandwidth and disk. |
| S5 | **The refresh token is reused for 14 days.** It rotates only in the last 24 h, so the server can't detect a stolen token being reused. There is no absolute session lifetime. | `auth_service.py:450` | A stolen cookie stays valid for up to 14 days without anyone noticing. |
| S6 | **2FA weaknesses.** TOTP secrets are stored as plaintext. A code can be replayed within its window. The 2FA endpoints have no rate limit. Turning 2FA off needs only the password. | `totp_service.py`, `routes/auth.py` | |
| S7 | **Backup codes use bcrypt.** One wrong code at login runs up to 10 bcrypt checks, about 2–3 s of CPU on the event loop. | `totp_service.consume_backup_code` | An attacker can make the server burn CPU cheaply. |
| S8 | **Client IP behind an extra reverse proxy.** nginx appends to `X-Forwarded-For`, and uvicorn trusts only `127.0.0.1`. If Traefik or Caddy sits in front (the README suggests TLS upstream), every client gets the proxy's IP. | `docker/nginx.conf` | All users share one rate-limit bucket (5 logins/min for everyone), and the audit IPs are wrong. |
| S9 | **Profile originals are served publicly with EXIF intact** (GPS location and similar). Uploaded bytes are stored as-is. | `user_image_service.py` | Privacy leak. |
| S10 | **The SSH secret key is derived from `JWT_SECRET`** with a plain SHA-256. Rotating the JWT secret silently breaks every stored SSH password. | `ssh_crypto.py` | |
| S11 | **Audit gaps.** The code records only 5 of the 12 defined actions. Admin user edits and deletes, role changes, password changes and resets, logout and every remote-machine change leave no record. | `audit_service.py` | |
| S12 | **The last admin can be demoted** (including self-demotion). | `user_service.update_user_by_admin` | Lockout, with no recovery tool except editing the DB. |
| S13 | **No CSP and no security headers on the SPA.** The FastAPI middleware covers only API responses. | `docker/nginx.conf` | |
| S14 | **Job results expose absolute server paths** (`result.filepath`) to the client. | `download_service.py` | Minor information leak. |

### 2.2 Correctness bugs

| # | Bug | Where |
|---|---|---|
| B1 | **Canceling a running job doesn't work.** yt-dlp keeps running, and when it finishes `_process` overwrites `canceled` with `finished` or `failed`. | `job_queue.py` `_process` |
| B2 | **SQLite foreign keys are not enforced.** No `PRAGMA foreign_keys=ON` is set, so `ON DELETE CASCADE` / `SET NULL` never run. Deleting a user leaves orphaned jobs, keys, sessions and files. | `core/db.py` |
| B3 | **Playlists.** Only the first entry is tracked. The other files are orphaned on disk and can't be downloaded. For remote-only playlists, only the first file is uploaded. | `download_service._run_yt_dlp` |
| B4 | **Two jobs with the same title for the same user collide.** `no_overwrites` lets the second job resolve to the first job's file, and `_unique_path` runs too late to help. | `download_service.py` |
| B5 | **Downloads are never cleaned up.** There are no per-user quotas, no retention policy and no free-space check. | — |

### 2.3 Performance

| # | Issue | Where |
|---|---|---|
| P1 | **Blocking CPU work on the event loop.** bcrypt runs on every login, password check and backup-code check. Pillow resizes run inside async handlers. The whole API stalls while they run. | `security.py`, `user_image_service.py` |
| P2 | **Every progress tick is a DB commit and an SSE emit.** The yt-dlp hook fires many times per second, and each tick schedules a coroutine (unbounded) that opens a session and commits. | `job_queue._set_progress` |
| P3 | **SQLite isn't tuned.** There's no WAL mode and no `busy_timeout`. Concurrent writes (progress plus requests) get `database is locked`. | `core/db.py` |
| P4 | **Each authenticated request runs 3–4 queries:** user, role, every profile image, and the session row. | `dependencies.get_current_user` |
| P5 | **`refresh_tokens.token_hash` has no index**, and the table is never pruned. Every refresh is a full scan of a table that only grows. | migration `0001` |
| P6 | **SFTP browse is N+1.** Each directory entry takes `stat` plus `isdir`, 2 round trips. | `browse_machine` |
| P7 | **SSE handlers poll every 2 s** per connection, and the image list re-checks the variant files on every call. | `routes/jobs.py` |
| P8 | **Heavy container.** It runs Python, nginx, supervisord and a yt-dlp that is pinned in `requirements.txt`. Updating yt-dlp, which sites break often, needs a full rebuild of the Python layer. | `Dockerfile` |

---

## 3. Target architecture (Go)

### 3.1 Principles

1. **One static binary.** It serves the API and the embedded SPA, and it is also the admin CLI. There is no nginx and no supervisord.
2. **Use the standard library first.** `net/http` (method+path `ServeMux`), `log/slog`, `crypto/*`, `os.Root` for path confinement, and `http.CrossOriginProtection` for CSRF.
3. **Never block the request path.** CPU-heavy work (hashing, image resizing) runs with bounded concurrency. Downloads run in a separate process that can be killed.
4. **Secure defaults for a home server.** The app is built for a LAN, not the public internet. It still assumes other devices on that network aren't trusted. Only the first user can sign up without an admin, SSRF protection is on, and only admins can write to the host filesystem.
5. **The SQLite DB is the source of truth for jobs.** Memory holds only transient progress.
6. **Lightweight.** One process, SQLite, no external services. Postgres, Redis and similar are out of scope.

### 3.2 Library choices

| Concern | Choice | Why |
|---|---|---|
| HTTP | `net/http` stdlib (Go ≥1.25) | Method and path patterns, `CrossOriginProtection`. No framework needed. |
| DB driver | `mattn/go-sqlite3`, linked against the system SQLite (`libsqlite3` tag) | Was `modernc.org/sqlite` (pure Go). Replaced by decision on 2026-12-13 (`docs/backend-slimming-plan.md`): it was 80% of the cold build and a quarter of the binary. The image links SQLite statically, so the binary still needs no shared library. |
| Queries | Hand-written `database/sql` in `internal/store` | Plain SQL, no ORM and no code generator. The app needs a few dozen queries, so a generator costs more than it saves. Each query helper takes a `Querier`, so it runs inside or outside a transaction. |
| Migrations | Embedded SQL files, applied by `internal/store/migrate.go` | Runs from the binary (`vortexdl migrate`). Was `pressly/goose` until 2026-12-13; the history stays in goose's `goose_db_version` table and format. |
| Passwords | `golang.org/x/crypto/argon2` (argon2id) + legacy bcrypt verifier | Existing users can still log in (see §6). |
| Release signature check | `internal/pgp` (on `crypto/rsa`) | Checks the yt-dlp `SHA2-256SUMS.sig` against yt-dlp's signing key, which is embedded in the binary. Was `ProtonMail/go-crypto/openpgp` until 2026-12-13; `internal/pgp` supports only what the check needs (a v4 RSA key, a v4 binary-document signature, SHA-2). |
| Filesystem confinement | `os.Root` (stdlib) | Every read and write in a destination folder is confined to that folder, including through symlinks. |
| Images | stdlib `image/*` + `x/image/webp` (decode) + `x/image/draw` | `image.DecodeConfig` checks dimensions **before** decoding. |
| Rate limiting | Local token buckets (`auth.Limiter`), keyed, with TTL eviction | Was `x/time/rate` until 2026-12-13. |
| CLI | stdlib `flag`, one `FlagSet` per subcommand | About ten commands don't need a framework. |
| Password prompt | `golang.org/x/term` | No-echo prompt in `docker exec -it`. |

### 3.3 Package layout

```
cmd/vortexdl/            main.go: serve | migrate | user … | healthcheck | version
internal/config/         env parsing, *_FILE secret support, fail-fast validation
internal/store/          sqlite open (separate writer/reader pools), pragmas, migrations, query helpers
internal/auth/           sessions, login, middleware, throttling (phase 2)
internal/password/       argon2id + legacy bcrypt verification, policy, generation
internal/users/          account rules shared by CLI and API (create, set password/role, last-admin rule)
internal/cli/            the vortexdl command line
internal/jobs/           queue (DB-claimed), worker pool, cancellation, staging janitor
internal/jobs/events/    per-user pub/sub hub for SSE
internal/ytdlp/          subprocess runner, arg builder, progress parser
internal/ytdlp/manager/  release listing, download + signature check, install/activate/rollback, nightly scheduler
internal/egress/         SSRF-guarding forward proxy for yt-dlp
internal/library/        destination folders: config, browse, mkdir, staging + final move, free-space checks
internal/media/          avatar pipeline (validate → decode → orient → crop → re-encode)
internal/mail/           templates + sender (console fallback)
internal/audit/          typed audit events
internal/httpapi/        routes, handlers, JSON/error helpers, security headers, SPA handler
web/                     //go:embed dist (built SPA)
```

### 3.4 Authentication redesign

**Decided: cookie sessions replace JWT + refresh.** The current app checks the session row in the DB on every request anyway (`sid` lookup). So the JWT gives no statelessness benefit, and it is what causes the refresh dance, the token in the SSE URL, and the CSRF token plumbing.

**Browser clients: opaque session cookie**
- 32 random bytes. The DB stores `SHA-256(token)`, indexed.
- Cookie: `HttpOnly; SameSite=Lax; Path=/`.
- Home servers are often reached over plain HTTP (`http://192.168.1.10:8080`), and browsers don't send a `Secure` cookie over plain HTTP. So the default is `COOKIE_SECURE=auto`:
  - When the request came over TLS, or a trusted proxy sent `X-Forwarded-Proto: https`, the cookie is `__Host-vdl_session` with `Secure`, and HSTS is sent.
  - Otherwise the cookie is `vdl_session` without `Secure`.
  - `true` and `false` force one behaviour.
- Idle timeout 7 days (sliding) and absolute lifetime 30 days, both configurable. `last_seen_at` is written at most once every 5 minutes, so reads don't cause writes.
- A new token is issued on login and on password change. Every session is revoked on password reset, role change and admin action.
- **CSRF:** `http.CrossOriginProtection` (based on `Sec-Fetch-Site`/`Origin`) wraps the mux, together with `SameSite=Lax`. The `csrf_token` cookie and header go away.
- **SSE:** a same-origin `EventSource` sends the cookie automatically. No token in the URL (fixes S3).

**No API keys (decided).** The session cookie is the **only** credential. No endpoint accepts `Authorization` or `X-API-Key` headers, so there is a single authentication path to secure and test. Scripted use goes through the CLI on the server instead (§4). If automation is ever needed, scoped keys can come back as a separate feature.

**No 2FA (decided).** Login is one step: `POST /auth/login {username, password}` sets the session cookie. For a home server on a LAN, a strong password, throttling and the session controls are enough. Accounts that had 2FA in the Python app log in with their password alone after cutover.

**No email (decided 2026-12-12).** VortexDL sends no email at all: no verification, no reset links, no SMTP settings. Users sign up with a username and password. The admin has access to the Docker container, so a forgotten password is reset by an admin, in Settings or with `vortexdl user set-password`. The `mail` package, the four verify/reset endpoints, `PUBLIC_URL` and every email field in the API, the UI and the CLI were removed. The Python-era columns (`users.email`, `is_verified` and the token columns) stay in the database, unread, so a rollback to the Python version still works. Old email settings are ignored with a warning.

**Throttling**
- Per-IP token bucket on the unauthenticated endpoints.
- **Per-account** failure counter with exponential back-off (1 s, 2 s, … capped at 15 min). There is no hard lockout, so an attacker can't lock the admin out.
- Client IP comes from `TRUSTED_PROXIES` (a CIDR list). `X-Forwarded-For` is read right to left and trusted hops are skipped (fixes S8).

**Password policy:** following NIST 800-63B, a minimum of 12 characters, a maximum of 128, and a check against an embedded list of the 100k most common passwords. Character-class rules are dropped. Hashing is argon2id (m=64 MiB, t=3, p=2, tuned to about 100 ms) behind a semaphore of `GOMAXPROCS` slots, so a burst of logins can't exhaust memory.

**Registration (decided): the first account is created on a setup page and becomes the admin, after that only admins add people.** It works like Jellyfin's setup wizard. VortexDL is for a handful of people, so there is no self-registration and no setting for it: `REGISTRATION_MODE` (with `open` and `disabled`) was removed on 2026-12-12 and is ignored with a warning.
- `GET /auth/setup` returns `{needs_setup: true}` while there are no users. The frontend then shows a "Create admin account" page instead of the login page.
- `POST /auth/register` while there are no users creates an **admin** and logs that user in. The "no users exist" check and the insert are one `BEGIN IMMEDIATE` transaction, so two people opening the setup page at the same time can't both become admin.
- Once a user exists, `register` returns `403 registration_closed`. Admins add accounts from Settings with `POST /admin/users` (an endpoint the current app is missing), or with `vortexdl user create`.
- **Setup window:** until the first account exists, anyone on the LAN who opens the page can become admin. If the instance can be reached before you finish setup, seed the admin with `INITIAL_ADMIN_*` or the CLI instead. The setup page then never appears.
- There is no email (see "No email" above). Admins reset passwords from Settings or with `vortexdl user set-password`.

### 3.5 Jobs and downloads

**Queue:** the `jobs` table is the queue. There is no in-memory queue that state can drift away from.
- Claiming a job is an atomic `UPDATE jobs SET status='running', started_at=?, worker=? WHERE id=(SELECT id FROM jobs WHERE status='queued' ORDER BY id LIMIT 1) RETURNING *`.
- Workers sleep on a channel that `enqueue` signals, with a 30 s fallback poll.
- On startup, `running` jobs go back to `queued`, as now.
- Every job runs under a `context.Context`. **Cancel** calls that context's `cancel()`, which kills the yt-dlp **process group** (yt-dlp plus ffmpeg). The final write is `UPDATE … WHERE id=? AND status='running'`, so a canceled job stays canceled (fixes B1).

**yt-dlp as a subprocess**, not a library:
- The binary is the active version from the yt-dlp version manager (§3.10), resolved when each job starts. `YTDLP_PATH` overrides it. yt-dlp updates are independent of app releases (fixes P8).
- Arguments are built **only** from enumerated options. Users can't pass arbitrary flags. The URL goes after `--`.
- Hardening flags: `--ignore-config --no-plugin-dirs --no-exec`, `--paths home:/temp:<per-job staging dir>`, `--max-filesize`, `--playlist-items 1:N` (playlist cap), `--socket-timeout`, `--downloader native` (keeps HLS/DASH fetches inside yt-dlp's HTTP stack so they go through the proxy), `--proxy http://<per-job credential>@127.0.0.1:<egress>`, `--cache-dir` on the data volume.
- **As built (phase 3):**
  - Progress comes from `--newline --progress --progress-template` as space-separated fields on stdout (`NA` for missing values), plus a `postprocess:` template and yt-dlp's `[Merger]`-style lines for the postprocessing stage.
  - Metadata comes from `--print-to-file after_move:%(.{id,title,…})j <staging>.jsonl`. `--print` itself is not used, because it implies `--quiet`, which would hide the progress and the max-filesize message.
  - The job's files are found by scanning the staging folder after a successful exit (temporary `.part`/`.ytdl` files excluded), so every playlist entry is tracked even if a metadata line is missing.
  - yt-dlp runs with a minimal environment (none of the server's variables, so no secrets), in its own process group (a cancel kills ffmpeg too), with `Pdeathsig` (it dies with the server) and at niceness 10. `RLIMIT_AS` is not set.
  - The binary comes from the version manager (§3.10). With `YTDLP_PATH` set, that binary is used as it is; `yt-dlp` on `PATH` is no longer looked up.
  - **Checked against yt-dlp 2026.12.06 in the image (2026-12-12):** `--no-plugin-dirs` is accepted, and the `%(.{…})j` print fills in title, uploader, duration and source URL. A playlist run then confirmed the progress template fields (stage, percent, item n/m, bytes, speed) and the `%(playlist_index&{:03d} - |)s` output template. **Still to check:** that the max-filesize message still appears on stdout.
  - **Playlists with unavailable entries:** yt-dlp skips an entry it can't download (private, deleted, blocked in the region) and goes on, but exits 1 at the end. A playlist job first failed as a whole and threw away the entries that had finished. Now it finishes with those entries: the ones with an `after_move` metadata line whose file is in the staging folder. The leftovers of the failed entries are deleted, and the job's `warnings` list gets one `entry_skipped` per `ERROR:` line (the first 20, then one that counts the rest). A playlist entry over `--max-filesize` adds a `file_too_large` warning. A single video, a run the egress proxy blocked, and a playlist where no entry finished still fail. The warnings are stored in the `result` JSON, so no migration is needed.
  - **Job palette:** every run also gets `--write-thumbnail`, `--output "thumbnail:<staging>.thumb/%(autonumber)s.%(ext)s"`, `--output "pl_thumbnail:"` and `--print-to-file before_dl:%(thumbnails.:.filepath)j`. yt-dlp writes each entry's thumbnail into the staging folder before the download and moves it to the `.thumb` folder after post-processing. At the first progress line the worker reads the first entry's thumbnail, takes up to 4 colours from it (`media.Palette`, JPEG/PNG/WebP up to 4 MB), stores them in `jobs.palette` and sends a `job_update`. Thumbnails that stay in the staging folder (an entry over the size limit, or one that failed) are deleted before the files are scanned. The `.thumb` folder is deleted when the run ends. Because `--write-thumbnail` is given, `--embed-thumbnail` keeps the thumbnail after it embeds it. A thumbnail problem never fails the job. The thumbnail request goes through the egress proxy like every other request. **Still to check:** one run against a real yt-dlp.
- yt-dlp writes into a **per-job staging directory**. Two jobs can't collide (fixes B4), and every file is tracked, including playlist entries (fixes B3). When the job finishes, the files go to one of two targets:
  - **Device** (every user): the files stay in the user's private download area until the browser fetches them. See "Device downloads" below.
  - **Host folder** (admins only): the files move into the destination the admin chose (§3.6).
- Process niceness and an optional `RLIMIT_AS` keep a heavy ffmpeg merge from starving the API.

**SSRF guard (`internal/egress`):** an in-process HTTP CONNECT proxy on loopback that only yt-dlp uses, with a per-run random credential. Its `net.Dialer.Control` checks the **resolved IP at dial time**, so DNS rebinding can't get past it. It rejects loopback, RFC1918, link-local (including `169.254.169.254`), CGNAT `100.64/10`, ULA `fc00::/7`, multicast and unspecified addresses, and IPv4-mapped forms of all of these. Redirects are covered because every hop dials through the proxy. `ALLOW_PRIVATE_DOWNLOAD_TARGETS=false` by default (fixes S1).
- Defence in depth: the compose example can also put the container on a network without LAN routes.

**Progress, cheap path:** progress lives in memory as `map[jobID]progress` plus the events hub. It is published at most every 500 ms and only when the value changes by ≥1%. The DB is written **only on state transitions** (fixes P2 and P3). `GET /jobs` merges the in-memory progress into running rows.

**SSE:** an events hub with one buffered channel per subscriber. Each event is encoded once per user. If a subscriber's buffer fills, the hub drops that subscriber and the client reconnects with `Last-Event-ID`. A 20 s heartbeat comes from a `time.Ticker` (no polling). `http.ResponseController` handles flushes.

**Device downloads (the only target for regular users).** The server can't write to a phone or laptop directly, so the file waits on the server until the browser fetches it:
- Files are kept in `DEVICE_DOWNLOAD_DIR/<user>/<job>/` (default `/app/data/device-downloads`). This is a private area, separate from the host folders, and only that user can read it.
- The existing auto-download option fetches the file as soon as the job finishes. Otherwise the user clicks the download button in the job list.
- `GET /jobs/{id}/files` lists a job's files and `GET /jobs/{id}/files/{n}` serves one. A playlist can also be fetched as a single zip, streamed on the fly with `GET /jobs/{id}/archive`, so the user doesn't have to click each file.
  - The handler opens files through `os.Root`, so a request can't reach anything outside the user's folder, even through a symlink.
  - `http.ServeContent` gives Range and resume support, and `mime.FormatMediaType` builds the RFC 6266/5987 `Content-Disposition`.
- **These files are temporary.** They are deleted `DEVICE_DOWNLOAD_RETENTION` after the job finishes (default `24h`; `0` keeps them until the user deletes the job), and immediately when the user deletes the job. The job list shows when each file expires.
- While a device job runs, its staging folder is `DEVICE_DOWNLOAD_DIR/.staging/<job>/`, on the same filesystem, so the finished folder moves into `<user>/<job>/` with one `rename`.
- `DEVICE_DOWNLOAD_QUOTA` (default 20 GiB per user, `0` = no limit) caps how much one user can leave waiting. A new job is refused while the user is over the limit.
- Admins can also pick "device", or fetch a copy of a file they saved to a host folder. That copy is served from the destination through `os.Root`.
- Job results store relative paths only, never absolute server paths (fixes S14).

**Disk management (fixes B5):**
- **Host folders are your library. Nothing in them is ever deleted automatically**, and deleting a user doesn't touch them.
- **Device downloads** expire as described above. Deleting a user deletes their device downloads.
- Before a job starts, a `statfs` check on the target makes sure free space ≥ `MIN_FREE_BYTES`. If not, the job fails with a clear message.
- On startup, and every hour, the janitor deletes expired device downloads and staging directories left behind by crashed or canceled jobs. It also removes `<user>/<job>/` folders whose job or user no longer exists. It only touches folders with numeric names, so anything else in `DEVICE_DOWNLOAD_DIR` is left alone.

**Settings (phase 3):** `DEVICE_DOWNLOAD_DIR` (default: `device-downloads` next to the database), `DEVICE_DOWNLOAD_RETENTION` (`24h`), `DEVICE_DOWNLOAD_QUOTA` (`20GiB`), `MIN_FREE_BYTES` (`1GiB`), `DOWNLOAD_MAX_FILE_SIZE` (`10GiB`; the Python name `DOWNLOAD_MAX_FILE_SIZE_BYTES` still works), `JOB_WORKER_CONCURRENCY` (`2`, at most 16), `PLAYLIST_MAX_ITEMS` (`100`), `ALLOW_PRIVATE_DOWNLOAD_TARGETS` (`false`), `RATE_LIMIT_DOWNLOAD` (`20/minute` per user), `YTDLP_PATH`, `FFMPEG_PATH`, `YTDLP_CACHE_DIR`, `FILENAME_MODE` (`default` or `windows`). Sizes accept plain bytes or units (`500MB`, `20GiB`). The old `DOWNLOAD_DIR` is ignored with a warning: files from the Python version stay where they are (§6).

### 3.6 Host destination folders (admins only; replaces remote machines)

**Access (decided): only admins can write to the host filesystem.**
- Every `/destinations` endpoint requires the admin role.
- A job with `destination` other than `device` is accepted only when the submitter is an admin at that moment.
- The worker checks the role again before it moves the files. If the user lost the admin role while the job was queued, the job fails instead of writing to the library.
- For regular users the API never reveals the destination names or paths, and the UI hides the destination picker.

Files go straight into folders on the host that runs the container. You mount one or more host folders, and for each download the admin picks one of them plus an optional subfolder. The SSH pool, the SFTP code, the remote-machine tables and the encrypted SSH credentials all go away.

**Configuration.** Each destination is a folder mounted into the container. The env var gives each one a name:

```yaml
# compose.yml
environment:
  DESTINATIONS: "Videos=/media/videos,Music=/media/music"   # default: "Downloads=/downloads"
volumes:
  - /srv/media/videos:/media/videos
  - /srv/media/music:/media/music
```

The destinations live in config, not in the DB. A folder only exists inside the container if it's mounted, so the compose file is the one place to define it. On startup the app checks that each root exists and is writable, and it refuses to start if one isn't.

**Choosing a folder.**
- `GET /destinations` lists the names.
- `GET /destinations/{name}/browse?path=` lists subfolders, through `os.Root` with one `ReadDir`, capped at `BROWSE_MAX_ENTRIES`.
- `POST /destinations/{name}/folders {path}` creates a subfolder. This is optional, and admins can turn it off with `ALLOW_CREATE_FOLDERS`.
- A job carries `destination` (`device` or a destination name) and `subfolder`. The server validates the subfolder when the job is submitted and again when the files move. The UI remembers each admin's last choice.
- Subfolder names are checked: no `..`, no absolute paths, no control characters, at most 255 bytes per name. `os.Root` is still the real boundary, because it also stops symlink escapes. A fuzz test covers the path function.

**Writing files safely.**
1. The staging directory is `<destination>/.vortexdl-staging/<job>/`. It's on the same filesystem as the destination, so the final move is an atomic `rename`: a half-written file never shows up in your library, and a media server such as Jellyfin or Plex never scans a partial file.
2. When yt-dlp finishes, each file moves to `<destination>/<subfolder>/<name>`. If a file with that name already exists, the new one becomes `name (1).ext`. **Existing files are never overwritten.**
3. The output template is `%(title)s.%(ext)s`. Playlists get their own subfolder, `%(playlist_title)s/%(playlist_index)03d - %(title)s.%(ext)s`. `FILENAME_MODE=windows` adds `--windows-filenames` for folders shared over SMB.
4. Cancel or failure deletes the job's staging directory and leaves the destination untouched.

**As built (phase 4):**
- **Default destination:** without `DESTINATIONS`, `Downloads=/downloads` is used only if `/downloads` exists; otherwise there are no host destinations and admins download to their device. Destinations listed in `DESTINATIONS` must all exist and be writable, or the server refuses to start. Names are unique ignoring case, and two destinations may not overlap.
- **Subfolders:** besides the rules above, segments may not start with a dot (so nothing can be written into `.vortexdl-staging`), and backslashes are refused. With `FILENAME_MODE=windows`, the characters Windows forbids and trailing dots and spaces are refused too. At submit time the existing part of the path must be folders inside the destination, so a path through a symlink leading outside fails right away with `422`, not after the download.
- **Symlinks:** `os.Root` follows a relative symlink that stays inside the destination, and **never follows an absolute symlink**, even one that points inside. A library that uses absolute symlinks for folders must switch them to relative ones to browse or download into them.
- **No overwrite:** each file is moved with a hard link plus a removal of the staging copy, which fails atomically if the name is taken. On filesystems without hard links (some network shares) it falls back to a check followed by a rename; only another program writing the same name at the same instant could race it. If one file of a playlist can't be moved, the ones already moved go back to staging, so the library is left as it was.
- **Cancel vs. move:** a job's `stage` is stored as `moving` (migration `00004`) while its files move. The database refuses a cancel from then on (`409 job_finishing`), and a job canceled just before can't start moving. A shutdown during the move lets it finish and records the job as finished, so it isn't downloaded twice.
- **Audit:** `job.completed_to_destination` (destination, subfolder, relative paths) is written in the same transaction that marks the job finished. `destination.folder_created` is written after the folder exists; if that write fails, it is logged, because the folder can't be un-created.
- **Fetching a copy:** the file of a host job is served only to a current admin; the owner of the job gets `403` after losing the role.
- `UMASK` (default `002`) is applied when the server starts.

**File ownership.** Files are created by the container's user, so they need the same owner as the rest of your library on the host. Run the container as your host user (`user: "1000:1000"` in compose, or the uid that owns the media folders). `UMASK` (default `002`) controls the file permissions. The image has no fixed uid that would block this.

### 3.7 Profile images

The pipeline is:
1. `http.MaxBytesReader` caps the upload size.
2. Sniff the type with `http.DetectContentType` and check it against an allowlist.
3. `image.DecodeConfig` rejects images over 16 MP or 8000 px **before** a full decode.
4. Decode, then apply EXIF orientation. The frontend crops the oriented image, so the server must orient it first.
5. Crop.
6. Re-encode every size and a normalised "master" as JPEG/PNG. Re-encoding **removes all metadata** (fixes S9).
7. The original upload is never stored or served.

Further rules:
- Resizing runs behind a small semaphore (fixes P1).
- Images are served from a dedicated handler with `X-Content-Type-Options: nosniff` and `Cache-Control: private, max-age=…`. They are served only to logged-in users, not from public static files.

### 3.8 Admin, audit, everything else

- **Last-admin protection:** inside a transaction, the code refuses to demote or delete the last active admin (fixes S12).
- **Audit is typed**, `audit.Record(ctx, tx, audit.UserRoleChanged{…})`, and runs **in the same transaction** as the change, so an action can't succeed without its record. All 10 current actions that still apply are covered (the two API-key actions go away with the feature), plus folder creation, session revocation and CLI actions (actor `cli`) (fixes S11). Each finished job is also recorded with the destination and the relative paths it wrote.
- **Security headers on every response, the SPA included:**
  - a strict CSP: `default-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'`
  - HSTS when the cookies are Secure
  - `Referrer-Policy: no-referrer`
  - `Permissions-Policy`
- **SPA handler:** hashed `/assets/*` get `immutable` caching, every other path returns `index.html` with `no-cache`, and assets are pre-compressed with gzip/brotli at build time.
- **Request hygiene:** `MaxBytesReader` on every JSON body. JSON decoding uses `DisallowUnknownFields`. Server timeouts are set: `ReadHeaderTimeout`, `IdleTimeout`, and no `WriteTimeout` on SSE or file routes, which have their own per-route deadlines through `ResponseController`.
- **Structured logs** (`slog` JSON) with a request ID. Secrets and tokens never reach the logs. The reverse-DNS lookup at login is dropped, because it is slow and the attacker controls the PTR record.
- **Graceful shutdown:**
  1. Stop accepting new connections.
  2. Close the SSE hub.
  3. Cancel the workers. Their jobs return to `queued`, and their staging directories are removed.
  4. Close the DB.

**As built (phase 5):**
- **Image pipeline** (`internal/media`):
  - JPEG, PNG and WebP are detected from the bytes; GIF, SVG and animated WebP are refused (`unsupported_image`).
  - Limits: `PROFILE_IMAGE_MAX_SIZE_MB` (5), 16 MP, 8000 px on a side (checked with `DecodeConfig` before decoding), at least 32 px.
  - EXIF orientation is read from JPEG APP1, WebP `EXIF` and PNG `eXIf` with a bounds-checked parser.
  - The master is re-encoded as JPEG (quality 90), or as PNG if any pixel isn't opaque. Variants are 120/200/420 px squares, JPEG or PNG by the same rule, so a variant's type can differ from the master's.
  - One image is processed at a time: a hostile 16 MP 16-bit PNG needs about 250 MB while it is decoded and oriented, and profile photos are rare.
- **Storage** (`internal/avatars`, migration `00006`):
  - Files: `PROFILE_IMAGE_DIR/<user id>/<image id>/<variant>.<ext>`. Rows have `storage_version` 2; Python-era rows are 1 until imported. A partial unique index allows one active image per user, and a per-user lock serialises one user's image changes.
  - An upload stays inactive until it is cropped. Re-cropping replaces the variants.
  - A user keeps at most 20 images; an upload past that deletes the oldest inactive ones, listed under `pruned` in the audit details.
  - URLs carry `?v=<updated_at in ms>`, so `Cache-Control: private, max-age=86400` never shows an old crop.
  - Images are served with `nosniff` and `Content-Security-Policy: sandbox`, to signed-in users only. Anyone signed in may fetch the cropped sizes of another user's *active* image (for the user list). The master (the whole uploaded photo) and inactive images are the owner's only; everything else is 404.
  - Crash leftovers (temp files, and image folders whose row was never committed) are removed at the next start once they are an hour old.
  - Known gap: a crop renames the new variants inside its transaction, so if the commit itself fails the files show the new crop while the row keeps the old one. A SQLite commit failure is rare, and the next crop fixes it.
- **Import of Python-era photos** (§6 item 7):
  - Runs once in the background at startup. Originals are read through `os.Root(PROFILE_IMAGE_UPLOAD_DIR)` (default: the `uploads` folder next to the data folder, `/app/uploads` in the old container), re-encoded, and never modified or deleted, so a rollback still has them.
  - Python's float crops are truncated like Python did. An active image without a usable crop gets a centred one.
  - **Rows are never deleted by the import.** A missing, escaping (`..`, absolute, symlink out) or undecodable original leaves the row as it is, with a warning, and it is retried at every start. A wrongly mounted folder (Docker creates an empty one) therefore costs nobody their photo. Until then the user shows no avatar.
  - The import rewrites the type, size and crop columns but keeps `file_path` pointing at the original. The crop stays in the oriented-pixel space Python used, so the Python backend still shows the photo after a rollback. Go computes the image folder from the IDs.
  - Deleting a user doesn't touch that user's Python originals.
- **Admin users** (`internal/users/admin.go`):
  - `confirm_username` must match the current username exactly. The last-admin check runs inside the `BEGIN IMMEDIATE` transaction; concurrent mutual demotion is tested.
  - A role change, a password set and a sign-out revoke the user's sessions. The user's open event streams lose admin events at once and end with `session_revoked` without waiting for the heartbeat (`Hub.Recheck`).
  - A PATCH that changes nothing is not audited.
  - Every password change (own, admin, CLI, but not the transparent rehash at login) cancels a pending password-reset link, so whoever holds an old link can't undo it.
  - A new event stream checks its session once more right after subscribing, so a demotion that lands between the request's authentication and the subscription isn't missed.
  - **Delete:**
    1. The rules are checked read-only first, so a refused delete cancels nothing.
    2. The user's jobs are cancelled, with a bounded wait (15 s).
    3. One transaction checks the rules again and deletes the rows of every table with a user foreign key; `TestUserOwnedTablesComplete` fails if a migration adds one that isn't handled. It also deletes the `ytdlp.dismissed.<uid>` setting and keeps the audit rows (with `user_id` nulled, `username` kept).
    4. After the commit, the device files and avatar folder are removed. Host-destination files stay.

    Accepted limits:
    - The jobs cancelled in step 2 stay cancelled if the re-check in step 3 then fails (a concurrent rename or demotion, a narrow race).
    - The target's sessions stay valid during the wait, so anything they start meanwhile is removed with the rest.
    - User and image IDs can be reused after the newest row is deleted, because the legacy tables have no `AUTOINCREMENT`. The audit filter `user_id=N` then also shows the deleted user's target rows; their `admin.user_deleted` row names the user.
- **Audit:**
  - `audit.Action` is a typed string with every constant in `audit.Actions`; `TestActionsMatchSpec` keeps that list equal to the `AuditAction` enum. `audit.Target` holds the target type and ID (user, job, destination name or yt-dlp version).
  - Details stay a map: a struct per action, as sketched above, would have added ~25 types for no checked benefit. This is a deviation.
  - New action `user.avatar_changed` (details `change`: uploaded, cropped, activated or deleted).
  - **Exit criterion as enforced:** `TestMain` in `internal/httpapi` scans `api/openapi.yaml` for every POST/PUT/PATCH/DELETE operation. After a full, passing run it fails unless each one was asserted with `expectAudit` (actor, target and details checked) or is in a short exemption list with a reason. The list is:
    - `cancelJob`, `retryJob` and `deleteJob`: the caller's own job, whose history is the record.
    - `dismissYtdlpUpdate`: a display preference.

    `createDownloadJob` counts as covered through `job.completed_to_destination`, written when a host-destination job finishes; device-only jobs are not audited.
  - Rows from the Python version already use the new names where an equivalent exists. The others (`user.2fa_*`, `user.api_key_*`) are returned unchanged, so `AuditEvent.action` is a plain string in the spec. A legacy free-text `detail` is returned as `details.legacy_detail`.
- **`GET /admin/settings`** is built by one function that copies each reported field explicitly. A test feeds it a config full of secrets and checks that none appear.

### 3.9 SQLite setup

- **Writer pool:** `MaxOpenConns=1`, `_txlock=immediate`.
- **Reader pool:** `MaxOpenConns=4`.
- Pragmas on each connection: `journal_mode=WAL`, `busy_timeout=5000`, `foreign_keys=ON` (fixes B2), `synchronous=NORMAL`.
- Indexes are added on `sessions.token_hash` and `jobs(user_id, created_at DESC)`. The janitor deletes expired sessions and challenges every hour (fixes P5).
- The auth middleware runs **one** query, sessions joined with users. Profile images load only on `/auth/me` (fixes P4).
- A small `settings` key/value table holds settings that admins change from the UI (for example the yt-dlp options in §3.10). Env vars stay for deployment-level config.

### 3.10 yt-dlp version manager

The image does **not** contain yt-dlp. The app downloads it on first run, keeps it up to date, and lets an admin pick any released version. Nobody has to install it, mount it or set a path.

**Where it comes from**
- The source is GitHub releases: `yt-dlp/yt-dlp` for the **stable** channel (default), and optionally `yt-dlp/yt-dlp-nightly-builds` for **nightly**.
- The app picks the standalone build that matches the CPU, so no Python is needed:

  | CPU | Asset |
  |---|---|
  | amd64 | `yt-dlp_linux` |
  | arm64 | `yt-dlp_linux_aarch64` |
  | armv7 | `yt-dlp_linux_armv7l` |

  `YTDLP_ASSET` overrides the choice.
- Versions are dates (`2026.11.20`, nightly adds a revision suffix). The parser accepts only `^\d{4}\.\d{2}\.\d{2}(\.\d+)?$` and compares the parts as numbers. Anything else from the API is ignored, so a strange tag can never end up in a file path.

**Verification before anything runs.** A downloaded binary runs with the app's permissions, so it is treated as untrusted until checked:
1. It is downloaded over HTTPS, from `github.com` and its asset CDN only, with a size cap (`YTDLP_MAX_BYTES`, default 200 MB).
2. Its SHA-256 must match the release's `SHA2-256SUMS` file.
3. `SHA2-256SUMS.sig` must verify against **yt-dlp's release signing key, which is embedded in the Go binary** (`internal/pgp`). Steps 2 and 3 together mean a tampered asset or a swapped checksum file is rejected.
4. `chmod 0755`, then a smoke test: `yt-dlp --version` must print the expected version within 10 s.
5. Only then is it moved into place.

**Storage and switching**
- Binaries live in `/app/data/yt-dlp/<version>/yt-dlp`, on the data volume, so they survive container re-creation. `YTDLP_DIR` can point elsewhere.
- The active version is stored in `settings`. Switching is one DB update. Each job resolves the binary path when it starts, so:
  - a running job finishes with the version it started on;
  - the next job uses the new one;
  - no restart is needed.
- The app keeps the **active and previous** versions (a one-click rollback). Older versions are deleted once no running job uses them.
- Each job records the yt-dlp version it ran with. When a site breaks, the failed job shows which version failed.
- If the data volume is mounted `noexec`, which happens on some NAS setups, the smoke test fails with `EACCES`. The setup banner then says exactly that and suggests setting `YTDLP_DIR` to a folder that allows running programs.

**First run**
- If no version is installed, the app starts normally and installs the latest stable version in the background.
- Download jobs submitted meanwhile stay `queued`. The UI shows "Setting up yt-dlp 2026.11.20 — 12 / 34 MB" to admins, and "Waiting for setup" on the queued jobs. The workers start taking jobs once a verified version is active.
- If it can't download (offline, GitHub unreachable), it retries with back-off (1 min up to 1 h). Admins see the error and a **Retry** button.
- **Offline installs:** setting `YTDLP_PATH=/path/to/yt-dlp` turns the manager off completely and uses that binary as it is.

**Nightly update check**
- The check runs every night at midnight in the container's time zone (`TZ`), with a random 0–15 min delay so installs don't all hit GitHub in the same second. `YTDLP_CHECK_TIME` changes the time.
- It also runs at startup if the last check is more than 24 h old, for a server that was off at midnight.
- It fetches the releases list once. With no token, GitHub allows 60 requests per hour per IP; `GITHUB_TOKEN` raises that.
- It stores `latest_version`, `last_checked_at` and the release list in `settings`. The release list is cached for 1 h for the version picker.

**Update notice (admins only)**
- When `latest > active`, admins see a banner: **"yt-dlp update available: 2026.10.10 → 2026.11.20"**.
- The banner also shows how many releases are in between, each with its title and release date, and links to the GitHub release notes. The notes are linked, not rendered, because they are external content.
- Buttons: **Update now**, **Show all versions**, and **Dismiss for this version** (the banner comes back when a newer one appears).
- The same notice is pushed live over SSE (`ytdlp_update_available`), so an open tab shows it without a reload.
- Regular users don't see it, because they can't act on it.

**Auto-update** (admin setting, stored in `settings`)

| Mode | Behaviour |
|---|---|
| `notify` (default) | Banner only. |
| `install` | The nightly check downloads, verifies and activates the new version straight away. Running jobs finish on the old one. Admins see "yt-dlp updated 2026.10.10 → 2026.11.20" and can roll back with one click. |
| `off` | No checks at all. |

- **Pinning:** if an admin manually picks a version that is *older* than the latest (a rollback, or a newer release broke a site), the version is **pinned**. Auto-install leaves a pinned version alone and only shows the banner. Choosing "Use latest" removes the pin.
- If an auto-installed version fails the smoke test, it is never activated. The admin gets an error banner, and the current version stays.

**Version picker**
- Settings → yt-dlp lists the releases of the chosen channel (latest 50, newest first). Each row shows the version, release date and a release-notes link, plus *installed*, *active* and *pinned* badges.
- Installing one shows live progress over SSE (`ytdlp_install` events: downloading → verifying → testing → done or failed).

**Audit and safety**
- Admins only.
- Each check, install, activate, rollback and auto-update writes an audit row, recording the from and to versions and whether a person or the scheduler did it.
- Install runs as a single background task. A second request while one is running returns `409`.

**As built (phase 4b):**
- **State** lives in the `settings` table (migration `00005`, JSON values): `ytdlp.state` (active, previous, pinned, channel, auto-update mode, latest, last check), `ytdlp.releases.<channel>` (the cached release list) and `ytdlp.dismissed.<user id>` (each admin's dismissal). The server and the `vortexdl ytdlp` commands share it, so a version activated from the CLI is used by the server's next job without a restart. Jobs resolve the binary from this state when they start.
- **Locking:** an install holds a non-blocking `flock` on `YTDLP_DIR/.lock` while it downloads and verifies, so the server and the CLI never install at the same time (`install_in_progress`). The install keeps the lock through activation, and activating an installed version takes it too (waiting up to 3 s), so a cleanup can't remove the version being activated. Activating while a download runs therefore returns `409 install_in_progress`.
- **Verification order:** `SHA2-256SUMS` and its signature are fetched and checked first, so a bad signature stops the install before the large download. The binary is downloaded into `YTDLP_DIR/.install-*`, which is only renamed to `YTDLP_DIR/<version>/` after the checksum and the `--version` smoke test pass; nothing unverified ever sits at a version path. The embedded key is pinned by its fingerprint (`AC0CBBE6848D6A873464AF4E57CF65933B5A7581`); a test verifies the real `SHA2-256SUMS.sig` of release 2026.11.23 with it.
- **Downloads** go only to `github.com`, `api.github.com` and `*.githubusercontent.com` over HTTPS (redirects included), at most 5 redirects, capped at `YTDLP_MAX_BYTES` both by the listed size and while streaming. With a custom `YTDLP_RELEASES_URL` (tests, mirrors), that host is also allowed, and plain HTTP with it.
- **Latest** is the newest release that has an asset for this CPU. armv7 has only a zipped build, so it gets `no_asset_for_arch` and needs `YTDLP_PATH`. The release list cache is used for 1 h; if GitHub can't be reached, a stale cache is used rather than nothing.
- **First run:** the scheduler installs `latest` and retries with back-off from 1 min, doubling up to 1 h. An admin's Retry (`POST /admin/ytdlp/install {version: latest}`) runs at once and wakes the scheduler. Workers don't claim jobs while no version is active; queued jobs show the stage `waiting_for_ytdlp`, and activation wakes the workers. The `off` mode stops update checks only, not the first-run install.
- **Checks:** at startup if the last successful check is more than 24 h old, then daily at `YTDLP_CHECK_TIME` (default `00:00`, local time from `TZ`) plus 0–15 min. A failed scheduled check is retried after 1 h. Changing the channel forgets the latest version and checks the new channel at once; a check that was fetching the old channel at that moment starts again with the new one. A reschedule (settings change, activation) keeps that night's planned check time. The release lookup of an install, the first-run one included, times out after 1 min. Failed checks are audited too (`ok: false`). `last_checked_at` is the last successful check.
- **Cleanup** after each activation and each scheduled check keeps only the active and previous versions, plus any version a running job uses (the standalone build reads its own file while it runs), any version newer than the active one (installed for later), and anything changed in the last 24 h. Leftover `.install-*` folders are removed.
- **Dismissing the banner** is a display preference per admin and is not audited.
- **Audit actions:** `ytdlp.checked`, `ytdlp.installed`, `ytdlp.install_failed`, `ytdlp.activated` (from, to, pinned) and `ytdlp.settings_changed`; actor `user`, `cli` or `scheduler`.
- **Settings:** `YTDLP_DIR` (default `<data dir>/yt-dlp`), `YTDLP_RELEASES_URL` (default `https://api.github.com`), `YTDLP_MAX_BYTES` (`200MiB`), `YTDLP_ASSET`, `YTDLP_CHECK_TIME` (`HH:MM`), `GITHUB_TOKEN`; all accept `*_FILE`. `GITHUB_TOKEN` is sent only to `api.github.com`, never to a custom `YTDLP_RELEASES_URL`. A mirror's release-note link is dropped unless it is an http(s) URL.
- **CLI exit codes** for `vortexdl ytdlp`: 2 for an unknown release or a version that isn't installed, 4 while another install runs, 5 when `YTDLP_PATH` turns the manager off, 64 for wrong arguments, 1 for a failed verification. `vortexdl ytdlp use latest` activates the latest checked version and removes the pin.

---

## 4. Password seeding and user-admin CLI (runs in Docker)

The same binary is the CLI. It opens the same SQLite file, and WAL mode plus `busy_timeout` make it safe to run **while the server is running**. Changes apply at once, because the server reads session state from the DB on every request.

```
vortexdl user create        --username NAME [--role admin|user]
                            [--password-stdin | --generate]      # default: interactive prompt
vortexdl user set-password  --username NAME [--password-stdin | --generate]
                            [--keep-sessions]                     # default: revoke all sessions
vortexdl user set-role      --username NAME --role admin|user
vortexdl user revoke-sessions --username NAME
vortexdl user list          [--json]
vortexdl ytdlp status       [--json]                              # active / installed / latest / auto-update mode
vortexdl ytdlp list         [--channel stable|nightly] [--json]
vortexdl ytdlp install      [VERSION|latest] [--activate] [--channel stable|nightly]
vortexdl ytdlp use          VERSION|latest                        # activate an installed version (pins it if older than latest)
vortexdl ytdlp check                                              # run the update check now
vortexdl migrate            [--status]
vortexdl healthcheck                                              # used by Docker HEALTHCHECK (no curl in image)
```

The password is **never a flag value**, because flag values show up in `ps` and shell history. There are three ways to pass it:

```sh
# Interactive (no echo):
docker exec -it vortex-dl vortexdl user set-password --username admin

# Scripted:
printf '%s' "$NEW_PW" | docker exec -i vortex-dl vortexdl user set-password --username admin --password-stdin

# Generate a strong one, printed once to stdout:
docker compose exec vortex-dl vortexdl user create --username admin --role admin --generate
```

Details:
- `create` is **idempotent when used with `--if-not-exists`**, so a compose `post_start` hook or an init script can run it on every start.
- First-run seeding without exec, for compatibility with the current env vars: `INITIAL_ADMIN_USERNAME` and `INITIAL_ADMIN_PASSWORD_FILE`. The `_FILE` form works with Docker/compose secrets. A plain `INITIAL_ADMIN_PASSWORD` still works, but it logs a deprecation warning.
- The CLI runs the same password-policy check as the API. `--force` bypasses it, with an audit entry.
- Every CLI action writes an audit row with actor `cli`.
- `set-role` follows the last-admin rule, and `--force` overrides it for recovery.
- Exit codes:

  | Code | Meaning |
  |---|---|
  | 0 | OK |
  | 1 | Any other error |
  | 2 | User not found, or a yt-dlp release or installed version not found |
  | 3 | Password breaks the policy |
  | 4 | Database locked by another process past the 5 s timeout, or another yt-dlp install running |
  | 5 | Refused by a safety rule (last admin), or a `ytdlp` command while `YTDLP_PATH` turns the manager off |
  | 64 | Wrong arguments |
- **The user commands refuse an unmigrated database.** They tell you to run `vortexdl migrate`. In Docker this never comes up, because `serve` migrates on start.
- `--generate` prints **only** the password on stdout; messages go to stderr. So `PW=$(docker exec … --generate)` captures just the password.
- The interactive prompt checks the policy after the first entry, so a rejected password doesn't have to be typed twice.

---

## 5. API surface (new)

The paths stay close to the current ones, so the frontend changes stay small. The changes are listed below.

| Current | New | Change |
|---|---|---|
| — | `GET /auth/setup` → `{needs_setup}` | first-user setup page |
| `POST /auth/register` (always open) | same; works only while no user exists | first user becomes admin |
| — | `POST /admin/users` | admins add accounts |
| `POST /auth/login` returns a JWT and sets the refresh/csrf cookies | `POST /auth/login` sets the session cookie | no JWT |
| `/auth/2fa/*` | **removed** | no 2FA |
| `POST /auth/refresh` | **removed** | cookie session |
| `POST /auth/logout` | same | |
| `GET /jobs/stream?token=` | `GET /events` (cookie) | no token in URL; also carries the yt-dlp admin events |
| `POST /jobs/downloads` with `destination_type`, `remote_machine_id`, `remote_subfolder` | `POST /jobs/downloads` with `destination` (`device` or, for admins, a destination name) and `subfolder` | |
| `GET /jobs/{id}/download` | `GET /jobs/{id}/files/{n}`, `GET /jobs/{id}/archive` (the file list is part of `Job`) | multi-file, Range, zip |
| — | `DELETE /jobs/{id}` | removes the job and its device files |
| `/api-keys/*`, `X-API-Key` header on `/jobs/downloads` and `/auth/me` | **removed** | session cookie only |
| `/admin/remote-machines/*`, `/remote-machines/*` | **removed** | |
| — | `GET /destinations`, `GET /destinations/{name}/browse`, `POST /destinations/{name}/folders` | folder picker, **admin only** |
| `X-CSRF-Token` header | **removed** | `CrossOriginProtection` |
| — | `GET /admin/settings` (read-only effective config) | ops visibility |
| — | `GET /admin/ytdlp`: active, installed, latest, `update_available`, `last_checked_at`, mode, pinned | update banner + settings |
| — | `GET /admin/ytdlp/releases?channel=` | version picker |
| — | `POST /admin/ytdlp/install {version, activate}`, `POST /admin/ytdlp/activate {version}`, `POST /admin/ytdlp/check` | install, switch, roll back |
| — | `PUT /admin/ytdlp/settings {auto_update, channel}`, `POST /admin/ytdlp/dismiss {version}` | auto-update + notice |
| — | SSE events `ytdlp_install`, `ytdlp_update_available`, `ytdlp_updated` (sent to admins only) | live banner and progress |

Errors use one shape: `{"error": {"code": "invalid_credentials", "message": "..."}}`. The `detail` field disappears, which affects `api.js`.

**The contract is [`api/openapi.yaml`](../api/openapi.yaml)** (phase 0, done). The redesigned frontend can generate a typed client from it. Writing it settled these details beyond the table above:

- **Request shape:**
  - Download options are nested under `options`.
  - `embed_metadata` and `embed_music_metadata` are merged, because they ran the same step.
  - `write_thumbnail` is renamed `embed_thumbnail`.
  - All `*_confirm` password fields are dropped. Comparing the two inputs is the frontend's job.
- **Account:**
  - Changing the password moves to its own `POST /auth/me/password`.
  - `PATCH /auth/me` changes the username and needs `current_password`.
- **Admin confirmations:** `confirm_username` replaces the Python version's `confirm_email`. For `DELETE` it's a query parameter, because some proxies drop `DELETE` bodies.
- **New admin endpoints:** set or generate a user's password, and revoke a user's sessions. `GET /admin/roles` is gone, because the roles are a fixed enum.
- **Avatars:**
  - Crop coordinates are in pixels of the re-encoded master.
  - Images are served from `/media/avatars/{id}/{variant}` to signed-in users only.
  - Avatars can now be deleted.
- **SSE:** no replay. The first event on each connection is `ready`, and the client reloads its state when it gets it. `Last-Event-ID` is ignored.
- **Session list:** `DELETE /auth/sessions` signs out everywhere *except* the current session. `/auth/logout` ends the current one.

---

## 6. Migrating existing installs

1. **Schema:** the first goose migration, `00001_baseline.sql`, matches alembic `0014`. If it finds an `alembic_version` table at `0014_add_jobs_user_status_index` (alembic stores the revision id), it marks the baseline as applied and runs only the new migrations. A fresh install runs everything.
2. **Passwords:** a legacy verifier checks `bcrypt(base64(sha256(pw)))` hashes. After a successful login, the hash is upgraded to argon2id. Users notice nothing.
3. **Sessions:** all existing refresh tokens are dropped, so everyone logs in once.
4. **2FA:** the legacy TOTP columns are ignored, and a later release drops them. Users who had 2FA log in with their password alone.
5. **Remote machines and API keys:** the `remote_machines`, `user_remote_machines` and `api_keys` tables are no longer used, and a later release drops them. Existing API keys stop working at cutover. Old jobs that were delivered remotely stay in the history as read-only entries.
6. **Old download files:** files under the old `downloads/<user_id>/` volume are left where they are. If you want them in the library, `vortexdl migrate legacy-downloads --to Videos [--dry-run]` moves them into a destination, with the same no-overwrite rule as new downloads.
7. **Uploads:** existing profile originals are re-encoded to strip metadata. Variants are regenerated.

**Rollback:** back up `/app/data` before the first Go start. The Go migrations add tables and columns but don't drop the Python-era ones until a later release. The Python backend can run on a migrated database, but it can't verify the argon2id hashes the Go side writes, so users whose password changed after cutover would need a reset.

---

## 7. Container

```dockerfile
FROM node:22-alpine AS web        # npm ci && npm run build → /web/dist
FROM golang:1.2x AS build         # COPY --from=web dist → web/dist ; CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=$(cat VERSION)"
FROM alpine:3 AS ffmpeg           # minimal static ffmpeg + ffprobe (see "Minimal ffmpeg" below); pinned FFMPEG_VERSION, source sha256-verified
FROM gcr.io/distroless/static-debian12:nonroot   # + the glibc files and libz the yt-dlp standalone build loads; no shell, no package manager (was distroless cc until 2026-12-13)
COPY --from=build  /out/vortexdl        /usr/local/bin/vortexdl
COPY --from=ffmpeg /out/ffmpeg /out/ffprobe /usr/local/bin/
COPY --from=ffmpeg /out/FFMPEG-LICENSE /out/ffmpeg-configure.txt /usr/share/licenses/ffmpeg/
USER 10001                        # default only; override with compose `user:` to match the media folders' owner
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/vortexdl"]
CMD ["serve"]
HEALTHCHECK CMD ["/usr/local/bin/vortexdl","healthcheck"]
```

The runtime image contains only the Go binary, a static ffmpeg/ffprobe pair, CA certificates and glibc. yt-dlp isn't bundled; it is installed at runtime (§3.10). There's no Python, nginx, curl or package manager. A static busybox was added on 2026-12-13 for a debugging shell (`docker exec -it … sh`); the admin CLI doesn't need it, because `docker exec … vortexdl user set-password` runs the binary directly.

### Minimal ffmpeg

yt-dlp needs ffmpeg (and ffprobe) for:
- merging separate video and audio streams, which is how sites serve anything above about 720p;
- audio-only conversion (mp3, aac, flac, opus, wav);
- mp4/mkv/webm containers;
- embedding subtitles, metadata and thumbnails;
- repairing HLS downloads.

A stock build carries hundreds of codecs and, through Debian packages, X11/SDL/audio-server dependencies that this app never uses. The image therefore builds its own:

| Option | Rough size (ffmpeg + ffprobe) | |
|---|---|---|
| **Custom minimal static build** | about 10–20 MB | **chosen** |
| Prebuilt full static build (johnvansickle, yt-dlp `FFmpeg-Builds`) | about 80–150 MB | fallback if the custom build gets in the way |
| Debian `apt install ffmpeg` | a few hundred MB with dependencies | rejected |

These sizes are estimates; measure the real ones in phase 6 and record them in §9.

Why the minimal build fits:
1. **The app never encodes video.** Every video option only copies the streams into a new container. The only encoding is audio, subtitles and thumbnails, so x264, x265, libvpx and the hardware encoders (most of ffmpeg's size) are left out.
2. **Networking is compiled out.** yt-dlp does all fetching itself through the SSRF-guarded proxy (§3.5, `--downloader native`). With `--disable-network`, ffmpeg physically can't reach the network, so it can't become a way around the SSRF guard.
3. **It's fully static** (musl, built in an Alpine stage), so it runs on any base image.

Configure flags. This list is a starting point; the test matrix below is what proves it complete:
```
--disable-everything --disable-autodetect --disable-network --disable-doc --disable-debug
--enable-small --enable-static --disable-shared --extra-ldflags=-static
--enable-ffmpeg --enable-ffprobe --disable-ffplay
--enable-libmp3lame --enable-libopus
--enable-protocol=file,pipe
--enable-demuxer=mov,matroska,mp3,aac,ogg,flac,wav,mpegts,image2,webp_pipe,jpeg_pipe,png_pipe,webvtt,srt,ass
--enable-muxer=mp4,ipod,mov,matroska,webm,mp3,adts,ogg,opus,flac,wav,image2,webvtt,srt,ass
--enable-decoder=aac,mp3,opus,vorbis,flac,pcm_s16le,webp,mjpeg,png,webvtt,srt,ass,mov_text
--enable-encoder=libmp3lame,aac,flac,libopus,pcm_s16le,mjpeg,png,mov_text,webvtt,srt,ass
--enable-parser=aac,h264,hevc,vp9,av1,opus,vorbis,mpegaudio,flac,mjpeg,png,webp
--enable-bsf=aac_adtstoasc,h264_mp4toannexb,hevc_mp4toannexb,vp9_superframe,extract_extradata
--enable-filter=aresample,aformat,anull,null,scale,format,copy
```
- `mpegts` and `aac_adtstoasc` repair HLS downloads into a proper mp4.
- `webp`, `scale`, `mjpeg` and `png` convert WebP thumbnails into a format that mp3 and mp4 can embed.

**Feature test matrix (CI, blocks the build).** A component missing from the build would otherwise break a download option without any error until a user hits it. So:
1. CI generates small test media with a full ffmpeg: separate H.264, VP9 and AV1 video streams, separate AAC and Opus audio streams, an HLS-style `.ts` file, WebVTT/SRT subtitles and a WebP thumbnail.
2. It runs every option the app offers through the minimal build, in the image, with the same postprocessor commands yt-dlp issues:
   - each quality and container (`mp4`, `mkv`, `webm`, `auto`);
   - each audio format;
   - embedded subtitles, metadata and chapters, and the thumbnail;
   - the HLS fixup.
3. It checks the outputs with ffprobe (streams present, codecs copied, cover art attached). Any failure fails the image build.

When the ffmpeg version changes, the matrix runs again before the new build is accepted.

**Cost.**
- Compiling ffmpeg takes a few minutes. The stage is cached and only rebuilds when `FFMPEG_VERSION` or the flags change.
- **Licensing:** with libmp3lame and libopus the build stays LGPL. The image ships ffmpeg's license and the exact configure line in `/usr/share/licenses/ffmpeg/`. The README links to the matching ffmpeg source release.

### Runtime notes

- Migrations run at the start of `serve` (`MIGRATE_ON_START=true` by default) and through `vortexdl migrate`.
- **Zombie processes:** yt-dlp can leave orphaned ffmpeg child processes. Distroless has no tini, so the compose file sets `init: true`, and Docker's built-in init cleans them up. As a safety net, the app also marks itself a child subreaper (`PR_SET_CHILD_SUBREAPER`) and collects any orphans, so a plain `docker run` without `--init` also stays clean.
- The container can run with `read_only: true`, plus the data volume, the destination mounts and a tmpfs `/tmp`.
- **Check in the phase 6 test run (`/tmp` and yt-dlp):** the yt-dlp standalone build may unpack itself into a temp folder at every start. Docker mounts a tmpfs `/tmp` as `noexec` by default, which would stop yt-dlp from running. If that's the case, the app sets `TMPDIR=/app/data/tmp` (on the data volume) for yt-dlp, or uses yt-dlp's unpacked (onedir) build if one is published for Linux. The same test confirms that the yt-dlp build runs on distroless `cc` (for example, that it doesn't need a system zlib).
- **As built (subreaper and `/tmp`, done together with phase 4b):**
  - `serve` becomes a child subreaper (`PR_SET_CHILD_SUBREAPER`; as PID 1 it reaps anyway). On `SIGCHLD`, and every 30 s, it scans `/proc` for zombie children and reaps those that `os/exec` didn't start. Every process the server starts goes through `internal/reaper`, which records its PID under the same lock the scan takes, so the reaper never takes a child that `os/exec` still has to `Wait` for.
  - Every yt-dlp process, including `--version`, gets its own `TMPDIR` (`vortexdl-ytdlp-*`), deleted when the process ends. The standalone build unpacks itself there at every start, and a canceled job's SIGKILL would otherwise leave tens of MB behind each time. These go under a per-instance folder, `$TMPDIR/vortexdl-<uid>-<hash of the data folder>` (0700, owned by the app's user; a folder or link someone else planted there is not used). The server deletes crash leftovers in it at startup; `vortexdl ytdlp` commands use the same folder but don't clean it, because a server may be running jobs next to them.
  - If the temp folder is on a `noexec` mount (`statfs` `ST_NOEXEC`, the Docker tmpfs default) or can't be written (a read-only root filesystem without a tmpfs), these folders go under `<data dir>/tmp` instead, and the log says so. If that is `noexec` too, a warning says to point `TMPDIR` at a folder that allows running programs; the smoke test then fails with `exec_not_permitted`.
  - Checked with yt-dlp 2026.12.06 (2026-12-12): with `/tmp` mounted `noexec`, the app switched to `<data dir>/tmp` and yt-dlp ran, so it unpacks into `TMPDIR`. On distroless `cc` it first failed the smoke test with exit 127: `yt-dlp_linux` needs the system `libz.so.1`, which distroless `cc` lacks. The Dockerfile now copies `libz.so.1` from Debian 12 (the `zlib` stage). yt-dlp also publishes `yt-dlp_linux.zip`, an unpacked (onedir) build that needs no temp folder; switching to it is an option if the onefile build causes trouble.
- Example compose:
  ```yaml
  services:
    vortex-dl:
      image: ghcr.io/peterkelemen2/vortex-dl:latest
      user: "1000:1000"                      # owner of /srv/media on the host
      init: true                             # reaps orphaned ffmpeg processes (distroless has no tini)
      read_only: true
      environment:
        DESTINATIONS: "Videos=/media/videos,Music=/media/music"
        INITIAL_ADMIN_USERNAME: admin
        INITIAL_ADMIN_PASSWORD_FILE: /run/secrets/admin_password
      volumes:
        - ./data:/app/data                   # SQLite, profile images, temporary device downloads
        - /srv/media/videos:/media/videos
        - /srv/media/music:/media/music
      secrets: [admin_password]
      ports: ["8080:8080"]
  secrets:
    admin_password:
      file: ./admin_password.txt
  ```
- The listening port is 8080, not 80, so the container needs no privileged-port tricks.
- CI:
  - `go test -race`, `staticcheck`, `govulncheck`, `gosec`.
  - A **weekly scheduled rebuild** picks up base-image security updates. The ffmpeg stage rebuilds only when `FFMPEG_VERSION` is bumped (Renovate or Dependabot can open that PR), and the feature test matrix must pass. yt-dlp updates itself at runtime.
  - A cosign signature and an SBOM come from `docker/build-push-action`.

**As built (phase 6):**
- **Dockerfile stages:** `web` (Vite) → `build` (Go, cross-compiled, SPA embedded from `web/dist`) → `ffmpeg` → `ffmpeg-test` → `gcr.io/distroless/cc-debian12:nonroot`.
  - The final stage copies ffmpeg/ffprobe from `ffmpeg-test`, so a failing matrix fails the image.
  - Runs as `10001:10001`; `/app/data` is 0700. `HEALTHCHECK` is `vortexdl healthcheck`.
  - `DATABASE_PATH` is deliberately not set in the image. Its default is `/app/data/app.db` anyway, and setting it would hide a Python-era `SQLALCHEMY_DATABASE_URI` pointing elsewhere.
  - `make docker` builds the image; `make ffmpeg-matrix` builds only up to the matrix.
- **ffmpeg build** (`docker/ffmpeg/build.sh`, component list in `docker/ffmpeg/components`, shared by the build and the matrix):
  - ffmpeg 9.1, LAME 3.100 and libopus 1.6.1, each SHA-256-checked and fetched over HTTPS only. Alpine ships no static lame/opus, so both are built from source.
  - Differences from the flag list above:
    - `--enable-pthreads` (ffmpeg 9.1 builds no `ffmpeg` program without threads);
    - `--enable-zlib` with `zlib-static` (the PNG codec needs it);
    - the thumbnail demuxers are named `image_webp_pipe`, `image_jpeg_pipe` and `image_png_pipe` (the names above would be silently ignored);
    - added the `ffmetadata` demuxer (chapters), the `mjpeg2jpeg` and `setts` bitstream filters (yt-dlp checks `-bsfs` for `setts`), `subrip` instead of `srt`, and the `ac3` and `vp8` parsers;
    - `movtext` instead of `mov_text` (configure's name; an unknown name is ignored without an error, so `build.sh` now checks every name against `configure --list-*` first);
    - the native `vp9` decoder: video is still only stream-copied, but the mp4 muxer needs the VP9 pixel format to write the `vpcC` box, and only the decoder finds it. Without it, VP9 into mp4 wrote an empty box and the file couldn't be opened.
  - Source downloads abort a connection that stays under 50 KB/s for 30 s and retry it (a slow mirror connection once stalled the build for minutes).
  - The licences of LAME and Opus ship next to ffmpeg's; those of musl and zlib don't yet.
- **Feature test matrix** (`docker/ffmpeg/test-matrix.sh`, 47 cases):
  - Test media is made with Alpine's full ffmpeg.
  - It runs yt-dlp's commands for every quality, container and audio format, plus subtitles, metadata, chapters, thumbnails and the HLS fixup.
  - It asserts that only the `file` and `pipe` protocols exist and that an `http://` input fails.
  - A dry run with the host's full ffmpeg 9.1 passed 46 of 47; the one failure was the no-network case, which a full build is expected to fail. The first `docker build` (2026-12-12) failed 2 of 47: subtitles into mp4 (`mov_text` misnamed) and VP9 into mp4 (no VP9 decoder). With both fixed, all 47 pass in the image build. The component check now also catches "known to FFmpeg, but no encoders", which let the misnamed codec through.
- **Compose:** `docker-compose.example.yml` (hardened: `read_only`, tmpfs `/tmp`, `cap_drop: [ALL]`, `no-new-privileges`, `init: true`, file secret for the bootstrap password). `docker-compose.local.yml` builds from the checkout. `.dockerignore` excludes `.git`, databases and `.env` files in any folder (Vite would bake a `frontend/.env.local` into the bundle).
- **Bootstrap password file:** `INITIAL_ADMIN_PASSWORD_FILE` naming a deleted file is no longer fatal. Other commands ignore it, and `serve` fails only while no admin exists. Before, deleting the file after the first start made `serve`, `healthcheck` and the CLI exit.
- **Frontend (minimal adaptation; the redesign is phase 7):**
  - `api.js`: same-origin `fetch` with the session cookie; errors as `{status, code, message, fields}`; one 401 handler. No token, refresh or CSRF header.
  - `stores/auth.js`: setup status plus `/auth/me` at start; one-step login.
  - `stores/jobs.js`: one `EventSource('/events')` per signed-in tab (in `App.vue`), with jittered back-off. Before reconnecting it checks `/auth/me`. On `session_revoked` it signs out only if `/auth/me` also fails: changing your own password rotates the cookie, so the old stream ends while the browser is still signed in.
  - Downloads use `/jobs/{id}/files/{n}` or `/archive` through an `<a download>`.
  - The destination picker lists `/destinations` (admins only) with the folder browser and "New folder". The admin user list, audit log and avatar crop use the new endpoints. A yt-dlp settings tab and an admin update banner are new.
  - Removed: the 2FA, API-key and remote-machine screens and stores, the frontend's own Dockerfile and nginx config, and `utils/env.js`.
  - CSP fixes: the favicon is a `data:` URL, there is no `blob:` preview, and the loading overlay CSS moved to `public/loading.css`.
  - Built in the image (2026-12-12). Browser check in Chrome the same day, as admin and as a regular user: setup, login and logout, device and server-folder downloads with live progress, playlists with a skipped entry, cancel (the real yt-dlp and ffmpeg are killed), delete, the folder browser, avatar crop, adding a user, the audit log, sessions, yt-dlp install and version switching against GitHub, the theme, and the regular user's limits all work. No console errors, no CSP violations.
  - **Fixed after the browser check:** the event stream stayed open when a page was left, because Chrome keeps the page in its back/forward cache. Over plain HTTP Chrome allows six connections per server, so a few reloads used them all and every request hung. `App.vue` now closes the stream on `pagehide` and reopens it on `pageshow`.
  - **Frontend issues for the redesign (phase 7)** — not fixed, small:
    - Each open tab holds one event stream, so about six open tabs reach the same connection limit. Share one stream between tabs (`BroadcastChannel`), or serve HTTP/2 behind TLS.
    - The main button in dialogs ("Save crop", "Create user") has no button style.
    - The audit log filter lacks `user.avatar_changed`.
    - In dark mode the theme switch reads "Light mode", switched on.
    - The skipped-entry warning shows yt-dlp's command-line advice (`--cookies-from-browser`).
    - Crop dialog: the image spills past its frame, and the instruction box is light in dark mode.
    - Dialogs have no `role="dialog"` / `aria-modal`.
    - The yt-dlp "Next check" time is midnight UTC, not local midnight.
    - The yt-dlp version list shows every release (about 60) without paging.
  - **Second browser check (2026-12-12),** after the email and registration changes, on a fresh install: the setup page creates the admin; after setup `/register` redirects to the login page, which has no sign-up link ("No account, or forgot your password? Ask an admin."). No email field anywhere (account, add user, edit user). Checked against the server: own username change; own password change (old password refused, other sessions signed out); add user with a generated password (shown once); rename (the user stays signed in); role change (sessions ended, the new role applies after the next login); set password (sessions ended, the new password works); sign out everywhere; delete (sessions and login refused); the last admin can't be demoted or deleted, with a clear message; retry of a failed job runs it again. The audit log recorded every action in order, and its filter has no email actions. No console errors on any settings tab.
  - **Fixed after the second check:** the setup page's tab title is "Set up" (was "Register"); the password checklist lists only the real rules (12 to 128 characters) plus a note that very common passwords are refused, instead of uppercase/number/special-character items nobody enforced (character variety still nudges the strength bar); the admin's rename, role and set-password dialogs close after saving and show the result above the user list. A generated password still keeps its dialog open, because it is shown only once.
  - **Download buttons (2026-12-12),** in Chrome, real yt-dlp, audio-only MP3s: the single file's Download button, a playlist's Download zip and per-file Download buttons, and auto-download for a single file and for a playlist (it fetches the zip) all saved the right files. The MP3s are valid, and the zip lists both entries numbered (`001 - …`, `002 - …`) and tests clean. Auto-download also works from a background tab.
- **Upgrade test:** `TestUpgradeFromPythonVolume` (`internal/app`) lays out a Python-era volume:
  - `data/app.db` at alembic `0014_add_jobs_user_status_index` with bcrypt hashes;
  - `uploads/profile_images/2/me.jpg` with its row and a float crop;
  - an old download.

  It starts `Serve` on it twice. Both legacy users log in, wrong passwords give 401, the hashes are argon2id after the first run, the photo is imported with the truncated crop and served at 120 px, and the old download is untouched. The database comes from `00001_legacy_baseline.sql`, not from the Python app itself, so the README's Docker check on a copy of the real volume was also done (below).
- **Upgrade check on a real volume (2026-12-12):** a copy of a production Python install (taken with `sqlite3 .backup`; 1 user, 71 jobs, 2 audit entries, 1 remote machine, no photos). It found one bug:
  - **Fixed:** `store.LegacyAlembicHead` was `"0014"`, but alembic writes the revision id, `0014_add_jobs_user_status_index`. The Go server refused every real Python database. The tests passed because they built their legacy database from the same constant. They now use the literal revision ids, so a wrong constant fails `TestUpgradeFromPythonVolume`.
  - After the fix, the image on the copy applied all migrations, installed yt-dlp, and the real admin signed in (bcrypt accepted, re-hashed to argon2id). `/auth/me`, the 71 jobs (69 finished, 2 failed with the generic message, no files), the users list and the old audit entries read correctly.
  - The real schema matches `00001_legacy_baseline.sql` column for column (types, NOT NULL, defaults, keys, indexes and foreign keys), apart from the `alembic_version` table.
  - That install's folders belonged to UID 1000, but the old image runs as 10001, so the old app could no longer write its database. The README now says to check the owner and set `user:` to match, not to assume 10001.
- **Real yt-dlp checks of the size limit and the SSRF guard (2026-12-12, yt-dlp 2026.12.06):**
  - Size limit (`DOWNLOAD_MAX_FILE_SIZE=1MB`): a YouTube video (size known before the download) and a direct MP4 link (size found while downloading) both fail with `file_too_large`. yt-dlp's real message matches what the runner looks for. A small video under the limit downloads.
  - SSRF guard, default settings: `127.0.0.1`, `[::1]`, `[::ffff:127.0.0.1]`, `0.0.0.0`, `10.0.0.2`, `169.254.169.254`, `192.168.1.1`, DNS names that resolve to loopback and to the LAN (`localtest.me`, `10.0.0.2.nip.io`), and a public redirect to `127.0.0.1` and to `169.254.169.254` all fail with `private_address_blocked`, and the proxy logs each blocked dial. A decimal IP (`2130706433`) fails with a 502 and no connection: the pure-Go resolver treats it as a name that doesn't resolve. A public video and a public redirect to a public file still download.
  - **Fixed:** the blocked message showed the port for IPv6 targets (`[::1]:8080`); it now uses `net.SplitHostPort`.
  - Not covered: an HLS/DASH manifest on a public host whose segments point at a private address. Every segment fetch goes through the same proxy (`--downloader native`), so the same check applies.
- **README** rewritten for the Go version: quick start, upgrade steps (what changes, backup, compose changes, a dry run on a copy, pinning the tag against auto-updaters), CLI, every setting, development and the security model.
- **CI:** `test.yml` runs `go vet`, `staticcheck` (v0.8.2), `govulncheck` (v1.11.0) and `go test -race` on every push and pull request, and the publish workflow runs it before it pushes an image. The publish workflow only passes `VERSION` now (it passed the unused `VITE_BACKEND_URL`). **Not done from the CI list above:** gosec, the weekly rebuild, cosign and the SBOM. gosec was run once by hand (2026-12-12): its 56 findings were all false positives (unchecked `Close()` on read paths, `int`→`uint` casts behind bounds checks, configured file paths, the yt-dlp binary's 0755), so it isn't in CI.

---

## 8. Phased delivery

| Phase | Scope | Exit criteria |
|---|---|---|
| **0. Contract** ✅ | `api/openapi.yaml` written. Cookie sessions decided (§10). | Contract reviewed |
| **1. Skeleton + CLI** ✅ | Config, store (pragmas, pools, goose baseline over the existing DB), `migrate`, `user *` commands, `healthcheck`, `serve` with `/health` and the SPA handler. | **The seed and reset commands work against a copy of the current production DB.** Covered by `TestLegacyDatabaseSeedAndReset` on a generated legacy-shaped DB. Still to do once: run it against a copy of the real DB (see `docs/phase1-legacy-check.md`). |
| **2. Auth** ✅ | First-user setup, `POST /admin/users`, sessions (`COOKIE_SECURE=auto`), login, throttling, trusted proxies, CrossOriginProtection, sessions UI endpoints, email verify/reset (removed again on 2026-12-12, see §3.4 "No email"), legacy password verifier. | Auth integration tests pass (`internal/httpapi/auth_test.go`, real handler stack + cookie jar). The old frontend's login change moved to phase 6, where `api.js` and `stores/auth.js` are adapted anyway. |
| **3. Jobs + device downloads** ✅ | DB queue, yt-dlp runner, egress guard, cancel, events hub, SSE, device download area, file and zip serving, retention, quota, free-space check, janitor. | Fake yt-dlp script tests. The SSRF test suite blocks every listed range. Expired files are removed. A user over quota is refused. All four are covered by tests. Still to do once: one run against a real yt-dlp (see §3.5, "As built"). The child subreaper from §7 moves to phase 6: until then, run the container with `init: true`. |
| **4. Host destinations** ✅ | Destination config and startup checks, admin-only browse and mkdir, staging and atomic move, no-overwrite naming, playlist subfolders, role re-check before the move. | Fuzz tests on subfolder paths. A symlink pointing outside the root is refused. A cancel leaves the library untouched. A regular user gets 403, and a user demoted while the job waits gets a failed job. All covered by tests, including a user demoted *while yt-dlp runs*; see §3.6, "As built". |
| **4b. yt-dlp manager** ✅ | Release listing (stable/nightly), asset selection, download + SHA-256 + signature check + smoke test, install/activate/rollback/pin, first-run setup with queued jobs held, nightly check, auto-update modes, admin banner + SSE events, `vortexdl ytdlp …` commands. | Against a fake GitHub server (`httptest`): a bad checksum, a bad signature, a binary that fails the smoke test and an oversized asset are each rejected and never activated. First run with no network keeps jobs queued and retries. A pinned version isn't auto-updated. All covered by tests in `internal/ytdlp/manager` (the size cap four ways), plus `TestJobsWaitForYtdlp`. A real release (2026.12.06) installed with the real key, and real jobs ran in the image (2026-12-12). |
| **5. Profile + admin + audit** ✅ | Image pipeline, admin endpoints, last-admin rule, typed audit. | Every mutating endpoint has an audit assertion. Enforced by the coverage check in `internal/httpapi` `TestMain`, with six documented exemptions (see §3.8, "As built"). |
| **6. Cutover** ✅ | New Dockerfile (minimal static ffmpeg stage + feature test matrix, distroless runtime, yt-dlp `/tmp` check), minimal frontend adaptation (`api.js`, `stores/auth.js`, `stores/jobs.js` SSE + file endpoints, error shape; `DestinationSelector` + `RemoteFolderBrowser` repointed at `/destinations`; `RemoteMachinesSettings`, `ApiKeysSettings` and `TwoFactorSettings` removed; login form loses the code step), README. | Upgrade test: the old volume goes in, the Go image starts, and existing users log in. Covered in process by `TestUpgradeFromPythonVolume` (see §7, "As built"), and checked on a copy of a real install (2026-12-12), which found and fixed the alembic revision id. `docker build` and the ffmpeg matrix passed (2026-12-12), which also built the frontend for the first time. A real yt-dlp ran on distroless (2026-12-12): a device mp4 (AV1 + Opus, metadata and thumbnail) and a host-folder mp3 downloaded correctly. The browser check is done (§7, "As built (phase 6)"). |
| **7. Frontend redesign** | Separate track. Generate the TS client from OpenAPI. | — |

**Test strategy:**
- `httptest` for handlers. A real SQLite temp file for each test package.
- Go fuzz tests for the path confinement, the progress-line parser and the XFF parser.
- A fake `yt-dlp` shell script, selected with `YTDLP_PATH`, prints progress JSON, writes files and can sleep or fail, so cancel and failure paths are deterministic.
- The release source URL is configurable (`YTDLP_RELEASES_URL`), so the manager tests run against an `httptest` server with a test signing key. The scheduler takes an injected clock, so the midnight trigger is tested without waiting.
- `-race` in CI.

---

## 9. Expected gains

| | Today | Go |
|---|---|---|
| Image size | Debian + Python + nginx + supervisor + full ffmpeg + yt-dlp | distroless `cc` + static Go binary + minimal static ffmpeg/ffprobe; yt-dlp downloaded at first run. Measured (2026-12-12): `docker images` shows 83.7 MB; the layers add up to about 61 MB (Go binary 18.8 MB, ffmpeg + ffprobe 13.7 MB, distroless base about 28 MB). After `docs/backend-slimming-plan.md` (2026-12-13): 48.1 MB on distroless `static`. |
| Idle memory | uvicorn + nginx + Python yt-dlp import | single Go process, yt-dlp only while jobs run |
| Queries per authed request | 3–4 | 1 |
| DB writes per download | 1 per progress tick (many/s) | about 3 (claim, finish, plus a cancel if any) |
| Login under load | bcrypt blocks the event loop | argon2 behind a semaphore, other requests carry on |
| Cancel | cosmetic, and overwritten later | kills the process group, and the state sticks |
| yt-dlp update | rebuild the Python layer and redeploy | checked every night, one click or automatic, signature-verified, instant rollback, no restart |

---

## 10. Decisions

| # | Topic | Decision | Where |
|---|---|---|---|
| 1 | Auth | Cookie sessions replace JWT + refresh. The frontend's auth layer changes in phase 6. | §3.4 |
| 2 | Registration | Open for the first user, who becomes admin. After that, only admins add users; there is no self-registration (like Jellyfin). Built for a home LAN, not the public web. | §3.4 |
| 3 | Where files go | Only admins write to host folders. Regular users download to their device only, through a temporary server-side area. | §3.5, §3.6 |
| 4 | Database | SQLite only, single instance, no external services. | §3.9 |
| 5 | Remote delivery | SSH/SFTP is removed. | §3.6 |
| 6 | yt-dlp | Not bundled. Downloaded and verified on first run. Nightly check at midnight, admin banner with the version change (old → new), version picker with rollback and pinning, auto-update modes `notify` (default), `install` and `off`. | §3.10 |
| 7 | API keys | Removed. The browser session is the only credential, and server-side scripting goes through the CLI. | §3.4 |
| 8 | ffmpeg | Bundled in the image, not managed at runtime. It's a **custom minimal static build**: only the components the app's options use, no video encoders, networking compiled out. A CI feature test matrix guards it. The runtime base image is distroless `cc`. | §7 |
| 9 | 2FA | Removed. Single-step password login. | §3.4 |

Defaults that are set but easy to change: device downloads are kept 24 h, each user may leave 20 GiB waiting, and `COOKIE_SECURE=auto`.
