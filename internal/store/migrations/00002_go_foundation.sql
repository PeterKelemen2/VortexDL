-- First Go-only migration.
--
-- 1. Seed the two fixed roles. The Python backend created them lazily, so a
--    database where nobody registered yet may have none.
-- 2. Remove orphaned rows. The Python backend never turned on SQLite foreign
--    keys, so ON DELETE CASCADE / SET NULL never ran. The Go backend turns
--    them on, and leftover orphans would then block later writes.
-- 3. Extend audit_logs with structured actor/target columns.
-- 4. Add the sessions table that replaces refresh_tokens.
--
-- All of this keeps the legacy columns, so the Python backend can still run on
-- this database if a rollback is needed.

-- +goose Up
INSERT INTO roles (name, description)
SELECT 'admin', 'Administrator role'
WHERE NOT EXISTS (SELECT 1 FROM roles WHERE name = 'admin');

INSERT INTO roles (name, description)
SELECT 'user', 'Default user role'
WHERE NOT EXISTS (SELECT 1 FROM roles WHERE name = 'user');

UPDATE users
SET role_id = (SELECT id FROM roles WHERE name = 'user')
WHERE role_id NOT IN (SELECT id FROM roles);

DELETE FROM refresh_tokens WHERE user_id NOT IN (SELECT id FROM users);
DELETE FROM api_keys WHERE user_id NOT IN (SELECT id FROM users);
DELETE FROM user_images WHERE user_id NOT IN (SELECT id FROM users);
DELETE FROM jobs WHERE user_id NOT IN (SELECT id FROM users);
UPDATE jobs SET remote_machine_id = NULL
WHERE remote_machine_id IS NOT NULL
  AND remote_machine_id NOT IN (SELECT id FROM remote_machines);
DELETE FROM user_remote_machines
WHERE user_id NOT IN (SELECT id FROM users)
   OR remote_machine_id NOT IN (SELECT id FROM remote_machines);
UPDATE audit_logs SET user_id = NULL
WHERE user_id IS NOT NULL
  AND user_id NOT IN (SELECT id FROM users);

-- Legacy columns keep their meaning: user_id is the acting user and username
-- is that user's name at the time. New columns describe who acted and on what.
ALTER TABLE audit_logs ADD COLUMN actor_type VARCHAR(16) NOT NULL DEFAULT 'user';
ALTER TABLE audit_logs ADD COLUMN target_type VARCHAR(32);
ALTER TABLE audit_logs ADD COLUMN target_id VARCHAR(255);
ALTER TABLE audit_logs ADD COLUMN details TEXT;

-- Opaque browser sessions. Only SHA-256(token) is stored.
CREATE TABLE sessions (
	id INTEGER NOT NULL,
	user_id INTEGER NOT NULL,
	token_hash BLOB NOT NULL,
	user_agent VARCHAR(512),
	device_name VARCHAR(255),
	device_os VARCHAR(16),
	ip_address VARCHAR(64),
	created_at DATETIME NOT NULL,
	last_seen_at DATETIME NOT NULL,
	idle_expires_at DATETIME NOT NULL,
	absolute_expires_at DATETIME NOT NULL,
	revoked_at DATETIME,
	PRIMARY KEY (id),
	CONSTRAINT uq_sessions_token_hash UNIQUE (token_hash),
	FOREIGN KEY(user_id) REFERENCES users (id) ON DELETE CASCADE
);
CREATE INDEX ix_sessions_user_id ON sessions (user_id);
