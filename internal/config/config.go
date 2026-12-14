package config

import (
	"log/slog"
	"os"
	"strconv"
)

type Config struct {
	Port          int
	DatabaseURL   string
	SessionSecret string
	APIKey        string
	BaseURL       string

	SMTPHost string
	SMTPPort int
	SMTPUser string
	SMTPPass string
	SMTPFrom string

	// NotifyHour is the hour of day, in Europe/Athens, at which scheduled event
	// announcements go out.
	NotifyHour int

	// OpenswissBaseURL is the openswiss instance that mirrored tournaments are
	// created on, and OpenswissAPIKey the key used to create them. An empty key
	// disables mirroring: events are then saved with whatever registration link
	// an admin typed in, and no tournament is created anywhere.
	OpenswissBaseURL string
	OpenswissAPIKey  string
}

// defaultNotifyHour is late enough to be a reasonable time to receive club mail
// and is also the fallback for an out-of-range NOTIFY_HOUR.
const defaultNotifyHour = 11

// defaultOpenswissBaseURL is the public instance. Self-hosters override it with
// OPENSWISS_BASE_URL.
const defaultOpenswissBaseURL = "https://openswiss.dev"

func Load() *Config {
	port, _ := strconv.Atoi(getEnv("PORT", "8080"))
	smtpPort, _ := strconv.Atoi(getEnv("SMTP_PORT", "587"))

	// A bad NOTIFY_HOUR falls back rather than failing the boot, but it is
	// logged: silently sending at midnight because of a typo is worse than
	// sending at the default.
	notifyHour, err := strconv.Atoi(getEnv("NOTIFY_HOUR", strconv.Itoa(defaultNotifyHour)))
	if err != nil || notifyHour < 0 || notifyHour > 23 {
		slog.Warn("NOTIFY_HOUR is not an hour between 0 and 23; using the default",
			"value", os.Getenv("NOTIFY_HOUR"),
			"default", defaultNotifyHour,
		)
		notifyHour = defaultNotifyHour
	}

	return &Config{
		Port:          port,
		DatabaseURL:   getEnv("DATABASE_URL", "postgres://hermits:hermits@localhost:5432/hermits?sslmode=disable"),
		SessionSecret: getEnv("SESSION_SECRET", "change-me-in-production"),
		APIKey:        getEnv("API_KEY", ""),
		BaseURL:       getEnv("BASE_URL", "http://localhost:8080"),

		SMTPHost: getEnv("SMTP_HOST", ""),
		SMTPPort: smtpPort,
		SMTPUser: getEnv("SMTP_USER", ""),
		SMTPPass: getEnv("SMTP_PASS", ""),
		SMTPFrom: getEnv("SMTP_FROM", "noreply@derangedhermits.com"),

		NotifyHour: notifyHour,

		OpenswissBaseURL: getEnv("OPENSWISS_BASE_URL", defaultOpenswissBaseURL),
		OpenswissAPIKey:  getEnv("OPENSWISS_API_KEY", ""),
	}
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
