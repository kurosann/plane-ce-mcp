package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// ServerInfo identifies the server in initialize responses.
type ServerInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Title   string `json:"title,omitempty"`
}

// Server is a protocol handler plus tool registry.
type Server struct {
	Info         ServerInfo
	Instructions string
	ReadOnly     bool
	Logger       *log.Logger

	mu    sync.RWMutex
	tools map[string]*Tool
	order []string
}

// NewServer builds an empty server.
func NewServer(info ServerInfo) *Server {
	return &Server{
		Info:   info,
		tools:  map[string]*Tool{},
		Logger: log.New(os.Stderr, "", log.LstdFlags),
	}
}

// Add registers a tool. Duplicate names panic: this is a programming error
// caught by tests rather than something a client can trigger.
func (s *Server) Add(t *Tool) {
	if t == nil || t.Name == "" {
		panic("mcp: tool with empty name")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.tools[t.Name]; exists {
		panic("mcp: duplicate tool " + t.Name)
	}
	if t.InputSchema == nil {
		t.InputSchema = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	s.tools[t.Name] = t
	s.order = append(s.order, t.Name)
}

// Tools returns registered tools sorted by name for stable discovery output.
func (s *Server) Tools() []*Tool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	names := append([]string(nil), s.order...)
	sort.Strings(names)
	out := make([]*Tool, 0, len(names))
	for _, n := range names {
		out = append(out, s.tools[n])
	}
	return out
}

// ToolCount reports the number of registered tools.
func (s *Server) ToolCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.tools)
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

const (
	errParse          = -32700
	errInvalidRequest = -32600
	errMethodNotFound = -32601
	errInvalidParams  = -32602
	errInternal       = -32603
)

// HandleBytes processes one JSON-RPC message (single or batch) and returns the
// serialized response. A nil/empty return means "no response" (notification).
func (s *Server) HandleBytes(ctx context.Context, data []byte) []byte {
	data = trimSpace(data)
	if len(data) == 0 {
		return nil
	}
	if data[0] == '[' {
		var batch []json.RawMessage
		if err := json.Unmarshal(data, &batch); err != nil {
			return marshal(rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"),
				Error: &rpcError{Code: errParse, Message: "parse error: " + err.Error()}})
		}
		if len(batch) == 0 {
			return marshal(rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"),
				Error: &rpcError{Code: errInvalidRequest, Message: "empty batch"}})
		}
		responses := make([]json.RawMessage, 0, len(batch))
		for _, item := range batch {
			// A batch element must be a request object. Recursing into an array
			// would execute a nested batch, which JSON-RPC does not define.
			if t := trimSpace(item); len(t) > 0 && t[0] == '[' {
				responses = append(responses, marshal(rpcResponse{JSONRPC: "2.0",
					ID: json.RawMessage("null"),
					Error: &rpcError{Code: errInvalidRequest,
						Message: "invalid request: batch elements must be objects, not arrays"}}))
				continue
			}
			if out := s.HandleBytes(ctx, item); out != nil {
				responses = append(responses, out)
			}
		}
		if len(responses) == 0 {
			return nil
		}
		return marshal(responses)
	}

	// A message must be exactly one valid JSON value: json.Valid rejects
	// trailing data, which a decoder would silently ignore.
	if !json.Valid(data) {
		return marshal(rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"),
			Error: &rpcError{Code: errParse, Message: "parse error: invalid JSON"}})
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		// Valid JSON, but not an object: null, a bare string or a number.
		return marshal(rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"),
			Error: &rpcError{Code: errInvalidRequest, Message: "invalid request: expected a JSON object"}})
	}
	idRaw, idPresent := fields["id"]
	if idPresent && !validRequestID(idRaw) {
		return marshal(rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"),
			Error: &rpcError{Code: errInvalidRequest, Message: "invalid request: id must be a string, number or null"}})
	}

	var req rpcRequest
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.UseNumber()
	if err := dec.Decode(&req); err != nil {
		// The payload is valid JSON, so this is a structure/type problem (for
		// example "method": 42) rather than a parse error.
		return marshal(rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"),
			Error: &rpcError{Code: errInvalidRequest, Message: "invalid request: " + err.Error()}})
	}
	if req.JSONRPC != "2.0" {
		return marshal(rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"),
			Error: &rpcError{Code: errInvalidRequest, Message: `invalid request: "jsonrpc" must be "2.0"`}})
	}
	if strings.TrimSpace(req.Method) == "" {
		return marshal(rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"),
			Error: &rpcError{Code: errInvalidRequest, Message: `invalid request: "method" is required`}})
	}
	// An explicit "id": null is a request (JSON-RPC 2.0 discourages it), not a
	// notification: only a message without an id field gets no response.
	isNotification := !idPresent

	res, rerr := s.dispatch(ctx, &req)
	if isNotification {
		if rerr != nil {
			s.Logger.Printf("notification %s failed: %s", req.Method, rerr.Message)
		}
		return nil
	}
	resp := rpcResponse{JSONRPC: "2.0", ID: req.ID}
	if rerr != nil {
		resp.Error = rerr
	} else {
		resp.Result = res
	}
	return marshal(resp)
}

// validRequestID accepts the JSON-RPC scalar id types only.
func validRequestID(raw json.RawMessage) bool {
	v := strings.TrimSpace(string(raw))
	if v == "null" {
		return true
	}
	if strings.HasPrefix(v, `"`) {
		var s string
		return json.Unmarshal(raw, &s) == nil
	}
	var n json.Number
	return json.Unmarshal(raw, &n) == nil
}

func (s *Server) dispatch(ctx context.Context, req *rpcRequest) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		params, present, perr := paramsObject(req)
		if perr != nil {
			return nil, perr
		}
		if !present {
			// initialize is the one method whose params the spec makes mandatory.
			return nil, &rpcError{Code: errInvalidParams, Message: "initialize requires params"}
		}
		version := pickVersion(paramString(params, "protocolVersion"))
		return map[string]any{
			"protocolVersion": version,
			"capabilities": map[string]any{
				"tools":     map[string]any{"listChanged": false},
				"resources": map[string]any{"listChanged": false, "subscribe": false},
				"prompts":   map[string]any{"listChanged": false},
				"logging":   map[string]any{},
			},
			"serverInfo":   s.Info,
			"instructions": s.Instructions,
		}, nil

	case "notifications/initialized", "notifications/cancelled", "notifications/roots/list_changed":
		return nil, nil

	case "ping":
		if _, _, perr := paramsObject(req); perr != nil {
			return nil, perr
		}
		return map[string]any{}, nil

	case "logging/setLevel":
		params, present, perr := paramsObject(req)
		if perr != nil {
			return nil, perr
		}
		if !present {
			return nil, &rpcError{Code: errInvalidParams, Message: "logging/setLevel requires params"}
		}
		level := paramString(params, "level")
		if !validLogLevel(level) {
			return nil, &rpcError{Code: errInvalidParams,
				Message: "logging/setLevel needs level one of debug, info, notice, warning, error, critical, alert, emergency"}
		}
		return map[string]any{}, nil

	case "tools/list":
		if _, _, perr := paramsObject(req); perr != nil {
			return nil, perr
		}
		return map[string]any{"tools": s.toolDescriptors()}, nil

	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, &rpcError{Code: errInvalidParams, Message: "invalid tools/call params: " + err.Error()}
		}
		return s.callTool(ctx, req.ID, p.Name, p.Arguments)

	case "resources/list":
		if _, _, perr := paramsObject(req); perr != nil {
			return nil, perr
		}
		return map[string]any{"resources": []any{}}, nil
	case "resources/templates/list":
		if _, _, perr := paramsObject(req); perr != nil {
			return nil, perr
		}
		return map[string]any{"resourceTemplates": []any{}}, nil
	case "prompts/list":
		if _, _, perr := paramsObject(req); perr != nil {
			return nil, perr
		}
		return map[string]any{"prompts": []any{}}, nil
	case "completion/complete":
		if _, _, perr := paramsObject(req); perr != nil {
			return nil, perr
		}
		return map[string]any{"completion": map[string]any{"values": []any{}, "total": 0, "hasMore": false}}, nil

	default:
		return nil, &rpcError{Code: errMethodNotFound, Message: "method not found: " + req.Method}
	}
}

func (s *Server) callTool(ctx context.Context, id json.RawMessage, name string, rawArgs json.RawMessage) (any, *rpcError) {
	s.mu.RLock()
	tool, ok := s.tools[name]
	s.mu.RUnlock()
	if !ok {
		return nil, &rpcError{Code: errInvalidParams, Message: fmt.Sprintf("unknown tool %q", name)}
	}

	var argsMap map[string]any
	if len(rawArgs) > 0 && string(rawArgs) != "null" {
		dec := json.NewDecoder(strings.NewReader(string(rawArgs)))
		dec.UseNumber()
		if err := dec.Decode(&argsMap); err != nil {
			return toolError("invalid arguments for %s: %v", name, err), nil
		}
	}

	if s.ReadOnly && !tool.ReadOnly {
		return toolError("tool %q is disabled: the server runs in read-only mode (PLANE_MCP_READ_ONLY=true)", name), nil
	}

	apiKey, workspace := RequestCredentials(ctx)
	tctx := Context{RequestID: string(id), GoCtx: ctx, APIKey: apiKey, WorkspaceSlug: workspace}
	start := time.Now()
	s.Logger.Printf("tool_call name=%s", name)
	result, err := tool.Handler(tctx, NewArgs(argsMap))
	if err != nil {
		s.Logger.Printf("tool_error name=%s err=%v", name, err)
		return toolError("%v", err), nil
	}
	s.Logger.Printf("tool_done name=%s dur=%s", name, time.Since(start).Round(time.Millisecond))
	if result == nil {
		result = map[string]any{"ok": true}
	}
	return toolResult(result), nil
}

func (s *Server) toolDescriptors() []map[string]any {
	tools := s.Tools()
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		desc := map[string]any{
			"name":        t.Name,
			"description": t.Description,
			"inputSchema": t.InputSchema,
			"annotations": map[string]any{
				"readOnlyHint":    t.ReadOnly,
				"destructiveHint": t.Destructive,
				"idempotentHint":  t.Idempotent,
				"openWorldHint":   true,
			},
		}
		if t.Title != "" {
			desc["title"] = t.Title
		}
		out = append(out, desc)
	}
	return out
}

// toolResult renders a successful tool result. Objects are returned as compact
// JSON text; model-facing consumers parse it directly.
func toolResult(v any) map[string]any {
	if out, ok := v.(*ToolOutput); ok && out != nil {
		blocks := make([]map[string]any, 0, len(out.Blocks))
		for _, b := range out.Blocks {
			switch b.Type {
			case "image":
				blocks = append(blocks, map[string]any{
					"type": "image", "data": b.Data, "mimeType": b.MimeType,
				})
			default:
				blocks = append(blocks, map[string]any{"type": "text", "text": b.Text})
			}
		}
		if len(blocks) == 0 {
			blocks = append(blocks, map[string]any{"type": "text", "text": "{}"})
		}
		return map[string]any{"content": blocks, "isError": false}
	}
	text, err := json.Marshal(v)
	if err != nil {
		return toolError("failed to encode result: %v", err)
	}
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": string(text)}},
		"isError": false,
	}
}

func toolError(format string, args ...any) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": fmt.Sprintf(format, args...)}},
		"isError": true,
	}
}

func pickVersion(requested string) string {
	for _, v := range SupportedProtocolVersions {
		if requested == v {
			return v
		}
	}
	return SupportedProtocolVersions[0]
}

func marshal(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte(`{"jsonrpc":"2.0","id":null,"error":{"code":-32603,"message":"encoding error"}}`)
	}
	return b
}

func trimSpace(b []byte) []byte {
	start := 0
	for start < len(b) && (b[start] == ' ' || b[start] == '\n' || b[start] == '\r' || b[start] == '\t') {
		start++
	}
	end := len(b)
	for end > start && (b[end-1] == ' ' || b[end-1] == '\n' || b[end-1] == '\r' || b[end-1] == '\t') {
		end--
	}
	return b[start:end]
}

// paramsObject validates that params, when present, is a JSON object. JSON-RPC
// requires params to be structured, and every method here takes an object.
func paramsObject(req *rpcRequest) (map[string]any, bool, *rpcError) {
	raw := trimSpace(req.Params)
	if len(raw) == 0 || string(raw) == "null" {
		return nil, false, nil
	}
	var obj map[string]any
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&obj); err != nil {
		return nil, true, &rpcError{Code: errInvalidParams, Message: "params must be a JSON object"}
	}
	return obj, true, nil
}

func paramString(params map[string]any, key string) string {
	if params == nil {
		return ""
	}
	v, _ := params[key].(string)
	return v
}

// validLogLevel accepts the severity levels defined by MCP logging.
func validLogLevel(level string) bool {
	switch level {
	case "debug", "info", "notice", "warning", "error", "critical", "alert", "emergency":
		return true
	}
	return false
}
