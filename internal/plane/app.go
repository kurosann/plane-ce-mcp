package plane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"
)

// ErrSessionNotConfigured is returned when a CE-only capability (pages,
// work-item archive) is used without session credentials.
var ErrSessionNotConfigured = errors.New(
	"this operation is only available on Plane Community Edition via the internal app API, " +
		"which requires a browser session: set PLANE_SESSION_EMAIL and PLANE_SESSION_PASSWORD " +
		"(or PLANE_SESSION_COOKIE) in addition to PLANE_API_KEY")

// AppClient talks to Plane's internal app API (/api/...), the same backend the
// web UI uses. Community Edition exposes pages and work-item archiving only
// there; a Personal Access Token is rejected with 401 on these routes, so the
// client logs in like the browser (CSRF token + session-id cookie).
type AppClient struct {
	Origin   string
	Email    string
	Password string
	Cookie   string
	HTTP     *http.Client
	Logger   *log.Logger
	Debug    bool

	// RetryBase is the first backoff step for throttled requests (default 1s).
	RetryBase time.Duration
	// ThrottleBudget bounds the total wait for one throttled call (default 75s).
	ThrottleBudget time.Duration

	mu     sync.Mutex
	csrf   string
	authed bool
}

// NewAppClient builds a session client. It is inert (Available() == false)
// until credentials are supplied.
func NewAppClient(cfg Config) *AppClient {
	jar, _ := cookiejar.New(nil)
	return &AppClient{
		Origin:   cfg.BaseURL,
		Email:    cfg.SessionEmail,
		Password: cfg.SessionPassword,
		Cookie:   cfg.SessionCookie,
		HTTP:     &http.Client{Timeout: cfg.Timeout, Jar: jar},
		Logger:   log.New(io.Discard, "", 0),
		Debug:    cfg.Debug,
	}
}

// Available reports whether session credentials were configured.
func (a *AppClient) Available() bool {
	if a == nil {
		return false
	}
	if strings.TrimSpace(a.Cookie) != "" {
		return true
	}
	return strings.TrimSpace(a.Email) != "" && strings.TrimSpace(a.Password) != ""
}

// Get performs a GET against the app API. path is relative to /api/, e.g.
// workspaces/acme/projects/<id>/pages/.
func (a *AppClient) Get(ctx context.Context, path string, q url.Values) (any, error) {
	return a.Do(ctx, http.MethodGet, path, q, nil)
}

// Post performs a POST against the app API.
func (a *AppClient) Post(ctx context.Context, path string, body any) (any, error) {
	return a.Do(ctx, http.MethodPost, path, nil, body)
}

// Patch performs a PATCH against the app API.
func (a *AppClient) Patch(ctx context.Context, path string, body any) (any, error) {
	return a.Do(ctx, http.MethodPatch, path, nil, body)
}

// Delete performs a DELETE against the app API.
func (a *AppClient) Delete(ctx context.Context, path string) (any, error) {
	return a.Do(ctx, http.MethodDelete, path, nil, nil)
}

// PatchRaw sends a body exactly as given. It exists because Doppler-free bodies
// are not always enough: moving a page to the project root requires an explicit
// JSON null ("parent": null), which cleanBody would strip.
func (a *AppClient) PatchRaw(ctx context.Context, path string, body any) (any, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("encode request body: %w", err)
	}
	return a.do(ctx, http.MethodPatch, path, nil, payload, true)
}

// Do sends one app API request, authenticating lazily and retrying once if the
// session expired.
func (a *AppClient) Do(ctx context.Context, method, path string, q url.Values, body any) (any, error) {
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(cleanBody(body))
		if err != nil {
			return nil, fmt.Errorf("encode request body: %w", err)
		}
	}
	return a.do(ctx, method, path, q, payload, body != nil)
}

// do performs one authenticated app API call with an already encoded payload,
// retrying throttled requests because the gateway in front of CE rejects bursts
// with HTTP 200 and an error envelope.
func (a *AppClient) do(ctx context.Context, method, path string, q url.Values, payload []byte, hasBody bool) (any, error) {
	if !a.Available() {
		return nil, ErrSessionNotConfigured
	}
	unsafe := method != http.MethodGet && method != http.MethodHead
	if err := a.ensureAuth(ctx, unsafe); err != nil {
		return nil, err
	}
	th := newThrottle(a.RetryBase, a.ThrottleBudget)
	for {
		out, retryAfter, err := a.attempt(ctx, method, path, q, payload, hasBody, unsafe)
		if err == nil {
			return out, nil
		}
		if !IsRateLimited(err) {
			return nil, err
		}
		retry, werr := th.next(ctx, retryAfter)
		if werr != nil {
			return nil, werr
		}
		if !retry {
			return nil, err
		}
	}
}

// attempt performs a single app API call, re-authenticating once when the
// session has expired, and reports the Retry-After hint when throttled.
func (a *AppClient) attempt(ctx context.Context, method, path string, q url.Values, payload []byte, hasBody, unsafe bool) (any, string, error) {
	resp, data, err := a.send(ctx, method, path, q, payload, hasBody, unsafe)
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		// Session likely expired (or a stale cookie was supplied): log in again.
		a.mu.Lock()
		a.authed = false
		a.mu.Unlock()
		if err := a.ensureAuth(ctx, unsafe); err != nil {
			return nil, "", err
		}
		resp, data, err = a.send(ctx, method, path, q, payload, hasBody, unsafe)
		if err != nil {
			return nil, "", err
		}
	}
	retryAfter := resp.Header.Get("Retry-After")
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, retryAfter, &APIError{
			Status:  resp.StatusCode,
			Method:  method,
			Path:    "/api/" + path,
			Message: "unexpected redirect; Plane routes must end with a slash",
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, retryAfter, &APIError{
			Status:  resp.StatusCode,
			Method:  method,
			Path:    "/api/" + path,
			Message: extractMessage(data),
			Body:    truncate(string(data), 800),
		}
	}
	if resp.StatusCode == http.StatusNoContent || len(bytes.TrimSpace(data)) == 0 {
		return nil, retryAfter, nil
	}
	ct := resp.Header.Get("Content-Type")
	if !strings.Contains(ct, "json") {
		return string(data), retryAfter, nil
	}
	var decoded any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&decoded); err != nil {
		return string(data), retryAfter, nil
	}
	decoded = normalizeNumbers(decoded)
	if ae := envelopeError(method, "/api/"+path, decoded); ae != nil {
		ae.Body = truncate(string(data), 800)
		return nil, retryAfter, ae
	}
	return decoded, retryAfter, nil
}

func (a *AppClient) send(ctx context.Context, method, path string, q url.Values, payload []byte, hasBody, unsafe bool) (*http.Response, []byte, error) {
	// Same APPEND_SLASH trap as the v1 client: a slash-less unsafe request is
	// answered with a 301 that clients downgrade to a GET.
	full := a.Origin + "/api/" + strings.TrimLeft(NormalizeAPIPath(path), "/")
	if len(q) > 0 {
		full += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, full, bytes.NewReader(payload))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", a.Origin)
	req.Header.Set("Referer", a.Origin+"/")
	req.Header.Set("User-Agent", "plane-ce-mcp/1.0")
	if hasBody {
		req.Header.Set("Content-Type", "application/json")
	}
	if unsafe {
		a.mu.Lock()
		token := a.csrf
		a.mu.Unlock()
		if token != "" {
			req.Header.Set("X-CSRFToken", token)
		}
	}
	if a.Debug {
		a.Logger.Printf("appapi %s %s", method, redactQuery(full))
	}
	// Never follow redirects: Go answers a 301 to POST by re-issuing it as GET,
	// which would report success while the write never happened.
	resp, err := a.noRedirect().Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("Plane app API %s %s: %w", method, path, err)
	}
	data, readErr := io.ReadAll(resp.Body)
	resp.Body.Close()
	if readErr != nil {
		return nil, nil, fmt.Errorf("read Plane app response: %w", readErr)
	}
	if a.Debug {
		a.Logger.Printf("appapi %s %s -> %d (%d bytes)", method, path, resp.StatusCode, len(data))
	}
	return resp, data, nil
}

func (a *AppClient) ensureAuth(ctx context.Context, needCSRF bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.authed && (a.csrf != "" || !needCSRF) {
		return nil
	}
	return a.loginLocked(ctx)
}

// loginLocked must be called with a.mu held.
func (a *AppClient) loginLocked(ctx context.Context) error {
	csrf, cookie, err := a.fetchCSRF(ctx)
	if err != nil {
		return err
	}
	// Django accepts the masked token from either source; prefer the cookie
	// value because that is what subsequent unsafe requests must echo.
	if cookie != "" {
		a.csrf = cookie
	} else {
		a.csrf = csrf
	}

	if strings.TrimSpace(a.Cookie) != "" {
		// Reuse a pre-obtained session-id; no password needed.
		u, _ := url.Parse(a.Origin)
		a.HTTP.Jar.SetCookies(u, []*http.Cookie{{Name: "session-id", Value: strings.TrimSpace(a.Cookie), Path: "/"}})
		a.authed = true
		return nil
	}

	form := url.Values{}
	form.Set("email", a.Email)
	form.Set("password", a.Password)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.Origin+"/auth/sign-in/", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json, text/html")
	req.Header.Set("X-CSRFToken", cookie)
	req.Header.Set("Referer", a.Origin+"/")
	req.Header.Set("Origin", a.Origin)
	// Sign-in carries the password in the body. Redirects are never followed:
	// Go would replay the POST, credentials included, to whatever origin the
	// 3xx points at.
	resp, err := a.noRedirect().Do(req)
	if err != nil {
		return fmt.Errorf("Plane sign-in request failed: %w", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		// Django answers a successful sign-in with a 302 back into the same
		// site. That is fine; a 3xx pointing somewhere else is not, because
		// following it would replay the password to another origin.
		if !a.sameOrigin(resp.Header.Get("Location")) {
			return fmt.Errorf("Plane sign-in answered with HTTP %d pointing at another origin; "+
				"credentials were not forwarded", resp.StatusCode)
		}
		if !a.hasSessionCookie() {
			return fmt.Errorf("Plane sign-in answered with HTTP %d but set no session-id cookie: "+
				"check PLANE_SESSION_EMAIL / PLANE_SESSION_PASSWORD", resp.StatusCode)
		}
		a.authed = true
		return nil
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("Plane sign-in failed (HTTP %d): check PLANE_SESSION_EMAIL / PLANE_SESSION_PASSWORD", resp.StatusCode)
	}
	if !a.hasSessionCookie() {
		return errors.New("Plane sign-in did not return a session-id cookie: check PLANE_SESSION_EMAIL / PLANE_SESSION_PASSWORD")
	}
	_ = body
	a.authed = true
	return nil
}

// noRedirect returns the app client with redirects disabled while sharing its
// cookie jar and connection pool.
func (a *AppClient) noRedirect() *http.Client {
	cp := *a.HTTP
	cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &cp
}

// followSameOrigin follows redirects that stay on the configured origin and
// stops at the first one that does not, so a read can never be bounced onto a
// host that would then see this client's cookies.
func (a *AppClient) followSameOrigin() *http.Client {
	base, _ := url.Parse(a.Origin)
	cp := *a.HTTP
	cp.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if base == nil || !strings.EqualFold(req.URL.Scheme, base.Scheme) || !strings.EqualFold(req.URL.Host, base.Host) {
			return http.ErrUseLastResponse
		}
		if len(via) >= 5 {
			return errors.New("stopped after 5 redirects")
		}
		return nil
	}
	return &cp
}

// sameOrigin reports whether raw (usually a Location header) stays on this
// client's origin. An empty value counts as same-origin: there is no target to
// leave for.
func (a *AppClient) sameOrigin(raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return true
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	base, err := url.Parse(a.Origin)
	if err != nil {
		return false
	}
	// A Location may be relative ("/"), in which case it stays on this origin.
	ref := base.ResolveReference(u)
	return strings.EqualFold(ref.Scheme, base.Scheme) && strings.EqualFold(ref.Host, base.Host)
}

func (a *AppClient) hasSessionCookie() bool {
	u, err := url.Parse(a.Origin)
	if err != nil {
		return false
	}
	for _, c := range a.HTTP.Jar.Cookies(u) {
		if c.Name == "session-id" && c.Value != "" {
			return true
		}
	}
	return false
}

func (a *AppClient) fetchCSRF(ctx context.Context) (token, cookie string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.Origin+"/auth/get-csrf-token/", nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := a.followSameOrigin().Do(req)
	if err != nil {
		return "", "", fmt.Errorf("fetch Plane CSRF token: %w", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return "", "", fmt.Errorf("fetch Plane CSRF token: HTTP %d redirect is not followed", resp.StatusCode)
	}
	if resp.StatusCode >= 400 {
		return "", "", fmt.Errorf("fetch Plane CSRF token: HTTP %d", resp.StatusCode)
	}
	var payload struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.CSRFToken == "" {
		return "", "", errors.New("Plane app API returned no csrf_token; is PLANE_BASE_URL the web host?")
	}
	u, _ := url.Parse(a.Origin)
	for _, c := range a.HTTP.Jar.Cookies(u) {
		if c.Name == "csrftoken" {
			cookie = c.Value
		}
	}
	if cookie == "" {
		cookie = payload.CSRFToken
	}
	return payload.CSRFToken, cookie, nil
}

// WaitForSession performs an eager login so startup can report configuration
// problems immediately instead of on the first page call.
func (a *AppClient) WaitForSession(ctx context.Context) error {
	if !a.Available() {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return a.ensureAuth(ctx, true)
}

// SessionStatus describes whether page/archive tools can work.
func (a *AppClient) SessionStatus() string {
	if a == nil || !a.Available() {
		return "disabled (set PLANE_SESSION_EMAIL + PLANE_SESSION_PASSWORD or PLANE_SESSION_COOKIE to enable pages and work-item archive)"
	}
	return "enabled"
}
