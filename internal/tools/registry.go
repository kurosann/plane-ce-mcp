// Package tools implements the Plane tool surface exposed over MCP.
package tools

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/kurosann/plane-mcp-go/internal/mcp"
	"github.com/kurosann/plane-mcp-go/internal/plane"
)

// Deps is the runtime dependency bundle handed to every tool call.
type Deps struct {
	Client         *plane.Client
	App            *plane.AppClient
	DefaultProject string
	// Workspace is the workspace used for request paths; it can be replaced per
	// request by the X-Workspace-Slug header.
	Workspace string
	// SessionWorkspace is the workspace the browser session was configured for.
	// A session cannot be swapped per request, so session-backed tools refuse a
	// workspace override instead of silently touching the wrong workspace.
	SessionWorkspace string
}

// ToolOpts is the declarative part of a tool.
type ToolOpts struct {
	Name        string
	Title       string
	Description string
	Schema      map[string]any
	ReadOnly    bool
	Destructive bool
	Idempotent  bool
}

// Handler is a tool implementation with injected dependencies.
type Handler func(ctx mcp.Context, d Deps, a mcp.Args) (any, error)

// Registry registers tools on an MCP server while applying cross-cutting
// concerns: per-request credentials and read-only enforcement.
type Registry struct {
	server *mcp.Server
	deps   Deps
}

// NewRegistry builds a registry bound to a server and its dependencies.
func NewRegistry(server *mcp.Server, deps Deps) *Registry {
	return &Registry{server: server, deps: deps}
}

func (r *Registry) tool(opts ToolOpts, h Handler) {
	if opts.Schema == nil {
		opts.Schema = mcp.Obj(map[string]any{})
	}
	r.server.Add(&mcp.Tool{
		Name:        opts.Name,
		Title:       opts.Title,
		Description: opts.Description,
		InputSchema: opts.Schema,
		ReadOnly:    opts.ReadOnly,
		Destructive: opts.Destructive,
		Idempotent:  opts.Idempotent,
		Handler: func(ctx mcp.Context, a mcp.Args) (any, error) {
			deps := r.deps
			if ctx.APIKey != "" || ctx.WorkspaceSlug != "" {
				// One process can serve several Plane accounts over HTTP.
				cp := *deps.Client
				deps.Client = cp.WithCredentials(ctx.APIKey, ctx.WorkspaceSlug)
			}
			if ctx.WorkspaceSlug != "" {
				// Request paths follow the caller's workspace. The session is
				// process-wide, so requireSession rejects a mismatch.
				deps.Workspace = ctx.WorkspaceSlug
			}
			if deps.Client == nil {
				return nil, errors.New("Plane client is not configured")
			}
			return h(ctx, deps, a)
		},
	})
}

// ---------------------------------------------------------------------------
// Path and argument helpers
// ---------------------------------------------------------------------------

func seg(v string) string { return url.PathEscape(strings.TrimSpace(v)) }

func projectPath(projectID string, rest ...string) string {
	p := "projects/" + seg(projectID) + "/"
	if len(rest) > 0 {
		p += strings.Join(rest, "/")
	}
	return p
}

// project resolves project_id, falling back to PLANE_PROJECT_ID.
func (d Deps) project(a mcp.Args) (string, error) {
	if id, ok := a.StringOpt("project_id"); ok {
		if err := plane.ValidateSlug("project_id", id); err != nil {
			return "", err
		}
		return id, nil
	}
	if d.DefaultProject != "" {
		return d.DefaultProject, nil
	}
	return "", errors.New("project_id is required (or set PLANE_PROJECT_ID as a default)")
}

// id returns a required identifier argument, rejecting values that could escape
// the intended URL path (dot-segments, slashes, query or fragment characters).
func id(a mcp.Args, key string) (string, error) {
	v, ok := a.StringOpt(key)
	if !ok {
		return "", fmt.Errorf("missing required argument %q", key)
	}
	if err := plane.ValidateSlug(key, v); err != nil {
		return "", err
	}
	return v, nil
}

// put copies an optional argument into a request body under a different name.
func put(body map[string]any, a mcp.Args, from, to string) {
	if v, ok := a.StringOpt(from); ok {
		body[to] = v
	}
}

func putRaw(body map[string]any, a mcp.Args, from, to string) {
	if v, ok := a.RawValue(from); ok && v != nil {
		body[to] = v
	}
}

func putInt(body map[string]any, a mcp.Args, from, to string) {
	if v, ok := a.IntOpt(from); ok {
		body[to] = v
	}
}

func putFloat(body map[string]any, a mcp.Args, from, to string) {
	if v, ok := a.FloatOpt(from); ok {
		body[to] = v
	}
}

func putBool(body map[string]any, a mcp.Args, from, to string) {
	if v, ok := a.BoolOpt(from); ok {
		body[to] = v
	}
}

func putList(body map[string]any, a mcp.Args, from, to string) {
	if v, ok := a.StringSlice(from); ok {
		body[to] = v
	}
}

func putObject(body map[string]any, a mcp.Args, from, to string) {
	if v, ok := a.Object(from); ok {
		body[to] = v
	}
}

// listResult normalizes paginated output for models.
func listResult(p *plane.Page) map[string]any {
	out := map[string]any{
		"results": p.Results,
		"count":   len(p.Results),
	}
	if p.TotalCount > 0 {
		out["total_count"] = p.TotalCount
	}
	if p.NextCursor != "" {
		out["next_cursor"] = p.NextCursor
	}
	out["has_more"] = p.HasMore()
	return out
}

// pageQuery builds the standard pagination query.
func pageQuery(a mcp.Args) url.Values {
	q := url.Values{}
	if v, ok := a.IntOpt("per_page"); ok && v > 0 {
		q.Set("per_page", strconv.Itoa(v))
	}
	if v, ok := a.StringOpt("cursor"); ok {
		q.Set("cursor", v)
	}
	if v, ok := a.StringOpt("order_by"); ok {
		q.Set("order_by", v)
	}
	return q
}

// decodeMap converts a raw API object into a map, or returns an error.
func decodeMap(v any) (map[string]any, error) {
	if v == nil {
		return map[string]any{}, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("unexpected response type %T", v)
	}
	return m, nil
}

// RegisterAll wires every domain into the server.
func RegisterAll(server *mcp.Server, deps Deps) {
	if deps.SessionWorkspace == "" {
		// The session is configured for the process workspace; remember it so a
		// per-request workspace override can be rejected instead of misrouted.
		deps.SessionWorkspace = deps.Workspace
	}
	r := NewRegistry(server, deps)
	registerWorkspace(r)
	registerProjects(r)
	registerStates(r)
	registerLabels(r)
	registerCycles(r)
	registerModules(r)
	registerIntake(r)
	registerWorkItems(r)
	registerComments(r)
	registerLinks(r)
	registerActivities(r)
	registerAttachments(r)
	registerRelations(r)
	registerPages(r)
	registerPQL(r)
}
