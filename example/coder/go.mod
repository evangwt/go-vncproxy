module github.com/evangwt/go-vncproxy/example/coder

go 1.25.0

require (
	github.com/coder/websocket v1.8.14
	github.com/evangwt/go-vncproxy v0.0.0
)

require (
	github.com/evangwt/go-bufcopy v0.1.1 // indirect
	github.com/pkg/errors v0.9.1 // indirect
	golang.org/x/net v0.58.0 // indirect
)

replace github.com/evangwt/go-vncproxy => ../..
