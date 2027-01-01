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

func TestGinRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	backend := startEchoBackend(t)
	proxy := vncproxy.New(&vncproxy.Config{
		TokenHandler: func(r *http.Request) (string, error) {
			if token := r.URL.Query().Get("token"); token != "" && token != "ok" {
				return "", io.ErrUnexpectedEOF
			}
			return backend, nil
		},
	})

	tests := []struct {
		name    string
		path    string
		payload []byte
		route   func(*gin.Engine)
	}{
		{"ServeWS", "/ws", patternedPayload(64 * 1024), func(r *gin.Engine) {
			r.GET("/ws", func(c *gin.Context) {
				websocket.Handler(proxy.ServeWS).ServeHTTP(c.Writer, c.Request)
			})
		}},
		{"HTTPHandler", "/ws", patternedPayload(96 * 1024), func(r *gin.Engine) {
			r.GET("/ws", gin.WrapH(proxy.HTTPHandler()))
		}},
		{"ServeWSAdapter", "/ws?token=ok", []byte("gin-adapter"), func(r *gin.Engine) {
			r.GET("/ws", func(c *gin.Context) {
				websocket.Handler(func(ws *websocket.Conn) {
					proxy.ServeWSAdapter(vncproxy.NewNetWebSocketAdapter(ws))
				}).ServeHTTP(c.Writer, c.Request)
			})
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := gin.New()
			tt.route(r)
			server := httptest.NewServer(r)
			t.Cleanup(server.Close)
			assertWSEcho(t, server.URL+tt.path, tt.payload)
		})
	}
}

func assertWSEcho(t *testing.T, httpURL string, payload []byte) {
	t.Helper()
	origin := httpURL
	if i := strings.Index(httpURL, "?"); i >= 0 {
		origin = httpURL[:i]
	}
	cfg, err := websocket.NewConfig("ws"+strings.TrimPrefix(httpURL, "http"), origin)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := websocket.DialConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ws.PayloadType = websocket.BinaryFrame

	if _, err := ws.Write(payload); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(ws, got); err != nil {
		t.Fatal(err)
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
		t.Fatal(err)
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
