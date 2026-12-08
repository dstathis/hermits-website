package handlers

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/derangedhermits/website/internal/config"
	"github.com/derangedhermits/website/internal/db"
	"github.com/derangedhermits/website/internal/mail"
	"github.com/derangedhermits/website/internal/middleware"
)

func TestSubscribe_Success(t *testing.T) {
	requireDB(t)
	cleanAll(t)
	tmpl := parsePage("home.html", "subscribe_result.html")
	cfg := &config.Config{}
	mailer := mail.New(cfg)

	h := &SubscribeHandler{DB: testDB, Templates: tmpl, BaseURL: "http://localhost", Mailer: mailer}

	// Get a CSRF token first
	token := getCSRFToken(t)

	form := url.Values{}
	form.Set("email", "sub@example.com")
	form.Set("name", "Tester")
	form.Set("csrf_token", token)

	req := httptest.NewRequest(http.MethodPost, "/subscribe", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: token})
	rec := httptest.NewRecorder()

	handler := middleware.CSRF("test-secret")(http.HandlerFunc(h.Subscribe))
	handler.ServeHTTP(rec, req)

	// Should redirect
	if rec.Code != http.StatusSeeOther {
		t.Errorf("expected 303, got %d: %s", rec.Code, rec.Body.String())
	}

	// The row must actually exist. Without this, a handler that never inserted
	// anything would satisfy both this test and TestSubscribe_Honeypot.
	subs, err := db.GetAllSubscribers(testDB)
	if err != nil {
		t.Fatalf("GetAllSubscribers: %v", err)
	}
	if len(subs) != 1 {
		t.Fatalf("expected exactly 1 subscriber, got %d", len(subs))
	}
	if subs[0].Email != "sub@example.com" {
		t.Errorf("expected email sub@example.com, got %q", subs[0].Email)
	}
	if subs[0].Name != "Tester" {
		t.Errorf("expected name Tester, got %q", subs[0].Name)
	}
	if subs[0].Confirmed {
		t.Error("new subscriber should not be confirmed before double opt-in")
	}
	if subs[0].Token == "" {
		t.Error("subscriber needs a token, or the confirmation link is unusable")
	}
}

func TestSubscribe_Honeypot(t *testing.T) {
	requireDB(t)
	cleanAll(t)
	tmpl := parsePage("home.html", "subscribe_result.html")
	cfg := &config.Config{}
	mailer := mail.New(cfg)

	h := &SubscribeHandler{DB: testDB, Templates: tmpl, BaseURL: "http://localhost", Mailer: mailer}

	token := getCSRFToken(t)

	form := url.Values{}
	form.Set("email", "bot@example.com")
	form.Set("name", "Bot")
	form.Set("website", "http://spam.example") // honeypot filled → looks like a bot
	form.Set("csrf_token", token)

	req := httptest.NewRequest(http.MethodPost, "/subscribe", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: token})
	rec := httptest.NewRecorder()

	handler := middleware.CSRF("test-secret")(http.HandlerFunc(h.Subscribe))
	handler.ServeHTTP(rec, req)

	// Response is indistinguishable from a real success...
	if rec.Code != http.StatusSeeOther {
		t.Errorf("expected 303, got %d: %s", rec.Code, rec.Body.String())
	}

	// ...but no subscriber row was created.
	subs, err := db.GetAllSubscribers(testDB)
	if err != nil {
		t.Fatalf("GetAllSubscribers: %v", err)
	}
	if len(subs) != 0 {
		t.Errorf("expected no subscribers created for honeypot submission, got %d", len(subs))
	}

	// Positive control: the same request WITHOUT the honeypot filled must be
	// stored. This is what makes the assertion above load-bearing — otherwise a
	// handler that inserted nothing at all would pass. The CSRF token is a
	// signed value, so it can be reused for a second request.
	form = url.Values{}
	form.Set("email", "human@example.com")
	form.Set("name", "Human")
	form.Set("csrf_token", token)

	req = httptest.NewRequest(http.MethodPost, "/subscribe", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: token})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("control request: expected 303, got %d: %s", rec.Code, rec.Body.String())
	}

	subs, err = db.GetAllSubscribers(testDB)
	if err != nil {
		t.Fatalf("GetAllSubscribers: %v", err)
	}
	if len(subs) != 1 {
		t.Fatalf("expected exactly 1 subscriber after the control request, got %d", len(subs))
	}
	// Proves it was the control that was stored and the honeypot submission
	// that was dropped, rather than the other way around.
	if subs[0].Email != "human@example.com" {
		t.Errorf("expected the non-honeypot submission to be stored, got %q", subs[0].Email)
	}
}

func TestSubscribe_MissingEmail(t *testing.T) {
	requireDB(t)
	cleanAll(t)
	tmpl := parsePage("home.html", "subscribe_result.html")
	cfg := &config.Config{}
	mailer := mail.New(cfg)

	h := &SubscribeHandler{DB: testDB, Templates: tmpl, BaseURL: "http://localhost", Mailer: mailer}

	token := getCSRFToken(t)

	form := url.Values{}
	form.Set("name", "Tester")
	form.Set("csrf_token", token)

	req := httptest.NewRequest(http.MethodPost, "/subscribe", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: token})
	rec := httptest.NewRecorder()

	handler := middleware.CSRF("test-secret")(http.HandlerFunc(h.Subscribe))
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rec.Code)
	}
}

func TestSubscribe_InvalidEmail(t *testing.T) {
	requireDB(t)
	cleanAll(t)
	tmpl := parsePage("home.html", "subscribe_result.html")
	cfg := &config.Config{}
	mailer := mail.New(cfg)

	h := &SubscribeHandler{DB: testDB, Templates: tmpl, BaseURL: "http://localhost", Mailer: mailer}

	token := getCSRFToken(t)

	form := url.Values{}
	form.Set("email", "not-an-email")
	form.Set("csrf_token", token)

	req := httptest.NewRequest(http.MethodPost, "/subscribe", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: token})
	rec := httptest.NewRecorder()

	handler := middleware.CSRF("test-secret")(http.HandlerFunc(h.Subscribe))
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rec.Code)
	}
}

func TestConfirm(t *testing.T) {
	requireDB(t)
	cleanAll(t)
	tmpl := parsePage("home.html", "subscribe_result.html")
	cfg := &config.Config{}
	mailer := mail.New(cfg)

	h := &SubscribeHandler{DB: testDB, Templates: tmpl, BaseURL: "http://localhost", Mailer: mailer}

	sub, _, _ := db.UpsertSubscriber(testDB, "confirm-test@example.com", "", 0)

	handler := middleware.CSRF("test-secret")(http.HandlerFunc(h.Confirm))
	req := httptest.NewRequest(http.MethodGet, "/confirm?token="+sub.Token, nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rec.Code)
	}
}

func TestConfirm_BadToken(t *testing.T) {
	requireDB(t)
	tmpl := parsePage("home.html", "subscribe_result.html")
	cfg := &config.Config{}
	mailer := mail.New(cfg)

	h := &SubscribeHandler{DB: testDB, Templates: tmpl, BaseURL: "http://localhost", Mailer: mailer}

	handler := middleware.CSRF("test-secret")(http.HandlerFunc(h.Confirm))
	req := httptest.NewRequest(http.MethodGet, "/confirm?token=bad-token", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("expected 200 (with error flash), got %d", rec.Code)
	}
}

func TestConfirm_MissingToken(t *testing.T) {
	requireDB(t)
	tmpl := parsePage("home.html", "subscribe_result.html")
	cfg := &config.Config{}
	mailer := mail.New(cfg)

	h := &SubscribeHandler{DB: testDB, Templates: tmpl, BaseURL: "http://localhost", Mailer: mailer}

	req := httptest.NewRequest(http.MethodGet, "/confirm", nil)
	rec := httptest.NewRecorder()
	h.Confirm(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected 400, got %d", rec.Code)
	}
}

func TestUnsubscribe(t *testing.T) {
	requireDB(t)
	cleanAll(t)
	tmpl := parsePage("home.html", "subscribe_result.html")
	cfg := &config.Config{}
	mailer := mail.New(cfg)

	h := &SubscribeHandler{DB: testDB, Templates: tmpl, BaseURL: "http://localhost", Mailer: mailer}

	sub, _, err := db.UpsertSubscriber(testDB, "unsub-test@example.com", "", 0)
	if err != nil {
		t.Fatalf("UpsertSubscriber: %v", err)
	}
	if err := db.ConfirmSubscriber(testDB, sub.Token); err != nil {
		t.Fatalf("ConfirmSubscriber: %v", err)
	}

	handler := middleware.CSRF("test-secret")(http.HandlerFunc(h.Unsubscribe))
	req := httptest.NewRequest(http.MethodGet, "/unsubscribe?token="+sub.Token, nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rec.Code)
	}

	// Gone, not flagged unconfirmed.
	subs, err := db.GetAllSubscribers(testDB)
	if err != nil {
		t.Fatalf("GetAllSubscribers: %v", err)
	}
	for _, existing := range subs {
		if existing.Email == "unsub-test@example.com" {
			t.Error("the subscriber row survived unsubscribe")
		}
	}

	// Second click: the row is gone, so there is nothing to match. 404 is the
	// deliberate outcome, not an accident — prefetchers and double-clicks will
	// hit this.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/unsubscribe?token="+sub.Token, nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("second unsubscribe gave %d, want 404", rec.Code)
	}
}

func TestUnsubscribe_BadToken(t *testing.T) {
	requireDB(t)
	tmpl := parsePage("home.html", "subscribe_result.html")
	cfg := &config.Config{}
	mailer := mail.New(cfg)

	h := &SubscribeHandler{DB: testDB, Templates: tmpl, BaseURL: "http://localhost", Mailer: mailer}

	req := httptest.NewRequest(http.MethodGet, "/unsubscribe?token=invalid", nil)
	rec := httptest.NewRecorder()
	h.Unsubscribe(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Errorf("expected 404, got %d", rec.Code)
	}
}

// --- Helpers ---

func futureDate() time.Time {
	return time.Now().Add(48 * time.Hour)
}

func containsString(body, substr string) bool {
	return strings.Contains(body, substr)
}

func getCSRFToken(t *testing.T) string {
	t.Helper()
	// Use CSRF middleware on a dummy GET to get a token
	var token string
	handler := middleware.CSRF("test-secret")(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token = middleware.CSRFToken(r)
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if token == "" {
		t.Fatal("failed to get CSRF token")
	}
	return token
}

// TestSubscribeFormHoneypotOnEveryPage guards the gap that shipped once: the
// honeypot was live on the home page but absent from the events page, which
// posts to the same endpoint. Any page rendering a subscribe form must carry it.
//
// Asserting on class="hp-field" is the load-bearing part — it is the only thing
// tying the decoy to the CSS that hides it, so without it someone could rename
// the class, leave a visible "Website" box that silently eats signups, and stay
// green.
func TestSubscribeFormHoneypotOnEveryPage(t *testing.T) {
	requireDB(t)
	cleanAll(t)

	cases := []struct {
		name    string
		path    string
		handler http.Handler
	}{
		{
			name:    "home",
			path:    "/",
			handler: http.HandlerFunc((&HomeHandler{DB: testDB, Templates: parsePage("home.html")}).ServeHTTP),
		},
		{
			name:    "events",
			path:    "/events",
			handler: http.HandlerFunc((&EventsHandler{DB: testDB, Templates: parsePage("events.html")}).List),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// CSRF wrapper so the form's {{.CSRFField}} is populated.
			handler := middleware.CSRF("test-secret")(tc.handler)
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			for _, want := range []string{`name="website"`, `class="hp-field"`, `tabindex="-1"`} {
				if !strings.Contains(body, want) {
					t.Errorf("%s page is missing honeypot marker %s", tc.path, want)
				}
			}
			if strings.Contains(body, "<no value>") {
				t.Errorf("%s page rendered <no value>; a template key is missing from its data map", tc.path)
			}
		})
	}
}

// TestHoneypotCSSExists catches the other half of the same failure: the
// template keeps the decoy but the rule that hides it gets tidied away.
func TestHoneypotCSSExists(t *testing.T) {
	css, err := os.ReadFile(filepath.Join("..", "..", "static", "style.css"))
	if err != nil {
		t.Fatalf("read style.css: %v", err)
	}
	for _, want := range []string{".hp-field", "left: -9999px"} {
		if !strings.Contains(string(css), want) {
			t.Errorf("style.css is missing %q; the honeypot field would be visible to real users", want)
		}
	}
}

func TestSubscribe_RedirectTarget(t *testing.T) {
	requireDB(t)

	cases := []struct {
		name     string
		returnTo string
		want     string
	}{
		{"no return_to", "", "/?subscribed=1"},
		{"home", "/", "/?subscribed=1"},
		{"events keeps you on events", "/events", "/events?subscribed=1"},
		{"absolute URL is not an open redirect", "https://evil.example", "/?subscribed=1"},
		{"scheme-relative URL is not an open redirect", "//evil.example", "/?subscribed=1"},
		{"arbitrary path is ignored", "/admin", "/?subscribed=1"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cleanAll(t)
			tmpl := parsePage("home.html")
			h := &SubscribeHandler{DB: testDB, Templates: tmpl, BaseURL: "http://localhost", Mailer: mail.New(&config.Config{})}
			token := getCSRFToken(t)

			form := url.Values{}
			form.Set("email", "redirect@example.com")
			form.Set("csrf_token", token)
			if tc.returnTo != "" {
				form.Set("return_to", tc.returnTo)
			}

			req := httptest.NewRequest(http.MethodPost, "/subscribe", strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.AddCookie(&http.Cookie{Name: "csrf_token", Value: token})
			rec := httptest.NewRecorder()

			middleware.CSRF("test-secret")(http.HandlerFunc(h.Subscribe)).ServeHTTP(rec, req)

			if rec.Code != http.StatusSeeOther {
				t.Fatalf("expected 303, got %d: %s", rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("Location"); got != tc.want {
				t.Errorf("return_to=%q: expected Location %q, got %q", tc.returnTo, tc.want, got)
			}
		})
	}
}

// TestSubscribe_SuccessFlash covers the round trip: the redirect's query param
// has to actually render something, or a successful signup gives no feedback.
func TestSubscribe_SuccessFlash(t *testing.T) {
	requireDB(t)
	cleanAll(t)

	const flash = "Check your inbox"

	cases := []struct {
		name    string
		path    string
		handler http.Handler
	}{
		{"home", "/", http.HandlerFunc((&HomeHandler{DB: testDB, Templates: parsePage("home.html")}).ServeHTTP)},
		{"events", "/events", http.HandlerFunc((&EventsHandler{DB: testDB, Templates: parsePage("events.html")}).List)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler := middleware.CSRF("test-secret")(tc.handler)

			req := httptest.NewRequest(http.MethodGet, tc.path+"?subscribed=1", nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if !strings.Contains(rec.Body.String(), flash) {
				t.Errorf("%s?subscribed=1 should show %q", tc.path, flash)
			}

			req = httptest.NewRequest(http.MethodGet, tc.path, nil)
			rec = httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if strings.Contains(rec.Body.String(), flash) {
				t.Errorf("%s without the query param must not show %q", tc.path, flash)
			}
		})
	}
}

// TestSubscribe_HoneypotLogsWithoutLeakingEmail pins both halves of the logging
// decision: a trip must be visible (so autofill false positives are
// detectable), and it must not record the submitter's identity.
func TestSubscribe_HoneypotLogsWithoutLeakingEmail(t *testing.T) {
	requireDB(t)
	cleanAll(t)

	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	defer slog.SetDefault(prev)

	tmpl := parsePage("home.html")
	h := &SubscribeHandler{DB: testDB, Templates: tmpl, BaseURL: "http://localhost", Mailer: mail.New(&config.Config{})}
	token := getCSRFToken(t)

	const (
		email        = "someone@gmail.com"
		honeypotJunk = "http://spam.example"
	)

	form := url.Values{}
	form.Set("email", email)
	form.Set("name", "Victim Name")
	form.Set("website", honeypotJunk)
	form.Set("csrf_token", token)

	req := httptest.NewRequest(http.MethodPost, "/subscribe", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "spambot/1.0")
	req.RemoteAddr = "203.0.113.7:4321"
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: token})
	rec := httptest.NewRecorder()

	middleware.CSRF("test-secret")(http.HandlerFunc(h.Subscribe)).ServeHTTP(rec, req)

	logged := buf.String()
	if !strings.Contains(logged, "subscribe honeypot triggered") {
		t.Errorf("honeypot trip was not logged; a false positive would be invisible. got: %s", logged)
	}
	if !strings.Contains(logged, "203.0.113.7") {
		t.Errorf("expected the client IP in the log line, got: %s", logged)
	}
	if !strings.Contains(logged, "spambot/1.0") {
		t.Errorf("expected the user agent in the log line, got: %s", logged)
	}
	// The valuable half: these stop a later "log the whole form for debugging"
	// from quietly becoming a privacy regression.
	if strings.Contains(logged, email) {
		t.Errorf("log leaked the submitted email address: %s", logged)
	}
	if strings.Contains(logged, "Victim Name") {
		t.Errorf("log leaked the submitted name: %s", logged)
	}
	if strings.Contains(logged, honeypotJunk) {
		t.Errorf("log leaked the attacker-controlled honeypot value: %s", logged)
	}
}

// TestSubscribe_EmptyHoneypotIsNormal confirms the TrimSpace guard doesn't
// reject real browsers, which always post the decoy field as an empty value.
func TestSubscribe_EmptyHoneypotIsNormal(t *testing.T) {
	requireDB(t)
	cleanAll(t)

	tmpl := parsePage("home.html")
	h := &SubscribeHandler{DB: testDB, Templates: tmpl, BaseURL: "http://localhost", Mailer: mail.New(&config.Config{})}
	token := getCSRFToken(t)

	form := url.Values{}
	form.Set("email", "browser@example.com")
	form.Set("website", "   ") // whitespace only, as a stray autofill might send
	form.Set("csrf_token", token)

	req := httptest.NewRequest(http.MethodPost, "/subscribe", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: token})
	rec := httptest.NewRecorder()

	middleware.CSRF("test-secret")(http.HandlerFunc(h.Subscribe)).ServeHTTP(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303, got %d", rec.Code)
	}
	subs, err := db.GetAllSubscribers(testDB)
	if err != nil {
		t.Fatalf("GetAllSubscribers: %v", err)
	}
	if len(subs) != 1 {
		t.Fatalf("an empty honeypot field must be treated as a normal signup, got %d subscribers", len(subs))
	}
}

// TestSubscribe_Disabled is the point of the kill switch: while an admin has
// signups paused, a POST must create nothing. The re-enabled control at the end
// is what keeps the negative assertion load-bearing — without it, a handler
// that never inserted anything at all would pass.
func TestSubscribe_Disabled(t *testing.T) {
	requireDB(t)
	cleanAll(t)

	tmpl := parsePage("home.html", "subscribe_result.html")
	h := &SubscribeHandler{DB: testDB, Templates: tmpl, BaseURL: "http://localhost", Mailer: mail.New(&config.Config{})}
	handler := middleware.CSRF("test-secret")(http.HandlerFunc(h.Subscribe))
	token := getCSRFToken(t)

	if err := db.SetSubscriptionsEnabled(testDB, false); err != nil {
		t.Fatalf("SetSubscriptionsEnabled: %v", err)
	}

	form := url.Values{}
	form.Set("email", "spammer@example.com")
	form.Set("return_to", "/events")
	form.Set("csrf_token", token)

	req := httptest.NewRequest(http.MethodPost, "/subscribe", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: token})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303, got %d: %s", rec.Code, rec.Body.String())
	}
	// Back to the submitting page, anchored at the notice that explains why.
	if got := rec.Header().Get("Location"); got != "/events#subscribe" {
		t.Errorf("expected Location /events#subscribe, got %q", got)
	}

	subs, err := db.GetAllSubscribers(testDB)
	if err != nil {
		t.Fatalf("GetAllSubscribers: %v", err)
	}
	if len(subs) != 0 {
		t.Fatalf("expected no subscriber rows while signups are paused, got %d", len(subs))
	}

	// Control: the same request once signups are reopened must be stored.
	if err := db.SetSubscriptionsEnabled(testDB, true); err != nil {
		t.Fatalf("SetSubscriptionsEnabled: %v", err)
	}

	req = httptest.NewRequest(http.MethodPost, "/subscribe", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: token})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("control request: expected 303, got %d: %s", rec.Code, rec.Body.String())
	}
	subs, err = db.GetAllSubscribers(testDB)
	if err != nil {
		t.Fatalf("GetAllSubscribers: %v", err)
	}
	if len(subs) != 1 || subs[0].Email != "spammer@example.com" {
		t.Fatalf("expected the control signup to be stored, got %d rows", len(subs))
	}
}

// TestSubscribe_DisabledHidesFormEverywhere checks the other half: every page
// rendering the shared partial swaps the form for an explanation, so nobody
// fills in a form that would be turned away. It mirrors
// TestSubscribeFormHoneypotOnEveryPage, which guards the same
// "one page forgot" failure for the honeypot.
func TestSubscribe_DisabledHidesFormEverywhere(t *testing.T) {
	requireDB(t)
	cleanAll(t)

	if err := db.SetSubscriptionsEnabled(testDB, false); err != nil {
		t.Fatalf("SetSubscriptionsEnabled: %v", err)
	}

	// A row per case, not one shared between them: unsubscribe now deletes, so
	// a shared row would make these subtests order-dependent and break under
	// -run selection.
	confirmSub, _, err := db.UpsertSubscriber(testDB, "confirm-while-paused@example.com", "", 0)
	if err != nil {
		t.Fatalf("UpsertSubscriber: %v", err)
	}
	unsubSub, _, err := db.UpsertSubscriber(testDB, "unsub-while-paused@example.com", "", 0)
	if err != nil {
		t.Fatalf("UpsertSubscriber: %v", err)
	}

	subH := &SubscribeHandler{
		DB:        testDB,
		Templates: parsePage("home.html"),
		BaseURL:   "http://localhost",
		Mailer:    mail.New(&config.Config{}),
	}

	cases := []struct {
		name    string
		path    string
		handler http.Handler
	}{
		{"home", "/", http.HandlerFunc((&HomeHandler{DB: testDB, Templates: parsePage("home.html")}).ServeHTTP)},
		{"events", "/events", http.HandlerFunc((&EventsHandler{DB: testDB, Templates: parsePage("events.html")}).List)},
		// These two render the home layout, so they carry the form as well.
		{"confirm", "/confirm?token=" + confirmSub.Token, http.HandlerFunc(subH.Confirm)},
		{"unsubscribe", "/unsubscribe?token=" + unsubSub.Token, http.HandlerFunc(subH.Unsubscribe)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler := middleware.CSRF("test-secret")(tc.handler)
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			if !containsString(body, "temporarily paused") {
				t.Errorf("%s should explain that subscriptions are paused", tc.path)
			}
			if !containsString(body, "try again later") {
				t.Errorf("%s should tell the visitor to try again later", tc.path)
			}
			// The form itself has to be gone, not merely captioned.
			if containsString(body, `action="/subscribe"`) {
				t.Errorf("%s still renders the subscribe form while signups are paused", tc.path)
			}
			if containsString(body, "<no value>") {
				t.Errorf("%s rendered <no value>; a template key is missing from its data map", tc.path)
			}
		})
	}
}

// TestSubscribe_DisabledHTMXFragment pins the status code: htmx only swaps a
// 2xx body into the page, so returning 503 here would leave the visitor with no
// explanation at all.
func TestSubscribe_DisabledHTMXFragment(t *testing.T) {
	requireDB(t)
	cleanAll(t)

	if err := db.SetSubscriptionsEnabled(testDB, false); err != nil {
		t.Fatalf("SetSubscriptionsEnabled: %v", err)
	}

	tmpl := parsePage("home.html", "subscribe_result.html")
	h := &SubscribeHandler{DB: testDB, Templates: tmpl, BaseURL: "http://localhost", Mailer: mail.New(&config.Config{})}
	token := getCSRFToken(t)

	form := url.Values{}
	form.Set("email", "htmx@example.com")
	form.Set("csrf_token", token)

	req := httptest.NewRequest(http.MethodPost, "/subscribe", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: token})
	rec := httptest.NewRecorder()

	middleware.CSRF("test-secret")(http.HandlerFunc(h.Subscribe)).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 so htmx swaps the explanation in, got %d", rec.Code)
	}
	if !containsString(rec.Body.String(), "temporarily paused") {
		t.Errorf("fragment should explain the pause, got: %s", rec.Body.String())
	}
}

// --- Confirmation resend ---

// recordingSender captures what the handler would have mailed. The Mailer field
// is a notify.Sender interface, so these tests can finally assert on delivery
// rather than running against a permanently-disabled mail.Mailer.
type recordingSender struct {
	mu   sync.Mutex
	sent []string
}

func (r *recordingSender) Enabled() bool { return true }

func (r *recordingSender) Send(to, subject, htmlBody string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sent = append(r.sent, to)
	return nil
}

func (r *recordingSender) recipients() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.sent...)
}

// postSubscribe submits the form through the CSRF middleware and waits briefly,
// because the confirmation email is sent from a goroutine.
func postSubscribe(t *testing.T, h *SubscribeHandler, email string) *httptest.ResponseRecorder {
	t.Helper()
	token := getCSRFToken(t)

	form := url.Values{}
	form.Set("email", email)
	form.Set("csrf_token", token)

	req := httptest.NewRequest(http.MethodPost, "/subscribe", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true") // render the fragment so the copy is assertable
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: token})
	rec := httptest.NewRecorder()

	sender := h.Mailer.(*recordingSender)
	before := len(sender.recipients())

	middleware.CSRF("test-secret")(http.HandlerFunc(h.Subscribe)).ServeHTTP(rec, req)

	// The send is deliberately off the request path, so wait for the goroutine.
	// Polling for growth past the pre-request count — rather than for any mail
	// at all — is what lets a test assert that *no* additional email was sent:
	// that case waits out the whole window instead of returning immediately
	// because an earlier email is already recorded.
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if len(sender.recipients()) > before {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	return rec
}

func newRecordingSubscribeHandler(sender *recordingSender) *SubscribeHandler {
	return &SubscribeHandler{
		DB:        testDB,
		Templates: parsePage("home.html", "subscribe_result.html"),
		BaseURL:   "http://localhost",
		Mailer:    sender,
	}
}

// The dead end this fixes: a pending row used to short-circuit on ON CONFLICT DO
// NOTHING, so a person whose first confirmation email went astray was told they
// were already subscribed and never got another one.
func TestSubscribe_ResendsConfirmationToPendingSubscriber(t *testing.T) {
	requireDB(t)
	cleanAll(t)

	existing, _, err := db.UpsertSubscriber(testDB, "pending@example.com", "", 0)
	if err != nil {
		t.Fatalf("UpsertSubscriber: %v", err)
	}
	// Put the row out of its cooldown so the handler is allowed to resend.
	if _, err := testDB.Exec(
		`UPDATE subscribers SET confirmation_sent_at = now() - interval '1 hour' WHERE id = $1`,
		existing.ID); err != nil {
		t.Fatalf("backdate confirmation_sent_at: %v", err)
	}

	sender := &recordingSender{}
	rec := postSubscribe(t, newRecordingSubscribeHandler(sender), "pending@example.com")

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := sender.recipients(); len(got) != 1 || got[0] != "pending@example.com" {
		t.Errorf("mail went to %v, want one confirmation to pending@example.com", got)
	}
	// Not the "already subscribed" dead end any more.
	if containsString(rec.Body.String(), "already subscribed") {
		t.Error("a pending subscriber was told they are already subscribed")
	}
	if !containsString(rec.Body.String(), "Check your inbox") {
		t.Error("expected the check-your-inbox message")
	}
	// Still exactly one row — a resend must not duplicate the subscriber.
	subs, err := db.GetAllSubscribers(testDB)
	if err != nil {
		t.Fatalf("GetAllSubscribers: %v", err)
	}
	if len(subs) != 1 {
		t.Errorf("got %d subscriber rows, want 1", len(subs))
	}
}

// Without a cooldown, POST /subscribe would be an email-bombing amplifier: it is
// public, unauthenticated, and rate-limited only per IP.
func TestSubscribe_ThrottlesRepeatedConfirmations(t *testing.T) {
	requireDB(t)
	cleanAll(t)

	sender := &recordingSender{}
	h := newRecordingSubscribeHandler(sender)

	// First request creates the row and sends one confirmation.
	postSubscribe(t, h, "eager@example.com")
	if got := sender.recipients(); len(got) != 1 {
		t.Fatalf("first request mailed %v, want exactly one", got)
	}

	// Immediately again: inside the cooldown, so no second email.
	rec := postSubscribe(t, h, "eager@example.com")
	if got := sender.recipients(); len(got) != 1 {
		t.Errorf("second request mailed %v, want no additional email", got)
	}
	// The visitor must not be able to tell: same successful message.
	if !containsString(rec.Body.String(), "Check your inbox") {
		t.Errorf("throttled request should still read as success, got: %s", rec.Body.String())
	}
}

func TestSubscribe_ConfirmedSubscriberGetsNoEmail(t *testing.T) {
	requireDB(t)
	cleanAll(t)

	existing, _, err := db.UpsertSubscriber(testDB, "member@example.com", "", 0)
	if err != nil {
		t.Fatalf("UpsertSubscriber: %v", err)
	}
	if err := db.ConfirmSubscriber(testDB, existing.Token); err != nil {
		t.Fatalf("ConfirmSubscriber: %v", err)
	}

	sender := &recordingSender{}
	rec := postSubscribe(t, newRecordingSubscribeHandler(sender), "member@example.com")

	if got := sender.recipients(); len(got) != 0 {
		t.Errorf("mailed %v, want nothing for an already-confirmed address", got)
	}
	if !containsString(rec.Body.String(), "already subscribed") {
		t.Errorf("expected the already-subscribed message, got: %s", rec.Body.String())
	}
}

// Unsubscribing frees the email, so someone who left — or was unsubscribed by a
// link prefetcher — can sign up again through the form.
func TestSubscribe_AfterUnsubscribeWorksAgain(t *testing.T) {
	requireDB(t)
	cleanAll(t)

	first, _, err := db.UpsertSubscriber(testDB, "returning@example.com", "", 0)
	if err != nil {
		t.Fatalf("UpsertSubscriber: %v", err)
	}
	if err := db.ConfirmSubscriber(testDB, first.Token); err != nil {
		t.Fatalf("ConfirmSubscriber: %v", err)
	}
	if err := db.UnsubscribeByToken(testDB, first.Token); err != nil {
		t.Fatalf("UnsubscribeByToken: %v", err)
	}

	sender := &recordingSender{}
	rec := postSubscribe(t, newRecordingSubscribeHandler(sender), "returning@example.com")

	if got := sender.recipients(); len(got) != 1 || got[0] != "returning@example.com" {
		t.Errorf("mail went to %v, want a fresh confirmation", got)
	}
	if containsString(rec.Body.String(), "already subscribed") {
		t.Error("a returning subscriber was turned away as already subscribed")
	}
}
