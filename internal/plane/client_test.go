package plane

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// Plane's gateway answers throttling with HTTP 200 and an error envelope, which
// must surface as an error instead of an empty or bogus list.
func TestDoSurfacesEnvelopeError(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"error_code":5900,"error_message":"RATE_LIMIT_EXCEEDED"}`))
	}))
	defer srv.Close()

	c := NewClient(Config{BaseURL: srv.URL, APIKey: "k", Workspace: "ws"})
	c.RetryBase = time.Millisecond
	_, err := c.Get(context.Background(), "projects/", nil)
	if err == nil {
		t.Fatal("expected an error for a 200 response carrying an error envelope")
	}
	ae, ok := err.(*APIError)
	if !ok {
		t.Fatalf("error type = %T, want *APIError", err)
	}
	if ae.Status != http.StatusTooManyRequests {
		t.Errorf("status = %d, want 429", ae.Status)
	}
	if !IsRateLimited(err) {
		t.Errorf("IsRateLimited(%v) = false, want true", err)
	}
	if calls != maxAttempts {
		t.Errorf("throttled request was attempted %d times, want %d", calls, maxAttempts)
	}
}

func TestDoReturnsNormalPayloads(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"id":"a","error_code":0}],"total_count":1}`))
	}))
	defer srv.Close()

	c := NewClient(Config{BaseURL: srv.URL, APIKey: "k", Workspace: "ws"})
	raw, err := c.Get(context.Background(), "projects/", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	page, err := DecodePage(raw)
	if err != nil {
		t.Fatalf("DecodePage: %v", err)
	}
	if len(page.Results) != 1 {
		t.Errorf("results = %d, want 1", len(page.Results))
	}
}

// A payload object that merely mentions error_code without a message is data,
// not an error.
func TestEnvelopeErrorIgnoresBareCode(t *testing.T) {
	if ae := envelopeError("GET", "/x/", map[string]any{"error_code": 0}); ae != nil {
		t.Errorf("envelopeError = %v, want nil", ae)
	}
	if ae := envelopeError("GET", "/x/", []any{"error_code"}); ae != nil {
		t.Errorf("envelopeError on a list = %v, want nil", ae)
	}
}

// CE keeps next_cursor populated on the final page, so an explicit
// next_page_results=false must win over the cursor.
func TestHasMorePrefersExplicitFlag(t *testing.T) {
	last := map[string]any{
		"results":           []any{map[string]any{"id": "a"}},
		"total_count":       1,
		"next_cursor":       "1000:1:0",
		"next_page_results": false,
	}
	page, err := DecodePage(last)
	if err != nil {
		t.Fatalf("DecodePage: %v", err)
	}
	if page.HasMore() {
		t.Error("HasMore = true on a final page that says next_page_results=false")
	}

	more := map[string]any{
		"results":           []any{map[string]any{"id": "a"}},
		"next_cursor":       "1000:1:0",
		"next_page_results": true,
	}
	page, _ = DecodePage(more)
	if !page.HasMore() {
		t.Error("HasMore = false although next_page_results=true")
	}

	// Without the flag, a cursor is the only signal available.
	legacy, _ := DecodePage(map[string]any{
		"results":     []any{map[string]any{"id": "a"}},
		"next_cursor": "1000:1:0",
	})
	if !legacy.HasMore() {
		t.Error("HasMore = false although a cursor is present and no flag was sent")
	}
}

// A short burst of throttling should be absorbed by the retries.
func TestDoRetriesUntilThrottleClears(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		if calls < 3 {
			_, _ = w.Write([]byte(`{"error_code":5900,"error_message":"RATE_LIMIT_EXCEEDED"}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"a","name":"Project A"}`))
	}))
	defer srv.Close()

	c := NewClient(Config{BaseURL: srv.URL, APIKey: "k", Workspace: "ws"})
	c.RetryBase = time.Millisecond
	raw, err := c.Get(context.Background(), "projects/", nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	m, ok := raw.(map[string]any)
	if !ok || m["name"] != "Project A" {
		t.Fatalf("payload = %v, want the project object", raw)
	}
	if calls != 3 {
		t.Errorf("calls = %d, want 3", calls)
	}
}

// The wait budget, not a fixed attempt count, ends the retry loop: a call that
// stays throttled must give up on schedule and still report the 429.
func TestDoStopsWhenThrottleBudgetIsSpent(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"error_code":5900,"error_message":"RATE_LIMIT_EXCEEDED"}`))
	}))
	defer srv.Close()

	c := NewClient(Config{BaseURL: srv.URL, APIKey: "k", Workspace: "ws"})
	c.RetryBase = 5 * time.Millisecond
	c.ThrottleBudget = 20 * time.Millisecond

	start := time.Now()
	_, err := c.Get(context.Background(), "projects/", nil)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected a throttling error once the budget is spent")
	}
	if !IsRateLimited(err) {
		t.Errorf("error = %v, want a rate-limit error", err)
	}
	if calls >= maxAttempts {
		t.Errorf("calls = %d, want fewer than %d once the budget is spent", calls, maxAttempts)
	}
	if elapsed > 2*time.Second {
		t.Errorf("elapsed = %v, want the budget to bound the wait", elapsed)
	}
}

// A caller cancelling mid-backoff must not be kept waiting for the budget.
func TestDoAbortsThrottleWaitOnContextCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"error_code":5900,"error_message":"RATE_LIMIT_EXCEEDED"}`))
	}))
	defer srv.Close()

	c := NewClient(Config{BaseURL: srv.URL, APIKey: "k", Workspace: "ws"})
	c.RetryBase = time.Second
	c.ThrottleBudget = time.Minute

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := c.Get(ctx, "projects/", nil); err == nil {
		t.Fatal("expected the cancelled context to surface as an error")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("elapsed = %v, want the cancel to interrupt the wait", elapsed)
	}
}

// A response that claims more pages but carries no cursor must stop the walk:
// re-requesting the same page would return duplicates instead of a new page.
func TestListAllStopsWhenCursorIsMissing(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"id":"same"}],"count":1,"next_cursor":"","next_page_results":true}`))
	}))
	defer srv.Close()

	c := NewClient(Config{BaseURL: srv.URL, APIKey: "k", Workspace: "ws"})
	page, err := c.ListAll(context.Background(), "projects/", nil, 5)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if calls != 1 {
		t.Errorf("calls = %d, want 1: a missing cursor must end the walk", calls)
	}
	if len(page.Results) != 1 {
		t.Errorf("results = %d, want 1 without duplicates", len(page.Results))
	}
}
