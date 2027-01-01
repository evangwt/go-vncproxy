package vncproxy

import (
	"io"
	"net"
	"net/http"
)

// WebSocketAdapter presents a WebSocket connection as a binary byte stream.
//
// Implementations must accept both binary and text frames on Read, expose the
// payload as a continuous stream (including leftover bytes when a frame is
// larger than the caller buffer), and send binary frames on Write.
//
// Read and Write may be called concurrently with each other. Close must
// unblock any in-flight Read or Write and should be safe to call more than once.
type WebSocketAdapter interface {
	io.ReadWriteCloser

	// RemoteAddr returns the remote network address of the client.
	// A nil value is treated as an unknown address.
	RemoteAddr() net.Addr

	// Request returns the HTTP request that initiated the WebSocket connection.
	// TokenHandler uses this request, including its context, query, and headers.
	Request() *http.Request
}

// WebSocketUpgrader upgrades an HTTP request to a WebSocket connection.
//
// Upgrade is called on the HTTP handler goroutine. On success it must return
// an adapter for the upgraded connection. The caller owns the adapter and will
// close it when the proxy session ends. If Upgrade fails, it should write any
// HTTP error response itself and return a non-nil error.
type WebSocketUpgrader interface {
	Upgrade(w http.ResponseWriter, r *http.Request) (WebSocketAdapter, error)
}

// MessageReader turns a sequence of WebSocket message payloads into a byte
// stream. It keeps unread payload bytes so callers can Read into buffers that
// are smaller than a single message.
//
// MessageReader is not safe for concurrent Read calls.
type MessageReader struct {
	next    func() ([]byte, error)
	pending []byte
}

// NewMessageReader returns a stream reader that pulls payloads from next.
// next should return the next binary or text message payload. Empty payloads
// are skipped. An error from next is returned to the reader.
func NewMessageReader(next func() ([]byte, error)) *MessageReader {
	return &MessageReader{next: next}
}

// Read implements io.Reader.
func (r *MessageReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(r.pending) == 0 {
		msg, err := r.next()
		if err != nil {
			return 0, err
		}
		if len(msg) == 0 {
			continue
		}
		r.pending = msg
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

func adapterRemoteAddr(ws WebSocketAdapter) string {
	if ws == nil {
		return ""
	}
	addr := ws.RemoteAddr()
	if addr == nil {
		return ""
	}
	return addr.String()
}
