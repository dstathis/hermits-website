-- Per-event scheduling for the "new event" announcement.
--
-- notify_enabled and notify_days_before come from the admin event form.
-- notified_at is the send ledger: NULL means "not announced yet". The scheduler
-- claims an event by stamping notified_at inside the same UPDATE that selects
-- it (see db.ClaimDueEventNotifications), so a second tick — or a second app
-- instance — can never send the same announcement twice.
--
-- notify_enabled defaults to false even though the *form* ticks the box by
-- default. That is deliberate and load-bearing: every event that predates this
-- migration must stay un-armed, or deploying it would announce the entire
-- existing calendar at once.
--
-- ADD COLUMN IF NOT EXISTS / CREATE INDEX IF NOT EXISTS, not the plain forms:
-- the server applies this file on every boot (see db.ApplySchemaFile) because
-- Postgres only runs docker-entrypoint-initdb.d on an *empty* data directory,
-- so an already-deployed database would otherwise never see this migration.
ALTER TABLE events
    ADD COLUMN IF NOT EXISTS notify_enabled     BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS notify_days_before INTEGER NOT NULL DEFAULT 7,
    ADD COLUMN IF NOT EXISTS notified_at        TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS idx_events_notify_pending
    ON events (date) WHERE notify_enabled AND notified_at IS NULL;
