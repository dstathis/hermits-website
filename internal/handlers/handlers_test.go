package handlers

import (
	"database/sql"
	"fmt"
	"html/template"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/lib/pq"

	"github.com/derangedhermits/website/internal/db"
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

func cleanAll(t *testing.T) {
	t.Helper()
	cleanTable(t, "sessions")
	cleanTable(t, "admin_users")
	cleanTable(t, "subscribers")
	cleanTable(t, "events")
	// Back to the default (signups open) — a test that closes subscriptions
	// would otherwise silently disable them for every test that follows.
	cleanTable(t, "settings")
}

// templateDir returns the path to the templates directory.
func templateDir() string {
	candidates := []string{
		filepath.Join("..", "..", "templates"),
		"templates",
	}
	for _, c := range candidates {
		if _, err := os.Stat(filepath.Join(c, "layout.html")); err == nil {
			return c
		}
	}
	return filepath.Join("..", "..", "templates")
}

var testFuncMap = template.FuncMap{
	"formatDate": func(t time.Time, layout string) string {
		athens, _ := time.LoadLocation("Europe/Athens")
		return t.In(athens).Format(layout)
	},
}

// parsePage mirrors production template loading by going through the same
// ParsePage helper, so tests can't pass against a template set that differs
// from the one the server builds.
func parsePage(files ...string) *template.Template {
	t, err := ParsePage(templateDir(), testFuncMap, files...)
	if err != nil {
		log.Fatalf("Failed to parse template %v: %v", files, err)
	}
	return t
}
