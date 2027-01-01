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

func TestCoderProxy(t *testing.T) {
	upgrader := &Upgrader{Options: &websocket.AcceptOptions{InsecureSkipVerify: true}}

	t.Run("http handler", func(t *testing.T) {
		proxy := vncproxy.New(&vncproxy.Config{
			TokenHandler: backendToken(t, echoConn),
			Upgrader:     upgrader,
		})
		ctx, conn := dialProxy(t, proxy)
		defer conn.Close(websocket.StatusNormalClosure, "")

		payload := patternedPayload(128 * 1024)
		writeMsg(t, ctx, conn, websocket.MessageBinary, payload)
		if got := readBytes(t, ctx, conn, len(payload)); !bytes.Equal(got, payload) {
			t.Fatal("payload mismatch")
		}
		writeMsg(t, ctx, conn, websocket.MessageText, []byte("text-frame"))
		if got := readBytes(t, ctx, conn, len("text-frame")); string(got) != "text-frame" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("custom handler", func(t *testing.T) {
		proxy := vncproxy.New(&vncproxy.Config{TokenHandler: backendToken(t, bannerEcho([]byte("RFB 003.008\n")))})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := websocket.Accept(w, r, upgrader.Options)
			if err != nil {
				return
			}
			adapter := NewAdapter(conn, r)
			defer adapter.Close()
			proxy.ServeWSAdapter(adapter)
		}))
		t.Cleanup(server.Close)

		ctx, conn := dialCoder(t, server.URL)
		defer conn.Close(websocket.StatusNormalClosure, "")
		if got := readBytes(t, ctx, conn, len("RFB 003.008\n")); string(got) != "RFB 003.008\n" {
			t.Fatalf("banner = %q", got)
		}
		payload := patternedPayload(64 * 1024)
		writeMsg(t, ctx, conn, websocket.MessageBinary, payload)
		if got := readBytes(t, ctx, conn, len(payload)); !bytes.Equal(got, payload) {
			t.Fatal("payload mismatch")
		}
	})
}

func TestCoderAdapterReadsAndClose(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		adapter := NewAdapter(conn, r)
		defer adapter.Close()

		payload := patternedPayload(40 * 1024)
		got := make([]byte, 0, len(payload))
		buf := make([]byte, 13)
		for len(got) < len(payload) {
			n, err := adapter.Read(buf)
			if err != nil {
				t.Error(err)
				return
			}
			got = append(got, buf[:n]...)
		}
		if !bytes.Equal(got, payload) {
			t.Error("fragmented read mismatch")
			return
		}
		if _, err := adapter.Write(got); err != nil {
			t.Error(err)
		}
		_ = adapter.Close()
	}))
	t.Cleanup(server.Close)

	ctx, conn := dialCoder(t, server.URL)
	defer conn.Close(websocket.StatusNormalClosure, "")
	payload := patternedPayload(40 * 1024)
	writeMsg(t, ctx, conn, websocket.MessageBinary, payload)
	if got := readBytes(t, ctx, conn, len(payload)); !bytes.Equal(got, payload) {
		t.Fatal("echo mismatch")
	}
}

func TestCoderConcurrentAndDisconnect(t *testing.T) {
	proxy := vncproxy.New(&vncproxy.Config{
		TokenHandler: backendToken(t, duplexConn(16*4096)),
		Upgrader:     &Upgrader{Options: &websocket.AcceptOptions{InsecureSkipVerify: true}},
	})
	ctx, conn := dialProxy(t, proxy)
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
			t.Fatal("timed out")
		}
	}

	_ = conn.Close(websocket.StatusNormalClosure, "")
	waitIdle(t, proxy)
}

func TestCoderUpgradeFailureAndNilAdapter(t *testing.T) {
	proxy := vncproxy.New(&vncproxy.Config{
		Upgrader: &Upgrader{Options: &websocket.AcceptOptions{InsecureSkipVerify: true}},
	})
	rec := httptest.NewRecorder()
	proxy.HTTPHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ws", nil))
	if rec.Code == http.StatusSwitchingProtocols {
		t.Fatal("expected upgrade failure")
	}

	adapter := NewAdapter(nil, nil)
	if adapter.Request() != nil || adapter.RemoteAddr() != nil {
		t.Fatal("nil adapter should be inert")
	}
}

func dialProxy(t *testing.T, proxy *vncproxy.Proxy) (context.Context, *websocket.Conn) {
	t.Helper()
	server := httptest.NewServer(proxy.HTTPHandler())
	t.Cleanup(server.Close)
	return dialCoder(t, server.URL)
}

func dialCoder(t *testing.T, httpURL string) (context.Context, *websocket.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(httpURL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	conn.SetReadLimit(-1)
	return ctx, conn
}

func writeMsg(t *testing.T, ctx context.Context, conn *websocket.Conn, typ websocket.MessageType, payload []byte) {
	t.Helper()
	if err := conn.Write(ctx, typ, payload); err != nil {
		t.Fatal(err)
	}
}

func readBytes(t *testing.T, ctx context.Context, conn *websocket.Conn, n int) []byte {
	t.Helper()
	got := make([]byte, 0, n)
	for len(got) < n {
		_, chunk, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, chunk...)
	}
	return got
}

func backendToken(t *testing.T, handle func(net.Conn)) func(*http.Request) (string, error) {
	addr := startBackend(t, handle)
	return func(*http.Request) (string, error) { return addr, nil }
}

func echoConn(c net.Conn) {
	defer c.Close()
	_, _ = io.Copy(c, c)
}

func bannerEcho(banner []byte) func(net.Conn) {
	return func(c net.Conn) {
		defer c.Close()
		_, _ = c.Write(banner)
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

func waitIdle(t *testing.T, proxy *vncproxy.Proxy) {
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
