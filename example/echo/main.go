package main

import (
	"log"
	"net/http"

	"github.com/evangwt/go-vncproxy"
	"github.com/labstack/echo/v4"
)

func handler(proxy *vncproxy.Proxy) http.Handler {
	e := echo.New()
	e.HideBanner = true
	e.Any("/ws", echo.WrapHandler(proxy.HTTPHandler()))
	return e
}

func main() {
	proxy := vncproxy.New(&vncproxy.Config{
		TokenHandler: func(*http.Request) (string, error) { return ":5901", nil },
	})
	log.Fatal(http.ListenAndServe(":8080", handler(proxy)))
}
