package tools

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/kurosann/plane-ce-mcp/internal/mcp"
	"github.com/kurosann/plane-ce-mcp/internal/plane"
)

// Pages on Plane Community Edition
//
// CE exposes pages only on the internal app API, in project scope:
//   GET    /api/workspaces/{ws}/projects/{pid}/pages/
//   POST   /api/workspaces/{ws}/projects/{pid}/pages/
//   GET    PATCH DELETE .../pages/{page_id}/
//   GET    PATCH .../pages/{page_id}/description/   (GET returns an empty body on CE)
//   POST   DELETE .../pages/{page_id}/archive/
//   POST   .../pages/{page_id}/duplicate/
//   POST   .../pages/{page_id}/lock/
//
// Two CE behaviours shape these tools:
//   - A Personal Access Token is rejected with 401; a browser session is needed.
//   - The page list and detail querysets filter parent__isnull=True, so a page
//     that gets a parent disappears from both. move_page therefore refuses to
//     nest without an explicit confirmation flag and warns about the fallout.

// pageBase is the app-API path of the project's page collection.
func (d Deps) pageBase(pid string) string {
	return d.appPath("projects", pid, "pages")
}

// requireSession returns a friendly error when session credentials are absent,
// and refuses a per-request workspace override it cannot honour: the browser
// session belongs to one workspace and cannot be swapped by a request header.
func (d Deps) requireSession(ctx mcp.Context) error {
	if d.App == nil || !d.App.Available() {
		return plane.ErrSessionNotConfigured
	}
	if ctx.APIKey != "" {
		return fmt.Errorf("this tool uses the server's browser session and cannot act as the account of a " +
			"per-request X-API-Key: the session identity is fixed at startup. Call it without X-API-Key, or run a " +
			"separate plane-mcp process configured with that account's PLANE_SESSION_EMAIL/PLANE_SESSION_PASSWORD")
	}
	if ctx.WorkspaceSlug != "" && d.SessionWorkspace != "" && ctx.WorkspaceSlug != d.SessionWorkspace {
		return fmt.Errorf("this tool uses the server's browser session, which belongs to workspace %q; "+
			"a per-request X-Workspace-Slug=%q cannot be honoured for session-backed tools — "+
			"start a second server process with PLANE_WORKSPACE_SLUG=%s to serve that workspace",
			d.SessionWorkspace, ctx.WorkspaceSlug, ctx.WorkspaceSlug)
	}
	return nil
}

// pageWebURL builds the browser URL so a model can cite a page directly.
func (d Deps) pageWebURL(pid, pageID string) string {
	origin := strings.TrimRight(d.Client.Origin, "/")
	ws := d.Workspace
	if ws == "" {
		ws = d.Client.Workspace
	}
	return fmt.Sprintf("%s/%s/projects/%s/pages/%s/", origin, ws, pid, pageID)
}

// pageResult decorates a page object with the browser URL and CE caveats.
func (d Deps) pageResult(pid string, page map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range page {
		out[k] = v
	}
	if idv := asText(page["id"]); idv != "" {
		out["web_url"] = d.pageWebURL(pid, idv)
	}
	if parent := page["parent"]; parent != nil && asText(parent) != "" {
		out["ce_warning"] = "This page has a parent, so Plane CE hides it from page lists and from get_page; " +
			"use move_page with parent_id=null to return it to the project root."
	}
	return out
}

func registerPages(r *Registry) {
	pageProps := func() map[string]any {
		return map[string]any{
			"name":             mcp.S("Page title."),
			"description_html": mcp.S("Page content as HTML."),
			"description":      mcp.S("Page content as plain text; converted to HTML when description_html is absent."),
			"access":           mcp.I("0 = public to the project, 1 = private to the page owner."),
			"color":            mcp.S("Accent color, e.g. #F97316."),
			"is_locked":        mcp.B("Lock the page so it cannot be edited in the UI."),
			"logo_props":       mcp.O("Emoji/icon configuration."),
		}
	}

	r.tool(ToolOpts{
		Name:  "list_pages",
		Title: "List pages",
		Description: "List the pages of a project (Plane CE serves pages only per project, never per workspace). " +
			"Archived pages are excluded unless include_archived=true. CE also hides sub-pages created by move_page.",
		ReadOnly: true,
		Schema: mcp.Obj(map[string]any{
			"project_id":       mcp.S("Project UUID (defaults to PLANE_PROJECT_ID)."),
			"include_archived": mcp.B("Include archived pages."),
			"name_contains":    mcp.S("Case-insensitive substring filter on the title."),
		}),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		if err := d.requireSession(ctx); err != nil {
			return nil, err
		}
		list, truncated, err := d.allProjectPages(ctx, pid)
		if err != nil {
			return nil, err
		}
		includeArchived, _ := a.BoolOpt("include_archived")
		nameFilter := str(a, "name_contains", "")
		out := make([]any, 0, len(list))
		archived := 0
		for _, entry := range list {
			m, ok := entry.(map[string]any)
			if !ok {
				continue
			}
			if !includeArchived && m["archived_at"] != nil {
				archived++
				continue
			}
			if nameFilter != "" && !containsFold(asText(m["name"]), nameFilter) {
				continue
			}
			out = append(out, d.pageResult(pid, m))
		}
		result := map[string]any{
			"results": out,
			"count":   len(out),
			"note":    "Plane CE lists only root-level pages of this project; sub-pages and workspace pages are not exposed by the API.",
		}
		if truncated {
			result["has_more"] = true
			result["note"] = "Page listing stopped at the scan limit while the API still reported more pages."
		}
		if archived > 0 {
			result["archived_hidden"] = archived
		}
		return result, nil
	})

	r.tool(ToolOpts{
		Name:  "get_page",
		Title: "Get page",
		Description: "Retrieve one page including its description_html content. CE returns 404 for pages that have " +
			"a parent; move_page can bring such a page back to the project root.",
		ReadOnly: true,
		Schema: mcp.Obj(map[string]any{
			"page_id":    mcp.S("Page UUID."),
			"project_id": mcp.S("Project UUID (defaults to PLANE_PROJECT_ID)."),
		}, "page_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		pageID, err := id(a, "page_id")
		if err != nil {
			return nil, err
		}
		if err := d.requireSession(ctx); err != nil {
			return nil, err
		}
		raw, err := d.App.Get(ctx.GoCtx, d.pageBase(pid)+"/"+seg(pageID)+"/", nil)
		if err != nil {
			if plane.IsNotFound(err) {
				return nil, fmt.Errorf("page %s was not found in project %s: Plane CE returns 404 for pages that "+
					"have a parent, and for pages in another project", pageID, pid)
			}
			return nil, err
		}
		m, err := decodeMap(raw)
		if err != nil {
			return nil, err
		}
		return d.pageResult(pid, m), nil
	})

	r.tool(ToolOpts{
		Name:  "create_page",
		Title: "Create page",
		Description: "Create a page in a project and optionally write its content. Sub-pages cannot be created " +
			"directly on CE (use move_page afterwards, which hides them from lists).",
		Schema: mcp.Obj(mcp.Merge(pageProps(), map[string]any{
			"project_id": mcp.S("Project UUID (defaults to PLANE_PROJECT_ID)."),
		}), "name"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		if err := d.requireSession(ctx); err != nil {
			return nil, err
		}
		name, err := a.String("name")
		if err != nil {
			return nil, err
		}
		body := map[string]any{"name": name}
		if html, ok := pickDescription(a, "description_html", "description"); ok {
			body["description_html"] = html
		}
		putInt(body, a, "access", "access")
		put(body, a, "color", "color")
		putBool(body, a, "is_locked", "is_locked")
		putObject(body, a, "logo_props", "logo_props")

		raw, err := d.App.Post(ctx.GoCtx, d.pageBase(pid)+"/", body)
		if err != nil {
			return nil, err
		}
		m, err := decodeMap(raw)
		if err != nil {
			return nil, err
		}
		return d.pageResult(pid, m), nil
	})

	r.tool(ToolOpts{
		Name:        "update_page",
		Title:       "Update page",
		Description: "Update a page's title, content or metadata. Only the supplied fields change.",
		Idempotent:  true,
		Schema: mcp.Obj(mcp.Merge(pageProps(), map[string]any{
			"project_id": mcp.S("Project UUID (defaults to PLANE_PROJECT_ID)."),
			"page_id":    mcp.S("Page UUID."),
		}), "page_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		pageID, err := id(a, "page_id")
		if err != nil {
			return nil, err
		}
		if err := d.requireSession(ctx); err != nil {
			return nil, err
		}
		body := map[string]any{}
		put(body, a, "name", "name")
		if html, ok := pickDescription(a, "description_html", "description"); ok {
			body["description_html"] = html
		}
		putInt(body, a, "access", "access")
		put(body, a, "color", "color")
		putBool(body, a, "is_locked", "is_locked")
		putObject(body, a, "logo_props", "logo_props")
		if len(body) == 0 {
			return nil, fmt.Errorf("supply at least one field to update")
		}
		raw, err := d.App.Patch(ctx.GoCtx, d.pageBase(pid)+"/"+seg(pageID)+"/", body)
		if err != nil {
			return nil, err
		}
		m, err := decodeMap(raw)
		if err != nil {
			return nil, err
		}
		return d.pageResult(pid, m), nil
	})

	r.tool(ToolOpts{
		Name:  "delete_page",
		Title: "Delete page",
		Description: "Delete a page permanently. CE requires a page to be archived first, so this archives it and " +
			"then deletes it automatically.",
		Destructive: true,
		Schema: mcp.Obj(map[string]any{
			"page_id":    mcp.S("Page UUID."),
			"project_id": mcp.S("Project UUID (defaults to PLANE_PROJECT_ID)."),
		}, "page_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		pageID, err := id(a, "page_id")
		if err != nil {
			return nil, err
		}
		if err := d.requireSession(ctx); err != nil {
			return nil, err
		}
		path := d.pageBase(pid) + "/" + seg(pageID) + "/"
		archived := false
		if _, err := d.App.Delete(ctx.GoCtx, path); err != nil {
			if !strings.Contains(strings.ToLower(err.Error()), "archiv") {
				return nil, err
			}
			if _, aerr := d.App.Post(ctx.GoCtx, path+"archive/", map[string]any{}); aerr != nil {
				return nil, fmt.Errorf("archive before delete failed: %w", aerr)
			}
			archived = true
			if _, err := d.App.Delete(ctx.GoCtx, path); err != nil {
				return nil, err
			}
		}
		return map[string]any{
			"deleted":       true,
			"page_id":       pageID,
			"auto_archived": archived,
		}, nil
	})

	r.tool(ToolOpts{
		Name:  "move_page",
		Title: "Move page",
		Description: "Move a page in the page tree by setting its parent, or return it to the project root with " +
			"parent_id=null. CE has no move endpoint, so this is a PATCH of parent. WARNING: Plane CE filters page " +
			"lists and page details by parent IS NULL, so a page with a parent becomes invisible to list_pages/get_page " +
			"(moving it back to the root restores it). Cross-project moves are not supported by the CE API.",
		Schema: mcp.Obj(map[string]any{
			"page_id":           mcp.S("Page UUID to move."),
			"parent_id":         mcp.S(`New parent page UUID, or "null"/empty to move to the project root.`),
			"project_id":        mcp.S("Project UUID (defaults to PLANE_PROJECT_ID)."),
			"target_project_id": mcp.S("Only accepted when equal to project_id; cross-project moves are unavailable on CE."),
			"confirm_nesting":   mcp.B("Must be true when parent_id is set, because the page then disappears from CE lists."),
		}, "page_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		pageID, err := id(a, "page_id")
		if err != nil {
			return nil, err
		}
		if err := d.requireSession(ctx); err != nil {
			return nil, err
		}
		if target := str(a, "target_project_id", ""); target != "" && target != pid {
			return nil, fmt.Errorf("moving a page to another project is not supported by Plane CE; " +
				"pass target_project_id equal to project_id or omit it")
		}

		parent := strings.TrimSpace(str(a, "parent_id", ""))
		var parentValue any
		if parent == "" || strings.EqualFold(parent, "null") || strings.EqualFold(parent, "root") {
			parentValue = nil
		} else {
			if parent == pageID {
				return nil, fmt.Errorf("a page cannot be its own parent")
			}
			confirm, _ := a.BoolOpt("confirm_nesting")
			if !confirm {
				return nil, fmt.Errorf("refusing to nest page %s under %s without confirm_nesting=true: "+
					"Plane CE hides pages that have a parent from list_pages and get_page", pageID, parent)
			}
			parentValue = parent
		}

		// A JSON null must survive, so build the body directly instead of using
		// cleanBody's nil-stripping defaults.
		body := map[string]any{}
		if parentValue == nil {
			body["parent"] = nil
		} else {
			body["parent"] = parentValue
		}
		raw, err := d.App.PatchRaw(ctx.GoCtx, d.pageBase(pid)+"/"+seg(pageID)+"/", body)
		if err != nil {
			return nil, err
		}
		m, err := decodeMap(raw)
		if err != nil {
			return nil, err
		}
		out := d.pageResult(pid, m)
		if parentValue == nil {
			out["moved_to"] = "project root"
		} else {
			out["moved_to"] = parent
			out["ce_warning"] = "The page is now a sub-page. Plane CE will not return it from list_pages or get_page " +
				"until it is moved back to the root (move_page with parent_id=null)."
		}
		return out, nil
	})

	r.tool(ToolOpts{
		Name:  "append_page_content",
		Title: "Append page content",
		Description: "Append content to the end of a page without replacing what is already there. Content can be " +
			"html, markdown or plain text; the write is verified by reading the stored HTML back.",
		Schema: mcp.Obj(map[string]any{
			"page_id":    mcp.S("Page UUID."),
			"content":    mcp.S("Content to append."),
			"format":     mcp.SEnum("How to interpret content.", "text", "markdown", "html"),
			"separator":  mcp.S("HTML inserted before the new content (default a horizontal rule)."),
			"project_id": mcp.S("Project UUID (defaults to PLANE_PROJECT_ID)."),
		}, "page_id", "content"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		pageID, err := id(a, "page_id")
		if err != nil {
			return nil, err
		}
		if err := d.requireSession(ctx); err != nil {
			return nil, err
		}
		content, err := a.String("content")
		if err != nil {
			return nil, err
		}
		format := str(a, "format", "text")
		fragment := contentToHTML(content, format)
		separator := str(a, "separator", "<hr/>")

		pagePath := d.pageBase(pid) + "/" + seg(pageID) + "/"
		descPath := pagePath + "description/"

		// The description endpoint accepts writes but returns an empty body on CE,
		// so the current content can only be read from the page detail.
		current := ""
		raw, err := d.App.Get(ctx.GoCtx, pagePath, nil)
		if err != nil {
			if plane.IsNotFound(err) {
				return nil, fmt.Errorf("page %s was not found in project %s: Plane CE returns 404 for pages that "+
					"have a parent, and for pages in another project", pageID, pid)
			}
			return nil, err
		}
		m, derr := decodeMap(raw)
		if derr != nil {
			// Writing now would replace the existing content with just the new
			// fragment, so an unreadable detail response must stop the append.
			return nil, fmt.Errorf("cannot read page %s before appending: %w", pageID, derr)
		}
		current = asText(m["description_html"])

		next := current
		if strings.TrimSpace(next) == "" || next == "<p></p>" {
			next = fragment
		} else {
			next = next + separator + fragment
		}

		if _, err := d.App.PatchRaw(ctx.GoCtx, descPath, map[string]any{"description_html": next}); err != nil {
			return nil, err
		}

		// Verify by reading the page detail back, because the app API silently
		// ignores unknown fields instead of failing.
		verified := false
		if raw, err := d.App.Get(ctx.GoCtx, pagePath, nil); err == nil {
			if m, derr := decodeMap(raw); derr == nil {
				stored := asText(m["description_html"])
				// Plane rewrites rich text on save ("<hr/>" becomes "<hr>",
				// whitespace between blocks collapses), so an exact string
				// comparison would report a successful append as unverified.
				// Compare normalized forms instead, and require the stored body
				// to still begin with what was there before this call and to end
				// with the new fragment. Growth alone is not proof: somebody else
				// may have appended unrelated content while this write was
				// dropped, and per-character prefix checks break on rewrites.
				normStored, normCurrent := normalizeHTML(stored), normalizeHTML(current)
				normFragment := normalizeHTML(fragment)
				verified = normStored == normalizeHTML(next) ||
					(normFragment != "" &&
						normStored != normCurrent &&
						strings.HasSuffix(normStored, normFragment) &&
						strings.HasPrefix(normStored, normCurrent))
				next = stored
			}
		}
		return map[string]any{
			"page_id":          pageID,
			"appended":         len(fragment),
			"appended_html":    fragment,
			"verified":         verified,
			"description_html": next,
			"web_url":          d.pageWebURL(pid, pageID),
		}, nil
	})

	r.tool(ToolOpts{
		Name:        "manage_page_archive",
		Title:       "Archive or restore a page",
		Description: "Archive a page (archive=true) or restore it (archive=false).",
		Destructive: true,
		Schema: mcp.Obj(map[string]any{
			"page_id":    mcp.S("Page UUID."),
			"archive":    mcp.B("true to archive, false to restore."),
			"project_id": mcp.S("Project UUID (defaults to PLANE_PROJECT_ID)."),
		}, "page_id", "archive"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		pageID, err := id(a, "page_id")
		if err != nil {
			return nil, err
		}
		if err := d.requireSession(ctx); err != nil {
			return nil, err
		}
		path := d.pageBase(pid) + "/" + seg(pageID) + "/archive/"
		archive, _ := a.BoolOpt("archive")
		if archive {
			if _, err := d.App.Post(ctx.GoCtx, path, map[string]any{}); err != nil {
				return nil, err
			}
		} else if _, err := d.App.Delete(ctx.GoCtx, path); err != nil {
			return nil, err
		}
		return map[string]any{"page_id": pageID, "archived": archive}, nil
	})

	r.tool(ToolOpts{
		Name:        "duplicate_page",
		Title:       "Duplicate page",
		Description: "Duplicate a page inside its project.",
		Schema: mcp.Obj(map[string]any{
			"page_id":    mcp.S("Page UUID."),
			"project_id": mcp.S("Project UUID (defaults to PLANE_PROJECT_ID)."),
		}, "page_id"),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		pageID, err := id(a, "page_id")
		if err != nil {
			return nil, err
		}
		if err := d.requireSession(ctx); err != nil {
			return nil, err
		}
		raw, err := d.App.Post(ctx.GoCtx, d.pageBase(pid)+"/"+seg(pageID)+"/duplicate/", map[string]any{})
		if err != nil {
			return nil, err
		}
		m, err := decodeMap(raw)
		if err != nil {
			return nil, err
		}
		return d.pageResult(pid, m), nil
	})

	r.tool(ToolOpts{
		Name:  "get_project_pages_summary",
		Title: "Pages summary",
		Description: "Return the page tree summary of a project as the web UI sees it. Useful after move_page, " +
			"because sub-pages stay listed here even though list_pages cannot return them.",
		ReadOnly: true,
		Schema: mcp.Obj(map[string]any{
			"project_id": mcp.S("Project UUID (defaults to PLANE_PROJECT_ID)."),
		}),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		pid, err := d.project(a)
		if err != nil {
			return nil, err
		}
		if err := d.requireSession(ctx); err != nil {
			return nil, err
		}
		return d.App.Get(ctx.GoCtx, d.appPath("projects", pid, "pages-summary")+"/", nil)
	})
}

// pageScanLimit bounds how many page-listing requests one list_pages call makes.
const pageScanLimit = 20

// allProjectPages reads the project's page collection, following a paginated
// envelope when the API uses one. An unreadable response is an error, never an
// empty list: "no pages" and "the API answered something unusable" must not look
// the same to the caller.
func (d Deps) allProjectPages(ctx mcp.Context, pid string) ([]any, bool, error) {
	base := d.pageBase(pid) + "/"
	all := []any{}
	cursor := ""
	for page := 0; page < pageScanLimit; page++ {
		var q url.Values
		if cursor != "" {
			q = url.Values{"cursor": {cursor}}
		}
		raw, err := d.App.Get(ctx.GoCtx, base, q)
		if err != nil {
			return nil, false, err
		}
		items, next, more, err := decodePageCollection(raw)
		if err != nil {
			return nil, false, fmt.Errorf("read pages of project %s: %w", pid, err)
		}
		all = append(all, items...)
		if !more || next == "" {
			return all, false, nil
		}
		cursor = next
	}
	return all, true, nil
}

// decodePageCollection normalizes a bare array or a paginated envelope.
func decodePageCollection(raw any) (items []any, next string, more bool, err error) {
	switch t := raw.(type) {
	case []any:
		return t, "", false, nil
	case map[string]any:
		results, ok := t["results"].([]any)
		if !ok {
			return nil, "", false, fmt.Errorf("response has no results array (keys: %s)", summarizeKeys(t))
		}
		next = asText(t["next_cursor"])
		if v, ok := t["next_page_results"].(bool); ok {
			more = v
		} else {
			more = next != ""
		}
		return results, next, more, nil
	case nil:
		return nil, "", false, fmt.Errorf("the API returned an empty body instead of a page collection")
	default:
		return nil, "", false, fmt.Errorf("unexpected %T page collection", raw)
	}
}
