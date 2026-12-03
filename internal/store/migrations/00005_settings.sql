-- Settings that admins change at runtime (the yt-dlp manager's state, for
-- example). Deployment settings stay in environment variables. Values are
-- JSON.
--
-- +goose Up
CREATE TABLE settings (
	key VARCHAR(128) NOT NULL,
	value TEXT NOT NULL,
	updated_at DATETIME NOT NULL,
	PRIMARY KEY (key)
);
