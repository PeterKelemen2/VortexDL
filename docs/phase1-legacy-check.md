# Checking the Go backend against a copy of your database

The tests already run the phase 1 checks on a generated database shaped like the Python backend's (`TestLegacyDatabaseSeedAndReset`). This page repeats them once on a **copy** of your real database.

> **Use a copy, not the live file.** The Go backend switches the database to WAL mode, and passwords it sets are argon2id hashes, which the Python backend can't verify. The Python app keeps working on a migrated database, but not for users whose password the Go side changed.

## Steps

1. Take a consistent copy. This works while the container is running:

   ```sh
   mkdir -p /tmp/vortex-copy
   sqlite3 ./data/app.db ".backup /tmp/vortex-copy/app.db"
   ```

2. Build the binary:

   ```sh
   make build
   ```

3. Migrate the copy:

   ```sh
   export DATABASE_PATH=/tmp/vortex-copy/app.db
   ./bin/vortexdl migrate
   ./bin/vortexdl migrate --status    # both migrations: applied
   ```

   If this reports an older alembic revision, start the latest Python release once so it migrates, then take a new copy.

4. Check that the existing accounts read correctly:

   ```sh
   ./bin/vortexdl user list
   ```

5. Reset a password and seed a new admin:

   ```sh
   ./bin/vortexdl user set-password --username <your-username>     # prompts twice
   ./bin/vortexdl user create --username test-admin --role admin --generate
   ./bin/vortexdl user list
   ```

6. Optionally, start the server on the copy and check `/health`:

   ```sh
   LISTEN_ADDR=127.0.0.1:18080 ./bin/vortexdl serve &
   ./bin/vortexdl healthcheck && echo healthy
   kill %1
   ```

If any step fails, keep the copy. The error message, together with `sqlite3 /tmp/vortex-copy/app.db .schema`, is what I need to fix it.
