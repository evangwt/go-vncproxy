# go-vncproxy

[![Go Report Card](https://goreportcard.com/badge/github.com/evangwt/go-vncproxy)](https://goreportcard.com/report/github.com/evangwt/go-vncproxy)[![GitHub release](https://img.shields.io/github/release/evangwt/go-vncproxy.svg)](https://github.com/evangwt/go-vncproxy/releases/)

A tiny vnc websocket proxy written by golang supports [noVNC](https://github.com/novnc/noVNC) client.

For a complete noVNC example, see [`evangwt/go-vncproxy-web`](https://github.com/evangwt/go-vncproxy-web).

# Feature

 * Token handler: like [websockify](https://github.com/novnc/websockify), you can customlize the token handler to access multiple vnc backends by a single proxy instance.
 * Authentication: it depends on your vnc servers, since the proxy just copy the stream of both clients and servers.
 * WebSocket adapters: use the default `golang.org/x/net/websocket` path, or plug in another library such as `github.com/gorilla/websocket` or `github.com/coder/websocket`.

# Usage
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

The same proxy can be mounted as a standard handler:

```go
http.Handle("/ws", vncProxy.HTTPHandler())
r.GET("/ws", gin.WrapH(vncProxy.HTTPHandler()))
```

Runnable HTTP server examples:

- [`example/nethttp`](example/nethttp): standard library `net/http`
- [`example/gin`](example/gin): Gin
- [`example/echo`](example/echo): Echo
- [`example/chi`](example/chi): Chi

Fiber is omitted because it is built on fasthttp rather than `net/http`, so `HTTPHandler` cannot be mounted directly.

## Companion Web Example (Recommended)

[`evangwt/go-vncproxy-web`](https://github.com/evangwt/go-vncproxy-web) is a lightweight, ready-to-use standalone web VNC console with multi-host management, one-time token authentication, and a built-in RFB 3.8 demo. Run it as a single binary or with Docker Compose.

# Custom WebSocket libraries

`go-vncproxy` does not depend on Gorilla, coder/websocket, or Gin. Implement `WebSocketAdapter` for the connection you already have, then either call `ServeWSAdapter` or set `Config.Upgrader` and serve `HTTPHandler`.

```go
type WebSocketAdapter interface {
	io.ReadWriteCloser
	RemoteAddr() net.Addr
	Request() *http.Request
}
```

- `Read` accepts binary and text frames and returns leftover payload on later calls. `MessageReader` helps message-oriented APIs do this.
- `Write` sends binary frames.
- One goroutine may read while another writes. `Close` unblocks both and may be called more than once.
- `Request` should be the original HTTP request so `TokenHandler` can read the token and context.

Working adapters:

- [`example/gorilla`](example/gorilla)
- [`example/coder`](example/coder)

A Gin handler can also upgrade with its own library and pass the adapter to the proxy:

```go
r.GET("/ws", func(c *gin.Context) {
	conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	adapter := gorilla.NewAdapter(conn, c.Request)
	defer adapter.Close()
	proxy.ServeWSAdapter(adapter)
})
```
