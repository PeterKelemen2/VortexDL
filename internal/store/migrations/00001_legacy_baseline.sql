-- Schema of the Python backend at alembic revision 0014, reconstructed from
-- backend/alembic/versions/0001..0014 (removed from the repository after
-- v0.1.0, the last Python release; see that tag).
--
-- Every statement is IF NOT EXISTS:
--   * on a database the Python backend created, this migration changes nothing;
--   * on a fresh install, it creates the same starting point, so later
--     migrations take a single path for both.
--
-- Tables the Go backend no longer uses (refresh_tokens, api_keys,
-- remote_machines, user_remote_machines) are kept here so a migrated database
-- can still go back to the Python backend. A later migration drops them.

-- +goose Up
CREATE TABLE IF NOT EXISTS roles (
	id INTEGER NOT NULL,
	name VARCHAR(32) NOT NULL,
	description VARCHAR(255),
	PRIMARY KEY (id),
	UNIQUE (name)
);

CREATE TABLE IF NOT EXISTS users (
	id INTEGER NOT NULL,
	username VARCHAR(64) NOT NULL,
	email VARCHAR(255),
	hashed_password VARCHAR(255) NOT NULL,
	role_id INTEGER NOT NULL,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL,
	is_verified BOOLEAN DEFAULT 0 NOT NULL,
	email_verification_token VARCHAR(255),
	email_verification_expires_at DATETIME,
	password_reset_token VARCHAR(255),
	password_reset_expires_at DATETIME,
	totp_secret VARCHAR(64),
	totp_enabled BOOLEAN DEFAULT 0 NOT NULL,
	totp_backup_codes VARCHAR(2048),
	PRIMARY KEY (id),
	UNIQUE (username),
	UNIQUE (email),
	FOREIGN KEY(role_id) REFERENCES roles (id)
);
CREATE INDEX IF NOT EXISTS ix_users_email_verification_token ON users (email_verification_token);
CREATE INDEX IF NOT EXISTS ix_users_password_reset_token ON users (password_reset_token);

CREATE TABLE IF NOT EXISTS refresh_tokens (
	id INTEGER NOT NULL,
	user_id INTEGER NOT NULL,
	token_hash VARCHAR(255) NOT NULL,
	expires_at DATETIME NOT NULL,
	revoked BOOLEAN,
	created_at DATETIME NOT NULL,
	last_used_at DATETIME,
	device_os VARCHAR(32),
	device_name VARCHAR(255),
	user_agent VARCHAR(1024),
	resolved_name VARCHAR(255),
	PRIMARY KEY (id),
	FOREIGN KEY(user_id) REFERENCES users (id)
);

CREATE TABLE IF NOT EXISTS user_images (
	id INTEGER NOT NULL,
	user_id INTEGER NOT NULL,
	file_path VARCHAR(255) NOT NULL,
	original_filename VARCHAR(255) NOT NULL,
	mime_type VARCHAR(50) NOT NULL,
	original_width INTEGER,
	original_height INTEGER,
	crop_x FLOAT,
	crop_y FLOAT,
	crop_size FLOAT,
	is_active BOOLEAN DEFAULT 0 NOT NULL,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL,
	avatar_path VARCHAR(255),
	thumbnail_path VARCHAR(255),
	preview_path VARCHAR(255),
	PRIMARY KEY (id),
	FOREIGN KEY(user_id) REFERENCES users (id)
);

CREATE TABLE IF NOT EXISTS remote_machines (
	id INTEGER NOT NULL,
	name VARCHAR(128) NOT NULL,
	host VARCHAR(255) NOT NULL,
	port INTEGER DEFAULT '22' NOT NULL,
	username VARCHAR(128) NOT NULL,
	auth_type VARCHAR(16) DEFAULT 'password' NOT NULL,
	encrypted_password TEXT,
	ssh_key_path VARCHAR(1024),
	download_folder VARCHAR(1024) NOT NULL,
	host_key_fingerprint VARCHAR(512),
	is_active BOOLEAN DEFAULT 1 NOT NULL,
	created_at DATETIME NOT NULL,
	updated_at DATETIME NOT NULL,
	PRIMARY KEY (id),
	CONSTRAINT uq_remote_machines_name UNIQUE (name)
);

CREATE TABLE IF NOT EXISTS jobs (
	id INTEGER NOT NULL,
	user_id INTEGER NOT NULL,
	job_type VARCHAR(64) NOT NULL,
	status VARCHAR(20) DEFAULT 'queued' NOT NULL,
	payload TEXT,
	result TEXT,
	error TEXT,
	progress INTEGER DEFAULT '0' NOT NULL,
	created_at DATETIME NOT NULL,
	started_at DATETIME,
	finished_at DATETIME,
	destination_type VARCHAR(16) DEFAULT 'local' NOT NULL,
	remote_machine_id INTEGER,
	PRIMARY KEY (id),
	FOREIGN KEY(user_id) REFERENCES users (id) ON DELETE CASCADE,
	CONSTRAINT fk_jobs_remote_machine_id FOREIGN KEY(remote_machine_id) REFERENCES remote_machines (id) ON DELETE SET NULL
);
CREATE INDEX IF NOT EXISTS ix_jobs_user_id ON jobs (user_id);
CREATE INDEX IF NOT EXISTS ix_jobs_job_type ON jobs (job_type);
CREATE INDEX IF NOT EXISTS ix_jobs_status ON jobs (status);
CREATE INDEX IF NOT EXISTS ix_jobs_user_id_status ON jobs (user_id, status);

CREATE TABLE IF NOT EXISTS api_keys (
	id INTEGER NOT NULL,
	user_id INTEGER NOT NULL,
	name VARCHAR(100) NOT NULL,
	prefix VARCHAR(32) NOT NULL,
	key_hash VARCHAR(128) NOT NULL,
	revoked BOOLEAN DEFAULT 0 NOT NULL,
	last_used_at DATETIME,
	expires_at DATETIME,
	created_at DATETIME NOT NULL,
	PRIMARY KEY (id),
	FOREIGN KEY(user_id) REFERENCES users (id) ON DELETE CASCADE,
	CONSTRAINT uq_api_keys_key_hash UNIQUE (key_hash)
);
CREATE INDEX IF NOT EXISTS ix_api_keys_user_id ON api_keys (user_id);
CREATE INDEX IF NOT EXISTS ix_api_keys_prefix ON api_keys (prefix);
CREATE INDEX IF NOT EXISTS ix_api_keys_key_hash ON api_keys (key_hash);

CREATE TABLE IF NOT EXISTS audit_logs (
	id INTEGER NOT NULL,
	user_id INTEGER,
	username VARCHAR(255),
	action VARCHAR(64) NOT NULL,
	detail TEXT,
	ip_address VARCHAR(64),
	created_at DATETIME NOT NULL,
	PRIMARY KEY (id),
	FOREIGN KEY(user_id) REFERENCES users (id) ON DELETE SET NULL
);
CREATE INDEX IF NOT EXISTS ix_audit_logs_user_id ON audit_logs (user_id);
CREATE INDEX IF NOT EXISTS ix_audit_logs_action ON audit_logs (action);
CREATE INDEX IF NOT EXISTS ix_audit_logs_created_at ON audit_logs (created_at);

CREATE TABLE IF NOT EXISTS user_remote_machines (
	id INTEGER NOT NULL,
	user_id INTEGER NOT NULL,
	remote_machine_id INTEGER NOT NULL,
	created_at DATETIME NOT NULL,
	PRIMARY KEY (id),
	FOREIGN KEY(user_id) REFERENCES users (id) ON DELETE CASCADE,
	FOREIGN KEY(remote_machine_id) REFERENCES remote_machines (id) ON DELETE CASCADE,
	CONSTRAINT uq_user_remote_machine UNIQUE (user_id, remote_machine_id)
);
CREATE INDEX IF NOT EXISTS ix_user_remote_machines_user_id ON user_remote_machines (user_id);
CREATE INDEX IF NOT EXISTS ix_user_remote_machines_remote_machine_id ON user_remote_machines (remote_machine_id);
