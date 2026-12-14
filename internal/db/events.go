package db

import (
	"database/sql"
	"time"
)

type Event struct {
	ID          string
	Title       string
	Format      string
	Description string
	Date        time.Time
	Location    string
	LocationURL string
	EntryFee    string

	// RegistrationURL is where players sign up. Blank on save means "mirror
	// this event onto openswiss and fill this in"; OpenswissSkip is the
	// admin's opt-out from that. See migrations/005_event_registration.sql.
	RegistrationURL string
	OpenswissSkip   bool

	// NotifyEnabled arms the scheduled announcement; NotifyDaysBefore is its
	// lead time in days. NotifiedAt is the send ledger — invalid (NULL) until
	// the announcement has gone out. See migrations/003_event_notifications.sql.
	NotifyEnabled    bool
	NotifyDaysBefore int
	NotifiedAt       sql.NullTime

	CreatedAt time.Time
	UpdatedAt time.Time
}

// eventColumns is the select list every event query shares, and scanEvent the
// matching scan. One definition of each, because they have to stay in lockstep
// with Event's field order and there are six queries that would otherwise each
// spell out fifteen columns.
const eventColumns = `id, title, format, description, date, location, location_url,
	entry_fee, registration_url, openswiss_skip, notify_enabled, notify_days_before,
	notified_at, created_at, updated_at`

// rowScanner is satisfied by both *sql.Row and *sql.Rows, so single-row and
// multi-row queries can share scanEvent.
type rowScanner interface {
	Scan(dest ...any) error
}

func scanEvent(s rowScanner, e *Event) error {
	return s.Scan(&e.ID, &e.Title, &e.Format, &e.Description, &e.Date, &e.Location,
		&e.LocationURL, &e.EntryFee, &e.RegistrationURL, &e.OpenswissSkip,
		&e.NotifyEnabled, &e.NotifyDaysBefore, &e.NotifiedAt, &e.CreatedAt, &e.UpdatedAt)
}

func GetUpcomingEvents(d *sql.DB) ([]Event, error) {
	rows, err := d.Query(`
		SELECT ` + eventColumns + `
		FROM events
		WHERE date >= now()
		ORDER BY date ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEvents(rows)
}

func GetPastEvents(d *sql.DB) ([]Event, error) {
	rows, err := d.Query(`
		SELECT ` + eventColumns + `
		FROM events
		WHERE date < now()
		ORDER BY date DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEvents(rows)
}

func GetAllEvents(d *sql.DB) ([]Event, error) {
	rows, err := d.Query(`
		SELECT ` + eventColumns + `
		FROM events
		ORDER BY date DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEvents(rows)
}

func GetNextEvent(d *sql.DB) (*Event, error) {
	row := d.QueryRow(`
		SELECT ` + eventColumns + `
		FROM events
		WHERE date >= now()
		ORDER BY date ASC
		LIMIT 1
	`)
	e := &Event{}
	err := scanEvent(row, e)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return e, nil
}

func GetEventByID(d *sql.DB, id string) (*Event, error) {
	row := d.QueryRow(`
		SELECT `+eventColumns+`
		FROM events WHERE id = $1
	`, id)
	e := &Event{}
	err := scanEvent(row, e)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return e, nil
}

func CreateEvent(d *sql.DB, e *Event) error {
	return d.QueryRow(`
		INSERT INTO events (title, format, description, date, location, location_url,
			entry_fee, registration_url, openswiss_skip, notify_enabled, notify_days_before)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		RETURNING id, created_at, updated_at
	`, e.Title, e.Format, e.Description, e.Date, e.Location, e.LocationURL, e.EntryFee,
		e.RegistrationURL, e.OpenswissSkip, e.NotifyEnabled, e.NotifyDaysBefore,
	).Scan(&e.ID, &e.CreatedAt, &e.UpdatedAt)
}

// UpdateEvent writes everything the admin form owns. It deliberately leaves
// notified_at alone: editing an event never re-arms an announcement that has
// already gone out, because an edit is not a reason to mail the list twice. The
// dashboard's Notify button is the way to re-send on purpose.
func UpdateEvent(d *sql.DB, e *Event) error {
	_, err := d.Exec(`
		UPDATE events
		SET title = $2, format = $3, description = $4, date = $5, location = $6,
			location_url = $7, entry_fee = $8, registration_url = $9,
			openswiss_skip = $10, notify_enabled = $11, notify_days_before = $12,
			updated_at = now()
		WHERE id = $1
	`, e.ID, e.Title, e.Format, e.Description, e.Date, e.Location, e.LocationURL,
		e.EntryFee, e.RegistrationURL, e.OpenswissSkip, e.NotifyEnabled, e.NotifyDaysBefore)
	return err
}

func DeleteEvent(d *sql.DB, id string) error {
	_, err := d.Exec(`DELETE FROM events WHERE id = $1`, id)
	return err
}

// ClaimDueEventNotifications claims every event whose announcement is due as of
// now and returns the claimed rows. "Due" means fireHour on the day
// notify_days_before days before the event, in Europe/Athens. A window that has
// already passed counts as due, so an event created inside its own lead time is
// still announced rather than silently skipped.
//
// The claim is the same statement as the select, so a second tick — or a second
// app instance — finds nothing left to send. now is a parameter rather than SQL
// now() so tests can drive the clock.
//
// The day arithmetic runs in Postgres rather than Go to get DST right for free:
// the inner AT TIME ZONE converts the event's instant to an Athens wall-clock
// date, and the outer one converts the computed local send time back to an
// instant.
func ClaimDueEventNotifications(d *sql.DB, now time.Time, fireHour int) ([]Event, error) {
	rows, err := d.Query(`
		UPDATE events SET notified_at = $1
		WHERE notify_enabled
		  AND notified_at IS NULL
		  AND date >= $1
		  AND ((((date AT TIME ZONE 'Europe/Athens')::date - notify_days_before)::timestamp
		        + make_interval(hours => $2)) AT TIME ZONE 'Europe/Athens') <= $1
		RETURNING `+eventColumns, now, fireHour)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanEvents(rows)
}

// ReleaseEventNotification undoes a claim so a later sweep retries it. Used when
// every single send failed, which means the mailer was the problem rather than
// the recipients — see notify.RunOnce.
func ReleaseEventNotification(d *sql.DB, id string) error {
	_, err := d.Exec(`UPDATE events SET notified_at = NULL WHERE id = $1`, id)
	return err
}

func scanEvents(rows *sql.Rows) ([]Event, error) {
	var events []Event
	for rows.Next() {
		var e Event
		if err := scanEvent(rows, &e); err != nil {
			return nil, err
		}
		events = append(events, e)
	}
	return events, rows.Err()
}
