// Package notify owns the event-announcement email: rendering it, sending it to
// the confirmed subscriber list, and the background scheduler that decides when
// an event's announcement is due.
//
// It lives outside internal/handlers because the scheduler is not an HTTP
// concern, and the send path is shared by three callers (the scheduler, the
// admin Notify button, and the JSON API) that previously each had their own copy
// of the loop.
package notify

import (
	"database/sql"
	"fmt"
	"html"
	"log/slog"
	"time"

	"github.com/derangedhermits/website/internal/db"
)

// Sender is the subset of *mail.Mailer this package needs. Declaring it here
// rather than importing internal/mail keeps the dependency one-way and lets a
// test record what would have been sent without standing up an SMTP server.
type Sender interface {
	Send(to, subject, htmlBody string) error
	Enabled() bool
}

// Subscribers emails every confirmed subscriber about event, each with their own
// unsubscribe token, and reports how many were sent and how many failed.
//
// Every failure is logged with its recipient. The loops this replaced kept only
// a count and threw the error away, so a total SMTP outage left nothing in the
// logs at all — the whole reason nobody noticed the mail had stopped.
func Subscribers(database *sql.DB, mailer Sender, baseURL string, event *db.Event) (sent, failed int, err error) {
	subs, err := db.GetConfirmedSubscriberEmails(database)
	if err != nil {
		return 0, 0, fmt.Errorf("read confirmed subscribers: %w", err)
	}

	subject := "New Event: " + event.Title
	for _, sub := range subs {
		body := RenderEventEmail(baseURL, event, sub.Token)
		if err := mailer.Send(sub.Email, subject, body); err != nil {
			failed++
			slog.Error("Failed to send event notification",
				"email", sub.Email,
				"event_id", event.ID,
				"error", err,
			)
			continue
		}
		sent++
	}
	return sent, failed, nil
}

// RenderEventEmail builds the announcement body for one subscriber. The
// unsubscribe link is per-subscriber, which is why the send loop mails
// recipients one at a time rather than using a single bulk message.
//
// This is hand-built HTML rather than a template, so every interpolated field
// is escaped here: all of them are admin-supplied, and two of them are URLs
// that go straight into an href.
func RenderEventEmail(baseURL string, event *db.Event, unsubscribeToken string) string {
	loc := html.EscapeString(event.Location)
	if event.LocationURL != "" {
		loc = fmt.Sprintf(`<a href="%s">%s</a>`, html.EscapeString(event.LocationURL), loc)
	}

	// The register button is omitted entirely for an event with no
	// registration link, rather than linking nowhere.
	register := ""
	if event.RegistrationURL != "" {
		register = fmt.Sprintf(`
			<p style="text-align:center;margin:32px 0;">
				<a href="%s" style="background:#4ecca3;color:#1a1a2e;padding:12px 24px;border-radius:6px;text-decoration:none;font-weight:bold;">Register</a>
			</p>`, html.EscapeString(event.RegistrationURL))
	}

	athens, _ := time.LoadLocation("Europe/Athens")
	dateStr := event.Date.In(athens).Format("Monday, 2 January 2006 · 15:04")
	return fmt.Sprintf(`
		<div style="font-family:sans-serif;max-width:600px;margin:0 auto;background:#1a1a2e;color:#e0e0e0;padding:24px;border-radius:8px;">
			<h1 style="color:#4ecca3;">%s</h1>
			<p><strong>Format:</strong> %s</p>
			<p><strong>Date:</strong> %s</p>
			<p><strong>Location:</strong> %s</p>
			<p><strong>Entry:</strong> %s</p>
			<p>%s</p>
			%s
			<hr style="border-color:#333;">
			<p style="font-size:12px;color:#888;">You're receiving this because you subscribed to The Deranged Hermits event notifications.
			<a href="%s/unsubscribe?token=%s" style="color:#4ecca3;">Unsubscribe</a></p>
		</div>
	`, html.EscapeString(event.Title), html.EscapeString(event.Format), dateStr, loc,
		html.EscapeString(event.EntryFee), html.EscapeString(event.Description),
		register, baseURL, unsubscribeToken)
}
