package vncproxy

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

func TestMessageReaderStreamsAcrossSmallBuffers(t *testing.T) {
	payloads := [][]byte{
		[]byte("hello"),
		[]byte(" "),
		[]byte("websocket"),
	}
	i := 0
	reader := NewMessageReader(func() ([]byte, error) {
		if i >= len(payloads) {
			return nil, io.EOF
		}
		msg := payloads[i]
		i++
		return msg, nil
	})

	var got bytes.Buffer
	buf := make([]byte, 3)
	for {
		n, err := reader.Read(buf)
		if n > 0 {
			got.Write(buf[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Read failed: %v", err)
		}
	}

	if got.String() != "hello websocket" {
		t.Fatalf("got %q, want %q", got.String(), "hello websocket")
	}
}

func TestMessageReaderKeepsLeftoverBytes(t *testing.T) {
	reader := NewMessageReader(func() ([]byte, error) {
		return []byte("abcdef"), nil
	})

	buf := make([]byte, 2)
	n, err := reader.Read(buf)
	if err != nil {
		t.Fatalf("first Read failed: %v", err)
	}
	if n != 2 || string(buf[:n]) != "ab" {
		t.Fatalf("first Read = %q, want %q", buf[:n], "ab")
	}

	n, err = reader.Read(buf)
	if err != nil {
		t.Fatalf("second Read failed: %v", err)
	}
	if n != 2 || string(buf[:n]) != "cd" {
		t.Fatalf("second Read = %q, want %q", buf[:n], "cd")
	}
}

func TestMessageReaderSkipsEmptyPayloads(t *testing.T) {
	calls := 0
	reader := NewMessageReader(func() ([]byte, error) {
		calls++
		switch calls {
		case 1:
			return []byte{}, nil
		case 2:
			return []byte("ok"), nil
		default:
			return nil, io.EOF
		}
	})

	buf := make([]byte, 8)
	n, err := reader.Read(buf)
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	if string(buf[:n]) != "ok" {
		t.Fatalf("got %q, want %q", buf[:n], "ok")
	}
}

func TestMessageReaderPropagatesError(t *testing.T) {
	want := errors.New("boom")
	reader := NewMessageReader(func() ([]byte, error) {
		return nil, want
	})

	_, err := reader.Read(make([]byte, 4))
	if !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
}

func TestMessageReaderEmptyBuffer(t *testing.T) {
	reader := NewMessageReader(func() ([]byte, error) {
		t.Fatal("next should not be called for an empty buffer")
		return nil, nil
	})
	n, err := reader.Read(nil)
	if n != 0 || err != nil {
		t.Fatalf("Read(nil) = (%d, %v), want (0, nil)", n, err)
	}
}
