package db

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// settingSubscriptionsEnabled gates POST /subscribe. It lives in the database
// rather than in process memory so the switch survives a restart: a deploy or
// a crash in the middle of a spam wave must not silently reopen signups.
const settingSubscriptionsEnabled = "subscriptions_enabled"

// ApplySchemaFile executes a SQL file against the database.
//
// Postgres runs docker-entrypoint-initdb.d only when the data directory is
// empty, so an already-deployed database never sees a migration added after
// its first boot. Applying the file from the server instead means a schema
// change ships with `make deploy` rather than a hand-run psql session. Files
// applied this way must be idempotent (CREATE ... IF NOT EXISTS), because this
// runs on every boot.
func ApplySchemaFile(db *sql.DB, path string) error {
	stmts, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if _, err := db.Exec(string(stmts)); err != nil {
		return fmt.Errorf("apply %s: %w", path, err)
	}
	return nil
}

// IdempotentMigrations are the schema files the server re-applies on every boot,
// in order. 001_init.sql is deliberately absent: it uses plain CREATE TABLE and
// only ever runs on a fresh database via docker-entrypoint-initdb.d.
//
// One list, because the server and all three test packages need the same set —
// a per-caller list would drift the moment a migration was added.
var IdempotentMigrations = []string{
	"002_settings.sql",
	"003_event_notifications.sql",
	"004_subscriber_confirmation.sql",
	"005_event_registration.sql",
}

// ApplyIdempotentMigrations applies every file in IdempotentMigrations, resolved
// against dir.
func ApplyIdempotentMigrations(db *sql.DB, dir string) error {
	for _, name := range IdempotentMigrations {
		if err := ApplySchemaFile(db, filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}

// SubscriptionsEnabled reports whether the public subscribe form is accepting
// new signups. A missing row means enabled: the setting only exists once an
// admin has touched the switch.
func SubscriptionsEnabled(db *sql.DB) (bool, error) {
	var value string
	err := db.QueryRow(`SELECT value FROM settings WHERE key = $1`, settingSubscriptionsEnabled).Scan(&value)
	if err == sql.ErrNoRows {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	enabled, err := strconv.ParseBool(value)
	if err != nil {
		// A value we can't parse is corruption, not a reason to accept signups
		// the admin may have meant to stop. Report it and let the caller fail.
		return false, fmt.Errorf("setting %s: unparseable value %q: %w", settingSubscriptionsEnabled, value, err)
	}
	return enabled, nil
}

// SetSubscriptionsEnabled opens or closes public signups.
func SetSubscriptionsEnabled(db *sql.DB, enabled bool) error {
	_, err := db.Exec(`
		INSERT INTO settings (key, value)
		VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()
	`, settingSubscriptionsEnabled, strconv.FormatBool(enabled))
	return err
}
