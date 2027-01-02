package vncproxy

import (
	"net"
	"net/http"
	"sync"

	"golang.org/x/net/websocket"
)

// NetWebSocketAdapter adapts golang.org/x/net/websocket.Conn to WebSocketAdapter.
type NetWebSocketAdapter struct {
	conn      *websocket.Conn
	closeOnce sync.Once
	closeErr  error
}

// NewNetWebSocketAdapter wraps conn and switches it to binary frames.
func NewNetWebSocketAdapter(conn *websocket.Conn) *NetWebSocketAdapter {
	if conn != nil {
		conn.PayloadType = websocket.BinaryFrame
	}
	return &NetWebSocketAdapter{conn: conn}
}

func (a *NetWebSocketAdapter) Read(p []byte) (int, error)  { return a.conn.Read(p) }
func (a *NetWebSocketAdapter) Write(p []byte) (int, error) { return a.conn.Write(p) }

func (a *NetWebSocketAdapter) Close() error {
	if a.conn == nil {
		return nil
	}
	a.closeOnce.Do(func() { a.closeErr = a.conn.Close() })
	return a.closeErr
}

func (a *NetWebSocketAdapter) RemoteAddr() net.Addr {
	if a.conn == nil {
		return nil
	}
	return a.conn.RemoteAddr()
}

func (a *NetWebSocketAdapter) Request() *http.Request {
	if a.conn == nil {
		return nil
	}
	return a.conn.Request()
}
