package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kurosann/plane-ce-mcp/internal/mcp"
	"github.com/kurosann/plane-ce-mcp/internal/plane"
)

// ---------------------------------------------------------------------------
// Offline registry and helper tests
// ---------------------------------------------------------------------------

func newTestServer(t *testing.T, deps Deps) *mcp.Server {
	t.Helper()
	server := mcp.NewServer(mcp.ServerInfo{Name: "test", Version: "0"})
	server.Logger = log.New(io.Discard, "", 0)
	RegisterAll(server, deps)
	return server
}

func TestRegisterAllProducesValidToolCatalog(t *testing.T) {
	cfg := plane.Config{BaseURL: "https://plane.example.com", APIKey: "k", Workspace: "acme", Timeout: time.Second}
	server := newTestServer(t, Deps{
		Client:    plane.NewClient(cfg),
		App:       plane.NewAppClient(cfg),
		Workspace: "acme",
	})

	tools := server.Tools()
	// Locked on purpose: the README claims 84 tools, so a tool added or lost
	// without the docs and coverage claim following it should fail here.
	const wantTools = 84
	if len(tools) != wantTools {
		t.Fatalf("expected %d tools (the full CE surface), got %d", wantTools, len(tools))
	}

	seen := map[string]bool{}
	for _, tool := range tools {
		if seen[tool.Name] {
			t.Errorf("duplicate tool %q", tool.Name)
		}
		seen[tool.Name] = true
		if tool.Description == "" {
			t.Errorf("tool %q has no description", tool.Name)
		}
		schema := tool.InputSchema
		if schema["type"] != "object" {
			t.Errorf("tool %q schema type = %v", tool.Name, schema["type"])
		}
		props, ok := schema["properties"].(map[string]any)
		if !ok {
			t.Errorf("tool %q has no properties map", tool.Name)
			continue
		}
		if required, ok := schema["required"].([]string); ok {
			for _, key := range required {
				if _, exists := props[key]; !exists {
					t.Errorf("tool %q requires %q but does not declare it", tool.Name, key)
				}
			}
		}
		for key, prop := range props {
			pm, ok := prop.(map[string]any)
			if !ok || pm["type"] == nil {
				t.Errorf("tool %q property %q has no type", tool.Name, key)
			}
		}
	}

	// The seven page tools requested on top of the reference surface.
	for _, name := range []string{
		"list_pages", "get_page", "create_page", "update_page",
		"delete_page", "move_page", "append_page_content",
	} {
		if !seen[name] {
			t.Errorf("missing required page tool %q", name)
		}
	}
	// CE-unavailable capabilities must not be advertised.
	for _, name := range []string{
		"get_features", "list_initiatives", "list_milestones", "list_roles",
		"list_work_logs", "count_work_items", "list_work_item_types",
		"list_work_item_properties", "attach_page_to_work_item",
		"remove_work_item_relation",
	} {
		if seen[name] {
			t.Errorf("tool %q is not available on CE and must not be registered", name)
		}
	}
}

func TestReadOnlyAndDestructiveAnnotations(t *testing.T) {
	cfg := plane.Config{BaseURL: "https://plane.example.com", APIKey: "k", Workspace: "acme", Timeout: time.Second}
	server := newTestServer(t, Deps{Client: plane.NewClient(cfg), App: plane.NewAppClient(cfg), Workspace: "acme"})
	for _, tool := range server.Tools() {
		if tool.Destructive && tool.ReadOnly {
			t.Errorf("tool %q is both read-only and destructive", tool.Name)
		}
	}
}

func TestClientFilters(t *testing.T) {
	item := map[string]any{
		"name":      "Login page fails",
		"priority":  "urgent",
		"state":     "state-1",
		"assignees": []any{map[string]any{"id": "user-1"}},
		"labels":    []any{map[string]any{"id": "label-1"}},
	}

	args := mcp.NewArgs(map[string]any{
		"priority":      "urgent",
		"state_id":      "state-1",
		"assignee_id":   "user-1",
		"label_id":      "label-1",
		"name_contains": "login",
	})
	if !newClientFilters(args).match(item) {
		t.Error("all filters should match")
	}

	for name, override := range map[string]map[string]any{
		"priority": {"priority": "low"},
		"state":    {"state_id": "state-2"},
		"assignee": {"assignee_id": "user-2"},
		"label":    {"label_id": "label-2"},
		"name":     {"name_contains": "signup"},
	} {
		bad := mcp.NewArgs(override)
		if newClientFilters(bad).match(item) {
			t.Errorf("%s filter should not match", name)
		}
	}

	if !newClientFilters(mcp.NewArgs(nil)).empty() {
		t.Error("no filters should be reported as empty")
	}
	if newClientFilters(args).empty() {
		t.Error("filters were not detected")
	}
}

func TestParseSequenceID(t *testing.T) {
	for in, want := range map[string]int64{"PROJ-42": 42, "42": 42, "SCRUM-7": 7} {
		got, err := parseSequenceID(in)
		if err != nil || got != want {
			t.Errorf("parseSequenceID(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	if _, err := parseSequenceID("nope"); err == nil {
		t.Error("expected an error for a non-numeric identifier")
	}
}

func TestContentConversion(t *testing.T) {
	html := contentToHTML("# Title\n- one\n- **two**\n\nplain", "markdown")
	for _, want := range []string{"<h1>Title</h1>", "<ul>", "<li>one</li>", "<strong>two</strong>", "<p>plain</p>"} {
		if !strings.Contains(html, want) {
			t.Errorf("markdown conversion missing %q in %q", want, html)
		}
	}
	if got := contentToHTML("<p>x</p>", "html"); got != "<p>x</p>" {
		t.Errorf("html passthrough changed content: %q", got)
	}
	if got := contentToHTML("a\nb", "text"); !strings.Contains(got, "<br/>") {
		t.Errorf("plain text should keep line breaks: %q", got)
	}
}

func TestAttachmentHelpers(t *testing.T) {
	cases := map[string]string{
		"a.png": "image/png", "b.md": "text/markdown", "c.csv": "text/csv",
		"d.pdf": "application/pdf", "e.bin": "application/octet-stream",
	}
	for name, want := range cases {
		if got := guessContentType(name); got != want {
			t.Errorf("guessContentType(%q) = %q, want %q", name, got, want)
		}
	}
	if !isTextLike("notes.txt", "", []byte("hello")) {
		t.Error("txt file should be readable as text")
	}
	if isTextLike("blob.bin", "application/octet-stream", []byte{0x00, 0x01}) {
		t.Error("binary payload must not be treated as text")
	}
	if err := assertFetchableURL("http://127.0.0.1/secret"); err == nil {
		t.Error("loopback URLs must be refused")
	}
	if err := assertFetchableURL("ftp://example.com/x"); err == nil {
		t.Error("non-http schemes must be refused")
	}
}

// ---------------------------------------------------------------------------
// Fake Plane instance
// ---------------------------------------------------------------------------

// fakePlane is a minimal CE stand-in: the public v1 API plus the app API, both
// with the response shapes and quirks observed on a real CE deployment.
type fakePlane struct {
	mu       sync.Mutex
	server   *httptest.Server
	requests []recordedRequest

	pages            []map[string]any
	pageDesc         map[string]string
	issues           []map[string]any
	deletePageStatus int // forced status for the first page DELETE
	pageDeleted      bool
	pageArchived     bool
	// ignoreDescriptionPatch makes the description PATCH answer 200 without
	// storing anything, mimicking a silently dropped write.
	ignoreDescriptionPatch bool
	pageWriteCorruptions   int
	// uploadWithoutID makes the attachment initiate step answer 200 with a
	// pre-signed slot but no asset id: nothing is ever attached.
	uploadWithoutID bool
	// pageDetailAsArray answers the page detail with a JSON array, which cannot
	// be decoded into a page object.
	pageDetailAsArray bool
	// pageListPaginated answers the page list with a paginated envelope and a
	// second page when the cursor is supplied.
	pageListPaginated bool
	// pageListEmptyBody answers the page list with 200 and no body at all.
	pageListEmptyBody bool
	// expandIssueState returns state objects instead of ids, as expand=state does.
	expandIssueState bool
	// unrelatedVisitor is appended to a page's stored body when a description
	// PATCH arrives, simulating another user editing concurrently.
	unrelatedVisitor string
	// normalizePageWrites rewrites self-closing tags on save, as Plane does.
	normalizePageWrites bool
	// intake state: CE keeps the inbox row id separate from the issue id and
	// keys its detail routes by the issue id.
	intakeName    string
	intakeStatus  int
	intakeDeleted bool
	// intakeLeavesIssue keeps the work item after the intake row is deleted,
	// which is what CE does once the item has been accepted.
	intakeLeavesIssue bool
}

type recordedRequest struct {
	Method string
	Path   string
	Query  string
	Body   map[string]any
}

func newFakePlane(t *testing.T) *fakePlane {
	t.Helper()
	f := &fakePlane{
		pageDesc: map[string]string{},
		issues: []map[string]any{
			{"id": "i1", "name": "Login bug", "priority": "urgent", "state": "s1",
				"sequence_id": float64(1), "assignees": []any{map[string]any{"id": "u1"}},
				"labels": []any{map[string]any{"id": "l1"}}},
			{"id": "i2", "name": "Slow dashboard", "priority": "low", "state": "s2",
				"sequence_id": float64(2), "assignees": []any{}, "labels": []any{}},
		},
		pages: []map[string]any{
			{"id": "p-root", "name": "Root page", "parent": nil, "archived_at": nil, "access": float64(0)},
			{"id": "p-arch", "name": "Old page", "parent": nil, "archived_at": "2024-01-01T00:00:00Z"},
		},
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakePlane) url() string { return f.server.URL }

func (f *fakePlane) record(r *http.Request) {
	body := map[string]any{}
	if r.Body != nil {
		raw, _ := io.ReadAll(r.Body)
		if len(raw) > 0 {
			dec := json.NewDecoder(strings.NewReader(string(raw)))
			dec.UseNumber()
			_ = dec.Decode(&body)
		}
	}
	f.mu.Lock()
	f.requests = append(f.requests, recordedRequest{
		Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: body,
	})
	f.mu.Unlock()
}

func (f *fakePlane) lastRequest() recordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) == 0 {
		return recordedRequest{}
	}
	return f.requests[len(f.requests)-1]
}

func (f *fakePlane) find(method, pathFragment string) (recordedRequest, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, req := range f.requests {
		if req.Method == method && strings.Contains(req.Path, pathFragment) {
			return req, true
		}
	}
	return recordedRequest{}, false
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakePlane) handle(w http.ResponseWriter, r *http.Request) {
	f.record(r)
	path := r.URL.Path

	switch {
	// ---- session bootstrap ------------------------------------------------
	case path == "/auth/get-csrf-token/":
		http.SetCookie(w, &http.Cookie{Name: "csrftoken", Value: "csrf-cookie", Path: "/"})
		writeJSON(w, 200, map[string]any{"csrf_token": "csrf-token"})
		return
	case path == "/auth/sign-in/":
		http.SetCookie(w, &http.Cookie{Name: "session-id", Value: "session-value", Path: "/"})
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}

	// ---- object storage ---------------------------------------------------
	if strings.HasPrefix(path, "/uploads") {
		_, _ = w.Write([]byte(""))
		return
	}
	if strings.HasPrefix(path, "/presigned/") {
		_, _ = w.Write([]byte("hello"))
		return
	}

	// ---- app API ----------------------------------------------------------
	if strings.HasPrefix(path, "/api/workspaces/") {
		f.handleApp(w, r)
		return
	}

	// ---- public v1 API ----------------------------------------------------
	if !strings.HasPrefix(path, "/api/v1/workspaces/") {
		writeJSON(w, 404, map[string]any{"error": "Page not found."})
		return
	}
	if r.Header.Get("X-API-Key") == "" {
		writeJSON(w, 401, map[string]any{"error": "Authentication credentials were not provided."})
		return
	}

	switch {
	case trimmedHasSuffix(path, "/projects") && r.Method == http.MethodGet:
		writeJSON(w, 200, map[string]any{
			"results": []any{map[string]any{"id": "proj-1", "identifier": "TEST"}},
			"count":   1, "total_count": 1,
			"next_page_results": false, "next_cursor": "", "prev_cursor": "",
		})
	case trimmedHasSuffix(path, "/projects") && r.Method == http.MethodPost:
		body := f.lastRequest().Body
		created := map[string]any{"id": "proj-new"}
		for k, v := range body {
			created[k] = v
		}
		writeJSON(w, 201, created)
	case isProjectDetail(path):
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, 200, map[string]any{"id": "proj-1", "identifier": "TEST", "name": "Demo"})
		case http.MethodPatch:
			body := f.lastRequest().Body
			patched := map[string]any{"id": "proj-1", "identifier": "TEST", "name": "Demo"}
			for k, v := range body {
				patched[k] = v
			}
			writeJSON(w, 200, patched)
		case http.MethodDelete:
			writeJSON(w, 204, nil)
		default:
			writeJSON(w, 405, map[string]any{"error": "Method not allowed."})
		}
	case trimmedHasSuffix(path, "/issues") && r.Method == http.MethodGet:
		// CE ignores every filter parameter: it returns the same page.
		var results any = f.issues
		if f.expandIssueState {
			expanded := make([]any, 0, len(f.issues))
			for _, item := range f.issues {
				cp := map[string]any{}
				for k, v := range item {
					cp[k] = v
				}
				if id, ok := cp["state"].(string); ok {
					cp["state"] = map[string]any{"id": id, "name": "Todo"}
				}
				expanded = append(expanded, cp)
			}
			results = expanded
		}
		writeJSON(w, 200, map[string]any{
			"results": results, "count": len(f.issues), "total_count": len(f.issues),
			"next_page_results": false, "next_cursor": "", "prev_cursor": "",
		})
	case trimmedHasSuffix(path, "/issues") && r.Method == http.MethodPost:
		body := f.lastRequest().Body
		created := map[string]any{"id": "i-new", "name": body["name"]}
		for k, v := range body {
			created[k] = v
		}
		f.mu.Lock()
		f.issues = append(f.issues, created)
		f.mu.Unlock()
		writeJSON(w, 201, created)
	case strings.Contains(path, "/issues/") && trimmedHasSuffix(path, "/comments") && r.Method == http.MethodPost:
		writeJSON(w, 201, map[string]any{"id": "c1", "comment_html": f.lastRequest().Body["comment_html"]})
	case strings.Contains(path, "/work-items/") && trimmedHasSuffix(path, "/attachments") && r.Method == http.MethodPost:
		if f.uploadWithoutID {
			writeJSON(w, 200, map[string]any{
				"upload_data": map[string]any{
					"url":    f.url() + "/uploads?X-Amz-Signature=SECRET_SIGNATURE",
					"fields": map[string]any{"key": "k", "policy": "SECRET_POLICY"},
				},
			})
			return
		}
		writeJSON(w, 200, map[string]any{
			"asset_id":   "asset-1",
			"attachment": map[string]any{"id": "att-1"},
			"upload_data": map[string]any{
				"url":    f.url() + "/uploads",
				"fields": map[string]any{"key": "k", "Content-Type": "text/plain"},
			},
		})
	case strings.Contains(path, "/work-items/") && trimmedHasSuffix(path, "/attachments") && r.Method == http.MethodGet:
		writeJSON(w, 200, []any{map[string]any{
			"id": "att-1", "attributes": map[string]any{"name": "note.txt", "type": "text/plain", "size": float64(5)},
		}})
	case strings.Contains(path, "/attachments/") && r.Method == http.MethodPatch:
		writeJSON(w, 200, map[string]any{"ok": true})
	case strings.Contains(path, "/attachments/") && r.Method == http.MethodGet:
		http.Redirect(w, r, f.url()+"/presigned/note.txt", http.StatusFound)
	case isIssueDetail(path):
		id := issueIDFromPath(path)
		switch r.Method {
		case http.MethodGet:
			f.mu.Lock()
			var found map[string]any
			for _, item := range f.issues {
				if item["id"] == id {
					found = item
				}
			}
			f.mu.Unlock()
			if found == nil {
				writeJSON(w, 404, map[string]any{"error": "The requested resource does not exist."})
				return
			}
			writeJSON(w, 200, found)
		case http.MethodDelete:
			f.mu.Lock()
			kept := make([]map[string]any, 0, len(f.issues))
			for _, item := range f.issues {
				if item["id"] != id {
					kept = append(kept, item)
				}
			}
			f.issues = kept
			f.mu.Unlock()
			writeJSON(w, 204, nil)
		default:
			// An unexpected method on a known path must fail loudly: a 200 here
			// would let a tool that sends the wrong verb look healthy.
			writeJSON(w, 405, map[string]any{"error": "Method not allowed."})
		}
	case strings.Contains(path, "/intake-issues"):
		f.handleIntake(w, r)
	default:
		// Unknown v1 routes are 404 in CE; answering 200 would hide a tool that
		// builds the wrong URL.
		writeJSON(w, 404, map[string]any{"error": "Page not found.", "path": path})
	}
}

func (f *fakePlane) handleApp(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if cookie, err := r.Cookie("session-id"); err != nil || cookie.Value == "" {
		writeJSON(w, 401, map[string]any{"error": "Authentication credentials were not provided."})
		return
	}

	switch {
	case strings.HasSuffix(path, "/pages/") && r.Method == http.MethodGet:
		switch {
		case f.pageListEmptyBody:
			w.WriteHeader(200)
		case f.pageListPaginated:
			if r.URL.Query().Get("cursor") == "" {
				writeJSON(w, 200, map[string]any{
					"results": []any{f.pages[0]}, "next_cursor": "100:1:0",
					"next_page_results": true, "total_count": 2,
				})
				return
			}
			writeJSON(w, 200, map[string]any{
				"results": []any{f.pages[1]}, "next_cursor": "",
				"next_page_results": false, "total_count": 2,
			})
		default:
			writeJSON(w, 200, f.pages)
		}
	case strings.HasSuffix(path, "/pages-summary/") && r.Method == http.MethodGet:
		writeJSON(w, 200, map[string]any{"root": []any{map[string]any{"id": "p-root", "name": "Root page"}}})
	case strings.HasSuffix(path, "/pages/") && r.Method == http.MethodPost:
		body := f.lastRequest().Body
		page := map[string]any{"id": "p-created", "name": body["name"], "parent": nil, "archived_at": nil}
		if html, ok := body["description_html"]; ok {
			f.mu.Lock()
			f.pageDesc["p-created"], _ = html.(string)
			f.mu.Unlock()
			page["description_html"] = html
		}
		f.mu.Lock()
		f.pages = append(f.pages, page)
		f.mu.Unlock()
		writeJSON(w, 201, page)
	case strings.HasSuffix(path, "/description/") && r.Method == http.MethodGet:
		// Plane CE answers 200 with an empty body here; the stored content is
		// only readable from the page detail.
		w.WriteHeader(200)
	case strings.HasSuffix(path, "/description/") && r.Method == http.MethodPatch:
		id := pageIDFromPath(path)
		html, _ := f.lastRequest().Body["description_html"].(string)
		f.mu.Lock()
		ignore := f.ignoreDescriptionPatch
		if !ignore {
			if f.normalizePageWrites {
				html = strings.ReplaceAll(html, "<hr/>", "<hr>")
			}
			f.pageDesc[id] = html
		}
		if f.unrelatedVisitor != "" {
			f.pageDesc[id] += f.unrelatedVisitor
		}
		f.mu.Unlock()
		writeJSON(w, 200, map[string]any{"message": "Updated successfully"})
	case strings.HasSuffix(path, "/archive/") && r.Method == http.MethodPost:
		f.mu.Lock()
		f.pageArchived = true
		f.mu.Unlock()
		writeJSON(w, 204, nil)
	case strings.HasSuffix(path, "/duplicate/") && r.Method == http.MethodPost:
		writeJSON(w, 201, map[string]any{"id": "p-copy", "name": "Root page (copy)"})
	case strings.HasSuffix(path, "/archived-issues/") && r.Method == http.MethodGet:
		writeJSON(w, 200, map[string]any{"results": []any{}, "total_count": 0})
	default:
		// Page detail / delete / PATCH.
		id := pageIDFromPath(path)
		switch r.Method {
		case http.MethodGet:
			if id == "p-nested" {
				writeJSON(w, 404, map[string]any{"error": "Page not found."})
				return
			}
			if f.pageDetailAsArray {
				writeJSON(w, 200, []any{})
				return
			}
			writeJSON(w, 200, map[string]any{
				"id": id, "name": "Root page", "parent": nil,
				"description_html": f.pageDesc[id],
			})
		case http.MethodPatch:
			body := f.lastRequest().Body
			page := map[string]any{"id": id, "name": "Root page"}
			for k, v := range body {
				page[k] = v
			}
			if html, ok := body["description_html"].(string); ok {
				// pageWriteCorruptions > 0 simulates a write that silently
				// drops a table attribute, so the verification path can be
				// exercised without a misbehaving instance.
				if f.pageWriteCorruptions > 0 {
					f.pageWriteCorruptions--
					html = strings.Replace(html, ` colspan="1"`, "", 1)
				}
				f.pageDesc[id] = html
			}
			writeJSON(w, 200, page)
		case http.MethodDelete:
			if f.deletePageStatus != 0 && !f.pageArchived {
				status := f.deletePageStatus
				f.deletePageStatus = 0
				writeJSON(w, status, map[string]any{"error": "The page should be archived before deleting"})
				return
			}
			f.mu.Lock()
			f.pageDeleted = true
			f.mu.Unlock()
			w.WriteHeader(204)
		default:
			writeJSON(w, 405, map[string]any{"error": "method not allowed"})
		}
	}
}

// trimmedHasSuffix matches a suffix whether or not the request path ends with a
// trailing slash, which Plane's routers accept either way.

// isProjectDetail matches /projects/{id} but not the collections nested under
// it (/projects/{id}/issues, /cycles, ...), which have their own handlers.
func isProjectDetail(path string) bool {
	i := strings.Index(path, "/projects/")
	if i < 0 {
		return false
	}
	rest := strings.Trim(path[i+len("/projects/"):], "/")
	return rest != "" && !strings.Contains(rest, "/")
}

func trimmedHasSuffix(path, suffix string) bool {
	return strings.HasSuffix(strings.TrimRight(path, "/"), suffix)
}

// handleIntake mimics the CE intake routes: the collection is keyed by the
// inbox row, the detail routes by the issue id, and create/update expect the
// issue fields nested under "issue".
func (f *fakePlane) handleIntake(w http.ResponseWriter, r *http.Request) {
	switch {
	case trimmedHasSuffix(r.URL.Path, "/intake-issues") && r.Method == http.MethodGet:
		rows := []any{}
		f.mu.Lock()
		if !f.intakeDeleted && f.intakeName != "" {
			rows = append(rows, f.intakeRowLocked())
		}
		f.mu.Unlock()
		writeJSON(w, 200, map[string]any{"results": rows, "count": len(rows),
			"next_page_results": false, "next_cursor": ""})
	case trimmedHasSuffix(r.URL.Path, "/intake-issues") && r.Method == http.MethodPost:
		issue, _ := f.lastRequest().Body["issue"].(map[string]any)
		name, _ := issue["name"].(string)
		if name == "" {
			writeJSON(w, 400, map[string]any{"error": "Name is required"})
			return
		}
		f.mu.Lock()
		f.intakeName, f.intakeStatus, f.intakeDeleted = name, -2, false
		f.upsertIssueLocked("issue-1", name)
		row := f.intakeRowLocked()
		f.mu.Unlock()
		writeJSON(w, 201, row)
	default:
		if intakeDetailID(r.URL.Path) != "issue-1" {
			writeJSON(w, 404, map[string]any{"error": "The requested resource does not exist."})
			return
		}
		switch r.Method {
		case http.MethodGet:
			f.mu.Lock()
			row := f.intakeRowLocked()
			f.mu.Unlock()
			writeJSON(w, 200, row)
		case http.MethodPatch:
			body := f.lastRequest().Body
			f.mu.Lock()
			if issue, ok := body["issue"].(map[string]any); ok {
				if name, ok := issue["name"].(string); ok {
					f.intakeName = name
				}
			}
			if n, ok := body["status"].(json.Number); ok {
				v, _ := n.Int64()
				f.intakeStatus = int(v)
			}
			row := f.intakeRowLocked()
			f.mu.Unlock()
			writeJSON(w, 200, row)
		case http.MethodDelete:
			f.mu.Lock()
			f.intakeDeleted = true
			if !f.intakeLeavesIssue {
				f.removeIssueLocked("issue-1")
			}
			f.mu.Unlock()
			writeJSON(w, 204, nil)
		default:
			writeJSON(w, 405, map[string]any{"error": "Method not allowed."})
		}
	}
}

func (f *fakePlane) upsertIssueLocked(id, name string) {
	f.removeIssueLocked(id)
	f.issues = append(f.issues, map[string]any{"id": id, "name": name})
}

func (f *fakePlane) removeIssueLocked(id string) {
	kept := make([]map[string]any, 0, len(f.issues))
	for _, item := range f.issues {
		if item["id"] != id {
			kept = append(kept, item)
		}
	}
	f.issues = kept
}

// isIssueDetail reports whether the path addresses one work item rather than a
// sub-collection such as comments or attachments.
func isIssueDetail(path string) bool {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i, part := range parts {
		if part == "issues" && i+2 == len(parts) {
			return true
		}
	}
	return false
}

func issueIDFromPath(path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i, part := range parts {
		if part == "issues" && i+1 < len(parts) {
			return parts[i+1]
		}
	}
	return ""
}

// intakeRowLocked renders one intake row the way CE does: its own id plus the
// nested issue the detail routes are keyed by.
func (f *fakePlane) intakeRowLocked() map[string]any {
	return map[string]any{
		"id":           "inbox-1",
		"status":       f.intakeStatus,
		"issue_detail": map[string]any{"id": "issue-1", "name": f.intakeName},
	}
}

func intakeDetailID(path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i, part := range parts {
		if part == "intake-issues" && i+1 < len(parts) {
			return parts[i+1]
		}
	}
	return ""
}

func pageIDFromPath(path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i, part := range parts {
		if part == "pages" && i+1 < len(parts) {
			return parts[i+1]
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// Tool behaviour against the fake instance
// ---------------------------------------------------------------------------

// harness calls tools over the real JSON-RPC path, exactly like a client would.
type harness struct {
	t      *testing.T
	server *mcp.Server
}

func newHarness(t *testing.T, f *fakePlane) *harness {
	t.Helper()
	cfg := plane.Config{
		BaseURL: f.url(), APIKey: "test-key", Workspace: "acme",
		SessionEmail: "bot@example.com", SessionPassword: "pw",
		Timeout: 5 * time.Second,
	}
	return &harness{
		t: t,
		server: newTestServer(t, Deps{
			Client:         plane.NewClient(cfg),
			App:            plane.NewAppClient(cfg),
			DefaultProject: "proj-1",
			Workspace:      "acme",
		}),
	}
}

func (h *harness) call(name string, args map[string]any) (map[string]any, string) {
	h.t.Helper()
	params := map[string]any{"name": name, "arguments": args}
	raw, err := json.Marshal(params)
	if err != nil {
		h.t.Fatalf("marshal params: %v", err)
	}
	msg := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":` + string(raw) + `}`
	out := h.server.HandleBytes(context.Background(), []byte(msg))
	if out == nil {
		h.t.Fatalf("%s: no response", name)
	}
	var resp struct {
		Result struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		h.t.Fatalf("%s: decode response: %v", name, err)
	}
	text := ""
	if len(resp.Result.Content) > 0 {
		text = resp.Result.Content[0].Text
	}
	if resp.Result.IsError {
		h.t.Fatalf("%s returned a tool error: %s", name, text)
	}
	decoded := map[string]any{}
	if text != "" {
		dec := json.NewDecoder(strings.NewReader(text))
		dec.UseNumber()
		_ = dec.Decode(&decoded)
	}
	return decoded, text
}

func (h *harness) callExpectError(name string, args map[string]any, want string) {
	h.t.Helper()
	params := map[string]any{"name": name, "arguments": args}
	raw, _ := json.Marshal(params)
	msg := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":` + string(raw) + `}`
	out := h.server.HandleBytes(context.Background(), []byte(msg))
	var resp struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		h.t.Fatalf("%s: decode response: %v", name, err)
	}
	if !resp.Result.IsError {
		h.t.Fatalf("%s should have failed", name)
	}
	if want != "" && !strings.Contains(resp.Result.Content[0].Text, want) {
		h.t.Fatalf("%s error %q does not mention %q", name, resp.Result.Content[0].Text, want)
	}
}

func TestListWorkItemsClientSideFilters(t *testing.T) {
	f := newFakePlane(t)
	h := newHarness(t, f)

	all, _ := h.call("list_work_items", map[string]any{"project_id": "proj-1"})
	if all["count"].(json.Number).String() != "2" {
		t.Errorf("unfiltered list should return both items, got %v", all["count"])
	}

	filtered, _ := h.call("list_work_items", map[string]any{"priority": "urgent"})
	if filtered["count"].(json.Number).String() != "1" {
		t.Errorf("priority filter should keep one item, got %v", filtered["count"])
	}
	if filtered["filtered_by"] != "client" {
		t.Errorf("filtered response must be marked filtered_by=client, got %v", filtered["filtered_by"])
	}
	if filtered["scanned"] == nil {
		t.Error("filtered response should report how many items were scanned")
	}
}

func TestCreateWorkItemMapsArguments(t *testing.T) {
	f := newFakePlane(t)
	h := newHarness(t, f)

	h.call("create_work_item", map[string]any{
		"name":        "New bug",
		"priority":    "high",
		"state_id":    "state-9",
		"description": "line one\nline two",
		"assignees":   []any{"u1"},
		"labels":      "l1,l2",
		"target_date": "2025-01-31",
		"parent_id":   "parent-1",
	})

	req, ok := f.find(http.MethodPost, "/issues")
	if !ok {
		t.Fatal("no POST to the issues endpoint")
	}
	body := req.Body
	if body["state"] != "state-9" {
		t.Errorf("state_id should map to the state field, body = %v", body)
	}
	if body["parent"] != "parent-1" {
		t.Errorf("parent_id should map to the parent field, body = %v", body)
	}
	if body["description_html"] == nil {
		t.Error("plain description should be converted to description_html")
	}
	if _, exists := body["description"]; exists {
		t.Error("description must not be sent as-is")
	}
	labels, _ := body["labels"].([]any)
	if len(labels) != 2 {
		t.Errorf("comma separated labels should become a list, got %v", body["labels"])
	}
	if body["priority"] != "high" || body["target_date"] != "2025-01-31" {
		t.Errorf("scalar fields missing: %v", body)
	}
}

func TestDeletePageArchivesFirst(t *testing.T) {
	f := newFakePlane(t)
	f.deletePageStatus = 400
	h := newHarness(t, f)

	out, _ := h.call("delete_page", map[string]any{"page_id": "p-root", "project_id": "proj-1"})
	if out["deleted"] != true {
		t.Fatalf("delete_page should report success, got %v", out)
	}
	if out["auto_archived"] != true {
		t.Errorf("delete_page should report that it archived first, got %v", out["auto_archived"])
	}
	if !f.pageArchived || !f.pageDeleted {
		t.Error("expected archive then delete against the app API")
	}
	if _, ok := f.find(http.MethodPost, "/archive/"); !ok {
		t.Error("archive endpoint was not called")
	}
}

func TestAppendPageContentPreservesExistingHTML(t *testing.T) {
	f := newFakePlane(t)
	f.pageDesc["p-root"] = "<p>existing</p>"
	h := newHarness(t, f)

	out, _ := h.call("append_page_content", map[string]any{
		"page_id": "p-root", "content": "## Added", "format": "markdown",
	})
	if out["verified"] != true {
		t.Errorf("append should verify the stored content, got %v", out["verified"])
	}
	stored := f.pageDesc["p-root"]
	if !strings.HasPrefix(stored, "<p>existing</p>") {
		t.Errorf("existing content was lost: %q", stored)
	}
	if !strings.Contains(stored, "<h2>Added</h2>") {
		t.Errorf("markdown was not appended as HTML: %q", stored)
	}
	req, ok := f.find(http.MethodPatch, "/description/")
	if !ok {
		t.Fatal("append_page_content should PATCH the description endpoint")
	}
	if req.Body["description_html"] != stored {
		t.Error("PATCH payload does not match the stored description")
	}
}

// Plane rewrites rich text on save: "<hr/>" comes back as "<hr>". A successful
// append must still be reported as verified, otherwise every real append looks
// like a dropped write.
func TestAppendPageContentVerifiesNormalizedHTML(t *testing.T) {
	f := newFakePlane(t)
	f.normalizePageWrites = true
	f.pageDesc["p-root"] = "<p>existing</p>"
	h := newHarness(t, f)

	out, _ := h.call("append_page_content", map[string]any{"page_id": "p-root", "content": "added"})
	if out["verified"] != true {
		t.Errorf("verified = %v, want true when Plane only normalizes the HTML; stored %q",
			out["verified"], f.pageDesc["p-root"])
	}
	if stored := f.pageDesc["p-root"]; !strings.Contains(stored, "<hr><p>added</p>") {
		t.Errorf("unexpected stored content: %q", stored)
	}
}

// A silently dropped write must not be reported as verified just because the
// page already contained the appended fragment.
func TestAppendPageContentDoesNotTrustDuplicateContent(t *testing.T) {
	f := newFakePlane(t)
	f.pageDesc["p-root"] = "<p>existing</p><hr/><p>same line</p>"
	f.ignoreDescriptionPatch = true
	h := newHarness(t, f)

	out, _ := h.call("append_page_content", map[string]any{
		"page_id": "p-root", "content": "same line", "format": "text",
	})
	if out["verified"] != false {
		t.Errorf("verified = %v, want false when the write was dropped", out["verified"])
	}
}

// Identifiers become URL path segments, so a value that could add segments must
// be rejected before any request is sent.
func TestIdentifiersCannotEscapeThePath(t *testing.T) {
	f := newFakePlane(t)
	h := newHarness(t, f)

	for _, hostile := range []string{"../other", "pid/extra", "pid?x=1", "..", "a b"} {
		h.callExpectError("list_pages", map[string]any{"project_id": hostile}, "is not a valid Plane identifier")
	}
	if len(f.requests) != 0 {
		t.Errorf("hostile identifiers reached the network: %+v", f.requests)
	}
}

// A browser session belongs to one workspace, so a per-request workspace
// override cannot be honoured and must fail instead of touching another account.
func TestSessionToolsRejectIdentityOverride(t *testing.T) {
	f := newFakePlane(t)
	h := newHarness(t, f)

	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_pages","arguments":{}}}`
	for _, tc := range []struct {
		name string
		ctx  context.Context
	}{
		{"workspace", mcp.WithRequestCredentials(context.Background(), "", "other-ws")},
		{"api key", mcp.WithRequestCredentials(context.Background(), "other-key", "")},
	} {
		out := h.server.HandleBytes(tc.ctx, []byte(call))
		if !bytes.Contains(out, []byte("browser session")) {
			t.Errorf("%s override: expected a session-identity error, got %s", tc.name, out)
		}
	}
	if len(f.requests) != 0 {
		t.Errorf("the request was still sent: %+v", f.requests)
	}
}

func TestMovePageGuardsNestingAndSendsNull(t *testing.T) {
	f := newFakePlane(t)
	h := newHarness(t, f)

	h.callExpectError("move_page", map[string]any{
		"page_id": "p-root", "parent_id": "p-parent",
	}, "confirm_nesting")

	out, _ := h.call("move_page", map[string]any{
		"page_id": "p-root", "parent_id": "p-parent", "confirm_nesting": true,
	})
	if out["ce_warning"] == nil {
		t.Error("nesting should warn that CE hides sub-pages")
	}

	// Moving back to the root must send an explicit JSON null.
	h.call("move_page", map[string]any{"page_id": "p-root", "parent_id": "null"})
	req := f.lastRequest()
	if req.Method != http.MethodPatch || !strings.Contains(req.Path, "/pages/p-root/") {
		t.Fatalf("no PATCH for the page, last request was %s %s", req.Method, req.Path)
	}
	if v, exists := req.Body["parent"]; !exists || v != nil {
		t.Errorf(`moving to the root must send "parent": null, got %v (present=%v)`, v, exists)
	}

	h.callExpectError("move_page", map[string]any{
		"page_id": "p-root", "target_project_id": "other-project",
	}, "not supported")
}

func TestListPagesHidesArchivedAndNested(t *testing.T) {
	f := newFakePlane(t)
	h := newHarness(t, f)

	out, _ := h.call("list_pages", map[string]any{"project_id": "proj-1"})
	if out["count"].(json.Number).String() != "1" {
		t.Errorf("archived pages should be hidden by default, got %v", out["count"])
	}
	if out["archived_hidden"] == nil {
		t.Error("the number of hidden archived pages should be reported")
	}

	withArchived, _ := h.call("list_pages", map[string]any{"include_archived": true})
	if withArchived["count"].(json.Number).String() != "2" {
		t.Errorf("include_archived should return both pages, got %v", withArchived["count"])
	}
}

func TestGetPageExplainsNested404(t *testing.T) {
	f := newFakePlane(t)
	h := newHarness(t, f)

	h.callExpectError("get_page", map[string]any{"page_id": "p-nested"}, "parent")

	page, _ := h.call("get_page", map[string]any{"page_id": "p-root"})
	if page["web_url"] == nil {
		t.Error("get_page should include a browser URL")
	}
}

// The default response is the original one: format=html must not add the keys the
// derived views carry, so a caller that has not asked for a view sees no change.
func TestGetPageDefaultKeepsOriginalShape(t *testing.T) {
	f := newFakePlane(t)
	h := newHarness(t, f)

	page, _ := h.call("get_page", map[string]any{"page_id": "p-root"})
	if _, ok := page["description_html"]; !ok {
		t.Fatalf("default get_page must still return description_html: %v", page)
	}
	for _, key := range []string{"format", "rev", "blocks", "content", "unsupported", "note"} {
		if _, ok := page[key]; ok {
			t.Errorf("default get_page leaked view-only key %q: %v", key, page)
		}
	}
}

func TestPageToolsRequireSession(t *testing.T) {
	f := newFakePlane(t)
	cfg := plane.Config{BaseURL: f.url(), APIKey: "k", Workspace: "acme", Timeout: 5 * time.Second}
	server := newTestServer(t, Deps{
		Client: plane.NewClient(cfg), App: plane.NewAppClient(cfg), Workspace: "acme",
	})
	h := &harness{t: t, server: server}
	h.callExpectError("list_pages", map[string]any{"project_id": "proj-1"}, "PLANE_SESSION_EMAIL")
	h.callExpectError("manage_work_item_archive", map[string]any{
		"project_id": "proj-1", "work_item_id": "i1", "archive": true,
	}, "PLANE_SESSION_EMAIL")
}

func TestAttachmentUploadFlow(t *testing.T) {
	f := newFakePlane(t)
	h := newHarness(t, f)

	out, _ := h.call("upload_work_item_attachment", map[string]any{
		"project_id": "proj-1", "work_item_id": "w1",
		"text": "hello", "name": "note.txt",
	})
	if out["uploaded"] != true {
		t.Fatalf("upload should succeed, got %v", out)
	}
	if _, ok := f.find(http.MethodPost, "/uploads"); !ok {
		t.Error("the pre-signed object-store upload was not performed")
	}
	attachment, _ := out["attachment"].(map[string]any)
	if attachment["verified"] != true {
		t.Errorf("upload should verify the attachment, got %v", attachment)
	}

	link, _ := h.call("get_work_item_attachment_download_url", map[string]any{
		"project_id": "proj-1", "work_item_id": "w1", "attachment_id": "att-1",
	})
	if !strings.Contains(link["download_url"].(string), "/presigned/") {
		t.Errorf("download URL should be the redirect target, got %v", link["download_url"])
	}

	read, text := h.call("read_work_item_attachment", map[string]any{
		"project_id": "proj-1", "work_item_id": "w1", "attachment_id": "att-1",
	})
	if !strings.Contains(text, "hello") {
		t.Errorf("text attachment should be returned inline, got %q / %v", text, read)
	}
}

func TestGetPQLReferenceStatesCENoSupport(t *testing.T) {
	f := newFakePlane(t)
	h := newHarness(t, f)
	out, _ := h.call("get_pql_reference", nil)
	if out["pql_supported"] != false {
		t.Error("CE must be reported as not supporting PQL")
	}
	if !strings.Contains(out["reference"].(string), "client-side") &&
		!strings.Contains(out["reference"].(string), "client side") {
		t.Error("reference should point at the client-side alternative")
	}
}

// A model decides what to send from the schema alone, so an argument the handler
// treats as mandatory has to be declared as required. Regression guard for the
// work-item child tools, which used to leave work_item_id optional.
func TestResourceToolsDeclareRequiredIDs(t *testing.T) {
	cfg := plane.Config{BaseURL: "https://plane.example.com", APIKey: "k", Workspace: "acme", Timeout: time.Second}
	server := newTestServer(t, Deps{Client: plane.NewClient(cfg), App: plane.NewAppClient(cfg), Workspace: "acme"})

	want := map[string][]string{
		"list_work_item_comments":               {"work_item_id"},
		"retrieve_work_item_comment":            {"work_item_id", "comment_id"},
		"create_work_item_comment":              {"work_item_id"},
		"update_work_item_comment":              {"work_item_id", "comment_id"},
		"delete_work_item_comment":              {"work_item_id", "comment_id"},
		"list_work_item_links":                  {"work_item_id"},
		"retrieve_work_item_link":               {"work_item_id", "link_id"},
		"update_work_item_link":                 {"work_item_id", "link_id"},
		"delete_work_item_link":                 {"work_item_id", "link_id"},
		"list_work_item_activities":             {"work_item_id"},
		"retrieve_work_item_activity":           {"work_item_id", "activity_id"},
		"list_work_item_attachments":            {"work_item_id"},
		"upload_work_item_attachment":           {"work_item_id"},
		"delete_work_item_attachment":           {"work_item_id", "attachment_id"},
		"read_work_item_attachment":             {"work_item_id", "attachment_id"},
		"get_work_item_attachment_download_url": {"work_item_id", "attachment_id"},
		"list_work_item_relations":              {"work_item_id"},
		"create_work_item_relation":             {"work_item_id", "relation_type", "issues"},
		"retrieve_work_item":                    {"work_item_id"},
		"delete_work_item":                      {"work_item_id"},
		"get_page":                              {"page_id"},
		"delete_page":                           {"page_id"},
		"append_page_content":                   {"page_id", "content"},
		"list_cycle_work_items":                 {"cycle_id"},
		"list_module_work_items":                {"module_id"},
	}

	tools := map[string]map[string]any{}
	for _, tool := range server.Tools() {
		tools[tool.Name] = tool.InputSchema
	}
	for name, ids := range want {
		schema, ok := tools[name]
		if !ok {
			t.Errorf("%s is not registered", name)
			continue
		}
		required, _ := schema["required"].([]string)
		have := map[string]bool{}
		for _, r := range required {
			have[r] = true
		}
		for _, id := range ids {
			if !have[id] {
				t.Errorf("%s does not declare %q as required (required=%v)", name, id, required)
			}
		}
	}
}

// A 200 initiate response without an asset id means Plane created a pre-signed
// slot but attached nothing. Reporting "uploaded" there is a lie the caller
// cannot detect, so the tool must fail instead.
func TestAttachmentUploadWithoutIDIsAnError(t *testing.T) {
	f := newFakePlane(t)
	f.uploadWithoutID = true
	h := newHarness(t, f)

	h.callExpectError("upload_work_item_attachment", map[string]any{
		"project_id": "proj-1", "work_item_id": "w1",
		"text": "hello", "name": "note.txt",
	}, "no attachment id")
}

// The verification verdict has to be visible at the top level, because the
// nested attachment object is not what a caller reaches for first.
func TestAttachmentUploadSurfacesVerification(t *testing.T) {
	f := newFakePlane(t)
	h := newHarness(t, f)

	out, _ := h.call("upload_work_item_attachment", map[string]any{
		"project_id": "proj-1", "work_item_id": "w1",
		"text": "hello", "name": "note.txt",
	})
	if out["verified"] != true {
		t.Errorf("top-level verified = %v, want true (response %v)", out["verified"], out)
	}
}

// Every tool must fail cleanly when called without arguments: no panic, and no
// request to a path with an empty segment, which is what a missing required id
// degrades into when the handler forgets to validate it first.
func TestEveryToolSurvivesEmptyArguments(t *testing.T) {
	f := newFakePlane(t)
	h := newHarness(t, f)

	for _, tool := range h.server.Tools() {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("tool %q panicked on empty arguments: %v", tool.Name, r)
				}
			}()
			_, _ = tool.Handler(mcp.Context{GoCtx: context.Background()}, mcp.NewArgs(map[string]any{}))
		}()
	}

	if len(f.requests) == 0 {
		t.Fatal("no request reached the fake API: the smoke test proved nothing")
	}
	for _, req := range f.requests {
		if strings.Contains(req.Path, "//") {
			t.Errorf("%s %q has an empty path segment; a required id was used without validation", req.Method, req.Path)
		}
	}
}

// The page list must follow a paginated envelope instead of silently returning
// only the first chunk.
func TestListPagesFollowsPaginatedEnvelope(t *testing.T) {
	f := newFakePlane(t)
	f.pageListPaginated = true
	f.pages = []map[string]any{
		{"id": "p1", "name": "one", "parent": nil, "archived_at": nil},
		{"id": "p2", "name": "two", "parent": nil, "archived_at": nil},
	}
	h := newHarness(t, f)

	out, _ := h.call("list_pages", map[string]any{"project_id": "proj-1"})
	if fmt.Sprint(out["count"]) != "2" {
		t.Fatalf("count = %v, want both pages from the paginated envelope: %v", out["count"], out)
	}
}

// An empty 200 body is not "this project has no pages"; the caller must be able
// to tell a broken response from an empty project.
func TestListPagesRejectsUnreadableResponse(t *testing.T) {
	f := newFakePlane(t)
	f.pageListEmptyBody = true
	h := newHarness(t, f)

	h.callExpectError("list_pages", map[string]any{"project_id": "proj-1"}, "empty body")
}

// Appending must not proceed when the current content cannot be read, because
// the write would replace the existing body with only the new fragment.
func TestAppendPageContentRefusesUnreadableDetail(t *testing.T) {
	f := newFakePlane(t)
	f.pageDetailAsArray = true
	h := newHarness(t, f)

	h.callExpectError("append_page_content", map[string]any{
		"project_id": "proj-1", "page_id": "p-root", "content": "new",
	}, "before appending")
	if req, ok := f.find(http.MethodPatch, "/description/"); ok {
		t.Errorf("a failed read must not be followed by a write, got %s %s", req.Method, req.Path)
	}
}

// Growth caused by somebody else's edit must not be reported as this append
// having been stored.
func TestAppendPageContentRejectsUnrelatedGrowth(t *testing.T) {
	f := newFakePlane(t)
	h := newHarness(t, f)
	f.mu.Lock()
	f.pageDesc["p-root"] = "<p>same</p>"
	f.mu.Unlock()

	// The PATCH is dropped, but the page grows through unrelated content, which
	// is what made a length-and-substring check report success.
	f.ignoreDescriptionPatch = true
	f.unrelatedVisitor = "<p>someone else</p>"

	out, _ := h.call("append_page_content", map[string]any{
		"project_id": "proj-1", "page_id": "p-root", "content": "same", "format": "html",
	})
	if out["verified"] == true {
		t.Errorf("verified must be false when the write was dropped: %v", out)
	}
}

// PROJ-42 never appears in a title; the numeric part must reach sequence_id.
func TestSearchByIdentifierMatchesSequence(t *testing.T) {
	f := newFakePlane(t)
	h := newHarness(t, f)

	out, _ := h.call("search_work_items", map[string]any{
		"project_id": "proj-1", "query": "PROJ-2",
	})
	if fmt.Sprint(out["count"]) != "1" {
		t.Fatalf("count = %v, want the work item with sequence_id 2: %v", out["count"], out)
	}
}

// per_page is the caller's knob; it must not be overwritten.
// CE rejects a flat intake payload with "Name is required", so the issue fields
// must travel nested under "issue".
func TestCreateIntakeWorkItemNestsIssueFields(t *testing.T) {
	f := newFakePlane(t)
	h := newHarness(t, f)

	out, _ := h.call("create_intake_work_item", map[string]any{"name": "Triage me", "priority": "high"})
	req, ok := f.find(http.MethodPost, "/intake-issues")
	if !ok {
		t.Fatal("create_intake_work_item did not POST the intake collection")
	}
	issue, ok := req.Body["issue"].(map[string]any)
	if !ok {
		t.Fatalf("payload must nest the issue fields, got %v", req.Body)
	}
	if issue["name"] != "Triage me" || issue["priority"] != "high" {
		t.Errorf("nested issue = %v, want name and priority", issue)
	}
	if _, flat := req.Body["name"]; flat {
		t.Error("name must not be sent flat; CE ignores it")
	}
	if out["work_item_id"] != "issue-1" {
		t.Errorf("create must expose the issue id as work_item_id, got %v", out["work_item_id"])
	}
	if out["id"] != "inbox-1" {
		t.Errorf("create must keep the intake row id as id, got %v", out["id"])
	}
}

// The intake row id and the issue id are different values; the detail route is
// keyed by the issue id, so passing the row id must still work.
func TestRetrieveIntakeWorkItemAcceptsRowID(t *testing.T) {
	f := newFakePlane(t)
	f.intakeName = "Triage me"
	h := newHarness(t, f)

	out, _ := h.call("retrieve_intake_work_item", map[string]any{"work_item_id": "inbox-1"})
	detail, _ := out["issue_detail"].(map[string]any)
	if detail["name"] != "Triage me" {
		t.Errorf("row id was not resolved to the issue id: %v", out)
	}
	if out["work_item_id"] != "issue-1" {
		t.Errorf("retrieve should report the issue id, got %v", out["work_item_id"])
	}
}

func TestListIntakeWorkItemsExposesIssueID(t *testing.T) {
	f := newFakePlane(t)
	f.intakeName = "Triage me"
	h := newHarness(t, f)

	out, _ := h.call("list_intake_work_items", nil)
	rows, _ := out["results"].([]any)
	if len(rows) != 1 {
		t.Fatalf("results = %v, want one intake row", out["results"])
	}
	row, _ := rows[0].(map[string]any)
	if row["work_item_id"] != "issue-1" {
		t.Errorf("list rows must carry the issue id, got %v", row)
	}
}

// A flat PATCH is accepted by CE but silently ignored, so the update must nest.
func TestUpdateIntakeWorkItemNestsIssueFields(t *testing.T) {
	f := newFakePlane(t)
	f.intakeName = "Triage me"
	h := newHarness(t, f)

	out, _ := h.call("update_intake_work_item", map[string]any{
		"work_item_id": "issue-1", "name": "Renamed", "status": 1,
	})
	var nested, status map[string]any
	for _, req := range f.requests {
		if req.Method != http.MethodPatch || !strings.Contains(req.Path, "/intake-issues/") {
			continue
		}
		if _, ok := req.Body["issue"]; ok {
			nested = req.Body
		}
		if _, ok := req.Body["status"]; ok {
			status = req.Body
		}
	}
	if nested == nil {
		t.Fatal("update_intake_work_item never sent the nested issue fields")
	}
	if issue, _ := nested["issue"].(map[string]any); issue["name"] != "Renamed" {
		t.Errorf("payload must nest the issue fields, got %v", nested)
	}
	// CE ignores the nested object when status rides along, so status has to be
	// a separate request.
	if status == nil || fmt.Sprint(status["status"]) != "1" {
		t.Errorf("status must be sent in its own request, got %v", status)
	}
	if _, both := status["issue"]; both {
		t.Error("status and issue must not share one payload; CE drops the issue fields")
	}
	detail, _ := out["issue_detail"].(map[string]any)
	if detail["name"] != "Renamed" {
		t.Errorf("update response = %v, want the renamed issue", out)
	}
}

// A pending intake item disappears together with the intake row.
func TestDeleteIntakeWorkItemPendingLeavesNothing(t *testing.T) {
	f := newFakePlane(t)
	h := newHarness(t, f)
	h.call("create_intake_work_item", map[string]any{"name": "Triage me"})

	out, _ := h.call("delete_intake_work_item", map[string]any{"work_item_id": "issue-1"})
	if out["deleted"] != true {
		t.Errorf("delete_intake_work_item = %v, want deleted", out)
	}
	if out["work_item_deleted"] != false {
		t.Errorf("work_item_deleted = %v, want false: CE removed the item with the row", out["work_item_deleted"])
	}
	if _, ok := f.find(http.MethodDelete, "/issues/issue-1"); ok {
		t.Error("work item should not be deleted twice")
	}
}

// Once accepted, the item is a normal work item and CE keeps it when only the
// intake row is deleted; reporting success there would leave it in the project.
func TestDeleteIntakeWorkItemRemovesAcceptedWorkItem(t *testing.T) {
	f := newFakePlane(t)
	f.intakeLeavesIssue = true
	h := newHarness(t, f)
	h.call("create_intake_work_item", map[string]any{"name": "Triage me"})

	out, _ := h.call("delete_intake_work_item", map[string]any{"work_item_id": "issue-1"})
	if out["work_item_deleted"] != true {
		t.Errorf("work_item_deleted = %v, want true for an accepted item", out["work_item_deleted"])
	}
	if _, ok := f.find(http.MethodDelete, "/issues/issue-1"); !ok {
		t.Error("the accepted work item was left behind")
	}
}

// Intake cannot be used until the project enables the view; the field has to be
// reachable through the project tools.
func TestProjectToolsForwardIntakeView(t *testing.T) {
	f := newFakePlane(t)
	h := newHarness(t, f)

	h.call("create_project", map[string]any{"name": "Demo", "identifier": "DEMO", "intake_view": true})
	req, ok := f.find(http.MethodPost, "/projects")
	if !ok {
		t.Fatal("create_project did not POST the project collection")
	}
	if req.Body["intake_view"] != true {
		t.Errorf("create_project intake_view = %v, want true", req.Body["intake_view"])
	}

	h.call("update_project", map[string]any{"project_id": "proj-1", "intake_view": true})
	patched, ok := f.find(http.MethodPatch, "/projects/proj-1")
	if !ok {
		t.Fatal("update_project did not PATCH the project")
	}
	if patched.Body["intake_view"] != true {
		t.Errorf("update_project intake_view = %v, want true", patched.Body["intake_view"])
	}
}

func TestSearchHonorsPerPage(t *testing.T) {
	f := newFakePlane(t)
	h := newHarness(t, f)

	h.call("search_work_items", map[string]any{"project_id": "proj-1", "query": "login", "per_page": 25})
	req, ok := f.find(http.MethodGet, "/issues/")
	if !ok {
		t.Fatal("no issues request was recorded")
	}
	if !strings.Contains(req.Query, "per_page=25") {
		t.Errorf("query = %q, want per_page=25", req.Query)
	}
}

// expand=state turns the field into an object; filtering by state must still work.
func TestListWorkItemsFiltersExpandedState(t *testing.T) {
	f := newFakePlane(t)
	f.expandIssueState = true
	h := newHarness(t, f)

	out, _ := h.call("list_work_items", map[string]any{
		"project_id": "proj-1", "state_id": "s1", "expand": "state",
	})
	if fmt.Sprint(out["count"]) != "1" {
		t.Fatalf("count = %v, want the item in state s1: %v", out["count"], out)
	}
}

// fields must not strip the properties a client-side filter depends on.
func TestListWorkItemsDropsFieldsWhenFiltering(t *testing.T) {
	f := newFakePlane(t)
	h := newHarness(t, f)

	out, _ := h.call("list_work_items", map[string]any{
		"project_id": "proj-1", "priority": "urgent", "fields": "id,name",
	})
	req, ok := f.find(http.MethodGet, "/issues/")
	if !ok {
		t.Fatal("no issues request was recorded")
	}
	if strings.Contains(req.Query, "fields=") {
		t.Errorf("query = %q, fields must be dropped while filtering client-side", req.Query)
	}
	if out["fields_ignored"] != true {
		t.Errorf("the response must say fields was ignored: %v", out)
	}
	if fmt.Sprint(out["count"]) != "1" {
		t.Errorf("count = %v, want the urgent item", out["count"])
	}
}

// archived is not optional: the handler needs it, so the schema must say so.
func TestArchiveToolsRequireArchivedFlag(t *testing.T) {
	f := newFakePlane(t)
	h := newHarness(t, f)
	for _, name := range []string{"manage_cycle_archive", "manage_module_archive"} {
		tool := h.toolSchema(name)
		required, _ := tool["required"].([]string)
		found := false
		for _, key := range required {
			if key == "archived" {
				found = true
			}
		}
		if !found {
			t.Errorf("%s must declare archived as required, got %v", name, required)
		}
	}
}

// The upstream error must not echo the pre-signed URL or its form credentials.
func TestUploadErrorDoesNotLeakPresignedFields(t *testing.T) {
	f := newFakePlane(t)
	f.uploadWithoutID = true
	h := newHarness(t, f)

	_, text := h.callExpectErrorText("upload_work_item_attachment", map[string]any{
		"project_id": "proj-1", "work_item_id": "w1", "text": "hello", "name": "note.txt",
	})
	for _, secret := range []string{"SECRET_SIGNATURE", "SECRET_POLICY", "X-Amz-Signature"} {
		if strings.Contains(text, secret) {
			t.Errorf("error leaked %q: %s", secret, text)
		}
	}
}

// toolSchema returns the input schema of a registered tool.
func (h *harness) toolSchema(name string) map[string]any {
	for _, tool := range h.server.Tools() {
		if tool.Name == name {
			return tool.InputSchema
		}
	}
	h.t.Fatalf("tool %q is not registered", name)
	return nil
}

// callExpectErrorText asserts the call failed and returns the tool's message.
func (h *harness) callExpectErrorText(name string, args map[string]any) (map[string]any, string) {
	h.t.Helper()
	params := map[string]any{"name": name, "arguments": args}
	raw, _ := json.Marshal(params)
	msg := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":` + string(raw) + `}`
	out := h.server.HandleBytes(context.Background(), []byte(msg))
	var resp struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		h.t.Fatalf("%s: decode response: %v", name, err)
	}
	if !resp.Result.IsError {
		h.t.Fatalf("%s should have failed", name)
	}
	text := ""
	if len(resp.Result.Content) > 0 {
		text = resp.Result.Content[0].Text
	}
	return map[string]any{}, text
}

// pageDoc mirrors markup taken from a real Plane page: editor classes, an emoji
// span, a table with cell spans and the horizontal-rule div.
const pageDoc = `<p class="editor-paragraph-block">Welcome to your <strong>Project Pages</strong>.</p>` +
	`<div class="py-4 border-strong-1" data-type="horizontalRule"><div></div></div>` +
	`<h2 class="editor-heading-block"><span data-name="compass" data-type="emoji">🧭</span> Design</h2>` +
	`<table><tbody><tr style=""><th colspan="1" rowspan="1" colwidth="150" background="none">` +
	`<p class="editor-paragraph-block">Term</p></th></tr><tr style=""><td colspan="1" rowspan="1" ` +
	`colwidth="150" background="none"><p class="editor-paragraph-block">CE</p></td></tr></tbody></table>`

func TestGetPageFormatViews(t *testing.T) {
	f := newFakePlane(t)
	f.pageDesc["p-root"] = pageDoc
	h := newHarness(t, f)

	raw, _ := h.call("get_page", map[string]any{"page_id": "p-root"})
	if raw["description_html"] != pageDoc {
		t.Fatal("the default format must keep returning description_html unchanged")
	}

	js, _ := h.call("get_page", map[string]any{"page_id": "p-root", "format": "json"})
	if _, ok := js["description_html"]; ok {
		t.Error("format=json still returned the raw HTML body")
	}
	if js["rev"] == "" || js["rev"] == nil {
		t.Error("format=json must return a rev for the write side")
	}
	blocks, ok := js["blocks"].([]any)
	if !ok || len(blocks) != 4 {
		t.Fatalf("expected 4 blocks, got %v", js["blocks"])
	}

	md, _ := h.call("get_page", map[string]any{"page_id": "p-root", "format": "markdown"})
	content, _ := md["content"].(string)
	if !strings.Contains(content, "**Project Pages**") || !strings.Contains(content, "| Term |") {
		t.Errorf("markdown view is wrong: %q", content)
	}
	if strings.Contains(content, "editor-paragraph-block") {
		t.Error("markdown view leaked an editor class")
	}

	txt, _ := h.call("get_page", map[string]any{"page_id": "p-root", "format": "text"})
	plain, _ := txt["content"].(string)
	if strings.Contains(plain, "<") || !strings.Contains(plain, "Term") {
		t.Errorf("text view is wrong: %q", plain)
	}

	h.callExpectError("get_page", map[string]any{"page_id": "p-root", "format": "pdf"}, "unknown format")
}

func TestEditPageKeepsUntouchedBlocks(t *testing.T) {
	f := newFakePlane(t)
	f.pageDesc["p-root"] = pageDoc
	h := newHarness(t, f)

	js, _ := h.call("get_page", map[string]any{"page_id": "p-root", "format": "json"})
	rev, _ := js["rev"].(string)
	out, _ := h.call("edit_page", map[string]any{
		"page_id": "p-root", "rev": rev,
		"edits": []any{map[string]any{"i": 0, "c": "rewritten **body**"}},
	})
	if out["verified"] != true || out["byte_exact"] != true {
		t.Fatalf("edit was not verified byte for byte: %v", out)
	}
	stored := f.pageDesc["p-root"]
	if !strings.Contains(stored, `<p class="editor-paragraph-block">rewritten <strong>body</strong></p>`) {
		t.Errorf("edited block is wrong: %q", stored)
	}
	if !strings.Contains(stored, `colspan="1" rowspan="1" colwidth="150"`) {
		t.Error("the untouched table lost its cell attributes")
	}
	if out["rev"] == rev {
		t.Error("the rev must change after a write")
	}
}

func TestEditPageCellAndInsert(t *testing.T) {
	f := newFakePlane(t)
	f.pageDesc["p-root"] = pageDoc
	h := newHarness(t, f)

	js, _ := h.call("get_page", map[string]any{"page_id": "p-root", "format": "json"})
	rev, _ := js["rev"].(string)
	out, _ := h.call("edit_page", map[string]any{
		"page_id": "p-root", "rev": rev,
		"edits": []any{
			map[string]any{"i": 3, "cell": []any{1, 0}, "c": "Community Edition"},
			map[string]any{"i": 2, "insert": "p", "c": "added line"},
		},
	})
	if out["verified"] != true {
		t.Fatalf("edits were not verified: %v", out)
	}
	stored := f.pageDesc["p-root"]
	if !strings.Contains(stored, `>Community Edition</p>`) {
		t.Errorf("cell edit did not land: %q", stored)
	}
	if !strings.Contains(stored, `<p class="editor-paragraph-block">added line</p>`) {
		t.Errorf("insert did not land: %q", stored)
	}
}

func TestEditPageRefusesStaleRev(t *testing.T) {
	f := newFakePlane(t)
	f.pageDesc["p-root"] = pageDoc
	h := newHarness(t, f)

	h.callExpectError("edit_page", map[string]any{
		"page_id": "p-root", "rev": "deadbeefdeadbeef",
		"edits": []any{map[string]any{"i": 0, "c": "x"}},
	}, "rev mismatch")
	if f.pageDesc["p-root"] != pageDoc {
		t.Error("a refused edit must not write")
	}
}

// If the instance (or a concurrent writer) damages an untouched block, the edit
// must be undone instead of leaving a silently flattened page behind.
func TestEditPageRollsBackWhenVerificationFails(t *testing.T) {
	f := newFakePlane(t)
	f.pageDesc["p-root"] = pageDoc
	h := newHarness(t, f)

	js, _ := h.call("get_page", map[string]any{"page_id": "p-root", "format": "json"})
	rev, _ := js["rev"].(string)
	f.pageWriteCorruptions = 1 // only the edit write is damaged; the rollback is clean

	h.callExpectError("edit_page", map[string]any{
		"page_id": "p-root", "rev": rev,
		"edits": []any{map[string]any{"i": 0, "c": "x"}},
	}, "rolled back")
	if f.pageDesc["p-root"] != pageDoc {
		t.Errorf("rollback did not restore the original bytes: %q", f.pageDesc["p-root"])
	}
}

func TestEditPageRejectsBadEdits(t *testing.T) {
	f := newFakePlane(t)
	f.pageDesc["p-root"] = pageDoc
	h := newHarness(t, f)
	js, _ := h.call("get_page", map[string]any{"page_id": "p-root", "format": "json"})
	rev, _ := js["rev"].(string)

	h.callExpectError("edit_page", map[string]any{
		"page_id": "p-root", "rev": rev,
		"edits": []any{map[string]any{"i": 99, "c": "x"}},
	}, "out of range")
	h.callExpectError("edit_page", map[string]any{
		"page_id": "p-root", "rev": rev,
		"edits": []any{map[string]any{"i": 3, "c": "x"}},
	}, "cell:[row,col]")
	h.callExpectError("edit_page", map[string]any{
		"page_id": "p-root", "rev": rev, "edits": []any{},
	}, "empty")
	h.callExpectError("edit_page", map[string]any{
		"page_id": "p-root", "rev": rev,
		"edits": []any{map[string]any{"c": "no index"}},
	}, `missing an integer "i"`)
}
