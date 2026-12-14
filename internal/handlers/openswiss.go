package handlers

import (
	"context"
	"log/slog"

	"github.com/derangedhermits/website/internal/db"
	"github.com/derangedhermits/website/internal/openswiss"
)

// syncOpenswiss gives an event its registration link, creating the matching
// tournament on openswiss when there is nothing to link to yet, and keeping an
// existing one in step otherwise.
//
// It is called by both creation paths (the admin form and the JSON API) on both
// create and update, because the rule is the same everywhere:
//
//   - no registration link yet → create the tournament and adopt its URL,
//   - a link that points at our openswiss instance → push the current title,
//     description, date and location to it,
//   - anything else (an opt-out, mirroring switched off, a link to somewhere
//     else entirely) → leave it alone.
//
// Callers run this *before* writing the event, so the URL lands in the same
// INSERT or UPDATE. A returned error is advisory: the event must still be
// saved, with a blank registration link standing for "not mirrored, try
// again". The caller is responsible for telling the admin.
func syncOpenswiss(ctx context.Context, c openswiss.Client, e *db.Event) error {
	if c == nil || !c.Enabled() || e.OpenswissSkip {
		return nil
	}

	t := openswiss.Tournament{
		Name:        e.Title,
		Description: e.Description,
		Location:    e.Location,
		ScheduledAt: e.Date,
	}

	if e.RegistrationURL == "" {
		url, err := c.Create(ctx, t)
		if err != nil {
			slog.Error("Failed to create the openswiss tournament for an event",
				"title", e.Title, "error", err)
			return err
		}
		e.RegistrationURL = url
		slog.Info("Created an openswiss tournament for an event",
			"title", e.Title, "registration_url", url)
		return nil
	}

	id, ok := c.TournamentID(e.RegistrationURL)
	if !ok {
		return nil
	}
	if err := c.Update(ctx, id, t); err != nil {
		slog.Error("Failed to update the openswiss tournament for an event",
			"title", e.Title, "tournament_id", id, "error", err)
		return err
	}
	return nil
}

// mirrorFlash decorates an admin flash with the outcome of the openswiss
// mirror. The event itself was saved either way, so the wording says what is
// missing and how to fix it rather than reading as a failure.
func mirrorFlash(saved string, mirrorErr error) string {
	if mirrorErr == nil {
		return saved
	}
	return saved + ", but openswiss could not be reached — add a registration link by hand, or save again to retry"
}
