package main

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/evangwt/go-vncproxy"
	"github.com/gin-gonic/gin"
	"golang.org/x/net/websocket"
)

func TestGinLegacyServeWSRoute(t *testing.T) {
	backend := startEchoBackend(t)
	proxy := vncproxy.New(&vncproxy.Config{
		TokenHandler: func(r *http.Request) (string, error) {
			return backend, nil
		},
	})

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/ws", func(ctx *gin.Context) {
		h := websocket.Handler(proxy.ServeWS)
		h.ServeHTTP(ctx.Writer, ctx.Request)
	})

	server := httptest.NewServer(r)
	t.Cleanup(server.Close)
	assertWSEcho(t, server.URL+"/ws", patternedPayload(64*1024))
}

func TestGinHTTPHandlerRoute(t *testing.T) {
	backend := startEchoBackend(t)
	proxy := vncproxy.New(&vncproxy.Config{
		TokenHandler: func(r *http.Request) (string, error) {
			return backend, nil
		},
	})

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/ws", gin.WrapH(proxy.HTTPHandler()))

	server := httptest.NewServer(r)
	t.Cleanup(server.Close)
	assertWSEcho(t, server.URL+"/ws", patternedPayload(96*1024))
}

func TestGinServeWSAdapterRoute(t *testing.T) {
	backend := startEchoBackend(t)
	proxy := vncproxy.New(&vncproxy.Config{
		TokenHandler: func(r *http.Request) (string, error) {
			if r.URL.Query().Get("token") != "ok" {
				return "", io.ErrUnexpectedEOF
			}
			return backend, nil
		},
	})

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/ws", func(ctx *gin.Context) {
		websocket.Handler(func(ws *websocket.Conn) {
			proxy.ServeWSAdapter(vncproxy.NewNetWebSocketAdapter(ws))
		}).ServeHTTP(ctx.Writer, ctx.Request)
	})

	server := httptest.NewServer(r)
	t.Cleanup(server.Close)
	assertWSEcho(t, server.URL+"/ws?token=ok", []byte("gin-adapter"))
}

func assertWSEcho(t *testing.T, httpURL string, payload []byte) {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(httpURL, "http")
	origin := httpURL
	if i := strings.Index(httpURL, "?"); i >= 0 {
		origin = httpURL[:i]
	}
	cfg, err := websocket.NewConfig(wsURL, origin)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	ws, err := websocket.DialConfig(cfg)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer ws.Close()
	ws.PayloadType = websocket.BinaryFrame

	if _, err := ws.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(ws, got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("payload mismatch")
	}
}

func patternedPayload(n int) []byte {
	buf := make([]byte, n)
	for i := range buf {
		buf[i] = byte(i)
	}
	return buf
}

func startEchoBackend(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen backend: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.Copy(c, c)
			}(conn)
		}
	}()
	return ln.Addr().String()
}
