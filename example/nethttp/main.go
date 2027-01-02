package main

import (
	"log"
	"net/http"

	"github.com/evangwt/go-vncproxy"
)

func handler(proxy *vncproxy.Proxy) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/ws", proxy.HTTPHandler())
	return mux
}

func main() {
	proxy := vncproxy.New(&vncproxy.Config{
		TokenHandler: func(*http.Request) (string, error) { return ":5901", nil },
	})
	log.Fatal(http.ListenAndServe(":8080", handler(proxy)))
}
