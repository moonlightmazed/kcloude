package tunnel

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func websocketPipe(t *testing.T) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	serverConn := make(chan *websocket.Conn, 1)
	serverErr := make(chan error, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			serverErr <- err
			return
		}
		serverConn <- conn
	}))
	t.Cleanup(ts.Close)
	client, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(ts.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial websocket: %v", err)
	}
	select {
	case conn := <-serverConn:
		return conn, client
	case err := <-serverErr:
		t.Fatalf("upgrade websocket: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for server websocket")
		return nil, nil
	}
	return nil, nil
}

func newPipe(t *testing.T, handler http.Handler) (*Session, *Session, func()) {
	t.Helper()
	serverWS, clientWS := websocketPipe(t)
	serverSession, err := Server(serverWS)
	if err != nil {
		t.Fatalf("server session: %v", err)
	}
	clientSession, err := Client(clientWS)
	if err != nil {
		t.Fatalf("client session: %v", err)
	}
	if handler != nil {
		go clientSession.ServeHTTP(handler)
	}
	return serverSession, clientSession, func() {
		_ = serverSession.Close()
		_ = clientSession.Close()
	}
}

func TestSessionMultiplexesConcurrentRequests(t *testing.T) {
	serverSession, clientSession, closePipe := newPipe(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(25 * time.Millisecond)
		_, _ = io.WriteString(w, r.URL.Query().Get("id"))
	}))
	defer closePipe()
	transport := NewTransport(func() (*Session, error) { return serverSession, nil })
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}

	const count = 24
	var wg sync.WaitGroup
	errs := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			resp, err := client.Get(fmt.Sprintf("http://agent.internal/echo?id=%d", i))
			if err != nil {
				errs <- err
				return
			}
			defer resp.Body.Close()
			body, _ := io.ReadAll(resp.Body)
			if string(body) != fmt.Sprint(i) {
				errs <- fmt.Errorf("body = %q, want %d", body, i)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	_ = clientSession
}

func TestRequestCancellationClosesStreamAndHandlerContext(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	serverSession, _, closePipe := newPipe(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		flusher, _ := w.(http.Flusher)
		_, _ = io.WriteString(w, "chunk-1\n")
		if flusher != nil {
			flusher.Flush()
		}
		<-r.Context().Done()
		close(canceled)
	}))
	defer closePipe()
	transport := NewTransport(func() (*Session, error) { return serverSession, nil })
	defer transport.CloseIdleConnections()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://agent.internal/stream", nil)
	resp, err := (&http.Client{Transport: transport}).Do(req)
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || line != "chunk-1\n" {
		t.Fatalf("first chunk = %q, %v", line, err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not start")
	}
	cancel()
	_ = resp.Body.Close()
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("canceling the request did not close the yamux stream/agent handler context")
	}
}

func TestTransportUsesLatestSessionAfterReconnect(t *testing.T) {
	firstServer, firstClient, closeFirst := newPipe(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "first")
	}))
	defer closeFirst()
	var mu sync.RWMutex
	current := firstServer
	currentErr := error(nil)
	transport := NewTransport(func() (*Session, error) {
		mu.RLock()
		defer mu.RUnlock()
		return current, currentErr
	})
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	resp, err := client.Get("http://agent.internal/id")
	if err != nil {
		t.Fatalf("first request: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "first" {
		t.Fatalf("first body = %q", body)
	}
	_ = firstServer.Close()
	_ = firstClient.Close()

	secondServer, _, closeSecond := newPipe(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "second")
	}))
	defer closeSecond()
	mu.Lock()
	current = secondServer
	mu.Unlock()
	resp, err = client.Get("http://agent.internal/id")
	if err != nil {
		t.Fatalf("request after reconnect: %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "second" {
		t.Fatalf("second body = %q", body)
	}
}

func TestTransportReturnsErrorWhenNoSession(t *testing.T) {
	transport := NewTransport(func() (*Session, error) { return nil, fmt.Errorf("offline") })
	defer transport.CloseIdleConnections()
	_, err := (&http.Client{Transport: transport, Timeout: time.Second}).Get("http://agent.internal/")
	if err == nil || !strings.Contains(err.Error(), "offline") {
		t.Fatalf("err = %v, want offline resolver error", err)
	}
}

// Compile-time guard: yamux sessions must be accepted by http.Server.
var _ net.Listener = (*Session)(nil)
