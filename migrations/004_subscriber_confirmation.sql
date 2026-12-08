-- Tracks when a confirmation email last went out to a pending subscriber, so
-- POST /subscribe can resend one without becoming an email-bombing amplifier.
--
-- created_at cannot serve this purpose: it never updates, so a row created days
-- ago would be resendable on every single request.
--
-- NULL means "no confirmation recorded as sent", which is both the state of
-- every row that predates this migration and immediately resendable. That is
-- deliberate: anyone currently stuck unconfirmed with no way back onto the list
-- becomes able to ask for a new confirmation email as soon as this lands.
--
-- ADD COLUMN IF NOT EXISTS, not the plain form: the server applies this file on
-- every boot (see db.ApplyIdempotentMigrations) because Postgres only runs
-- docker-entrypoint-initdb.d on an *empty* data directory, so an already-deployed
-- database would otherwise never see this migration.
ALTER TABLE subscribers
    ADD COLUMN IF NOT EXISTS confirmation_sent_at TIMESTAMPTZ;
