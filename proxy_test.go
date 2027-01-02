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
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

func TestProxyEchoPaths(t *testing.T) {
	backend := startBackend(t, echoConn)
	proxy := newTestProxy(backend)

	tests := []struct {
		name    string
		handler http.Handler
		payload []byte
		frame   byte
	}{
		{"ServeWS", websocket.Handler(proxy.ServeWS), []byte("legacy-serve-ws"), websocket.BinaryFrame},
		{"HTTPHandler", proxy.HTTPHandler(), patternedPayload(64 * 1024), websocket.BinaryFrame},
		{"HTTPHandler large", proxy.HTTPHandler(), patternedPayload(256 * 1024), websocket.BinaryFrame},
		{"text frame", proxy.HTTPHandler(), []byte("text-frame"), websocket.TextFrame},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(tt.handler)
			t.Cleanup(server.Close)
			assertProxyEcho(t, server.URL, tt.payload, tt.frame)
		})
	}
}

func TestProxyCustomHandlerAndToken(t *testing.T) {
	backend := startBackend(t, bannerEcho([]byte("RFB 003.008\n")))
	proxy := New(&Config{
		TokenHandler: func(r *http.Request) (string, error) {
			if r.URL.Query().Get("token") != "ok" {
				return "", errors.New("missing token")
			}
			return backend, nil
		},
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		websocket.Handler(func(ws *websocket.Conn) {
			proxy.ServeWSAdapter(NewNetWebSocketAdapter(ws))
		}).ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	ws := dialWS(t, server.URL+"?token=ok", websocket.BinaryFrame)
	defer ws.Close()
	assertRead(t, ws, []byte("RFB 003.008\n"))
	assertEcho(t, ws, patternedPayload(96*1024))
}

func TestProxyLargePayloadBothDirections(t *testing.T) {
	banner := patternedPayload(80 * 1024)
	backend := startBackend(t, bannerEcho(banner))
	server := httptest.NewServer(newTestProxy(backend).HTTPHandler())
	t.Cleanup(server.Close)

	ws := dialWS(t, server.URL, websocket.BinaryFrame)
	defer ws.Close()
	assertRead(t, ws, banner)
	assertEcho(t, ws, patternedPayload(128*1024))
}

func TestProxyFragmentedFrames(t *testing.T) {
	server := httptest.NewServer(newTestProxy(startBackend(t, echoConn)).HTTPHandler())
	t.Cleanup(server.Close)

	ws := dialWS(t, server.URL, websocket.BinaryFrame)
	defer ws.Close()

	payload := patternedPayload(48 * 1024)
	for i := 0; i < len(payload); i += 17 {
		end := min(i+17, len(payload))
		if _, err := ws.Write(payload[i:end]); err != nil {
			t.Fatal(err)
		}
	}
	assertRead(t, ws, payload)
}

func TestProxyConcurrentTraffic(t *testing.T) {
	t.Run("bidirectional", func(t *testing.T) {
		server := httptest.NewServer(newTestProxy(startBackend(t, duplexConn(32*8*1024))).HTTPHandler())
		t.Cleanup(server.Close)

		ws := dialWS(t, server.URL, websocket.BinaryFrame)
		defer ws.Close()

		errCh := make(chan error, 2)
		go func() {
			for i := 0; i < 32; i++ {
				payload := patternedPayload(8 * 1024)
				payload[0] = byte(i)
				_, err := ws.Write(payload)
				if err != nil {
					errCh <- err
					return
				}
			}
			errCh <- nil
		}()
		go func() {
			got := make([]byte, 32*8*1024)
			if _, err := io.ReadFull(ws, got); err != nil {
				errCh <- err
				return
			}
			if !bytes.Equal(got, patternedPayload(len(got))) {
				errCh <- errors.New("backend stream mismatch")
				return
			}
			errCh <- nil
		}()
		waitErrs(t, errCh, 2)
	})

	t.Run("sessions", func(t *testing.T) {
		server := httptest.NewServer(newTestProxy(startBackend(t, echoConn)).HTTPHandler())
		t.Cleanup(server.Close)

		errCh := make(chan error, 8)
		for i := 0; i < 8; i++ {
			go func(id int) {
				ws := dialWS(t, server.URL, websocket.BinaryFrame)
				defer ws.Close()
				payload := patternedPayload(16 * 1024)
				payload[0] = byte(id)
				if _, err := ws.Write(payload); err != nil {
					errCh <- err
					return
				}
				got := make([]byte, len(payload))
				_, err := io.ReadFull(ws, got)
				if err == nil && !bytes.Equal(got, payload) {
					err = errors.New("session payload mismatch")
				}
				errCh <- err
			}(i)
		}
		waitErrs(t, errCh, 8)
	})
}

func TestProxyTeardown(t *testing.T) {
	t.Run("client disconnect", func(t *testing.T) {
		proxy := newTestProxy(startBackend(t, echoConn))
		server := httptest.NewServer(proxy.HTTPHandler())
		t.Cleanup(server.Close)

		baseline := runtime.NumGoroutine()
		ws := dialWS(t, server.URL, websocket.BinaryFrame)
		assertEcho(t, ws, []byte("hello"))
		if len(proxy.Peers()) != 1 {
			t.Fatalf("peers = %d, want 1", len(proxy.Peers()))
		}
		ws.Close()
		waitPeers(t, proxy, 0)
		waitFor(t, func() bool { return runtime.NumGoroutine() <= baseline+8 })
	})

	t.Run("vnc disconnect", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ln.Close() })

		accepted := make(chan net.Conn, 1)
		go func() {
			conn, err := ln.Accept()
			if err == nil {
				accepted <- conn
			}
		}()

		proxy := newTestProxy(ln.Addr().String())
		server := httptest.NewServer(proxy.HTTPHandler())
		t.Cleanup(server.Close)

		ws := dialWS(t, server.URL, websocket.BinaryFrame)
		defer ws.Close()

		backend := <-accepted
		if _, err := backend.Write([]byte("RFB 003.008\n")); err != nil {
			t.Fatal(err)
		}
		assertRead(t, ws, []byte("RFB 003.008\n"))
		backend.Close()

		_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := ws.Read(make([]byte, 8)); err == nil {
			t.Fatal("expected websocket read to fail after VNC disconnect")
		}
		waitPeers(t, proxy, 0)
	})

	t.Run("context cancel", func(t *testing.T) {
		proxy := newTestProxy(startBackend(t, echoConn))
		ctx, cancel := context.WithCancel(context.Background())
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			proxy.HTTPHandler().ServeHTTP(w, r.WithContext(ctx))
		}))
		t.Cleanup(server.Close)

		ws := dialWS(t, server.URL, websocket.BinaryFrame)
		defer ws.Close()
		assertEcho(t, ws, []byte("ping"))
		cancel()

		_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := ws.Read(make([]byte, 4)); err == nil {
			t.Fatal("expected websocket read to fail after context cancellation")
		}
		waitPeers(t, proxy, 0)
	})
}

func TestProxyErrors(t *testing.T) {
	t.Run("unreachable backend", func(t *testing.T) {
		proxy := New(&Config{
			DialTimeout: 200 * time.Millisecond,
			TokenHandler: func(*http.Request) (string, error) {
				return "127.0.0.1:1", nil
			},
		})
		assertDisconnect(t, proxy)
	})

	t.Run("token handler", func(t *testing.T) {
		proxy := New(&Config{
			TokenHandler: func(*http.Request) (string, error) {
				return "", errors.New("denied")
			},
		})
		assertDisconnect(t, proxy)
	})

	t.Run("non websocket", func(t *testing.T) {
		server := httptest.NewServer(New(&Config{}).HTTPHandler())
		t.Cleanup(server.Close)
		resp, err := http.Get(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusSwitchingProtocols {
			t.Fatal("non-websocket request should not upgrade")
		}
	})

	t.Run("custom upgrader failure", func(t *testing.T) {
		proxy := New(&Config{
			Upgrader: upgraderFunc(func(w http.ResponseWriter, r *http.Request) (WebSocketAdapter, error) {
				http.Error(w, "nope", http.StatusBadRequest)
				return nil, errors.New("upgrade failed")
			}),
		})
		rec := httptest.NewRecorder()
		proxy.HTTPHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ws", nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d", rec.Code)
		}
	})

	t.Run("nil adapter from upgrader", func(t *testing.T) {
		proxy := New(&Config{
			Upgrader: upgraderFunc(func(http.ResponseWriter, *http.Request) (WebSocketAdapter, error) {
				return nil, nil
			}),
		})
		proxy.HTTPHandler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/ws", nil))
	})
}

func TestProxyCustomUpgrader(t *testing.T) {
	proxy := New(&Config{
		TokenHandler: func(*http.Request) (string, error) {
			return startBackend(t, echoConn), nil
		},
		Upgrader: &pipeUpgrader{},
	})
	server := httptest.NewServer(proxy.HTTPHandler())
	t.Cleanup(server.Close)

	conn, err := net.Dial("tcp", strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "GET /ws HTTP/1.1\r\nHost: %s\r\n\r\n", strings.TrimPrefix(server.URL, "http://"))

	payload := []byte("custom-upgrader")
	if _, err := conn.Write(payload); err != nil {
		t.Fatal(err)
	}
	assertRead(t, conn, payload)
}

func TestServeWSAdapterPipe(t *testing.T) {
	backend := startBackend(t, echoConn)

	t.Run("nil request", func(t *testing.T) {
		client, server := net.Pipe()
		t.Cleanup(func() { client.Close(); server.Close() })
		done := servePipe(newTestProxy(backend), newPipeAdapter(server, nil))
		assertEcho(t, client, []byte("nil-request"))
		client.Close()
		waitDone(t, done)
	})

	t.Run("context cancel", func(t *testing.T) {
		client, server := net.Pipe()
		t.Cleanup(func() { client.Close(); server.Close() })
		ctx, cancel := context.WithCancel(context.Background())
		adapter := newPipeAdapter(server, httptest.NewRequest(http.MethodGet, "/ws", nil).WithContext(ctx))
		done := servePipe(newTestProxy(backend), adapter)
		assertEcho(t, client, []byte("before-cancel"))
		cancel()
		waitDone(t, done)
		if !adapter.closed() {
			t.Fatal("adapter was not closed")
		}
	})

	t.Run("token error", func(t *testing.T) {
		client, server := net.Pipe()
		t.Cleanup(func() { client.Close(); server.Close() })
		proxy := New(&Config{TokenHandler: func(*http.Request) (string, error) {
			return "", errors.New("invalid token")
		}})
		waitDone(t, servePipe(proxy, newPipeAdapter(server, httptest.NewRequest(http.MethodGet, "/ws", nil))))
	})

	New(&Config{}).ServeWSAdapter(nil)
}

func TestCompatAndDefaults(t *testing.T) {
	if New(nil) == nil || New(nil).HTTPHandler() == nil {
		t.Fatal("New(nil) failed")
	}

	backend := startBackend(t, echoConn)
	proxy := New(&Config{
		LogLevel:    DebugLevel,
		DialTimeout: time.Second,
		TokenHandler: func(*http.Request) (string, error) {
			return backend, nil
		},
	})
	server := httptest.NewServer(websocket.Handler(proxy.ServeWS))
	t.Cleanup(server.Close)
	assertProxyEcho(t, server.URL, []byte("compat"), websocket.BinaryFrame)

	peerServer := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		peer, err := NewPeer(ws, backend, time.Second)
		if err != nil {
			t.Errorf("NewPeer: %v", err)
			return
		}
		defer peer.Close()
		go peer.ReadTarget()
		_ = peer.ReadSource()
	}))
	t.Cleanup(peerServer.Close)
	assertProxyEcho(t, peerServer.URL, []byte("new-peer"), websocket.BinaryFrame)

	proxy = New(&Config{DialTimeout: 150 * time.Millisecond})
	defaultServer := httptest.NewServer(proxy.HTTPHandler())
	t.Cleanup(defaultServer.Close)
	ws := dialWS(t, defaultServer.URL, websocket.BinaryFrame)
	defer ws.Close()
	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _ = ws.Read(make([]byte, 8))
}

func TestAdapterAndPeerErrors(t *testing.T) {
	if _, err := NewPeer(nil, ":5901", time.Second); err == nil {
		t.Fatal("expected nil websocket error")
	}
	if _, err := NewPeer(&websocket.Conn{}, "", time.Second); err == nil {
		t.Fatal("expected empty addr error")
	}

	adapter := NewNetWebSocketAdapter(nil)
	if adapter.Request() != nil || adapter.RemoteAddr() != nil || adapter.Close() != nil {
		t.Fatal("nil adapter should be inert")
	}
	if adapterRemoteAddr(nil) != "" || adapterRemoteAddr(newPipeAdapter(nil, nil)) != "" {
		t.Fatal("expected empty remote addr")
	}

	server := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		adapter := NewNetWebSocketAdapter(ws)
		if adapter.Request() == nil || adapter.RemoteAddr() == nil {
			t.Error("missing request or addr")
			return
		}
		buf := make([]byte, 4)
		var got []byte
		for len(got) < 11 {
			n, err := adapter.Read(buf)
			if err != nil {
				t.Error(err)
				return
			}
			got = append(got, buf[:n]...)
		}
		if _, err := adapter.Write(got); err != nil {
			t.Error(err)
		}
		_ = adapter.Close()
		_ = adapter.Close()
	}))
	t.Cleanup(server.Close)

	ws := dialWS(t, server.URL, websocket.BinaryFrame)
	defer ws.Close()
	assertEcho(t, ws, []byte("hello-world"))
}

func newTestProxy(backend string) *Proxy {
	return New(&Config{TokenHandler: func(*http.Request) (string, error) { return backend, nil }})
}

func echoConn(c net.Conn) {
	defer c.Close()
	_, _ = io.Copy(c, c)
}

func bannerEcho(banner []byte) func(net.Conn) {
	return func(c net.Conn) {
		defer c.Close()
		if _, err := c.Write(banner); err != nil {
			return
		}
		_, _ = io.Copy(c, c)
	}
}

func duplexConn(n int) func(net.Conn) {
	return func(c net.Conn) {
		defer c.Close()
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = io.Copy(io.Discard, c)
		}()
		_, _ = c.Write(patternedPayload(n))
		<-done
	}
}

func startBackend(t *testing.T, handle func(net.Conn)) string {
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
			go handle(conn)
		}
	}()
	return ln.Addr().String()
}

func patternedPayload(n int) []byte {
	buf := make([]byte, n)
	for i := range buf {
		buf[i] = byte(i)
	}
	return buf
}

func dialWS(t *testing.T, httpURL string, payloadType byte) *websocket.Conn {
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
	ws.PayloadType = payloadType
	return ws
}

func assertProxyEcho(t *testing.T, httpURL string, payload []byte, frame byte) {
	t.Helper()
	ws := dialWS(t, httpURL, frame)
	defer ws.Close()
	assertEcho(t, ws, payload)
}

func assertEcho(t *testing.T, rw io.ReadWriter, payload []byte) {
	t.Helper()
	if _, err := rw.Write(payload); err != nil {
		t.Fatal(err)
	}
	assertRead(t, rw, payload)
}

func assertRead(t *testing.T, r io.Reader, want []byte) {
	t.Helper()
	got := make([]byte, len(want))
	if _, err := io.ReadFull(r, got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("got %d bytes, want %d", len(got), len(want))
	}
}

func assertDisconnect(t *testing.T, proxy *Proxy) {
	t.Helper()
	server := httptest.NewServer(proxy.HTTPHandler())
	t.Cleanup(server.Close)
	ws := dialWS(t, server.URL, websocket.BinaryFrame)
	defer ws.Close()
	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := ws.Read(make([]byte, 8)); err == nil {
		t.Fatal("expected disconnect")
	}
}

func waitErrs(t *testing.T, errCh <-chan error, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		select {
		case err := <-errCh:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("timed out")
		}
	}
}

func waitPeers(t *testing.T, proxy *Proxy, n int) {
	t.Helper()
	waitFor(t, func() bool { return len(proxy.Peers()) == n })
}

func waitDone(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}

func servePipe(proxy *Proxy, adapter WebSocketAdapter) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		proxy.ServeWSAdapter(adapter)
	}()
	return done
}

type upgraderFunc func(http.ResponseWriter, *http.Request) (WebSocketAdapter, error)

func (f upgraderFunc) Upgrade(w http.ResponseWriter, r *http.Request) (WebSocketAdapter, error) {
	return f(w, r)
}

type pipeUpgrader struct{}

func (u *pipeUpgrader) Upgrade(w http.ResponseWriter, r *http.Request) (WebSocketAdapter, error) {
	hj, ok := w.(http.Hijacker)
	if !ok {
		return nil, errors.New("hijacking not supported")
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
	conn     net.Conn
	req      *http.Request
	reader   io.Reader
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
