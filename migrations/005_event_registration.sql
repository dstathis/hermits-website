-- Where players sign up for an event, and whether this site created that
-- signup page itself.
--
-- registration_url is rendered as the event's "Register" link. An admin can
-- type one in, but leaving it blank on save is the signal to mirror the event
-- onto openswiss.dev and fill it in with the new tournament's public URL (see
-- internal/openswiss and handlers.syncOpenswiss). Blank therefore means "no
-- registration link yet", which is also what a failed mirror leaves behind —
-- saving the event again retries.
--
-- openswiss_skip is the admin's explicit "don't mirror this one". It is stored
-- rather than being a transient form value because the mirror decision is
-- re-evaluated on every save: without it, editing an event that deliberately
-- has no openswiss tournament would create one.
--
-- ADD COLUMN IF NOT EXISTS, not the plain form: the server applies this file
-- on every boot (see db.ApplySchemaFile) because Postgres only runs
-- docker-entrypoint-initdb.d on an *empty* data directory, so an
-- already-deployed database would otherwise never see this migration.
ALTER TABLE events
    ADD COLUMN IF NOT EXISTS registration_url TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS openswiss_skip   BOOLEAN NOT NULL DEFAULT false;
