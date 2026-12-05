package lspframe

import (
	"bufio"
	"bytes"
	"strconv"
	"strings"
	"testing"
)

// The framing rules in one place: byte-accurate lengths, tolerant header
// block, strict failure paths. The cmd-level tests (lsp_frame_test.go) pin the
// same behaviour through LSPClient; these pin the package itself.

func frame(payload string) string {
	return "Content-Length: " + strconv.Itoa(len(payload)) + "\r\n\r\n" + payload
}

func TestReadBody(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"simple", frame(`{"a":1}`), `{"a":1}`},
		{"multibyte is byte counted", frame(`{"m":"中文"}`), `{"m":"中文"}`},
		{"embedded CRLF is payload", frame("{\r\n\"a\":1\r\n}"), "{\r\n\"a\":1\r\n}"},
		{"extra headers ignored", "Content-Length: 2\r\nContent-Type: application/vscode-jsonrpc\r\n\r\n{}", "{}"},
		{"bare LF accepted", "Content-Length: 2\n\n{}", "{}"},
	}
	for _, c := range cases {
		body, err := ReadBody(bufio.NewReader(strings.NewReader(c.in)))
		if err != nil {
			t.Errorf("%s: ReadBody: %v", c.name, err)
			continue
		}
		if string(body) != c.want {
			t.Errorf("%s: body = %q, want %q", c.name, body, c.want)
		}
	}
}

func TestReadBodyFailures(t *testing.T) {
	cases := []struct{ name, in string }{
		{"missing Content-Length", "Content-Type: text/plain\r\n\r\n{}"},
		{"non-numeric length", "Content-Length: abc\r\n\r\n{}"},
		{"truncated body", "Content-Length: 10\r\n\r\n{}"},
	}
	for _, c := range cases {
		if _, err := ReadBody(bufio.NewReader(strings.NewReader(c.in))); err == nil {
			t.Errorf("%s: expected an error", c.name)
		}
	}
	if _, err := ReadBody(nil); err == nil {
		t.Error("nil reader: expected EOF, not a panic")
	}
}

func TestReadBodyConsecutiveFrames(t *testing.T) {
	r := bufio.NewReader(strings.NewReader(frame("{}") + frame(`{"a":1}`)))
	for _, want := range []string{"{}", `{"a":1}`} {
		body, err := ReadBody(r)
		if err != nil {
			t.Fatalf("frame: %v", err)
		}
		if string(body) != want {
			t.Fatalf("body = %q, want %q", body, want)
		}
	}
}

func TestWriteFrameRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	payload := []byte(`{"method":"x","params":{"s":"中文"}}`)
	if err := WriteFrame(&buf, payload); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	if !strings.HasPrefix(buf.String(), "Content-Length: ") || !strings.Contains(buf.String(), "\r\n\r\n") {
		t.Fatalf("frame malformed: %q", buf.String())
	}
	body, err := ReadBody(bufio.NewReader(strings.NewReader(buf.String())))
	if err != nil {
		t.Fatalf("round trip: %v", err)
	}
	if !bytes.Equal(body, payload) {
		t.Fatalf("round trip body = %q, want %q", body, payload)
	}
}
