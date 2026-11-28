package mcp

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const pingMsg = `{"jsonrpc":"2.0","id":1,"method":"ping"}`

func newHTTPServer(t *testing.T, token string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(newTestServer().HTTPHandler(token))
	t.Cleanup(srv.Close)
	return srv
}

func postMCP(t *testing.T, url string, hdr map[string]string, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url+"/mcp", strings.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data)
}

func TestHealthAndAuth(t *testing.T) {
	srv := newHTTPServer(t, "secret")

	resp, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatalf("healthz: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(raw), `"status":"ok"`) {
		t.Fatalf("healthz = %d %s", resp.StatusCode, raw)
	}

	if code, _ := postMCP(t, srv.URL, nil, pingMsg); code != http.StatusUnauthorized {
		t.Errorf("missing bearer = %d, want 401", code)
	}
	if code, _ := postMCP(t, srv.URL, map[string]string{"Authorization": "Bearer wrong"}, pingMsg); code != http.StatusUnauthorized {
		t.Errorf("wrong bearer = %d, want 401", code)
	}
	code, body := postMCP(t, srv.URL, map[string]string{"Authorization": "Bearer secret"}, pingMsg)
	if code != 200 || !strings.Contains(body, `"result"`) {
		t.Errorf("authorized ping = %d %s", code, body)
	}
}

// A browser page on another origin must not be able to drive this endpoint,
// which would otherwise use the process's Plane credentials.
func TestForeignOriginIsRejected(t *testing.T) {
	srv := newHTTPServer(t, "")
	host := strings.TrimPrefix(srv.URL, "http://")

	if code, body := postMCP(t, srv.URL, map[string]string{"Origin": "https://evil.example"}, pingMsg); code != http.StatusForbidden {
		t.Errorf("foreign origin = %d %s, want 403", code, body)
	}
	if code, body := postMCP(t, srv.URL, map[string]string{"Origin": srv.URL}, pingMsg); code != 200 {
		t.Errorf("same origin = %d %s, want 200", code, body)
	}
	if code, body := postMCP(t, srv.URL, map[string]string{"Origin": "http://" + host}, pingMsg); code != 200 {
		t.Errorf("same host origin = %d %s, want 200", code, body)
	}
	// A command line client sends no Origin at all.
	if code, body := postMCP(t, srv.URL, nil, pingMsg); code != 200 {
		t.Errorf("no origin = %d %s, want 200", code, body)
	}
}

func TestProtocolVersionHeader(t *testing.T) {
	srv := newHTTPServer(t, "")
	if code, body := postMCP(t, srv.URL, map[string]string{"MCP-Protocol-Version": "1999-01-01"}, pingMsg); code != http.StatusBadRequest {
		t.Errorf("unknown version = %d %s, want 400", code, body)
	}
	if code, body := postMCP(t, srv.URL, map[string]string{"MCP-Protocol-Version": "2025-06-18"}, pingMsg); code != 200 {
		t.Errorf("supported version = %d %s, want 200", code, body)
	}
}

func TestNotificationAndMethodHandling(t *testing.T) {
	srv := newHTTPServer(t, "")

	code, body := postMCP(t, srv.URL, nil, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if code != http.StatusAccepted || body != "" {
		t.Errorf("notification = %d %q, want 202 and no body", code, body)
	}
	if code, _ := postMCP(t, srv.URL, nil, pingMsg); code != 200 {
		t.Errorf("ping = %d, want 200", code)
	}

	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/mcp", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET /mcp = %d, want 405", resp.StatusCode)
	}
}

func TestOversizedBodyIsRejected(t *testing.T) {
	srv := newHTTPServer(t, "")
	huge := bytes.Repeat([]byte("a"), maxMessageBytes+16)
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/mcp", bytes.NewReader(huge))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized body = %d, want 413", resp.StatusCode)
	}
}

// Cancelling the context must end the stdio loop even while no line arrives:
// shutdown cannot wait for the next newline on an open stdin.
func TestStdioReturnsOnCancelWhileIdle(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	s := newTestServer()

	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		done <- s.ServeReadWriter(ctx, pr, io.Discard)
	}()

	time.Sleep(20 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if err == nil {
			t.Error("cancellation should surface as an error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ServeReadWriter kept blocking after the context was cancelled")
	}
}
