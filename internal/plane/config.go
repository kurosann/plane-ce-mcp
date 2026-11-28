package plane

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Config is the runtime configuration, loaded from PLANE_* environment
// variables. Only BaseURL and APIKey are strictly required; session
// credentials unlock Community Edition page and archive endpoints.
type Config struct {
	BaseURL          string
	APIKey           string
	Workspace        string
	DefaultProjectID string

	SessionEmail    string
	SessionPassword string
	SessionCookie   string

	ReadOnly bool
	Timeout  time.Duration
	Debug    bool
}

// LoadConfig reads configuration from the process environment.
func LoadConfig() (Config, error) {
	cfg := Config{
		BaseURL:          strings.TrimSpace(os.Getenv("PLANE_BASE_URL")),
		APIKey:           strings.TrimSpace(os.Getenv("PLANE_API_KEY")),
		Workspace:        strings.TrimSpace(os.Getenv("PLANE_WORKSPACE_SLUG")),
		DefaultProjectID: strings.TrimSpace(os.Getenv("PLANE_PROJECT_ID")),
		SessionEmail:     strings.TrimSpace(os.Getenv("PLANE_SESSION_EMAIL")),
		SessionPassword:  os.Getenv("PLANE_SESSION_PASSWORD"),
		SessionCookie:    strings.TrimSpace(os.Getenv("PLANE_SESSION_COOKIE")),
		ReadOnly:         envBool("PLANE_MCP_READ_ONLY", false),
		Timeout:          envDuration("PLANE_MCP_TIMEOUT", 45*time.Second),
		Debug:            envBool("PLANE_MCP_DEBUG", false),
	}
	if cfg.BaseURL == "" {
		return cfg, errors.New("PLANE_BASE_URL is required (e.g. https://plane.example.com)")
	}
	origin, err := NormalizeBaseURL(cfg.BaseURL)
	if err != nil {
		return cfg, err
	}
	cfg.BaseURL = origin
	if cfg.APIKey == "" {
		return cfg, errors.New("PLANE_API_KEY is required (Personal Access Token from Plane settings)")
	}
	if cfg.Workspace == "" {
		return cfg, errors.New("PLANE_WORKSPACE_SLUG is required (the slug in your Plane URL)")
	}
	return cfg, nil
}

// NormalizeBaseURL strips common suffixes so users can paste any Plane URL.
func NormalizeBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("empty base URL")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid PLANE_BASE_URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("invalid PLANE_BASE_URL scheme %q (http or https)", u.Scheme)
	}
	if u.Host == "" {
		return "", errors.New("invalid PLANE_BASE_URL: missing host")
	}
	path := strings.TrimRight(u.Path, "/")
	path = strings.TrimSuffix(path, "/api/v1")
	path = strings.TrimSuffix(path, "/api")
	origin := u.Scheme + "://" + u.Host + path
	return strings.TrimRight(origin, "/"), nil
}

// validSlug matches one URL path segment: UUIDs, project identifiers and
// workspace slugs are all lowercase-and-digits style tokens. Anything that could
// introduce a new path segment, a query string or a dot-segment is rejected.
var validSlug = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)

// ValidateSlug rejects identifiers that cannot be used safely as one URL path
// segment. It is deliberately strict: Plane IDs are UUIDs and workspace slugs are
// simple tokens, so nothing legitimate needs a slash, "..", "?" or "#".
func ValidateSlug(kind, v string) error {
	v = strings.TrimSpace(v)
	if v == "" {
		return fmt.Errorf("%s must not be empty", kind)
	}
	if !validSlug.MatchString(v) || strings.Contains(v, "..") || v == "." {
		return fmt.Errorf("%s %q is not a valid Plane identifier (letters, digits, '.', '-', '_'; "+
			"no slashes, '..' or query characters)", kind, v)
	}
	return nil
}

func envBool(key string, def bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}

func envDuration(key string, def time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return def
	}
	if d, err := time.ParseDuration(v); err == nil && d > 0 {
		return d
	}
	if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	return def
}
