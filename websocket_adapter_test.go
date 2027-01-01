package vncproxy

import (
	"errors"
	"io"
	"testing"
)

func TestMessageReader(t *testing.T) {
	t.Run("streams across small buffers", func(t *testing.T) {
		msgs := [][]byte{[]byte("hello"), []byte(" "), {}, []byte("websocket")}
		i := 0
		r := NewMessageReader(func() ([]byte, error) {
			if i >= len(msgs) {
				return nil, io.EOF
			}
			msg := msgs[i]
			i++
			return msg, nil
		})

		got, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "hello websocket" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("keeps leftover bytes", func(t *testing.T) {
		r := NewMessageReader(func() ([]byte, error) { return []byte("abcdef"), nil })
		buf := make([]byte, 2)
		if n, err := r.Read(buf); err != nil || string(buf[:n]) != "ab" {
			t.Fatalf("first read = %q, %v", buf[:n], err)
		}
		if n, err := r.Read(buf); err != nil || string(buf[:n]) != "cd" {
			t.Fatalf("second read = %q, %v", buf[:n], err)
		}
	})

	t.Run("propagates error", func(t *testing.T) {
		want := errors.New("boom")
		_, err := NewMessageReader(func() ([]byte, error) { return nil, want }).Read(make([]byte, 4))
		if !errors.Is(err, want) {
			t.Fatalf("got %v, want %v", err, want)
		}
	})

	t.Run("empty buffer", func(t *testing.T) {
		r := NewMessageReader(func() ([]byte, error) {
			t.Fatal("next should not be called")
			return nil, nil
		})
		if n, err := r.Read(nil); n != 0 || err != nil {
			t.Fatalf("Read(nil) = (%d, %v)", n, err)
		}
	})
}
