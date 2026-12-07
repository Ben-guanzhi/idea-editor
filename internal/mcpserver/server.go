// Package mcpserver is a Series 3 verification spike: a minimal Model Context
// Protocol server over stdio, implemented with the Go standard library only.
//
// Scope (per S3-SLICE-CRITERIA S2-1..S2-4):
//   - JSON-RPC 2.0 framing over stdin/stdout (one JSON object per line);
//   - the MCP handshake (initialize), tools/list, tools/call;
//   - two read-only tools with FIXED fixture data - the real FileIndex and
//     diagnostics are intentionally NOT wired in this spike;
//   - no TCP listener, no third-party dependency, no import of mcp-facade
//     (R8 boundary), no change to existing service contracts.
//
// This package is not wired into main; it exists to validate protocol fit and
// will be reviewed separately if the follow-up proposal is approved.
package mcpserver

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// ProtocolVersion is the MCP protocol version this spike negotiates.
const ProtocolVersion = "2024-11-05"

// ServerName / ServerVersion identify this spike in the initialize result.
const (
	ServerName    = "idea-editor-mcp-spike"
	ServerVersion = "0.0.1"
)

// request is an incoming JSON-RPC 2.0 request or notification.
type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// response is an outgoing JSON-RPC 2.0 success response.
type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
}

// toolDefinition describes one tool in tools/list results.
type toolDefinition struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	InputSchema any    `json:"inputSchema"`
}

// Serve reads newline-delimited JSON-RPC requests from r and writes responses
// to w until r hits EOF or an unrecoverable framing error. It serves fixture
// data (no backend). It returns the error from the read side (nil on clean EOF).
func Serve(r io.Reader, w io.Writer) error {
	return ServeWith(r, w, nil)
}

// ServeWith behaves like Serve but answers tools/call from the given Backend
// when one is provided. A nil backend keeps the spike's fixture behaviour.
func ServeWith(r io.Reader, w io.Writer, backend Backend) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var req request
		if err := json.Unmarshal(line, &req); err != nil {
			continue // framing discipline: skip malformed lines, keep serving
		}
		if req.ID == nil {
			continue // notification: nothing to answer
		}
		result, rerr := dispatch(req.Method, req.Params, backend)
		if rerr != nil {
			if _, werr := fmt.Fprintf(w, "{\"jsonrpc\":\"2.0\",\"id\":%s,\"error\":{\"code\":-32601,\"message\":%q}}\n", string(*req.ID), rerr.Error()); werr != nil {
				return werr
			}
			continue
		}
		resp := response{JSONRPC: "2.0", ID: req.ID, Result: result}
		out, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		if _, werr := w.Write(append(out, '\n')); werr != nil {
			return werr
		}
	}
	return sc.Err()
}

// dispatch routes one request to its handler. Unknown methods return an error
// that the serve loop turns into a JSON-RPC method-not-found error.
func dispatch(method string, params json.RawMessage, backend Backend) (json.RawMessage, error) {
	switch method {
	case "initialize":
		return marshal(map[string]any{
			"protocolVersion": ProtocolVersion,
			"capabilities": map[string]any{
				"tools": map[string]any{},
			},
			"serverInfo": map[string]any{"name": ServerName, "version": ServerVersion},
		})
	case "notifications/initialized":
		return nil, nil // handshake notification: no response needed
	case "tools/list":
		return marshal(map[string]any{
			"tools": []toolDefinition{
				{
					Name:        "list_project_files",
					Description: "List indexed project files (read-only)",
					InputSchema: map[string]any{
						"type":       "object",
						"properties": map[string]any{},
					},
				},
				{
					Name:        "get_diagnostics",
					Description: "Get current LSP diagnostics snapshot (read-only)",
					InputSchema: map[string]any{
						"type":       "object",
						"properties": map[string]any{},
					},
				},
			},
		})
	case "tools/call":
		return callTool(params, backend)
	default:
		return nil, fmt.Errorf("method not found: %s", method)
	}
}

// callTool executes a tools/call request. With a backend it serves real
// (read-only) project data with the sensitive-path blacklist applied to every
// payload; without one it answers with the spike's FIXED fixture data.
func callTool(params json.RawMessage, backend Backend) (json.RawMessage, error) {
	var req struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, fmt.Errorf("bad params: %v", err)
	}
	var text string
	switch req.Name {
	case "list_project_files":
		if backend != nil {
			files, err := backend.ListProjectFiles()
			if err != nil {
				return marshal(map[string]any{
					"content": []map[string]string{{"type": "text", "text": "error: " + err.Error()}},
					"isError": true,
				})
			}
			text = strings.Join(FilterPaths(files), "\n")
		} else {
			text = "main.go\nideservice.go\ngo.mod"
		}
	case "get_diagnostics":
		if backend != nil {
			diags := backend.Diagnostics()
			// Structured redaction first: credential-class URIs are replaced
			// per-diagnostic so one sensitive file cannot wipe the whole batch.
			for i := range diags {
				if isSensitivePath(diags[i].URI) {
					diags[i].URI = "[redacted sensitive path]"
				}
			}
			encoded, err := json.Marshal(diags)
			if err != nil {
				return nil, fmt.Errorf("encode diagnostics: %v", err)
			}
			text = RedactText(string(encoded))
		} else {
			text = "[]"
		}
	default:
		return nil, fmt.Errorf("unknown tool: %s", req.Name)
	}
	return marshal(map[string]any{
		"content": []map[string]string{{"type": "text", "text": text}},
		"isError": false,
	})
}

func marshal(v any) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	return json.RawMessage(b), err
}
