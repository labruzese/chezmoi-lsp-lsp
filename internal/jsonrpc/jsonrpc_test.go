package jsonrpc

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	var b bytes.Buffer
	w := NewWriter(&b)
	w.Send(Request(json.RawMessage(`1`), "a", map[string]any{"html": "<&>"}))
	w.Send(Response(json.RawMessage(`"x"`), nil))
	w.Send(ErrorResponse(json.RawMessage(`2`), MethodNotFound, "no"))
	w.Close()
	<-w.Done()
	if !strings.Contains(b.String(), `"<&>"`) || !strings.Contains(b.String(), `"result":null`) {
		t.Errorf("unexpected encoding: %s", b.String())
	}
	r := NewReader(&b)
	m, err := r.Read()
	if err != nil || !m.IsRequest() || m.Method != "a" {
		t.Fatalf("%+v %v", m, err)
	}
	if m, err = r.Read(); err != nil || !m.IsResponse() || string(m.Result) != "null" {
		t.Fatalf("%+v %v", m, err)
	}
	if m, err = r.Read(); err != nil || m.Error == nil || m.Error.Code != MethodNotFound {
		t.Fatalf("%+v %v", m, err)
	}
	if _, err = r.Read(); err != io.EOF {
		t.Fatal(err)
	}
}

func TestReadErrors(t *testing.T) {
	for _, in := range []string{"Content-Length: x\r\n\r\n", "Content-Length: 5\r\n\r\n{}", "Content-Length: 2\r\n\r\n[]", "Content-Le"} {
		if _, err := NewReader(strings.NewReader(in)).Read(); err == nil || err == io.EOF {
			t.Errorf("%q: got %v", in, err)
		}
	}
	m, err := NewReader(strings.NewReader("content-length: 14\r\nContent-Type: x\r\n\r\n{\"method\":\"a\"}")).Read()
	if err != nil || m.Method != "a" || m.IsRequest() {
		t.Errorf("%+v %v", m, err)
	}
}
