// Package lspframe is the LSP wire framing: the Content-Length header block
// and the byte-exact body that follows it. It is pure transport — no process,
// no client state, no UI — and is the one piece of lspclient.go that
// DECISIONS-P6-2026-12-05 §P6-D07 named as a candidate for an independent
// package. It stays inside idea-editor (nothing is lifted to L3).
package lspframe

import (
	"bufio"
	"fmt"
	"io"
	"strings"
)

// ReadBody reads one Content-Length framed body. Header lines are consumed
// until the blank line; any header other than Content-Length is ignored
// (servers commonly send Content-Type). A missing or non-numeric
// Content-Length is an error rather than a guess, and a short body is an
// error rather than a silently truncated message.
func ReadBody(r *bufio.Reader) ([]byte, error) {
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

// WriteFrame writes one Content-Length header block followed by body. The
// caller owns flushing, so a request and a notification can share one flush.
func WriteFrame(w io.Writer, body []byte) error {
	if _, err := fmt.Fprintf(w, "Content-Length: %d\r\n\r\n", len(body)); err != nil {
		return err
	}
	_, err := w.Write(body)
	return err
}
