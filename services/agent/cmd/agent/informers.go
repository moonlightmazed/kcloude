package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/tools/cache"
)

const controlBaseURL = "http://cluster.internal"

const informerResyncPeriod = 5 * time.Minute

func informerGVRs() []schema.GroupVersionResource {
	return []schema.GroupVersionResource{
		{Version: "v1", Resource: "nodes"},
		{Version: "v1", Resource: "namespaces"},
		{Version: "v1", Resource: "pods"},
		{Group: "apps", Version: "v1", Resource: "deployments"},
		{Group: "apps", Version: "v1", Resource: "statefulsets"},
		{Group: "apps", Version: "v1", Resource: "daemonsets"},
		{Group: "apps", Version: "v1", Resource: "replicasets"},
		{Group: "batch", Version: "v1", Resource: "jobs"},
		{Group: "batch", Version: "v1", Resource: "cronjobs"},
		{Version: "v1", Resource: "services"},
		{Version: "v1", Resource: "serviceaccounts"},
		{Version: "v1", Resource: "endpoints"},
		{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"},
		{Group: "networking.k8s.io", Version: "v1", Resource: "networkpolicies"},
		{Version: "v1", Resource: "configmaps"},
		{Version: "v1", Resource: "secrets"},
		{Version: "v1", Resource: "persistentvolumeclaims"},
		{Version: "v1", Resource: "persistentvolumes"},
		{Group: "storage.k8s.io", Version: "v1", Resource: "storageclasses"},
		{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshots"},
		{Group: "snapshot.storage.k8s.io", Version: "v1", Resource: "volumesnapshotclasses"},
		{Group: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers"},
		{Group: "policy", Version: "v1", Resource: "poddisruptionbudgets"},
		{Version: "v1", Resource: "limitranges"},
		{Version: "v1", Resource: "resourcequotas"},
	}
}

func agentCapabilities() []string {
	return []string{"nodes", "workloads", "network", "config", "storage", "hpa", "informer", "tunnel"}
}

type agentEventSender struct {
	client         *http.Client
	events         chan string
	now            func() time.Time
	mu             sync.Mutex
	lastWatchError map[string]time.Time
}

func newAgentEventSender(client *http.Client) *agentEventSender {
	return &agentEventSender{
		client: client, events: make(chan string, 256),
		now: time.Now, lastWatchError: map[string]time.Time{},
	}
}

func (s *agentEventSender) Notify(reason, resource string) {
	if reason == "watch-error" {
		now := s.now()
		s.mu.Lock()
		if last := s.lastWatchError[resource]; !last.IsZero() && now.Sub(last) < time.Minute {
			s.mu.Unlock()
			return
		}
		s.lastWatchError[resource] = now
		s.mu.Unlock()
	}
	select {
	case s.events <- reason + ":" + resource:
	default:
	}
}

func (s *agentEventSender) Run(ctx context.Context) {
	for {
		var first string
		select {
		case <-ctx.Done():
			return
		case first = <-s.events:
		}
		timer := time.NewTimer(500 * time.Millisecond)
		parts := strings.SplitN(first, ":", 2)
		reason := parts[0]
		resource := ""
		if len(parts) == 2 {
			resource = parts[1]
		}
		for {
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
				goto send
			case next := <-s.events:
				if strings.HasPrefix(next, "watch-error:") {
					reason = "watch-error"
					resource = strings.TrimPrefix(next, "watch-error:")
				}
			}
		}
	send:
		body, _ := json.Marshal(map[string]any{"reason": reason, "resource": resource})
		postCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		_ = postControl(postCtx, s.client, "/__kcloude/event", body)
		cancel()
	}
}

func postControl(ctx context.Context, client *http.Client, path string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, controlBaseURL+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("control request %s returned HTTP %d", path, resp.StatusCode)
	}
	return nil
}

type agentInformerState struct {
	nodeInformer cache.SharedIndexInformer
}

func (s *agentInformerState) nodeInfo() (version string, count int) {
	if s == nil || s.nodeInformer == nil || s.nodeInformer.GetStore() == nil {
		return "", 0
	}
	for _, item := range s.nodeInformer.GetStore().List() {
		object, ok := item.(*unstructured.Unstructured)
		if !ok {
			continue
		}
		count++
		if version == "" {
			if nodeVersion, found, _ := unstructured.NestedString(object.Object, "status", "nodeInfo", "kubeletVersion"); found {
				version = nodeVersion
			}
		}
	}
	return version, count
}

func startAgentInformers(ctx context.Context, dyn dynamic.Interface, sender *agentEventSender) *agentInformerState {
	state := &agentInformerState{}
	for _, gvr := range informerGVRs() {
		gvr := gvr
		listWatch := &cache.ListWatch{
			ListFunc: func(options metav1.ListOptions) (runtime.Object, error) {
				return dyn.Resource(gvr).Namespace(metav1.NamespaceAll).List(ctx, options)
			},
			WatchFunc: func(options metav1.ListOptions) (watch.Interface, error) {
				return dyn.Resource(gvr).Namespace(metav1.NamespaceAll).Watch(ctx, options)
			},
		}
		informer := cache.NewSharedIndexInformer(listWatch, &unstructured.Unstructured{}, informerResyncPeriod, cache.Indexers{
			cache.NamespaceIndex: cache.MetaNamespaceIndexFunc,
		})
		_ = informer.SetWatchErrorHandler(func(_ *cache.Reflector, _ error) {
			sender.Notify("watch-error", gvr.Resource)
		})
		notify := func(_ any) { sender.Notify("resource-changed", gvr.Resource) }
		_, _ = informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
			AddFunc:    notify,
			UpdateFunc: func(_, _ any) { notify(nil) },
			DeleteFunc: notify,
		})
		if gvr.Resource == "nodes" {
			state.nodeInformer = informer
		}
		go informer.Run(ctx.Done())
	}
	return state
}
