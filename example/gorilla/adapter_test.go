package gorilla

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/evangwt/go-vncproxy"
	"github.com/gorilla/websocket"
)

func TestGorillaProxy(t *testing.T) {
	upgrader := &Upgrader{Upgrader: websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}}

	t.Run("http handler", func(t *testing.T) {
		proxy := vncproxy.New(&vncproxy.Config{
			TokenHandler: backendToken(t, echoConn),
			Upgrader:     upgrader,
		})
		conn := dialProxy(t, proxy)
		defer conn.Close()

		payload := patternedPayload(128 * 1024)
		writeMsg(t, conn, websocket.BinaryMessage, payload)
		if got := readBytes(t, conn, len(payload)); !bytes.Equal(got, payload) {
			t.Fatal("payload mismatch")
		}
		writeMsg(t, conn, websocket.TextMessage, []byte("text-frame"))
		if got := readBytes(t, conn, len("text-frame")); string(got) != "text-frame" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("custom handler", func(t *testing.T) {
		proxy := vncproxy.New(&vncproxy.Config{TokenHandler: backendToken(t, bannerEcho([]byte("RFB 003.008\n")))})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := upgrader.Upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			adapter := NewAdapter(conn, r)
			defer adapter.Close()
			proxy.ServeWSAdapter(adapter)
		}))
		t.Cleanup(server.Close)

		conn := dialGorilla(t, server.URL)
		defer conn.Close()
		if got := readBytes(t, conn, len("RFB 003.008\n")); string(got) != "RFB 003.008\n" {
			t.Fatalf("banner = %q", got)
		}
		payload := patternedPayload(64 * 1024)
		writeMsg(t, conn, websocket.BinaryMessage, payload)
		if got := readBytes(t, conn, len(payload)); !bytes.Equal(got, payload) {
			t.Fatal("payload mismatch")
		}
	})
}

func TestGorillaAdapterReadsAndClose(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}).Upgrade(w, r, nil)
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

	conn := dialGorilla(t, server.URL)
	defer conn.Close()
	payload := patternedPayload(40 * 1024)
	writeMsg(t, conn, websocket.BinaryMessage, payload)
	if got := readBytes(t, conn, len(payload)); !bytes.Equal(got, payload) {
		t.Fatal("echo mismatch")
	}
}

func TestGorillaConcurrentAndDisconnect(t *testing.T) {
	proxy := vncproxy.New(&vncproxy.Config{
		TokenHandler: backendToken(t, duplexConn(16*4096)),
		Upgrader:     &Upgrader{Upgrader: websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}},
	})
	conn := dialProxy(t, proxy)
	defer conn.Close()

	done := make(chan error, 2)
	go func() {
		for i := 0; i < 16; i++ {
			if err := conn.WriteMessage(websocket.BinaryMessage, patternedPayload(4096)); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	go func() {
		got := 0
		for got < 16*4096 {
			_, chunk, err := conn.ReadMessage()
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

	conn.Close()
	waitIdle(t, proxy)
}

func TestGorillaUpgradeFailure(t *testing.T) {
	proxy := vncproxy.New(&vncproxy.Config{
		Upgrader: &Upgrader{Upgrader: websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}},
	})
	rec := httptest.NewRecorder()
	proxy.HTTPHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ws", nil))
	if rec.Code == http.StatusSwitchingProtocols {
		t.Fatal("expected upgrade failure")
	}
}

func dialProxy(t *testing.T, proxy *vncproxy.Proxy) *websocket.Conn {
	t.Helper()
	server := httptest.NewServer(proxy.HTTPHandler())
	t.Cleanup(server.Close)
	return dialGorilla(t, server.URL)
}

func dialGorilla(t *testing.T, httpURL string) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(httpURL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	return conn
}

func writeMsg(t *testing.T, conn *websocket.Conn, typ int, payload []byte) {
	t.Helper()
	if err := conn.WriteMessage(typ, payload); err != nil {
		t.Fatal(err)
	}
}

func readBytes(t *testing.T, conn *websocket.Conn, n int) []byte {
	t.Helper()
	got := make([]byte, 0, n)
	for len(got) < n {
		_, chunk, err := conn.ReadMessage()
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
