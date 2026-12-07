package mcpserver

import (
	"encoding/json"
	"strings"
	"testing"
)

// B1 security boundary: credential-class paths never cross the stdio boundary.
func TestIsSensitivePath(t *testing.T) {
	sensitive := []string{
		"C:/proj/keyring.bin",
		"C:/proj/connections.json",
		"D:/work/.env",
		"src/tokens.txt",
		"config/credentials.yaml",
		"secrets/keys.go",
		"path\\to\\KEYRING.BIN",
	}
	for _, p := range sensitive {
		if !isSensitivePath(p) {
			t.Fatalf("want sensitive, got clean: %s", p)
		}
	}
	clean := []string{
		"main.go",
		"src/lib/merge.ts",
		"go.mod",
		"internal/mcpserver/server.go",
	}
	for _, p := range clean {
		if isSensitivePath(p) {
			t.Fatalf("want clean, got sensitive: %s", p)
		}
	}
}

func TestFilterPaths(t *testing.T) {
	in := []string{"main.go", "keyring.bin", "src/app.ts", ".env"}
	got := FilterPaths(in)
	if len(got) != 2 || got[0] != "main.go" || got[1] != "src/app.ts" {
		t.Fatalf("FilterPaths = %v, want main.go + src/app.ts only", got)
	}
}

func TestRedactText(t *testing.T) {
	in := "open src/main.go\nread D:/proj/keyring.bin\ndone"
	got := RedactText(in)
	if strings.Contains(got, "keyring") {
		t.Fatalf("sensitive path leaked: %q", got)
	}
	if !strings.Contains(got, "src/main.go") || !strings.Contains(got, "done") {
		t.Fatalf("clean lines were altered: %q", got)
	}
	if !strings.Contains(got, "[redacted sensitive path]") {
		t.Fatalf("redaction marker missing: %q", got)
	}
}

// fakeBackend exercises the real-data path with controlled content.
type fakeBackend struct {
	files []string
	diags []Diagnostic
}

func (f *fakeBackend) ListProjectFiles() ([]string, error) { return f.files, nil }
func (f *fakeBackend) Diagnostics() []Diagnostic           { return f.diags }

// S2-2 extension: with a backend, tools/call serves real-shaped data.
func TestServeWithBackendListFiles(t *testing.T) {
	b := &fakeBackend{files: []string{"main.go", "internal/mcpserver/server.go"}}
	var out strings.Builder
	in := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_project_files","arguments":{}}}`
	if err := ServeWith(strings.NewReader(in), &out, b); err != nil {
		t.Fatalf("ServeWith: %v", err)
	}
	var resp map[string]any
	if err := json.Unmarshal([]byte(out.String()), &resp); err != nil {
		t.Fatalf("bad json: %v", err)
	}
	result := resp["result"].(map[string]any)
	content := result["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(content, "internal/mcpserver/server.go") {
		t.Fatalf("backend files missing: %q", content)
	}
}

// B1 security boundary end-to-end: sensitive files are filtered inside a
// real tools/call response, not just in the helper.
func TestServeWithBackendFiltersSensitivePaths(t *testing.T) {
	b := &fakeBackend{files: []string{"main.go", "keyring.bin", "connections.json", ".env", "ok.ts"}}
	var out strings.Builder
	in := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_project_files","arguments":{}}}`
	if err := ServeWith(strings.NewReader(in), &out, b); err != nil {
		t.Fatalf("ServeWith: %v", err)
	}
	body := out.String()
	for _, leak := range []string{"keyring", "connections.json", ".env"} {
		if strings.Contains(body, leak) {
			t.Fatalf("sensitive path leaked over stdio: %q", leak)
		}
	}
	if !strings.Contains(body, "ok.ts") {
		t.Fatalf("clean file missing from response: %s", body)
	}
}

// Diagnostics snapshot flows through with redaction applied.
func TestServeWithBackendDiagnostics(t *testing.T) {
	b := &fakeBackend{diags: []Diagnostic{
		{URI: "file:///proj/main.go", Line: 3, Column: 1, Severity: "error", Message: "undefined: x"},
		{URI: "file:///proj/credentials.json", Line: 9, Column: 2, Severity: "warning", Message: "hardcoded key"},
	}}
	var out strings.Builder
	in := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"get_diagnostics","arguments":{}}}`
	if err := ServeWith(strings.NewReader(in), &out, b); err != nil {
		t.Fatalf("ServeWith: %v", err)
	}
	body := out.String()
	if !strings.Contains(body, "undefined: x") {
		t.Fatalf("diagnostic message missing: %s", body)
	}
	// The URI of a credential-class file is redacted line-wise.
	if strings.Contains(body, "credentials.json") {
		t.Fatalf("sensitive URI leaked: %s", body)
	}
}
