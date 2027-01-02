package main

import (
	"net/http/httptest"
	"testing"

	"example/internal/proxytest"
)

func TestNetHTTPProxy(t *testing.T) {
	server := httptest.NewServer(handler(proxytest.Proxy(t)))
	t.Cleanup(server.Close)
	proxytest.AssertEcho(t, server.URL+"/ws")
}
