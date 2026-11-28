//go:build integration

// This file covers the ten tools that were left out of the first live passes
// because they need a project of their own: project create/update/delete and
// archiving, the intake queue, and the cycle/module work-item links.
//
// Everything it creates lives inside a throwaway project that is deleted again
// at the end, so a successful run leaves the workspace exactly as it was found.
//
//	PLANE_TEST_ALLOW_WRITES=1 PLANE_WORKSPACE_SLUG=test PLANE_PROJECT_ID=... \
//	GOWORK=off go test -tags integration -run TestLiveProjectIntakeAndCycleLinks ./internal/tools/ -v
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/kurosann/plane-mcp-go/internal/plane"
)

func TestLiveProjectIntakeAndCycleLinks(t *testing.T) {
	if os.Getenv("PLANE_TEST_ALLOW_WRITES") != "1" {
		t.Skip("set PLANE_TEST_ALLOW_WRITES=1 to create and remove a real project")
	}
	h := newLiveHarness(t)
	suffix := time.Now().Format("150405")
	identifier := "MCPIT" + suffix

	// Baseline so the cleanup step can prove the workspace came back.
	before, _ := h.call("list_projects", map[string]any{"per_page": 100})

	// ---- CE default: feature views stay off unless the caller enables them --
	// create_project now sends true, so this asks the API directly; otherwise
	// the claim in docs/CE-COMPAT.md 7.4 would have nothing behind it.
	cfg := liveConfig(t)
	raw := plane.NewClient(cfg)
	ctx := context.Background()
	defaulted, err := raw.Post(ctx, "projects/", nil, map[string]any{
		"name": "itdefault" + suffix, "identifier": "MCPDF" + suffix,
	})
	if err != nil {
		t.Fatalf("raw create_project without view flags: %v", err)
	}
	defaultedID := ""
	if m, ok := defaulted.(map[string]any); ok {
		defaultedID, _ = m["id"].(string)
		// Measured defaults: page_view on, the other four off. Pinned so a CE
		// change (or a wrong doc claim) shows up as a failure.
		want := map[string]bool{
			"page_view": true, "cycle_view": false, "module_view": false,
			"intake_view": false, "issue_views_view": false,
		}
		for flag, expected := range want {
			on, present := m[flag].(bool)
			if !present || on != expected {
				t.Errorf("CE default %s = %v (present=%v), want %v; docs/CE-COMPAT.md 7.4 needs an update",
					flag, on, present, expected)
			}
		}
	}
	if defaultedID == "" {
		t.Fatalf("raw create_project returned no id: %v", defaulted)
	}
	if _, err := raw.Delete(ctx, "projects/"+defaultedID+"/", nil); err != nil {
		t.Fatalf("raw delete of the default-views probe project %s: %v", defaultedID, err)
	}

	// ---- CE rejects project names with special characters ------------------
	if out, err := h.callErr("create_project", map[string]any{
		"name": "it-proj-" + suffix, "identifier": "MCPBAD" + suffix,
	}); err == nil {
		if id, _ := out["id"].(string); id != "" {
			h.expectGone("delete_project for the accepted bad name", h.tryCall("delete_project", map[string]any{"project_id": id}))
		}
		t.Errorf("create_project accepted a name containing hyphens: %v", out)
	}

	created, _ := h.call("create_project", map[string]any{
		"name":        "itproj" + suffix,
		"identifier":  identifier,
		"intake_view": true,
	})
	pid, _ := created["id"].(string)
	if pid == "" {
		t.Fatalf("create_project returned no id: %v", created)
	}
	// Safety net: even a t.Fatal above this point still removes the project.
	cleanupNeeded := true
	t.Cleanup(func() {
		if cleanupNeeded {
			if err := h.tryCall("delete_project", map[string]any{"project_id": pid}); err != nil {
				t.Errorf("cleanup: delete_project %s: %v", pid, err)
			}
		}
	})

	// ---- create_project ---------------------------------------------------
	if got, _ := created["identifier"].(string); got != identifier {
		t.Errorf("created identifier = %q, want %q", got, identifier)
	}
	fetched, _ := h.call("retrieve_project", map[string]any{"project_id": pid})
	if got, _ := fetched["identifier"].(string); got != identifier {
		t.Errorf("retrieve_project identifier = %q, want %q", got, identifier)
	}

	// ---- update_project ---------------------------------------------------
	updated, _ := h.call("update_project", map[string]any{
		"project_id": pid,
		"name":       "itproj" + suffix + "u",
		"network":    "2",
	})
	if got, _ := updated["name"].(string); got != "itproj"+suffix+"u" {
		t.Errorf("update_project name = %q, want the renamed value", got)
	}
	after, _ := h.call("retrieve_project", map[string]any{"project_id": pid})
	if got, _ := after["name"].(string); got != "itproj"+suffix+"u" {
		t.Errorf("update_project did not persist: name = %q", got)
	}

	// ---- manage_project_archive -------------------------------------------
	arch, _ := h.call("manage_project_archive", map[string]any{"project_id": pid, "archive": true})
	if arch["archived"] != true {
		t.Errorf("archive response = %v, want archived true", arch)
	}
	archived, _ := h.call("retrieve_project", map[string]any{"project_id": pid})
	if archived["archived_at"] == nil {
		t.Errorf("archived project still reports archived_at = nil: %v", archived["archived_at"])
	}
	restored, _ := h.call("manage_project_archive", map[string]any{"project_id": pid, "archive": false})
	if restored["archived"] != false {
		t.Errorf("restore response = %v, want archived false", restored)
	}
	back, _ := h.call("retrieve_project", map[string]any{"project_id": pid})
	if back["archived_at"] != nil {
		t.Errorf("restore did not clear archived_at: %v", back["archived_at"])
	}

	// ---- intake queue -----------------------------------------------------
	// The project was created with intake_view, so the inbox is usable, and the
	// other feature views come enabled by default.
	for _, flag := range []string{"intake_view", "cycle_view", "module_view", "page_view"} {
		if got, _ := created[flag]; got != true {
			t.Errorf("create_project did not enable %s: %v", flag, got)
		}
	}
	intake, _ := h.call("create_intake_work_item", map[string]any{
		"project_id": pid,
		"name":       "it-intake-" + suffix,
		"priority":   "medium",
	})
	// CE keys the detail routes by the issue id, while the intake row carries
	// its own id; the create reply must expose both.
	intakeID, _ := intake["work_item_id"].(string)
	inboxID, _ := intake["id"].(string)
	if intakeID == "" || inboxID == "" {
		t.Fatalf("create_intake_work_item returned issue id %q and row id %q: %v", intakeID, inboxID, intake)
	}
	if got, _ := intake["status"]; got == nil {
		t.Errorf("create_intake_work_item returned no status: %v", intake)
	}
	byRow, _ := h.call("retrieve_intake_work_item", map[string]any{"project_id": pid, "work_item_id": inboxID})
	name := ""
	if detail, ok := byRow["issue_detail"].(map[string]any); ok {
		name, _ = detail["name"].(string)
	}
	if name != "it-intake-"+suffix {
		t.Errorf("retrieve_intake_work_item by row id returned name %q: %v", name, byRow)
	}
	patched, _ := h.call("update_intake_work_item", map[string]any{
		"project_id": pid, "work_item_id": intakeID, "name": "it-intake-" + suffix + "u", "status": 1,
	})
	patchedName := ""
	if detail, ok := patched["issue_detail"].(map[string]any); ok {
		patchedName, _ = detail["name"].(string)
	}
	if patchedName != "it-intake-"+suffix+"u" {
		t.Errorf("update_intake_work_item name = %q (nested issue fields must be honoured): %v", patchedName, patched)
	}
	if got, _ := patched["status"].(json.Number); got.String() != "1" {
		t.Errorf("update_intake_work_item status = %v, want 1", patched["status"])
	}
	if err := h.tryCall("delete_intake_work_item", map[string]any{"project_id": pid, "work_item_id": intakeID}); err != nil {
		t.Errorf("delete_intake_work_item: %v", err)
	}
	if err := h.tryCall("retrieve_intake_work_item", map[string]any{"project_id": pid, "work_item_id": intakeID}); err == nil {
		t.Error("deleted intake item is still readable")
	}

	// An accepted item is a normal work item by then; deleting the intake row
	// must delete that work item too instead of leaving it in the project.
	accepted, _ := h.call("create_intake_work_item", map[string]any{
		"project_id": pid, "name": "it-intake-acc-" + suffix,
	})
	accID, _ := accepted["work_item_id"].(string)
	if accID == "" {
		t.Fatalf("create_intake_work_item returned no issue id: %v", accepted)
	}
	h.call("update_intake_work_item", map[string]any{"project_id": pid, "work_item_id": accID, "status": 1})
	accDeleted, _ := h.call("delete_intake_work_item", map[string]any{"project_id": pid, "work_item_id": accID})
	if accDeleted["work_item_deleted"] != true {
		t.Errorf("delete_intake_work_item on an accepted item = %v, want work_item_deleted true", accDeleted)
	}
	if err := h.tryCall("retrieve_work_item", map[string]any{"project_id": pid, "work_item_id": accID}); err == nil {
		t.Error("the accepted work item survived the intake delete")
	}

	// ---- cycle work items -------------------------------------------------
	yesterday := time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	today := time.Now().Format("2006-01-02")
	cycleA, _ := h.call("create_cycle", map[string]any{
		"project_id": pid, "name": "it-cycle-a-" + suffix, "start_date": yesterday, "end_date": today,
	})
	cycleB, _ := h.call("create_cycle", map[string]any{
		"project_id": pid, "name": "it-cycle-b-" + suffix, "start_date": yesterday, "end_date": today,
	})
	cycleAID, _ := cycleA["id"].(string)
	cycleBID, _ := cycleB["id"].(string)
	if cycleAID == "" || cycleBID == "" {
		t.Fatalf("create_cycle returned ids %q / %q", cycleAID, cycleBID)
	}

	item, _ := h.call("create_work_item", map[string]any{"project_id": pid, "name": "it-link-" + suffix})
	wid, _ := item["id"].(string)
	if wid == "" {
		t.Fatalf("create_work_item returned no id: %v", item)
	}

	added, _ := h.call("manage_cycle_work_items", map[string]any{
		"project_id": pid, "cycle_id": cycleAID, "work_item_ids": []string{wid},
	})
	if fmt.Sprint(added["added"]) != "1" {
		t.Errorf("manage_cycle_work_items added = %v, want 1", added["added"])
	}
	if !containsItem(t, h, "list_cycle_work_items", map[string]any{"project_id": pid, "cycle_id": cycleAID}, wid) {
		t.Errorf("work item %s was not listed in cycle A after adding it", wid)
	}

	// CE refuses to move items out of a cycle that is still running: assert the
	// rejection, not just the happy path after closing the cycle.
	if _, err := h.callErr("transfer_cycle_work_items", map[string]any{
		"project_id": pid, "cycle_id": cycleAID, "new_cycle_id": cycleBID, "work_item_ids": []string{wid},
	}); err == nil {
		t.Error("transfer_cycle_work_items moved items out of an unfinished cycle")
	}
	if !containsItem(t, h, "list_cycle_work_items", map[string]any{"project_id": pid, "cycle_id": cycleAID}, wid) {
		t.Error("the rejected transfer still removed the work item from cycle A")
	}

	// CE refuses to move items out of a cycle that is still running, so close
	// the source cycle first (a past end date is what "completed" means).
	h.call("complete_cycle", map[string]any{
		"project_id": pid, "cycle_id": cycleAID,
		"end_date": time.Now().AddDate(0, 0, -3).Format("2006-01-02"),
	})
	transfer, _ := h.call("transfer_cycle_work_items", map[string]any{
		"project_id": pid, "cycle_id": cycleAID, "new_cycle_id": cycleBID, "work_item_ids": []string{wid},
	})
	if fmt.Sprint(transfer["from_cycle_id"]) != cycleAID || fmt.Sprint(transfer["to_cycle_id"]) != cycleBID {
		t.Errorf("transfer_cycle_work_items = %v, want %s -> %s", transfer, cycleAID, cycleBID)
	}
	if !containsItem(t, h, "list_cycle_work_items", map[string]any{"project_id": pid, "cycle_id": cycleBID}, wid) {
		t.Errorf("work item %s did not reach cycle B", wid)
	}
	if containsItem(t, h, "list_cycle_work_items", map[string]any{"project_id": pid, "cycle_id": cycleAID}, wid) {
		t.Errorf("work item %s is still in cycle A after the transfer", wid)
	}

	removed, _ := h.call("manage_cycle_work_items", map[string]any{
		"project_id": pid, "cycle_id": cycleBID, "remove_work_item_ids": []string{wid},
	})
	if fmt.Sprint(removed["removed"]) != "1" {
		t.Errorf("manage_cycle_work_items removed = %v, want 1", removed["removed"])
	}
	if containsItem(t, h, "list_cycle_work_items", map[string]any{"project_id": pid, "cycle_id": cycleBID}, wid) {
		t.Errorf("work item %s is still in cycle B after removing it", wid)
	}

	// ---- module work items ------------------------------------------------
	module, _ := h.call("create_module", map[string]any{
		"project_id": pid, "name": "it-module-" + suffix, "status": "in-progress",
	})
	moduleID, _ := module["id"].(string)
	if moduleID == "" {
		t.Fatalf("create_module returned no id: %v", module)
	}
	modAdded, _ := h.call("manage_module_work_items", map[string]any{
		"project_id": pid, "module_id": moduleID, "work_item_ids": []string{wid},
	})
	if fmt.Sprint(modAdded["added"]) != "1" {
		t.Errorf("manage_module_work_items added = %v, want 1", modAdded["added"])
	}
	if !containsItem(t, h, "list_module_work_items", map[string]any{"project_id": pid, "module_id": moduleID}, wid) {
		t.Errorf("work item %s was not listed in the module after adding it", wid)
	}
	modRemoved, _ := h.call("manage_module_work_items", map[string]any{
		"project_id": pid, "module_id": moduleID, "remove_work_item_ids": []string{wid},
	})
	if fmt.Sprint(modRemoved["removed"]) != "1" {
		t.Errorf("manage_module_work_items removed = %v, want 1", modRemoved["removed"])
	}
	if containsItem(t, h, "list_module_work_items", map[string]any{"project_id": pid, "module_id": moduleID}, wid) {
		t.Errorf("work item %s is still in the module after removing it", wid)
	}

	// ---- delete_project ---------------------------------------------------
	if err := h.tryCall("delete_project", map[string]any{"project_id": pid}); err != nil {
		t.Fatalf("delete_project: %v", err)
	}
	cleanupNeeded = false
	if err := h.tryCall("retrieve_project", map[string]any{"project_id": pid}); err == nil {
		t.Error("deleted project is still retrievable")
	}

	// Deleting the project must take its cycles, modules and work items with
	// it: the project-count check alone would not notice orphans.
	for _, probe := range []struct {
		tool, key, id string
	}{
		{"retrieve_work_item", "work_item_id", wid},
		{"retrieve_cycle", "cycle_id", cycleAID},
		{"retrieve_module", "module_id", moduleID},
	} {
		if err := h.tryCall(probe.tool, map[string]any{"project_id": pid, probe.key: probe.id}); err == nil {
			t.Errorf("%s still returns %s after the project was deleted", probe.tool, probe.id)
		}
	}

	// ---- residue ----------------------------------------------------------
	afterDelete, _ := h.call("list_projects", map[string]any{"per_page": 100})
	if got, want := countResults(afterDelete), countResults(before); got != want {
		t.Errorf("project count went from %d to %d; the temporary project or its data is still there: %v",
			want, got, projectIdentifiers(afterDelete))
	}
	for _, entry := range resultsOf(afterDelete) {
		if id, _ := entry["id"].(string); id == pid {
			t.Errorf("deleted project %s is still in the project list", pid)
		}
	}
}

// containsItem reports whether a list tool returns the given work item id.
func containsItem(t *testing.T, h *liveHarness, tool string, args map[string]any, wid string) bool {
	t.Helper()
	out, _ := h.call(tool, args)
	for _, entry := range resultsOf(out) {
		if id, _ := entry["id"].(string); id == wid {
			return true
		}
	}
	return false
}

func resultsOf(out map[string]any) []map[string]any {
	rows, _ := out["results"].([]any)
	got := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if m, ok := row.(map[string]any); ok {
			got = append(got, m)
		}
	}
	return got
}

func countResults(out map[string]any) int { return len(resultsOf(out)) }

func projectIdentifiers(out map[string]any) []string {
	var ids []string
	for _, m := range resultsOf(out) {
		ident, _ := m["identifier"].(string)
		ids = append(ids, ident)
	}
	return ids
}
