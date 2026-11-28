package tools

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/kurosann/plane-ce-mcp/internal/mcp"
	"github.com/kurosann/plane-ce-mcp/internal/plane"
)

// intakeIssueFields collects the issue-level fields CE expects inside the
// nested "issue" object on create and update. Sending them flat is silently
// ignored by the update route and rejected with "Name is required" on create.
func intakeIssueFields(a mcp.Args) map[string]any {
	body := map[string]any{}
	for _, k := range []string{"name", "priority", "state", "start_date", "target_date", "parent"} {
		put(body, a, k, k)
	}
	if html, ok := pickDescription(a, "description_html", "description_stripped"); ok {
		body["description_html"] = html
	}
	putList(body, a, "assignees", "assignees")
	putList(body, a, "labels", "labels")
	return body
}

// annotateIntakeID exposes the id CE's detail routes need. A picklist row is
// keyed by the inbox id, but .../intake-issues/{id}/ is keyed by the issue id,
// so returning only the inbox id makes the obvious follow-up call a 404.
func annotateIntakeID(out map[string]any) map[string]any {
	if detail, ok := out["issue_detail"].(map[string]any); ok {
		if id, _ := detail["id"].(string); id != "" {
			out["work_item_id"] = id
		}
	}
	return out
}

// resolveIntakeID maps an inbox id onto the issue id by scanning the intake
// list. It only runs after a 404, so the normal path costs nothing.
func resolveIntakeID(ctx context.Context, d Deps, pid, given string) string {
	p, err := d.Client.List(ctx, projectPath(pid, "intake-issues"), url.Values{"per_page": {"100"}})
	if err != nil {
		return given
	}
	for _, row := range p.Results {
		m, ok := row.(map[string]any)
		if !ok {
			continue
		}
		if id, _ := m["id"].(string); id != given {
			continue
		}
		if detail, ok := m["issue_detail"].(map[string]any); ok {
			if iid, _ := detail["id"].(string); iid != "" {
				return iid
			}
		}
	}
	return given
}

// intakeError explains the one configuration mistake that makes every intake
// call fail, instead of repeating the raw API message.
func intakeError(err error, pid string) error {
	if err != nil && containsFold(strings.ToLower(err.Error()), "intake is not enabled") {
		return fmt.Errorf("intake is not enabled for project %s: run update_project with intake_view=true first: %w", pid, err)
	}
	return err
}

func registerIntake(r *Registry) {
	workItemProps := map[string]any{
		"name":                 mcp.S("Work item name."),
		"description_html":     mcp.S("Description as HTML."),
		"description_stripped": mcp.S("Description as plain text (wrapped into HTML automatically)."),
		"priority":             mcp.SEnum("Priority.", "urgent", "high", "medium", "low", "none"),
		"state":                mcp.S("State UUID."),
		"assignees":            mcp.A("User UUIDs to assign."),
		"labels":               mcp.A("Label UUIDs."),
		"start_date":           mcp.S("Start date (YYYY-MM-DD)."),
		"target_date":          mcp.S("Target date (YYYY-MM-DD)."),
		"parent":               mcp.S("Parent work item UUID."),
	}
	common := map[string]any{"project_id": mcp.S("Project UUID (defaults to PLANE_PROJECT_ID).")}

	r.tool(ToolOpts{
		Name:        "list_intake_work_items",
		Title:       "List intake work items",
		Description: "List work items in a project's intake (triage inbox). Fails with a clear message when intake is disabled for the project.",
		ReadOnly:    true,
		Schema:      mcp.Obj(mcp.Merge(common, map[string]any{"per_page": mcp.I("Page size."), "cursor": mcp.S("Pagination cursor.")})),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		p, err := d.Client.List(ctx.GoCtx, projectPath(pid, "intake-issues"), pageQuery(a))
		if err != nil {
			if plane.IsNotFound(err) {
				return nil, intakeError(fmt.Errorf("intake is not enabled: %w", err), pid)
			}
			return nil, err
		}
		for _, row := range p.Results {
			if m, ok := row.(map[string]any); ok {
				annotateIntakeID(m)
			}
		}
		return listResult(p), nil
	})

	r.tool(ToolOpts{
		Name:  "create_intake_work_item",
		Title: "Create intake work item",
		Description: "Create a work item in a project's intake queue (triage inbox). The project must have intake " +
			"enabled (intake_view); use update_project to turn it on. The reply carries work_item_id, which is the id " +
			"the retrieve/update/delete intake tools expect.",
		Schema: mcp.Obj(mcp.Merge(workItemProps, common), "name"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		res, err := d.Client.Post(ctx.GoCtx, projectPath(pid, "intake-issues"), nil,
			map[string]any{"issue": intakeIssueFields(a)})
		if err != nil {
			return nil, intakeError(err, pid)
		}
		if m, ok := res.(map[string]any); ok {
			return annotateIntakeID(m), nil
		}
		return res, nil
	})

	r.tool(ToolOpts{
		Name:        "retrieve_intake_work_item",
		Title:       "Get intake work item",
		Description: "Retrieve one intake work item. Accepts either the issue id (work_item_id) or the intake row id.",
		ReadOnly:    true,
		Schema: mcp.Obj(map[string]any{
			"project_id":   mcp.S("Project UUID."),
			"work_item_id": mcp.S("Intake work item UUID (issue id or intake row id)."),
		}, "work_item_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		wid, err := id(a, "work_item_id")
		if err != nil {
			return nil, err
		}
		q := pageQuery(a)
		q.Set("expand", "assignees,labels")
		res, err := d.Client.Get(ctx.GoCtx, projectPath(pid, "intake-issues", seg(wid))+"/", q)
		if err == nil || !plane.IsNotFound(err) {
			return res, err
		}
		if alt := resolveIntakeID(ctx.GoCtx, d, pid, wid); alt != wid {
			res, err = d.Client.Get(ctx.GoCtx, projectPath(pid, "intake-issues", seg(alt))+"/", q)
			if m, ok := res.(map[string]any); ok && err == nil {
				return annotateIntakeID(m), nil
			}
		}
		return nil, intakeError(err, pid)
	})

	r.tool(ToolOpts{
		Name:  "update_intake_work_item",
		Title: "Update intake work item",
		Description: "Update an intake work item. Only supplied fields change. Issue fields go into the nested issue " +
			"object CE expects; status is the intake state itself. Accepts the issue id or the intake row id.",
		Idempotent: true,
		Schema: mcp.Obj(mcp.Merge(workItemProps, map[string]any{
			"project_id":   mcp.S("Project UUID."),
			"work_item_id": mcp.S("Intake work item UUID (issue id or intake row id)."),
			"status":       mcp.I("Numeric intake status: -2 pending, 1 accepted. Omit to leave it unchanged."),
		}), "work_item_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		wid, err := id(a, "work_item_id")
		if err != nil {
			return nil, err
		}
		path := projectPath(pid, "intake-issues", seg(wid)) + "/"
		// CE drops the nested issue object when the same payload also carries
		// status, so the two kinds of change need separate requests.
		var res any
		send := func(body map[string]any) error {
			out, err := d.Client.Patch(ctx.GoCtx, path, nil, body)
			if err != nil && plane.IsNotFound(err) {
				if alt := resolveIntakeID(ctx.GoCtx, d, pid, wid); alt != wid {
					wid, path = alt, projectPath(pid, "intake-issues", seg(alt))+"/"
					out, err = d.Client.Patch(ctx.GoCtx, path, nil, body)
				}
			}
			if err != nil {
				return err
			}
			res = out
			return nil
		}
		if issue := intakeIssueFields(a); len(issue) > 0 {
			if err := send(map[string]any{"issue": issue}); err != nil {
				return nil, intakeError(err, pid)
			}
		}
		if v, ok := a.IntOpt("status"); ok {
			if err := send(map[string]any{"status": v}); err != nil {
				return nil, intakeError(err, pid)
			}
		}
		if m, ok := res.(map[string]any); ok {
			return annotateIntakeID(m), nil
		}
		return res, nil
	})

	r.tool(ToolOpts{
		Name:  "delete_intake_work_item",
		Title: "Delete intake work item",
		Description: "Delete an intake work item and the work item behind it. Accepts the issue id or the intake row id. " +
			"An accepted item has already become a normal work item and CE keeps it when only the intake row is " +
			"removed, so this tool deletes that work item as well and reports work_item_deleted.",
		Destructive: true,
		Schema: mcp.Obj(map[string]any{
			"project_id":   mcp.S("Project UUID."),
			"work_item_id": mcp.S("Intake work item UUID (issue id or intake row id)."),
		}, "work_item_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		wid, err := id(a, "work_item_id")
		if err != nil {
			return nil, err
		}
		_, err = d.Client.Delete(ctx.GoCtx, projectPath(pid, "intake-issues", seg(wid))+"/", nil)
		if err != nil && plane.IsNotFound(err) {
			if alt := resolveIntakeID(ctx.GoCtx, d, pid, wid); alt != wid {
				wid = alt
				_, err = d.Client.Delete(ctx.GoCtx, projectPath(pid, "intake-issues", seg(wid))+"/", nil)
			}
		}
		if err != nil {
			return nil, intakeError(err, pid)
		}
		// An accepted intake item has already become a normal work item, and CE
		// keeps that work item when the intake row is deleted. Removing only the
		// row would report success while the item stays in the project, so check
		// and delete the work item too.
		keptWorkItem := false
		if _, getErr := d.Client.Get(ctx.GoCtx, projectPath(pid, "issues", seg(wid))+"/", nil); getErr == nil {
			if _, delErr := d.Client.Delete(ctx.GoCtx, projectPath(pid, "issues", seg(wid))+"/", nil); delErr != nil {
				return nil, fmt.Errorf("intake row was deleted but the accepted work item %s remains: %w", wid, delErr)
			}
			keptWorkItem = true
		} else if !plane.IsNotFound(getErr) {
			return nil, fmt.Errorf("intake row was deleted but work item %s could not be checked: %w", wid, getErr)
		}
		return map[string]any{"deleted": true, "work_item_id": wid, "work_item_deleted": keptWorkItem}, nil
	})
}
