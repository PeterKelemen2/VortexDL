-- A running job's stage is kept in memory, except "moving": once files start
-- moving into a host destination the job can no longer be canceled, and
-- the database is what enforces that.
--
-- +goose Up
ALTER TABLE jobs ADD COLUMN stage VARCHAR(32);
