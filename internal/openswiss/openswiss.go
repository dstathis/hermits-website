// Package openswiss mirrors this site's events onto an openswiss.dev instance,
// which is where the club actually runs its tournaments. An event that has been
// mirrored carries the openswiss tournament's public URL as its registration
// link.
//
// Only the handful of calls the website needs are implemented, against
// openswiss's /api/v1 REST surface. Everything is behind the Client interface
// so handlers can be exercised without a live openswiss, the same way
// notify.Sender stands in for SMTP.
package openswiss

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Tournament is the subset of an openswiss tournament this site owns. Format
// and entry fee have no openswiss equivalent and stay here only.
type Tournament struct {
	Name        string
	Description string
	Location    string
	ScheduledAt time.Time
}

type Client interface {
	// Enabled reports whether mirroring is configured at all. A disabled
	// client is never called rather than returning errors.
	Enabled() bool

	// Create creates the tournament and returns its public registration URL.
	Create(ctx context.Context, t Tournament) (string, error)

	// Update applies t to an existing tournament.
	Update(ctx context.Context, id int64, t Tournament) error

	// TournamentID reports which tournament a registration URL refers to, and
	// whether it refers to one on this instance at all.
	TournamentID(rawURL string) (int64, bool)
}

// HTTPClient talks to a real openswiss instance.
type HTTPClient struct {
	// BaseURL is the instance root, without a trailing slash. Build the client
	// with New to have an empty one resolve to DefaultBaseURL.
	BaseURL string

	// APIKey is an openswiss API key (from its /account page). Its user needs
	// the global 'organizer' role, because that is what openswiss requires to
	// create a tournament. The key's user becomes the new tournament's admin,
	// which is also what lets Update work later.
	APIKey string

	// HTTP is optional; requestTimeout applies when it is nil.
	HTTP *http.Client
}

// requestTimeout bounds a single call. Mirroring happens inline in the event
// form's POST, so a hung openswiss must not hold the admin's request open
// indefinitely — it degrades to "saved without a registration link" instead.
const requestTimeout = 10 * time.Second

// DefaultBaseURL is the public instance, used whenever no base URL is
// configured. Mirroring is switched on by the API key alone: an unset
// OPENSWISS_BASE_URL is the ordinary case, not a reason to stay off.
const DefaultBaseURL = "https://openswiss.dev"

// tournamentsPath is both the API collection and, on the web side, the prefix
// of the public tournament page. One constant because registration URLs are
// built from the same path that TournamentIDFromURL parses back.
const tournamentsPath = "/tournaments"

// clubLocation is the timezone every event on this site is scheduled in: the
// admin form reads wall-clock times as Athens time and every page renders them
// back the same way, so Athens is also the wall clock an openswiss tournament
// has to show. UTC if the image somehow ships without tzdata — a two-hour
// error beats a panic in the middle of saving an event.
var clubLocation = func() *time.Location {
	loc, err := time.LoadLocation("Europe/Athens")
	if err != nil {
		return time.UTC
	}
	return loc
}()

// wallClock renders an instant the way openswiss means scheduled_at.
//
// openswiss has no timezone handling: its own form posts a naive
// "2006-01-02T15:04" that it parses as UTC, and every template prints
// .ScheduledAt.Format(...) without converting, so whatever wall clock goes in
// is the wall clock players see. Sending a correctly-offset instant therefore
// *looks* wrong there — "17:00+02:00" comes back out of its database as 15:00
// UTC and renders as "3:00 PM".
//
// So we send what its own form would: the Athens wall clock, labelled Z. The
// instant is nominally wrong by the offset, and deliberately: matching the
// digits players read is the point, and it round-trips through openswiss's own
// edit form unchanged.
func wallClock(t time.Time) string {
	return t.In(clubLocation).Format("2006-01-02T15:04:05") + "Z"
}

func New(baseURL, apiKey string) *HTTPClient {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmed == "" {
		trimmed = DefaultBaseURL
	}
	return &HTTPClient{
		BaseURL: trimmed,
		APIKey:  apiKey,
	}
}

// Enabled turns on the key alone. The base URL always resolves to something
// usable, so it is never the reason mirroring is off — if an admin sets a key,
// events get mirrored.
func (c *HTTPClient) Enabled() bool {
	return c.APIKey != ""
}

// tournamentPayload is the request body. The fields match openswiss's
// models.Tournament JSON, which its create endpoint decodes wholesale.
type tournamentPayload struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Location    string `json:"location"`
	ScheduledAt string `json:"scheduled_at"`

	// Status is only sent on create. Registration is opened straight away
	// because the whole point of the mirror is a link people can sign up
	// through, and openswiss refuses registrations while a tournament is
	// still "scheduled".
	Status string `json:"status,omitempty"`
}

func payload(t Tournament, status string) tournamentPayload {
	return tournamentPayload{
		Name:        t.Name,
		Description: t.Description,
		Location:    t.Location,
		ScheduledAt: wallClock(t.ScheduledAt),
		Status:      status,
	}
}

func (c *HTTPClient) Create(ctx context.Context, t Tournament) (string, error) {
	body, err := c.do(ctx, http.MethodPost, "/api/v1"+tournamentsPath, payload(t, "registration_open"))
	if err != nil {
		return "", err
	}

	var created struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		return "", fmt.Errorf("openswiss: decoding the created tournament: %w", err)
	}
	if created.ID == 0 {
		return "", fmt.Errorf("openswiss: created tournament came back without an id")
	}
	return c.TournamentURL(created.ID), nil
}

func (c *HTTPClient) Update(ctx context.Context, id int64, t Tournament) error {
	_, err := c.do(ctx, http.MethodPatch, fmt.Sprintf("/api/v1%s/%d", tournamentsPath, id), payload(t, ""))
	return err
}

// TournamentID answers TournamentIDFromURL for this instance.
func (c *HTTPClient) TournamentID(rawURL string) (int64, bool) {
	return TournamentIDFromURL(c.BaseURL, rawURL)
}

// TournamentURL is the public page for a tournament — the link players follow
// to register.
func (c *HTTPClient) TournamentURL(id int64) string {
	return fmt.Sprintf("%s%s/%d", c.BaseURL, tournamentsPath, id)
}

func (c *HTTPClient) do(ctx context.Context, method, path string, p tournamentPayload) ([]byte, error) {
	encoded, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("openswiss: encoding the request: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, bytes.NewReader(encoded))
	if err != nil {
		return nil, fmt.Errorf("openswiss: building the request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	req.Header.Set("Content-Type", "application/json")

	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = &http.Client{Timeout: requestTimeout}
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("openswiss: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	// Capped: an error page from something other than openswiss (a proxy, a
	// captive portal) has no reason to be read in full just to be quoted in
	// a log line.
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("openswiss: reading the response to %s %s: %w", method, path, err)
	}

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("openswiss: %s %s: %s: %s", method, path, resp.Status, errorMessage(body))
	}
	return body, nil
}

// errorMessage pulls openswiss's {"error": "..."} out of a failed response,
// falling back to the raw body so a non-JSON failure is still legible.
func errorMessage(body []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &e); err == nil && e.Error != "" {
		return e.Error
	}
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return "no response body"
	}
	if len(trimmed) > 200 {
		trimmed = trimmed[:200] + "…"
	}
	return trimmed
}

// TournamentIDFromURL recovers the tournament id from a registration URL that
// points at baseURL, reporting false for anything else.
//
// The id is derived from the stored URL rather than kept in its own column so
// there is only one piece of state to keep true: a registration link an admin
// pasted by hand syncs on edit exactly like one this site created, and a link
// to anywhere else is simply left alone.
func TournamentIDFromURL(baseURL, rawURL string) (int64, bool) {
	prefix := strings.TrimRight(baseURL, "/") + tournamentsPath + "/"
	if baseURL == "" || !strings.HasPrefix(rawURL, prefix) {
		return 0, false
	}
	id, err := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(rawURL, prefix), "/"), 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}
