package coder

import (
	"context"
	"io"
	"net"
	"net/http"
	"sync"

	"github.com/coder/websocket"
	"github.com/evangwt/go-vncproxy"
)

var (
	_ vncproxy.WebSocketAdapter  = (*Adapter)(nil)
	_ vncproxy.WebSocketUpgrader = (*Upgrader)(nil)
)

// Adapter wraps a coder/websocket connection as a vncproxy.WebSocketAdapter.
type Adapter struct {
	conn      *websocket.Conn
	req       *http.Request
	ctx       context.Context
	r         io.Reader
	closeOnce sync.Once
	closeErr  error
}

func NewAdapter(conn *websocket.Conn, req *http.Request) *Adapter {
	ctx := context.Background()
	if req != nil {
		ctx = req.Context()
	}
	if conn != nil {
		conn.SetReadLimit(-1) // noVNC frames often exceed the 32KiB default
	}
	return &Adapter{conn: conn, req: req, ctx: ctx}
}

func (a *Adapter) Read(p []byte) (int, error) {
	for {
		if a.r == nil {
			_, r, err := a.conn.Reader(a.ctx)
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

func (a *Adapter) Write(p []byte) (int, error) {
	if err := a.conn.Write(a.ctx, websocket.MessageBinary, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (a *Adapter) Close() error {
	a.closeOnce.Do(func() { a.closeErr = a.conn.CloseNow() })
	return a.closeErr
}

func (a *Adapter) RemoteAddr() net.Addr {
	if a.req == nil {
		return nil
	}
	return stringAddr(a.req.RemoteAddr)
}

func (a *Adapter) Request() *http.Request { return a.req }

type stringAddr string

func (a stringAddr) Network() string { return "tcp" }
func (a stringAddr) String() string  { return string(a) }

// Upgrader upgrades HTTP requests with coder/websocket.
type Upgrader struct {
	Options *websocket.AcceptOptions
}

func (u *Upgrader) Upgrade(w http.ResponseWriter, r *http.Request) (vncproxy.WebSocketAdapter, error) {
	conn, err := websocket.Accept(w, r, u.Options)
	if err != nil {
		return nil, err
	}
	return NewAdapter(conn, r), nil
}
