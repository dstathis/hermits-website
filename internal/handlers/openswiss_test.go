package handlers

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/derangedhermits/website/internal/db"
	"github.com/derangedhermits/website/internal/middleware"
	"github.com/derangedhermits/website/internal/openswiss"
)

// fakeOpenswiss stands in for a live openswiss, recording what it was asked to
// do so a test can assert the mirror happened — or did not.
type fakeOpenswiss struct {
	disabled bool
	err      error

	created []openswiss.Tournament
	updated map[int64]openswiss.Tournament
	nextID  int64
	baseURL string
}

func newFakeOpenswiss() *fakeOpenswiss {
	return &fakeOpenswiss{
		updated: map[int64]openswiss.Tournament{},
		nextID:  7,
		baseURL: "https://openswiss.test",
	}
}

func (f *fakeOpenswiss) Enabled() bool { return !f.disabled }

func (f *fakeOpenswiss) Create(_ context.Context, t openswiss.Tournament) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	f.created = append(f.created, t)
	return fmt.Sprintf("%s/tournaments/%d", f.baseURL, f.nextID), nil
}

func (f *fakeOpenswiss) Update(_ context.Context, id int64, t openswiss.Tournament) error {
	if f.err != nil {
		return f.err
	}
	f.updated[id] = t
	return nil
}

func (f *fakeOpenswiss) TournamentID(rawURL string) (int64, bool) {
	return openswiss.TournamentIDFromURL(f.baseURL, rawURL)
}

// adminWithOpenswiss builds the admin handler with a fake openswiss attached.
func adminWithOpenswiss(f *fakeOpenswiss) *AdminHandler {
	h := newAdminHandler()
	h.Openswiss = f
	return h
}

// postEventEdit submits the event form at the update route, the way an admin
// re-saving an existing event does.
func postEventEdit(t *testing.T, h *AdminHandler, id string, extra url.Values) *httptest.ResponseRecorder {
	t.Helper()
	token := getCSRFToken(t)

	form := url.Values{}
	form.Set("title", "Edited Event")
	form.Set("format", "Legacy")
	form.Set("event_date", "2027-06-01")
	form.Set("event_time", "16:00")
	form.Set("csrf_token", token)
	for k, vs := range extra {
		form[k] = vs
	}

	r := chi.NewRouter()
	r.Post("/admin/events/{id}", h.UpdateEvent)

	req := httptest.NewRequest(http.MethodPost, "/admin/events/"+id, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "csrf_token", Value: token})
	rec := httptest.NewRecorder()

	middleware.CSRF("test-secret")(r).ServeHTTP(rec, req)
	return rec
}

func TestCreateEventMirrorsToOpenswiss(t *testing.T) {
	requireDB(t)
	cleanAll(t)
	f := newFakeOpenswiss()
	h := adminWithOpenswiss(f)

	rec := postEventForm(t, h, url.Values{
		"description": {"Proxies welcome."},
		"location":    {"Dragonphoenix Inn"},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303, got %d: %s", rec.Code, rec.Body.String())
	}

	if len(f.created) != 1 {
		t.Fatalf("got %d tournaments created, want 1", len(f.created))
	}
	got := f.created[0]
	if got.Name != "Scheduled Event" || got.Description != "Proxies welcome." {
		t.Errorf("mirrored name/description = %q/%q", got.Name, got.Description)
	}
	if got.Location != "Dragonphoenix Inn" {
		t.Errorf("mirrored location = %q", got.Location)
	}
	if got.ScheduledAt.IsZero() {
		t.Error("mirrored tournament has no scheduled time")
	}

	if want := "https://openswiss.test/tournaments/7"; onlyEvent(t).RegistrationURL != want {
		t.Errorf("stored registration URL = %q, want %q", onlyEvent(t).RegistrationURL, want)
	}
}

// The event is the record that matters; an openswiss outage must not cost the
// admin their form submission.
func TestCreateEventSurvivesOpenswissFailure(t *testing.T) {
	requireDB(t)
	cleanAll(t)
	f := newFakeOpenswiss()
	f.err = fmt.Errorf("openswiss: 503 Service Unavailable")
	h := adminWithOpenswiss(f)

	rec := postEventForm(t, h, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303, got %d: %s", rec.Code, rec.Body.String())
	}

	got := onlyEvent(t)
	if got.RegistrationURL != "" {
		t.Errorf("registration URL = %q, want it left blank so a later save retries", got.RegistrationURL)
	}
	// The admin has to be told, or they would see an event with no
	// registration link and no reason why.
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, "openswiss") {
		t.Errorf("flash redirect = %q, want it to mention openswiss", loc)
	}
}

func TestCreateEventSkipsOpenswissWhenAsked(t *testing.T) {
	requireDB(t)
	cleanAll(t)
	f := newFakeOpenswiss()
	h := adminWithOpenswiss(f)

	if rec := postEventForm(t, h, url.Values{"openswiss_skip": {"1"}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303, got %d: %s", rec.Code, rec.Body.String())
	}

	if len(f.created) != 0 {
		t.Errorf("created %d tournaments, want none for an opted-out event", len(f.created))
	}
	got := onlyEvent(t)
	if got.RegistrationURL != "" {
		t.Errorf("registration URL = %q, want blank", got.RegistrationURL)
	}
	// Stored, so a later edit does not quietly create one after all.
	if !got.OpenswissSkip {
		t.Error("openswiss_skip was not stored on the event")
	}
}

func TestCreateEventKeepsAdminSuppliedRegistrationURL(t *testing.T) {
	requireDB(t)
	cleanAll(t)
	f := newFakeOpenswiss()
	h := adminWithOpenswiss(f)

	const link = "https://example.com/signup"
	if rec := postEventForm(t, h, url.Values{"registration_url": {link}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303, got %d: %s", rec.Code, rec.Body.String())
	}

	if len(f.created) != 0 {
		t.Errorf("created %d tournaments, want none when a link was supplied", len(f.created))
	}
	if got := onlyEvent(t).RegistrationURL; got != link {
		t.Errorf("registration URL = %q, want %q", got, link)
	}
}

func TestCreateEventWithoutOpenswissConfigured(t *testing.T) {
	requireDB(t)
	cleanAll(t)
	f := newFakeOpenswiss()
	f.disabled = true
	h := adminWithOpenswiss(f)

	if rec := postEventForm(t, h, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(f.created) != 0 {
		t.Errorf("created %d tournaments with mirroring disabled, want none", len(f.created))
	}
	if got := onlyEvent(t).RegistrationURL; got != "" {
		t.Errorf("registration URL = %q, want blank", got)
	}
}

func TestUpdateEventPushesDescriptionToOpenswiss(t *testing.T) {
	requireDB(t)
	cleanAll(t)
	f := newFakeOpenswiss()
	h := adminWithOpenswiss(f)

	e := &db.Event{
		Title: "Mirrored", Format: "Legacy", Date: futureDate(),
		RegistrationURL: "https://openswiss.test/tournaments/42",
	}
	if err := db.CreateEvent(testDB, e); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}

	rec := postEventEdit(t, h, e.ID, url.Values{
		"registration_url": {e.RegistrationURL},
		"description":      {"Now with a top 8."},
	})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303, got %d: %s", rec.Code, rec.Body.String())
	}

	got, ok := f.updated[42]
	if !ok {
		t.Fatalf("tournament 42 was not updated; updates = %v", f.updated)
	}
	if got.Description != "Now with a top 8." || got.Name != "Edited Event" {
		t.Errorf("pushed name/description = %q/%q", got.Name, got.Description)
	}
	if len(f.created) != 0 {
		t.Errorf("created %d tournaments on an edit, want none", len(f.created))
	}
}

// A link to anywhere else is the admin's own; this site has no business
// PATCHing it, and nothing to PATCH it with.
func TestUpdateEventLeavesForeignRegistrationURLAlone(t *testing.T) {
	requireDB(t)
	cleanAll(t)
	f := newFakeOpenswiss()
	h := adminWithOpenswiss(f)

	e := &db.Event{
		Title: "Elsewhere", Format: "Legacy", Date: futureDate(),
		RegistrationURL: "https://example.com/signup",
	}
	if err := db.CreateEvent(testDB, e); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}

	rec := postEventEdit(t, h, e.ID, url.Values{"registration_url": {e.RegistrationURL}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(f.created) != 0 || len(f.updated) != 0 {
		t.Errorf("openswiss was called for a foreign link: created=%v updated=%v", f.created, f.updated)
	}
}

// Re-saving an event whose mirror failed is the retry path the failure flash
// points the admin at.
func TestUpdateEventRetriesAFailedMirror(t *testing.T) {
	requireDB(t)
	cleanAll(t)
	f := newFakeOpenswiss()
	h := adminWithOpenswiss(f)

	e := &db.Event{Title: "Unmirrored", Format: "Legacy", Date: futureDate()}
	if err := db.CreateEvent(testDB, e); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}

	rec := postEventEdit(t, h, e.ID, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(f.created) != 1 {
		t.Fatalf("got %d tournaments created on re-save, want 1", len(f.created))
	}
	if want := "https://openswiss.test/tournaments/7"; onlyEvent(t).RegistrationURL != want {
		t.Errorf("registration URL = %q, want %q", onlyEvent(t).RegistrationURL, want)
	}
}

// An event that opted out stays opted out across edits, which is the reason
// openswiss_skip is a stored column rather than a form-only flag.
func TestUpdateEventHonoursStoredSkip(t *testing.T) {
	requireDB(t)
	cleanAll(t)
	f := newFakeOpenswiss()
	h := adminWithOpenswiss(f)

	e := &db.Event{Title: "Opted out", Format: "Legacy", Date: futureDate(), OpenswissSkip: true}
	if err := db.CreateEvent(testDB, e); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}

	rec := postEventEdit(t, h, e.ID, url.Values{"openswiss_skip": {"1"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(f.created) != 0 {
		t.Errorf("created %d tournaments for an opted-out event, want none", len(f.created))
	}
}

// --- the event form carries both fields on create and on edit ---

func TestEditEventFormPrefillsRegistrationFields(t *testing.T) {
	requireDB(t)
	cleanAll(t)
	h := newAdminHandler()

	e := &db.Event{
		Title: "Mirrored", Format: "Legacy", Date: futureDate(),
		RegistrationURL: "https://openswiss.test/tournaments/42", OpenswissSkip: true,
	}
	if err := db.CreateEvent(testDB, e); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}

	r := chi.NewRouter()
	r.Get("/admin/events/{id}/edit", h.EditEventForm)
	req := httptest.NewRequest(http.MethodGet, "/admin/events/"+e.ID+"/edit", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	body := rec.Body.String()
	for _, want := range []string{
		`name="registration_url"`,
		"https://openswiss.test/tournaments/42",
		`name="openswiss_skip"`,
	} {
		if !containsString(body, want) {
			t.Errorf("edit form is missing %q", want)
		}
	}
}

// --- the JSON API follows the same rule ---

func TestAPICreateEventMirrorsToOpenswiss(t *testing.T) {
	requireDB(t)
	cleanAll(t)
	f := newFakeOpenswiss()
	router, apiH := newAPIRouter()
	apiH.Openswiss = f

	body := `{"title":"API Event","format":"Legacy","date":"2027-06-01T16:00:00+03:00",
		"description":"Proxies welcome."}`
	req := apiRequest(http.MethodPost, "/api/events", body)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(f.created) != 1 {
		t.Fatalf("got %d tournaments created, want 1", len(f.created))
	}
	if !containsString(rec.Body.String(), "https://openswiss.test/tournaments/7") {
		t.Errorf("response does not carry the registration URL: %s", rec.Body.String())
	}
	if got := onlyEvent(t).RegistrationURL; got != "https://openswiss.test/tournaments/7" {
		t.Errorf("stored registration URL = %q", got)
	}
}

func TestAPICreateEventRespectsSkip(t *testing.T) {
	requireDB(t)
	cleanAll(t)
	f := newFakeOpenswiss()
	router, apiH := newAPIRouter()
	apiH.Openswiss = f

	body := `{"title":"API Event","date":"2027-06-01T16:00:00+03:00","openswiss_skip":true}`
	req := apiRequest(http.MethodPost, "/api/events", body)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	if len(f.created) != 0 {
		t.Errorf("created %d tournaments, want none", len(f.created))
	}
}

// A mirror failure is reported as an empty registration_url, not as a failed
// request: the event was created.
func TestAPICreateEventSurvivesOpenswissFailure(t *testing.T) {
	requireDB(t)
	cleanAll(t)
	f := newFakeOpenswiss()
	f.err = fmt.Errorf("openswiss: 403 Forbidden")
	router, apiH := newAPIRouter()
	apiH.Openswiss = f

	body := `{"title":"API Event","date":"2027-06-01T16:00:00+03:00"}`
	req := apiRequest(http.MethodPost, "/api/events", body)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := onlyEvent(t).RegistrationURL; got != "" {
		t.Errorf("registration URL = %q, want blank", got)
	}
	if !containsString(rec.Body.String(), `"registration_url":""`) {
		t.Errorf("response should carry an empty registration_url: %s", rec.Body.String())
	}
}

// Copying an event must not carry the original's registration link: the copy
// would send players to the original's tournament, and saving the copy would
// then overwrite that tournament with the copy's details.
func TestCopyEventFormDropsRegistrationURL(t *testing.T) {
	requireDB(t)
	cleanAll(t)
	h := newAdminHandler()

	e := &db.Event{
		Title: "Mirrored", Format: "Legacy", Date: futureDate(),
		RegistrationURL: "https://openswiss.test/tournaments/42",
	}
	if err := db.CreateEvent(testDB, e); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/admin/events/new?copy="+e.ID, nil)
	rec := httptest.NewRecorder()
	h.NewEventForm(rec, req)

	body := rec.Body.String()
	if !containsString(body, "Mirrored") {
		t.Fatalf("copy did not prefill from the source event: %s", body)
	}
	if containsString(body, "tournaments/42") {
		t.Error("the copy inherited the original's registration link")
	}
}

// --- with mirroring switched off, the admin panel says nothing about openswiss ---

// newEventFormBody renders the create form for a handler and returns its HTML.
func newEventFormBody(t *testing.T, h *AdminHandler) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/admin/events/new", nil)
	rec := httptest.NewRecorder()
	h.NewEventForm(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func TestEventFormHidesOpenswissWhenNotConfigured(t *testing.T) {
	requireDB(t)
	cleanAll(t)

	// No client at all, as when OPENSWISS_API_KEY is unset.
	body := newEventFormBody(t, newAdminHandler())

	if containsString(body, "openswiss") {
		t.Error("the event form mentions openswiss with mirroring switched off")
	}
	// The registration field itself stays: an admin can still link anywhere.
	if !containsString(body, `name="registration_url"`) {
		t.Error("the registration URL field disappeared along with the openswiss controls")
	}
	if containsString(body, `name="openswiss_skip"`) {
		t.Error("the opt-out checkbox is shown with nothing to opt out of")
	}
}

func TestEventFormShowsOpenswissWhenConfigured(t *testing.T) {
	requireDB(t)
	cleanAll(t)

	body := newEventFormBody(t, adminWithOpenswiss(newFakeOpenswiss()))

	for _, want := range []string{`name="registration_url"`, `name="openswiss_skip"`, "openswiss"} {
		if !containsString(body, want) {
			t.Errorf("the event form is missing %q with mirroring configured", want)
		}
	}
}

// An event that opted out keeps its opt-out through an edit made while
// mirroring is switched off, even though the checkbox is not rendered.
func TestEditFormPreservesSkipWhileOpenswissIsOff(t *testing.T) {
	requireDB(t)
	cleanAll(t)
	h := newAdminHandler()

	e := &db.Event{Title: "Opted out", Format: "Legacy", Date: futureDate(), OpenswissSkip: true}
	if err := db.CreateEvent(testDB, e); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}

	r := chi.NewRouter()
	r.Get("/admin/events/{id}/edit", h.EditEventForm)
	req := httptest.NewRequest(http.MethodGet, "/admin/events/"+e.ID+"/edit", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	body := rec.Body.String()
	if containsString(body, "openswiss.dev") {
		t.Error("the edit form advertises openswiss with mirroring switched off")
	}
	if !containsString(body, `name="openswiss_skip" value="1"`) {
		t.Errorf("the stored opt-out is not carried through the form: %s", body)
	}
}

func TestDashboardHidesMirrorWarningWhenOpenswissIsOff(t *testing.T) {
	requireDB(t)
	cleanAll(t)

	if err := db.CreateEvent(testDB, &db.Event{
		Title: "Unmirrored", Format: "Legacy", Date: futureDate(),
	}); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}

	// Off: a blank registration link is just blank, not a failure to flag.
	rec := httptest.NewRecorder()
	newAdminHandler().Dashboard(rec, httptest.NewRequest(http.MethodGet, "/admin", nil))
	if containsString(rec.Body.String(), "⚠") {
		t.Error("the dashboard warns about a missing tournament with mirroring switched off")
	}

	// On: the same event is a mirror that needs retrying.
	rec = httptest.NewRecorder()
	adminWithOpenswiss(newFakeOpenswiss()).Dashboard(rec, httptest.NewRequest(http.MethodGet, "/admin", nil))
	if !containsString(rec.Body.String(), "⚠") {
		t.Error("the dashboard does not flag an event with no openswiss tournament")
	}
}
