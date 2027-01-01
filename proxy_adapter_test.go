package vncproxy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

func TestServeWSBackwardCompatibleProxy(t *testing.T) {
	backend := startEchoBackend(t)
	proxy := New(&Config{
		LogLevel: DebugLevel,
		TokenHandler: func(r *http.Request) (string, error) {
			return backend, nil
		},
	})

	server := httptest.NewServer(websocket.Handler(proxy.ServeWS))
	t.Cleanup(server.Close)

	assertProxyEcho(t, server.URL, []byte("legacy-serve-ws"))
}

func TestHTTPHandlerDefaultAdapterProxy(t *testing.T) {
	backend := startEchoBackend(t)
	proxy := New(&Config{
		TokenHandler: func(r *http.Request) (string, error) {
			if r.URL.Query().Get("token") != "abc" {
				return "", errors.New("missing token")
			}
			return backend, nil
		},
	})

	server := httptest.NewServer(proxy.HTTPHandler())
	t.Cleanup(server.Close)

	assertProxyEcho(t, server.URL+"?token=abc", []byte("default-http-handler"))
}

func TestHTTPHandlerCustomUpgraderProxy(t *testing.T) {
	backend := startEchoBackend(t)
	proxy := New(&Config{
		TokenHandler: func(r *http.Request) (string, error) {
			return backend, nil
		},
		Upgrader: &pipeUpgrader{},
	})

	server := httptest.NewServer(proxy.HTTPHandler())
	t.Cleanup(server.Close)

	conn, err := net.Dial("tcp", strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer conn.Close()

	if _, err := fmt.Fprintf(conn, "GET /ws HTTP/1.1\r\nHost: %s\r\n\r\n", strings.TrimPrefix(server.URL, "http://")); err != nil {
		t.Fatalf("write request: %v", err)
	}

	payload := []byte("custom-upgrader")
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}

	got := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("got %q, want %q", got, payload)
	}
}

func TestHTTPHandlerCustomUpgraderFailure(t *testing.T) {
	proxy := New(&Config{
		Upgrader: upgraderFunc(func(w http.ResponseWriter, r *http.Request) (WebSocketAdapter, error) {
			http.Error(w, "nope", http.StatusBadRequest)
			return nil, errors.New("upgrade failed")
		}),
	})

	req := httptest.NewRequest(http.MethodGet, "/ws", nil)
	rec := httptest.NewRecorder()
	proxy.HTTPHandler().ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
}

func TestServeWSAdapterNilConnection(t *testing.T) {
	proxy := New(&Config{})
	proxy.ServeWSAdapter(nil)
}

func TestServeWSAdapterNilRequest(t *testing.T) {
	backend := startEchoBackend(t)
	client, server := net.Pipe()
	t.Cleanup(func() {
		client.Close()
		server.Close()
	})

	adapter := newPipeAdapter(server, nil)
	proxy := New(&Config{
		TokenHandler: func(r *http.Request) (string, error) {
			return backend, nil
		},
	})

	done := make(chan struct{})
	go func() {
		defer close(done)
		proxy.ServeWSAdapter(adapter)
	}()

	payload := []byte("nil-request")
	if _, err := client.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(client, got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("got %q, want %q", got, payload)
	}

	client.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("ServeWSAdapter did not return after client close")
	}
}

func TestServeWSAdapterContextCancelClosesConnection(t *testing.T) {
	backend := startEchoBackend(t)
	client, server := net.Pipe()
	t.Cleanup(func() {
		client.Close()
		server.Close()
	})

	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/ws", nil).WithContext(ctx)
	adapter := newPipeAdapter(server, req)

	proxy := New(&Config{
		TokenHandler: func(r *http.Request) (string, error) {
			return backend, nil
		},
	})

	done := make(chan struct{})
	go func() {
		defer close(done)
		proxy.ServeWSAdapter(adapter)
	}()

	payload := []byte("before-cancel")
	if _, err := client.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(client, got); err != nil {
		t.Fatalf("read: %v", err)
	}

	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("ServeWSAdapter did not return after context cancellation")
	}
	if !adapter.closed() {
		t.Fatal("adapter was not closed after context cancellation")
	}
}

func TestServeWSAdapterTokenHandlerError(t *testing.T) {
	client, server := net.Pipe()
	t.Cleanup(func() {
		client.Close()
		server.Close()
	})

	req := httptest.NewRequest(http.MethodGet, "/ws?token=bad", nil)
	adapter := newPipeAdapter(server, req)
	proxy := New(&Config{
		TokenHandler: func(r *http.Request) (string, error) {
			return "", errors.New("invalid token")
		},
	})

	done := make(chan struct{})
	go func() {
		defer close(done)
		proxy.ServeWSAdapter(adapter)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("ServeWSAdapter did not return after token handler error")
	}
}

func TestHTTPHandlerLargePayload(t *testing.T) {
	backend := startEchoBackend(t)
	proxy := New(&Config{
		TokenHandler: func(r *http.Request) (string, error) {
			return backend, nil
		},
	})
	server := httptest.NewServer(proxy.HTTPHandler())
	t.Cleanup(server.Close)

	payload := bytes.Repeat([]byte("0123456789abcdef"), 4096) // 64KiB, larger than the copy buffer
	assertProxyEcho(t, server.URL, payload)
}

func TestNetWebSocketAdapterReadWriteAndPartialFrames(t *testing.T) {
	server := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		adapter := NewNetWebSocketAdapter(ws)
		if adapter.Request() == nil {
			t.Error("Request() = nil")
			return
		}
		if adapter.RemoteAddr() == nil {
			t.Error("RemoteAddr() = nil")
			return
		}

		buf := make([]byte, 4)
		var got []byte
		for len(got) < 11 {
			n, err := adapter.Read(buf)
			if err != nil {
				t.Errorf("Read failed: %v", err)
				return
			}
			got = append(got, buf[:n]...)
		}
		if _, err := adapter.Write(got); err != nil {
			t.Errorf("Write failed: %v", err)
		}
	}))
	t.Cleanup(server.Close)

	ws := dialWS(t, server.URL, websocket.BinaryFrame)
	defer ws.Close()

	payload := []byte("hello-world")
	if _, err := ws.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}

	got := make([]byte, len(payload))
	if _, err := io.ReadFull(ws, got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("got %q, want %q", got, payload)
	}
}

func TestNetWebSocketAdapterAcceptsTextFrames(t *testing.T) {
	backend := startEchoBackend(t)
	proxy := New(&Config{
		TokenHandler: func(r *http.Request) (string, error) {
			return backend, nil
		},
	})
	server := httptest.NewServer(proxy.HTTPHandler())
	t.Cleanup(server.Close)

	ws := dialWS(t, server.URL, websocket.TextFrame)
	defer ws.Close()

	payload := []byte("text-frame")
	if _, err := ws.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(ws, got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("got %q, want %q", got, payload)
	}
}

func TestNewPeerNilWebsocket(t *testing.T) {
	_, err := NewPeer(nil, ":5901", time.Second)
	if err == nil {
		t.Fatal("expected error for nil websocket")
	}
}

func TestNewNetWebSocketAdapterNilConn(t *testing.T) {
	adapter := NewNetWebSocketAdapter(nil)
	if adapter.Request() != nil {
		t.Fatal("Request() should be nil")
	}
	if adapter.RemoteAddr() != nil {
		t.Fatal("RemoteAddr() should be nil")
	}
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

func assertProxyEcho(t *testing.T, httpURL string, payload []byte) {
	t.Helper()
	ws := dialWS(t, httpURL, websocket.BinaryFrame)
	defer ws.Close()

	if _, err := ws.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(ws, got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("got %q, want %q", got, payload)
	}
}

func dialWS(t *testing.T, httpURL string, payloadType byte) *websocket.Conn {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(httpURL, "http")
	origin := httpURL
	if i := strings.Index(httpURL, "?"); i >= 0 {
		origin = httpURL[:i]
		wsURL = "ws" + strings.TrimPrefix(httpURL, "http")
	}
	cfg, err := websocket.NewConfig(wsURL, origin)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	ws, err := websocket.DialConfig(cfg)
	if err != nil {
		t.Fatalf("dial websocket: %v", err)
	}
	ws.PayloadType = payloadType
	return ws
}

type upgraderFunc func(http.ResponseWriter, *http.Request) (WebSocketAdapter, error)

func (f upgraderFunc) Upgrade(w http.ResponseWriter, r *http.Request) (WebSocketAdapter, error) {
	return f(w, r)
}

// pipeUpgrader hijacks the HTTP connection and treats the raw TCP stream as
// the adapter payload. It is only used to exercise Config.Upgrader without
// pulling another WebSocket library into the core module.
type pipeUpgrader struct{}

func (u *pipeUpgrader) Upgrade(w http.ResponseWriter, r *http.Request) (WebSocketAdapter, error) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		return nil, errors.New("response writer does not support hijacking")
	}
	conn, rw, err := hj.Hijack()
	if err != nil {
		return nil, err
	}
	adapter := newPipeAdapter(conn, r)
	adapter.reader = rw.Reader
	return adapter, nil
}

type pipeAdapter struct {
	conn   net.Conn
	req    *http.Request
	reader io.Reader

	mu       sync.Mutex
	isClosed bool
}

func newPipeAdapter(conn net.Conn, req *http.Request) *pipeAdapter {
	return &pipeAdapter{conn: conn, req: req, reader: conn}
}

func (a *pipeAdapter) Read(p []byte) (int, error)  { return a.reader.Read(p) }
func (a *pipeAdapter) Write(p []byte) (int, error) { return a.conn.Write(p) }
func (a *pipeAdapter) Request() *http.Request      { return a.req }

func (a *pipeAdapter) RemoteAddr() net.Addr {
	if a.conn == nil {
		return nil
	}
	return a.conn.RemoteAddr()
}

func (a *pipeAdapter) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.isClosed {
		return nil
	}
	a.isClosed = true
	return a.conn.Close()
}

func (a *pipeAdapter) closed() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.isClosed
}
