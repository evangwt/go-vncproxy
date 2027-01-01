package gorilla

import (
	"io"
	"net"
	"net/http"
	"sync"

	"github.com/evangwt/go-vncproxy"
	"github.com/gorilla/websocket"
)

var (
	_ vncproxy.WebSocketAdapter  = (*Adapter)(nil)
	_ vncproxy.WebSocketUpgrader = (*Upgrader)(nil)
)

// Adapter wraps a gorilla/websocket connection as a vncproxy.WebSocketAdapter.
type Adapter struct {
	conn *websocket.Conn
	req  *http.Request
	r    io.Reader

	closeOnce sync.Once
	closeErr  error
}

// NewAdapter returns an adapter for an already upgraded Gorilla connection.
func NewAdapter(conn *websocket.Conn, req *http.Request) *Adapter {
	return &Adapter{conn: conn, req: req}
}

// Read implements vncproxy.WebSocketAdapter.
func (a *Adapter) Read(p []byte) (int, error) {
	for {
		if a.r == nil {
			_, r, err := a.conn.NextReader()
			if err != nil {
				return 0, err
			}
			a.r = r
		}
		n, err := a.r.Read(p)
		if err == io.EOF {
			a.r = nil
			if n > 0 {
				return n, nil
			}
			continue
		}
		return n, err
	}
}

// Write implements vncproxy.WebSocketAdapter.
func (a *Adapter) Write(p []byte) (int, error) {
	if err := a.conn.WriteMessage(websocket.BinaryMessage, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Close implements vncproxy.WebSocketAdapter.
func (a *Adapter) Close() error {
	a.closeOnce.Do(func() {
		a.closeErr = a.conn.Close()
	})
	return a.closeErr
}

// RemoteAddr implements vncproxy.WebSocketAdapter.
func (a *Adapter) RemoteAddr() net.Addr {
	return a.conn.RemoteAddr()
}

// Request implements vncproxy.WebSocketAdapter.
func (a *Adapter) Request() *http.Request {
	return a.req
}

// Upgrader upgrades HTTP requests with gorilla/websocket.
type Upgrader struct {
	Upgrader websocket.Upgrader
}

// Upgrade implements vncproxy.WebSocketUpgrader.
func (u *Upgrader) Upgrade(w http.ResponseWriter, r *http.Request) (vncproxy.WebSocketAdapter, error) {
	conn, err := u.Upgrader.Upgrade(w, r, nil)
	if err != nil {
		return nil, err
	}
	return NewAdapter(conn, r), nil
}
