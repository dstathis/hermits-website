package notify

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/lib/pq"

	"github.com/derangedhermits/website/internal/db"
)

var testDB *sql.DB

// TestMain mirrors the other packages': connect when TEST_DATABASE_URL is set,
// otherwise leave testDB nil so each DB-backed test reports an explicit SKIP
// rather than the package printing "ok" having run nothing.
func TestMain(m *testing.M) {
	if dbURL := os.Getenv("TEST_DATABASE_URL"); dbURL != "" {
		var err error
		testDB, err = sql.Open("postgres", dbURL)
		if err != nil {
			log.Fatalf("Failed to open test database: %v", err)
		}

		for i := 0; i < 30; i++ {
			if err := testDB.Ping(); err == nil {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		if err := testDB.Ping(); err != nil {
			log.Fatalf("Failed to connect to test database: %v", err)
		}

		if err := db.ApplyIdempotentMigrations(testDB, filepath.Join("..", "..", "migrations")); err != nil {
			log.Fatalf("Failed to migrate the test database: %v", err)
		}
	} else {
		fmt.Println("TEST_DATABASE_URL not set; database-backed tests will be skipped (run `make test`)")
	}

	code := m.Run()
	if testDB != nil {
		testDB.Close()
	}
	os.Exit(code)
}

func requireDB(t *testing.T) {
	t.Helper()
	if testDB == nil {
		t.Skip("TEST_DATABASE_URL not set; skipping database-backed test")
	}
}

func clean(t *testing.T) {
	t.Helper()
	for _, table := range []string{"subscribers", "events"} {
		if _, err := testDB.Exec("DELETE FROM " + table); err != nil {
			t.Fatalf("Failed to clean %s: %v", table, err)
		}
	}
}

// fakeSender records what would have been sent instead of talking to an SMTP
// server, which is the whole reason Sender is an interface.
type fakeSender struct {
	enabled bool
	sent    []string
	failOn  map[string]bool
}

func (f *fakeSender) Enabled() bool { return f.enabled }

func (f *fakeSender) Send(to, subject, htmlBody string) error {
	if !f.enabled {
		return fmt.Errorf("SMTP not configured")
	}
	if f.failOn[to] {
		return fmt.Errorf("relay rejected %s", to)
	}
	f.sent = append(f.sent, to)
	return nil
}

// confirmedSub creates a subscriber and confirms them, the state the notify
// path actually selects on.
func confirmedSub(t *testing.T, email string) {
	t.Helper()
	sub, _, err := db.UpsertSubscriber(testDB, email, "", 0)
	if err != nil {
		t.Fatalf("UpsertSubscriber(%s): %v", email, err)
	}
	if err := db.ConfirmSubscriber(testDB, sub.Token); err != nil {
		t.Fatalf("ConfirmSubscriber(%s): %v", email, err)
	}
}

func TestSubscribersMailsOnlyConfirmed(t *testing.T) {
	requireDB(t)
	clean(t)

	confirmedSub(t, "yes@example.com")
	if _, _, err := db.UpsertSubscriber(testDB, "pending@example.com", "", 0); err != nil {
		t.Fatalf("UpsertSubscriber: %v", err)
	}

	event := &db.Event{Title: "Legacy Night", Date: time.Now().Add(72 * time.Hour)}
	if err := db.CreateEvent(testDB, event); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}

	sender := &fakeSender{enabled: true}
	sent, failed, err := Subscribers(testDB, sender, "http://localhost", event)
	if err != nil {
		t.Fatalf("Subscribers: %v", err)
	}
	if sent != 1 || failed != 0 {
		t.Errorf("got sent=%d failed=%d, want 1/0", sent, failed)
	}
	if len(sender.sent) != 1 || sender.sent[0] != "yes@example.com" {
		t.Errorf("mail went to %v, want only the confirmed subscriber", sender.sent)
	}
}

func TestSubscribersCountsPartialFailure(t *testing.T) {
	requireDB(t)
	clean(t)

	confirmedSub(t, "ok@example.com")
	confirmedSub(t, "broken@example.com")

	event := &db.Event{Title: "Premodern Night", Date: time.Now().Add(72 * time.Hour)}
	if err := db.CreateEvent(testDB, event); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}

	sender := &fakeSender{enabled: true, failOn: map[string]bool{"broken@example.com": true}}
	sent, failed, err := Subscribers(testDB, sender, "http://localhost", event)
	if err != nil {
		t.Fatalf("Subscribers: %v", err)
	}
	if sent != 1 || failed != 1 {
		t.Errorf("got sent=%d failed=%d, want 1/1", sent, failed)
	}
	// One bad recipient must not stop the rest of the list.
	if len(sender.sent) != 1 || sender.sent[0] != "ok@example.com" {
		t.Errorf("mail went to %v, want the working recipient", sender.sent)
	}
}

func TestRenderEventEmailCarriesUnsubscribeToken(t *testing.T) {
	event := &db.Event{
		Title:    "Legacy Night",
		Location: "Dragonphoenix Inn",
		Date:     time.Date(2027, 3, 5, 16, 0, 0, 0, time.UTC),
	}
	body := RenderEventEmail("https://derangedhermits.com", event, "tok123")

	for _, want := range []string{
		"Legacy Night",
		"https://derangedhermits.com/unsubscribe?token=tok123",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("rendered body is missing %q", want)
		}
	}
}

func TestRenderEventEmailCarriesRegistrationLink(t *testing.T) {
	event := &db.Event{
		Title:           "Legacy Night",
		Date:            time.Date(2027, 3, 5, 16, 0, 0, 0, time.UTC),
		RegistrationURL: "https://openswiss.dev/tournaments/42",
	}
	body := RenderEventEmail("https://derangedhermits.com", event, "tok123")

	if !strings.Contains(body, event.RegistrationURL) || !strings.Contains(body, ">Register<") {
		t.Errorf("rendered body is missing the register button: %s", body)
	}

	// No link, no button — rather than one pointing nowhere.
	event.RegistrationURL = ""
	if body := RenderEventEmail("https://derangedhermits.com", event, "tok123"); strings.Contains(body, ">Register<") {
		t.Error("rendered a register button for an event with no registration link")
	}
}

// Every interpolated field goes into hand-built HTML, so none of them may carry
// markup through.
func TestRenderEventEmailEscapesFields(t *testing.T) {
	event := &db.Event{
		Title:           `Legacy "Night"`,
		Description:     "<script>alert(1)</script>",
		Date:            time.Date(2027, 3, 5, 16, 0, 0, 0, time.UTC),
		RegistrationURL: `https://openswiss.dev/tournaments/42"><script>`,
	}
	body := RenderEventEmail("https://derangedhermits.com", event, "tok123")

	if strings.Contains(body, "<script>") {
		t.Errorf("unescaped markup reached the email body: %s", body)
	}
}

// --- scheduler ---

// dueEvent creates an event whose announcement window has already passed: two
// days out with a seven-day lead time. That is the "created inside its own lead
// time" case, which must count as due rather than being skipped.
func dueEvent(t *testing.T, title string) *db.Event {
	t.Helper()
	event := &db.Event{
		Title:            title,
		Date:             time.Now().Add(48 * time.Hour),
		NotifyEnabled:    true,
		NotifyDaysBefore: 7,
	}
	if err := db.CreateEvent(testDB, event); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}
	return event
}

func notifiedAt(t *testing.T, id string) sql.NullTime {
	t.Helper()
	e, err := db.GetEventByID(testDB, id)
	if err != nil || e == nil {
		t.Fatalf("GetEventByID(%s): %v", id, err)
	}
	return e.NotifiedAt
}

func TestRunOnceAnnouncesAndIsIdempotent(t *testing.T) {
	requireDB(t)
	clean(t)

	confirmedSub(t, "member@example.com")
	event := dueEvent(t, "Legacy Night")

	sender := &fakeSender{enabled: true}
	RunOnce(testDB, sender, "http://localhost", 11)

	if len(sender.sent) != 1 {
		t.Fatalf("first sweep mailed %v, want one recipient", sender.sent)
	}
	if !notifiedAt(t, event.ID).Valid {
		t.Error("notified_at is still NULL after a successful announcement")
	}

	// The claim is the same statement as the select, so a second sweep has
	// nothing left to send.
	RunOnce(testDB, sender, "http://localhost", 11)
	if len(sender.sent) != 1 {
		t.Errorf("second sweep mailed again: %v", sender.sent)
	}
}

func TestRunOnceSkipsUnarmedAndFutureEvents(t *testing.T) {
	requireDB(t)
	clean(t)

	confirmedSub(t, "member@example.com")

	unarmed := &db.Event{Title: "Unarmed", Date: time.Now().Add(48 * time.Hour)}
	if err := db.CreateEvent(testDB, unarmed); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}
	// Armed, but the window does not open for weeks.
	farOff := &db.Event{
		Title: "Far off", Date: time.Now().Add(60 * 24 * time.Hour),
		NotifyEnabled: true, NotifyDaysBefore: 7,
	}
	if err := db.CreateEvent(testDB, farOff); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}

	sender := &fakeSender{enabled: true}
	RunOnce(testDB, sender, "http://localhost", 11)

	if len(sender.sent) != 0 {
		t.Errorf("sweep mailed %v, want nothing", sender.sent)
	}
}

// The regression guard for the bug that started all of this: a send that reaches
// nobody must not be recorded as done, or the announcement is lost forever.
func TestRunOnceReleasesClaimWhenNothingGetsThrough(t *testing.T) {
	requireDB(t)
	clean(t)

	confirmedSub(t, "member@example.com")
	event := dueEvent(t, "Legacy Night")

	broken := &fakeSender{enabled: false}
	RunOnce(testDB, broken, "http://localhost", 11)

	if len(broken.sent) != 0 {
		t.Fatalf("a disabled sender reported sending to %v", broken.sent)
	}
	if notifiedAt(t, event.ID).Valid {
		t.Fatal("notified_at was kept even though the announcement reached nobody")
	}

	// Once the mailer works again, the next sweep delivers it.
	working := &fakeSender{enabled: true}
	RunOnce(testDB, working, "http://localhost", 11)

	if len(working.sent) != 1 {
		t.Errorf("retry mailed %v, want one recipient", working.sent)
	}
	if !notifiedAt(t, event.ID).Valid {
		t.Error("notified_at is still NULL after a successful retry")
	}
}

// Nobody to tell is not a failure: the claim stands, so the event is not
// retried every fifteen minutes forever.
func TestRunOnceKeepsClaimWithNoSubscribers(t *testing.T) {
	requireDB(t)
	clean(t)

	event := dueEvent(t, "Legacy Night")

	sender := &fakeSender{enabled: true}
	RunOnce(testDB, sender, "http://localhost", 11)

	if !notifiedAt(t, event.ID).Valid {
		t.Error("notified_at is NULL; an event with no subscribers should stay claimed")
	}
}
