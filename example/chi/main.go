package main

import (
	"log"
	"net/http"

	"github.com/evangwt/go-vncproxy"
	"github.com/go-chi/chi/v5"
)

func handler(proxy *vncproxy.Proxy) http.Handler {
	r := chi.NewRouter()
	r.Handle("/ws", proxy.HTTPHandler())
	return r
}

func main() {
	proxy := vncproxy.New(&vncproxy.Config{
		TokenHandler: func(*http.Request) (string, error) { return ":5901", nil },
	})
	log.Fatal(http.ListenAndServe(":8080", handler(proxy)))
}
