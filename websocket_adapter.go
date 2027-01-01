package vncproxy

import (
	"io"
	"net"
	"net/http"
)

// WebSocketAdapter is a WebSocket connection presented as a binary byte stream.
// Read must accept binary and text frames and return leftover payload on later
// calls. Write must send binary frames. Read and Write may run concurrently.
// Close must unblock both and may be called more than once.
type WebSocketAdapter interface {
	io.ReadWriteCloser
	RemoteAddr() net.Addr
	Request() *http.Request
}

// WebSocketUpgrader upgrades an HTTP request to a WebSocketAdapter.
// On failure it should write the HTTP error response and return a non-nil error.
type WebSocketUpgrader interface {
	Upgrade(w http.ResponseWriter, r *http.Request) (WebSocketAdapter, error)
}

// MessageReader turns message payloads into a byte stream, keeping unread
// bytes when a payload is larger than the caller buffer.
type MessageReader struct {
	next    func() ([]byte, error)
	pending []byte
}

// NewMessageReader returns a stream reader that pulls payloads from next.
func NewMessageReader(next func() ([]byte, error)) *MessageReader {
	return &MessageReader{next: next}
}

func (r *MessageReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(r.pending) == 0 {
		msg, err := r.next()
		if err != nil {
			return 0, err
		}
		r.pending = msg
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

func adapterRemoteAddr(ws WebSocketAdapter) string {
	if ws == nil || ws.RemoteAddr() == nil {
		return ""
	}
	return ws.RemoteAddr().String()
}
