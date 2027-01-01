package vncproxy

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"
)

type TokenHandler func(r *http.Request) (addr string, err error)

// Config represents vnc proxy config
type Config struct {
	LogLevel    uint32
	Logger      Logger
	DialTimeout time.Duration
	TokenHandler

	// Upgrader optionally upgrades HTTP connections for HTTPHandler.
	// When nil, HTTPHandler uses golang.org/x/net/websocket.
	Upgrader WebSocketUpgrader
}

// Proxy represents vnc proxy
type Proxy struct {
	logLevel     uint32
	logger       *logger
	dialTimeout  time.Duration // Timeout for connecting to each target vnc server
	peers        map[*peer]struct{}
	l            sync.RWMutex
	tokenHandler TokenHandler
	upgrader     WebSocketUpgrader
}

// New returns a vnc proxy
// If token handler is nil, vnc backend address will always be :5901
func New(conf *Config) *Proxy {
	if conf == nil {
		conf = &Config{}
	}
	if conf.TokenHandler == nil {
		conf.TokenHandler = func(r *http.Request) (addr string, err error) {
			return ":5901", nil
		}
	}

	return &Proxy{
		logLevel:     conf.LogLevel,
		logger:       NewLogger(conf.LogLevel, conf.Logger),
		dialTimeout:  conf.DialTimeout,
		peers:        make(map[*peer]struct{}),
		l:            sync.RWMutex{},
		tokenHandler: conf.TokenHandler,
		upgrader:     conf.Upgrader,
	}
}

// ServeWS provides websocket handler
func (p *Proxy) ServeWS(ws *websocket.Conn) {
	p.ServeWSAdapter(NewNetWebSocketAdapter(ws))
}

// ServeWSAdapter proxies an upgraded WebSocket connection using any
// WebSocketAdapter implementation. The caller retains ownership of ws and
// should close it when ServeWSAdapter returns if the surrounding server does
// not already do so.
func (p *Proxy) ServeWSAdapter(ws WebSocketAdapter) {
	p.logger.Debugf("ServeWS")

	if ws == nil {
		p.logger.Infof("websocket connection is nil")
		return
	}

	r := ws.Request()
	if r == nil {
		r = &http.Request{}
	}
	p.logger.Debugf("request url: %v", r.URL)

	stop := context.AfterFunc(r.Context(), func() {
		_ = ws.Close()
	})
	defer stop()

	// get vnc backend server addr
	addr, err := p.tokenHandler(r)
	if err != nil {
		p.logger.Infof("get vnc backend failed: %v", err)
		return
	}

	peer, err := newPeer(ws, addr, p.dialTimeout)
	if err != nil {
		p.logger.Infof("new vnc peer failed: %v", err)
		return
	}

	p.addPeer(peer)
	defer func() {
		p.logger.Info("close peer")
		p.deletePeer(peer)
	}()

	// Wait for either direction to finish so a VNC backend disconnect tears
	// the session down instead of leaving the WebSocket blocked in Read.
	copyErr := make(chan error, 2)
	go func() {
		copyErr <- peer.ReadTarget()
	}()
	go func() {
		copyErr <- peer.ReadSource()
	}()

	if err = <-copyErr; err != nil {
		if strings.Contains(err.Error(), "use of closed network connection") {
			return
		}
		p.logger.Info(err)
	}
}

// HTTPHandler returns an HTTP handler that upgrades requests and proxies them.
// If Config.Upgrader is set, that upgrader is used. Otherwise the handler uses
// golang.org/x/net/websocket, matching ServeWS.
func (p *Proxy) HTTPHandler() http.Handler {
	if p.upgrader != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ws, err := p.upgrader.Upgrade(w, r)
			if err != nil {
				p.logger.Infof("websocket upgrade failed: %v", err)
				return
			}
			if ws == nil {
				p.logger.Infof("websocket upgrade returned nil connection")
				return
			}
			defer ws.Close()
			p.ServeWSAdapter(ws)
		})
	}
	return websocket.Handler(p.ServeWS)
}

func (p *Proxy) addPeer(peer *peer) {
	p.l.Lock()
	p.peers[peer] = struct{}{}
	p.l.Unlock()
}

func (p *Proxy) deletePeer(peer *peer) {
	p.l.Lock()
	delete(p.peers, peer)
	peer.Close()
	p.l.Unlock()
}

func (p *Proxy) Peers() map[*peer]struct{} {
	p.l.RLock()
	defer p.l.RUnlock()
	peers := make(map[*peer]struct{}, len(p.peers))
	for peer := range p.peers {
		peers[peer] = struct{}{}
	}
	return peers
}
