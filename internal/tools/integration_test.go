//go:build integration

// Package tools integration tests run against a real Plane Community Edition
// instance. They are excluded from normal builds:
//
//	PLANE_BASE_URL=... PLANE_API_KEY=... PLANE_WORKSPACE_SLUG=... PLANE_PROJECT_ID=... \
//	PLANE_SESSION_EMAIL=... PLANE_SESSION_PASSWORD=... \
//	GOWORK=off go test -tags integration ./internal/tools/ -v
//
// Set PLANE_TEST_ALLOW_WRITES=1 to run the write lifecycle. Every created object
// is deleted again in a cleanup step, and any cleanup failure is reported.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kurosann/plane-ce-mcp/internal/mcp"
	"github.com/kurosann/plane-ce-mcp/internal/plane"
)

func liveConfig(t *testing.T) plane.Config {
	t.Helper()
	cfg := plane.Config{
		BaseURL:          strings.TrimSpace(os.Getenv("PLANE_BASE_URL")),
		APIKey:           strings.TrimSpace(os.Getenv("PLANE_API_KEY")),
		Workspace:        strings.TrimSpace(os.Getenv("PLANE_WORKSPACE_SLUG")),
		DefaultProjectID: strings.TrimSpace(os.Getenv("PLANE_PROJECT_ID")),
		SessionEmail:     strings.TrimSpace(os.Getenv("PLANE_SESSION_EMAIL")),
		SessionPassword:  os.Getenv("PLANE_SESSION_PASSWORD"),
		SessionCookie:    strings.TrimSpace(os.Getenv("PLANE_SESSION_COOKIE")),
		Timeout:          45 * time.Second,
	}
	if cfg.BaseURL == "" || cfg.APIKey == "" || cfg.Workspace == "" || cfg.DefaultProjectID == "" {
		t.Skip("set PLANE_BASE_URL, PLANE_API_KEY, PLANE_WORKSPACE_SLUG and PLANE_PROJECT_ID to run integration tests")
	}
	origin, err := plane.NormalizeBaseURL(cfg.BaseURL)
	if err != nil {
		t.Fatalf("normalize base URL: %v", err)
	}
	cfg.BaseURL = origin
	return cfg
}

// liveHarness drives the real server through the JSON-RPC surface.
type liveHarness struct {
	t      *testing.T
	server *mcp.Server
	proj   string
	appOK  bool
}

func newLiveHarness(t *testing.T) *liveHarness {
	t.Helper()
	cfg := liveConfig(t)
	client := plane.NewClient(cfg)
	app := plane.NewAppClient(cfg)
	server := mcp.NewServer(mcp.ServerInfo{Name: "plane-ce-mcp", Version: "test"})
	server.Logger = silentLoggerForTest()
	RegisterAll(server, Deps{Client: client, App: app, DefaultProject: cfg.DefaultProjectID, Workspace: cfg.Workspace})
	return &liveHarness{t: t, server: server, proj: cfg.DefaultProjectID, appOK: app.Available()}
}

func (h *liveHarness) call(name string, args map[string]any) (map[string]any, string) {
	h.t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	if _, ok := args["project_id"]; !ok && name != "get_me" && name != "list_projects" && name != "get_workspace_members" {
		args["project_id"] = h.proj
	}
	params, _ := json.Marshal(map[string]any{"name": name, "arguments": args})
	msg := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":` + string(params) + `}`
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
	text := ""
	if len(resp.Result.Content) > 0 {
		text = resp.Result.Content[0].Text
	}
	if resp.Result.IsError {
		h.t.Fatalf("%s failed: %s", name, text)
	}
	decoded := map[string]any{}
	if strings.HasPrefix(strings.TrimSpace(text), "{") {
		dec := json.NewDecoder(strings.NewReader(text))
		dec.UseNumber()
		if err := dec.Decode(&decoded); err != nil {
			h.t.Fatalf("%s: response body is not valid JSON: %v (first 200 bytes: %.200s)", name, err, text)
		}
	}
	return decoded, text
}

// tryCall is call without failing the test; used by cleanup.
func (h *liveHarness) tryCall(name string, args map[string]any) error {
	params, _ := json.Marshal(map[string]any{"name": name, "arguments": args})
	msg := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":` + string(params) + `}`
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
		return err
	}
	if resp.Result.IsError {
		if len(resp.Result.Content) == 0 {
			return fmt.Errorf("%s failed without a message", name)
		}
		return fmt.Errorf("%s", resp.Result.Content[0].Text)
	}
	return nil
}

// callErr is call for probes that are expected to fail: it returns the tool
// error instead of failing the test, so a rejected request can be asserted.
func (h *liveHarness) callErr(name string, args map[string]any) (map[string]any, error) {
	h.t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	if _, ok := args["project_id"]; !ok && name != "get_me" && name != "list_projects" && name != "get_workspace_members" {
		args["project_id"] = h.proj
	}
	params, _ := json.Marshal(map[string]any{"name": name, "arguments": args})
	msg := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":` + string(params) + `}`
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
		return nil, err
	}
	text := ""
	if len(resp.Result.Content) > 0 {
		text = resp.Result.Content[0].Text
	}
	if resp.Result.IsError {
		return nil, fmt.Errorf("%s", text)
	}
	decoded := map[string]any{}
	if strings.HasPrefix(strings.TrimSpace(text), "{") {
		dec := json.NewDecoder(strings.NewReader(text))
		dec.UseNumber()
		if err := dec.Decode(&decoded); err != nil {
			return nil, fmt.Errorf("%s: response body is not valid JSON: %w", name, err)
		}
	}
	return decoded, nil
}

// expectGone accepts "already absent" as a successful cleanup and reports
// anything else, so a leaked object cannot hide behind a log line. Deleting a
// nested page twice, or a page whose parent went first, both end in a 404.
func (h *liveHarness) expectGone(what string, err error) {
	if err == nil {
		return
	}
	low := strings.ToLower(err.Error())
	for _, gone := range []string{"does not exist", "not found", "404"} {
		if strings.Contains(low, gone) {
			return
		}
	}
	h.t.Errorf("cleanup %s: %v", what, err)
}

func (h *liveHarness) firstID(out map[string]any, key string) string {
	h.t.Helper()
	if v, ok := out[key].(string); ok && v != "" {
		return v
	}
	results, ok := out["results"].([]any)
	if !ok || len(results) == 0 {
		h.t.Fatalf("no results to read %q from: %v", key, out)
	}
	m, _ := results[0].(map[string]any)
	idv, _ := m[key].(string)
	if idv == "" {
		h.t.Fatalf("result has no %q: %v", key, m)
	}
	return idv
}

func silentLoggerForTest() *log.Logger { return log.New(io.Discard, "", 0) }

// TestLiveReadSurface exercises the bulk of the read-only surface (26 of the 36
// read-only tools) against the real instance. The remaining ones need objects the
// test cannot assume exist, and are covered by the write lifecycle or unit tests.
func TestLiveReadSurface(t *testing.T) {
	h := newLiveHarness(t)

	if _, text := h.call("get_me", nil); !strings.Contains(text, "@") {
		t.Errorf("get_me should return an email, got %s", text)
	}
	h.call("list_projects", nil)
	h.call("get_workspace_members", nil)
	h.call("get_project_members", nil)
	h.call("retrieve_project", nil)
	h.call("list_states", nil)
	h.call("list_labels", nil)
	h.call("list_cycles", nil)
	h.call("list_modules", nil)
	h.call("list_intake_work_items", nil)
	h.call("list_work_items", map[string]any{"per_page": 5})
	h.call("get_pql_reference", nil)

	states, _ := h.call("list_states", nil)
	if len(states["results"].([]any)) == 0 {
		t.Skip("project has no states; cannot test the work-item surface")
	}
	// Detail reads for the project metadata collections.
	if first, ok := states["results"].([]any); ok && len(first) > 0 {
		if m, ok := first[0].(map[string]any); ok {
			if id, ok := m["id"].(string); ok {
				h.call("retrieve_state", map[string]any{"state_id": id})
			}
		}
	}
	if labels, _ := h.call("list_labels", nil); true {
		if first, ok := labels["results"].([]any); ok && len(first) > 0 {
			if m, ok := first[0].(map[string]any); ok {
				if id, ok := m["id"].(string); ok {
					h.call("retrieve_label", map[string]any{"label_id": id})
				}
			}
		}
	}
	if intake, _ := h.call("list_intake_work_items", map[string]any{"per_page": 5}); true {
		if first, ok := intake["results"].([]any); ok && len(first) > 0 {
			if m, ok := first[0].(map[string]any); ok {
				if id, ok := m["id"].(string); ok {
					h.call("retrieve_intake_work_item", map[string]any{"work_item_id": id})
				}
			}
		}
	}
	items, _ := h.call("list_work_items", map[string]any{"per_page": 5})
	if res, ok := items["results"].([]any); ok && len(res) > 0 {
		item, _ := res[0].(map[string]any)
		wid, _ := item["id"].(string)
		seq, _ := item["sequence_id"].(json.Number)
		h.call("retrieve_work_item", map[string]any{"work_item_id": wid})
		h.call("list_work_item_comments", map[string]any{"work_item_id": wid})
		h.call("list_work_item_links", map[string]any{"work_item_id": wid})
		h.call("list_work_item_activities", map[string]any{"work_item_id": wid})
		h.call("list_work_item_attachments", map[string]any{"work_item_id": wid})
		h.call("list_work_item_relations", map[string]any{"work_item_id": wid})
		if seq != "" {
			h.call("retrieve_work_item_by_identifier", map[string]any{"identifier": seq.String()})
		}
		if name, _ := item["name"].(string); len([]rune(name)) > 2 {
			runes := []rune(name)[:2]
			h.call("search_work_items", map[string]any{"query": string(runes)})
		}
		filtered, _ := h.call("list_work_items", map[string]any{"per_page": 100, "max_pages": 3, "priority": "urgent"})
		if filtered["filtered_by"] != "client" {
			t.Errorf("client-side filtering should be reported, got %v", filtered)
		}
		_ = http.StatusOK
	}

	if !h.appOK {
		t.Log("session credentials absent: skipping page reads and archived work items")
		return
	}
	h.call("list_pages", nil)
	h.call("get_project_pages_summary", nil)
	h.call("list_archived_work_items", map[string]any{"per_page": 5})
	h.call("list_cycles", map[string]any{"archived": true})
	h.call("list_modules", map[string]any{"archived": true})
}

// TestLiveWriteLifecycle creates, mutates and removes real objects.
func TestLiveWriteLifecycle(t *testing.T) {
	if os.Getenv("PLANE_TEST_ALLOW_WRITES") != "1" {
		t.Skip("set PLANE_TEST_ALLOW_WRITES=1 to run the write lifecycle against the real instance")
	}
	h := newLiveHarness(t)
	suffix := time.Now().Format("150405")

	// ---- states -----------------------------------------------------------
	if err := h.tryCall("create_state", map[string]any{"name": "it-state-" + suffix, "group": "unstarted", "color": "#123456"}); err != nil {
		t.Fatalf("create_state: %v", err)
	}
	var stateID string
	if states, _ := h.call("list_states", nil); true {
		for _, entry := range states["results"].([]any) {
			m := entry.(map[string]any)
			if m["name"] == "it-state-"+suffix {
				stateID, _ = m["id"].(string)
			}
		}
	}
	if stateID == "" {
		t.Fatal("created state not found in the list")
	}
	t.Cleanup(func() {
		if err := h.tryCall("delete_state", map[string]any{"state_id": stateID}); err != nil {
			h.expectGone(fmt.Sprintf("delete_state %s", stateID), err)
		}
	})
	h.call("update_state", map[string]any{"state_id": stateID, "name": "it-state-" + suffix + "-u"})

	// ---- labels -----------------------------------------------------------
	h.call("create_label", map[string]any{"name": "it-label-" + suffix, "color": "#abcdef"})
	var labelID string
	if labels, _ := h.call("list_labels", nil); true {
		for _, entry := range labels["results"].([]any) {
			m := entry.(map[string]any)
			if m["name"] == "it-label-"+suffix {
				labelID, _ = m["id"].(string)
			}
		}
	}
	if labelID == "" {
		t.Fatal("created label not found in the list")
	}
	t.Cleanup(func() {
		if err := h.tryCall("delete_label", map[string]any{"label_id": labelID}); err != nil {
			h.expectGone("delete_label", err)
		}
	})
	h.call("update_label", map[string]any{"label_id": labelID, "name": "it-label-" + suffix + "-u"})

	// ---- cycles -----------------------------------------------------------
	today := time.Now().Format("2006-01-02")
	yesterday := time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	cycle, _ := h.call("create_cycle", map[string]any{
		"name": "it-cycle-" + suffix, "start_date": yesterday, "end_date": today,
	})
	cycleID, _ := cycle["id"].(string)
	if cycleID == "" {
		t.Fatalf("create_cycle returned no id: %v", cycle)
	}
	t.Cleanup(func() {
		if err := h.tryCall("delete_cycle", map[string]any{"cycle_id": cycleID}); err != nil {
			h.expectGone("delete_cycle", err)
		}
	})
	h.call("retrieve_cycle", map[string]any{"cycle_id": cycleID})
	h.call("update_cycle", map[string]any{"cycle_id": cycleID, "description": "integration"})
	// CE only archives cycles whose end date is already in the past.
	h.call("complete_cycle", map[string]any{"cycle_id": cycleID, "end_date": yesterday})
	h.call("list_cycle_work_items", map[string]any{"cycle_id": cycleID})
	h.call("manage_cycle_archive", map[string]any{"cycle_id": cycleID, "archived": true})
	h.call("manage_cycle_archive", map[string]any{"cycle_id": cycleID, "archived": false})

	// ---- modules ----------------------------------------------------------
	module, _ := h.call("create_module", map[string]any{"name": "it-module-" + suffix, "status": "in-progress"})
	moduleID, _ := module["id"].(string)
	if moduleID == "" {
		t.Fatalf("create_module returned no id: %v", module)
	}
	t.Cleanup(func() {
		if err := h.tryCall("delete_module", map[string]any{"module_id": moduleID}); err != nil {
			h.expectGone("delete_module", err)
		}
	})
	h.call("retrieve_module", map[string]any{"module_id": moduleID})
	h.call("update_module", map[string]any{"module_id": moduleID, "description": "integration"})
	h.call("list_module_work_items", map[string]any{"module_id": moduleID})
	// CE only archives modules that are completed or cancelled.
	h.call("update_module", map[string]any{"module_id": moduleID, "status": "completed"})
	h.call("manage_module_archive", map[string]any{"module_id": moduleID, "archived": true})
	h.call("manage_module_archive", map[string]any{"module_id": moduleID, "archived": false})

	// ---- work items -------------------------------------------------------
	created, _ := h.call("create_work_item", map[string]any{
		"name": "it-item-" + suffix, "priority": "high", "state_id": stateID,
		"labels": []any{labelID}, "description": "created by the integration test",
	})
	wid, _ := created["id"].(string)
	if wid == "" {
		t.Fatalf("create_work_item returned no id: %v", created)
	}
	t.Cleanup(func() {
		if err := h.tryCall("delete_work_item", map[string]any{"work_item_id": wid}); err != nil {
			h.expectGone(fmt.Sprintf("delete_work_item %s", wid), err)
		}
	})

	detail, _ := h.call("retrieve_work_item", map[string]any{"work_item_id": wid})
	if detail["priority"] != "high" {
		t.Errorf("created work item priority = %v, want high", detail["priority"])
	}
	if !strings.Contains(fmt.Sprint(detail["description_html"]), "integration test") {
		t.Errorf("description was not stored: %v", detail["description_html"])
	}
	h.call("update_work_item", map[string]any{"work_item_id": wid, "priority": "low", "target_date": today})
	h.call("manage_work_item_label", map[string]any{"work_item_id": wid, "remove_label_id": labelID})
	h.call("manage_work_item_label", map[string]any{"work_item_id": wid, "add_label_id": labelID})
	h.call("manage_work_item_assignee", map[string]any{
		"work_item_id": wid, "add_user_id": h.currentUserID(),
	})

	// comments
	comment, _ := h.call("create_work_item_comment", map[string]any{"work_item_id": wid, "comment_text": "hello from go"})
	commentID, _ := comment["id"].(string)
	if commentID == "" {
		t.Fatalf("create_work_item_comment returned no id: %v", comment)
	}
	h.call("retrieve_work_item_comment", map[string]any{"work_item_id": wid, "comment_id": commentID})
	h.call("update_work_item_comment", map[string]any{"work_item_id": wid, "comment_id": commentID, "comment_text": "edited"})
	h.call("delete_work_item_comment", map[string]any{"work_item_id": wid, "comment_id": commentID})

	// links
	link, _ := h.call("create_work_item_link", map[string]any{
		"work_item_id": wid, "title": "example", "url": "https://example.com",
	})
	linkID, _ := link["id"].(string)
	if linkID == "" {
		t.Fatalf("create_work_item_link returned no id: %v", link)
	}
	h.call("retrieve_work_item_link", map[string]any{"work_item_id": wid, "link_id": linkID})
	h.call("update_work_item_link", map[string]any{"work_item_id": wid, "link_id": linkID, "title": "example2"})
	h.call("delete_work_item_link", map[string]any{"work_item_id": wid, "link_id": linkID})

	// activities
	acts, _ := h.call("list_work_item_activities", map[string]any{"work_item_id": wid})
	if res, ok := acts["results"].([]any); ok && len(res) > 0 {
		actID := res[0].(map[string]any)["id"].(string)
		h.call("retrieve_work_item_activity", map[string]any{"work_item_id": wid, "activity_id": actID})
	}

	// attachments
	up, _ := h.call("upload_work_item_attachment", map[string]any{
		"work_item_id": wid, "text": "attachment body from the integration test", "name": "it-" + suffix + ".txt",
	})
	// A missing attachment id used to only log and skip the rest of this block,
	// so a broken upload flow still produced a green run. Every assertion below
	// is mandatory now.
	if up["uploaded"] != true {
		t.Fatalf("upload did not report a stored file: %v", up)
	}
	attID := attachmentIDFromUpload(up)
	if attID == "" {
		t.Fatalf("upload response carried no attachment id: %v", up)
	}
	if verified, ok := up["verified"].(bool); ok && !verified {
		t.Errorf("Plane did not list the uploaded attachment back: %v", up["warning"])
	}
	t.Cleanup(func() {
		if err := h.tryCall("delete_work_item_attachment", map[string]any{"work_item_id": wid, "attachment_id": attID}); err != nil {
			h.expectGone("delete_work_item_attachment", err)
		}
	})
	listed, _ := h.call("list_work_item_attachments", map[string]any{"work_item_id": wid})
	if !attachmentListContains(listed, attID) {
		t.Errorf("attachment %s is missing from the work item's attachment list: %v", attID, listed)
	}
	download, _ := h.call("get_work_item_attachment_download_url", map[string]any{"work_item_id": wid, "attachment_id": attID})
	if !strings.Contains(fmt.Sprint(download["download_url"]), "http") {
		t.Errorf("expected a pre-signed URL, got %v", download["download_url"])
	}
	_, text := h.call("read_work_item_attachment", map[string]any{"work_item_id": wid, "attachment_id": attID})
	if !strings.Contains(text, "attachment body") {
		t.Errorf("attachment content not returned: %s", text)
	}

	// relations (needs a second work item)
	second, _ := h.call("create_work_item", map[string]any{"name": "it-item2-" + suffix})
	wid2, _ := second["id"].(string)
	if wid2 != "" {
		t.Cleanup(func() {
			if err := h.tryCall("delete_work_item", map[string]any{"work_item_id": wid2}); err != nil {
				h.expectGone(fmt.Sprintf("delete_work_item %s", wid2), err)
			}
		})
		h.call("create_work_item_relation", map[string]any{
			"work_item_id": wid, "relation_type": "relates_to", "issues": []any{wid2},
		})
		rels, _ := h.call("list_work_item_relations", map[string]any{"work_item_id": wid})
		if _, ok := rels["relates_to"]; !ok {
			t.Errorf("relation was not created: %v", rels)
		}
	}

	// ---- work item archive (needs a completed state) ----------------------
	if !h.appOK {
		t.Log("session credentials absent: skipping the work item archive check")
	} else if states, _ := h.call("list_states", nil); true {
		doneState := ""
		if res, ok := states["results"].([]any); ok {
			for _, entry := range res {
				m, _ := entry.(map[string]any)
				if g, _ := m["group"].(string); g == "completed" || g == "cancelled" {
					doneState, _ = m["id"].(string)
					break
				}
			}
		}
		if doneState == "" {
			t.Log("no completed/cancelled state in this project: skipping the work item archive check")
		} else {
			h.call("update_work_item", map[string]any{"work_item_id": wid, "state_id": doneState})
			if err := h.tryCall("manage_work_item_archive", map[string]any{"work_item_id": wid, "archive": true}); err != nil {
				t.Errorf("manage_work_item_archive(true): %v", err)
			} else {
				archived, _ := h.call("list_archived_work_items", nil)
				found := false
				if res, ok := archived["results"].([]any); ok {
					for _, entry := range res {
						if m, ok := entry.(map[string]any); ok && m["id"] == wid {
							found = true
						}
					}
				}
				if !found {
					t.Errorf("archived work item %s not listed in the archive: %v", wid, archived)
				}
				if err := h.tryCall("manage_work_item_archive", map[string]any{"work_item_id": wid, "archive": false}); err != nil {
					t.Errorf("manage_work_item_archive(false): %v", err)
				}
			}
		}
	}

	// ---- pages ------------------------------------------------------------
	if !h.appOK {
		t.Log("session credentials absent: skipping the page lifecycle")
		return
	}
	page, _ := h.call("create_page", map[string]any{
		"name": "it-page-" + suffix, "description_html": "<p>start</p>", "access": 0,
	})
	pageID, _ := page["id"].(string)
	if pageID == "" {
		t.Fatalf("create_page returned no id: %v", page)
	}
	t.Cleanup(func() {
		if err := h.tryCall("delete_page", map[string]any{"page_id": pageID}); err != nil {
			h.expectGone(fmt.Sprintf("delete_page %s", pageID), err)
		}
	})

	got, _ := h.call("get_page", map[string]any{"page_id": pageID})
	if !strings.Contains(fmt.Sprint(got["description_html"]), "start") {
		t.Errorf("page content missing: %v", got["description_html"])
	}
	h.call("update_page", map[string]any{"page_id": pageID, "name": "it-page-" + suffix + "-u", "color": "#F97316"})

	app, _ := h.call("append_page_content", map[string]any{"page_id": pageID, "content": "appended line", "format": "text"})
	if app["verified"] != true {
		t.Errorf("append did not verify: %v", app)
	}
	h.call("append_page_content", map[string]any{"page_id": pageID, "content": "## Section\n- a\n- b", "format": "markdown"})

	// get_page format=json + edit_page: added on top of the lifecycle above; the
	// page it touches and the assertions it makes are its own.
	js, _ := h.call("get_page", map[string]any{"page_id": pageID, "format": "json"})
	rev, _ := js["rev"].(string)
	if blocks, ok := js["blocks"].([]any); !ok || len(blocks) == 0 {
		t.Fatalf("get_page format=json returned no blocks: %v", js)
	}
	edit, _ := h.call("edit_page", map[string]any{
		"page_id": pageID, "rev": rev,
		"edits": []any{map[string]any{"i": 0, "c": "edited by edit_page"}},
	})
	if edit["verified"] != true {
		t.Errorf("edit_page did not verify: %v", edit)
	}
	if _, err := h.callErr("edit_page", map[string]any{
		"page_id": pageID, "rev": rev,
		"edits": []any{map[string]any{"i": 0, "c": "stale retry"}},
	}); err == nil || !strings.Contains(err.Error(), "rev mismatch") {
		t.Errorf("a stale rev should be refused with a rev mismatch, got %v", err)
	}
	md, _ := h.call("get_page", map[string]any{"page_id": pageID, "format": "markdown"})
	if !strings.Contains(fmt.Sprint(md["content"]), "edited by edit_page") {
		t.Errorf("edited text missing from the markdown view: %v", md["content"])
	}

	// A second page carries the structural markup, so that editing one block can
	// be proven not to disturb spans and editor classes it does not model.
	rich, _ := h.call("create_page", map[string]any{
		"name": "it-page-rich-" + suffix,
		"description_html": `<h2>rich</h2><table><tbody>` +
			`<tr><th colspan="1" rowspan="2"><p class="editor-paragraph-block">Term</p></th></tr>` +
			`<tr><td colspan="1" rowspan="1" colwidth="180"><p class="editor-paragraph-block">CE</p></td></tr>` +
			`</tbody></table>`,
	})
	richID, _ := rich["id"].(string)
	if richID == "" {
		t.Fatalf("create_page for the table page returned no id: %v", rich)
	}
	t.Cleanup(func() {
		if err := h.tryCall("delete_page", map[string]any{"page_id": richID}); err != nil {
			h.expectGone(fmt.Sprintf("delete_page %s", richID), err)
		}
	})
	rjs, _ := h.call("get_page", map[string]any{"page_id": richID, "format": "json"})
	rrev, _ := rjs["rev"].(string)
	red, _ := h.call("edit_page", map[string]any{
		"page_id": richID, "rev": rrev,
		"edits": []any{map[string]any{"i": 0, "c": "renamed"}},
	})
	if red["verified"] != true {
		t.Errorf("edit_page on the table page did not verify: %v", red)
	}
	rafter, _ := h.call("get_page", map[string]any{"page_id": richID})
	body := fmt.Sprint(rafter["description_html"])
	for _, want := range []string{`rowspan="2"`, `colwidth="180"`, "editor-paragraph-block"} {
		if !strings.Contains(body, want) {
			t.Errorf("edit_page damaged the untouched table, %q missing: %v", want, body)
		}
	}
	h.call("list_pages", map[string]any{"name_contains": "it-page-"})

	parent, _ := h.call("create_page", map[string]any{"name": "it-page-parent-" + suffix})
	parentID, _ := parent["id"].(string)
	if parentID != "" {
		t.Cleanup(func() {
			if err := h.tryCall("delete_page", map[string]any{"page_id": parentID}); err != nil {
				h.expectGone("delete_page parent", err)
			}
		})
		h.call("move_page", map[string]any{"page_id": pageID, "parent_id": parentID, "confirm_nesting": true})
		// CE hides nested pages from the detail endpoint; document the behaviour.
		params, _ := json.Marshal(map[string]any{"name": "get_page", "arguments": map[string]any{"page_id": pageID, "project_id": h.proj}})
		out := h.server.HandleBytes(context.Background(), []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":`+string(params)+`}`))
		var resp struct {
			Result struct {
				IsError bool `json:"isError"`
			} `json:"result"`
		}
		_ = json.Unmarshal(out, &resp)
		if !resp.Result.IsError {
			t.Log("note: this CE build still returns nested pages from the detail endpoint")
		}
		h.call("move_page", map[string]any{"page_id": pageID, "parent_id": "null"})
		h.call("get_page", map[string]any{"page_id": pageID})
	}

	dup, _ := h.call("duplicate_page", map[string]any{"page_id": pageID})
	if dupID, _ := dup["id"].(string); dupID != "" {
		t.Cleanup(func() {
			if err := h.tryCall("delete_page", map[string]any{"page_id": dupID}); err != nil {
				h.expectGone("delete_page duplicate", err)
			}
		})
	}
	h.call("manage_page_archive", map[string]any{"page_id": pageID, "archive": true})
	h.call("manage_page_archive", map[string]any{"page_id": pageID, "archive": false})
}

func (h *liveHarness) currentUserID() string {
	out, text := h.call("get_me", nil)
	if idv, ok := out["id"].(string); ok {
		return idv
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	m := map[string]any{}
	_ = dec.Decode(&m)
	idv, _ := m["id"].(string)
	return idv
}

// attachmentIDFromUpload reads the id out of upload_work_item_attachment's
// nested response, which carries either a verified object or a bare id.
func attachmentIDFromUpload(up map[string]any) string {
	created, _ := up["attachment"].(map[string]any)
	if id, _ := created["attachment_id"].(string); id != "" {
		return id
	}
	if obj, ok := created["attachment"].(map[string]any); ok {
		if id, _ := obj["id"].(string); id != "" {
			return id
		}
	}
	return ""
}

// attachmentListContains reports whether the list response includes the id.
func attachmentListContains(listed map[string]any, attID string) bool {
	results, _ := listed["results"].([]any)
	if results == nil {
		if results, _ = listed["attachments"].([]any); results == nil {
			return false
		}
	}
	for _, entry := range results {
		if m, ok := entry.(map[string]any); ok && fmt.Sprint(m["id"]) == attID {
			return true
		}
	}
	return false
}
