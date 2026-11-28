// Package mcp implements a small, dependency-free Model Context Protocol
// server: JSON-RPC 2.0 over stdio (newline-delimited) and Streamable HTTP.
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// SupportedProtocolVersions is ordered newest first. A client requesting one of
// these gets the same version echoed back, per the MCP lifecycle rules.
var SupportedProtocolVersions = []string{
	"2025-06-18",
	"2025-03-26",
	"2024-11-05",
}

// Tool is one callable MCP tool.
type Tool struct {
	Name        string
	Title       string
	Description string
	InputSchema map[string]any
	// ReadOnly marks tools that never mutate Plane state.
	ReadOnly bool
	// Destructive marks tools that delete or archive data.
	Destructive bool
	// Idempotent hints that repeated calls have the same effect.
	Idempotent bool
	Handler    Handler
}

// Handler executes a tool call. Returning an error produces an isError result
// that is visible to the model (not a protocol-level failure).
type Handler func(ctx Context, args Args) (any, error)

// Context is the per-call context handed to tools.
//
// It intentionally does not embed context.Context directly so tools can store
// per-session credentials without touching globals.
type Context struct {
	// RequestID is the JSON-RPC id, useful for correlating logs.
	RequestID string
	// Credentials overrides, used by the HTTP transport when the caller sends
	// per-request Plane credentials.
	APIKey        string
	WorkspaceSlug string
	// GoCtx is a standard context.Context for cancellation.
	GoCtx context.Context
}

// Args wraps decoded tool arguments.
type Args struct {
	raw map[string]any
}

// NewArgs builds Args from a decoded JSON object.
func NewArgs(m map[string]any) Args {
	if m == nil {
		return Args{raw: map[string]any{}}
	}
	return Args{raw: m}
}

// Raw exposes the underlying map (never nil).
func (a Args) Raw() map[string]any {
	if a.raw == nil {
		return map[string]any{}
	}
	return a.raw
}

// Has reports whether the key was supplied with a non-null value.
func (a Args) Has(key string) bool {
	v, ok := a.raw[key]
	return ok && v != nil
}

// String returns a required string argument.
func (a Args) String(key string) (string, error) {
	s, ok := a.StringOpt(key)
	if !ok || s == "" {
		return "", fmt.Errorf("missing required argument %q", key)
	}
	return s, nil
}

// StringOpt returns an optional trimmed string.
func (a Args) StringOpt(key string) (string, bool) {
	v, ok := a.raw[key]
	if !ok || v == nil {
		return "", false
	}
	switch t := v.(type) {
	case string:
		s := strings.TrimSpace(t)
		if s == "" {
			return "", false
		}
		return s, true
	case json.Number:
		return t.String(), true
	default:
		return fmt.Sprint(v), true
	}
}

// StringOr returns the optional string or a fallback.
func (a Args) StringOr(key, fallback string) string {
	if s, ok := a.StringOpt(key); ok {
		return s
	}
	return fallback
}

// BoolOpt returns an optional boolean.
func (a Args) BoolOpt(key string) (bool, bool) {
	v, ok := a.raw[key]
	if !ok || v == nil {
		return false, false
	}
	switch t := v.(type) {
	case bool:
		return t, true
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(t))
		if err == nil {
			return b, true
		}
	}
	return false, false
}

// IntOpt returns an optional integer (accepts JSON numbers and numeric strings).
func (a Args) IntOpt(key string) (int, bool) {
	v, ok := a.raw[key]
	if !ok || v == nil {
		return 0, false
	}
	switch t := v.(type) {
	case float64:
		return int(t), true
	case int:
		return t, true
	case json.Number:
		i, err := t.Int64()
		if err != nil {
			return 0, false
		}
		return int(i), true
	case string:
		i, err := strconv.Atoi(strings.TrimSpace(t))
		if err != nil {
			return 0, false
		}
		return i, true
	}
	return 0, false
}

// FloatOpt returns an optional float.
func (a Args) FloatOpt(key string) (float64, bool) {
	v, ok := a.raw[key]
	if !ok || v == nil {
		return 0, false
	}
	switch t := v.(type) {
	case float64:
		return t, true
	case json.Number:
		f, err := t.Float64()
		if err != nil {
			return 0, false
		}
		return f, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(t), 64)
		if err != nil {
			return 0, false
		}
		return f, true
	}
	return 0, false
}

// StringSlice returns an optional list of strings. A comma-separated string is
// also accepted, which is friendlier for LLM-generated arguments.
func (a Args) StringSlice(key string) ([]string, bool) {
	v, ok := a.raw[key]
	if !ok || v == nil {
		return nil, false
	}
	switch t := v.(type) {
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if item == nil {
				continue
			}
			s := strings.TrimSpace(fmt.Sprint(item))
			if s != "" {
				out = append(out, s)
			}
		}
		return out, true
	case []string:
		return t, true
	case string:
		if strings.TrimSpace(t) == "" {
			return nil, false
		}
		parts := strings.Split(t, ",")
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
		return out, true
	}
	return nil, false
}

// Object returns an optional JSON object argument.
func (a Args) Object(key string) (map[string]any, bool) {
	v, ok := a.raw[key]
	if !ok || v == nil {
		return nil, false
	}
	m, ok := v.(map[string]any)
	return m, ok
}

// RawValue returns the raw argument value.
func (a Args) RawValue(key string) (any, bool) {
	v, ok := a.raw[key]
	return v, ok
}

// ---------------------------------------------------------------------------
// JSON Schema helpers
// ---------------------------------------------------------------------------

// S builds a string property.
func S(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

// SEnum builds an enum string property.
func SEnum(desc string, values ...string) map[string]any {
	return map[string]any{"type": "string", "description": desc, "enum": values}
}

// I builds an integer property.
func I(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

// N builds a number property.
func N(desc string) map[string]any {
	return map[string]any{"type": "number", "description": desc}
}

// B builds a boolean property.
func B(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

// A builds an array-of-strings property.
func A(desc string) map[string]any {
	return map[string]any{
		"type":        "array",
		"description": desc,
		"items":       map[string]any{"type": "string"},
	}
}

// O builds a free-form object property.
func O(desc string) map[string]any {
	return map[string]any{"type": "object", "description": desc}
}

// Obj builds an object schema from properties plus required keys.
func Obj(props map[string]any, required ...string) map[string]any {
	schema := map[string]any{
		"type":                 "object",
		"properties":           props,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

// Merge shallow-merges property maps (later wins).
func Merge(maps ...map[string]any) map[string]any {
	out := map[string]any{}
	for _, m := range maps {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

// WithDefaults adds common pagination properties.
func WithDefaults(props map[string]any) map[string]any {
	out := Merge(props)
	if _, ok := out["per_page"]; !ok {
		out["per_page"] = I("Page size (Plane default 100, max 100 where supported).")
	}
	if _, ok := out["cursor"]; !ok {
		out["cursor"] = S("Pagination cursor from a previous response (next_cursor).")
	}
	return out
}

// QueryFrom converts a set of cursor/per_page arguments into URL query values.
func QueryFrom(args Args, extra map[string]string) url.Values {
	q := url.Values{}
	if v, ok := args.IntOpt("per_page"); ok && v > 0 {
		q.Set("per_page", strconv.Itoa(v))
	}
	if v, ok := args.StringOpt("cursor"); ok {
		q.Set("cursor", v)
	}
	if v, ok := args.StringOpt("order_by"); ok {
		q.Set("order_by", v)
	}
	for key, val := range extra {
		if val != "" {
			q.Set(key, val)
		}
	}
	return q
}

// ---------------------------------------------------------------------------
// Rich tool output
// ---------------------------------------------------------------------------

// Block is one MCP content block. A tool handler normally returns a value that
// is JSON-encoded into a single text block; returning a *ToolOutput instead
// emits the blocks verbatim, which is how binary payloads such as images reach
// the client without being base64-mangled inside JSON text.
type Block struct {
	// Type is "text" or "image".
	Type string
	// Text is used by "text" blocks.
	Text string
	// Data is the base64 payload of an "image" block.
	Data string
	// MimeType belongs to "image" blocks.
	MimeType string
}

// TextBlock builds a text content block.
func TextBlock(text string) Block { return Block{Type: "text", Text: text} }

// ImageBlock builds an image content block from base64 data.
func ImageBlock(data, mimeType string) Block {
	return Block{Type: "image", Data: data, MimeType: mimeType}
}

// ToolOutput is a multi-block tool result.
type ToolOutput struct {
	Blocks []Block
}

// Output assembles a multi-block tool result.
func Output(blocks ...Block) *ToolOutput { return &ToolOutput{Blocks: blocks} }
