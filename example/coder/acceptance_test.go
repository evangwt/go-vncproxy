package coder

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/evangwt/go-vncproxy"
)

func TestCoderServeWSAdapterFromCustomHandler(t *testing.T) {
	backend := startBannerEchoBackend(t, []byte("RFB 003.008\n"))
	proxy := vncproxy.New(&vncproxy.Config{
		TokenHandler: func(r *http.Request) (string, error) {
			return backend, nil
		},
	})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		adapter := NewAdapter(conn, r)
		defer adapter.Close()
		proxy.ServeWSAdapter(adapter)
	}))
	t.Cleanup(server.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn := dialCoder(t, ctx, server.URL)
	defer conn.Close(websocket.StatusNormalClosure, "")

	banner := readFullMessage(t, ctx, conn, len("RFB 003.008\n"))
	if string(banner) != "RFB 003.008\n" {
		t.Fatalf("banner = %q", banner)
	}

	payload := patternedPayload(128 * 1024)
	if err := conn.Write(ctx, websocket.MessageBinary, payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := readFullMessage(t, ctx, conn, len(payload))
	if !bytes.Equal(got, payload) {
		t.Fatal("payload mismatch")
	}
}

func TestCoderAdapterFragmentedReadsAndIdempotentClose(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		adapter := NewAdapter(conn, r)
		defer adapter.Close()

		payload := patternedPayload(40 * 1024)
		buf := make([]byte, 13)
		var got []byte
		for len(got) < len(payload) {
			n, err := adapter.Read(buf)
			if err != nil {
				t.Errorf("adapter read: %v", err)
				return
			}
			got = append(got, buf[:n]...)
		}
		if !bytes.Equal(got, payload) {
			t.Error("fragmented adapter read mismatch")
			return
		}
		if _, err := adapter.Write(got); err != nil {
			t.Errorf("adapter write: %v", err)
		}
		_ = adapter.Close()
		_ = adapter.Close()
	}))
	t.Cleanup(server.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn := dialCoder(t, ctx, server.URL)
	defer conn.Close(websocket.StatusNormalClosure, "")

	payload := patternedPayload(40 * 1024)
	if err := conn.Write(ctx, websocket.MessageBinary, payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := readFullMessage(t, ctx, conn, len(payload))
	if !bytes.Equal(got, payload) {
		t.Fatal("echo mismatch")
	}
}

func TestCoderConcurrentBidirectionalAndContextCancel(t *testing.T) {
	backend := startDuplexBackend(t)
	proxy := vncproxy.New(&vncproxy.Config{
		TokenHandler: func(r *http.Request) (string, error) {
			return backend, nil
		},
		Upgrader: &Upgrader{Options: &websocket.AcceptOptions{InsecureSkipVerify: true}},
	})
	server := httptest.NewServer(proxy.HTTPHandler())
	t.Cleanup(server.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn := dialCoder(t, ctx, server.URL)
	defer conn.Close(websocket.StatusNormalClosure, "")

	done := make(chan error, 2)
	go func() {
		for i := 0; i < 16; i++ {
			if err := conn.Write(ctx, websocket.MessageBinary, patternedPayload(4096)); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	go func() {
		got := 0
		for got < 16*4096 {
			_, chunk, err := conn.Read(ctx)
			if err != nil {
				done <- err
				return
			}
			got += len(chunk)
		}
		done <- nil
	}()

	for i := 0; i < 2; i++ {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("coder concurrent traffic timed out")
		}
	}

	_ = conn.Close(websocket.StatusNormalClosure, "")
	waitProxyIdle(t, proxy)
}

func TestCoderUpgradeFailure(t *testing.T) {
	proxy := vncproxy.New(&vncproxy.Config{
		Upgrader: &Upgrader{Options: &websocket.AcceptOptions{InsecureSkipVerify: true}},
	})
	req := httptest.NewRequest(http.MethodGet, "/ws", nil)
	rec := httptest.NewRecorder()
	proxy.HTTPHandler().ServeHTTP(rec, req)
	if rec.Code == http.StatusSwitchingProtocols {
		t.Fatal("expected upgrade failure for non-websocket request")
	}
}

func TestCoderAdapterNilRequestRemoteAddr(t *testing.T) {
	adapter := NewAdapter(nil, nil)
	if adapter.Request() != nil {
		t.Fatal("Request() should be nil")
	}
	if adapter.RemoteAddr() != nil {
		t.Fatal("RemoteAddr() should be nil")
	}
}

func dialCoder(t *testing.T, ctx context.Context, httpURL string) *websocket.Conn {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(httpURL, "http")
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	conn.SetReadLimit(-1)
	return conn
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
				_, _ = c.Write(patternedPayload(16 * 4096))
				<-done
			}(conn)
		}
	}()
	return ln.Addr().String()
}

func waitProxyIdle(t *testing.T, proxy *vncproxy.Proxy) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(proxy.Peers()) == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("peers still active: %d", len(proxy.Peers()))
}
