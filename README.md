# VortexDL

A self-hosted web front end for [yt-dlp](https://github.com/yt-dlp/yt-dlp), built for a home network. Paste a link, pick a quality, and the file either downloads to your browser or, for admins, lands in a folder on the server (your media library).

The server is a single Go binary with the Vue frontend embedded. It stores everything in one SQLite file, and the Docker image adds only a small static ffmpeg. yt-dlp itself is not bundled: the app downloads it on first start, checks its signature, and keeps it up to date.

<p align="center">
  <img src="assets/ui_screenshot.png"
       alt="The VortexDL download page in the dark theme: the download form with a link, 1080p and the Videos folder picked, and a list of downloads with one in progress and three saved to server folders.">
</p>

<p align="center">
  <em>The download page: one video downloading, and a playlist, an MP3 and a video saved to server folders.
  The videos are Blender open movies by the Blender Foundation
  (<a href="https://studio.blender.org">studio.blender.org</a>), licensed CC BY.</em>
</p>

- [Features](#features)
- [Quick start (Docker)](#quick-start-docker)
- [Upgrading from the Python version](#upgrading-from-the-python-version)
- [Command line](#command-line)
- [Configuration](#configuration)
- [Development](#development)
- [Security model](#security-model)

The HTTP API is described in [`api/openapi.yaml`](api/openapi.yaml). The design and its history are in [`docs/go-rewrite-plan.md`](docs/go-rewrite-plan.md).

---

## Features

**Downloads**
- Any URL yt-dlp supports, a single video or a whole playlist.
- Video or audio. Video: quality (best, 2160p, 1080p, 720p, 480p, 360p) and container (MP4, MKV, WebM). Audio: format (original, MP3, AAC, Opus, FLAC, WAV) and bitrate (best, 320k, 256k, 192k, 128k).
- Optional embedded subtitles, metadata and thumbnail.
- Live progress over Server-Sent Events. Cancel, retry and delete jobs.
- **To your device:** finished files wait on the server for 24 h (configurable) and download as one file or a zip. Each user has a quota.
- **To a server folder (admins only):** files are moved into a configured destination such as `/media/videos`, into a subfolder you pick. Existing files are never overwritten.

**yt-dlp management (admins)**
- Installed automatically on the first start. Queued jobs wait until it is ready.
- Each release is checked against the yt-dlp project's signed checksums and smoke-tested before it is used.
- A nightly check shows a banner when an update is available (old → new). Install it with one click, automatically, or not at all.
- Pick any version from the list, roll back, or pin a version.

**Accounts**
- Built for a handful of people. The first account, created on the setup page, becomes the admin. After that there is no sign-up: admins add users in Settings.
- Cookie sessions. You can see your sessions and sign out the ones you don't recognise.
- No email. A forgotten password is reset by an admin, in the UI or with `vortexdl user set-password`.
- Profile photos. Uploads are re-encoded and all metadata (EXIF, GPS) is removed.

**Admin**
- Users: list, search, rename, change role, set or generate a password, sign out everywhere, delete. The last admin can't be demoted or deleted.
- An audit log of every security-relevant action, filterable by action and user.
- The effective configuration, without secrets, from `GET /admin/settings`.

---

## Quick start (Docker)

```sh
mkdir vortex-dl && cd vortex-dl
mkdir data
printf '%s' 'a-long-random-password' > admin_password.txt && chmod 600 admin_password.txt
# Both must belong to the UID:GID in the compose file's `user:` line (1000:1000 there).
sudo chown 1000:1000 data admin_password.txt
curl -O https://raw.githubusercontent.com/PeterKelemen2/VortexDL/main/docker-compose.example.yml
mv docker-compose.example.yml compose.yml
# Edit compose.yml: the media folders under `volumes:` and DESTINATIONS.
docker compose up -d
```

Open `http://<server>:8080` and sign in as `admin` with the password from `admin_password.txt`. The admin is created only while no admin exists. After that you can delete the file, but also remove the `INITIAL_ADMIN_*` lines and both `secrets:` entries from `compose.yml`, because Compose refuses to start with a secret file that is gone. If you leave out the `INITIAL_ADMIN_*` settings, the first page you open is the setup page, and the account you create there becomes the admin. Until then, anyone who can reach the server could do it first, so finish the setup right after the first start or use `INITIAL_ADMIN_*`.

What the example compose file does:

- **Volume `./data` → `/app/data`:** the database, profile photos, device downloads waiting to be fetched, and the installed yt-dlp versions. Back up this folder.
- **Media folders:** mounted at the paths listed in `DESTINATIONS`, for example `Videos=/media/videos`. Only admins can save there.
- **`user: "1000:1000"`:** the UID:GID that owns `./data` and the media folders on the host. Without it the container runs as 10001:10001.
- **Hardening:** `read_only`, `cap_drop: [ALL]`, `no-new-privileges` and a `tmpfs` at `/tmp`.

The image has a built-in health check (`vortexdl healthcheck`). It also carries the app icon as a `dev.dozzle.icon` label, so [Dozzle](https://dozzle.dev) shows the VortexDL icon next to the container without any setup.

**Behind a reverse proxy** (Caddy, Traefik, nginx):
- set `TRUSTED_PROXIES` to the proxy's address range, so client IPs and HTTPS are detected;
- with `COOKIE_SECURE=auto` (the default), cookies are marked Secure when the request came in over HTTPS;
- don't buffer `/events`: it is a Server-Sent Events stream.

**No internet at first start?** Jobs stay queued with the status "Waiting for yt-dlp setup", and the app keeps retrying. To use a yt-dlp you provide yourself, set `YTDLP_PATH`; this turns the version manager off. armv7 needs `YTDLP_PATH`, because yt-dlp publishes no single-file build for it.

### Backing up

Stop the container, or use SQLite's online backup, and copy `./data`:

```sh
docker compose stop && tar -czf vortex-backup-$(date +%Y%m%d).tar.gz data && docker compose start
```

---

## Upgrading from the Python version

Versions up to **0.1.0** are the Python version (FastAPI, nginx, supervisord). From **0.2.0** on, VortexDL is the Go server described here. Both are published as `ghcr.io/peterkelemen2/vortex-dl`: `:0.1.0` stays available for the Python version, and `:latest` follows the Go version.

The Go server takes over the Python version's data volume in place:
- The database is migrated on the first start.
- Passwords keep working. Each one is re-hashed with argon2id the next time its user signs in.
- Profile photos are re-encoded from the old `uploads` folder.

What changes for users:
- **Everyone signs in once more.** Old sessions and API keys stop working.
- **2FA is gone.** Users who had it sign in with their password alone.
- **Email is gone:** no verification and no reset links. Admins reset passwords. The stored addresses stay in the database but aren't used.
- **SFTP remote machines are gone.** Admins save to server folders (`DESTINATIONS`) instead. Old remote jobs stay in the history.
- The app listens on **port 8080** (it was 80), and nginx and supervisord are gone.

### Steps

1. **Back up the old volumes.** The Python version can't read the new password hashes, so a rollback needs this copy:
   ```sh
   docker compose stop
   tar -czf vortex-python-backup.tar.gz data uploads downloads
   ```
2. **Change `compose.yml`** to the new layout (see `docker-compose.example.yml`):
   - Keep `./data:/app/data`.
   - Mount the old uploads read-only, so the photos can be imported: `./uploads:/app/uploads:ro`. Keep it until the log's import summary says `skipped=0`. Photos that can't be found are kept and retried at every start, never deleted.
   - Old finished downloads stay in `./downloads`. To browse them as a server folder, mount it and add it to `DESTINATIONS`, for example `- ./downloads:/media/old` with `DESTINATIONS: "Old=/media/old,…"`.
   - Change the port to `8080:8080`.
   - Run the container as your own user: add `user: "1000:1000"` (`id -u` and `id -g` show your UID and GID). The files the app writes then belong to you on the host, like the rest of your library. The folders must belong to that user too. The old image ran as UID 10001, so check with `ls -ln data uploads downloads` and, if they belong to someone else, take them over:
     ```sh
     sudo chown -R 1000:1000 data uploads downloads
     ```
   - Remove the old `healthcheck:` block: it calls `curl`, which the new image doesn't have, so the container would stay "unhealthy". The image brings its own health check.
   - Remove `JWT_SECRET`, `CORS_ORIGINS`, `COOKIE_SAMESITE`, `REMOTE_SECRET_KEY` and the `PROFILE_IMAGE_*` sizes, also from an `env_file:`. The server logs a warning for each old setting it ignores.
   - Remove the email settings (`SMTP_*`, `EMAIL_FROM*`, `FRONTEND_URL`, `INITIAL_ADMIN_EMAIL` and the like) and `REGISTRATION_MODE`. They are ignored, with a warning.
   - `SECURE_COOKIES` and `SQLALCHEMY_DATABASE_URI` are still read; their new names are `COOKIE_SECURE` and `DATABASE_PATH`.
3. **Start it** with `image: ghcr.io/peterkelemen2/vortex-dl:0.2.0` (or `:latest`): `docker compose pull && docker compose up -d`, then follow `docker compose logs -f`. You should see the migrations applied, the photo import summary and the yt-dlp install.
4. **Sign in** with an existing account. If a login fails, set a new password from the command line: `docker compose exec vortex-dl vortexdl user set-password --username NAME`.

Without a `user:` line the container runs as 10001:10001, and the folders must belong to that UID instead (`sudo chown -R 10001:10001 data uploads downloads`).

**Automatic image updates** (Watchtower and the like): the Go version is published as `:latest`. If an old install follows `:latest`, it would get the new image on the old compose file, without the backup step and on the wrong port. Pin `image: ghcr.io/peterkelemen2/vortex-dl:0.1.0` until you have done the steps above.

### Going back to the Python version

The Python version can't read the database after the Go server has migrated it (the password hashes change), so a rollback restores `data` from the backup of step 1. The Go server doesn't change `uploads` (mounted read-only) or the files in `downloads`:

```sh
docker compose down
mv data data-go      # keep the Go version's data until the rollback works
tar -xzf vortex-python-backup.tar.gz data
```

Then put back the old `compose.yml` with `image: ghcr.io/peterkelemen2/vortex-dl:0.1.0`, and start it. Users, jobs and settings changed in the Go version are not in the restored database; files it saved to server folders stay where they are.

### Checking an upgrade before you switch

Run the new image on a **copy** of the old volume and sign in with a real account:

```sh
# sudo keeps the owner, so the container can write the copy.
sudo cp -a data /tmp/vortex-upgrade-test
sudo cp -a uploads /tmp/vortex-upgrade-uploads
# --user: the UID:GID that owns the copy (see `ls -ln /tmp/vortex-upgrade-test`),
# the same as the `user:` line you will use.
docker run --rm -p 18080:8080 --user 1000:1000 \
  -v /tmp/vortex-upgrade-test:/app/data \
  -v /tmp/vortex-upgrade-uploads:/app/uploads:ro \
  ghcr.io/peterkelemen2/vortex-dl:0.2.0
# In another terminal:
curl -si -c /tmp/jar -H 'Content-Type: application/json' \
  -d '{"username":"YOUR_USER","password":"YOUR_PASSWORD"}' http://localhost:18080/auth/login | head -1   # HTTP/1.1 200 OK
curl -s -b /tmp/jar http://localhost:18080/auth/me
```

A smaller version runs in the test suite (`TestUpgradeFromPythonVolume` in `internal/app`). It uses a database built from the schema the Go code expects of a Python install (`00001_legacy_baseline.sql`), not one made by the Python version itself, so it doesn't replace this check on a copy of your real data.

---

## Command line

The binary is also the admin tool:

```sh
docker compose exec vortex-dl vortexdl user list
docker compose exec vortex-dl vortexdl user create --username alice --role user --generate
docker compose exec vortex-dl vortexdl user set-password --username alice    # asks for the password
docker compose exec vortex-dl vortexdl user set-role --username alice --role admin
docker compose exec vortex-dl vortexdl user revoke-sessions --username alice
docker compose exec vortex-dl vortexdl ytdlp status
docker compose exec vortex-dl vortexdl ytdlp list
docker compose exec vortex-dl vortexdl ytdlp install latest --activate
docker compose exec vortex-dl vortexdl ytdlp use 2026.11.20    # older than the latest: pins it
docker compose exec vortex-dl vortexdl migrate --status
```

`vortexdl <command> -h` lists the flags. Without `--generate`, `create` and `set-password` ask for the password, or read it with `--password-stdin`, so it doesn't end up in your shell history. `set-password` and `set-role` sign the user out everywhere.

For debugging, the image has a busybox shell: `docker compose exec vortex-dl sh`.

---

## Configuration

Everything is set with environment variables. Each one can also be read from a file with the `_FILE` suffix (for example `INITIAL_ADMIN_PASSWORD_FILE=/run/secrets/admin_password`), which is the safer way to pass secrets. Durations use Go syntax (`90m`, `24h`). Sizes accept `MB`/`MiB`/`GB`/`GiB`.

### Server

| Variable | Default | Description |
|---|---|---|
| `LISTEN_ADDR` | `:8080` | Listen address. |
| `DATABASE_PATH` | `/app/data/app.db` | SQLite file. The other data folders default to its folder. |
| `MIGRATE_ON_START` | `true` | Apply database migrations on start. With `false`, run `vortexdl migrate` yourself. |
| `LOG_LEVEL` / `LOG_FORMAT` | `info` / `json` | `debug`, `info`, `warn`, `error` / `json`, `text`. |
| `TRUSTED_PROXIES` | – | CIDRs of reverse proxies whose `X-Forwarded-For`/`-Proto` headers are believed. |
| `TZ` | `UTC` | Time zone, used for the nightly yt-dlp check. |

### Accounts and sessions

| Variable | Default | Description |
|---|---|---|
| `INITIAL_ADMIN_USERNAME`, `INITIAL_ADMIN_PASSWORD_FILE` | – | Create this admin on start while no admin exists. A deleted password file is fine once an admin exists. |
| `COOKIE_SECURE` | `auto` | `auto` (Secure when the request is HTTPS), `true`, `false`. |
| `SESSION_IDLE_TIMEOUT` | `168h` | A session ends after this long unused. |
| `SESSION_MAX_LIFETIME` | `720h` | And after this long in any case. |
| `RATE_LIMIT_ENABLED` | `true` | Turn the limits below on or off. |
| `RATE_LIMIT_LOGIN`, `RATE_LIMIT_REGISTER` | `5/minute` | Per client IP. `RATE_LIMIT_REGISTER` covers the setup page. |
| `RATE_LIMIT_DOWNLOAD` | `20/minute` | New jobs per user. |

### Downloads

| Variable | Default | Description |
|---|---|---|
| `DESTINATIONS` | `Downloads=/downloads` | Server folders admins can save to: `Name=/path,Name2=/path2`. Each must exist and be writable, or the server won't start. The default is used only if `/downloads` exists. |
| `ALLOW_CREATE_FOLDERS` | `true` | Admins may create subfolders from the folder browser. |
| `BROWSE_MAX_ENTRIES` | `1000` | Folder browser limit. |
| `UMASK` | `002` | Permissions of files moved into destinations. |
| `FILENAME_MODE` | `default` | `windows` also replaces characters that Windows/SMB shares refuse. |
| `DEVICE_DOWNLOAD_DIR` | `<data>/device-downloads` | Where device downloads wait to be fetched. |
| `DEVICE_DOWNLOAD_RETENTION` | `24h` | How long they wait. |
| `DEVICE_DOWNLOAD_QUOTA` | `20GiB` | Per user, `0` for no limit. |
| `MIN_FREE_BYTES` | `1GiB` | Jobs are refused when less is free. |
| `DOWNLOAD_MAX_FILE_SIZE` | `10GiB` | Per file. |
| `JOB_WORKER_CONCURRENCY` | `2` | Parallel downloads. |
| `PLAYLIST_MAX_ITEMS` | `100` | |
| `ALLOW_PRIVATE_DOWNLOAD_TARGETS` | `false` | Allow URLs that resolve to private or LAN addresses. |
| `FFMPEG_PATH` | `ffmpeg` on `PATH` | Set in the image. |

### yt-dlp

| Variable | Default | Description |
|---|---|---|
| `YTDLP_PATH` | – | Use this yt-dlp and turn the version manager off. |
| `YTDLP_DIR` | `<data>/yt-dlp` | Installed versions. |
| `YTDLP_CHECK_TIME` | `00:00` | Nightly update check (local time, plus up to 15 min). |
| `YTDLP_MAX_BYTES` | `200MiB` | Largest release file accepted. |
| `YTDLP_ASSET` | by CPU | Release file to use. The default is the one-folder build (`yt-dlp_linux.zip`, `yt-dlp_linux_aarch64.zip`), which is unpacked into `YTDLP_DIR`. A one-file build such as `yt-dlp_linux` also works, but it unpacks itself into `TMPDIR` each time it starts. |
| `YTDLP_RELEASES_URL` | `https://api.github.com` | A mirror of GitHub's release API. |
| `GITHUB_TOKEN` | – | Raises GitHub's rate limit (sent only to `api.github.com`). |
| `YTDLP_CACHE_DIR` | `<data>/cache/yt-dlp` | yt-dlp's own cache. |

The update mode (notify, install, off) and the channel (stable, nightly) are set in the app: Settings → yt-dlp.

### Profile photos

| Variable | Default | Description |
|---|---|---|
| `PROFILE_IMAGE_DIR` | `<data>/avatars` | Stored photos. |
| `PROFILE_IMAGE_MAX_SIZE_MB` | `5` | Largest upload. |
| `PROFILE_IMAGE_UPLOAD_DIR` | `/app/uploads` | The Python version's uploads, imported once. |

---

## Development

You need Go (the version in `go.mod`), a C compiler and the SQLite headers (`libsqlite3-dev` on Debian and Ubuntu, `sqlite` on Arch, `sqlite-dev` on Alpine), and, for the frontend, Node.js 22. The Makefile links the system SQLite; see `TAGS` there for the build tags to give a plain `go` command.

```sh
make test          # all Go tests with the race detector (no network needed)
make vet           # go vet + gofmt check
make web           # build the frontend into web/dist (embedded by the next build)
make build         # bin/vortexdl
make docker        # the image, tagged vortex-dl:$(cat VERSION) and vortex-dl:local
make ffmpeg-matrix # only the minimal ffmpeg and its feature test matrix
```

To run locally against a yt-dlp you have installed:

```sh
DATABASE_PATH=./dev/app.db YTDLP_PATH=$(command -v yt-dlp) DESTINATIONS=Videos=$HOME/Videos \
  LOG_FORMAT=text ./bin/vortexdl serve
```

For frontend work, run the Go server on :8080 and `cd frontend && npm ci && npm run dev`. Vite proxies the API to `BACKEND_PROXY_URL` (default `http://localhost:8080`).

Layout: `cmd/vortexdl` (entry point), `internal/…` (one package per concern: `httpapi`, `auth`, `users`, `jobs`, `library`, `ytdlp`, `ytdlp/manager`, `media`, `avatars`, `store`, `audit`, …), `frontend/` (Vue 3), `web/` (embeds the built frontend), `docker/` (ffmpeg build and test matrix).

---

## Security model

- **Passwords:** hashed with argon2id behind a concurrency limit. Hashes from the Python version (bcrypt) are verified once and then re-hashed.
- **Sessions:** opaque random tokens in an `HttpOnly`, `SameSite=Lax` cookie; only their SHA-256 is stored. Changing a password or role ends the user's sessions.
- **Request checks:** cross-origin state-changing requests are refused (Fetch metadata / Origin check), and JSON bodies with unknown fields are rejected.
- **Headers on every response:** a strict Content-Security-Policy, `Referrer-Policy: no-referrer` and `X-Content-Type-Options: nosniff`. HSTS is added when cookies are Secure.
- **Downloads:** yt-dlp runs with plugins off and its network access goes through a guard that blocks private, loopback and link-local addresses (unless `ALLOW_PRIVATE_DOWNLOAD_TARGETS`). ffmpeg in the image has networking compiled out.
- **Server folders:** only admins can write to them. All paths go through Go's `os.Root`, so `..` and symlinks can't escape a destination. Files are never overwritten. A user who loses the admin role while a job runs gets a failed job, not a file.
- **yt-dlp updates:** only from GitHub over HTTPS. Each release's checksum file must carry a valid signature from yt-dlp's release key (pinned by fingerprint), the binary must match the checksum, stay under the size cap, and print the expected version before it is used.
- **Profile photos:** the type is detected from the bytes, and the dimensions are checked before decoding. Photos are re-encoded with all metadata removed and served only to signed-in users, with `nosniff`.
- **Admin safety:** the last admin can't be demoted or deleted. Destructive admin actions need the target's username typed again.
- **Audit log:** each change and its audit record are written in the same transaction. The log keeps its records when a user is deleted.
- **Container:** built from scratch (CA certificates and a few files from distroless), non-root, only a busybox shell, read-only root filesystem in the example.
