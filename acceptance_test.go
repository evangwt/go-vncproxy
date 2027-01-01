package vncproxy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

func TestAcceptanceDefaultServeWSAndHTTPHandler(t *testing.T) {
	backend := startEchoBackend(t)
	proxy := New(&Config{
		TokenHandler: func(r *http.Request) (string, error) {
			return backend, nil
		},
	})

	legacy := httptest.NewServer(websocket.Handler(proxy.ServeWS))
	t.Cleanup(legacy.Close)
	assertProxyEcho(t, legacy.URL, patternedPayload(64*1024))

	modern := httptest.NewServer(proxy.HTTPHandler())
	t.Cleanup(modern.Close)
	assertProxyEcho(t, modern.URL, patternedPayload(256*1024))
}

func TestAcceptanceCustomHandlerServeWSAdapter(t *testing.T) {
	backend := startBannerEchoBackend(t, []byte("RFB 003.008\n"))
	proxy := New(&Config{
		TokenHandler: func(r *http.Request) (string, error) {
			if r.URL.Query().Get("token") != "gin-token" {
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

	ws := dialWS(t, server.URL+"?token=gin-token", websocket.BinaryFrame)
	defer ws.Close()

	banner := make([]byte, len("RFB 003.008\n"))
	if _, err := io.ReadFull(ws, banner); err != nil {
		t.Fatalf("read banner: %v", err)
	}
	if string(banner) != "RFB 003.008\n" {
		t.Fatalf("banner = %q", banner)
	}

	payload := patternedPayload(96 * 1024)
	if _, err := ws.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(ws, got); err != nil {
		t.Fatalf("read echo: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("echo payload mismatch")
	}
}

func TestAcceptanceLargePayloadBothDirections(t *testing.T) {
	banner := patternedPayload(80 * 1024)
	backend := startBannerEchoBackend(t, banner)
	proxy := New(&Config{
		TokenHandler: func(r *http.Request) (string, error) {
			return backend, nil
		},
	})
	server := httptest.NewServer(proxy.HTTPHandler())
	t.Cleanup(server.Close)

	ws := dialWS(t, server.URL, websocket.BinaryFrame)
	defer ws.Close()

	gotBanner := make([]byte, len(banner))
	if _, err := io.ReadFull(ws, gotBanner); err != nil {
		t.Fatalf("read banner: %v", err)
	}
	if !bytes.Equal(gotBanner, banner) {
		t.Fatal("VNC -> WS banner mismatch")
	}

	payload := patternedPayload(128 * 1024)
	if _, err := ws.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(ws, got); err != nil {
		t.Fatalf("read echo: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("WS -> VNC -> WS payload mismatch")
	}
}

func TestAcceptanceFragmentedFrames(t *testing.T) {
	backend := startEchoBackend(t)
	proxy := New(&Config{
		TokenHandler: func(r *http.Request) (string, error) {
			return backend, nil
		},
	})
	server := httptest.NewServer(proxy.HTTPHandler())
	t.Cleanup(server.Close)

	ws := dialWS(t, server.URL, websocket.BinaryFrame)
	defer ws.Close()

	payload := patternedPayload(48 * 1024)
	for i := 0; i < len(payload); i += 17 {
		end := i + 17
		if end > len(payload) {
			end = len(payload)
		}
		if _, err := ws.Write(payload[i:end]); err != nil {
			t.Fatalf("fragment write: %v", err)
		}
	}

	got := make([]byte, len(payload))
	if _, err := io.ReadFull(ws, got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("fragmented payload mismatch")
	}
}

func TestAcceptanceConcurrentBidirectionalTraffic(t *testing.T) {
	backend := startDuplexBackend(t)
	proxy := New(&Config{
		TokenHandler: func(r *http.Request) (string, error) {
			return backend, nil
		},
	})
	server := httptest.NewServer(proxy.HTTPHandler())
	t.Cleanup(server.Close)

	ws := dialWS(t, server.URL, websocket.BinaryFrame)
	defer ws.Close()

	const chunks = 32
	chunkSize := 8 * 1024
	var wg sync.WaitGroup
	errCh := make(chan error, 2)

	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < chunks; i++ {
			payload := patternedPayload(chunkSize)
			payload[0] = byte(i)
			if _, err := ws.Write(payload); err != nil {
				errCh <- err
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		got := make([]byte, chunks*chunkSize)
		if _, err := io.ReadFull(ws, got); err != nil {
			errCh <- err
			return
		}
		for i := 0; i < len(got); i++ {
			if got[i] != byte(i) {
				errCh <- errors.New("backend -> client stream mismatch")
				return
			}
		}
	}()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case err := <-errCh:
		t.Fatal(err)
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("concurrent bidirectional traffic timed out")
	}
}

func TestAcceptanceConcurrentSessions(t *testing.T) {
	backend := startEchoBackend(t)
	proxy := New(&Config{
		TokenHandler: func(r *http.Request) (string, error) {
			return backend, nil
		},
	})
	server := httptest.NewServer(proxy.HTTPHandler())
	t.Cleanup(server.Close)

	const sessions = 8
	var wg sync.WaitGroup
	errCh := make(chan error, sessions)
	for i := 0; i < sessions; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			ws := dialWS(t, server.URL, websocket.BinaryFrame)
			defer ws.Close()
			payload := patternedPayload(16 * 1024)
			payload[0] = byte(id)
			if _, err := ws.Write(payload); err != nil {
				errCh <- err
				return
			}
			got := make([]byte, len(payload))
			if _, err := io.ReadFull(ws, got); err != nil {
				errCh <- err
				return
			}
			if !bytes.Equal(got, payload) {
				errCh <- errors.New("session payload mismatch")
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}

func TestAcceptanceClientDisconnectCleansUp(t *testing.T) {
	backend := startEchoBackend(t)
	proxy := New(&Config{
		TokenHandler: func(r *http.Request) (string, error) {
			return backend, nil
		},
	})
	server := httptest.NewServer(proxy.HTTPHandler())
	t.Cleanup(server.Close)

	baseline := runtime.NumGoroutine()
	ws := dialWS(t, server.URL, websocket.BinaryFrame)
	if _, err := ws.Write([]byte("hello")); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, 5)
	if _, err := io.ReadFull(ws, got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(proxy.Peers()) != 1 {
		t.Fatalf("peers = %d, want 1", len(proxy.Peers()))
	}

	ws.Close()
	waitFor(t, 2*time.Second, func() bool { return len(proxy.Peers()) == 0 })
	waitForGoroutines(t, baseline)
}

func TestAcceptanceVNCServerDisconnectCleansUp(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { ln.Close() })

	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		accepted <- conn
	}()

	proxy := New(&Config{
		TokenHandler: func(r *http.Request) (string, error) {
			return ln.Addr().String(), nil
		},
	})
	server := httptest.NewServer(proxy.HTTPHandler())
	t.Cleanup(server.Close)

	ws := dialWS(t, server.URL, websocket.BinaryFrame)
	defer ws.Close()

	var backend net.Conn
	select {
	case backend = <-accepted:
	case <-time.After(2 * time.Second):
		t.Fatal("backend was not connected")
	}

	if _, err := backend.Write([]byte("RFB 003.008\n")); err != nil {
		t.Fatalf("backend write: %v", err)
	}
	got := make([]byte, len("RFB 003.008\n"))
	if _, err := io.ReadFull(ws, got); err != nil {
		t.Fatalf("read banner: %v", err)
	}

	backend.Close()
	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 8)
	_, err = ws.Read(buf)
	if err == nil {
		t.Fatal("expected websocket read to fail after VNC disconnect")
	}
	waitFor(t, 2*time.Second, func() bool { return len(proxy.Peers()) == 0 })
}

func TestAcceptanceContextCancelHTTPHandler(t *testing.T) {
	backend := startEchoBackend(t)
	proxy := New(&Config{
		TokenHandler: func(r *http.Request) (string, error) {
			return backend, nil
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxy.HTTPHandler().ServeHTTP(w, r.WithContext(ctx))
	}))
	t.Cleanup(server.Close)

	ws := dialWS(t, server.URL, websocket.BinaryFrame)
	defer ws.Close()
	if _, err := ws.Write([]byte("ping")); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, 4)
	if _, err := io.ReadFull(ws, got); err != nil {
		t.Fatalf("read: %v", err)
	}

	cancel()
	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := ws.Read(got); err == nil {
		t.Fatal("expected websocket read to fail after context cancellation")
	}
	waitFor(t, 2*time.Second, func() bool { return len(proxy.Peers()) == 0 })
}

func TestAcceptanceUnreachableBackend(t *testing.T) {
	proxy := New(&Config{
		DialTimeout: 200 * time.Millisecond,
		TokenHandler: func(r *http.Request) (string, error) {
			return "127.0.0.1:1", nil
		},
	})
	server := httptest.NewServer(proxy.HTTPHandler())
	t.Cleanup(server.Close)

	ws := dialWS(t, server.URL, websocket.BinaryFrame)
	defer ws.Close()
	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := ws.Read(make([]byte, 8)); err == nil {
		t.Fatal("expected disconnect when VNC backend is unreachable")
	}
	if len(proxy.Peers()) != 0 {
		t.Fatalf("peers = %d, want 0", len(proxy.Peers()))
	}
}

func TestAcceptanceTokenHandlerFailureHTTP(t *testing.T) {
	proxy := New(&Config{
		TokenHandler: func(r *http.Request) (string, error) {
			return "", errors.New("denied")
		},
	})
	server := httptest.NewServer(proxy.HTTPHandler())
	t.Cleanup(server.Close)

	ws := dialWS(t, server.URL, websocket.BinaryFrame)
	defer ws.Close()
	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := ws.Read(make([]byte, 8)); err == nil {
		t.Fatal("expected disconnect after token handler failure")
	}
}

func TestAcceptanceFailedUpgradeNonWebsocket(t *testing.T) {
	proxy := New(&Config{})
	server := httptest.NewServer(proxy.HTTPHandler())
	t.Cleanup(server.Close)

	resp, err := http.Get(server.URL)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusSwitchingProtocols {
		t.Fatal("non-websocket request should not upgrade")
	}
}

func TestAcceptanceNilAndDefaultConfig(t *testing.T) {
	proxy := New(nil)
	if proxy == nil {
		t.Fatal("New(nil) returned nil")
	}
	if proxy.HTTPHandler() == nil {
		t.Fatal("HTTPHandler() returned nil")
	}

	proxy = New(&Config{DialTimeout: 150 * time.Millisecond})
	server := httptest.NewServer(proxy.HTTPHandler())
	t.Cleanup(server.Close)

	ws := dialWS(t, server.URL, websocket.BinaryFrame)
	defer ws.Close()
	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _ = ws.Read(make([]byte, 8))
}

func TestAcceptanceBackwardCompatibleAPIs(t *testing.T) {
	backend := startEchoBackend(t)
	var tokenCalls atomic.Int32
	proxy := New(&Config{
		LogLevel:    DebugLevel,
		DialTimeout: time.Second,
		TokenHandler: func(r *http.Request) (string, error) {
			tokenCalls.Add(1)
			return backend, nil
		},
	})

	server := httptest.NewServer(websocket.Handler(proxy.ServeWS))
	t.Cleanup(server.Close)
	assertProxyEcho(t, server.URL, []byte("compat"))
	if tokenCalls.Load() == 0 {
		t.Fatal("TokenHandler was not called")
	}

	wsServer := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		peer, err := NewPeer(ws, backend, time.Second)
		if err != nil {
			t.Errorf("NewPeer: %v", err)
			return
		}
		defer peer.Close()
		go peer.ReadTarget()
		_ = peer.ReadSource()
	}))
	t.Cleanup(wsServer.Close)
	assertProxyEcho(t, wsServer.URL, []byte("new-peer"))
}

func TestAcceptanceIdempotentClose(t *testing.T) {
	server := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) {
		adapter := NewNetWebSocketAdapter(ws)
		if err := adapter.Close(); err != nil {
			t.Errorf("first Close: %v", err)
		}
		if err := adapter.Close(); err != nil {
			t.Errorf("second Close: %v", err)
		}
	}))
	t.Cleanup(server.Close)

	ws := dialWS(t, server.URL, websocket.BinaryFrame)
	defer ws.Close()
	_ = ws.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, _ = ws.Read(make([]byte, 1))

	if err := NewNetWebSocketAdapter(nil).Close(); err != nil {
		t.Fatalf("nil adapter Close: %v", err)
	}
}

func TestAcceptanceCustomUpgraderNilAdapter(t *testing.T) {
	proxy := New(&Config{
		Upgrader: upgraderFunc(func(w http.ResponseWriter, r *http.Request) (WebSocketAdapter, error) {
			return nil, nil
		}),
	})
	req := httptest.NewRequest(http.MethodGet, "/ws", nil)
	rec := httptest.NewRecorder()
	proxy.HTTPHandler().ServeHTTP(rec, req)
}

func TestNewPeerEmptyAddr(t *testing.T) {
	_, err := NewPeer(&websocket.Conn{}, "", time.Second)
	if err == nil {
		t.Fatal("expected error for empty addr")
	}
}

func patternedPayload(n int) []byte {
	buf := make([]byte, n)
	for i := range buf {
		buf[i] = byte(i)
	}
	return buf
}

func startBannerEchoBackend(t *testing.T, banner []byte) string {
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
				if _, err := c.Write(banner); err != nil {
					return
				}
				_, _ = io.Copy(c, c)
			}(conn)
		}
	}()
	return ln.Addr().String()
}

func startDuplexBackend(t *testing.T) string {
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
				done := make(chan struct{})
				go func() {
					defer close(done)
					_, _ = io.Copy(io.Discard, c)
				}()
				buf := patternedPayload(32 * 8 * 1024)
				for i := range buf {
					buf[i] = byte(i)
				}
				_, _ = c.Write(buf)
				<-done
			}(conn)
		}
	}()
	return ln.Addr().String()
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not met before timeout")
}

func waitForGoroutines(t *testing.T, baseline int) {
	t.Helper()
	waitFor(t, 2*time.Second, func() bool {
		return runtime.NumGoroutine() <= baseline+8
	})
}

func TestAcceptanceAdapterRemoteAddrFallback(t *testing.T) {
	if got := adapterRemoteAddr(nil); got != "" {
		t.Fatalf("nil adapter addr = %q", got)
	}
	if got := adapterRemoteAddr(newPipeAdapter(nil, nil)); got != "" {
		t.Fatalf("nil conn addr = %q", got)
	}
}
