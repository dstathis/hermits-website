package handlers

import (
	"database/sql"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/derangedhermits/website/internal/db"
	"github.com/derangedhermits/website/internal/middleware"
	"github.com/derangedhermits/website/internal/notify"
)

var emailRegex = regexp.MustCompile(`^[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}$`)

// confirmationResendAfter is how long a pending subscriber must wait before the
// form will email them another confirmation link.
//
// Something has to throttle it. POST /subscribe is public and unauthenticated,
// and rate-limited only per-IP (5/min, see cmd/server/main.go), so without a
// cooldown anyone rotating IPs could use the form to mail an arbitrary address
// indefinitely. The old ON CONFLICT DO NOTHING prevented that only by accident —
// it never resent anything to anyone.
const confirmationResendAfter = 15 * time.Minute

type SubscribeHandler struct {
	DB        *sql.DB
	Templates *template.Template
	BaseURL   string
	Mailer    notify.Sender
}

func (h *SubscribeHandler) Subscribe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Checked before the honeypot: when signups are closed nothing is stored
	// either way, so the cheapest check goes first.
	enabled, err := db.SubscriptionsEnabled(h.DB)
	if err != nil {
		slog.Error("Failed to read the subscriptions setting", "error", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	if !enabled {
		h.respondClosed(w, r)
		return
	}

	// Honeypot: this field is hidden from real users via CSS, so a human never
	// fills it. Bots fill every field they find. If it's non-empty, silently
	// pretend the subscription succeeded — no row created, no email sent — so
	// the bot gets the same response as a real user and can't detect the trap.
	if strings.TrimSpace(r.FormValue("website")) != "" {
		// Logged so a false positive is detectable: "website" is a name a
		// password manager or browser autofill may plausibly fill for a real
		// person, and such a user sees a success they never got. Deliberately
		// no email, name, or honeypot value — the submission is being discarded,
		// and the first two would be an unconsented record of a real person.
		slog.Warn("subscribe honeypot triggered",
			"ip", middleware.ClientIP(r),
			"user_agent", r.UserAgent(),
		)
		h.respondSuccess(w, r, false)
		return
	}

	email := strings.TrimSpace(r.FormValue("email"))
	name := strings.TrimSpace(r.FormValue("name"))

	if email == "" {
		http.Error(w, "Email is required", http.StatusBadRequest)
		return
	}
	if len(email) > 254 {
		http.Error(w, "Email too long", http.StatusBadRequest)
		return
	}
	if !emailRegex.MatchString(email) {
		http.Error(w, "Invalid email address", http.StatusBadRequest)
		return
	}
	if len(name) > 100 {
		http.Error(w, "Name too long", http.StatusBadRequest)
		return
	}

	sub, result, err := db.UpsertSubscriber(h.DB, email, name, confirmationResendAfter)
	if err != nil {
		slog.Error("Failed to record a subscription", "error", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	switch result {
	case db.SubscribeConfirmationDue:
		// Non-blocking — don't make the visitor wait on an SMTP handshake, and
		// don't leak through timing whether the address was already known.
		go func() {
			if err := h.sendConfirmationEmail(sub); err != nil {
				slog.Error("Failed to send confirmation email", "email", sub.Email, "error", err)
			}
		}()
	case db.SubscribeConfirmationThrottled:
		// Logged with the address, unlike the honeypot trip above: this row is
		// already stored, so the log records nothing the database does not
		// already hold. A honeypot submission is discarded, which is why that
		// one deliberately keeps no address.
		slog.Info("Confirmation email suppressed by the resend cooldown",
			"email", sub.Email,
			"cooldown", confirmationResendAfter,
		)
	}

	// AlreadyExists means strictly "already confirmed". A throttled request gets
	// the ordinary "check your inbox" — accurate, since one went out minutes
	// ago, and it keeps the cooldown invisible.
	h.respondSuccess(w, r, result == db.SubscribeAlreadyConfirmed)
}

// respondSuccess renders the "check your inbox" outcome. alreadyExists selects
// the "you're already subscribed" variant. It is deliberately identical for
// real signups and honeypot-tripped bots so the two are indistinguishable.
func (h *SubscribeHandler) respondSuccess(w http.ResponseWriter, r *http.Request, alreadyExists bool) {
	data := map[string]interface{}{
		"Success":       true,
		"AlreadyExists": alreadyExists,
	}

	// If this is an HTMX or fetch request, return just the result fragment.
	// Note the template name is "subscribe_result", not the file name: the file
	// wraps its markup in {{define "subscribe_result"}}, so executing
	// "subscribe_result.html" renders the (empty) text outside that block.
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := h.Templates.ExecuteTemplate(w, "subscribe_result", data); err != nil {
			slog.Error("Failed to render subscribe result fragment", "error", err)
		}
		return
	}

	// Otherwise redirect back to the page that was submitted from, with a query
	// param the page handlers turn into a success flash.
	http.Redirect(w, r, subscribeRedirectTarget(r, "?subscribed=1"), http.StatusSeeOther)
}

// respondClosed renders the "signups are paused" outcome for a submission that
// arrives while an admin has subscriptions switched off — a stale tab, a cached
// page, or a direct POST. Visitors are told to try again later rather than
// given a silent failure.
func (h *SubscribeHandler) respondClosed(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("HX-Request") == "true" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// 200 rather than 503: htmx only swaps a 2xx body into the page, so an
		// error status would leave the visitor with no explanation at all.
		data := map[string]interface{}{"SubscriptionsClosed": true}
		if err := h.Templates.ExecuteTemplate(w, "subscribe_result", data); err != nil {
			slog.Error("Failed to render subscribe result fragment", "error", err)
		}
		return
	}

	// Back to the page that was submitted from, anchored at the subscribe
	// section so the visitor lands on the notice instead of the top of the page.
	http.Redirect(w, r, subscribeRedirectTarget(r, subscribeAnchor), http.StatusSeeOther)
}

// subscriptionsClosed reports whether the shared form partial should render the
// "paused" notice in place of the form. Errors resolve to *not* closed so a
// transient database problem doesn't make the site look shut down; POST
// /subscribe reads the setting itself and is the authority on what is accepted.
func subscriptionsClosed(database *sql.DB) bool {
	enabled, err := db.SubscriptionsEnabled(database)
	if err != nil {
		slog.Error("Failed to read the subscriptions setting", "error", err)
		return false
	}
	return !enabled
}

// subscribeReturnPaths is the allowlist of pages that render the subscribe
// form. Anything else is ignored rather than redirected to, so the form's
// return_to field can't be turned into an open redirect.
var subscribeReturnPaths = map[string]bool{
	"/":       true,
	"/events": true,
}

// subscribeAnchor is the id of the subscribe section in the shared form
// partial, used to scroll a redirected visitor to the outcome.
const subscribeAnchor = "#subscribe"

// subscribeRedirectTarget resolves the form's return_to against the allowlist
// and appends suffix — a query string or a fragment — to the result.
func subscribeRedirectTarget(r *http.Request, suffix string) string {
	if p := r.FormValue("return_to"); subscribeReturnPaths[p] {
		return p + suffix
	}
	return "/" + suffix
}

func (h *SubscribeHandler) Confirm(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	if token == "" {
		http.Error(w, "Missing token", http.StatusBadRequest)
		return
	}

	err := db.ConfirmSubscriber(h.DB, token)

	// CSRFField and SubscribeReturnTo are read by the shared subscribe form
	// partial, which this page renders too; without them it emits "<no value>"
	// and its form has no CSRF token.
	data := map[string]interface{}{
		"CSRFField":           middleware.CSRFTemplateField(r),
		"SubscribeReturnTo":   "/",
		"SubscriptionsClosed": subscriptionsClosed(h.DB),
	}
	if err != nil {
		data["ConfirmError"] = true
	} else {
		data["Confirmed"] = true
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	h.Templates.ExecuteTemplate(w, "layout", data)
}

func (h *SubscribeHandler) Unsubscribe(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	if token == "" {
		http.Error(w, "Missing token", http.StatusBadRequest)
		return
	}

	err := db.UnsubscribeByToken(h.DB, token)
	if err != nil {
		http.Error(w, "Invalid or expired token", http.StatusNotFound)
		return
	}

	data := map[string]interface{}{
		"Unsubscribed":        true,
		"CSRFField":           middleware.CSRFTemplateField(r),
		"SubscribeReturnTo":   "/",
		"SubscriptionsClosed": subscriptionsClosed(h.DB),
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	h.Templates.ExecuteTemplate(w, "layout", data)
}

func (h *SubscribeHandler) sendConfirmationEmail(sub *db.Subscriber) error {
	confirmURL := fmt.Sprintf("%s/confirm?token=%s", h.BaseURL, sub.Token)
	body := fmt.Sprintf(`
		<div style="font-family:sans-serif;max-width:600px;margin:0 auto;background:#1a1a2e;color:#e0e0e0;padding:24px;border-radius:8px;">
			<h1 style="color:#4ecca3;">Confirm Your Subscription</h1>
			<p>Hey%s! Thanks for signing up for The Deranged Hermits event notifications.</p>
			<p>Please confirm your email address by clicking the button below:</p>
			<p style="text-align:center;margin:32px 0;">
				<a href="%s" style="background:#4ecca3;color:#1a1a2e;padding:12px 24px;border-radius:6px;text-decoration:none;font-weight:bold;">Confirm Subscription</a>
			</p>
			<p style="font-size:12px;color:#888;">If you didn't subscribe, you can safely ignore this email.</p>
		</div>
	`, nameGreeting(sub.Name), confirmURL)

	return h.Mailer.Send(sub.Email, "Confirm your subscription — The Deranged Hermits", body)
}

func nameGreeting(name string) string {
	if name == "" {
		return ""
	}
	return " " + name
}
