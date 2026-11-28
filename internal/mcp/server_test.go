package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"strings"
	"testing"
)

// errForTest stands in for plane.ErrSessionNotConfigured so this package stays
// free of a back-dependency on the Plane client.
var errForTest = errors.New("session is not configured: set PLANE_SESSION_EMAIL and PLANE_SESSION_PASSWORD")

func silentLogger() *log.Logger { return log.New(io.Discard, "", 0) }

// newTestServer builds a server with two simple tools.
func newTestServer() *Server {
	s := NewServer(ServerInfo{Name: "test", Version: "0.1"})
	s.Logger = silentLogger()
	s.Add(&Tool{
		Name:        "echo",
		Description: "echo text",
		ReadOnly:    true,
		InputSchema: Obj(map[string]any{"text": S("text")}, "text"),
		Handler: func(ctx Context, a Args) (any, error) {
			text, err := a.String("text")
			if err != nil {
				return nil, err
			}
			return map[string]any{"echo": text}, nil
		},
	})
	s.Add(&Tool{
		Name:        "boom",
		Description: "always fails",
		InputSchema: Obj(map[string]any{}),
		Handler: func(ctx Context, a Args) (any, error) {
			return nil, errForTest
		},
	})
	s.Add(&Tool{
		Name:        "image",
		Description: "returns an image block",
		ReadOnly:    true,
		InputSchema: Obj(map[string]any{}),
		Handler: func(ctx Context, a Args) (any, error) {
			return Output(TextBlock("here"), ImageBlock("AAAA", "image/png")), nil
		},
	})
	return s
}

func TestInitializeAndToolsList(t *testing.T) {
	s := newTestServer()

	resp := roundTrip(t, s, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`)
	if resp["error"] != nil {
		t.Fatalf("initialize failed: %v", resp["error"])
	}
	result := resp["result"].(map[string]any)
	if result["protocolVersion"] != "2025-06-18" {
		t.Errorf("protocolVersion not echoed: %v", result["protocolVersion"])
	}
	if _, ok := result["capabilities"].(map[string]any)["tools"]; !ok {
		t.Error("server should advertise the tools capability")
	}

	list := roundTrip(t, s, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	tools := list["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 3 {
		t.Fatalf("want 3 tools, got %d", len(tools))
	}
	first := tools[0].(map[string]any)
	if first["name"] != "boom" {
		t.Errorf("tools should be sorted by name, first = %v", first["name"])
	}
	if _, ok := first["inputSchema"].(map[string]any); !ok {
		t.Error("tool descriptor needs inputSchema")
	}
}

func TestInitializeRejectsUnknownVersion(t *testing.T) {
	s := newTestServer()
	resp := roundTrip(t, s, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"1999-01-01"}}`)
	if resp["error"] != nil {
		return
	}
	got := resp["result"].(map[string]any)["protocolVersion"]
	if got != SupportedProtocolVersions[0] {
		t.Errorf("unknown protocol version should fall back to %v, got %v", SupportedProtocolVersions[0], got)
	}
}

func TestToolsCallSuccess(t *testing.T) {
	s := newTestServer()
	resp := roundTrip(t, s, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"text":"hi"}}}`)
	result := resp["result"].(map[string]any)
	if result["isError"] != false {
		t.Fatalf("unexpected error result: %v", result)
	}
	text := result["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, `"echo":"hi"`) {
		t.Errorf("unexpected payload %q", text)
	}
}

func TestToolsCallErrorIsFlaggedNotProtocolFailure(t *testing.T) {
	s := newTestServer()
	resp := roundTrip(t, s, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"boom","arguments":{}}}`)
	if resp["error"] != nil {
		t.Fatalf("tool errors must be results with isError, got protocol error %v", resp["error"])
	}
	result := resp["result"].(map[string]any)
	if result["isError"] != true {
		t.Error("isError should be true")
	}
	msg := result["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(msg, "session") {
		t.Errorf("error text should surface the tool error, got %q", msg)
	}
}

func TestUnknownToolAndMethod(t *testing.T) {
	s := newTestServer()
	resp := roundTrip(t, s, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"nope"}}`)
	if resp["error"] == nil {
		t.Fatal("unknown tool should be a protocol error")
	}

	resp = roundTrip(t, s, `{"jsonrpc":"2.0","id":6,"method":"does/not/exist"}`)
	if resp["error"] == nil {
		t.Fatal("unknown method should be a protocol error")
	}
}

func TestReadOnlyModeBlocksMutations(t *testing.T) {
	s := newTestServer()
	s.ReadOnly = true
	resp := roundTrip(t, s, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"boom","arguments":{}}}`)
	result := resp["result"].(map[string]any)
	if result["isError"] != true {
		t.Fatal("mutation should be refused")
	}
	msg := result["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(msg, "read-only") {
		t.Errorf("expected a read-only message, got %q", msg)
	}

	// Read-only tools still work.
	resp = roundTrip(t, s, `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"echo","arguments":{"text":"ok"}}}`)
	if resp["result"].(map[string]any)["isError"] != false {
		t.Error("read-only tool should still run")
	}
}

func TestNotificationProducesNoResponse(t *testing.T) {
	s := newTestServer()
	if out := s.HandleBytes(context.Background(), []byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)); out != nil {
		t.Fatalf("notification must not produce a response, got %s", out)
	}
}

func TestBatchAndParseErrors(t *testing.T) {
	s := newTestServer()
	out := s.HandleBytes(context.Background(), []byte(
		`[{"jsonrpc":"2.0","id":10,"method":"ping"},{"jsonrpc":"2.0","id":11,"method":"ping"}]`))
	if out == nil {
		t.Fatal("batch should return a response array")
	}
	var batch []map[string]any
	if err := json.Unmarshal(out, &batch); err != nil {
		t.Fatalf("batch is not a JSON array: %v", err)
	}
	if len(batch) != 2 {
		t.Fatalf("want 2 responses, got %d", len(batch))
	}

	parseErr := s.HandleBytes(context.Background(), []byte(`{not json`))
	var decoded map[string]any
	if err := json.Unmarshal(parseErr, &decoded); err != nil {
		t.Fatalf("parse error response invalid: %v", err)
	}
	errObj, _ := decoded["error"].(map[string]any)
	if errObj["code"] != float64(errParse) {
		t.Errorf("want parse error code %d, got %v", errParse, errObj["code"])
	}
}

func TestImageBlocksAreReturnedVerbatim(t *testing.T) {
	s := newTestServer()
	resp := roundTrip(t, s, `{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"image","arguments":{}}}`)
	content := resp["result"].(map[string]any)["content"].([]any)
	if len(content) != 2 {
		t.Fatalf("want 2 blocks, got %d", len(content))
	}
	img := content[1].(map[string]any)
	if img["type"] != "image" || img["mimeType"] != "image/png" || img["data"] != "AAAA" {
		t.Errorf("image block malformed: %v", img)
	}
}

func TestResourcesAndPromptsAreEmpty(t *testing.T) {
	s := newTestServer()
	for _, method := range []string{"resources/list", "prompts/list"} {
		resp := roundTrip(t, s, `{"jsonrpc":"2.0","id":20,"method":"`+method+`"}`)
		if resp["error"] != nil {
			t.Errorf("%s should succeed: %v", method, resp["error"])
		}
	}
}

func TestPerRequestCredentialsReachHandlers(t *testing.T) {
	s := NewServer(ServerInfo{Name: "t", Version: "0"})
	s.Logger = silentLogger()
	var seenKey, seenWorkspace string
	s.Add(&Tool{
		Name:        "creds",
		Description: "reports per-request credentials",
		ReadOnly:    true,
		InputSchema: Obj(map[string]any{}),
		Handler: func(ctx Context, a Args) (any, error) {
			seenKey, seenWorkspace = ctx.APIKey, ctx.WorkspaceSlug
			return map[string]any{"ok": true}, nil
		},
	})
	ctx := context.WithValue(context.Background(), credentialsKey{}, credentials{apiKey: "k", workspace: "w"})
	if out := s.HandleBytes(ctx, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"creds"}}`)); out == nil {
		t.Fatal("no response")
	}
	if seenKey != "k" || seenWorkspace != "w" {
		t.Errorf("credentials not propagated: %q/%q", seenKey, seenWorkspace)
	}
}

// roundTrip sends one message and decodes the response object.
func roundTrip(t *testing.T, s *Server, msg string) map[string]any {
	t.Helper()
	out := s.HandleBytes(context.Background(), []byte(msg))
	if out == nil {
		t.Fatalf("no response for %s", msg)
	}
	var resp map[string]any
	if err := json.Unmarshal(out, &resp); err != nil {
		t.Fatalf("invalid JSON response: %v (%s)", err, out)
	}
	return resp
}

// Malformed requests must be reported instead of being treated as notifications
// or answered with a success.
func TestInvalidRequestsAreRejected(t *testing.T) {
	s := newTestServer()

	cases := []struct {
		name string
		msg  string
		code int
	}{
		{"empty object", `{}`, errInvalidRequest},
		{"wrong version", `{"jsonrpc":"1.0","id":1,"method":"ping"}`, errInvalidRequest},
		{"missing method", `{"jsonrpc":"2.0","id":1}`, errInvalidRequest},
		{"object id", `{"jsonrpc":"2.0","id":{"a":1},"method":"ping"}`, errInvalidRequest},
		{"array id", `{"jsonrpc":"2.0","id":[1],"method":"ping"}`, errInvalidRequest},
		{"bare string", `"ping"`, errInvalidRequest},
		{"null message", `null`, errInvalidRequest},
		{"trailing data", `{"jsonrpc":"2.0","id":1,"method":"ping"}garbage`, errParse},
		{"bad params", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":42}`, errInvalidParams},
	}
	for _, tc := range cases {
		out := s.HandleBytes(context.Background(), []byte(tc.msg))
		if out == nil {
			t.Errorf("%s: no response for an invalid request", tc.name)
			continue
		}
		var resp struct {
			Error *struct {
				Code int `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal(out, &resp); err != nil {
			t.Errorf("%s: invalid response json: %v", tc.name, err)
			continue
		}
		if resp.Error == nil || resp.Error.Code != tc.code {
			t.Errorf("%s: error = %+v, want code %d", tc.name, resp.Error, tc.code)
		}
	}
}

// An explicit "id": null is a request, so it must get a response.
func TestNullIDReceivesAResponse(t *testing.T) {
	s := newTestServer()
	out := s.HandleBytes(context.Background(), []byte(`{"jsonrpc":"2.0","id":null,"method":"ping"}`))
	if out == nil {
		t.Fatal("id:null must be answered, not treated as a notification")
	}
	var resp map[string]any
	if err := json.Unmarshal(out, &resp); err != nil {
		t.Fatalf("response: %v", err)
	}
	if _, ok := resp["result"]; !ok {
		t.Errorf("expected a result, got %v", resp)
	}
}

// rpcErrCode extracts the JSON-RPC error code, or 0 when there is no error.
func rpcErrCode(t *testing.T, resp map[string]any) int {
	t.Helper()
	errObj, ok := resp["error"].(map[string]any)
	if !ok {
		return 0
	}
	code, _ := errObj["code"].(float64)
	return int(code)
}

// A nested array is not a valid batch element; it must be reported, not executed.
func TestNestedBatchIsRejected(t *testing.T) {
	s := newTestServer()
	out := s.HandleBytes(context.Background(), []byte(`[[{"jsonrpc":"2.0","id":1,"method":"ping"}]]`))
	if out == nil {
		t.Fatal("a batch with an invalid element must still answer")
	}
	var batch []map[string]any
	if err := json.Unmarshal(out, &batch); err != nil {
		t.Fatalf("response is not an array: %v (%s)", err, out)
	}
	if len(batch) != 1 {
		t.Fatalf("want one error response, got %d: %s", len(batch), out)
	}
	if code := rpcErrCode(t, batch[0]); code != errInvalidRequest {
		t.Errorf("code = %d, want %d for a nested batch", code, errInvalidRequest)
	}
}

// params must be a structured value where a method accepts params at all.
func TestInvalidParamsAreRejected(t *testing.T) {
	s := newTestServer()
	cases := []struct {
		name string
		msg  string
	}{
		{"ping with scalar params", `{"jsonrpc":"2.0","id":1,"method":"ping","params":42}`},
		{"tools/list with array params", `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":[]}`},
		{"unknown logging level", `{"jsonrpc":"2.0","id":3,"method":"logging/setLevel","params":{"level":"nonsense"}}`},
		{"logging without level", `{"jsonrpc":"2.0","id":4,"method":"logging/setLevel","params":{}}`},
		{"initialize without params", `{"jsonrpc":"2.0","id":5,"method":"initialize"}`},
	}
	for _, tc := range cases {
		resp := roundTrip(t, s, tc.msg)
		if code := rpcErrCode(t, resp); code != errInvalidParams {
			t.Errorf("%s: code = %d, want %d", tc.name, code, errInvalidParams)
		}
	}
}

// Valid JSON with a wrongly typed request field is an invalid request, not a
// JSON parse error.
func TestWrongFieldTypesAreInvalidRequests(t *testing.T) {
	s := newTestServer()
	for _, msg := range []string{
		`{"jsonrpc":"2.0","id":1,"method":42}`,
		`{"jsonrpc":2,"id":1,"method":"ping"}`,
	} {
		resp := roundTrip(t, s, msg)
		if code := rpcErrCode(t, resp); code != errInvalidRequest {
			t.Errorf("%s: code = %d, want %d", msg, code, errInvalidRequest)
		}
	}
}
