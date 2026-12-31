package tunnel

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
)

// Session multiplexes concurrent HTTP/stream connections over one outbound
// WebSocket. Both peers can open streams; Kcloude opens Kubernetes proxy
// streams while the Agent opens heartbeat/event streams.
type Session struct {
	*yamux.Session
	ws      *websocket.Conn
	cancel  context.CancelFunc
	addr    sessionAddr
	once    sync.Once
	servers []*http.Server
}

type sessionAddr struct {
	network string
	address string
}

func (a sessionAddr) Network() string { return a.network }
func (a sessionAddr) String() string  { return a.address }

func sessionConfig() *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.EnableKeepAlive = true
	cfg.KeepAliveInterval = 15 * time.Second
	cfg.ConnectionWriteTimeout = 10 * time.Second
	cfg.StreamOpenTimeout = 15 * time.Second
	cfg.LogOutput = io.Discard
	return cfg
}

func newSession(ws *websocket.Conn, session *yamux.Session, cancel context.CancelFunc) *Session {
	return &Session{
		Session: session,
		ws:      ws,
		cancel:  cancel,
		addr:    sessionAddr{network: "yamux", address: "kcloude-tunnel"},
	}
}

// Server creates the agent-facing yamux server half after the HTTP WebSocket
// upgrade has completed.
func Server(ws *websocket.Conn) (*Session, error) {
	if ws == nil {
		return nil, errors.New("websocket connection is nil")
	}
	ctx, cancel := context.WithCancel(context.Background())
	session, err := yamux.Server(websocket.NetConn(ctx, ws, websocket.MessageBinary), sessionConfig())
	if err != nil {
		cancel()
		_ = ws.Close(websocket.StatusInternalError, "yamux init failed")
		return nil, err
	}
	return newSession(ws, session, cancel), nil
}

// Accept upgrades an HTTP request and returns the server yamux session. It is
// intended for machine endpoints whose transport is authenticated by the
// caller before the WebSocket upgrade.
func Accept(w http.ResponseWriter, r *http.Request) (*Session, error) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return nil, err
	}
	return Server(conn)
}

// AcceptConn upgrades an HTTP request to a raw WebSocket connection for
// non-yamux endpoints such as the browser kubectl shell.
func AcceptConn(w http.ResponseWriter, r *http.Request) (*websocket.Conn, error) {
	return websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
}

// ReadMessage reads one browser/control WebSocket message and reports whether
// it was text. It keeps the concrete WebSocket type out of callers that only
// need a small framed control channel.
func ReadMessage(ctx context.Context, conn *websocket.Conn) (text bool, data []byte, err error) {
	messageType, data, err := conn.Read(ctx)
	return messageType == websocket.MessageText, data, err
}

// WriteText sends one UTF-8 text frame.
func WriteText(ctx context.Context, conn *websocket.Conn, data []byte) error {
	return conn.Write(ctx, websocket.MessageText, data)
}

// WriteBinary sends one binary frame for terminal/streaming payloads.
func WriteBinary(ctx context.Context, conn *websocket.Conn, data []byte) error {
	return conn.Write(ctx, websocket.MessageBinary, data)
}

// Client creates the outbound Agent yamux client half after connecting.
func Client(ws *websocket.Conn) (*Session, error) {
	if ws == nil {
		return nil, errors.New("websocket connection is nil")
	}
	ctx, cancel := context.WithCancel(context.Background())
	session, err := yamux.Client(websocket.NetConn(ctx, ws, websocket.MessageBinary), sessionConfig())
	if err != nil {
		cancel()
		_ = ws.Close(websocket.StatusInternalError, "yamux init failed")
		return nil, err
	}
	return newSession(ws, session, cancel), nil
}

// DialSession connects an outbound Agent and wraps the WebSocket in yamux.
func DialSession(ctx context.Context, rawURL string, headers http.Header) (*Session, *http.Response, error) {
	conn, resp, err := websocket.Dial(ctx, rawURL, &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		return nil, resp, err
	}
	session, err := Client(conn)
	if err != nil {
		return nil, resp, err
	}
	return session, resp, nil
}

func (s *Session) Addr() net.Addr {
	if s == nil {
		return sessionAddr{network: "yamux", address: "closed"}
	}
	return s.addr
}

func (s *Session) Close() error {
	if s == nil {
		return nil
	}
	var first error
	s.once.Do(func() {
		for _, srv := range s.servers {
			_ = srv.Close()
		}
		if s.cancel != nil {
			s.cancel()
		}
		if s.Session != nil {
			if err := s.Session.Close(); err != nil {
				first = err
			}
		}
		if s.ws != nil {
			// Control-plane resets/replacements must not wait for a peer close
			// handshake that an offline or wedged Agent may never answer.
			if err := s.ws.CloseNow(); err != nil && first == nil {
				first = err
			}
		}
	})
	return first
}

// Done closes when the underlying multiplexed session terminates.
func (s *Session) Done() <-chan struct{} {
	if s == nil || s.Session == nil {
		closed := make(chan struct{})
		close(closed)
		return closed
	}
	return s.CloseChan()
}

// ServeHTTP serves an HTTP handler on every stream opened by the peer. It
// returns immediately; the sessions is closed when the outer tunnel closes.
func (s *Session) ServeHTTP(handler http.Handler) {
	if s == nil || s.Session == nil || handler == nil {
		return
	}
	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 15 * time.Second,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	s.servers = append(s.servers, srv)
	go func() {
		// http.Server.Serve closes its listener when it returns. Use a
		// no-op-close wrapper so that this internal Close cannot re-enter
		// Session.Close while Session.Close is closing the same server.
		_ = srv.Serve(streamListener{session: s})
	}()
}

type streamListener struct {
	session *Session
}

func (l streamListener) Accept() (net.Conn, error) {
	return l.session.Session.Accept()
}

func (l streamListener) Close() error {
	return nil
}

func (l streamListener) Addr() net.Addr {
	return l.session.Addr()
}

// NewTransport returns an HTTP transport that opens a fresh yamux stream for
// each request. The resolver is evaluated per dial so a replacement Agent
// connection takes effect immediately without recreating Kubernetes clients.
func NewTransport(resolver func() (*Session, error)) *http.Transport {
	return &http.Transport{
		DisableKeepAlives: true,
		ForceAttemptHTTP2: false,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			if resolver == nil {
				return nil, errors.New("tunnel unavailable")
			}
			session, err := resolver()
			if err != nil {
				return nil, err
			}
			if session == nil || session.Session == nil || session.IsClosed() {
				return nil, errors.New("agent tunnel is disconnected")
			}
			stream, err := session.Session.OpenStream()
			if err != nil {
				return nil, err
			}
			stop := context.AfterFunc(ctx, func() { _ = stream.Close() })
			return &contextConn{Conn: stream, stop: stop}, nil
		},
	}
}

type contextConn struct {
	net.Conn
	stop func() bool
}

func (c *contextConn) Close() error {
	if c.stop != nil {
		c.stop()
	}
	return c.Conn.Close()
}
