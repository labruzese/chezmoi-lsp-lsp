// Package jsonrpc implements the LSP base protocol: JSON-RPC 2.0 messages with
// Content-Length framing.
package jsonrpc

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
)

// Error codes used by this program.
const (
	MethodNotFound = -32601
	InternalError  = -32603
	RequestFailed  = -32803
)

// Error is a JSON-RPC error object.
type Error struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *Error) Error() string { return fmt.Sprintf("%s (%d)", e.Message, e.Code) }

// Message is a request, notification or response.
type Message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`

	// Raw is the message as received. If set, it is what gets written.
	Raw []byte `json:"-"`
}

// IsRequest reports whether m expects a response.
func (m *Message) IsRequest() bool { return m.Method != "" && len(m.ID) > 0 }

// IsResponse reports whether m answers a request.
func (m *Message) IsResponse() bool { return m.Method == "" }

// Marshal encodes v without escaping HTML characters.
func Marshal(v any) json.RawMessage {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		// Only values built by this program get here.
		panic(err)
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

// Request builds a request.
func Request(id json.RawMessage, method string, params any) *Message {
	return &Message{JSONRPC: "2.0", ID: id, Method: method, Params: Marshal(params)}
}

// Notification builds a notification.
func Notification(method string, params any) *Message {
	return &Message{JSONRPC: "2.0", Method: method, Params: Marshal(params)}
}

// Response builds a successful response.
func Response(id json.RawMessage, result any) *Message {
	return &Message{JSONRPC: "2.0", ID: id, Result: Marshal(result)}
}

// ErrorResponse builds a failed response.
func ErrorResponse(id json.RawMessage, code int, message string) *Message {
	return &Message{JSONRPC: "2.0", ID: id, Error: &Error{Code: code, Message: message}}
}

// Reader reads messages from a stream.
type Reader struct{ r *bufio.Reader }

// NewReader returns a Reader.
func NewReader(r io.Reader) *Reader { return &Reader{bufio.NewReaderSize(r, 64<<10)} }

// maxLength bounds a single message, so a corrupt header cannot exhaust memory.
const maxLength = 1 << 30

// Read returns the next message.
func (r *Reader) Read() (*Message, error) {
	length := -1
	for {
		line, err := r.r.ReadString('\n')
		if err != nil {
			if err == io.EOF && line != "" {
				err = io.ErrUnexpectedEOF
			}
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			if length < 0 {
				continue // stray blank line between messages
			}
			break
		}
		name, value, ok := strings.Cut(line, ":")
		if ok && strings.EqualFold(strings.TrimSpace(name), "Content-Length") {
			length, err = strconv.Atoi(strings.TrimSpace(value))
			if err != nil || length < 0 || length > maxLength {
				return nil, fmt.Errorf("invalid Content-Length %q", value)
			}
		}
	}
	raw := make([]byte, length)
	if _, err := io.ReadFull(r.r, raw); err != nil {
		return nil, err
	}
	m := &Message{Raw: raw}
	if err := json.Unmarshal(raw, m); err != nil {
		return nil, fmt.Errorf("invalid message: %w", err)
	}
	if string(m.ID) == "null" && m.Method != "" {
		m.ID = nil
	}
	return m, nil
}

// Writer writes messages from a queue, so that senders never block.
type Writer struct {
	mu     sync.Mutex
	cond   *sync.Cond
	queue  []*Message
	closed bool
	done   chan struct{}
}

// NewWriter starts a Writer. If w is an io.Closer it is closed after Close.
func NewWriter(w io.Writer) *Writer {
	q := &Writer{done: make(chan struct{})}
	q.cond = sync.NewCond(&q.mu)
	go q.run(w)
	return q
}

func (q *Writer) run(w io.Writer) {
	defer close(q.done)
	bw := bufio.NewWriterSize(w, 64<<10)
	failed := false
	for {
		q.mu.Lock()
		for len(q.queue) == 0 && !q.closed {
			q.cond.Wait()
		}
		batch, closed := q.queue, q.closed
		q.queue = nil
		q.mu.Unlock()
		for _, m := range batch {
			if failed {
				break
			}
			raw := m.Raw
			if raw == nil {
				raw = Marshal(m)
			}
			fmt.Fprintf(bw, "Content-Length: %d\r\n\r\n", len(raw))
			bw.Write(raw)
		}
		if !failed && bw.Flush() != nil {
			failed = true // the peer is gone; its reader will notice
		}
		if closed {
			if c, ok := w.(io.Closer); ok {
				c.Close()
			}
			return
		}
	}
}

// Send queues a message.
func (q *Writer) Send(m *Message) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.closed {
		q.queue = append(q.queue, m)
		q.cond.Signal()
	}
}

// Close stops the writer after the queued messages. It does not wait.
func (q *Writer) Close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed = true
	q.cond.Signal()
}

// Done is closed once everything has been written after Close.
func (q *Writer) Done() <-chan struct{} { return q.done }
