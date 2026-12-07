package mcpserver

import "strings"

// sensitiveNames are file basenames (lower-cased) whose paths must never
// appear in MCP tool output. This is the B1 security boundary from the
// implementation plan: the tools are read-only for the project index and
// diagnostics, and credentials never cross the stdio boundary.
var sensitiveNames = []string{
	"keyring.bin",
	"connections.json",
	".env",
}

// sensitivePrefixes are path segments that mark credential-like content even
// when the exact basename differs.
var sensitivePrefixes = []string{
	"token",
	"credential",
	"secret",
}

// isSensitivePath reports whether a file path refers to (or lives under) a
// credential-class location. Matching is case-insensitive and applies to every
// path separator style.
func isSensitivePath(p string) bool {
	normalised := strings.ToLower(strings.ReplaceAll(p, "\\", "/"))
	for _, name := range sensitiveNames {
		if strings.HasSuffix(normalised, "/"+name) || normalised == name {
			return true
		}
	}
	for _, prefix := range sensitivePrefixes {
		if strings.Contains(normalised, prefix) {
			return true
		}
	}
	return false
}

// FilterPaths removes sensitive paths from a list, preserving order.
func FilterPaths(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if !isSensitivePath(p) {
			out = append(out, p)
		}
	}
	return out
}

// RedactText scrubs sensitive path references out of arbitrary tool output
// (diagnostics carry URIs, so a defensive sweep runs on every text payload).
func RedactText(text string) string {
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	redacted := false
	for _, line := range lines {
		if isSensitivePath(line) {
			kept = append(kept, "[redacted sensitive path]")
			redacted = true
			continue
		}
		kept = append(kept, line)
	}
	if redacted {
		return strings.Join(kept, "\n")
	}
	return text
}
