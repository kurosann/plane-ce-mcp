package tools

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/kurosann/plane-mcp-go/internal/mcp"
)

// workItemProps are the writable work-item fields shared by create and update.
func workItemProps() map[string]any {
	return map[string]any{
		"name":                 mcp.S("Work item title."),
		"description_html":     mcp.S("Description as HTML (Plane's native rich text)."),
		"description_stripped": mcp.S("Plain-text description. Wrapped into HTML and stored as description_html; ignored when description_html is given."),
		"priority":             mcp.SEnum("Priority.", "urgent", "high", "medium", "low", "none"),
		"state_id":             mcp.S("UUID of the state to move the work item to."),
		"assignees":            mcp.A("User UUIDs assigned to the work item. Replaces the whole list."),
		"labels":               mcp.A("Label UUIDs. Replaces the whole list."),
		"start_date":           mcp.S("Start date (YYYY-MM-DD)."),
		"target_date":          mcp.S("Target date (YYYY-MM-DD)."),
		"parent_id":            mcp.S("UUID of the parent work item."),
		"type_id":              mcp.S("UUID of the work item type (may be unavailable on CE)."),
		"point":                mcp.I("Story point value."),
		"estimate_point":       mcp.S("Estimate point id (only when estimates are enabled)."),
		"sort_order":           mcp.N("Sort order."),
		"is_draft":             mcp.B("Whether the work item is a draft."),
		"external_id":          mcp.S("Identifier in an external system."),
		"external_source":      mcp.S("Name of the external system."),
	}
}

// workItemBody maps supplied arguments onto Plane's work-item payload. Plane
// names the state field "state" and the parent field "parent", so the friendlier
// state_id/parent_id arguments are translated here.
func workItemBody(a mcp.Args) map[string]any {
	body := map[string]any{}
	put(body, a, "name", "name")
	if html, ok := pickDescription(a, "description_html", "description_stripped", "description"); ok {
		body["description_html"] = html
	}
	for _, k := range []string{"priority", "start_date", "target_date", "type_id",
		"estimate_point", "external_id", "external_source"} {
		put(body, a, k, k)
	}
	if v, ok := a.StringOpt("state_id"); ok {
		body["state"] = v
	}
	if v, ok := a.StringOpt("parent_id"); ok {
		body["parent"] = v
	}
	putList(body, a, "assignees", "assignees")
	putList(body, a, "labels", "labels")
	putInt(body, a, "point", "point")
	putFloat(body, a, "sort_order", "sort_order")
	putBool(body, a, "is_draft", "is_draft")
	return body
}

// clientFilters are the CE-side filter arguments. Plane Community Edition's v1
// issue list accepts neither PQL nor structured query filters (it answers 400
// for pql and silently ignores everything else), so these are applied here over
// the fetched pages instead.
type clientFilters struct {
	stateID  string
	priority string
	assignee string
	label    string
	name     string
}

func newClientFilters(a mcp.Args) clientFilters {
	return clientFilters{
		stateID:  a.StringOr("state_id", ""),
		priority: a.StringOr("priority", ""),
		assignee: a.StringOr("assignee_id", ""),
		label:    a.StringOr("label_id", ""),
		name:     a.StringOr("name_contains", ""),
	}
}

func (f clientFilters) empty() bool {
	return f.stateID == "" && f.priority == "" &&
		f.assignee == "" && f.label == "" && f.name == ""
}

func (f clientFilters) match(item map[string]any) bool {
	if f.priority != "" && !strings.EqualFold(asText(item["priority"]), f.priority) {
		return false
	}
	if f.stateID != "" && idOf(item["state"]) != f.stateID {
		return false
	}
	if f.assignee != "" && !hasID(item["assignees"], f.assignee) {
		return false
	}
	if f.label != "" && !hasID(item["labels"], f.label) {
		return false
	}
	if f.name != "" && !containsFold(asText(item["name"]), f.name) {
		return false
	}
	return true
}

func asText(v any) string {
	s, _ := v.(string)
	return s
}

// idOf reads an id that may be a bare string or an expanded object, because
// expand=state turns the field into {"id": ...}.
func idOf(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case map[string]any:
		return asText(t["id"])
	}
	return ""
}

// hasID reports whether a list of objects (or ids) contains the given id.
func hasID(v any, want string) bool {
	list, ok := v.([]any)
	if !ok {
		return false
	}
	for _, entry := range list {
		switch t := entry.(type) {
		case string:
			if t == want {
				return true
			}
		case map[string]any:
			if asText(t["id"]) == want {
				return true
			}
		}
	}
	return false
}

// filterResults keeps only matching work items and reports how many were read.
func filterResults(items []any, f clientFilters) []any {
	out := make([]any, 0, len(items))
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if f.match(m) {
			out = append(out, item)
		}
	}
	return out
}

func registerWorkItems(r *Registry) {
	common := map[string]any{"project_id": mcp.S("Project UUID (defaults to PLANE_PROJECT_ID).")}

	r.tool(ToolOpts{
		Name:  "list_work_items",
		Title: "List work items",
		Description: "List work items in a project. Plane CE has no server-side PQL or structured filters: " +
			"state_id / priority / assignee_id / label_id / name_contains are applied client-side over " +
			"the fetched pages (use max_pages to bound the scan).",
		ReadOnly: true,
		Schema: mcp.Obj(mcp.Merge(common, map[string]any{
			"per_page":        mcp.I("Page size (Plane default 100)."),
			"cursor":          mcp.S("Pagination cursor from a previous response."),
			"order_by":        mcp.S("Order field, prefix with '-' for descending."),
			"expand":          mcp.S("Comma-separated relations to expand."),
			"fields":          mcp.S("Comma-separated sparse fieldset."),
			"external_id":     mcp.S("Filter by external id."),
			"external_source": mcp.S("Filter by external source."),
			"state_id":        mcp.S("Client-side: state UUID."),
			"priority":        mcp.SEnum("Client-side: priority.", "urgent", "high", "medium", "low", "none"),
			"assignee_id":     mcp.S("Client-side: user UUID that must be assigned."),
			"label_id":        mcp.S("Client-side: label UUID that must be attached."),
			"name_contains":   mcp.S("Client-side: case-insensitive substring of the title."),
			"max_pages":       mcp.I("How many pages to scan when client-side filters are used (default 10)."),
		})),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		path := projectPath(pid, "issues")
		q := pageQuery(a)
		for _, k := range []string{"expand", "fields", "external_id", "external_source"} {
			if v, ok := a.StringOpt(k); ok {
				q.Set(k, v)
			}
		}
		filters := newClientFilters(a)
		if filters.empty() {
			p, err := d.Client.List(ctx.GoCtx, path, q)
			if err != nil {
				return nil, err
			}
			return listResult(p), nil
		}

		maxPages, _ := a.IntOpt("max_pages")
		if maxPages <= 0 {
			maxPages = 10
		}
		// CE forwards `fields` verbatim, so a projection could strip the very
		// properties this call filters on and silently produce no matches.
		fieldsDropped := a.Has("fields")
		if fieldsDropped {
			q.Del("fields")
		}
		p, err := d.Client.ListAll(ctx.GoCtx, path, q, maxPages)
		if err != nil {
			return nil, err
		}
		matched := filterResults(p.Results, filters)
		out := map[string]any{
			"results":     matched,
			"count":       len(matched),
			"scanned":     len(p.Results),
			"filtered_by": "client",
			"has_more":    p.HasMore(),
			"note":        "Plane CE does not support server-side work-item filters; results were filtered locally over the scanned pages.",
		}
		if p.HasMore() {
			out["note"] = "Scan stopped at max_pages while more work items exist; raise max_pages for a complete result."
		}
		if fieldsDropped {
			out["fields_ignored"] = true
			out["note"] = fmt.Sprint(out["note"], " The fields projection was ignored because client-side filtering ",
				"needs the full record.")
		}
		return out, nil
	})

	r.tool(ToolOpts{
		Name:        "create_work_item",
		Title:       "Create work item",
		Description: "Create a work item in a project.",
		Schema:      mcp.Obj(mcp.Merge(workItemProps(), common), "name"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		return d.Client.Post(ctx.GoCtx, projectPath(pid, "issues"), nil, workItemBody(a))
	})

	r.tool(ToolOpts{
		Name:        "retrieve_work_item",
		Title:       "Get work item",
		Description: "Retrieve one work item by UUID.",
		ReadOnly:    true,
		Schema: mcp.Obj(map[string]any{
			"project_id":   mcp.S("Project UUID."),
			"work_item_id": mcp.S("Work item UUID."),
			"expand":       mcp.S("Comma-separated relations to expand."),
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
		if v, ok := a.StringOpt("expand"); ok {
			q.Set("expand", v)
		}
		return d.Client.Get(ctx.GoCtx, projectPath(pid, "issues", seg(wid))+"/", q)
	})

	r.tool(ToolOpts{
		Name:  "retrieve_work_item_by_identifier",
		Title: "Get work item by identifier",
		Description: "Retrieve a work item from its human identifier such as PROJ-42 (the trailing number is the " +
			"sequence id). CE has no lookup endpoint, so pages are scanned client-side.",
		ReadOnly: true,
		Schema: mcp.Obj(map[string]any{
			"identifier": mcp.S("Identifier like PROJ-42 or just 42."),
			"project_id": mcp.S("Project UUID."),
			"max_pages":  mcp.I("How many pages to scan (default 20, 100 items each)."),
		}, "identifier"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		raw, err := a.String("identifier")
		if err != nil {
			return nil, err
		}
		seq, err := parseSequenceID(raw)
		if err != nil {
			return nil, err
		}
		maxPages, _ := a.IntOpt("max_pages")
		if maxPages <= 0 {
			maxPages = 20
		}
		q := pageQuery(a)
		if _, ok := a.StringOpt("per_page"); !ok {
			q.Set("per_page", "100")
		}
		p, err := d.Client.ListAll(ctx.GoCtx, projectPath(pid, "issues"), q, maxPages)
		if err != nil {
			return nil, err
		}
		for _, item := range p.Results {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if asInt64(m["sequence_id"]) == seq {
				return m, nil
			}
		}
		return nil, fmt.Errorf("no work item with sequence id %d was found in the first %d scanned pages", seq, maxPages)
	})

	r.tool(ToolOpts{
		Name:        "update_work_item",
		Title:       "Update work item",
		Description: "Update a work item. Only the supplied fields change; lists replace their previous value.",
		Idempotent:  true,
		Schema: mcp.Obj(mcp.Merge(workItemProps(), map[string]any{
			"project_id":   mcp.S("Project UUID."),
			"work_item_id": mcp.S("Work item UUID."),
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
		body := workItemBody(a)
		if len(body) == 0 {
			return nil, fmt.Errorf("supply at least one field to update")
		}
		return d.Client.Patch(ctx.GoCtx, projectPath(pid, "issues", seg(wid))+"/", nil, body)
	})

	r.tool(ToolOpts{
		Name:        "delete_work_item",
		Title:       "Delete work item",
		Description: "Delete a work item permanently.",
		Destructive: true,
		Schema: mcp.Obj(map[string]any{
			"project_id":   mcp.S("Project UUID."),
			"work_item_id": mcp.S("Work item UUID."),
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
		if _, err := d.Client.Delete(ctx.GoCtx, projectPath(pid, "issues", seg(wid))+"/", nil); err != nil {
			return nil, err
		}
		return map[string]any{"deleted": true, "work_item_id": wid}, nil
	})

	r.tool(ToolOpts{
		Name:        "manage_work_item_assignee",
		Title:       "Add or remove an assignee",
		Description: "Add and/or remove a single assignee without replacing the whole list (removal is applied first).",
		Schema: mcp.Obj(map[string]any{
			"project_id":     mcp.S("Project UUID."),
			"work_item_id":   mcp.S("Work item UUID."),
			"add_user_id":    mcp.S("User UUID to assign."),
			"remove_user_id": mcp.S("User UUID to unassign."),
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
		path := projectPath(pid, "issues", seg(wid)) + "/"
		cur, err := d.Client.Get(ctx.GoCtx, path, nil)
		if err != nil {
			return nil, err
		}
		m, err := decodeMap(cur)
		if err != nil {
			return nil, err
		}
		ids := objectIDs(m["assignees"])
		if rm, ok := a.StringOpt("remove_user_id"); ok {
			ids = removeString(ids, rm)
		}
		if add, ok := a.StringOpt("add_user_id"); ok && !containsString(ids, add) {
			ids = append(ids, add)
		}
		return d.Client.Patch(ctx.GoCtx, path, nil, map[string]any{"assignees": ids})
	})

	r.tool(ToolOpts{
		Name:        "manage_work_item_label",
		Title:       "Add or remove a label",
		Description: "Add and/or remove a single label without replacing the whole list (removal is applied first).",
		Schema: mcp.Obj(map[string]any{
			"project_id":      mcp.S("Project UUID."),
			"work_item_id":    mcp.S("Work item UUID."),
			"add_label_id":    mcp.S("Label UUID to attach."),
			"remove_label_id": mcp.S("Label UUID to detach."),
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
		path := projectPath(pid, "issues", seg(wid)) + "/"
		cur, err := d.Client.Get(ctx.GoCtx, path, nil)
		if err != nil {
			return nil, err
		}
		m, err := decodeMap(cur)
		if err != nil {
			return nil, err
		}
		ids := objectIDs(m["labels"])
		if rm, ok := a.StringOpt("remove_label_id"); ok {
			ids = removeString(ids, rm)
		}
		if add, ok := a.StringOpt("add_label_id"); ok && !containsString(ids, add) {
			ids = append(ids, add)
		}
		return d.Client.Patch(ctx.GoCtx, path, nil, map[string]any{"labels": ids})
	})

	r.tool(ToolOpts{
		Name:  "search_work_items",
		Title: "Search work items",
		Description: "Search work items by title text, sequence id, or identifier such as PROJ-42. The " +
			"numeric part of an identifier is matched against sequence_id; the prefix is not validated " +
			"against the project. Plane CE's work-items/search endpoint always returns an empty list, so " +
			"this scans a project client-side.",
		ReadOnly: true,
		Schema: mcp.Obj(map[string]any{
			"query":      mcp.S("Text to look for (case-insensitive), a sequence id, or an identifier like PROJ-42."),
			"project_id": mcp.S("Project UUID (defaults to PLANE_PROJECT_ID)."),
			"max_pages":  mcp.I("How many pages to scan (default 10, 100 items each)."),
			"per_page":   mcp.I("Page size while scanning (default 100)."),
		}, "query"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		query, err := a.String("query")
		if err != nil {
			return nil, err
		}
		maxPages, _ := a.IntOpt("max_pages")
		if maxPages <= 0 {
			maxPages = 10
		}
		q := pageQuery(a)
		if _, ok := a.StringOpt("per_page"); !ok {
			q.Set("per_page", "100")
		}
		// An identifier such as PROJ-42 never appears in a title, so match its
		// numeric part against sequence_id instead.
		wantedSeq := int64(-1)
		if i := strings.LastIndex(query, "-"); i > 0 && i < len(query)-1 {
			if n, perr := strconv.ParseInt(query[i+1:], 10, 64); perr == nil {
				wantedSeq = n
			}
		}
		p, err := d.Client.ListAll(ctx.GoCtx, projectPath(pid, "issues"), q, maxPages)
		if err != nil {
			return nil, err
		}
		matches := make([]any, 0, 8)
		for _, item := range p.Results {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			seq := asInt64(m["sequence_id"])
			if containsFold(asText(m["name"]), query) ||
				containsFold(strconv.FormatInt(seq, 10), query) ||
				(wantedSeq >= 0 && seq == wantedSeq) {
				matches = append(matches, m)
			}
		}
		return map[string]any{
			"results":  matches,
			"count":    len(matches),
			"scanned":  len(p.Results),
			"has_more": p.HasMore(),
			"note":     "Searched client-side over the scanned pages of this project.",
		}, nil
	})

	r.tool(ToolOpts{
		Name:  "list_archived_work_items",
		Title: "List archived work items",
		Description: "List archived work items in a project. Requires CE app-session credentials " +
			"(PLANE_SESSION_EMAIL/PLANE_SESSION_PASSWORD or PLANE_SESSION_COOKIE), because /api/v1 has no archived-issues route.",
		ReadOnly: true,
		Schema: mcp.Obj(map[string]any{
			"project_id": mcp.S("Project UUID."),
			"per_page":   mcp.I("Page size."),
			"cursor":     mcp.S("Pagination cursor."),
		}),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		if err := d.requireSession(ctx); err != nil {
			return nil, err
		}
		raw, err := d.App.Get(ctx.GoCtx, d.appPath("projects", pid, "archived-issues")+"/", pageQuery(a))
		if err != nil {
			return nil, err
		}
		return appListResult(raw), nil
	})

	r.tool(ToolOpts{
		Name:  "manage_work_item_archive",
		Title: "Archive or unarchive a work item",
		Description: "Archive (archive=true) or unarchive a work item. Only completed/cancelled work items can be archived. " +
			"Requires CE app-session credentials.",
		Destructive: true,
		Schema: mcp.Obj(map[string]any{
			"project_id":   mcp.S("Project UUID."),
			"work_item_id": mcp.S("Work item UUID."),
			"archive":      mcp.B("true to archive, false to unarchive."),
		}, "work_item_id", "archive"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		wid, err := id(a, "work_item_id")
		if err != nil {
			return nil, err
		}
		if err := d.requireSession(ctx); err != nil {
			return nil, err
		}
		archive, _ := a.BoolOpt("archive")
		path := d.appPath("projects", pid, "issues", wid, "archive") + "/"
		if archive {
			if _, err := d.App.Post(ctx.GoCtx, path, map[string]any{}); err != nil {
				return nil, err
			}
		} else if _, err := d.App.Delete(ctx.GoCtx, path); err != nil {
			return nil, err
		}
		return map[string]any{"archived": archive, "work_item_id": wid}, nil
	})
}
