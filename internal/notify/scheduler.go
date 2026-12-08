package notify

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/derangedhermits/website/internal/db"
)

// TickInterval is how often the scheduler looks for due announcements, and so
// also the worst-case lateness of one: an announcement due at the configured
// hour goes out within this long after it.
const TickInterval = 15 * time.Minute

// Run sweeps for due announcements until ctx is cancelled.
//
// Unlike the rate limiter's cleanup goroutine (internal/middleware/ratelimit.go),
// which is a bare for/sleep loop with no exit condition, this worker stops on
// cancellation and its caller joins it before closing the database — a sweep in
// flight would otherwise race the deferred Close in main.
func Run(ctx context.Context, database *sql.DB, mailer Sender, baseURL string, fireHour int) {
	slog.Info("Event notification scheduler started",
		"interval", TickInterval,
		"send_hour_athens", fireHour,
	)

	// Sweep immediately: a redeploy just after the send hour should not push the
	// day's announcements back by a whole interval, and a sweep that failed
	// earlier gets retried as soon as the new process is up.
	RunOnce(database, mailer, baseURL, fireHour)

	ticker := time.NewTicker(TickInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			slog.Info("Event notification scheduler stopped")
			return
		case <-ticker.C:
			RunOnce(database, mailer, baseURL, fireHour)
		}
	}
}

// RunOnce is a single sweep: claim whatever is due, announce it, and release the
// claim again if nothing got through. Exported so tests can drive a sweep
// without waiting on a ticker.
//
// There is deliberately no mailer.Enabled() pre-check here. Letting the release
// path below handle a dead mailer means the warning fires only when something
// was actually due, instead of every TickInterval forever.
func RunOnce(database *sql.DB, mailer Sender, baseURL string, fireHour int) {
	events, err := db.ClaimDueEventNotifications(database, time.Now(), fireHour)
	if err != nil {
		slog.Error("Failed to claim due event notifications", "error", err)
		return
	}

	for i := range events {
		event := &events[i]
		sent, failed, err := Subscribers(database, mailer, baseURL, event)

		// Nothing got through at all — an unconfigured or unreachable relay
		// looks exactly like this. Release the claim so a later sweep retries,
		// rather than recording an announcement that never happened.
		if err != nil || (sent == 0 && failed > 0) {
			slog.Error("Event announcement delivered to nobody; releasing it for retry",
				"event_id", event.ID,
				"title", event.Title,
				"failed", failed,
				"error", err,
			)
			if rerr := db.ReleaseEventNotification(database, event.ID); rerr != nil {
				slog.Error("Failed to release an event notification claim",
					"event_id", event.ID, "error", rerr)
			}
			continue
		}

		// sent == 0 && failed == 0 means there was nobody to tell. That is not a
		// failure, so the claim stands and the event is not retried.
		slog.Info("Announced event to subscribers",
			"event_id", event.ID,
			"title", event.Title,
			"sent", sent,
			"failed", failed,
		)
	}
}
