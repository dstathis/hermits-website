package db

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/lib/pq"
)

var testDB *sql.DB

// TestMain connects to the test database when TEST_DATABASE_URL is set. When it
// is not, testDB is left nil and m.Run() still executes, so each DB-backed test
// reports an explicit SKIP via requireDB. Exiting early here instead would make
// the package print "ok" having run zero tests, which hides whether a test has
// ever actually executed.
func TestMain(m *testing.M) {
	if dbURL := os.Getenv("TEST_DATABASE_URL"); dbURL != "" {
		var err error
		testDB, err = sql.Open("postgres", dbURL)
		if err != nil {
			log.Fatalf("Failed to open test database: %v", err)
		}

		// Wait for DB to be ready
		for i := 0; i < 30; i++ {
			if err := testDB.Ping(); err == nil {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}

		if err := testDB.Ping(); err != nil {
			log.Fatalf("Failed to connect to test database: %v", err)
		}

		// The container's initdb mounts only ever apply 001_init.sql reliably,
		// so apply the idempotent migrations here rather than depending on how
		// any particular compose file or CI service happens to be wired.
		if err := ApplyIdempotentMigrations(testDB, filepath.Join("..", "..", "migrations")); err != nil {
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

// requireDB skips a test that needs PostgreSQL when no test database is configured.
func requireDB(t *testing.T) {
	t.Helper()
	if testDB == nil {
		t.Skip("TEST_DATABASE_URL not set; run `make test`")
	}
}

func cleanTable(t *testing.T, table string) {
	t.Helper()
	_, err := testDB.Exec(fmt.Sprintf("DELETE FROM %s", table))
	if err != nil {
		t.Fatalf("failed to clean %s: %v", table, err)
	}
}

// --- Events ---

func TestCreateAndGetEvent(t *testing.T) {
	requireDB(t)
	cleanTable(t, "sessions")
	cleanTable(t, "admin_users")
	cleanTable(t, "subscribers")
	cleanTable(t, "events")

	e := &Event{
		Title:       "Legacy Tournament",
		Format:      "Legacy",
		Description: "Proxy-friendly legacy event",
		Date:        time.Now().Add(24 * time.Hour),
		Location:    "Dragonphoenix Inn",
		LocationURL: "https://maps.example.com",
		EntryFee:    "5€",
	}

	if err := CreateEvent(testDB, e); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}
	if e.ID == "" {
		t.Fatal("expected event ID to be set")
	}
	if e.CreatedAt.IsZero() {
		t.Fatal("expected CreatedAt to be set")
	}

	got, err := GetEventByID(testDB, e.ID)
	if err != nil {
		t.Fatalf("GetEventByID: %v", err)
	}
	if got.Title != "Legacy Tournament" {
		t.Errorf("expected title %q, got %q", "Legacy Tournament", got.Title)
	}
	if got.LocationURL != "https://maps.example.com" {
		t.Errorf("expected location URL, got %q", got.LocationURL)
	}
}

// The registration columns round-trip through every event query, including the
// list used by the public pages — they are what renders the Register link.
func TestEventRegistrationFieldsRoundTrip(t *testing.T) {
	requireDB(t)
	cleanTable(t, "events")

	e := &Event{
		Title:           "Mirrored",
		Date:            time.Now().Add(24 * time.Hour),
		RegistrationURL: "https://openswiss.dev/tournaments/42",
		OpenswissSkip:   true,
	}
	if err := CreateEvent(testDB, e); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}

	got, err := GetEventByID(testDB, e.ID)
	if err != nil {
		t.Fatalf("GetEventByID: %v", err)
	}
	if got.RegistrationURL != e.RegistrationURL || !got.OpenswissSkip {
		t.Errorf("got url=%q skip=%v, want %q/true", got.RegistrationURL, got.OpenswissSkip, e.RegistrationURL)
	}

	upcoming, err := GetUpcomingEvents(testDB)
	if err != nil {
		t.Fatalf("GetUpcomingEvents: %v", err)
	}
	if len(upcoming) != 1 || upcoming[0].RegistrationURL != e.RegistrationURL {
		t.Errorf("upcoming events lost the registration URL: %+v", upcoming)
	}

	e.RegistrationURL = ""
	e.OpenswissSkip = false
	if err := UpdateEvent(testDB, e); err != nil {
		t.Fatalf("UpdateEvent: %v", err)
	}
	got, err = GetEventByID(testDB, e.ID)
	if err != nil {
		t.Fatalf("GetEventByID: %v", err)
	}
	if got.RegistrationURL != "" || got.OpenswissSkip {
		t.Errorf("update did not clear the fields: url=%q skip=%v", got.RegistrationURL, got.OpenswissSkip)
	}
}

func TestGetEventByID_NotFound(t *testing.T) {
	requireDB(t)
	got, err := GetEventByID(testDB, "00000000-0000-0000-0000-000000000000")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != nil {
		t.Error("expected nil for non-existent event")
	}
}

func TestUpdateEvent(t *testing.T) {
	requireDB(t)
	cleanTable(t, "events")

	e := &Event{
		Title:  "Original",
		Format: "Legacy",
		Date:   time.Now().Add(24 * time.Hour),
	}
	if err := CreateEvent(testDB, e); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}

	e.Title = "Updated"
	if err := UpdateEvent(testDB, e); err != nil {
		t.Fatalf("UpdateEvent: %v", err)
	}

	got, _ := GetEventByID(testDB, e.ID)
	if got.Title != "Updated" {
		t.Errorf("expected updated title, got %q", got.Title)
	}
}

func TestDeleteEvent(t *testing.T) {
	requireDB(t)
	cleanTable(t, "events")

	e := &Event{Title: "To Delete", Format: "Legacy", Date: time.Now().Add(24 * time.Hour)}
	if err := CreateEvent(testDB, e); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}

	if err := DeleteEvent(testDB, e.ID); err != nil {
		t.Fatalf("DeleteEvent: %v", err)
	}

	got, _ := GetEventByID(testDB, e.ID)
	if got != nil {
		t.Error("expected event to be deleted")
	}
}

func TestGetUpcomingAndPastEvents(t *testing.T) {
	requireDB(t)
	cleanTable(t, "events")

	future := &Event{Title: "Future", Format: "Legacy", Date: time.Now().Add(48 * time.Hour)}
	past := &Event{Title: "Past", Format: "Premodern", Date: time.Now().Add(-48 * time.Hour)}
	CreateEvent(testDB, future)
	CreateEvent(testDB, past)

	upcoming, err := GetUpcomingEvents(testDB)
	if err != nil {
		t.Fatalf("GetUpcomingEvents: %v", err)
	}
	if len(upcoming) != 1 || upcoming[0].Title != "Future" {
		t.Errorf("expected 1 upcoming event, got %d", len(upcoming))
	}

	pastEvents, err := GetPastEvents(testDB)
	if err != nil {
		t.Fatalf("GetPastEvents: %v", err)
	}
	if len(pastEvents) != 1 || pastEvents[0].Title != "Past" {
		t.Errorf("expected 1 past event, got %d", len(pastEvents))
	}
}

func TestGetNextEvent(t *testing.T) {
	requireDB(t)
	cleanTable(t, "events")

	e1 := &Event{Title: "Later", Format: "Legacy", Date: time.Now().Add(72 * time.Hour)}
	e2 := &Event{Title: "Sooner", Format: "Legacy", Date: time.Now().Add(24 * time.Hour)}
	CreateEvent(testDB, e1)
	CreateEvent(testDB, e2)

	next, err := GetNextEvent(testDB)
	if err != nil {
		t.Fatalf("GetNextEvent: %v", err)
	}
	if next == nil {
		t.Fatal("expected next event")
	}
	if next.Title != "Sooner" {
		t.Errorf("expected 'Sooner', got %q", next.Title)
	}
}

func TestGetNextEvent_None(t *testing.T) {
	requireDB(t)
	cleanTable(t, "events")

	next, err := GetNextEvent(testDB)
	if err != nil {
		t.Fatalf("GetNextEvent: %v", err)
	}
	if next != nil {
		t.Error("expected nil when no upcoming events")
	}
}

func TestGetAllEvents(t *testing.T) {
	requireDB(t)
	cleanTable(t, "events")

	CreateEvent(testDB, &Event{Title: "A", Format: "Legacy", Date: time.Now().Add(24 * time.Hour)})
	CreateEvent(testDB, &Event{Title: "B", Format: "Legacy", Date: time.Now().Add(-24 * time.Hour)})

	all, err := GetAllEvents(testDB)
	if err != nil {
		t.Fatalf("GetAllEvents: %v", err)
	}
	if len(all) != 2 {
		t.Errorf("expected 2 events, got %d", len(all))
	}
}

// --- Subscribers ---

// pendingSub creates an unconfirmed subscriber. A zero cooldown means the
// upsert will always resend, which is what tests want.
func pendingSub(t *testing.T, email, name string) *Subscriber {
	t.Helper()
	sub, result, err := UpsertSubscriber(testDB, email, name, 0)
	if err != nil {
		t.Fatalf("UpsertSubscriber(%s): %v", email, err)
	}
	if result != SubscribeConfirmationDue {
		t.Fatalf("UpsertSubscriber(%s) gave result %d, want SubscribeConfirmationDue", email, result)
	}
	return sub
}

// subscriberExists reports whether any row still carries this token, which is
// what distinguishes a hard delete from the old confirmed=false flag.
func subscriberExists(t *testing.T, token string) bool {
	t.Helper()
	var n int
	if err := testDB.QueryRow(`SELECT count(*) FROM subscribers WHERE token = $1`, token).Scan(&n); err != nil {
		t.Fatalf("count subscribers: %v", err)
	}
	return n > 0
}

func TestUpsertSubscriber_NewEmail(t *testing.T) {
	requireDB(t)
	cleanTable(t, "subscribers")

	sub := pendingSub(t, "test@example.com", "Test User")
	if sub.Email != "test@example.com" {
		t.Errorf("expected email %q, got %q", "test@example.com", sub.Email)
	}
	if sub.Confirmed {
		t.Error("expected subscriber to be unconfirmed initially")
	}
	if sub.Token == "" {
		t.Error("expected subscriber token to be set")
	}
	if !sub.ConfirmationSentAt.Valid {
		t.Error("expected confirmation_sent_at to be stamped on insert")
	}
}

// The bug this replaced: a second signup for a pending address returned "already
// exists" and sent nothing, so anyone whose first confirmation email went astray
// was stuck off the list permanently.
func TestUpsertSubscriber_ResendsToPendingAfterCooldown(t *testing.T) {
	requireDB(t)
	cleanTable(t, "subscribers")

	first := pendingSub(t, "pending@example.com", "")
	backdateConfirmation(t, first.ID, 20*time.Minute)

	second, result, err := UpsertSubscriber(testDB, "pending@example.com", "", 15*time.Minute)
	if err != nil {
		t.Fatalf("UpsertSubscriber: %v", err)
	}
	if result != SubscribeConfirmationDue {
		t.Errorf("got result %d, want SubscribeConfirmationDue", result)
	}
	// Not rotated: the link from the earlier attempt must keep working.
	if second.Token != first.Token {
		t.Error("token was rotated on resend; older confirmation links would break")
	}
}

func TestUpsertSubscriber_ThrottlesRepeatRequest(t *testing.T) {
	requireDB(t)
	cleanTable(t, "subscribers")

	pendingSub(t, "pending@example.com", "")

	_, result, err := UpsertSubscriber(testDB, "pending@example.com", "", 15*time.Minute)
	if err != nil {
		t.Fatalf("UpsertSubscriber: %v", err)
	}
	if result != SubscribeConfirmationThrottled {
		t.Errorf("got result %d, want SubscribeConfirmationThrottled", result)
	}
}

// Rows that predate migration 004 have a NULL confirmation_sent_at. They must be
// immediately resendable, since that is the population currently stuck.
func TestUpsertSubscriber_NullConfirmationSentAtIsResendable(t *testing.T) {
	requireDB(t)
	cleanTable(t, "subscribers")

	sub := pendingSub(t, "legacy@example.com", "")
	if _, err := testDB.Exec(`UPDATE subscribers SET confirmation_sent_at = NULL WHERE id = $1`, sub.ID); err != nil {
		t.Fatalf("clear confirmation_sent_at: %v", err)
	}

	_, result, err := UpsertSubscriber(testDB, "legacy@example.com", "", 15*time.Minute)
	if err != nil {
		t.Fatalf("UpsertSubscriber: %v", err)
	}
	if result != SubscribeConfirmationDue {
		t.Errorf("got result %d, want SubscribeConfirmationDue", result)
	}
}

func TestUpsertSubscriber_AlreadyConfirmed(t *testing.T) {
	requireDB(t)
	cleanTable(t, "subscribers")

	sub := pendingSub(t, "member@example.com", "")
	if err := ConfirmSubscriber(testDB, sub.Token); err != nil {
		t.Fatalf("ConfirmSubscriber: %v", err)
	}

	_, result, err := UpsertSubscriber(testDB, "member@example.com", "", 0)
	if err != nil {
		t.Fatalf("UpsertSubscriber: %v", err)
	}
	if result != SubscribeAlreadyConfirmed {
		t.Errorf("got result %d, want SubscribeAlreadyConfirmed", result)
	}
}

func TestUpsertSubscriber_NameHandlingOnResend(t *testing.T) {
	requireDB(t)
	cleanTable(t, "subscribers")

	// A blank name gets filled in by a later attempt that supplies one...
	blank := pendingSub(t, "blank@example.com", "")
	filled, _, err := UpsertSubscriber(testDB, "blank@example.com", "Later Name", 0)
	if err != nil {
		t.Fatalf("UpsertSubscriber: %v", err)
	}
	if filled.Name != "Later Name" {
		t.Errorf("got name %q, want the newly supplied one", filled.Name)
	}
	_ = blank

	// ...but an existing name is never overwritten.
	pendingSub(t, "named@example.com", "Original")
	again, _, err := UpsertSubscriber(testDB, "named@example.com", "Replacement", 0)
	if err != nil {
		t.Fatalf("UpsertSubscriber: %v", err)
	}
	if again.Name != "Original" {
		t.Errorf("got name %q, want the original to be preserved", again.Name)
	}
}

// backdateConfirmation moves a row's confirmation_sent_at into the past so a
// cooldown can be tested without sleeping.
func backdateConfirmation(t *testing.T, id string, d time.Duration) {
	t.Helper()
	_, err := testDB.Exec(
		`UPDATE subscribers SET confirmation_sent_at = now() - make_interval(secs => $2) WHERE id = $1`,
		id, d.Seconds())
	if err != nil {
		t.Fatalf("backdate confirmation_sent_at: %v", err)
	}
}

func TestConfirmSubscriber(t *testing.T) {
	requireDB(t)
	cleanTable(t, "subscribers")

	sub := pendingSub(t, "confirm@example.com", "")
	if err := ConfirmSubscriber(testDB, sub.Token); err != nil {
		t.Fatalf("ConfirmSubscriber: %v", err)
	}

	// Should fail on second confirm (already confirmed)
	if err := ConfirmSubscriber(testDB, sub.Token); err == nil {
		t.Error("expected error on second confirm")
	}
}

func TestUnsubscribeByToken(t *testing.T) {
	requireDB(t)
	cleanTable(t, "subscribers")

	sub := pendingSub(t, "unsub@example.com", "")
	if err := ConfirmSubscriber(testDB, sub.Token); err != nil {
		t.Fatalf("ConfirmSubscriber: %v", err)
	}

	if err := UnsubscribeByToken(testDB, sub.Token); err != nil {
		t.Fatalf("UnsubscribeByToken: %v", err)
	}

	// The row must be gone, not merely flagged unconfirmed. Asserting only
	// absence from GetConfirmedSubscriberEmails would pass either way.
	if subscriberExists(t, sub.Token) {
		t.Error("the subscriber row survived unsubscribe")
	}
}

// Unsubscribe is deliberately not idempotent: the row is gone, so there is
// nothing left to match and the handler turns this into a 404.
func TestUnsubscribeByToken_SecondCallFails(t *testing.T) {
	requireDB(t)
	cleanTable(t, "subscribers")

	sub := pendingSub(t, "twice@example.com", "")
	if err := UnsubscribeByToken(testDB, sub.Token); err != nil {
		t.Fatalf("first UnsubscribeByToken: %v", err)
	}
	if err := UnsubscribeByToken(testDB, sub.Token); err != sql.ErrNoRows {
		t.Errorf("second call gave %v, want sql.ErrNoRows", err)
	}
}

// The dead end the hard delete fixes: a soft-deleted row kept holding the UNIQUE
// email, so the form told the person they were already subscribed and sent
// nothing, forever.
func TestUnsubscribeThenResubscribe(t *testing.T) {
	requireDB(t)
	cleanTable(t, "subscribers")

	first := pendingSub(t, "returning@example.com", "")
	if err := ConfirmSubscriber(testDB, first.Token); err != nil {
		t.Fatalf("ConfirmSubscriber: %v", err)
	}
	if err := UnsubscribeByToken(testDB, first.Token); err != nil {
		t.Fatalf("UnsubscribeByToken: %v", err)
	}

	second, result, err := UpsertSubscriber(testDB, "returning@example.com", "", 15*time.Minute)
	if err != nil {
		t.Fatalf("UpsertSubscriber: %v", err)
	}
	if result != SubscribeConfirmationDue {
		t.Fatalf("got result %d, want SubscribeConfirmationDue after unsubscribing", result)
	}
	// A brand new row, so a brand new token.
	if second.Token == first.Token {
		t.Error("re-subscribing reused the old token; expected a fresh row")
	}
	if second.Confirmed {
		t.Error("re-subscribing should require confirmation again")
	}
}

// A soft delete reset confirmed to false, which left the ORIGINAL signup email's
// confirmation link live — clicking it silently resurrected a subscription the
// person had cancelled on purpose.
func TestUnsubscribeInvalidatesTheConfirmationLink(t *testing.T) {
	requireDB(t)
	cleanTable(t, "subscribers")

	sub := pendingSub(t, "resurrect@example.com", "")
	if err := ConfirmSubscriber(testDB, sub.Token); err != nil {
		t.Fatalf("ConfirmSubscriber: %v", err)
	}
	if err := UnsubscribeByToken(testDB, sub.Token); err != nil {
		t.Fatalf("UnsubscribeByToken: %v", err)
	}

	if err := ConfirmSubscriber(testDB, sub.Token); err != sql.ErrNoRows {
		t.Errorf("the old confirmation token still works (%v); it must not resurrect the subscription", err)
	}
	confirmed, err := GetConfirmedSubscriberEmails(testDB)
	if err != nil {
		t.Fatalf("GetConfirmedSubscriberEmails: %v", err)
	}
	if len(confirmed) != 0 {
		t.Errorf("got %d confirmed subscribers, want none", len(confirmed))
	}
}

func TestUnsubscribeByToken_InvalidToken(t *testing.T) {
	requireDB(t)
	if err := UnsubscribeByToken(testDB, "nonexistent-token"); err == nil {
		t.Error("expected error for invalid token")
	}
}

func TestGetConfirmedSubscriberEmails(t *testing.T) {
	requireDB(t)
	cleanTable(t, "subscribers")

	sub1 := pendingSub(t, "a@example.com", "A")
	pendingSub(t, "b@example.com", "B") // unconfirmed
	ConfirmSubscriber(testDB, sub1.Token)

	subs, err := GetConfirmedSubscriberEmails(testDB)
	if err != nil {
		t.Fatalf("GetConfirmedSubscriberEmails: %v", err)
	}
	if len(subs) != 1 {
		t.Errorf("expected 1 confirmed subscriber, got %d", len(subs))
	}
	if subs[0].Email != "a@example.com" {
		t.Errorf("expected a@example.com, got %q", subs[0].Email)
	}
}

func TestGetAllSubscribers(t *testing.T) {
	requireDB(t)
	cleanTable(t, "subscribers")

	pendingSub(t, "x@example.com", "X")
	pendingSub(t, "y@example.com", "Y")

	all, err := GetAllSubscribers(testDB)
	if err != nil {
		t.Fatalf("GetAllSubscribers: %v", err)
	}
	if len(all) != 2 {
		t.Errorf("expected 2 subscribers, got %d", len(all))
	}
}

func TestDeleteSubscriber(t *testing.T) {
	requireDB(t)
	cleanTable(t, "subscribers")

	sub := pendingSub(t, "delete@example.com", "")
	if err := DeleteSubscriber(testDB, sub.ID); err != nil {
		t.Fatalf("DeleteSubscriber: %v", err)
	}

	all, _ := GetAllSubscribers(testDB)
	if len(all) != 0 {
		t.Errorf("expected 0 subscribers after delete, got %d", len(all))
	}
}

// --- Admin Users ---

func TestCreateAdminUser(t *testing.T) {
	requireDB(t)
	cleanTable(t, "sessions")
	cleanTable(t, "admin_users")

	if err := CreateAdminUser(testDB, "admin", "password123", ""); err != nil {
		t.Fatalf("CreateAdminUser: %v", err)
	}

	// Duplicate should error
	if err := CreateAdminUser(testDB, "admin", "other", ""); err == nil {
		t.Error("expected error for duplicate username")
	}
}

func TestAuthenticate(t *testing.T) {
	requireDB(t)
	cleanTable(t, "sessions")
	cleanTable(t, "admin_users")

	CreateAdminUser(testDB, "testadmin", "correct-password", "")

	user, err := Authenticate(testDB, "testadmin", "correct-password")
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if user == nil {
		t.Fatal("expected user to be returned")
	}
	if user.Username != "testadmin" {
		t.Errorf("expected username 'testadmin', got %q", user.Username)
	}
}

func TestAuthenticate_WrongPassword(t *testing.T) {
	requireDB(t)
	cleanTable(t, "sessions")
	cleanTable(t, "admin_users")

	CreateAdminUser(testDB, "admin2", "correct", "")

	user, err := Authenticate(testDB, "admin2", "wrong")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if user != nil {
		t.Error("expected nil for wrong password")
	}
}

func TestAuthenticate_NonExistent(t *testing.T) {
	requireDB(t)
	user, err := Authenticate(testDB, "nonexistent", "pass")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if user != nil {
		t.Error("expected nil for non-existent user")
	}
}

func TestInviteAndAccept(t *testing.T) {
	requireDB(t)
	cleanTable(t, "sessions")
	cleanTable(t, "admin_users")

	token, err := InviteAdminUser(testDB, "invitee", "invite@example.com")
	if err != nil {
		t.Fatalf("InviteAdminUser: %v", err)
	}
	if token == "" {
		t.Fatal("expected invite token")
	}

	// Pending invitee can't log in
	user, _ := Authenticate(testDB, "invitee", "anything")
	if user != nil {
		t.Error("pending invite should not authenticate")
	}

	// Look up by invite token
	invited, err := GetAdminUserByInviteToken(testDB, token)
	if err != nil {
		t.Fatalf("GetAdminUserByInviteToken: %v", err)
	}
	if invited == nil || invited.Username != "invitee" {
		t.Fatal("expected to find invited user")
	}

	// Accept invite
	if err := AcceptInvite(testDB, token, "newpassword"); err != nil {
		t.Fatalf("AcceptInvite: %v", err)
	}

	// Now can log in
	user, _ = Authenticate(testDB, "invitee", "newpassword")
	if user == nil {
		t.Error("expected to authenticate after accepting invite")
	}

	// Token should be cleared
	invited, _ = GetAdminUserByInviteToken(testDB, token)
	if invited != nil {
		t.Error("expected invite token to be cleared after accept")
	}
}

func TestChangePassword(t *testing.T) {
	requireDB(t)
	cleanTable(t, "sessions")
	cleanTable(t, "admin_users")

	CreateAdminUser(testDB, "changepw", "oldpass12", "")
	user, _ := Authenticate(testDB, "changepw", "oldpass12")

	if err := ChangePassword(testDB, user.ID, "oldpass12", "newpass12"); err != nil {
		t.Fatalf("ChangePassword: %v", err)
	}

	// Old password shouldn't work
	u, _ := Authenticate(testDB, "changepw", "oldpass12")
	if u != nil {
		t.Error("old password should not work after change")
	}

	// New password should work
	u, _ = Authenticate(testDB, "changepw", "newpass12")
	if u == nil {
		t.Error("new password should work after change")
	}
}

func TestChangePassword_WrongCurrent(t *testing.T) {
	requireDB(t)
	cleanTable(t, "sessions")
	cleanTable(t, "admin_users")

	CreateAdminUser(testDB, "changepw2", "oldpass12", "")
	user, _ := Authenticate(testDB, "changepw2", "oldpass12")

	if err := ChangePassword(testDB, user.ID, "wrongcurrent", "newpass12"); err == nil {
		t.Error("expected error for wrong current password")
	}
}

// --- Sessions ---

func TestCreateAndGetSession(t *testing.T) {
	requireDB(t)
	cleanTable(t, "sessions")
	cleanTable(t, "admin_users")

	CreateAdminUser(testDB, "sessuser", "pass1234", "")
	user, _ := Authenticate(testDB, "sessuser", "pass1234")

	session, err := CreateSession(testDB, user.ID)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if session.ID == "" {
		t.Fatal("expected session ID")
	}

	got, err := GetSession(testDB, session.ID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if got == nil {
		t.Fatal("expected to find session")
	}
	if got.UserID != user.ID {
		t.Errorf("expected user ID %q, got %q", user.ID, got.UserID)
	}
}

func TestDeleteSession(t *testing.T) {
	requireDB(t)
	cleanTable(t, "sessions")
	cleanTable(t, "admin_users")

	CreateAdminUser(testDB, "sessuser2", "pass1234", "")
	user, _ := Authenticate(testDB, "sessuser2", "pass1234")
	session, _ := CreateSession(testDB, user.ID)

	if err := DeleteSession(testDB, session.ID); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}

	got, _ := GetSession(testDB, session.ID)
	if got != nil {
		t.Error("expected session to be deleted")
	}
}

func TestGetSession_NonExistent(t *testing.T) {
	requireDB(t)
	got, err := GetSession(testDB, "00000000-0000-0000-0000-000000000000")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != nil {
		t.Error("expected nil for non-existent session")
	}
}

func TestGetAllAdminUsers(t *testing.T) {
	requireDB(t)
	cleanTable(t, "sessions")
	cleanTable(t, "admin_users")

	CreateAdminUser(testDB, "user1", "pass1234", "")
	CreateAdminUser(testDB, "user2", "pass5678", "")

	users, err := GetAllAdminUsers(testDB)
	if err != nil {
		t.Fatalf("GetAllAdminUsers: %v", err)
	}
	if len(users) != 2 {
		t.Errorf("expected 2 admin users, got %d", len(users))
	}
}

func TestDeleteAdminUser(t *testing.T) {
	requireDB(t)
	cleanTable(t, "sessions")
	cleanTable(t, "admin_users")

	CreateAdminUser(testDB, "todelete", "pass1234", "")
	user, _ := Authenticate(testDB, "todelete", "pass1234")

	if err := DeleteAdminUser(testDB, user.ID); err != nil {
		t.Fatalf("DeleteAdminUser: %v", err)
	}

	users, _ := GetAllAdminUsers(testDB)
	if len(users) != 0 {
		t.Errorf("expected 0 users after delete, got %d", len(users))
	}
}

func TestDeleteAdminUser_CascadesSessions(t *testing.T) {
	requireDB(t)
	cleanTable(t, "sessions")
	cleanTable(t, "admin_users")

	CreateAdminUser(testDB, "cascadeuser", "pass1234", "")
	user, _ := Authenticate(testDB, "cascadeuser", "pass1234")
	session, _ := CreateSession(testDB, user.ID)

	DeleteAdminUser(testDB, user.ID)

	got, _ := GetSession(testDB, session.ID)
	if got != nil {
		t.Error("expected session to be cascade-deleted with user")
	}
}

// --- Settings ---

func TestSubscriptionsEnabled_DefaultsToOpen(t *testing.T) {
	requireDB(t)
	cleanTable(t, "settings")

	// No row at all is the state of every database that predates the switch,
	// so the default has to be "signups work".
	enabled, err := SubscriptionsEnabled(testDB)
	if err != nil {
		t.Fatalf("SubscriptionsEnabled: %v", err)
	}
	if !enabled {
		t.Error("expected subscriptions to default to enabled when the setting has never been set")
	}
}

func TestSetSubscriptionsEnabled(t *testing.T) {
	requireDB(t)
	cleanTable(t, "settings")

	if err := SetSubscriptionsEnabled(testDB, false); err != nil {
		t.Fatalf("SetSubscriptionsEnabled(false): %v", err)
	}
	enabled, err := SubscriptionsEnabled(testDB)
	if err != nil {
		t.Fatalf("SubscriptionsEnabled: %v", err)
	}
	if enabled {
		t.Error("expected subscriptions to be disabled after SetSubscriptionsEnabled(false)")
	}

	// The upsert has to update in place, not fail on the existing primary key.
	if err := SetSubscriptionsEnabled(testDB, true); err != nil {
		t.Fatalf("SetSubscriptionsEnabled(true): %v", err)
	}
	enabled, err = SubscriptionsEnabled(testDB)
	if err != nil {
		t.Fatalf("SubscriptionsEnabled: %v", err)
	}
	if !enabled {
		t.Error("expected subscriptions to be enabled again")
	}

	var count int
	if err := testDB.QueryRow(`SELECT count(*) FROM settings WHERE key = 'subscriptions_enabled'`).Scan(&count); err != nil {
		t.Fatalf("count settings rows: %v", err)
	}
	if count != 1 {
		t.Errorf("expected the setting to occupy exactly 1 row, got %d", count)
	}
}

// TestSubscriptionsEnabled_CorruptValue pins the fail-closed choice: a value we
// can't parse is reported as an error rather than quietly treated as "open",
// which would reopen signups the admin meant to stop.
func TestSubscriptionsEnabled_CorruptValue(t *testing.T) {
	requireDB(t)
	cleanTable(t, "settings")

	if _, err := testDB.Exec(`INSERT INTO settings (key, value) VALUES ('subscriptions_enabled', 'maybe')`); err != nil {
		t.Fatalf("insert corrupt value: %v", err)
	}

	enabled, err := SubscriptionsEnabled(testDB)
	if err == nil {
		t.Error("expected an error for an unparseable setting value")
	}
	if enabled {
		t.Error("an unparseable value must not report subscriptions as enabled")
	}
}

// TestApplySchemaFile_Idempotent covers the reason the migration uses
// CREATE TABLE IF NOT EXISTS: the server runs it on every boot.
func TestApplySchemaFile_Idempotent(t *testing.T) {
	requireDB(t)

	// Every migration the server re-applies on boot, twice: a single
	// non-idempotent statement in any of them would break every redeploy.
	// Driven off the real list so a new migration is covered automatically.
	dir := filepath.Join("..", "..", "migrations")
	for i := 0; i < 2; i++ {
		if err := ApplyIdempotentMigrations(testDB, dir); err != nil {
			t.Fatalf("ApplyIdempotentMigrations (run %d): %v", i+1, err)
		}
	}
	if len(IdempotentMigrations) < 3 {
		t.Errorf("IdempotentMigrations has %d entries; expected the list to grow, not shrink", len(IdempotentMigrations))
	}

	if err := ApplySchemaFile(testDB, filepath.Join("..", "..", "migrations", "nope.sql")); err == nil {
		t.Error("expected an error for a missing schema file")
	}
}

// --- scheduled event announcements ---

// athensEvent builds an event at 16:00 Athens on the given local date, which is
// what the admin form produces, and arms it with the given lead time.
func athensEvent(t *testing.T, title string, y int, mo time.Month, d, daysBefore int) *Event {
	t.Helper()
	athens, err := time.LoadLocation("Europe/Athens")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	e := &Event{
		Title:            title,
		Date:             time.Date(y, mo, d, 16, 0, 0, 0, athens),
		NotifyEnabled:    true,
		NotifyDaysBefore: daysBefore,
	}
	if err := CreateEvent(testDB, e); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}
	return e
}

// athensTime is a wall-clock instant in Athens, for driving the claim query's
// notion of "now".
func athensTime(t *testing.T, y int, mo time.Month, d, h, m int) time.Time {
	t.Helper()
	athens, err := time.LoadLocation("Europe/Athens")
	if err != nil {
		t.Fatalf("LoadLocation: %v", err)
	}
	return time.Date(y, mo, d, h, m, 0, 0, athens)
}

func TestEventNotifyFieldsRoundTrip(t *testing.T) {
	requireDB(t)
	cleanTable(t, "events")

	e := athensEvent(t, "Legacy Night", 2027, time.March, 20, 3)

	got, err := GetEventByID(testDB, e.ID)
	if err != nil || got == nil {
		t.Fatalf("GetEventByID: %v", err)
	}
	if !got.NotifyEnabled || got.NotifyDaysBefore != 3 {
		t.Errorf("got enabled=%v days=%d, want true/3", got.NotifyEnabled, got.NotifyDaysBefore)
	}
	if got.NotifiedAt.Valid {
		t.Error("a new event should start with notified_at NULL")
	}
}

// An edit must not re-arm an announcement that already went out, or every
// typo fix would mail the whole list again.
func TestUpdateEventLeavesNotifiedAtAlone(t *testing.T) {
	requireDB(t)
	cleanTable(t, "events")

	e := athensEvent(t, "Legacy Night", 2027, time.March, 20, 7)
	claimed, err := ClaimDueEventNotifications(testDB, athensTime(t, 2027, time.March, 13, 11, 0), 11)
	if err != nil {
		t.Fatalf("ClaimDueEventNotifications: %v", err)
	}
	if len(claimed) != 1 {
		t.Fatalf("claimed %d events, want 1", len(claimed))
	}

	e.Title = "Legacy Night (new venue)"
	e.NotifyDaysBefore = 2
	if err := UpdateEvent(testDB, e); err != nil {
		t.Fatalf("UpdateEvent: %v", err)
	}

	got, err := GetEventByID(testDB, e.ID)
	if err != nil || got == nil {
		t.Fatalf("GetEventByID: %v", err)
	}
	if !got.NotifiedAt.Valid {
		t.Error("UpdateEvent cleared notified_at; an edit must not re-arm an announcement")
	}
	if got.NotifyDaysBefore != 2 {
		t.Errorf("got days=%d, want the edited 2", got.NotifyDaysBefore)
	}
}

func TestClaimDueEventNotificationsRespectsSendHour(t *testing.T) {
	requireDB(t)
	cleanTable(t, "events")

	// Event on 20 March with a 7-day lead: due at 11:00 Athens on 13 March.
	athensEvent(t, "Legacy Night", 2027, time.March, 20, 7)

	tooEarly, err := ClaimDueEventNotifications(testDB, athensTime(t, 2027, time.March, 13, 9, 0), 11)
	if err != nil {
		t.Fatalf("ClaimDueEventNotifications: %v", err)
	}
	if len(tooEarly) != 0 {
		t.Errorf("claimed %d events at 09:00, want none before the send hour", len(tooEarly))
	}

	onTime, err := ClaimDueEventNotifications(testDB, athensTime(t, 2027, time.March, 13, 11, 0), 11)
	if err != nil {
		t.Fatalf("ClaimDueEventNotifications: %v", err)
	}
	if len(onTime) != 1 {
		t.Fatalf("claimed %d events at 11:00, want 1", len(onTime))
	}
	if !onTime[0].NotifiedAt.Valid {
		t.Error("a claimed event came back with notified_at NULL")
	}
}

// The claim and the select are one statement, so a second sweep finds nothing —
// this is what stops a restart or a second instance double-sending.
func TestClaimDueEventNotificationsIsIdempotent(t *testing.T) {
	requireDB(t)
	cleanTable(t, "events")

	athensEvent(t, "Legacy Night", 2027, time.March, 20, 7)
	now := athensTime(t, 2027, time.March, 13, 11, 0)

	first, err := ClaimDueEventNotifications(testDB, now, 11)
	if err != nil {
		t.Fatalf("ClaimDueEventNotifications: %v", err)
	}
	if len(first) != 1 {
		t.Fatalf("first claim got %d events, want 1", len(first))
	}

	second, err := ClaimDueEventNotifications(testDB, now, 11)
	if err != nil {
		t.Fatalf("ClaimDueEventNotifications: %v", err)
	}
	if len(second) != 0 {
		t.Errorf("second claim got %d events, want none", len(second))
	}
}

// Creating an event closer than its own lead time must still announce it. The
// alternative is the silent no-op this whole feature exists to prevent.
func TestClaimDueEventNotificationsTreatsPassedWindowAsDue(t *testing.T) {
	requireDB(t)
	cleanTable(t, "events")

	athensEvent(t, "Legacy Night", 2027, time.March, 20, 30)

	claimed, err := ClaimDueEventNotifications(testDB, athensTime(t, 2027, time.March, 18, 11, 0), 11)
	if err != nil {
		t.Fatalf("ClaimDueEventNotifications: %v", err)
	}
	if len(claimed) != 1 {
		t.Errorf("claimed %d events, want 1 for a window that already passed", len(claimed))
	}
}

func TestClaimDueEventNotificationsSkipsUnarmedAndPast(t *testing.T) {
	requireDB(t)
	cleanTable(t, "events")

	unarmed := &Event{Title: "Unarmed", Date: time.Now().Add(48 * time.Hour)}
	if err := CreateEvent(testDB, unarmed); err != nil {
		t.Fatalf("CreateEvent: %v", err)
	}
	athensEvent(t, "Already happened", 2027, time.March, 1, 7)

	// After the past event's date, and well past the unarmed one's window.
	claimed, err := ClaimDueEventNotifications(testDB, athensTime(t, 2027, time.March, 10, 11, 0), 11)
	if err != nil {
		t.Fatalf("ClaimDueEventNotifications: %v", err)
	}
	if len(claimed) != 0 {
		t.Errorf("claimed %d events, want none", len(claimed))
	}
}

func TestReleaseEventNotificationAllowsRetry(t *testing.T) {
	requireDB(t)
	cleanTable(t, "events")

	e := athensEvent(t, "Legacy Night", 2027, time.March, 20, 7)
	now := athensTime(t, 2027, time.March, 13, 11, 0)

	if _, err := ClaimDueEventNotifications(testDB, now, 11); err != nil {
		t.Fatalf("ClaimDueEventNotifications: %v", err)
	}
	if err := ReleaseEventNotification(testDB, e.ID); err != nil {
		t.Fatalf("ReleaseEventNotification: %v", err)
	}

	again, err := ClaimDueEventNotifications(testDB, now, 11)
	if err != nil {
		t.Fatalf("ClaimDueEventNotifications: %v", err)
	}
	if len(again) != 1 {
		t.Errorf("claimed %d events after a release, want 1", len(again))
	}
}
