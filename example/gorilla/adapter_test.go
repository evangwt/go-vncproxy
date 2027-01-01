package gorilla

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/evangwt/go-vncproxy"
	"github.com/gorilla/websocket"
)

func TestGorillaAdapterProxy(t *testing.T) {
	backend := startEchoBackend(t)
	proxy := vncproxy.New(&vncproxy.Config{
		TokenHandler: func(r *http.Request) (string, error) {
			return backend, nil
		},
		Upgrader: &Upgrader{
			Upgrader: websocket.Upgrader{
				CheckOrigin: func(r *http.Request) bool { return true },
			},
		},
	})

	server := httptest.NewServer(proxy.HTTPHandler())
	t.Cleanup(server.Close)

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	payload := bytes.Repeat([]byte("gorilla-vnc-"), 4000) // larger than the 32KiB copy buffer
	if err := conn.WriteMessage(websocket.BinaryMessage, payload); err != nil {
		t.Fatalf("write: %v", err)
	}

	got := readFullMessage(t, conn, len(payload))
	if !bytes.Equal(got, payload) {
		t.Fatalf("echo mismatch: got %d bytes, want %d", len(got), len(payload))
	}

	if err := conn.WriteMessage(websocket.TextMessage, []byte("text-frame")); err != nil {
		t.Fatalf("write text: %v", err)
	}
	_, got, err = conn.ReadMessage()
	if err != nil {
		t.Fatalf("read text: %v", err)
	}
	if string(got) != "text-frame" {
		t.Fatalf("got %q, want text-frame", got)
	}
}

func readFullMessage(t *testing.T, conn *websocket.Conn, n int) []byte {
	t.Helper()
	got := make([]byte, 0, n)
	for len(got) < n {
		_, chunk, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		got = append(got, chunk...)
	}
	return got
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
