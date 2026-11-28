package tools

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/kurosann/plane-ce-mcp/internal/mcp"
)

// ---------------------------------------------------------------------------
// CE app-API helpers
//
// Plane Community Edition serves pages and work-item archiving only on its
// internal app API (/api/...), scoped to a workspace and project. Session
// credentials are required; see plane.ErrSessionNotConfigured.
// ---------------------------------------------------------------------------

// appPath builds a workspace-relative app-API path such as
// workspaces/acme/projects/<id>/pages/.
func (d Deps) appPath(parts ...string) string {
	ws := d.Workspace
	if ws == "" && d.Client != nil {
		ws = d.Client.Workspace
	}
	all := append([]string{"workspaces", seg(ws)}, parts...)
	return strings.Join(all, "/")
}

// appListResult normalizes an app-API collection response, which may be a bare
// array (pages) or a paginated object (archived issues).
func appListResult(raw any) map[string]any {
	switch t := raw.(type) {
	case []any:
		return map[string]any{"results": t, "count": len(t)}
	case map[string]any:
		out := map[string]any{}
		for k, v := range t {
			out[k] = v
		}
		if res, ok := t["results"].([]any); ok && out["count"] == nil {
			out["count"] = len(res)
		}
		return out
	case nil:
		return map[string]any{"results": []any{}, "count": 0}
	default:
		return map[string]any{"result": t}
	}
}

// ---------------------------------------------------------------------------
// Small value helpers
// ---------------------------------------------------------------------------

// asInt64 reads a JSON number that may have been decoded as int64, float64,
// json.Number, or a numeric string.
func asInt64(v any) int64 {
	switch t := v.(type) {
	case int64:
		return t
	case int:
		return int64(t)
	case float64:
		return int64(t)
	case json.Number:
		i, _ := t.Int64()
		return i
	case string:
		i, _ := strconv.ParseInt(strings.TrimSpace(t), 10, 64)
		return i
	}
	return 0
}

// objectIDs extracts the id field from a list of API objects (or a list of
// plain ids), which is what Plane expects when replace-mutating relations.
func objectIDs(v any) []string {
	list, ok := v.([]any)
	if !ok {
		return []string{}
	}
	out := make([]string, 0, len(list))
	for _, entry := range list {
		switch t := entry.(type) {
		case string:
			if t != "" {
				out = append(out, t)
			}
		case map[string]any:
			if s, ok := t["id"].(string); ok && s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func containsString(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

func removeString(list []string, drop string) []string {
	out := list[:0]
	for _, v := range list {
		if v != drop {
			out = append(out, v)
		}
	}
	return out
}

// parseSequenceID accepts "PROJ-42", "42" or 42 and returns the sequence id.
func parseSequenceID(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if i := strings.LastIndex(s, "-"); i >= 0 {
		s = s[i+1:]
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("cannot read a sequence id from %q: expected a value like PROJ-42", raw)
	}
	return n, nil
}

// str returns a string argument with a fallback.
func str(a mcp.Args, key, fallback string) string {
	if v, ok := a.StringOpt(key); ok {
		return v
	}
	return fallback
}
