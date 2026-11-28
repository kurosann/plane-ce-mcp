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
	"net/url"
	"strconv"
	"strings"
	"time"
)

// APIError is a non-2xx response from the Plane API, with the server message
// extracted so tool errors stay actionable instead of dumping raw HTML.
type APIError struct {
	Status  int
	Method  string
	Path    string
	Message string
	Body    string
}

func (e *APIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.Status)
	}
	return fmt.Sprintf("Plane API %s %s failed: HTTP %d: %s", e.Method, e.Path, e.Status, msg)
}

// IsNotFound reports whether err is a Plane 404.
func IsNotFound(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == http.StatusNotFound
}

// IsUnauthorized reports 401/403.
func IsUnauthorized(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && (ae.Status == 401 || ae.Status == 403)
}

// IsRateLimited reports Plane's throttling, whether it arrives as HTTP 429 or as
// the gateway's HTTP 200 envelope with error_code 5900.
func IsRateLimited(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && (ae.Status == http.StatusTooManyRequests ||
		strings.EqualFold(ae.Message, "RATE_LIMIT_EXCEEDED"))
}

// envelopeError catches errors that Plane reports inside a 2xx body.
//
// The deployment in front of CE answers throttling with HTTP 200 and
// {"error_code":5900,"error_message":"RATE_LIMIT_EXCEEDED"}. Without this check a
// tool would happily report a list response that is really an error object.
func envelopeError(method, path string, v any) *APIError {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	if _, has := m["error_code"]; !has {
		return nil
	}
	msg := asString(m["error_message"])
	if msg == "" {
		msg = asString(m["error"])
	}
	if msg == "" {
		return nil
	}
	status := http.StatusOK
	if strings.EqualFold(msg, "RATE_LIMIT_EXCEEDED") {
		status = http.StatusTooManyRequests
	}
	return &APIError{Status: status, Method: method, Path: path, Message: msg}
}

// Client talks to the public Plane REST API under /api/v1.
type Client struct {
	Origin    string
	APIKey    string
	Workspace string
	HTTP      *http.Client
	Logger    *log.Logger
	Debug     bool
	// RetryBase is the first backoff step for throttled requests (default 1s).
	RetryBase time.Duration
	// ThrottleBudget bounds the total wait for one throttled call (default 75s).
	ThrottleBudget time.Duration
}

// NewClient builds a v1 API client.
func NewClient(cfg Config) *Client {
	return &Client{
		Origin:    cfg.BaseURL,
		APIKey:    cfg.APIKey,
		Workspace: cfg.Workspace,
		HTTP:      &http.Client{Timeout: cfg.Timeout},
		Logger:    log.New(io.Discard, "", 0),
		Debug:     cfg.Debug,
		RetryBase: time.Second,
	}
}

// WithCredentials returns a shallow copy using per-request credentials, so one
// process can serve several Plane accounts over HTTP.
func (c *Client) WithCredentials(apiKey, workspace string) *Client {
	cp := *c
	if apiKey != "" {
		cp.APIKey = apiKey
	}
	if workspace != "" {
		cp.Workspace = workspace
	}
	return &cp
}

// WorkspacePath builds an absolute API path under /api/v1/workspaces/{slug}/.
// The leading slash matters: Do concatenates it with the origin verbatim.
func (c *Client) WorkspacePath(parts ...string) string {
	return "/api/v1/workspaces/" + url.PathEscape(c.Workspace) + "/" + strings.Join(parts, "/")
}

// Page is one page of a Plane list response.
type Page struct {
	Results         []any
	TotalCount      int
	Count           int
	NextCursor      string
	PrevCursor      string
	NextPageResults bool
	PrevPageResults bool
	// NextKnown records that the response carried next_page_results explicitly.
	// CE sends it even on the last page, where a cursor is still present.
	NextKnown bool
	Raw       any
}

// HasMore reports whether another page is available.
func (p *Page) HasMore() bool {
	if p == nil {
		return false
	}
	// An explicit next_page_results wins: CE leaves next_cursor populated on the
	// final page, so trusting the cursor alone would always claim more pages.
	if p.NextKnown {
		return p.NextPageResults
	}
	return p.NextCursor != "" && len(p.Results) > 0
}

// Get performs a GET relative to the workspace root.
func (c *Client) Get(ctx context.Context, path string, q url.Values) (any, error) {
	return c.Do(ctx, http.MethodGet, c.WorkspacePath(path), q, nil)
}

// Post performs a POST relative to the workspace root.
func (c *Client) Post(ctx context.Context, path string, q url.Values, body any) (any, error) {
	return c.Do(ctx, http.MethodPost, c.WorkspacePath(path), q, body)
}

// Patch performs a PATCH relative to the workspace root.
func (c *Client) Patch(ctx context.Context, path string, q url.Values, body any) (any, error) {
	return c.Do(ctx, http.MethodPatch, c.WorkspacePath(path), q, body)
}

// Delete performs a DELETE relative to the workspace root.
func (c *Client) Delete(ctx context.Context, path string, q url.Values) (any, error) {
	return c.Do(ctx, http.MethodDelete, c.WorkspacePath(path), q, nil)
}

// List fetches one page from a workspace-relative collection path.
func (c *Client) List(ctx context.Context, path string, q url.Values) (*Page, error) {
	raw, err := c.Get(ctx, path, q)
	if err != nil {
		return nil, err
	}
	return DecodePage(raw)
}

// ListAll follows next_cursor until exhausted or maxPages is reached.
func (c *Client) ListAll(ctx context.Context, path string, q url.Values, maxPages int) (*Page, error) {
	if maxPages <= 0 {
		maxPages = 50
	}
	if q == nil {
		q = url.Values{}
	}
	all := &Page{}
	cursor := q.Get("cursor")
	for page := 0; page < maxPages; page++ {
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		cur, err := c.List(ctx, path, q)
		if err != nil {
			return nil, err
		}
		all.Results = append(all.Results, cur.Results...)
		all.TotalCount = cur.TotalCount
		all.Count += cur.Count
		all.NextCursor = cur.NextCursor
		all.PrevCursor = cur.PrevCursor
		all.NextPageResults = cur.NextPageResults
		all.NextKnown = cur.NextKnown
		if !cur.HasMore() {
			break
		}
		// Without a cursor there is no next page to ask for; repeating the same
		// request would silently accumulate duplicates up to maxPages.
		if cur.NextCursor == "" {
			break
		}
		cursor = cur.NextCursor
	}
	return all, nil
}

// DecodePage normalizes Plane's paginated objects and bare arrays.
func DecodePage(raw any) (*Page, error) {
	switch t := raw.(type) {
	case nil:
		return &Page{}, nil
	case []any:
		return &Page{Results: t, Count: len(t), TotalCount: len(t), Raw: raw}, nil
	case map[string]any:
		p := &Page{Raw: raw}
		if v, ok := t["results"].([]any); ok {
			p.Results = v
		}
		p.TotalCount = asInt(t["total_count"])
		p.Count = asInt(t["count"])
		if p.Count == 0 {
			p.Count = len(p.Results)
		}
		p.NextCursor = asString(t["next_cursor"])
		p.PrevCursor = asString(t["prev_cursor"])
		p.NextPageResults = asBool(t["next_page_results"])
		p.PrevPageResults = asBool(t["prev_page_results"])
		_, p.NextKnown = t["next_page_results"]
		// Grouped responses (e.g. grouped_by=state) have no "results" key.
		if p.Results == nil {
			if g, ok := t["grouped_counts"]; ok {
				p.Raw = g
			}
		}
		return p, nil
	default:
		return nil, fmt.Errorf("unexpected Plane response type %T", raw)
	}
}

// NormalizeAPIPath guarantees exactly one leading and one trailing slash.
//
// This is not cosmetic. Django's APPEND_SLASH answers a slash-less unsafe
// request (POST/PATCH/DELETE) with a 301. Go's http.Client follows a 301 by
// re-issuing the request as a GET, so a write would silently become a read that
// returns 200 and changes nothing. Every Plane route ends in "/", so normalizing
// is always correct and keeps mutations honest.
func NormalizeAPIPath(path string) string {
	p := "/" + strings.Trim(path, "/")
	if p != "/" {
		p += "/"
	}
	return p
}

// maxAttempts bounds how often a throttled request is retried.
const maxAttempts = 10

// defaultThrottleBudget bounds the total time a single API call may spend
// waiting out throttling. The CE gateway enforces its limit over a rolling
// window, so a handful of short retries is not enough: an interactive call has
// to stay parked until the window reopens, otherwise a routine write fails with
// a 429 the caller cannot act on.
const defaultThrottleBudget = 75 * time.Second

// maxSingleWait caps one backoff step so a long Retry-After cannot make the
// budget check meaningless.
const maxSingleWait = 20 * time.Second

// throttle tracks backoff state across the retries of one logical call.
type throttle struct {
	base   time.Duration
	budget time.Duration
	waited time.Duration
	tries  int
}

func newThrottle(base, budget time.Duration) *throttle {
	if base <= 0 {
		base = time.Second
	}
	if budget <= 0 {
		budget = defaultThrottleBudget
	}
	return &throttle{base: base, budget: budget}
}

// next waits before another attempt and reports whether one may still be made.
// Retry-After wins over exponential growth, and no single wait may exceed the
// remaining budget. maxAttempts counts the first call, so at most
// maxAttempts-1 waits are ever taken.
func (t *throttle) next(ctx context.Context, retryAfter string) (bool, error) {
	if t.tries >= maxAttempts-1 || t.waited >= t.budget {
		return false, nil
	}
	wait := t.base << uint(t.tries)
	if serverWait, ok := parseRetryAfter(retryAfter); ok {
		// The server's own schedule wins over exponential growth. If it does not
		// fit the remaining budget, stop here rather than retrying earlier than
		// the server allows.
		if serverWait > t.budget-t.waited {
			return false, nil
		}
		wait = serverWait
	} else if wait > maxSingleWait {
		wait = maxSingleWait
	}
	if remaining := t.budget - t.waited; wait > remaining {
		wait = remaining
	}
	t.tries++
	if wait <= 0 {
		return true, nil
	}
	select {
	case <-time.After(wait):
		t.waited += wait
		return true, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// Do performs an authenticated request against the Plane API. path must start
// with "/" and be absolute (e.g. /api/v1/users/me/).
func (c *Client) Do(ctx context.Context, method, path string, q url.Values, body any) (any, error) {
	if c.APIKey == "" {
		return nil, errors.New("Plane API key is not configured")
	}
	path = NormalizeAPIPath(path)
	full := c.Origin + path
	if len(q) > 0 {
		full += "?" + q.Encode()
	}

	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(cleanBody(body))
		if err != nil {
			return nil, fmt.Errorf("encode request body: %w", err)
		}
	}

	th := newThrottle(c.RetryBase, c.ThrottleBudget)
	for {
		req, err := http.NewRequestWithContext(ctx, method, full, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("X-API-Key", c.APIKey)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "plane-ce-mcp/1.0")
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if c.Debug {
			c.Logger.Printf("plane %s %s", method, redactQuery(full))
		}
		// Redirects are never followed for API calls: a 3xx means the path is
		// wrong, and following it could turn a write into a read.
		resp, err := c.noRedirect().Do(req)
		if err != nil {
			return nil, fmt.Errorf("Plane API %s %s: %w", method, path, err)
		}
		data, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read Plane response: %w", readErr)
		}
		if c.Debug {
			c.Logger.Printf("plane %s %s -> %d (%d bytes)", method, path, resp.StatusCode, len(data))
		}

		// Back off on rate limiting; the request was rejected, so retrying is safe.
		if resp.StatusCode == http.StatusTooManyRequests {
			retry, err := th.next(ctx, resp.Header.Get("Retry-After"))
			if err != nil {
				return nil, err
			}
			if retry {
				continue
			}
		}

		if resp.StatusCode >= 300 && resp.StatusCode < 400 {
			return nil, &APIError{
				Status:  resp.StatusCode,
				Method:  method,
				Path:    path,
				Message: "unexpected redirect; Plane routes must end with a slash",
			}
		}

		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return nil, &APIError{
				Status:  resp.StatusCode,
				Method:  method,
				Path:    path,
				Message: extractMessage(data),
				Body:    truncate(string(data), 800),
			}
		}
		if resp.StatusCode == http.StatusNoContent || len(bytes.TrimSpace(data)) == 0 {
			return nil, nil
		}
		var decoded any
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		if err := dec.Decode(&decoded); err != nil {
			// Non-JSON success bodies (e.g. downloaded assets) are returned raw.
			return string(data), nil
		}
		decoded = normalizeNumbers(decoded)
		if ae := envelopeError(method, path, decoded); ae != nil {
			if ae.Status == http.StatusTooManyRequests {
				retry, err := th.next(ctx, resp.Header.Get("Retry-After"))
				if err != nil {
					return nil, err
				}
				if retry {
					continue
				}
			}
			ae.Body = truncate(string(data), 800)
			return nil, ae
		}
		return decoded, nil
	}
}

// noRedirect returns the configured HTTP client with redirects disabled while
// sharing its connection pool.
func (c *Client) noRedirect() *http.Client {
	cp := *c.HTTP
	cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &cp
}

// parseRetryAfter reads the Retry-After header, which is either a number of
// seconds or an HTTP date. A value that cannot be honoured is reported as
// absent instead of being silently shortened to one second, because retrying
// earlier than the server asked is what keeps a throttled client throttled.
func parseRetryAfter(v string) (time.Duration, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs < 0 {
			return 0, false
		}
		if secs > 3600 {
			secs = 3600
		}
		return time.Duration(secs) * time.Second, true
	}
	if when, err := http.ParseTime(v); err == nil {
		wait := time.Until(when)
		if wait < 0 {
			wait = 0
		}
		return wait, true
	}
	return 0, false
}

func redactQuery(full string) string {
	u, err := url.Parse(full)
	if err != nil {
		// A malformed URL cannot be parsed, but it may still carry a signature in
		// its query string, so cut at the query separator instead of returning it.
		if i := strings.Index(full, "?"); i >= 0 {
			return full[:i] + "?redacted"
		}
		return full
	}
	return u.Scheme + "://" + u.Host + u.Path
}

func truncate(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func extractMessage(body []byte) string {
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err == nil {
		for _, key := range []string{"error", "detail", "message", "error_message"} {
			if v, ok := obj[key]; ok {
				if s, ok := v.(string); ok && s != "" {
					return s
				}
			}
		}
		if errs, ok := obj["errors"].(map[string]any); ok {
			for k, v := range errs {
				return fmt.Sprintf("%s: %v", k, v)
			}
		}
		if errs, ok := obj["errors"].([]any); ok && len(errs) > 0 {
			return fmt.Sprint(errs[0])
		}
	}
	text := strings.TrimSpace(string(body))
	if text == "" {
		return ""
	}
	return truncate(text, 300)
}

// cleanBody drops nil values so partial updates don't clear fields.
func cleanBody(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, val := range t {
			if val == nil {
				continue
			}
			out[k] = cleanBody(val)
		}
		return out
	case []any:
		out := make([]any, 0, len(t))
		for _, item := range t {
			out = append(out, cleanBody(item))
		}
		return out
	default:
		return v
	}
}

func normalizeNumbers(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			t[k] = normalizeNumbers(val)
		}
		return t
	case []any:
		for i, item := range t {
			t[i] = normalizeNumbers(item)
		}
		return t
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		if f, err := t.Float64(); err == nil {
			return f
		}
		return t.String()
	default:
		return v
	}
}

func asString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func asInt(v any) int {
	switch t := v.(type) {
	case float64:
		return int(t)
	case int64:
		return int(t)
	case int:
		return t
	case json.Number:
		i, _ := t.Int64()
		return int(i)
	}
	return 0
}

func asBool(v any) bool {
	b, _ := v.(bool)
	return b
}
