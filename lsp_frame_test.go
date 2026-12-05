package main

import (
	"bufio"
	"bytes"
	"strconv"
	"strings"
	"testing"
)

// Characterization tests for the LSP wire framing. P6-D07 named this as the
// one part of lspclient.go that is pure transport and could be lifted out, so
// its behaviour is pinned here first: header parsing, CRLF handling, extra
// headers, byte-accurate bodies (multibyte and embedded CRLF) and the failure
// paths that must not silently truncate a message.

func TestReadLSPBodySimple(t *testing.T) {
	in := "Content-Length: 2\r\n\r\n{}"
	body, err := readLSPBody(bufio.NewReader(strings.NewReader(in)))
	if err != nil {
		t.Fatalf("readLSPBody: %v", err)
	}
	if string(body) != "{}" {
		t.Fatalf("body = %q, want {}", body)
	}
}

func TestReadLSPBodyIsByteAccurateForMultibyte(t *testing.T) {
	// Content-Length counts BYTES, not runes: "涓枃" is 6 bytes / 2 runes.
	payload := `{"m":"涓枃"}`
	in := "Content-Length: " + strconv.Itoa(len(payload)) + "\r\n\r\n" + payload
	body, err := readLSPBody(bufio.NewReader(strings.NewReader(in)))
	if err != nil {
		t.Fatalf("readLSPBody: %v", err)
	}
	if string(body) != payload {
		t.Fatalf("body = %q, want %q", body, payload)
	}
}

func TestReadLSPBodyKeepsEmbeddedNewlines(t *testing.T) {
	// A body may contain CRLF sequences; they are payload, not framing.
	payload := "{\r\n\"a\":1\r\n}"
	in := "Content-Length: " + strconv.Itoa(len(payload)) + "\r\n\r\n" + payload
	body, err := readLSPBody(bufio.NewReader(strings.NewReader(in)))
	if err != nil {
		t.Fatalf("readLSPBody: %v", err)
	}
	if string(body) != payload {
		t.Fatalf("body = %q, want %q", body, payload)
	}
}

func TestReadLSPBodyToleratesExtraHeaders(t *testing.T) {
	// Servers may send Content-Type alongside Content-Length.
	in := "Content-Length: 2\r\nContent-Type: application/vscode-jsonrpc; charset=utf-8\r\n\r\n{}"
	body, err := readLSPBody(bufio.NewReader(strings.NewReader(in)))
	if err != nil {
		t.Fatalf("readLSPBody: %v", err)
	}
	if string(body) != "{}" {
		t.Fatalf("body = %q", body)
	}
}

func TestReadLSPBodyAcceptsBareLF(t *testing.T) {
	// Some peers use bare LF line endings; the reader trims both.
	in := "Content-Length: 2\n\n{}"
	body, err := readLSPBody(bufio.NewReader(strings.NewReader(in)))
	if err != nil {
		t.Fatalf("readLSPBody: %v", err)
	}
	if string(body) != "{}" {
		t.Fatalf("body = %q", body)
	}
}

func TestReadLSPBodyMissingContentLengthFails(t *testing.T) {
	in := "Content-Type: text/plain\r\n\r\n{}"
	if _, err := readLSPBody(bufio.NewReader(strings.NewReader(in))); err == nil {
		t.Fatal("a message without Content-Length must fail, not guess a length")
	}
}

func TestReadLSPBodyBadContentLengthFails(t *testing.T) {
	in := "Content-Length: abc\r\n\r\n{}"
	if _, err := readLSPBody(bufio.NewReader(strings.NewReader(in))); err == nil {
		t.Fatal("a non-numeric Content-Length must fail")
	}
}

func TestReadLSPBodyTruncatedBodyFails(t *testing.T) {
	// The header promises 10 bytes but the stream ends early: a partial
	// message must be an error, never a silently short body.
	in := "Content-Length: 10\r\n\r\n{}"
	if _, err := readLSPBody(bufio.NewReader(strings.NewReader(in))); err == nil {
		t.Fatal("a truncated body must fail")
	}
}

func TestReadLSPBodyNilReaderReturnsEOF(t *testing.T) {
	if _, err := readLSPBody(nil); err == nil {
		t.Fatal("a nil reader must report EOF rather than panic")
	}
}

func TestReadLSPBodyReadsConsecutiveMessages(t *testing.T) {
	// Two messages back to back: the reader must consume exactly one frame.
	in := "Content-Length: 2\r\n\r\n{}" + "Content-Length: 7\r\n\r\n" + `{"a":1}`
	r := bufio.NewReader(strings.NewReader(in))
	first, err := readLSPBody(r)
	if err != nil {
		t.Fatalf("first frame: %v", err)
	}
	if string(first) != "{}" {
		t.Fatalf("first = %q", first)
	}
	second, err := readLSPBody(r)
	if err != nil {
		t.Fatalf("second frame: %v", err)
	}
	if string(second) != `{"a":1}` {
		t.Fatalf("second = %q", second)
	}
}

func TestWriteMessageFramesWithContentLength(t *testing.T) {
	var buf bytes.Buffer
	client := &LSPClient{}
	client.reader = bufio.NewReader(&buf)
	client.writer = bufio.NewWriter(&buf)
	if err := client.writeMessage(map[string]interface{}{"jsonrpc": "2.0", "method": "x"}); err != nil {
		t.Fatalf("writeMessage: %v", err)
	}
	out := buf.String()
	if !strings.HasPrefix(out, "Content-Length: ") {
		t.Fatalf("frame does not start with a Content-Length header: %q", out)
	}
	if !strings.Contains(out, "\r\n\r\n") {
		t.Fatalf("frame is missing the CRLFCRLF separator: %q", out)
	}
	// The frame must be readable by the reader side, which is the only thing
	// that makes the pair trustworthy.
	body, err := readLSPBody(bufio.NewReader(strings.NewReader(out)))
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	if !strings.Contains(string(body), `"method":"x"`) {
		t.Fatalf("round trip body = %q", body)
	}
}

func TestWriteMessageWithoutConnectionFails(t *testing.T) {
	client := &LSPClient{}
	if err := client.writeMessage(map[string]interface{}{"jsonrpc": "2.0"}); err == nil {
		t.Fatal("writing without a connection must fail rather than panic")
	}
}
