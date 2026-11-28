package tools

import (
	"github.com/kurosann/plane-ce-mcp/internal/mcp"
)

func registerStates(r *Registry) {
	stateProps := map[string]any{
		"name":     mcp.S("State name, e.g. In Progress."),
		"color":    mcp.S("Hex color, e.g. #F59E0B."),
		"group":    mcp.SEnum("State group.", "backlog", "unstarted", "started", "completed", "cancelled"),
		"sequence": mcp.N("Order within the board (lower comes first)."),
		"default":  mcp.B("Make this the default state for new work items."),
	}
	common := map[string]any{"project_id": mcp.S("Project UUID (defaults to PLANE_PROJECT_ID).")}

	r.tool(ToolOpts{
		Name:        "list_states",
		Title:       "List states",
		Description: "List the workflow states (columns) of a project. Use state ids when creating or moving work items.",
		ReadOnly:    true,
		Schema: mcp.Obj(mcp.Merge(common, map[string]any{
			"per_page": mcp.I("Page size."),
			"cursor":   mcp.S("Pagination cursor."),
			"group":    mcp.S("Filter by group (backlog, unstarted, started, completed, cancelled)."),
		})),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		q := pageQuery(a)
		if g, ok := a.StringOpt("group"); ok {
			q.Set("group", g)
		}
		p, err := d.Client.List(ctx.GoCtx, projectPath(pid, "states"), q)
		if err != nil {
			return nil, err
		}
		return listResult(p), nil
	})

	r.tool(ToolOpts{
		Name:        "create_state",
		Title:       "Create state",
		Description: "Create a workflow state in a project.",
		Schema:      mcp.Obj(mcp.Merge(stateProps, common), "name", "color"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		body := map[string]any{}
		for _, k := range []string{"name", "color", "group"} {
			put(body, a, k, k)
		}
		putFloat(body, a, "sequence", "sequence")
		putBool(body, a, "default", "default")
		return d.Client.Post(ctx.GoCtx, projectPath(pid, "states"), nil, body)
	})

	r.tool(ToolOpts{
		Name:        "retrieve_state",
		Title:       "Get state",
		Description: "Retrieve a workflow state by id.",
		ReadOnly:    true,
		Schema: mcp.Obj(map[string]any{
			"project_id": mcp.S("Project UUID."),
			"state_id":   mcp.S("State UUID."),
		}, "state_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		sid, err := id(a, "state_id")
		if err != nil {
			return nil, err
		}
		return d.Client.Get(ctx.GoCtx, projectPath(pid, "states", seg(sid))+"/", nil)
	})

	r.tool(ToolOpts{
		Name:        "update_state",
		Title:       "Update state",
		Description: "Update a workflow state. Only supplied fields change.",
		Idempotent:  true,
		Schema: mcp.Obj(mcp.Merge(stateProps, map[string]any{
			"project_id": mcp.S("Project UUID."),
			"state_id":   mcp.S("State UUID."),
		}), "state_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		sid, err := id(a, "state_id")
		if err != nil {
			return nil, err
		}
		body := map[string]any{}
		for _, k := range []string{"name", "color", "group"} {
			put(body, a, k, k)
		}
		putFloat(body, a, "sequence", "sequence")
		putBool(body, a, "default", "default")
		return d.Client.Patch(ctx.GoCtx, projectPath(pid, "states", seg(sid))+"/", nil, body)
	})

	r.tool(ToolOpts{
		Name:        "delete_state",
		Title:       "Delete state",
		Description: "Delete a workflow state. Work items in it must be moved first (Plane rejects deleting a non-empty state).",
		Destructive: true,
		Schema: mcp.Obj(map[string]any{
			"project_id": mcp.S("Project UUID."),
			"state_id":   mcp.S("State UUID."),
		}, "state_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		sid, err := id(a, "state_id")
		if err != nil {
			return nil, err
		}
		if _, err := d.Client.Delete(ctx.GoCtx, projectPath(pid, "states", seg(sid))+"/", nil); err != nil {
			return nil, err
		}
		return map[string]any{"deleted": true, "state_id": sid}, nil
	})
}

func registerLabels(r *Registry) {
	labelProps := map[string]any{
		"name":        mcp.S("Label name."),
		"color":       mcp.S("Hex color, e.g. #3B82F6."),
		"description": mcp.S("Optional description."),
		"parent":      mcp.S("Parent label UUID for nested labels."),
	}
	common := map[string]any{"project_id": mcp.S("Project UUID (defaults to PLANE_PROJECT_ID).")}

	r.tool(ToolOpts{
		Name:        "list_labels",
		Title:       "List labels",
		Description: "List the labels of a project. Use label ids in work item labels.",
		ReadOnly:    true,
		Schema:      mcp.Obj(mcp.Merge(common, map[string]any{"per_page": mcp.I("Page size."), "cursor": mcp.S("Pagination cursor.")})),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		p, err := d.Client.List(ctx.GoCtx, projectPath(pid, "labels"), pageQuery(a))
		if err != nil {
			return nil, err
		}
		return listResult(p), nil
	})

	r.tool(ToolOpts{
		Name:        "create_label",
		Title:       "Create label",
		Description: "Create a label in a project.",
		Schema:      mcp.Obj(mcp.Merge(labelProps, common), "name"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		body := map[string]any{}
		for _, k := range []string{"name", "color", "description", "parent"} {
			put(body, a, k, k)
		}
		return d.Client.Post(ctx.GoCtx, projectPath(pid, "labels"), nil, body)
	})

	r.tool(ToolOpts{
		Name:        "retrieve_label",
		Title:       "Get label",
		Description: "Retrieve a label by id.",
		ReadOnly:    true,
		Schema: mcp.Obj(map[string]any{
			"project_id": mcp.S("Project UUID."),
			"label_id":   mcp.S("Label UUID."),
		}, "label_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		lid, err := id(a, "label_id")
		if err != nil {
			return nil, err
		}
		return d.Client.Get(ctx.GoCtx, projectPath(pid, "labels", seg(lid))+"/", nil)
	})

	r.tool(ToolOpts{
		Name:        "update_label",
		Title:       "Update label",
		Description: "Update a label. Only supplied fields change.",
		Idempotent:  true,
		Schema: mcp.Obj(mcp.Merge(labelProps, map[string]any{
			"project_id": mcp.S("Project UUID."),
			"label_id":   mcp.S("Label UUID."),
		}), "label_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		lid, err := id(a, "label_id")
		if err != nil {
			return nil, err
		}
		body := map[string]any{}
		for _, k := range []string{"name", "color", "description", "parent"} {
			put(body, a, k, k)
		}
		return d.Client.Patch(ctx.GoCtx, projectPath(pid, "labels", seg(lid))+"/", nil, body)
	})

	r.tool(ToolOpts{
		Name:        "delete_label",
		Title:       "Delete label",
		Description: "Delete a label from a project.",
		Destructive: true,
		Schema: mcp.Obj(map[string]any{
			"project_id": mcp.S("Project UUID."),
			"label_id":   mcp.S("Label UUID."),
		}, "label_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		lid, err := id(a, "label_id")
		if err != nil {
			return nil, err
		}
		if _, err := d.Client.Delete(ctx.GoCtx, projectPath(pid, "labels", seg(lid))+"/", nil); err != nil {
			return nil, err
		}
		return map[string]any{"deleted": true, "label_id": lid}, nil
	})
}
