package proxytest

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/evangwt/go-vncproxy"
	"golang.org/x/net/websocket"
)

func Proxy(t *testing.T) *vncproxy.Proxy {
	t.Helper()
	backend := echoBackend(t)
	return vncproxy.New(&vncproxy.Config{
		TokenHandler: func(*http.Request) (string, error) { return backend, nil },
	})
}

func AssertEcho(t *testing.T, httpURL string) {
	t.Helper()
	cfg, err := websocket.NewConfig("ws"+strings.TrimPrefix(httpURL, "http"), httpURL)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := websocket.DialConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ws.PayloadType = websocket.BinaryFrame

	payload := []byte("http-server-example")
	if _, err := ws.Write(payload); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(ws, got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("got %q, want %q", got, payload)
	}
}

func echoBackend(t *testing.T) string {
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
