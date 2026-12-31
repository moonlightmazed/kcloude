package main

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/common/adaptor"
	"k8s.io/client-go/rest"

	"kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/response"
	"kcloude/kcloude-common/tunnel"
)

type clusterRuntime struct {
	conn     *sql.DB
	registry *agentRegistry
}

func clusterKubeProxyTransport(config *rest.Config, upgrade bool) (http.RoundTripper, error) {
	if upgrade {
		tlsConfig, err := rest.TLSConfigFor(config)
		if err != nil {
			return nil, err
		}
		base := http.DefaultTransport.(*http.Transport).Clone()
		base.TLSClientConfig = tlsConfig
		base.ForceAttemptHTTP2 = false
		base.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
		return rest.HTTPWrappersForConfig(config, base)
	}
	return rest.TransportFor(config)
}

func resolveClusterRef(ctx context.Context, conn *sql.DB, ref string) (uint64, map[string]any, error) {
	ref, err := url.PathUnescape(strings.TrimSpace(ref))
	if err != nil {
		return 0, nil, fmt.Errorf("无效集群标识")
	}
	if strings.HasPrefix(ref, "c-") {
		return clusterRecordByClusterID(ctx, conn, ref)
	}
	var id uint64
	var raw []byte
	err = conn.QueryRowContext(ctx, "SELECT id, data FROM `cluster_clusters` WHERE name = ? ORDER BY id LIMIT 1", ref).Scan(&id, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, fmt.Errorf("集群不存在")
	}
	if err != nil {
		return 0, nil, err
	}
	data := map[string]any{}
	if err := json.Unmarshal(raw, &data); err != nil {
		return 0, nil, err
	}
	data["_id"] = id
	return id, data, nil
}

func hertzHeaderValues(c *app.RequestContext, key string) []string {
	out := make([]string, 0)
	c.Request.Header.VisitAll(func(name, value []byte) {
		if strings.EqualFold(string(name), key) {
			out = append(out, string(value))
		}
	})
	return out
}

func (runtime *clusterRuntime) internalK8sProxy(ctx context.Context, c *app.RequestContext) {
	rawPath := string(c.Request.URI().Path())
	restPath := strings.TrimPrefix(rawPath, "/internal/k8s-proxy/")
	if restPath == rawPath {
		response.Fail(c, http.StatusNotFound, "代理路径无效")
		return
	}
	slash := strings.IndexByte(restPath, '/')
	ref := restPath
	downstreamPath := "/"
	if slash >= 0 {
		ref = restPath[:slash]
		downstreamPath = restPath[slash:]
	}
	_, cluster, err := resolveClusterRef(ctx, runtime.conn, ref)
	if err != nil {
		status := http.StatusBadGateway
		if strings.Contains(err.Error(), "不存在") {
			status = http.StatusNotFound
		}
		response.Fail(c, status, err.Error())
		return
	}
	clusterID := targetName(cluster["clusterId"])
	query := string(c.Request.URI().QueryString())

	var transport http.RoundTripper
	var target *url.URL
	mode := targetName(cluster["importMode"])
	if mode == "agent" || (mode == "" && targetName(cluster["kubeconfigEnc"]) == "") {
		if runtime.registry.Get(clusterID) == nil {
			response.Fail(c, http.StatusServiceUnavailable, "集群 Agent 未连接")
			return
		}
		transport = tunnel.NewTransport(runtime.registry.Resolver(clusterID))
		target = &url.URL{Scheme: "http", Host: "agent.internal"}
	} else {
		enc := targetName(cluster["kubeconfigEnc"])
		if enc == "" || enc == "<nil>" {
			response.Fail(c, http.StatusServiceUnavailable, "集群未配置访问凭据")
			return
		}
		plain, err := k8s.DecryptSecret(enc)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "解密集群凭据失败")
			return
		}
		clients, err := k8s.NewClients([]byte(plain), targetName(cluster["kubeconfigContext"]))
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, err.Error())
			return
		}
		user := strings.TrimSpace(string(c.GetHeader("Impersonate-User")))
		if user != "" {
			clients, err = clients.AsUser(user, hertzHeaderValues(c, "Impersonate-Group"))
			if err != nil {
				response.Fail(c, http.StatusBadRequest, err.Error())
				return
			}
		}
		upgrade := strings.TrimSpace(string(c.GetHeader("Upgrade"))) != ""
		kubeTransport, err := clusterKubeProxyTransport(clients.RestConfig, upgrade)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, err.Error())
			return
		}
		transport = kubeTransport
		target, err = url.Parse(strings.TrimRight(clients.RestConfig.Host, "/"))
		if err != nil || target.Host == "" {
			response.Fail(c, http.StatusInternalServerError, "集群 API Server 地址无效")
			return
		}
	}

	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.Transport = transport
	proxy.FlushInterval = -1
	proxy.Director = nil
	proxy.Rewrite = func(pr *httputil.ProxyRequest) {
		pr.Out.URL.Scheme = target.Scheme
		pr.Out.URL.Host = target.Host
		pr.Out.URL.Path = downstreamPath
		pr.Out.URL.RawPath = ""
		pr.Out.URL.RawQuery = query
		pr.Out.Host = target.Host
		pr.Out.Header.Del("X-Internal-Token")
		pr.Out.Header.Del("X-Gateway-Auth")
		pr.Out.Header.Del("Authorization")
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		logger.Printf("[cluster] Kubernetes 代理失败 cluster=%s: %v", targetName(cluster["name"]), err)
		http.Error(w, "集群连接失败: "+err.Error(), http.StatusServiceUnavailable)
	}
	adaptor.HertzHandler(proxy)(ctx, c)
}
