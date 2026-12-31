package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/adaptor"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/tunnel"
)

type podTerminalTicket struct {
	cluster   string
	namespace string
	pod       string
	container string
	username  string
	groups    []string
	expiresAt time.Time
}

type podTerminalTicketStore struct {
	mu      sync.Mutex
	tickets map[string]podTerminalTicket
}

var podTerminalTickets = newPodTerminalTicketStore()

func newPodTerminalTicketStore() *podTerminalTicketStore {
	return &podTerminalTicketStore{tickets: map[string]podTerminalTicket{}}
}

func (s *podTerminalTicketStore) issue(ticket podTerminalTicket) (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	raw := "ptt_" + hex.EncodeToString(buf)
	now := time.Now()
	s.mu.Lock()
	for key, value := range s.tickets {
		if now.After(value.expiresAt) {
			delete(s.tickets, key)
		}
	}
	ticket.expiresAt = now.Add(time.Minute)
	s.tickets[raw] = ticket
	s.mu.Unlock()
	return raw, nil
}

func (s *podTerminalTicketStore) consume(raw string) (podTerminalTicket, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ticket, ok := s.tickets[strings.TrimSpace(raw)]
	if !ok {
		return podTerminalTicket{}, false
	}
	delete(s.tickets, raw)
	if time.Now().After(ticket.expiresAt) {
		return podTerminalTicket{}, false
	}
	return ticket, true
}

func podTerminalTicketAction(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
	name, namespace, cluster := actionScope(a)
	clients, err := kubeclient.ClientsForClusterFromContext(ctx, cluster)
	if err != nil {
		return nil, err
	}
	pod, err := clients.Kube.CoreV1().Pods(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	if len(pod.Spec.Containers) == 0 {
		return nil, &terminalError{"Pod 没有可执行容器"}
	}
	container := mapString(a.Body, "container", pod.Spec.Containers[0].Name)
	found := false
	for _, item := range pod.Spec.Containers {
		if item.Name == container {
			found = true
			break
		}
	}
	if !found {
		return nil, &terminalError{"Pod 中不存在指定容器"}
	}
	identity := middleware.IdentityFromContext(ctx)
	username := middleware.ActorFromContext(ctx)
	groups := []string{"system:authenticated"}
	if identity != nil {
		groups = append(groups, identity.Groups...)
	}
	if middleware.IsAdminContext(ctx) {
		groups = append(groups, "system:masters")
	}
	ticket, err := podTerminalTickets.issue(podTerminalTicket{
		cluster: cluster, namespace: namespace, pod: name, container: container,
		username: username, groups: uniqueStrings(groups),
	})
	if err != nil {
		return nil, err
	}
	path := "/v1/pod-terminal?ticket=" + ticket
	base := strings.TrimRight(config.Get("PUBLIC_URL", "http://127.0.0.1:8080"), "/")
	if strings.HasPrefix(strings.ToLower(base), "https://") {
		base = "wss://" + base[len("https://"):]
	} else if strings.HasPrefix(strings.ToLower(base), "http://") {
		base = "ws://" + base[len("http://"):]
	}
	if a.Request != nil {
		a.Request.Response.Header.Set("Cache-Control", "no-store")
	}
	return map[string]any{
		"pod": name, "namespace": namespace, "container": container, "ticket": ticket,
		"wsPath": path, "wsUrl": base + path, "expiresIn": 60,
	}, nil
}

type terminalError struct{ message string }

func (e *terminalError) Error() string { return e.message }

func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

type terminalStream struct {
	ws      interface{}
	write   func([]byte) error
	stdin   chan []byte
	sizes   chan remotecommand.TerminalSize
	pending []byte
}

func (s *terminalStream) Read(p []byte) (int, error) {
	for len(s.pending) == 0 {
		data, ok := <-s.stdin
		if !ok {
			return 0, context.Canceled
		}
		s.pending = data
	}
	n := copy(p, s.pending)
	s.pending = s.pending[n:]
	return n, nil
}

func (s *terminalStream) Write(p []byte) (int, error) {
	if err := s.write(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (s *terminalStream) Next() *remotecommand.TerminalSize {
	size, ok := <-s.sizes
	if !ok {
		return nil
	}
	return &size
}

func podTerminalWSHandler() app.HandlerFunc {
	return adaptor.HertzHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ticket, ok := podTerminalTickets.consume(r.URL.Query().Get("ticket"))
		if !ok {
			http.Error(w, "terminal ticket 无效、已使用或已过期", http.StatusUnauthorized)
			return
		}
		ws, err := tunnel.AcceptConn(w, r)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		clients, err := kubeclient.ClientsForClusterAs(context.Background(), ticket.cluster, ticket.username, ticket.groups)
		if err != nil {
			return
		}
		req := clients.Kube.CoreV1().RESTClient().Post().
			Resource("pods").Name(ticket.pod).Namespace(ticket.namespace).SubResource("exec").
			VersionedParams(&corev1.PodExecOptions{
				Container: ticket.container, Command: []string{"/bin/sh"},
				Stdin: true, Stdout: true, Stderr: true, TTY: true,
			}, scheme.ParameterCodec)
		executor, err := remotecommand.NewSPDYExecutor(clients.RestConfig, http.MethodPost, req.URL())
		if err != nil {
			return
		}
		stream := &terminalStream{
			stdin: make(chan []byte, 32),
			sizes: make(chan remotecommand.TerminalSize, 8),
			write: func(data []byte) error {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				return tunnel.WriteBinary(ctx, ws, data)
			},
		}
		go func() {
			defer close(stream.stdin)
			for {
				text, data, err := tunnel.ReadMessage(context.Background(), ws)
				if err != nil {
					return
				}
				if text && strings.HasPrefix(strings.TrimSpace(string(data)), "{") {
					var resize struct {
						Type string `json:"type"`
						Cols int    `json:"cols"`
						Rows int    `json:"rows"`
					}
					if json.Unmarshal(data, &resize) == nil && resize.Type == "resize" && resize.Cols > 0 && resize.Rows > 0 {
						stream.sizes <- remotecommand.TerminalSize{Width: uint16(resize.Cols), Height: uint16(resize.Rows)}
						continue
					}
				}
				select {
				case stream.stdin <- data:
				default:
				}
			}
		}()
		err = executor.StreamWithContext(context.Background(), remotecommand.StreamOptions{
			Stdin: stream, Stdout: stream, Stderr: stream, Tty: true, TerminalSizeQueue: stream,
		})
		if err != nil {
			logger.Printf("[workload] pod terminal %s/%s: %v", ticket.namespace, ticket.pod, err)
			msg, _ := json.Marshal(map[string]any{"type": "error", "message": err.Error()})
			_ = tunnel.WriteBinary(context.Background(), ws, msg)
		}
	}))
}
