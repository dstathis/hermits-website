package openswiss

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

var testTournament = Tournament{
	Name:        "Legacy Tournament",
	Description: "Proxies welcome.",
	Location:    "Dragonphoenix Inn",
	ScheduledAt: time.Date(2027, 3, 14, 16, 0, 0, 0, time.UTC),
}

// capture records what the fake openswiss received, so a test can assert on
// the request after the call has returned.
type capture struct {
	method string
	path   string
	auth   string
	body   tournamentPayload
}

// fakeOpenswiss serves one canned response and records the request.
func fakeOpenswiss(t *testing.T, status int, response string) (*HTTPClient, *capture) {
	t.Helper()
	got := &capture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.method = r.Method
		got.path = r.URL.Path
		got.auth = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		json.Unmarshal(raw, &got.body)
		w.WriteHeader(status)
		io.WriteString(w, response)
	}))
	t.Cleanup(srv.Close)
	c := New(srv.URL, "os_test_key")
	c.HTTP = srv.Client()
	return c, got
}

func TestCreate(t *testing.T) {
	c, got := fakeOpenswiss(t, http.StatusCreated, `{"id":42,"name":"Legacy Tournament"}`)

	url, err := c.Create(context.Background(), testTournament)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if want := c.BaseURL + "/tournaments/42"; url != want {
		t.Errorf("registration URL = %q, want %q", url, want)
	}
	if got.method != http.MethodPost || got.path != "/api/v1/tournaments" {
		t.Errorf("request = %s %s, want POST /api/v1/tournaments", got.method, got.path)
	}
	if got.auth != "Bearer os_test_key" {
		t.Errorf("Authorization = %q, want Bearer os_test_key", got.auth)
	}
	if got.body.Name != testTournament.Name || got.body.Description != testTournament.Description {
		t.Errorf("body name/description = %q/%q", got.body.Name, got.body.Description)
	}
	if got.body.Location != testTournament.Location {
		t.Errorf("body location = %q, want %q", got.body.Location, testTournament.Location)
	}
	// 16:00 UTC is 18:00 in Athens, and 18:00 is what openswiss must display.
	if got.body.ScheduledAt != "2027-03-14T18:00:00Z" {
		t.Errorf("body scheduled_at = %q, want 2027-03-14T18:00:00Z", got.body.ScheduledAt)
	}
	// Without this, the registration link would land on a tournament that
	// refuses signups.
	if got.body.Status != "registration_open" {
		t.Errorf("body status = %q, want registration_open", got.body.Status)
	}
}

// A trailing slash in OPENSWISS_BASE_URL would otherwise produce
// ".../tournaments//42" links and a doubled slash in every request path.
func TestNewTrimsTrailingSlash(t *testing.T) {
	c := New("https://openswiss.dev/", "os_key")
	if c.BaseURL != "https://openswiss.dev" {
		t.Errorf("BaseURL = %q, want the slash trimmed", c.BaseURL)
	}
	if want := "https://openswiss.dev/tournaments/42"; c.TournamentURL(42) != want {
		t.Errorf("TournamentURL(42) = %q, want %q", c.TournamentURL(42), want)
	}
}

// Not setting OPENSWISS_BASE_URL is the ordinary case: the public instance is
// where club tournaments live, so only self-hosters configure one.
func TestNewFallsBackToTheDefaultInstance(t *testing.T) {
	for _, baseURL := range []string{"", "   ", "/"} {
		c := New(baseURL, "os_key")
		if c.BaseURL != DefaultBaseURL {
			t.Errorf("New(%q).BaseURL = %q, want %q", baseURL, c.BaseURL, DefaultBaseURL)
		}
		// And the feature is on, because the key is what decides.
		if !c.Enabled() {
			t.Errorf("New(%q) with a key is disabled; the key alone should switch it on", baseURL)
		}
		if want := DefaultBaseURL + "/tournaments/42"; c.TournamentURL(42) != want {
			t.Errorf("New(%q).TournamentURL(42) = %q, want %q", baseURL, c.TournamentURL(42), want)
		}
	}
}

func TestCreateErrorStatus(t *testing.T) {
	c, _ := fakeOpenswiss(t, http.StatusForbidden, `{"error":"forbidden"}`)

	if _, err := c.Create(context.Background(), testTournament); err == nil {
		t.Fatal("Create: expected an error on 403")
	} else if !strings.Contains(err.Error(), "forbidden") {
		t.Errorf("error = %v, want it to quote openswiss's message", err)
	}
}

func TestCreateMalformedResponse(t *testing.T) {
	c, _ := fakeOpenswiss(t, http.StatusCreated, `not json`)

	if _, err := c.Create(context.Background(), testTournament); err == nil {
		t.Fatal("Create: expected an error on a non-JSON body")
	}
}

// A 201 with no id is a success status we still cannot use: there would be no
// registration link to store.
func TestCreateMissingID(t *testing.T) {
	c, _ := fakeOpenswiss(t, http.StatusCreated, `{"name":"Legacy Tournament"}`)

	if _, err := c.Create(context.Background(), testTournament); err == nil {
		t.Fatal("Create: expected an error when the response carries no id")
	}
}

func TestUpdate(t *testing.T) {
	c, got := fakeOpenswiss(t, http.StatusOK, `{"id":42}`)

	if err := c.Update(context.Background(), 42, testTournament); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got.method != http.MethodPatch || got.path != "/api/v1/tournaments/42" {
		t.Errorf("request = %s %s, want PATCH /api/v1/tournaments/42", got.method, got.path)
	}
	if got.body.Description != testTournament.Description {
		t.Errorf("body description = %q, want %q", got.body.Description, testTournament.Description)
	}
	// Status is create-only: an update must not reopen registration on a
	// tournament whose organizer has already moved it on.
	if got.body.Status != "" {
		t.Errorf("body status = %q, want it omitted on update", got.body.Status)
	}
}

func TestUpdateErrorStatus(t *testing.T) {
	c, _ := fakeOpenswiss(t, http.StatusBadRequest,
		`{"error":"tournament cannot be modified in current state"}`)

	if err := c.Update(context.Background(), 42, testTournament); err == nil {
		t.Fatal("Update: expected an error on 400")
	}
}

// openswiss stores scheduled_at as a naive wall clock and renders it without
// converting, so the digits we send are the digits players see. Sending a
// correctly-offset instant made a 17:00 event read as 15:00 there.
func TestScheduledAtIsSentAsTheAthensWallClock(t *testing.T) {
	athens, err := time.LoadLocation("Europe/Athens")
	if err != nil {
		t.Skip("no tzdata on this machine")
	}

	cases := []struct {
		name string
		at   time.Time
		want string
	}{
		{
			// The reported bug: scheduled 17:00 on the site, shown as 15:00.
			name: "winter, stated in Athens time",
			at:   time.Date(2027, 1, 23, 17, 0, 0, 0, athens),
			want: "2027-01-23T17:00:00Z",
		},
		{
			// The same instant as it comes back out of Postgres, where the
			// session timezone is UTC — the edit path's input.
			name: "winter, same instant in UTC",
			at:   time.Date(2027, 1, 23, 15, 0, 0, 0, time.UTC),
			want: "2027-01-23T17:00:00Z",
		},
		{
			// Athens is +03:00 in summer, so a fixed offset would be wrong
			// half the year.
			name: "summer, stated in Athens time",
			at:   time.Date(2027, 7, 4, 16, 0, 0, 0, athens),
			want: "2027-07-04T16:00:00Z",
		},
		{
			name: "summer, same instant in UTC",
			at:   time.Date(2027, 7, 4, 13, 0, 0, 0, time.UTC),
			want: "2027-07-04T16:00:00Z",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, got := fakeOpenswiss(t, http.StatusCreated, `{"id":42}`)
			tour := testTournament
			tour.ScheduledAt = tc.at
			if _, err := c.Create(context.Background(), tour); err != nil {
				t.Fatalf("Create: %v", err)
			}
			if got.body.ScheduledAt != tc.want {
				t.Errorf("scheduled_at = %q, want %q", got.body.ScheduledAt, tc.want)
			}

			// The edit path has to agree, or re-saving an event would shift
			// the time back.
			c, got = fakeOpenswiss(t, http.StatusOK, `{"id":42}`)
			if err := c.Update(context.Background(), 42, tour); err != nil {
				t.Fatalf("Update: %v", err)
			}
			if got.body.ScheduledAt != tc.want {
				t.Errorf("scheduled_at on update = %q, want %q", got.body.ScheduledAt, tc.want)
			}
		})
	}
}

func TestEnabled(t *testing.T) {
	cases := []struct {
		name    string
		client  *HTTPClient
		enabled bool
	}{
		{"configured", New("https://openswiss.dev", "os_key"), true},
		{"no key", New("https://openswiss.dev", ""), false},
		{"no key, no base URL", New("", ""), false},
		{"key only", New("", "os_key"), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.client.Enabled(); got != tc.enabled {
				t.Errorf("Enabled() = %v, want %v", got, tc.enabled)
			}
		})
	}
}

func TestTournamentIDFromURL(t *testing.T) {
	const base = "https://openswiss.dev"
	cases := []struct {
		name   string
		base   string
		url    string
		wantID int64
		wantOK bool
	}{
		{"match", base, "https://openswiss.dev/tournaments/42", 42, true},
		{"trailing slash on the URL", base, "https://openswiss.dev/tournaments/42/", 42, true},
		{"trailing slash on the base", base + "/", "https://openswiss.dev/tournaments/42", 42, true},
		{"self-hosted instance", "http://localhost:3000", "http://localhost:3000/tournaments/7", 7, true},
		{"another site entirely", base, "https://example.com/signup", 0, false},
		{"openswiss but not a tournament", base, "https://openswiss.dev/players/dylan", 0, false},
		{"non-numeric id", base, "https://openswiss.dev/tournaments/abc", 0, false},
		{"trailing path segment", base, "https://openswiss.dev/tournaments/42/manage", 0, false},
		{"zero id", base, "https://openswiss.dev/tournaments/0", 0, false},
		{"empty URL", base, "", 0, false},
		{"no base URL to compare against", "", "https://openswiss.dev/tournaments/42", 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id, ok := TournamentIDFromURL(tc.base, tc.url)
			if id != tc.wantID || ok != tc.wantOK {
				t.Errorf("TournamentIDFromURL(%q, %q) = %d, %v; want %d, %v",
					tc.base, tc.url, id, ok, tc.wantID, tc.wantOK)
			}
		})
	}
}
