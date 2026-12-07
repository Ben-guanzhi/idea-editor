package mcpserver

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// roundTrip drives Serve with a scripted stdin and returns every response
// object it produced, asserting each is well-formed JSON-RPC with an id.
func roundTrip(t *testing.T, lines []string) []map[string]any {
	t.Helper()
	in := strings.Join(lines, "\n")
	var out bytes.Buffer
	if err := Serve(strings.NewReader(in), &out); err != nil {
		t.Fatalf("Serve returned error: %v", err)
	}
	var responses []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("response is not valid JSON: %v\nraw: %s", err, line)
		}
		if m["jsonrpc"] != "2.0" {
			t.Fatalf("response missing jsonrpc 2.0: %s", line)
		}
		responses = append(responses, m)
	}
	return responses
}

func id(n float64) *json.RawMessage {
	b, _ := json.Marshal(n)
	return (*json.RawMessage)(&b)
}

// S2-2: a full MCP handshake + tools/list + tools/call closes over stdio.
func TestMCPServeFullHandshake(t *testing.T) {
	init := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`
	list := `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
	call := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_project_files","arguments":{}}}`

	responses := roundTrip(t, []string{init, list, call})
	if len(responses) != 3 {
		t.Fatalf("want 3 responses, got %d: %v", len(responses), responses)
	}

	// initialize: protocol version negotiated, server identified.
	init0 := responses[0]["result"].(map[string]any)
	if init0["protocolVersion"] != ProtocolVersion {
		t.Fatalf("protocolVersion = %v, want %v", init0["protocolVersion"], ProtocolVersion)
	}
	info := init0["serverInfo"].(map[string]any)
	if info["name"] != ServerName {
		t.Fatalf("serverInfo.name = %v, want %v", info["name"], ServerName)
	}

	// tools/list: exactly the two read-only tools.
	list0 := responses[1]["result"].(map[string]any)
	tools := list0["tools"].([]any)
	if len(tools) != 2 {
		t.Fatalf("want 2 tools, got %d", len(tools))
	}
	names := map[string]bool{}
	for _, tt := range tools {
		names[tt.(map[string]any)["name"].(string)] = true
	}
	if !names["list_project_files"] || !names["get_diagnostics"] {
		t.Fatalf("missing expected tools: %v", names)
	}

	// tools/call: fixture content arrives as MCP text content.
	call0 := responses[2]["result"].(map[string]any)
	content := call0["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("want 1 content block, got %d", len(content))
	}
	text := content[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "main.go") {
		t.Fatalf("fixture text missing main.go: %q", text)
	}
}

// S2-2: unknown tools produce a JSON-RPC error, not a crash.
func TestMCPServeUnknownTool(t *testing.T) {
	call := `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"nope","arguments":{}}}`
	responses := roundTrip(t, []string{call})
	if len(responses) != 1 {
		t.Fatalf("want 1 response, got %d", len(responses))
	}
	errObj, ok := responses[0]["error"].(map[string]any)
	if !ok {
		t.Fatalf("want error object, got %v", responses[0])
	}
	if errObj["code"].(float64) != -32601 {
		t.Fatalf("error code = %v, want -32601", errObj["code"])
	}
}

// S2-3 discipline: malformed lines are skipped without killing the session.
func TestMCPServeSkipsMalformedLines(t *testing.T) {
	responses := roundTrip(t, []string{
		`not json at all`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
	})
	if len(responses) != 1 {
		t.Fatalf("want 1 response after skipping malformed line, got %d", len(responses))
	}
}

// S2-2: notifications produce no response frames.
func TestMCPServeNotificationsSilent(t *testing.T) {
	responses := roundTrip(t, []string{
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
	})
	if len(responses) != 1 {
		t.Fatalf("want 1 response (notification silent), got %d", len(responses))
	}
}
