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
	"strings"
	"time"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"kcloude/kcloude-common/config"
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
	if contextName != "" {
		if ctxObj, ok := cfg.Contexts[contextName]; ok && ctxObj != nil {
			clusterName = ctxObj.Cluster
		}
	}
	if clusterName != "" {
		if clusterObj, ok := cfg.Clusters[clusterName]; ok && clusterObj != nil {
			server = clusterObj.Server
		}
	}
	if contextName == "" {
		contextName = "default"
	}
	if clusterName == "" {
		clusterName = contextName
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
	var bundle kubeconfigBundle
	if err := json.Unmarshal(body, &bundle); err != nil {
		return "", "", fmt.Errorf("解析集群凭据失败: %w", err)
	}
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
	content, contextName, err := FetchClusterKubeconfig(ctx, clusterName)
	if err == nil {
		return NewClients([]byte(content), contextName)
	}
	if !allowLocalKubeconfig() {
		return nil, err
	}
	return localClients(clusterName)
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

