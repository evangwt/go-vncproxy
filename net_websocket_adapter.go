package vncproxy

import (
	"net"
	"net/http"

	"golang.org/x/net/websocket"
)

// NetWebSocketAdapter adapts a golang.org/x/net/websocket.Conn to
// WebSocketAdapter. The underlying connection already exposes frames as a
// byte stream, including leftover frame data across Read calls.
type NetWebSocketAdapter struct {
	conn *websocket.Conn
}

// NewNetWebSocketAdapter wraps conn and switches it to binary frames.
func NewNetWebSocketAdapter(conn *websocket.Conn) *NetWebSocketAdapter {
	if conn != nil {
		conn.PayloadType = websocket.BinaryFrame
	}
	return &NetWebSocketAdapter{conn: conn}
}

// Read implements WebSocketAdapter.
func (a *NetWebSocketAdapter) Read(p []byte) (int, error) {
	return a.conn.Read(p)
}

// Write implements WebSocketAdapter.
func (a *NetWebSocketAdapter) Write(p []byte) (int, error) {
	return a.conn.Write(p)
}

// Close implements WebSocketAdapter.
func (a *NetWebSocketAdapter) Close() error {
	return a.conn.Close()
}

// RemoteAddr implements WebSocketAdapter.
func (a *NetWebSocketAdapter) RemoteAddr() net.Addr {
	if a.conn == nil {
		return nil
	}
	return a.conn.RemoteAddr()
}

// Request implements WebSocketAdapter.
func (a *NetWebSocketAdapter) Request() *http.Request {
	if a.conn == nil {
		return nil
	}
	return a.conn.Request()
}
