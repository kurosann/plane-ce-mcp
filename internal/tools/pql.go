package tools

import (
	"github.com/kurosann/plane-ce-mcp/internal/mcp"
)

// pqlReferenceText documents the CE reality: requested PQL is rejected outright,
// so the reference explains the server-side error and the two working
// alternatives (client-side filter arguments, or the search endpoint).
const pqlReferenceText = `Plane CE does not support PQL.

Evidence from a CE instance: sending ?pql=... to the work item list returns
HTTP 400 with "PQL and structured filters are not supported on this Plane
edition", and other filter query parameters (state, priority, assignees,
labels, cycle, module, parent, type, created_by, ...) are accepted but ignored —
the response is the unfiltered page.

What does work on CE:
1. list_work_items with client-side filters — state_id, priority, assignee_id,
   label_id, name_contains. They are applied locally over the scanned pages
   (max_pages, default 10 x 100 items) and the response reports "scanned" plus
   "has_more" so a truncated scan is visible.
2. search_work_items — client-side substring match on the title and sequence id
   within one project. The work-items/search endpoint exists but always returns
   an empty list on CE.
3. Server-side narrowing that CE does honour: per_page, cursor, order_by,
   external_id, external_source.

Example equivalents
  PQL: priority = "urgent"
    -> list_work_items(priority="urgent")
  PQL: state_id = "<uuid>"
    -> list_work_items(state_id="<uuid>")
  PQL: labels__id = "<uuid>"
    -> list_work_items(label_id="<uuid>")
  PQL: assignees__id = "<uuid>"
    -> list_work_items(assignee_id="<uuid>")
  PQL: name ~ "login"
    -> search_work_items(query="login")

On Plane Cloud the same tools accept a real pql argument; this server targets
Community Edition, so the argument is intentionally absent.`

func registerPQL(r *Registry) {
	r.tool(ToolOpts{
		Name:  "get_pql_reference",
		Title: "PQL / filtering reference",
		Description: "Explain how filtering works on Plane Community Edition: PQL is rejected by the API, and " +
			"which client-side filter arguments replace it. Read this before building filtered queries.",
		ReadOnly: true,
		Schema:   mcp.Obj(map[string]any{}),
	}, func(ctx mcp.Context, d Deps, a mcp.Args) (any, error) {
		return map[string]any{
			"pql_supported":      false,
			"edition":            "community",
			"reference":          pqlReferenceText,
			"client_filters":     []string{"state_id", "priority", "assignee_id", "label_id", "name_contains"},
			"server_side_params": []string{"per_page", "cursor", "order_by", "external_id", "external_source"},
		}, nil
	})
}
