package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// ApplyCodeAction runs one action the code-action menu picked. It returns the
// files an inline edit wrote so the editor can adopt disk content directly.
//
// A code action carries either an inline edit (quick fixes, organize imports)
// or a command, where the server sends workspace/applyEdit back — jdtls uses
// both. A command's files therefore arrive as the "files:changed" event rather
// than in this return value.
func (s *IDEService) ApplyCodeAction(action CodeAction) ([]WrittenFile, error) {
	if s.lspClient == nil {
		return nil, fmt.Errorf("LSP not started")
	}
	// jdtls leaves some actions lazy: only a data field comes back, and the
	// edit or command is computed when the row is picked.
	resolved, err := s.resolveCodeAction(action)
	if err != nil {
		return nil, err
	}
	action = resolved
	files := []WrittenFile{}
	if action.Edit != nil {
		applied, err := s.lspClient.applyWorkspaceEdit(action.Edit)
		if err != nil {
			return applied, err
		}
		files = append(files, applied...)
	}
	if action.Command != nil && action.Command.Command != "" {
		if err := s.executeCommand(action.Command.Command, action.Command.Arguments); err != nil {
			return files, err
		}
	}
	return files, nil
}

// resolveCodeAction asks for the payload of an action the server sent without
// an edit or a command. Anything else is already complete and goes back as is.
func (s *IDEService) resolveCodeAction(action CodeAction) (CodeAction, error) {
	if action.Edit != nil || (action.Command != nil && action.Command.Command != "") || len(action.Data) == 0 {
		return action, nil
	}
	result, err := s.lspClient.sendRequest("codeAction/resolve", action)
	if err != nil {
		return action, err
	}
	var resolved CodeAction
	if err := json.Unmarshal(result, &resolved); err != nil {
		return action, err
	}
	if resolved.Edit == nil && resolved.Command == nil {
		return action, nil
	}
	return resolved, nil
}

func (s *IDEService) executeCommand(command string, arguments []any) error {
	if s.lspClient == nil {
		return fmt.Errorf("LSP not started")
	}
	if strings.TrimSpace(command) == "" {
		return nil
	}
	if arguments == nil {
		arguments = []any{}
	}
	_, err := s.lspClient.sendRequest("workspace/executeCommand", map[string]interface{}{
		"command":   command,
		"arguments": arguments,
	})
	return err
}

// OrganizeImports asks jdtls for its source.organizeImports action and applies
// it. It is offered both as a command and on save, so it has to work on a file
// nobody has selected anything in: the request covers the whole document.
func (s *IDEService) OrganizeImports(path string) ([]WrittenFile, error) {
	if s.lspClient == nil {
		return nil, fmt.Errorf("LSP not started")
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	lastLine := bytes.Count(content, []byte("\n"))
	actions, err := s.lspClient.codeActions(path, EditRange{
		Start: EditPosition{Line: 0, Character: 0},
		// The end of the document, whatever the trailing-newline style: the
		// server clamps a character past the end of its line, while a 0 here
		// would stop the range at the start of the last line.
		End: EditPosition{Line: lastLine, Character: maxEditCharacter},
	}, 1, []string{"source.organizeImports", "source.fixAll"})
	if err != nil {
		return nil, err
	}
	for _, action := range actions {
		if action.Edit == nil && action.Command == nil {
			continue
		}
		return s.ApplyCodeAction(action)
	}
	return nil, nil
}

// maxEditCharacter is a character offset no line reaches; together with a real
// line it names the end of the document in an LSP range.
const maxEditCharacter = 1 << 30

// RenameTarget is what prepareRename answered: whether the server will rename
// the symbol at a position, and the text a rename prompt should start from.
type RenameTarget struct {
	Allowed     bool   `json:"allowed"`
	Placeholder string `json:"placeholder,omitempty"`
}

// PrepareRename asks textDocument/prepareRename before the prompt is shown.
// jdtls answers null for a position it will not touch (whitespace, a comment, a
// package line), which is a better answer than failing after the user has typed
// a new name. A server that does not implement the request returns an error and
// the caller keeps its own guess.
func (s *IDEService) PrepareRename(path string, line, column int) (RenameTarget, error) {
	if s.lspClient == nil {
		return RenameTarget{}, fmt.Errorf("LSP not started")
	}
	result, err := s.lspClient.sendRequest("textDocument/prepareRename", map[string]interface{}{
		"textDocument": map[string]interface{}{"uri": fileURI(path)},
		"position":     map[string]interface{}{"line": line, "character": column},
	})
	if err != nil {
		return RenameTarget{}, err
	}
	if len(result) == 0 || string(result) == "null" {
		return RenameTarget{}, nil
	}
	var answer struct {
		Placeholder     string `json:"placeholder"`
		DefaultBehavior bool   `json:"defaultBehavior"`
	}
	if err := json.Unmarshal(result, &answer); err != nil {
		return RenameTarget{}, err
	}
	return RenameTarget{Allowed: true, Placeholder: answer.Placeholder}, nil
}

// FormatDocument asks the server for the whole-document formatting edits and
// applies them through the workspace-edit engine, so a format is snapshotted
// into local history and leaves no half-written file either.
func (s *IDEService) FormatDocument(path string) ([]WrittenFile, error) {
	if s.lspClient == nil {
		return nil, fmt.Errorf("LSP not started")
	}
	result, err := s.lspClient.sendRequest("textDocument/formatting", map[string]interface{}{
		"textDocument": map[string]interface{}{"uri": fileURI(path)},
		"options": map[string]interface{}{
			"tabSize":      4,
			"insertSpaces": true,
		},
	})
	if err != nil {
		return nil, err
	}
	var edits []WorkspaceEditEntry
	if len(result) > 0 && string(result) != "null" {
		if err := json.Unmarshal(result, &edits); err != nil {
			return nil, err
		}
	}
	if len(edits) == 0 {
		return nil, nil
	}
	uri := fileURI(path)
	return s.lspClient.applyWorkspaceEdit(&WorkspaceEdit{
		Changes: map[string][]WorkspaceEditEntry{uri: edits},
	})
}

// RenameSymbol forwards textDocument/rename and applies the resulting edit.
// jdtls answers with the whole refactor (every reference in every file), which
// is exactly the shape the workspace-edit engine already handles.
func (s *IDEService) RenameSymbol(path string, line, column int, newName string) ([]WrittenFile, error) {
	if s.lspClient == nil {
		return nil, fmt.Errorf("LSP not started")
	}
	name := strings.TrimSpace(newName)
	if name == "" {
		return nil, fmt.Errorf("the new name is empty")
	}
	if strings.ContainsAny(name, " \t\r\n") {
		return nil, fmt.Errorf("%q is not a valid Java identifier", name)
	}
	result, err := s.lspClient.sendRequest("textDocument/rename", map[string]interface{}{
		"textDocument": map[string]interface{}{"uri": fileURI(path)},
		"position":     map[string]interface{}{"line": line, "character": column},
		"newName":      name,
	})
	if err != nil {
		return nil, err
	}
	edit, err := decodeWorkspaceEdit(result)
	if err != nil {
		return nil, err
	}
	if edit == nil {
		return nil, fmt.Errorf("nothing to rename here")
	}
	return s.lspClient.applyWorkspaceEdit(edit)
}
