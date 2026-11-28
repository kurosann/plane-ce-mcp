package tools

import (
	"fmt"
	"time"

	"github.com/kurosann/plane-mcp-go/internal/mcp"
)

func registerCycles(r *Registry) {
	cycleProps := map[string]any{
		"name":        mcp.S("Cycle name, e.g. Sprint 12."),
		"description": mcp.S("Cycle description."),
		"start_date":  mcp.S("Start date (YYYY-MM-DD)."),
		"end_date":    mcp.S("End date (YYYY-MM-DD)."),
		"owned_by":    mcp.S("User id of the cycle owner."),
		"timezone":    mcp.S("IANA timezone for the cycle."),
	}
	common := map[string]any{"project_id": mcp.S("Project UUID (defaults to PLANE_PROJECT_ID).")}

	r.tool(ToolOpts{
		Name:        "list_cycles",
		Title:       "List cycles",
		Description: "List cycles (sprints) in a project. Set archived=true to list archived cycles instead.",
		ReadOnly:    true,
		Schema: mcp.Obj(mcp.Merge(common, map[string]any{
			"archived": mcp.B("List archived cycles instead of active ones."),
			"per_page": mcp.I("Page size."),
			"cursor":   mcp.S("Pagination cursor."),
		})),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		path := projectPath(pid, "cycles")
		if v, _ := a.BoolOpt("archived"); v {
			path = projectPath(pid, "archived-cycles")
		}
		p, err := d.Client.List(ctx.GoCtx, path, pageQuery(a))
		if err != nil {
			return nil, err
		}
		return listResult(p), nil
	})

	r.tool(ToolOpts{
		Name:        "create_cycle",
		Title:       "Create cycle",
		Description: "Create a cycle (sprint) in a project.",
		Schema:      mcp.Obj(mcp.Merge(cycleProps, common), "name"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		body := map[string]any{}
		for _, k := range []string{"name", "description", "start_date", "end_date", "owned_by", "timezone"} {
			put(body, a, k, k)
		}
		return d.Client.Post(ctx.GoCtx, projectPath(pid, "cycles"), nil, body)
	})

	r.tool(ToolOpts{
		Name:        "retrieve_cycle",
		Title:       "Get cycle",
		Description: "Retrieve a cycle by id, including progress counts.",
		ReadOnly:    true,
		Schema: mcp.Obj(map[string]any{
			"project_id": mcp.S("Project UUID."),
			"cycle_id":   mcp.S("Cycle UUID."),
		}, "cycle_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		cid, err := id(a, "cycle_id")
		if err != nil {
			return nil, err
		}
		return d.Client.Get(ctx.GoCtx, projectPath(pid, "cycles", seg(cid))+"/", nil)
	})

	r.tool(ToolOpts{
		Name:        "update_cycle",
		Title:       "Update cycle",
		Description: "Update a cycle. Only supplied fields change.",
		Idempotent:  true,
		Schema: mcp.Obj(mcp.Merge(cycleProps, map[string]any{
			"project_id": mcp.S("Project UUID."),
			"cycle_id":   mcp.S("Cycle UUID."),
		}), "cycle_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		cid, err := id(a, "cycle_id")
		if err != nil {
			return nil, err
		}
		body := map[string]any{}
		for _, k := range []string{"name", "description", "start_date", "end_date", "owned_by", "timezone"} {
			put(body, a, k, k)
		}
		return d.Client.Patch(ctx.GoCtx, projectPath(pid, "cycles", seg(cid))+"/", nil, body)
	})

	r.tool(ToolOpts{
		Name:        "delete_cycle",
		Title:       "Delete cycle",
		Description: "Delete a cycle. Work items stay in the project; only the cycle is removed.",
		Destructive: true,
		Schema: mcp.Obj(map[string]any{
			"project_id": mcp.S("Project UUID."),
			"cycle_id":   mcp.S("Cycle UUID."),
		}, "cycle_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		cid, err := id(a, "cycle_id")
		if err != nil {
			return nil, err
		}
		if _, err := d.Client.Delete(ctx.GoCtx, projectPath(pid, "cycles", seg(cid))+"/", nil); err != nil {
			return nil, err
		}
		return map[string]any{"deleted": true, "cycle_id": cid}, nil
	})

	r.tool(ToolOpts{
		Name:        "manage_cycle_work_items",
		Title:       "Add/remove cycle work items",
		Description: "Add work items to a cycle and/or remove them from it. Provide work_item_ids (added) and remove_work_item_ids (removed).",
		Schema: mcp.Obj(map[string]any{
			"project_id":           mcp.S("Project UUID."),
			"cycle_id":             mcp.S("Cycle UUID."),
			"work_item_ids":        mcp.A("Work item UUIDs to add to the cycle."),
			"remove_work_item_ids": mcp.A("Work item UUIDs to remove from the cycle."),
		}, "cycle_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		cid, err := id(a, "cycle_id")
		if err != nil {
			return nil, err
		}
		added, removed := 0, 0
		if ids, ok := a.StringSlice("work_item_ids"); ok && len(ids) > 0 {
			if _, err := d.Client.Post(ctx.GoCtx, projectPath(pid, "cycles", seg(cid), "cycle-issues")+"/", nil,
				map[string]any{"issues": ids}); err != nil {
				return nil, err
			}
			added = len(ids)
		}
		if ids, ok := a.StringSlice("remove_work_item_ids"); ok {
			for _, wi := range ids {
				if _, err := d.Client.Delete(ctx.GoCtx, projectPath(pid, "cycles", seg(cid), "cycle-issues", seg(wi))+"/", nil); err != nil {
					return nil, fmt.Errorf("remove %s from cycle: %w", wi, err)
				}
				removed++
			}
		}
		return map[string]any{"cycle_id": cid, "added": added, "removed": removed}, nil
	})

	r.tool(ToolOpts{
		Name:        "list_cycle_work_items",
		Title:       "List cycle work items",
		Description: "List the work items assigned to a cycle.",
		ReadOnly:    true,
		Schema: mcp.Obj(map[string]any{
			"project_id": mcp.S("Project UUID."),
			"cycle_id":   mcp.S("Cycle UUID."),
			"per_page":   mcp.I("Page size."),
			"cursor":     mcp.S("Pagination cursor."),
		}, "cycle_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		cid, err := id(a, "cycle_id")
		if err != nil {
			return nil, err
		}
		p, err := d.Client.List(ctx.GoCtx, projectPath(pid, "cycles", seg(cid), "cycle-issues")+"/", pageQuery(a))
		if err != nil {
			return nil, err
		}
		return listResult(p), nil
	})

	r.tool(ToolOpts{
		Name:  "transfer_cycle_work_items",
		Title: "Transfer cycle work items",
		Description: "Move work items from one cycle to another cycle in the same project. CE refuses to move items " +
			"out of a cycle that is still running, so complete the source cycle first with complete_cycle " +
			"(an end date before today is what makes it complete).",
		Schema: mcp.Obj(map[string]any{
			"project_id":    mcp.S("Project UUID."),
			"cycle_id":      mcp.S("Source cycle UUID."),
			"new_cycle_id":  mcp.S("Destination cycle UUID."),
			"work_item_ids": mcp.A("Optional subset of work item UUIDs; omit to transfer the whole cycle."),
		}, "cycle_id", "new_cycle_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		cid, err := id(a, "cycle_id")
		if err != nil {
			return nil, err
		}
		newID, err := id(a, "new_cycle_id")
		if err != nil {
			return nil, err
		}
		body := map[string]any{"new_cycle_id": newID}
		if ids, ok := a.StringSlice("work_item_ids"); ok && len(ids) > 0 {
			body["issues"] = ids
		}
		res, err := d.Client.Post(ctx.GoCtx, projectPath(pid, "cycles", seg(cid), "transfer-issues")+"/", nil, body)
		if err != nil {
			return nil, err
		}
		return map[string]any{"from_cycle_id": cid, "to_cycle_id": newID, "result": res}, nil
	})

	r.tool(ToolOpts{
		Name:  "complete_cycle",
		Title: "Complete cycle",
		Description: "Close a cycle by setting its end date. Plane has no explicit complete action: a cycle counts " +
			"as complete once its end date is before today, and CE refuses to archive a cycle that is not complete, " +
			"so pass a past end_date when you need to archive immediately.",
		Idempotent: true,
		Schema: mcp.Obj(map[string]any{
			"project_id": mcp.S("Project UUID."),
			"cycle_id":   mcp.S("Cycle UUID."),
			"end_date":   mcp.S("End date to set (YYYY-MM-DD); defaults to today."),
		}, "cycle_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		cid, err := id(a, "cycle_id")
		if err != nil {
			return nil, err
		}
		end := str(a, "end_date", time.Now().Format("2006-01-02"))
		return d.Client.Patch(ctx.GoCtx, projectPath(pid, "cycles", seg(cid))+"/", nil,
			map[string]any{"end_date": end})
	})

	r.tool(ToolOpts{
		Name:        "manage_cycle_archive",
		Title:       "Archive/unarchive cycle",
		Description: "Archive or unarchive a cycle. Archived cycles disappear from the default list but keep their work items.",
		Idempotent:  true,
		Schema: mcp.Obj(map[string]any{
			"project_id": mcp.S("Project UUID."),
			"cycle_id":   mcp.S("Cycle UUID."),
			"archived":   mcp.B("true archives, false unarchives."),
		}, "cycle_id", "archived"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		cid, err := id(a, "cycle_id")
		if err != nil {
			return nil, err
		}
		archived, ok := a.BoolOpt("archived")
		if !ok {
			return nil, fmt.Errorf("archived is required (true or false)")
		}
		if archived {
			if _, err := d.Client.Post(ctx.GoCtx, projectPath(pid, "cycles", seg(cid), "archive")+"/", nil, map[string]any{}); err != nil {
				return nil, err
			}
		} else {
			if _, err := d.Client.Delete(ctx.GoCtx, projectPath(pid, "archived-cycles", seg(cid), "unarchive")+"/", nil); err != nil {
				return nil, err
			}
		}
		return map[string]any{"cycle_id": cid, "archived": archived}, nil
	})
}

func registerModules(r *Registry) {
	moduleProps := map[string]any{
		"name":        mcp.S("Module name."),
		"description": mcp.S("Module description."),
		"start_date":  mcp.S("Start date (YYYY-MM-DD)."),
		"target_date": mcp.S("Target date (YYYY-MM-DD)."),
		"status":      mcp.SEnum("Module status.", "backlog", "planned", "in-progress", "paused", "completed", "cancelled"),
		"lead":        mcp.S("User id of the module lead."),
		"members":     mcp.A("User ids of module members."),
		"timezone":    mcp.S("IANA timezone."),
	}
	common := map[string]any{"project_id": mcp.S("Project UUID (defaults to PLANE_PROJECT_ID).")}

	r.tool(ToolOpts{
		Name:        "list_modules",
		Title:       "List modules",
		Description: "List modules in a project. Set archived=true to list archived modules.",
		ReadOnly:    true,
		Schema: mcp.Obj(mcp.Merge(common, map[string]any{
			"archived": mcp.B("List archived modules instead."),
			"per_page": mcp.I("Page size."),
			"cursor":   mcp.S("Pagination cursor."),
		})),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		path := projectPath(pid, "modules")
		if v, _ := a.BoolOpt("archived"); v {
			path = projectPath(pid, "archived-modules")
		}
		p, err := d.Client.List(ctx.GoCtx, path, pageQuery(a))
		if err != nil {
			return nil, err
		}
		return listResult(p), nil
	})

	r.tool(ToolOpts{
		Name:        "create_module",
		Title:       "Create module",
		Description: "Create a module in a project.",
		Schema:      mcp.Obj(mcp.Merge(moduleProps, common), "name"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		body := map[string]any{}
		for _, k := range []string{"name", "description", "start_date", "target_date", "status", "lead", "timezone"} {
			put(body, a, k, k)
		}
		putList(body, a, "members", "members")
		return d.Client.Post(ctx.GoCtx, projectPath(pid, "modules"), nil, body)
	})

	r.tool(ToolOpts{
		Name:        "retrieve_module",
		Title:       "Get module",
		Description: "Retrieve a module by id.",
		ReadOnly:    true,
		Schema: mcp.Obj(map[string]any{
			"project_id": mcp.S("Project UUID."),
			"module_id":  mcp.S("Module UUID."),
		}, "module_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		mid, err := id(a, "module_id")
		if err != nil {
			return nil, err
		}
		return d.Client.Get(ctx.GoCtx, projectPath(pid, "modules", seg(mid))+"/", nil)
	})

	r.tool(ToolOpts{
		Name:        "update_module",
		Title:       "Update module",
		Description: "Update a module. Only supplied fields change.",
		Idempotent:  true,
		Schema: mcp.Obj(mcp.Merge(moduleProps, map[string]any{
			"project_id": mcp.S("Project UUID."),
			"module_id":  mcp.S("Module UUID."),
		}), "module_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		mid, err := id(a, "module_id")
		if err != nil {
			return nil, err
		}
		body := map[string]any{}
		for _, k := range []string{"name", "description", "start_date", "target_date", "status", "lead", "timezone"} {
			put(body, a, k, k)
		}
		putList(body, a, "members", "members")
		return d.Client.Patch(ctx.GoCtx, projectPath(pid, "modules", seg(mid))+"/", nil, body)
	})

	r.tool(ToolOpts{
		Name:        "delete_module",
		Title:       "Delete module",
		Description: "Delete a module. Work items stay in the project.",
		Destructive: true,
		Schema: mcp.Obj(map[string]any{
			"project_id": mcp.S("Project UUID."),
			"module_id":  mcp.S("Module UUID."),
		}, "module_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		mid, err := id(a, "module_id")
		if err != nil {
			return nil, err
		}
		if _, err := d.Client.Delete(ctx.GoCtx, projectPath(pid, "modules", seg(mid))+"/", nil); err != nil {
			return nil, err
		}
		return map[string]any{"deleted": true, "module_id": mid}, nil
	})

	r.tool(ToolOpts{
		Name:        "manage_module_work_items",
		Title:       "Add/remove module work items",
		Description: "Add work items to a module and/or remove them. Provide work_item_ids and/or remove_work_item_ids.",
		Schema: mcp.Obj(map[string]any{
			"project_id":           mcp.S("Project UUID."),
			"module_id":            mcp.S("Module UUID."),
			"work_item_ids":        mcp.A("Work item UUIDs to add."),
			"remove_work_item_ids": mcp.A("Work item UUIDs to remove."),
		}, "module_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		mid, err := id(a, "module_id")
		if err != nil {
			return nil, err
		}
		added, removed := 0, 0
		if ids, ok := a.StringSlice("work_item_ids"); ok && len(ids) > 0 {
			if _, err := d.Client.Post(ctx.GoCtx, projectPath(pid, "modules", seg(mid), "module-issues")+"/", nil,
				map[string]any{"issues": ids}); err != nil {
				return nil, err
			}
			added = len(ids)
		}
		if ids, ok := a.StringSlice("remove_work_item_ids"); ok {
			for _, wi := range ids {
				if _, err := d.Client.Delete(ctx.GoCtx, projectPath(pid, "modules", seg(mid), "module-issues", seg(wi))+"/", nil); err != nil {
					return nil, fmt.Errorf("remove %s from module: %w", wi, err)
				}
				removed++
			}
		}
		return map[string]any{"module_id": mid, "added": added, "removed": removed}, nil
	})

	r.tool(ToolOpts{
		Name:        "list_module_work_items",
		Title:       "List module work items",
		Description: "List the work items assigned to a module.",
		ReadOnly:    true,
		Schema: mcp.Obj(map[string]any{
			"project_id": mcp.S("Project UUID."),
			"module_id":  mcp.S("Module UUID."),
			"per_page":   mcp.I("Page size."),
			"cursor":     mcp.S("Pagination cursor."),
		}, "module_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		mid, err := id(a, "module_id")
		if err != nil {
			return nil, err
		}
		p, err := d.Client.List(ctx.GoCtx, projectPath(pid, "modules", seg(mid), "module-issues")+"/", pageQuery(a))
		if err != nil {
			return nil, err
		}
		return listResult(p), nil
	})

	r.tool(ToolOpts{
		Name:        "manage_module_archive",
		Title:       "Archive/unarchive module",
		Description: "Archive or unarchive a module.",
		Idempotent:  true,
		Schema: mcp.Obj(map[string]any{
			"project_id": mcp.S("Project UUID."),
			"module_id":  mcp.S("Module UUID."),
			"archived":   mcp.B("true archives, false unarchives."),
		}, "module_id", "archived"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		mid, err := id(a, "module_id")
		if err != nil {
			return nil, err
		}
		archived, ok := a.BoolOpt("archived")
		if !ok {
			return nil, fmt.Errorf("archived is required (true or false)")
		}
		if archived {
			if _, err := d.Client.Post(ctx.GoCtx, projectPath(pid, "modules", seg(mid), "archive")+"/", nil, map[string]any{}); err != nil {
				return nil, err
			}
		} else {
			if _, err := d.Client.Delete(ctx.GoCtx, projectPath(pid, "archived-modules", seg(mid), "unarchive")+"/", nil); err != nil {
				return nil, err
			}
		}
		return map[string]any{"module_id": mid, "archived": archived}, nil
	})
}
