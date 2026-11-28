package tools

import (
	"fmt"

	"github.com/kurosann/plane-mcp-go/internal/mcp"
)

// workItemScoped builds the project_id + work_item_id schema fragment.
func workItemScoped(extra map[string]any) map[string]any {
	return mcp.Merge(map[string]any{
		"project_id":   mcp.S("Project UUID (defaults to PLANE_PROJECT_ID)."),
		"work_item_id": mcp.S("Work item UUID."),
	}, extra)
}

// workItemChildPath returns projects/{pid}/issues/{wid}/{child}.
func (d Deps) childPath(pid, wid string, child ...string) string {
	return projectPath(pid, append([]string{"issues", seg(wid)}, child...)...)
}

func registerComments(r *Registry) {
	r.tool(ToolOpts{
		Name:        "list_work_item_comments",
		Title:       "List comments",
		Description: "List the comments of a work item.",
		ReadOnly:    true,
		Schema: mcp.Obj(mcp.Merge(workItemScoped(nil), map[string]any{
			"per_page": mcp.I("Page size."),
			"cursor":   mcp.S("Pagination cursor."),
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
		p, err := d.Client.List(ctx.GoCtx, d.childPath(pid, wid, "comments")+"/", pageQuery(a))
		if err != nil {
			return nil, err
		}
		return listResult(p), nil
	})

	r.tool(ToolOpts{
		Name:        "retrieve_work_item_comment",
		Title:       "Get comment",
		Description: "Retrieve one comment of a work item.",
		ReadOnly:    true,
		Schema: mcp.Obj(workItemScoped(map[string]any{
			"comment_id": mcp.S("Comment UUID."),
		}), "work_item_id", "comment_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		wid, err := id(a, "work_item_id")
		if err != nil {
			return nil, err
		}
		cid, err := id(a, "comment_id")
		if err != nil {
			return nil, err
		}
		return d.Client.Get(ctx.GoCtx, d.childPath(pid, wid, "comments", seg(cid))+"/", nil)
	})

	r.tool(ToolOpts{
		Name:  "create_work_item_comment",
		Title: "Create comment",
		Description: "Add a comment to a work item. CE stores comment_html only, so comment_text is converted " +
			"to simple HTML paragraphs.",
		Schema: mcp.Obj(workItemScoped(map[string]any{
			"comment_html": mcp.S("Comment body as HTML (Plane's native format)."),
			"comment_text": mcp.S("Comment body as plain text; converted to HTML when comment_html is absent."),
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
		html, ok := pickDescription(a, "comment_html", "comment_text")
		if !ok {
			return nil, fmt.Errorf("supply comment_html or comment_text")
		}
		return d.Client.Post(ctx.GoCtx, d.childPath(pid, wid, "comments")+"/", nil,
			map[string]any{"comment_html": html})
	})

	r.tool(ToolOpts{
		Name:        "update_work_item_comment",
		Title:       "Update comment",
		Description: "Update a comment body.",
		Idempotent:  true,
		Schema: mcp.Obj(workItemScoped(map[string]any{
			"comment_id":   mcp.S("Comment UUID."),
			"comment_html": mcp.S("New body as HTML."),
			"comment_text": mcp.S("New body as plain text; converted to HTML when comment_html is absent."),
		}), "work_item_id", "comment_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		wid, err := id(a, "work_item_id")
		if err != nil {
			return nil, err
		}
		cid, err := id(a, "comment_id")
		if err != nil {
			return nil, err
		}
		html, ok := pickDescription(a, "comment_html", "comment_text")
		if !ok {
			return nil, fmt.Errorf("supply comment_html or comment_text")
		}
		return d.Client.Patch(ctx.GoCtx, d.childPath(pid, wid, "comments", seg(cid))+"/", nil,
			map[string]any{"comment_html": html})
	})

	r.tool(ToolOpts{
		Name:        "delete_work_item_comment",
		Title:       "Delete comment",
		Description: "Delete a comment from a work item.",
		Destructive: true,
		Schema: mcp.Obj(workItemScoped(map[string]any{
			"comment_id": mcp.S("Comment UUID."),
		}), "work_item_id", "comment_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		wid, err := id(a, "work_item_id")
		if err != nil {
			return nil, err
		}
		cid, err := id(a, "comment_id")
		if err != nil {
			return nil, err
		}
		if _, err := d.Client.Delete(ctx.GoCtx, d.childPath(pid, wid, "comments", seg(cid))+"/", nil); err != nil {
			return nil, err
		}
		return map[string]any{"deleted": true, "comment_id": cid}, nil
	})
}

func registerLinks(r *Registry) {
	linkProps := map[string]any{
		"title": mcp.S("Link title."),
		"url":   mcp.S("Link target URL."),
	}

	r.tool(ToolOpts{
		Name:        "list_work_item_links",
		Title:       "List links",
		Description: "List the links attached to a work item.",
		ReadOnly:    true,
		Schema: mcp.Obj(mcp.Merge(workItemScoped(nil), map[string]any{
			"per_page": mcp.I("Page size."),
			"cursor":   mcp.S("Pagination cursor."),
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
		p, err := d.Client.List(ctx.GoCtx, d.childPath(pid, wid, "links")+"/", pageQuery(a))
		if err != nil {
			return nil, err
		}
		return listResult(p), nil
	})

	r.tool(ToolOpts{
		Name:        "retrieve_work_item_link",
		Title:       "Get link",
		Description: "Retrieve one link of a work item.",
		ReadOnly:    true,
		Schema: mcp.Obj(workItemScoped(map[string]any{
			"link_id": mcp.S("Link UUID."),
		}), "work_item_id", "link_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		wid, err := id(a, "work_item_id")
		if err != nil {
			return nil, err
		}
		lid, err := id(a, "link_id")
		if err != nil {
			return nil, err
		}
		return d.Client.Get(ctx.GoCtx, d.childPath(pid, wid, "links", seg(lid))+"/", nil)
	})

	r.tool(ToolOpts{
		Name:        "create_work_item_link",
		Title:       "Create link",
		Description: "Attach a link to a work item.",
		Schema:      mcp.Obj(mcp.Merge(workItemScoped(linkProps), nil), "work_item_id", "url"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		wid, err := id(a, "work_item_id")
		if err != nil {
			return nil, err
		}
		body := map[string]any{}
		put(body, a, "title", "title")
		put(body, a, "url", "url")
		if _, ok := body["url"]; !ok {
			return nil, fmt.Errorf("url is required")
		}
		return d.Client.Post(ctx.GoCtx, d.childPath(pid, wid, "links")+"/", nil, body)
	})

	r.tool(ToolOpts{
		Name:        "update_work_item_link",
		Title:       "Update link",
		Description: "Update a link's title or URL.",
		Idempotent:  true,
		Schema: mcp.Obj(workItemScoped(map[string]any{
			"link_id": mcp.S("Link UUID."),
			"title":   linkProps["title"],
			"url":     linkProps["url"],
		}), "work_item_id", "link_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		wid, err := id(a, "work_item_id")
		if err != nil {
			return nil, err
		}
		lid, err := id(a, "link_id")
		if err != nil {
			return nil, err
		}
		body := map[string]any{}
		put(body, a, "title", "title")
		put(body, a, "url", "url")
		return d.Client.Patch(ctx.GoCtx, d.childPath(pid, wid, "links", seg(lid))+"/", nil, body)
	})

	r.tool(ToolOpts{
		Name:        "delete_work_item_link",
		Title:       "Delete link",
		Description: "Remove a link from a work item.",
		Destructive: true,
		Schema: mcp.Obj(workItemScoped(map[string]any{
			"link_id": mcp.S("Link UUID."),
		}), "work_item_id", "link_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		wid, err := id(a, "work_item_id")
		if err != nil {
			return nil, err
		}
		lid, err := id(a, "link_id")
		if err != nil {
			return nil, err
		}
		if _, err := d.Client.Delete(ctx.GoCtx, d.childPath(pid, wid, "links", seg(lid))+"/", nil); err != nil {
			return nil, err
		}
		return map[string]any{"deleted": true, "link_id": lid}, nil
	})
}

func registerActivities(r *Registry) {
	r.tool(ToolOpts{
		Name:        "list_work_item_activities",
		Title:       "List activities",
		Description: "List the activity stream of a work item (creation, state changes, comments, ...).",
		ReadOnly:    true,
		Schema: mcp.Obj(mcp.Merge(workItemScoped(nil), map[string]any{
			"per_page": mcp.I("Page size."),
			"cursor":   mcp.S("Pagination cursor."),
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
		p, err := d.Client.List(ctx.GoCtx, d.childPath(pid, wid, "activities")+"/", pageQuery(a))
		if err != nil {
			return nil, err
		}
		return listResult(p), nil
	})

	r.tool(ToolOpts{
		Name:        "retrieve_work_item_activity",
		Title:       "Get activity",
		Description: "Retrieve one activity entry of a work item.",
		ReadOnly:    true,
		Schema: mcp.Obj(workItemScoped(map[string]any{
			"activity_id": mcp.S("Activity UUID."),
		}), "work_item_id", "activity_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		wid, err := id(a, "work_item_id")
		if err != nil {
			return nil, err
		}
		aid, err := id(a, "activity_id")
		if err != nil {
			return nil, err
		}
		return d.Client.Get(ctx.GoCtx, d.childPath(pid, wid, "activities", seg(aid))+"/", nil)
	})
}

func registerRelations(r *Registry) {
	r.tool(ToolOpts{
		Name:  "list_work_item_relations",
		Title: "List relations",
		Description: "List the relations of a work item, grouped by relation type (blocking, blocked_by, duplicate, " +
			"relates_to, start_after, start_before, finish_after, finish_before).",
		ReadOnly: true,
		Schema:   mcp.Obj(workItemScoped(nil), "work_item_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		wid, err := id(a, "work_item_id")
		if err != nil {
			return nil, err
		}
		return d.Client.Get(ctx.GoCtx, projectPath(pid, "work-items", seg(wid), "relations")+"/", nil)
	})

	r.tool(ToolOpts{
		Name:  "create_work_item_relation",
		Title: "Create relation",
		Description: "Relate work items to the given work item. Plane CE exposes no endpoint to delete a relation, " +
			"so only create is offered.",
		Schema: mcp.Obj(map[string]any{
			"project_id":    mcp.S("Project UUID."),
			"work_item_id":  mcp.S("Work item UUID that gains the relation."),
			"relation_type": mcp.SEnum("Relation type.", "blocking", "blocked_by", "duplicate", "relates_to", "start_after", "start_before", "finish_after", "finish_before"),
			"issues":        mcp.A("UUIDs of the work items to relate."),
		}, "work_item_id", "relation_type", "issues"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		wid, err := id(a, "work_item_id")
		if err != nil {
			return nil, err
		}
		relType, err := a.String("relation_type")
		if err != nil {
			return nil, err
		}
		targets, ok := a.StringSlice("issues")
		if !ok || len(targets) == 0 {
			return nil, fmt.Errorf("issues must list at least one work item UUID")
		}
		body := map[string]any{"relation_type": relType, "issues": targets}
		return d.Client.Post(ctx.GoCtx, projectPath(pid, "work-items", seg(wid), "relations")+"/", nil, body)
	})
}
