package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// HTTPHandler exposes the server as a Streamable HTTP MCP endpoint.
//
// POST /mcp accepts a JSON-RPC message (or batch) and replies with JSON, which
// the 2025-03-26+ transport permits. Notifications get 202 Accepted. GET /mcp
// returns 405 because this server does not keep a server-initiated SSE stream.
//
// When token is non-empty, requests must carry "Authorization: Bearer <token>".
func (s *Server) HTTPHandler(token string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","tools":` + itoa(s.ToolCount()) + `}`))
	})
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		if token != "" && !authorized(r, token) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="plane-mcp"`)
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		// Browser requests must come from this very endpoint: without the check
		// a page on another origin could drive the server through DNS rebinding,
		// using whatever Plane credentials the process already holds.
		if !sameOrigin(r) {
			http.Error(w, `{"error":"origin not allowed"}`, http.StatusForbidden)
			return
		}
		// The transport lets a client pin the protocol version it speaks; an
		// unknown version must be rejected instead of being silently ignored.
		if v := strings.TrimSpace(r.Header.Get("MCP-Protocol-Version")); v != "" && !supportedProtocolVersion(v) {
			http.Error(w, `{"error":"unsupported MCP-Protocol-Version"}`, http.StatusBadRequest)
			return
		}
		switch r.Method {
		case http.MethodPost:
			s.handleHTTPPost(w, r)
		case http.MethodGet, http.MethodDelete:
			w.Header().Set("Allow", "POST")
			http.Error(w, `{"error":"this server does not stream SSE; use POST"}`, http.StatusMethodNotAllowed)
		default:
			w.Header().Set("Allow", "POST")
			http.Error(w, `{"error":"method not allowed"}`, http.StatusMethodNotAllowed)
		}
	})
	return mux
}

func (s *Server) handleHTTPPost(w http.ResponseWriter, r *http.Request) {
	body, err := readLimited(r.Body, maxMessageBytes)
	if err != nil {
		http.Error(w, `{"error":"request body too large"}`, http.StatusRequestEntityTooLarge)
		return
	}
	// Per-request Plane credentials, mirroring the reference server's
	// x-api-key / x-workspace-slug header auth. The workspace becomes a URL path
	// segment, so it is validated here instead of being trusted downstream.
	workspace := strings.TrimSpace(r.Header.Get("X-Workspace-Slug"))
	if workspace != "" && !validHeaderWorkspaceValue(workspace) {
		http.Error(w, `{"error":"X-Workspace-Slug must be a plain workspace slug"}`, http.StatusBadRequest)
		return
	}
	ctx := context.WithValue(r.Context(), credentialsKey{}, credentials{
		apiKey:    strings.TrimSpace(r.Header.Get("X-API-Key")),
		workspace: workspace,
	})
	resp := s.HandleBytes(ctx, body)
	if resp == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(resp)
}

// validHeaderWorkspace keeps the header value usable as a single URL path
// segment: no slashes, dot-segments or query characters.
var validHeaderWorkspace = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)

func validHeaderWorkspaceValue(v string) bool {
	return validHeaderWorkspace.MatchString(v) && !strings.Contains(v, "..")
}

type credentialsKey struct{}

type credentials struct {
	apiKey    string
	workspace string
}

// WithRequestCredentials attaches per-request Plane credentials, the same way the
// HTTP transport does from its headers. Tests and embedders use it.
func WithRequestCredentials(ctx context.Context, apiKey, workspace string) context.Context {
	return context.WithValue(ctx, credentialsKey{}, credentials{apiKey: apiKey, workspace: workspace})
}

// RequestCredentials returns per-request credentials injected by the HTTP
// transport (empty strings for stdio).
func RequestCredentials(ctx context.Context) (apiKey, workspace string) {
	c, _ := ctx.Value(credentialsKey{}).(credentials)
	return c.apiKey, c.workspace
}

func authorized(r *http.Request, token string) bool {
	h := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if len(h) <= len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return false
	}
	return strings.TrimSpace(h[len(prefix):]) == token
}

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	buf, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(buf)) > limit {
		return nil, errTooLarge
	}
	return buf, nil
}

var errTooLarge = errors.New("request body too large")

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// sameOrigin rejects browser requests whose Origin is not this endpoint. A
// request without Origin is not browser-driven and stays allowed, so command
// line clients keep working.
func sameOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

func supportedProtocolVersion(v string) bool {
	for _, known := range SupportedProtocolVersions {
		if v == known {
			return true
		}
	}
	return false
}
