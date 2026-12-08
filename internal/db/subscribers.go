package db

import (
	"database/sql"
	"time"
)

type Subscriber struct {
	ID        string
	Email     string
	Name      string
	Token     string
	Confirmed bool
	CreatedAt time.Time

	// ConfirmationSentAt is when a confirmation email last went out, and the
	// basis for the resend cooldown. Invalid (NULL) means none is recorded.
	ConfirmationSentAt sql.NullTime
}

// subscriberColumns is the select list every subscriber query shares, kept in
// one place so it cannot drift from scanSubscriber.
const subscriberColumns = `id, email, name, token, confirmed, created_at, confirmation_sent_at`

func scanSubscriber(s rowScanner, sub *Subscriber) error {
	return s.Scan(&sub.ID, &sub.Email, &sub.Name, &sub.Token, &sub.Confirmed,
		&sub.CreatedAt, &sub.ConfirmationSentAt)
}

// SubscribeResult says what UpsertSubscriber did, so the caller knows whether to
// send a confirmation email and what to tell the visitor.
type SubscribeResult int

const (
	// SubscribeConfirmationDue means a row is pending confirmation and the
	// caller should email its token — either the row was just created, or it
	// already existed unconfirmed and the resend cooldown has elapsed.
	SubscribeConfirmationDue SubscribeResult = iota
	// SubscribeConfirmationThrottled means a pending row exists but a
	// confirmation went out too recently to send another.
	SubscribeConfirmationThrottled
	// SubscribeAlreadyConfirmed means the address is already on the list.
	SubscribeAlreadyConfirmed
)

// UpsertSubscriber records a signup for email and reports what the caller should
// do about it.
//
// It replaces a plain INSERT ... ON CONFLICT DO NOTHING, which returned "already
// exists" for a row that had never been confirmed and sent no email — so anyone
// whose first confirmation email went astray was stuck off the list permanently,
// told they were already subscribed, with no way to ask for another.
//
// resendAfter is how long must pass before a pending row earns a fresh
// confirmation email; the caller sets it, because POST /subscribe is public and
// an unthrottled resend would let anyone mail an arbitrary address repeatedly.
//
// The token is deliberately not rotated on a resend: the confirmation link from
// an earlier attempt keeps working, which is the friendly outcome for "I never
// got the email, let me try again", and rotating would buy nothing on a row
// whose token was already mailed to that same address.
func UpsertSubscriber(db *sql.DB, email, name string, resendAfter time.Duration) (*Subscriber, SubscribeResult, error) {
	s := &Subscriber{}

	// One statement settles the mutation. The DO UPDATE guard is what makes a
	// returned row mean "send the confirmation email": it matches only a row
	// that is still unconfirmed and out of its cooldown.
	err := scanSubscriber(db.QueryRow(`
		INSERT INTO subscribers (email, name, confirmation_sent_at)
		VALUES ($1, $2, now())
		ON CONFLICT (email) DO UPDATE
			SET confirmation_sent_at = now(),
				-- Fill in a name the original signup left blank; never
				-- overwrite one that is already there.
				name = CASE WHEN subscribers.name = '' THEN EXCLUDED.name ELSE subscribers.name END
			WHERE subscribers.confirmed = false
			  AND (subscribers.confirmation_sent_at IS NULL
			       OR subscribers.confirmation_sent_at < now() - make_interval(secs => $3))
		RETURNING `+subscriberColumns,
		email, name, resendAfter.Seconds()), s)
	if err == nil {
		return s, SubscribeConfirmationDue, nil
	}
	if err != sql.ErrNoRows {
		return nil, 0, err
	}

	// The conflict target existed but the guard excluded it. Read the row back
	// to tell the two no-op cases apart; this only picks which message the
	// visitor sees, the mutation above is already decided.
	err = scanSubscriber(db.QueryRow(
		`SELECT `+subscriberColumns+` FROM subscribers WHERE email = $1`, email), s)
	if err != nil {
		return nil, 0, err
	}
	if s.Confirmed {
		return s, SubscribeAlreadyConfirmed, nil
	}
	return s, SubscribeConfirmationThrottled, nil
}

func GetAllSubscribers(db *sql.DB) ([]Subscriber, error) {
	rows, err := db.Query(`
		SELECT ` + subscriberColumns + `
		FROM subscribers
		ORDER BY created_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSubscribers(rows)
}

func DeleteSubscriber(db *sql.DB, id string) error {
	_, err := db.Exec(`DELETE FROM subscribers WHERE id = $1`, id)
	return err
}

// UnsubscribeByToken removes the subscriber outright.
//
// It used to clear the confirmed flag instead, which left the row holding the
// UNIQUE email and made an unsubscribed person indistinguishable from an
// abandoned signup. Four things followed from that: they showed in the admin
// panel as "Pending", `make purge-pending` deleted them as collateral, they
// could never re-subscribe through the form, and the confirmation link in their
// original signup email stayed live and could silently resurrect a subscription
// they had deliberately cancelled.
//
// Note this makes unsubscribe non-idempotent: a second request with the same
// token matches nothing and gets sql.ErrNoRows, which the handler turns into a
// 404. That is intended — see TestUnsubscribeByToken_SecondCallFails.
func UnsubscribeByToken(db *sql.DB, token string) error {
	result, err := db.Exec(`DELETE FROM subscribers WHERE token = $1`, token)
	if err != nil {
		return err
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func GetConfirmedSubscriberEmails(db *sql.DB) ([]Subscriber, error) {
	rows, err := db.Query(`SELECT ` + subscriberColumns + ` FROM subscribers WHERE confirmed = true`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSubscribers(rows)
}

func ConfirmSubscriber(db *sql.DB, token string) error {
	result, err := db.Exec(`UPDATE subscribers SET confirmed = true WHERE token = $1 AND confirmed = false`, token)
	if err != nil {
		return err
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func scanSubscribers(rows *sql.Rows) ([]Subscriber, error) {
	var subs []Subscriber
	for rows.Next() {
		var s Subscriber
		if err := scanSubscriber(rows, &s); err != nil {
			return nil, err
		}
		subs = append(subs, s)
	}
	return subs, rows.Err()
}
