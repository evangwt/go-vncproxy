package main

import (
	"log"
	"net/http"

	"github.com/evangwt/go-vncproxy"
	"github.com/gin-gonic/gin"
)

func handler(proxy *vncproxy.Proxy) http.Handler {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.GET("/ws", gin.WrapH(proxy.HTTPHandler()))
	return r
}

func main() {
	proxy := vncproxy.New(&vncproxy.Config{
		TokenHandler: func(*http.Request) (string, error) { return ":5901", nil },
	})
	log.Fatal(http.ListenAndServe(":8080", handler(proxy)))
}
