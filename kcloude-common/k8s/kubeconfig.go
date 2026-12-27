package k8s

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"k8s.io/client-go/tools/clientcmd/api"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
)

// Clients 聚合 typed / dynamic 客户端，供各服务按集群访问 Kubernetes API。
type Clients struct {
	Kube       kubernetes.Interface
	Dynamic    dynamic.Interface
	RestConfig *rest.Config
}

// InspectKubeconfig 解析 kubeconfig 内容，返回当前上下文、集群名与 API Server。
func InspectKubeconfig(content []byte) (contextName, clusterName, server string, err error) {
	cfg, err := clientcmd.Load(content)
	if err != nil {
		return "", "", "", fmt.Errorf("解析 kubeconfig 失败: %w", err)
	}
	if cfg == nil {
		return "", "", "", fmt.Errorf("kubeconfig 为空")
	}
	contextName = strings.TrimSpace(cfg.CurrentContext)
	if contextName == "" {
		contextName = "default"
	}
	return inspectLoaded(cfg, contextName)
}

// InspectContext 解析 kubeconfig 中指定上下文对应的集群名与 API Server；contextName 为空时使用当前上下文。
// 用于导入时让用户在多集群 kubeconfig 中选择要接入的上下文。
func InspectContext(content []byte, contextName string) (ctxName, clusterName, server string, err error) {
	cfg, err := clientcmd.Load(content)
	if err != nil {
		return "", "", "", fmt.Errorf("解析 kubeconfig 失败: %w", err)
	}
	if cfg == nil {
		return "", "", "", fmt.Errorf("kubeconfig 为空")
	}
	ctxName = strings.TrimSpace(contextName)
	if ctxName == "" {
		ctxName = strings.TrimSpace(cfg.CurrentContext)
	}
	if ctxName == "" {
		return "", "", "", fmt.Errorf("kubeconfig 未设置 current-context，请指定要使用的上下文")
	}
	return inspectLoaded(cfg, ctxName)
}

// ListContexts 返回 kubeconfig 中的全部上下文名称，供导入界面选择。
func ListContexts(content []byte) (current string, names []string, err error) {
	cfg, err := clientcmd.Load(content)
	if err != nil {
		return "", nil, fmt.Errorf("解析 kubeconfig 失败: %w", err)
	}
	if cfg == nil {
		return "", nil, fmt.Errorf("kubeconfig 为空")
	}
	names = make([]string, 0, len(cfg.Contexts))
	for name := range cfg.Contexts {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.TrimSpace(cfg.CurrentContext), names, nil
}

func inspectLoaded(cfg *api.Config, contextName string) (ctxName, clusterName, server string, err error) {
	ctxObj, ok := cfg.Contexts[contextName]
	if !ok || ctxObj == nil {
		return "", "", "", fmt.Errorf("kubeconfig 中不存在上下文 %q", contextName)
	}
	clusterName = strings.TrimSpace(ctxObj.Cluster)
	if clusterName == "" {
		clusterName = contextName
	}
	if clusterObj, ok := cfg.Clusters[clusterName]; ok && clusterObj != nil {
		server = clusterObj.Server
	}
	return contextName, clusterName, server, nil
}

// NewClients 根据 kubeconfig 内容和指定上下文创建客户端。
func NewClients(kubeconfig []byte, contextName string) (*Clients, error) {
	cfg, err := clientcmd.Load(kubeconfig)
	if err != nil {
		return nil, fmt.Errorf("解析 kubeconfig 失败: %w", err)
	}
	if contextName != "" {
		if _, ok := cfg.Contexts[contextName]; !ok {
			return nil, fmt.Errorf("kubeconfig 中不存在上下文 %q", contextName)
		}
		cfg.CurrentContext = contextName
	}
	restCfg, err := clientcmd.NewDefaultClientConfig(*cfg, &clientcmd.ConfigOverrides{}).ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("生成 Kubernetes 客户端配置失败: %w", err)
	}
	restCfg.Timeout = 15 * time.Second
	restCfg.QPS = 50
	restCfg.Burst = 100
	return clientsForRestConfig(restCfg)
}

func clientsForRestConfig(restCfg *rest.Config) (*Clients, error) {
	typed, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		return nil, fmt.Errorf("创建 Kubernetes typed 客户端失败: %w", err)
	}
	dyn, err := dynamic.NewForConfig(restCfg)
	if err != nil {
		return nil, fmt.Errorf("创建 Kubernetes dynamic 客户端失败: %w", err)
	}
	return &Clients{Kube: typed, Dynamic: dyn, RestConfig: restCfg}, nil
}

// NewClientsFromFile 从本地 kubeconfig 文件创建客户端。
func NewClientsFromFile(path, contextName string) (*Clients, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取 kubeconfig %s 失败: %w", path, err)
	}
	return NewClients(raw, contextName)
}

func localKubeconfigPath() (string, error) {
	if env := strings.TrimSpace(os.Getenv("KUBECONFIG")); env != "" {
		for _, part := range filepath.SplitList(env) {
			p := strings.TrimSpace(part)
			if p == "" {
				continue
			}
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				return p, nil
			}
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	p := filepath.Join(home, ".kube", "config")
	if _, err := os.Stat(p); err != nil {
		return "", fmt.Errorf("未找到本地 kubeconfig")
	}
	return p, nil
}

func clusterServiceURL() string {
	return strings.TrimRight(config.Get("SVC_CLUSTER", "http://127.0.0.1:9001"), "/")
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (fn roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

// internalProxyConfig points client-go at the cluster service's authenticated
// Kubernetes proxy. It intentionally carries no downstream credential: the
// cluster service chooses the saved kubeconfig or Agent tunnel and applies
// the impersonation headers added by client-go.
func internalProxyConfig(clusterName string) *rest.Config {
	restCfg := &rest.Config{
		Host:    clusterServiceURL() + "/internal/k8s-proxy/" + url.PathEscape(strings.TrimSpace(clusterName)),
		Timeout: 15 * time.Second,
		QPS:     50,
		Burst:   100,
	}
	restCfg.WrapTransport = func(base http.RoundTripper) http.RoundTripper {
		return roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			clone := req.Clone(req.Context())
			// Apply internal authentication only to the platform hop. The
			// cluster service strips these headers before forwarding.
			middleware.ApplyInternalHeaders(clone.Header, config.InternalToken(), config.JWTSecret())
			return base.RoundTrip(clone)
		})
	}
	return restCfg
}

type kubeconfigBundle struct {
	Name       string `json:"name"`
	Context    string `json:"context"`
	Kubeconfig string `json:"kubeconfig"`
}

// FetchClusterKubeconfig 通过 cluster 服务内部接口获取某集群的明文 kubeconfig 与上下文。
func FetchClusterKubeconfig(ctx context.Context, clusterName string) (content, contextName string, err error) {
	if strings.TrimSpace(clusterName) == "" {
		return "", "", fmt.Errorf("集群名称为空")
	}
	client := &http.Client{Timeout: 3 * time.Second}
	endpoint := clusterServiceURL() + "/internal/kubeconfig?name=" + url.QueryEscape(clusterName)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", "", err
	}
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("读取集群 kubeconfig 失败: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode == http.StatusNotFound {
		return "", "", fmt.Errorf("集群 %s 未保存 kubeconfig", clusterName)
	}
	if resp.StatusCode >= 300 {
		return "", "", fmt.Errorf("读取集群 kubeconfig 失败: HTTP %d", resp.StatusCode)
	}
	var envelope struct {
		Code    int              `json:"code"`
		Message string           `json:"message"`
		Data    kubeconfigBundle `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return "", "", fmt.Errorf("解析集群凭据失败: %w", err)
	}
	if envelope.Code != 0 {
		return "", "", fmt.Errorf("读取集群 kubeconfig 失败: %s", envelope.Message)
	}
	bundle := envelope.Data
	if strings.TrimSpace(bundle.Kubeconfig) == "" {
		return "", "", fmt.Errorf("集群 %s 未保存 kubeconfig", clusterName)
	}
	return bundle.Kubeconfig, bundle.Context, nil
}

// ClientsForCluster 返回指定集群的客户端。
// 集群凭据必须来自 cluster 服务中加密保存的 kubeconfig。仅当显式设置
// KUBECONFIG_ALLOW_LOCAL=1 时，才允许本地开发回退到本机 KUBECONFIG。
func ClientsForCluster(ctx context.Context, clusterName string) (*Clients, error) {
	clusterName = strings.TrimSpace(clusterName)
	if clusterName == "" {
		if !allowLocalKubeconfig() {
			return nil, fmt.Errorf("集群名称为空")
		}
		return localClients("")
	}
	_ = ctx
	return clientsForRestConfig(internalProxyConfig(clusterName))
}

// ClientsForClusterAs returns a Kubernetes client impersonating the request
// user and groups. This enforces downstream Kubernetes RBAC for user-triggered
// operations while retaining the platform server identity only for platform
// controllers/reconcilers.
func ClientsForClusterAs(ctx context.Context, clusterName, username string, groups []string) (*Clients, error) {
	clients, err := ClientsForCluster(ctx, clusterName)
	if err != nil {
		return nil, err
	}
	return clients.AsUser(username, groups)
}

// AsUser returns a new Clients using Kubernetes impersonation. An empty
// username means no impersonation and returns the receiver unchanged.
func (c *Clients) AsUser(username string, groups []string) (*Clients, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return c, nil
	}
	if c.RestConfig == nil {
		return nil, fmt.Errorf("Kubernetes 配置不可用")
	}
	if c.Kube == nil || c.Dynamic == nil {
		return nil, fmt.Errorf("Kubernetes 客户端不可用")
	}
	cleanGroups := make([]string, 0, len(groups))
	for _, group := range groups {
		if group = strings.TrimSpace(group); group != "" {
			cleanGroups = append(cleanGroups, group)
		}
	}
	// Copy only the impersonation fields so this cannot accidentally change or
	// mutate the server-side configuration used by controllers.
	impersonated := *c.RestConfig
	impersonated.Impersonate = rest.ImpersonationConfig{
		UserName: username,
		Groups:   cleanGroups,
	}
	typed, err := kubernetes.NewForConfig(&impersonated)
	if err != nil {
		return nil, fmt.Errorf("创建用户身份 Kubernetes 客户端失败: %w", err)
	}
	dynamic, err := dynamic.NewForConfig(&impersonated)
	if err != nil {
		return nil, fmt.Errorf("创建用户身份 dynamic 客户端失败: %w", err)
	}
	return &Clients{Kube: typed, Dynamic: dynamic, RestConfig: &impersonated}, nil
}

// AsPlatform returns a new Clients with the server identity, dropping any
// impersonation carried by the receiver. It is only meant for cluster facts
// that do not belong to a namespace-scoped user (for example whether a Helm
// release is installed); user data must still go through the caller identity.
func (c *Clients) AsPlatform() (*Clients, error) {
	if c == nil || c.RestConfig == nil || c.Kube == nil || c.Dynamic == nil {
		return nil, fmt.Errorf("Kubernetes 配置不可用")
	}
	if c.RestConfig.Impersonate.UserName == "" && len(c.RestConfig.Impersonate.Groups) == 0 {
		return c, nil
	}
	platform := *c.RestConfig
	platform.Impersonate = rest.ImpersonationConfig{}
	typed, err := kubernetes.NewForConfig(&platform)
	if err != nil {
		return nil, fmt.Errorf("创建平台身份 Kubernetes 客户端失败: %w", err)
	}
	dynamic, err := dynamic.NewForConfig(&platform)
	if err != nil {
		return nil, fmt.Errorf("创建平台身份 dynamic 客户端失败: %w", err)
	}
	return &Clients{Kube: typed, Dynamic: dynamic, RestConfig: &platform}, nil
}

// ClientsForClusterFromContext returns a client using the caller identity when
// the request carries one. Background controllers and admins keep the server
// identity. Business modules should use this instead of ClientsForCluster so
// user-triggered K8s writes are checked by downstream RBAC.
func ClientsForClusterFromContext(ctx context.Context, clusterName string) (*Clients, error) {
	identity := middleware.IdentityFromContext(ctx)
	if identity == nil || strings.TrimSpace(identity.Actor) == "" || middleware.HasAdminRole(identity.Roles) {
		return ClientsForCluster(ctx, clusterName)
	}
	groups := append([]string{"system:authenticated"}, identity.Groups...)
	return ClientsForClusterAs(ctx, clusterName, identity.Actor, groups)
}

// TriggerClusterSync 请求 cluster 服务在后台同步指定集群（尽力而为，失败只记日志）。
// 其他模块在直接变更集群资源（如 YAML 导入、GitOps 同步）后调用，使平台数据尽快反映真实状态。
func TriggerClusterSync(cluster string) {
	if strings.TrimSpace(cluster) == "" {
		return
	}
	target := clusterServiceURL()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, target+"/internal/sync-cluster?cluster="+url.QueryEscape(cluster), nil)
		if err != nil {
			return
		}
		middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
		resp, err := (&http.Client{Timeout: 4 * time.Second}).Do(req)
		if err != nil {
			logger.Printf("[k8s] 触发集群 %s 同步失败: %v", cluster, err)
			return
		}
		_ = resp.Body.Close()
	}()
}

func allowLocalKubeconfig() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("KUBECONFIG_ALLOW_LOCAL")))
	return v == "1" || v == "true" || v == "yes"
}

func localClients(clusterName string) (*Clients, error) {
	path, err := localKubeconfigPath()
	if err != nil {
		return nil, err
	}
	clients, err := NewClientsFromFile(path, clusterName)
	if err != nil {
		return nil, err
	}
	return clients, nil
}
