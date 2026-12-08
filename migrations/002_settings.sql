-- Key/value store for switches an admin flips at runtime, without a redeploy.
-- Currently one key: subscriptions_enabled ('true'/'false'), the kill switch
-- for public signups. A missing key means the default — subscriptions open.
--
-- CREATE TABLE IF NOT EXISTS, not plain CREATE TABLE: the server applies this
-- file on every boot (see db.ApplySchemaFile) because Postgres only runs
-- docker-entrypoint-initdb.d on an *empty* data directory, so an
-- already-deployed database would otherwise never see this migration.
CREATE TABLE IF NOT EXISTS settings (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
