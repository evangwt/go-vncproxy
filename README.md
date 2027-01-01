# go-vncproxy

[![Go Report Card](https://goreportcard.com/badge/github.com/evangwt/go-vncproxy)](https://goreportcard.com/report/github.com/evangwt/go-vncproxy)[![GitHub release](https://img.shields.io/github/release/evangwt/go-vncproxy.svg)](https://github.com/evangwt/go-vncproxy/releases/)

A tiny vnc websocket proxy written by golang supports [noVNC](https://github.com/novnc/noVNC) client.

# Feature

 * Token handler: like [websockify](https://github.com/novnc/websockify), you can customlize the token handler to access multiple vnc backends by a single proxy instance.
 * Authentication: it depends on your vnc servers, since the proxy just copy the stream of both clients and servers.
 * WebSocket adapters: keep the default `golang.org/x/net/websocket` path, or plug in another library such as `github.com/gorilla/websocket` or `github.com/coder/websocket`.

# Usage

## Basic Usage (Backward Compatible)

```go
package main

import (
	"net/http"

	"github.com/evangwt/go-vncproxy"

	"github.com/gin-gonic/gin"
	"golang.org/x/net/websocket"
)

func main() {
	r := gin.Default()

	vncProxy := NewVNCProxy()
	r.GET("/ws", func(ctx *gin.Context) {
		h := websocket.Handler(vncProxy.ServeWS)
		h.ServeHTTP(ctx.Writer, ctx.Request)
	})

	if err := r.Run(); err != nil {
		panic(err)
	}
}

func NewVNCProxy() *vncproxy.Proxy {
	return vncproxy.New(&vncproxy.Config{
		LogLevel: vncproxy.DebugLevel,
		TokenHandler: func(r *http.Request) (addr string, err error) {
			// validate token and get forward vnc addr
			// ...
			addr = ":5901"
			return
		},
	})
}
```

The same proxy can also be mounted as a standard `http.Handler`:

```go
r.GET("/ws", gin.WrapH(vncProxy.HTTPHandler()))
```

## Using another WebSocket library

`go-vncproxy` does not depend on Gorilla, coder/websocket, or Gin. Implement `WebSocketAdapter` for the connection type you already use, then either:

1. Pass an already upgraded connection to `ServeWSAdapter`, or
2. Set `Config.Upgrader` and serve `HTTPHandler`.

`WebSocketAdapter` is a binary byte stream:

```go
type WebSocketAdapter interface {
	io.ReadWriteCloser
	RemoteAddr() net.Addr
	Request() *http.Request
}
```

Adapter requirements:

- `Read` must accept both binary and text frames and return payload bytes.
- If a frame is larger than the caller buffer, leftover bytes must be returned by later `Read` calls. `MessageReader` does this for message-oriented APIs.
- `Write` must send binary frames. noVNC speaks a byte stream over binary WebSocket messages.
- One goroutine may `Read` while another `Write`s. `Close` must unblock both and should be safe to call more than once.
- `Request` should return the original HTTP request so `TokenHandler` can read the token, headers, and context. When that context is cancelled, the proxy closes the adapter.

### github.com/gorilla/websocket

```go
package main

import (
	"io"
	"net"
	"net/http"

	"github.com/evangwt/go-vncproxy"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

type gorillaAdapter struct {
	conn *websocket.Conn
	req  *http.Request
	r    io.Reader
}

func (a *gorillaAdapter) Read(p []byte) (int, error) {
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

func (a *gorillaAdapter) Write(p []byte) (int, error) {
	if err := a.conn.WriteMessage(websocket.BinaryMessage, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (a *gorillaAdapter) Close() error { return a.conn.Close() }

func (a *gorillaAdapter) RemoteAddr() net.Addr { return a.conn.RemoteAddr() }

func (a *gorillaAdapter) Request() *http.Request { return a.req }

type gorillaUpgrader struct {
	upgrader websocket.Upgrader
}

func (u *gorillaUpgrader) Upgrade(w http.ResponseWriter, r *http.Request) (vncproxy.WebSocketAdapter, error) {
	conn, err := u.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return nil, err
	}
	return &gorillaAdapter{conn: conn, req: r}, nil
}

func main() {
	proxy := vncproxy.New(&vncproxy.Config{
		TokenHandler: func(r *http.Request) (string, error) {
			return ":5901", nil
		},
		Upgrader: &gorillaUpgrader{
			upgrader: websocket.Upgrader{
				CheckOrigin: func(r *http.Request) bool { return true },
			},
		},
	})

	r := gin.Default()
	r.GET("/ws", gin.WrapH(proxy.HTTPHandler()))
	if err := r.Run(); err != nil {
		panic(err)
	}
}
```

You can also upgrade in the Gin handler and call `ServeWSAdapter` directly:

```go
r.GET("/ws", func(c *gin.Context) {
	conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	proxy.ServeWSAdapter(&gorillaAdapter{conn: conn, req: c.Request})
})
```

### github.com/coder/websocket

```go
package main

import (
	"context"
	"io"
	"net"
	"net/http"

	"github.com/coder/websocket"
	"github.com/evangwt/go-vncproxy"
	"github.com/gin-gonic/gin"
)

type coderAdapter struct {
	conn *websocket.Conn
	req  *http.Request
	ctx  context.Context
	r    io.Reader
}

func (a *coderAdapter) Read(p []byte) (int, error) {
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

func (a *coderAdapter) Write(p []byte) (int, error) {
	if err := a.conn.Write(a.ctx, websocket.MessageBinary, p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (a *coderAdapter) Close() error {
	return a.conn.Close(websocket.StatusNormalClosure, "")
}

func (a *coderAdapter) RemoteAddr() net.Addr {
	if a.req == nil {
		return nil
	}
	addr, err := net.ResolveTCPAddr("tcp", a.req.RemoteAddr)
	if err != nil {
		return stringAddr(a.req.RemoteAddr)
	}
	return addr
}

func (a *coderAdapter) Request() *http.Request { return a.req }

type stringAddr string

func (a stringAddr) Network() string { return "tcp" }
func (a stringAddr) String() string  { return string(a) }

type coderUpgrader struct{}

func (u *coderUpgrader) Upgrade(w http.ResponseWriter, r *http.Request) (vncproxy.WebSocketAdapter, error) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return nil, err
	}
	// noVNC messages can exceed coder/websocket's 32KiB default read limit.
	conn.SetReadLimit(-1)
	return &coderAdapter{conn: conn, req: r, ctx: r.Context()}, nil
}

func main() {
	proxy := vncproxy.New(&vncproxy.Config{
		TokenHandler: func(r *http.Request) (string, error) {
			return ":5901", nil
		},
		Upgrader: &coderUpgrader{},
	})

	r := gin.Default()
	r.GET("/ws", gin.WrapH(proxy.HTTPHandler()))
	if err := r.Run(); err != nil {
		panic(err)
	}
}
```

Runnable copies of these adapters live in [`example/gorilla`](example/gorilla) and [`example/coder`](example/coder).
