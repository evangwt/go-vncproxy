module github.com/evangwt/go-vncproxy/example/gorilla

go 1.25.0

require (
	github.com/evangwt/go-vncproxy v0.0.0
	github.com/gorilla/websocket v1.5.3
)

require (
	github.com/evangwt/go-bufcopy v0.1.1 // indirect
	github.com/pkg/errors v0.9.1 // indirect
	golang.org/x/net v0.55.0 // indirect
)

replace github.com/evangwt/go-vncproxy => ../..
