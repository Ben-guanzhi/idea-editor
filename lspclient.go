package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// CompletionItem represents a single completion entry from the language server,
// normalized so the UI only has to insert InsertText.
type CompletionItem struct {
	Label      string `json:"label"`
	Kind       string `json:"kind"`
	Detail     string `json:"detail"`
	Container  string `json:"container"`
	InsertText string `json:"insertText"`
	Deprecated bool   `json:"deprecated"`
	// ExtraEdits are the completion's additionalTextEdits: jdtls puts the import
	// a candidate needs here instead of in the inserted text, so accepting an
	// entry can also add the import in one step.
	ExtraEdits []WorkspaceEditEntry `json:"extraEdits,omitempty"`
}

// Diagnostic represents a simple diagnostic message from the language server.
type Diagnostic struct {
	Message  string `json:"message"`
	Severity int    `json:"severity,omitempty"`
	Line     int    `json:"line,omitempty"`
	Column   int    `json:"column,omitempty"`
}

type DiagnosticSeverity int

const (
	DiagnosticSeverityError   DiagnosticSeverity = 1
	DiagnosticSeverityWarning DiagnosticSeverity = 2
	DiagnosticSeverityInfo    DiagnosticSeverity = 3
	DiagnosticSeverityHint    DiagnosticSeverity = 4
)

// rpcMessage is one JSON-RPC envelope: either a request/notification from the
// server (Method set) or a response to one of our requests (ID set).
type rpcMessage struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  json.RawMessage `json:"error,omitempty"`
}

// LSPClient manages a JSON-RPC connection to a language server via stdio.
//
// A single reader goroutine owns the server's stdout: it resolves pending
// requests by id and forwards notifications (notably
// textDocument/publishDiagnostics) to the UI. Requests therefore never read
// from the stream themselves, which is what keeps diagnostics from being
// swallowed mid-request.
type LSPClient struct {
	reader *bufio.Reader
	writer *bufio.Writer
	cmd    *exec.Cmd
	// stderr keeps the tail of the server's error output so a failed start can
	// explain itself instead of only reporting a timeout.
	stderr *tailBuffer

	mu      sync.Mutex
	nextID  int
	pending map[int]chan rpcMessage

	wmu sync.Mutex // guards writer

	root string // project root, answered back for workspaceFolders
	// docs tracks the version we last sent per URI so didChange stays
	// monotonic and didOpen is idempotent.
	docs map[string]int
	// rawDiags keeps the diagnostics exactly as published, so a code action
	// request can quote them back: jdtls resolves quick fixes through the
	// diagnostic data it sent, and a context without them yields nothing.
	rawDiags map[string][]json.RawMessage

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

// NewLSPClient creates a new LSP client without opening a connection.
func NewLSPClient() *LSPClient {
	ctx, cancel := context.WithCancel(context.Background())
	return &LSPClient{
		pending:  make(map[int]chan rpcMessage),
		docs:     make(map[string]int),
		rawDiags: make(map[string][]json.RawMessage),
		ctx:      ctx,
		cancel:   cancel,
		done:     make(chan struct{}),
	}
}

// OpenWith starts the prepared jdtls distribution for projectPath and connects
// to it over stdio.
func (c *LSPClient) OpenWith(tc lspToolchain, projectPath string) error {
	cmd, err := tc.command(projectPath)
	if err != nil {
		return err
	}
	stderr := newTailBuffer(8 << 10)
	cmd.Stderr = stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("StdoutPipe failed: %w", err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("StdinPipe failed: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("jdtls start failed: %w", err)
	}
	c.mu.Lock()
	c.reader = bufio.NewReaderSize(stdout, 64*1024)
	c.writer = bufio.NewWriter(stdin)
	c.cmd = cmd
	c.stderr = stderr
	c.root = projectPath
	c.docs = make(map[string]int)
	c.mu.Unlock()
	go c.readLoop()
	return nil
}

// Done is closed once the server connection ends.
func (c *LSPClient) Done() <-chan struct{} { return c.done }

// StderrTail is the last chunk of the server's error output, trimmed to one
// line so it can sit in the status bar.
func (c *LSPClient) StderrTail() string {
	c.mu.Lock()
	buffer := c.stderr
	c.mu.Unlock()
	if buffer == nil {
		return ""
	}
	text := strings.TrimSpace(buffer.String())
	if text == "" {
		return ""
	}
	if index := strings.LastIndexByte(text, '\n'); index >= 0 {
		text = text[index+1:]
	}
	text = strings.TrimSpace(text)
	if runes := []rune(text); len(runes) > 240 {
		text = string(runes[:240]) + "…"
	}
	return text
}

// tailBuffer keeps only the last n bytes written to it.
type tailBuffer struct {
	mu   sync.Mutex
	max  int
	data []byte
}

func newTailBuffer(max int) *tailBuffer {
	return &tailBuffer{max: max}
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.data = append(t.data, p...)
	if len(t.data) > t.max {
		t.data = append([]byte(nil), t.data[len(t.data)-t.max:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.data)
}

// Err reports why the connection ended, if it did.
func (c *LSPClient) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Close stops the client and the language server process it owns.
func (c *LSPClient) Close() error {
	c.cancel()
	c.wmu.Lock()
	if c.writer != nil {
		_ = c.writer.Flush()
		c.writer = nil
	}
	c.reader = nil
	c.wmu.Unlock()
	c.mu.Lock()
	c.pending = make(map[int]chan rpcMessage)
	c.docs = make(map[string]int)
	c.root = ""
	cmd := c.cmd
	c.cmd = nil
	c.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}
	return nil
}

// CloseServer asks the server to exit and then closes the connection.
func (c *LSPClient) CloseServer() error {
	_ = c.notify("exit", nil)
	return c.Close()
}

// Timeouts keep a silent server from blocking a Wails call (and with it the UI)
// forever. initialize gets its own, longer deadline because jdtls imports the
// Maven/Gradle model before answering.
const (
	defaultRequestTimeout    = 20 * time.Second
	initializeRequestTimeout = 3 * time.Minute
)

// sendRequest sends a JSON-RPC request and waits for its response.
func (c *LSPClient) sendRequest(method string, params interface{}) (json.RawMessage, error) {
	return c.sendRequestTimeout(method, params, defaultRequestTimeout)
}

// sendRequestTimeout is sendRequest with an explicit deadline. Every exit path
// drops the pending entry, and a timeout also asks the server to cancel, so a
// slow request cannot leave an unanswerable id behind.
func (c *LSPClient) sendRequestTimeout(method string, params interface{}, timeout time.Duration) (json.RawMessage, error) {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	ch := make(chan rpcMessage, 1)
	c.pending[id] = ch
	c.mu.Unlock()

	drop := func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}

	req := map[string]interface{}{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	if err := c.writeMessage(req); err != nil {
		drop()
		return nil, err
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case msg := <-ch:
		if len(msg.Error) > 0 && string(msg.Error) != "null" {
			return nil, fmt.Errorf("LSP %s failed: %s", method, string(msg.Error))
		}
		return msg.Result, nil
	case <-timer.C:
		drop()
		_ = c.notify("$/cancelRequest", map[string]interface{}{"id": id})
		return nil, fmt.Errorf("LSP %s timed out after %s", method, timeout)
	case <-c.done:
		drop()
		return nil, fmt.Errorf("LSP %s failed: language server connection closed", method)
	case <-c.ctx.Done():
		drop()
		return nil, fmt.Errorf("LSP %s cancelled: %v", method, c.ctx.Err())
	}
}

// notify sends a JSON-RPC notification (no response expected).
func (c *LSPClient) notify(method string, params interface{}) error {
	msg := map[string]interface{}{"jsonrpc": "2.0", "method": method}
	if params != nil {
		msg["params"] = params
	}
	return c.writeMessage(msg)
}

// writeMessage frames and sends one JSON-RPC message.
func (c *LSPClient) writeMessage(msg interface{}) error {
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if c.writer == nil {
		return fmt.Errorf("LSP client not connected")
	}
	if _, err := fmt.Fprintf(c.writer, "Content-Length: %d\r\n\r\n", len(body)); err != nil {
		return err
	}
	if _, err := c.writer.Write(body); err != nil {
		return err
	}
	return c.writer.Flush()
}

// readLoop dispatches every incoming message until the stream ends.
func (c *LSPClient) readLoop() {
	defer close(c.done)
	c.mu.Lock()
	reader := c.reader
	c.mu.Unlock()
	for {
		body, err := readLSPBody(reader)
		if err != nil {
			c.mu.Lock()
			if err != io.EOF {
				c.err = err
			}
			c.mu.Unlock()
			return
		}
		var msg rpcMessage
		if err := json.Unmarshal(body, &msg); err != nil {
			continue
		}
		if msg.Method != "" {
			c.handleServerMessage(msg)
			continue
		}
		var id int
		if err := json.Unmarshal(msg.ID, &id); err != nil {
			continue
		}
		c.mu.Lock()
		ch := c.pending[id]
		delete(c.pending, id)
		c.mu.Unlock()
		if ch != nil {
			ch <- msg
		}
	}
}

// handleServerMessage routes server notifications we care about and answers
// server-initiated requests. Requests (messages carrying an id) must always get
// a reply: jdtls asks for workspace/configuration and dynamic capability
// registration while starting, and silently dropping them leaves it waiting and
// quietly disables features.
func (c *LSPClient) handleServerMessage(msg rpcMessage) {
	if len(msg.ID) > 0 && string(msg.ID) != "null" {
		c.handleServerRequest(msg)
		return
	}
	switch msg.Method {
	case "textDocument/publishDiagnostics":
		var p struct {
			URI         string            `json:"uri"`
			Version     int               `json:"version"`
			Diagnostics []json.RawMessage `json:"diagnostics"`
		}
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			return
		}
		c.mu.Lock()
		if c.rawDiags == nil {
			c.rawDiags = make(map[string][]json.RawMessage)
		}
		c.rawDiags[p.URI] = p.Diagnostics
		c.mu.Unlock()
		items := make([]DiagnosticItem, 0, len(p.Diagnostics))
		for _, raw := range p.Diagnostics {
			var d struct {
				Range struct {
					Start struct {
						Line      int `json:"line"`
						Character int `json:"character"`
					} `json:"start"`
				} `json:"range"`
				Severity int    `json:"severity"`
				Message  string `json:"message"`
			}
			if err := json.Unmarshal(raw, &d); err != nil {
				continue
			}
			items = append(items, DiagnosticItem{
				Message:  d.Message,
				Severity: severityKind(d.Severity),
				Line:     d.Range.Start.Line,
				Column:   d.Range.Start.Character,
			})
		}
		EmitDiagnosticsVersion(p.URI, p.Version, items)
	case "$/progress":
		// Work-done progress explains the silence while jdtls imports a build.
		var p struct {
			Value struct {
				Title      string `json:"title"`
				Message    string `json:"message"`
				Percentage int    `json:"percentage"`
			} `json:"value"`
		}
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			return
		}
		emitLSPProgress(p.Value.Title, p.Value.Message, p.Value.Percentage)
	case "language/status":
		// jdtls-specific: "ServiceReady", "Starting Java Language Server", ...
		var p struct {
			Message string `json:"message"`
		}
		if err := json.Unmarshal(msg.Params, &p); err != nil {
			return
		}
		emitLSPProgress("Java", p.Message, 0)
	}
}

// handleServerRequest answers a request initiated by the language server.
func (c *LSPClient) handleServerRequest(msg rpcMessage) {
	switch msg.Method {
	case "workspace/configuration":
		var p struct {
			Items []struct {
				Section string `json:"section"`
			} `json:"items"`
		}
		_ = json.Unmarshal(msg.Params, &p)
		// One null per requested section: we ship no custom settings, so the
		// server falls back to its defaults.
		values := make([]interface{}, len(p.Items))
		_ = c.reply(msg.ID, values)
	case "workspace/workspaceFolders":
		c.mu.Lock()
		root := c.root
		c.mu.Unlock()
		if root == "" {
			_ = c.reply(msg.ID, nil)
			return
		}
		_ = c.reply(msg.ID, []map[string]string{{"uri": fileURI(root), "name": filepath.Base(root)}})
	case "workspace/applyEdit":
		// A command-driven code action sends its edit this way. It goes through
		// the same journal as a client-initiated one, so the UI learns which
		// files changed and local history keeps the pre-image.
		var p struct {
			Edit *WorkspaceEdit `json:"edit"`
		}
		if err := json.Unmarshal(msg.Params, &p); err != nil || p.Edit == nil {
			_ = c.reply(msg.ID, map[string]interface{}{"applied": false, "failureReason": "invalid edit"})
			return
		}
		written, err := c.applyWorkspaceEdit(p.Edit)
		if err != nil {
			_ = c.reply(msg.ID, map[string]interface{}{"applied": false, "failureReason": err.Error()})
			return
		}
		// Nobody is waiting on this apply for a list of files, so announce them.
		emitFilesChanged(writtenPaths(written))
		_ = c.reply(msg.ID, map[string]interface{}{"applied": true})
	default:
		_ = c.reply(msg.ID, nil)
	}
}

// reply answers a server-initiated request, keeping its original id.
func (c *LSPClient) reply(id json.RawMessage, result interface{}) error {
	return c.writeMessage(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      id,
		"result":  result,
	})
}

// readLSPBody reads one Content-Length framed body.
func readLSPBody(r *bufio.Reader) ([]byte, error) {
	if r == nil {
		return nil, io.EOF
	}
	length := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		if strings.HasPrefix(line, "Content-Length:") {
			if _, err := fmt.Sscanf(strings.TrimSpace(strings.TrimPrefix(line, "Content-Length:")), "%d", &length); err != nil {
				return nil, fmt.Errorf("bad Content-Length %q: %w", line, err)
			}
		}
	}
	if length < 0 {
		return nil, fmt.Errorf("missing Content-Length header")
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

// fileURI converts a filesystem path to an LSP file URI.
func fileURI(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return "file://" + p
}

// ----- Document synchronization -----

// DidOpen announces a buffer. It is idempotent: announcing an already open
// document degrades into didChange so a second didOpen is never sent.
func (c *LSPClient) DidOpen(path, content string) error {
	uri := fileURI(path)
	c.mu.Lock()
	version, alreadyOpen := c.docs[uri]
	if !alreadyOpen {
		version = 1
		c.docs[uri] = version
	}
	c.mu.Unlock()
	if alreadyOpen {
		return c.DidChange(path, content)
	}
	return c.notify("textDocument/didOpen", map[string]interface{}{
		"textDocument": map[string]interface{}{
			"uri":        uri,
			"languageId": languageIDFor(path),
			"version":    version,
			"text":       content,
		},
	})
}

// DidChange pushes the whole buffer (full sync) with a monotonically growing
// version, which is what jdtls expects from a client that declares none of the
// incremental sync options.
func (c *LSPClient) DidChange(path, content string) error {
	uri := fileURI(path)
	c.mu.Lock()
	version := c.docs[uri] + 1
	c.docs[uri] = version
	c.mu.Unlock()
	if version <= 1 {
		return c.DidOpen(path, content)
	}
	return c.notify("textDocument/didChange", map[string]interface{}{
		"textDocument":   map[string]interface{}{"uri": uri, "version": version},
		"contentChanges": []map[string]string{{"text": content}},
	})
}

// DidSave reports that the buffer reached the disk.
func (c *LSPClient) DidSave(path, content string) error {
	params := map[string]interface{}{
		"textDocument": map[string]string{"uri": fileURI(path)},
	}
	if content != "" {
		params["text"] = content
	}
	return c.notify("textDocument/didSave", params)
}

// DidClose drops a buffer from the session and forgets its version.
func (c *LSPClient) DidClose(path string) error {
	uri := fileURI(path)
	c.mu.Lock()
	delete(c.docs, uri)
	c.mu.Unlock()
	return c.notify("textDocument/didClose", map[string]interface{}{
		"textDocument": map[string]string{"uri": uri},
	})
}

// ----- IDEService extensions using LSPClient -----

// completionKind maps the numeric LSP CompletionItemKind to a short label that
// fits the one-letter marker in the popup.
func completionKind(kind int) string {
	switch kind {
	case 1:
		return "Text"
	case 2:
		return "Method"
	case 3:
		return "Function"
	case 4:
		return "Constructor"
	case 5:
		return "Field"
	case 6:
		return "Variable"
	case 7:
		return "Class"
	case 8:
		return "Interface"
	case 9:
		return "Module"
	case 10:
		return "Property"
	case 11:
		return "Unit"
	case 12:
		return "Value"
	case 13:
		return "Enum"
	case 14:
		return "Keyword"
	case 15:
		return "Snippet"
	case 16:
		return "Color"
	case 17:
		return "File"
	case 18:
		return "Reference"
	case 19:
		return "Folder"
	case 20:
		return "EnumMember"
	case 21:
		return "Constant"
	case 22:
		return "Struct"
	case 23:
		return "Event"
	case 24:
		return "Operator"
	case 25:
		return "TypeParameter"
	default:
		return ""
	}
}

// rawCompletionItem is the wire shape; servers answer either CompletionItem[] or
// a CompletionList, and both carry the same per-item fields.
type rawCompletionItem struct {
	Label      string `json:"label"`
	Kind       int    `json:"kind"`
	Detail     string `json:"detail"`
	InsertText string `json:"insertText"`
	TextEdit   *struct {
		NewText string `json:"newText"`
	} `json:"textEdit"`
	LabelDetails *struct {
		Detail      string `json:"detail"`
		Description string `json:"description"`
	} `json:"labelDetails"`
	Deprecated bool  `json:"deprecated"`
	Tags       []int `json:"tags"`
	// additionalTextEdits carries the import line jdtls wants added for this
	// candidate; ignoring it is why a completed class stays unresolved.
	AdditionalTextEdits []WorkspaceEditEntry `json:"additionalTextEdits"`
}

// sendCompletion forwards a textDocument/completion request and flattens the
// reply into insertable items. Snippets are not requested (the capability says
// snippetSupport:false), so InsertText is plain text.
func (s *IDEService) sendCompletion(path string, line, col int) ([]CompletionItem, error) {
	if s.lspClient == nil {
		return nil, fmt.Errorf("LSP not started")
	}
	result, err := s.lspClient.sendRequest("textDocument/completion", map[string]interface{}{
		"textDocument": map[string]interface{}{
			"uri": fileURI(path),
		},
		"position": map[string]interface{}{
			"line":      line,
			"character": col,
		},
		"context": map[string]interface{}{
			"triggerKind": 1,
		},
	})
	if err != nil {
		return nil, err
	}
	if len(result) == 0 || string(result) == "null" {
		return nil, nil
	}
	var raw []rawCompletionItem
	if err := json.Unmarshal(result, &raw); err != nil {
		var list struct {
			Items []rawCompletionItem `json:"items"`
		}
		if err := json.Unmarshal(result, &list); err != nil {
			return nil, err
		}
		raw = list.Items
	}
	const maxCompletions = 300
	out := make([]CompletionItem, 0, len(raw))
	for _, item := range raw {
		if item.Label == "" {
			continue
		}
		insert := item.InsertText
		if item.TextEdit != nil && item.TextEdit.NewText != "" {
			insert = item.TextEdit.NewText
		}
		if insert == "" {
			insert = item.Label
		}
		detail, container := item.Detail, ""
		if item.LabelDetails != nil {
			if detail == "" {
				detail = item.LabelDetails.Detail
			}
			container = item.LabelDetails.Description
		}
		out = append(out, CompletionItem{
			Label:      item.Label,
			Kind:       completionKind(item.Kind),
			Detail:     detail,
			Container:  container,
			InsertText: insert,
			Deprecated: item.Deprecated || len(item.Tags) > 0 && item.Tags[0] == 1,
			ExtraEdits: item.AdditionalTextEdits,
		})
		if len(out) >= maxCompletions {
			break
		}
	}
	return out, nil
}

// Completion lists candidates for the caret, for Ctrl+Space in the editor.
func (s *IDEService) Completion(path string, line, col int) ([]CompletionItem, error) {
	return s.sendCompletion(path, line, col)
}

// sendHover forwards a textDocument/hover request.
func (s *IDEService) sendHover(path string, line, col int) (string, error) {
	if s.lspClient == nil {
		return "", fmt.Errorf("LSP not started")
	}
	result, err := s.lspClient.sendRequest("textDocument/hover", map[string]interface{}{
		"textDocument": map[string]interface{}{
			"uri": fileURI(path),
		},
		"position": map[string]interface{}{
			"line":      line,
			"character": col,
		},
	})
	if err != nil {
		return "", err
	}
	// Hover content is either a bare string, {contents: ...} or an array.
	var direct string
	if err := json.Unmarshal(result, &direct); err == nil {
		return direct, nil
	}
	var obj struct {
		Contents json.RawMessage `json:"contents"`
	}
	if err := json.Unmarshal(result, &obj); err != nil {
		return "", nil
	}
	if err := json.Unmarshal(obj.Contents, &direct); err == nil {
		return direct, nil
	}
	var markup struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(obj.Contents, &markup); err == nil {
		return markup.Value, nil
	}
	return "", nil
}

// Hover returns the server's documentation for the symbol at a position. It is
// exported so the frontend can render it in an editor tooltip.
func (s *IDEService) Hover(path string, line, col int) (string, error) {
	return s.sendHover(path, line, col)
}

// Location is one jump target reported by the language server, normalized to a
// filesystem path and 0-based coordinates.
type Location struct {
	Path   string `json:"path"`
	Line   int    `json:"line"`
	Column int    `json:"column"`
	// Preview is the trimmed source line, filled for usages only.
	Preview string `json:"preview"`
}

// Definition asks where the symbol at a position is declared. jdtls answers
// with Location[], LocationLink[] or a single Location, so all shapes are read.
func (s *IDEService) Definition(path string, line, col int) ([]Location, error) {
	if s.lspClient == nil {
		return nil, fmt.Errorf("LSP not started")
	}
	result, err := s.lspClient.sendRequest("textDocument/definition", map[string]interface{}{
		"textDocument": map[string]interface{}{"uri": fileURI(path)},
		"position":     map[string]interface{}{"line": line, "character": col},
	})
	if err != nil {
		return nil, err
	}
	return parseLocations(result), nil
}

type lspPosition struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type lspRange struct {
	Start lspPosition `json:"start"`
}

type rawLocation struct {
	URI         string   `json:"uri"`
	Range       lspRange `json:"range"`
	TargetURI   string   `json:"targetUri"`
	TargetRange lspRange `json:"targetRange"`
}

// parseLocations accepts every definition result shape and keeps the order the
// server returned (the first target wins in the UI).
func parseLocations(result json.RawMessage) []Location {
	if len(result) == 0 || string(result) == "null" {
		return nil
	}
	var raw []rawLocation
	if err := json.Unmarshal(result, &raw); err != nil {
		var single rawLocation
		if err := json.Unmarshal(result, &single); err != nil {
			return nil
		}
		raw = []rawLocation{single}
	}
	out := make([]Location, 0, len(raw))
	for _, item := range raw {
		uri, rng := item.URI, item.Range
		if uri == "" {
			uri, rng = item.TargetURI, item.TargetRange
		}
		if uri == "" {
			continue
		}
		out = append(out, Location{
			Path:   pathFromURI(uri),
			Line:   rng.Start.Line,
			Column: rng.Start.Character,
		})
	}
	return out
}

// pathFromURI reverses fileURI, including Windows drive-letter forms.
func pathFromURI(uri string) string {
	p := strings.TrimPrefix(uri, "file://")
	if decoded, err := url.PathUnescape(p); err == nil {
		p = decoded
	}
	if len(p) > 2 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	return filepath.FromSlash(p)
}

// References asks where the symbol at a position is used, including its
// declaration when the language server honours the request.
func (s *IDEService) References(path string, line, col int, includeDeclaration bool) ([]Location, error) {
	if s.lspClient == nil {
		return nil, fmt.Errorf("LSP not started")
	}
	result, err := s.lspClient.sendRequest("textDocument/references", map[string]interface{}{
		"textDocument": map[string]interface{}{"uri": fileURI(path)},
		"position":     map[string]interface{}{"line": line, "character": col},
		"context":      map[string]interface{}{"includeDeclaration": includeDeclaration},
	})
	if err != nil {
		return nil, err
	}
	locations := parseLocations(result)
	fillPreviews(locations)
	return locations, nil
}

// fillPreviews reads each referenced file once and attaches the trimmed source
// line, so the usages list shows code instead of only a line number.
func fillPreviews(locations []Location) {
	cache := map[string][]string{}
	for index := range locations {
		loc := &locations[index]
		lines, ok := cache[loc.Path]
		if !ok {
			if data, err := os.ReadFile(loc.Path); err == nil {
				lines = strings.Split(string(data), "\n")
			}
			cache[loc.Path] = lines
		}
		if loc.Line < 0 || loc.Line >= len(lines) {
			continue
		}
		preview := strings.TrimSpace(lines[loc.Line])
		if runes := []rune(preview); len(runes) > 160 {
			preview = string(runes[:160]) + "…"
		}
		loc.Preview = preview
	}
}

// Symbol is one workspace/symbol hit: a declaration somewhere in the project,
// normalized to a filesystem path and 0-based coordinates.
type Symbol struct {
	Name      string `json:"name"`
	Kind      int    `json:"kind"`
	Container string `json:"container"`
	Path      string `json:"path"`
	Line      int    `json:"line"`
	Column    int    `json:"column"`
}

// WorkspaceSymbol searches declarations across the whole project. Servers may
// answer with SymbolInformation (location.range always set) or the newer
// WorkspaceSymbol shape (range optional), so both are accepted; hits without a
// location are dropped because there is nothing to open.
func (s *IDEService) WorkspaceSymbol(query string) ([]Symbol, error) {
	if s.lspClient == nil {
		return nil, fmt.Errorf("LSP not started")
	}
	result, err := s.lspClient.sendRequest("workspace/symbol", map[string]interface{}{
		"query": query,
	})
	if err != nil {
		return nil, err
	}
	if len(result) == 0 || string(result) == "null" {
		return nil, nil
	}
	var raw []struct {
		Name          string `json:"name"`
		Kind          int    `json:"kind"`
		ContainerName string `json:"containerName"`
		Location      struct {
			URI   string    `json:"uri"`
			Range *lspRange `json:"range"`
		} `json:"location"`
	}
	if err := json.Unmarshal(result, &raw); err != nil {
		return nil, err
	}
	const maxSymbols = 200
	out := make([]Symbol, 0, len(raw))
	for _, item := range raw {
		if item.Location.URI == "" {
			continue
		}
		symbol := Symbol{
			Name:      item.Name,
			Kind:      item.Kind,
			Container: item.ContainerName,
			Path:      pathFromURI(item.Location.URI),
		}
		if item.Location.Range != nil {
			symbol.Line = item.Location.Range.Start.Line
			symbol.Column = item.Location.Range.Start.Character
		}
		out = append(out, symbol)
		if len(out) >= maxSymbols {
			break
		}
	}
	return out, nil
}

// CodeActionKind represents the kind of code action.
type CodeActionKind string

const (
	QuickFix        CodeActionKind = "quickfix"
	Refactor        CodeActionKind = "refactor"
	RefactorExtract CodeActionKind = "refactor.extract"
	RefactorInline  CodeActionKind = "refactor.inline"
	SourceRename    CodeActionKind = "source.rename"
	SourceOrganize  CodeActionKind = "source.organizeImports"
)

// CodeAction represents a code action from the language server.
type CodeAction struct {
	Title   string         `json:"title"`
	Kind    CodeActionKind `json:"kind,omitempty"`
	From    string         `json:"from,omitempty"`
	To      string         `json:"to,omitempty"`
	Edit    *WorkspaceEdit `json:"edit,omitempty"`
	Command *Command       `json:"command,omitempty"`
	// Diagnostics go back to the server verbatim with the action: a quick fix is
	// resolved through the diagnostic it came from.
	Diagnostics []json.RawMessage `json:"diagnostics,omitempty"`
	// Data is the payload of a lazy action, filled in by codeAction/resolve.
	Data json.RawMessage `json:"data,omitempty"`
	// Disabled marks an action the server refuses to run (jdtls uses it when a
	// fix's prerequisite is missing); the reason explains why.
	Disabled *CodeActionDisabled `json:"disabled,omitempty"`
}

// CodeActionDisabled carries the server's reason for a disabled action.
type CodeActionDisabled struct {
	Reason string `json:"reason"`
}

// Command represents a command to execute.
type Command struct {
	Title     string `json:"title"`
	Command   string `json:"command"`
	Arguments []any  `json:"arguments,omitempty"`
}

// diagnosticsAt returns the diagnostics the server published for a line, as the
// server sent them, so they can be quoted back in a code action request.
func (c *LSPClient) diagnosticsAt(uri string, line int) []json.RawMessage {
	c.mu.Lock()
	published := c.rawDiags[uri]
	c.mu.Unlock()
	matched := make([]json.RawMessage, 0, 2)
	for _, raw := range published {
		var d struct {
			Range struct {
				Start struct {
					Line int `json:"line"`
				} `json:"start"`
				End struct {
					Line int `json:"line"`
				} `json:"end"`
			} `json:"range"`
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			continue
		}
		if line >= d.Range.Start.Line && line <= d.Range.End.Line {
			matched = append(matched, raw)
		}
	}
	return matched
}

// SendCodeAction forwards a textDocument/codeAction request for a range. A
// selection is the most useful range (refactors act on it); with no selection
// the caller sends the word under the caret, and the diagnostics published for
// that range ride along with the request.
func (s *IDEService) SendCodeAction(path string, startLine, startColumn, endLine, endColumn, triggerKind int) ([]CodeAction, error) {
	if s.lspClient == nil {
		return nil, fmt.Errorf("LSP not started")
	}
	rng := EditRange{
		Start: EditPosition{Line: startLine, Character: startColumn},
		End:   EditPosition{Line: endLine, Character: endColumn},
	}
	return s.lspClient.codeActions(path, rng, triggerKind, nil)
}

// codeActions is the shared request behind the code-action menu, optimize
// imports and the tests. Diagnostics are quoted back for every line the range
// touches: jdtls resolves a quick fix through the diagnostic data it published,
// and a context without it comes back empty.
func (c *LSPClient) codeActions(path string, rng EditRange, triggerKind int, only []string) ([]CodeAction, error) {
	uri := fileURI(path)
	diagnostics := make([]json.RawMessage, 0, 2)
	for line := rng.Start.Line; line <= rng.End.Line; line++ {
		diagnostics = append(diagnostics, c.diagnosticsAt(uri, line)...)
	}
	context := map[string]interface{}{
		"triggerKind": triggerKind,
		// Required by the spec, and jdtls dereferences it without a nil
		// check: leaving it out fails the whole request with an NPE.
		"diagnostics": diagnostics,
	}
	if len(only) > 0 {
		context["only"] = only
	}
	result, err := c.sendRequest("textDocument/codeAction", map[string]interface{}{
		"textDocument": map[string]interface{}{"uri": uri},
		"range": map[string]interface{}{
			"start": map[string]int{"line": rng.Start.Line, "character": rng.Start.Character},
			"end":   map[string]int{"line": rng.End.Line, "character": rng.End.Character},
		},
		"context": context,
	})
	if err != nil {
		return nil, err
	}
	// The spec allows either a bare CodeAction[] or a CodeActionList; jdtls
	// answers with the array, so both shapes have to be accepted.
	var actions []CodeAction
	if err := json.Unmarshal(result, &actions); err == nil {
		return actions, nil
	}
	var list struct {
		Actions []CodeAction `json:"actions"`
	}
	if err := json.Unmarshal(result, &list); err != nil {
		return nil, err
	}
	return list.Actions, nil
}

// syncDocument tells the server an already open buffer now holds content. The
// version it sends is written back, so the next didChange keeps counting up
// from it instead of reusing a number the server has already seen (jdtls drops
// a document whose version goes backwards).
func (c *LSPClient) syncDocument(path, content string) error {
	uri := fileURI(path)
	c.mu.Lock()
	version, open := c.docs[uri]
	if !open {
		c.mu.Unlock()
		return nil
	}
	version += 1
	c.docs[uri] = version
	c.mu.Unlock()
	return c.notify("textDocument/didChange", map[string]interface{}{
		"textDocument":   map[string]interface{}{"uri": uri, "version": version},
		"contentChanges": []map[string]interface{}{{"text": content}},
	})
}
