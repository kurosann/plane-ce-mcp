package tools

import (
	"fmt"

	"github.com/kurosann/plane-mcp-go/internal/mcp"
)

func registerWorkspace(r *Registry) {
	r.tool(ToolOpts{
		Name:        "get_me",
		Title:       "Get current user",
		Description: "Return the Plane user that owns the configured API token. Useful to verify credentials and find your user_id for assignees.",
		ReadOnly:    true,
		Schema:      mcp.Obj(map[string]any{}),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		return d.Client.Do(ctx.GoCtx, "GET", "/api/v1/users/me/", nil, nil)
	})

	r.tool(ToolOpts{
		Name:        "get_workspace_members",
		Title:       "List workspace members",
		Description: "List all members of the workspace with their ids and roles. Use the ids as assignees when creating or updating work items.",
		ReadOnly:    true,
		Schema: mcp.Obj(mcp.Merge(map[string]any{
			"first_name": mcp.S("Filter members whose first name contains this string."),
		}, map[string]any{"per_page": mcp.I("Page size."), "cursor": mcp.S("Pagination cursor.")})),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		p, err := d.Client.List(ctx.GoCtx, "members/", pageQuery(a))
		if err != nil {
			return nil, err
		}
		if q, ok := a.StringOpt("first_name"); ok {
			filtered := make([]any, 0, len(p.Results))
			for _, item := range p.Results {
				if m, ok := item.(map[string]any); ok {
					if name, _ := m["first_name"].(string); containsFold(name, q) {
						filtered = append(filtered, m)
					}
				}
			}
			p.Results = filtered
		}
		return listResult(p), nil
	})

}

func registerProjects(r *Registry) {
	projectProps := map[string]any{
		"name":             mcp.S("Project name."),
		"identifier":       mcp.S("Short uppercase identifier, e.g. FORSC (max 12 chars)."),
		"description":      mcp.S("Project description (plain text)."),
		"network":          mcp.SEnum("Visibility: 2 = secret (default), 0 = public, 1 = legacy public.", "2", "0", "1"),
		"emoji":            mcp.S("Project emoji."),
		"cover_image":      mcp.S("Cover image URL."),
		"project_lead":     mcp.S("User id of the project lead."),
		"default_assignee": mcp.S("User id assigned to new work items by default."),
		"timezone":         mcp.S("IANA timezone, e.g. Asia/Shanghai."),
		"module_view":      mcp.B("Enable the modules view."),
		"cycle_view":       mcp.B("Enable the cycles view."),
		"page_view":        mcp.B("Enable the pages view."),
		"intake_view":      mcp.B("Enable the intake (triage inbox) view. Required before the intake tools work."),
		"issue_views_view": mcp.B("Enable the saved issue views."),
	}

	r.tool(ToolOpts{
		Name:        "list_projects",
		Title:       "List projects",
		Description: "List every project in the workspace. Returns id, name, identifier and counts; use project_id from here in all other tools.",
		ReadOnly:    true,
		Schema: mcp.Obj(mcp.WithDefaults(map[string]any{
			"archived": mcp.B("Include archived projects (default false)."),
		})),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		q := pageQuery(a)
		if v, ok := a.BoolOpt("archived"); ok {
			q.Set("archived", boolStr(v))
		}
		p, err := d.Client.List(ctx.GoCtx, "projects/", q)
		if err != nil {
			return nil, err
		}
		return listResult(p), nil
	})

	r.tool(ToolOpts{
		Name:  "create_project",
		Title: "Create project",
		Description: "Create a new project. identifier is required and must be unique across the workspace, and the " +
			"name may not contain special characters. The cycle, module, page and intake views are enabled unless you " +
			"pass the matching *_view flag as false, because CE disables those features on a project created without them.",
		Schema: mcp.Obj(mcp.Merge(projectProps, map[string]any{
			"estimate": mcp.S("Estimate id to attach."),
		}), "name", "identifier"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		body := map[string]any{}
		for _, k := range []string{"name", "identifier", "description", "emoji", "cover_image", "project_lead", "default_assignee", "timezone", "estimate"} {
			put(body, a, k, k)
		}
		// CE only enables page_view when the field is omitted and leaves
		// cycle/module/intake/issue_views off, which would make those tools fail
		// on the new project. The web UI sends all five as true, so match it
		// unless the caller asks for something else.
		for _, k := range []string{"module_view", "cycle_view", "page_view", "intake_view", "issue_views_view"} {
			body[k] = true
		}
		if v, ok := a.StringOpt("network"); ok {
			n := 2
			_, _ = fmt.Sscan(v, &n)
			body["network"] = n
		}
		for _, k := range []string{"module_view", "cycle_view", "page_view", "intake_view", "issue_views_view"} {
			putBool(body, a, k, k)
		}
		return d.Client.Post(ctx.GoCtx, "projects/", nil, body)
	})

	r.tool(ToolOpts{
		Name:        "retrieve_project",
		Title:       "Get project",
		Description: "Retrieve one project by id, including its summary, members count and settings.",
		ReadOnly:    true,
		Schema:      mcp.Obj(map[string]any{"project_id": mcp.S("Project UUID.")}, "project_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		return d.Client.Get(ctx.GoCtx, projectPath(pid), nil)
	})

	r.tool(ToolOpts{
		Name:        "update_project",
		Title:       "Update project",
		Description: "Update project fields. Only supplied fields change.",
		Idempotent:  true,
		Schema: mcp.Obj(mcp.Merge(projectProps, map[string]any{
			"project_id":  mcp.S("Project UUID."),
			"archived_at": mcp.S("Set to an ISO timestamp to archive the project."),
		}), "project_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		body := map[string]any{}
		for _, k := range []string{"name", "identifier", "description", "emoji", "cover_image", "project_lead", "default_assignee", "timezone", "archived_at"} {
			put(body, a, k, k)
		}
		if v, ok := a.StringOpt("network"); ok {
			n := 2
			_, _ = fmt.Sscan(v, &n)
			body["network"] = n
		}
		for _, k := range []string{"module_view", "cycle_view", "page_view", "intake_view", "issue_views_view"} {
			putBool(body, a, k, k)
		}
		return d.Client.Patch(ctx.GoCtx, projectPath(pid), nil, body)
	})

	r.tool(ToolOpts{
		Name:  "manage_project_archive",
		Title: "Archive or unarchive a project",
		Description: "Archive a project (archive=true) or restore it (archive=false). Archived projects are hidden " +
			"from the default project list but keep every work item, cycle and module.",
		Idempotent: true,
		Schema: mcp.Obj(map[string]any{
			"project_id": mcp.S("Project UUID."),
			"archive":    mcp.B("true archives, false restores."),
		}, "project_id", "archive"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		archive, ok := a.BoolOpt("archive")
		if !ok {
			return nil, fmt.Errorf("archive is required (true or false)")
		}
		path := projectPath(pid, "archive") + "/"
		if archive {
			if _, err := d.Client.Post(ctx.GoCtx, path, nil, map[string]any{}); err != nil {
				return nil, err
			}
		} else if _, err := d.Client.Delete(ctx.GoCtx, path, nil); err != nil {
			return nil, err
		}
		return map[string]any{"project_id": pid, "archived": archive}, nil
	})

	r.tool(ToolOpts{
		Name:        "delete_project",
		Title:       "Delete project",
		Description: "Permanently delete a project and everything in it. This cannot be undone.",
		Destructive: true,
		Schema:      mcp.Obj(map[string]any{"project_id": mcp.S("Project UUID.")}, "project_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		if _, err := d.Client.Delete(ctx.GoCtx, projectPath(pid), nil); err != nil {
			return nil, err
		}
		return map[string]any{"deleted": true, "project_id": pid}, nil
	})

	r.tool(ToolOpts{
		Name:        "get_project_members",
		Title:       "List project members",
		Description: "List the members of a project with their ids, emails and project roles. Use ids for assignees.",
		ReadOnly:    true,
		Schema: mcp.Obj(mcp.Merge(map[string]any{
			"project_id": mcp.S("Project UUID (defaults to PLANE_PROJECT_ID)."),
		}, map[string]any{"per_page": mcp.I("Page size."), "cursor": mcp.S("Pagination cursor.")})),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		p, err := d.Client.List(ctx.GoCtx, projectPath(pid, "project-members"), pageQuery(a))
		if err != nil {
			return nil, err
		}
		return listResult(p), nil
	})
}
