package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"

	"kcloude/kcloude-common/tunnel"
)

func main() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if isNodeBootstrapMode() {
		if err := runNodeBootstrap(ctx); err != nil {
			log.Fatalf("kcloude-agent bootstrap: %v", err)
		}
		return
	}
	if err := runAgent(ctx); err != nil {
		log.Fatalf("kcloude-agent: %v", err)
	}
}

func isNodeBootstrapMode() bool {
	if len(os.Args) > 1 && strings.EqualFold(strings.TrimSpace(os.Args[1]), "bootstrap") {
		return true
	}
	for _, key := range []string{"KCLOUDE_NODE_BOOTSTRAP_TOKEN", "KCLOUDE_NODE_ROLE", "KCLOUDE_NODE_STATE", "KCLOUDE_NODE_MODE"} {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return true
		}
	}
	return false
}

func runAgent(ctx context.Context) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	restCfg, err := loadClusterRestConfig()
	if err != nil {
		return err
	}
	kubeClient, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		return err
	}
	info := collectInitialInfo(ctx, kubeClient, restCfg)
	credential, err := loadAgentCredential(ctx, kubeClient, cfg, info)
	if err != nil {
		return err
	}
	kubeHandler, err := newKubeProxyHandlerFromConfig(restCfg)
	if err != nil {
		return err
	}
	kubectlKubeconfig, err := writeKubectlKubeconfig(restCfg)
	if err != nil {
		return err
	}
	defer os.Remove(kubectlKubeconfig)
	agentHTTP := http.NewServeMux()
	agentHTTP.Handle("/__kcloude/kubectl", newKubectlHandler(kubectlKubeconfig))
	agentHTTP.Handle("/", kubeHandler)
	dyn, err := dynamic.NewForConfig(restCfg)
	if err != nil {
		return err
	}
	connectURL, err := agentConnectURL(cfg.ServerURL, cfg.ClusterID)
	if err != nil {
		return err
	}
	log.Printf("starting clusterId=%s server=%s version=%s", cfg.ClusterID, cfg.ServerURL, info.AgentVersion)

	attempt := 0
	for ctx.Err() == nil {
		headers := http.Header{"Authorization": []string{"Bearer " + credential}}
		session, _, err := tunnel.DialSession(ctx, connectURL, headers)
		if err != nil {
			delay := reconnectDelay(attempt)
			attempt++
			log.Printf("connect failed, retrying in %s: %v", delay, err)
			if !sleepContext(ctx, delay) {
				break
			}
			continue
		}
		attempt = 0
		runSession(ctx, session, agentHTTP, dyn, kubeClient, info, cfg.ClusterName)
		if !sleepContext(ctx, reconnectDelay(0)) {
			break
		}
	}
	return nil
}

func runSession(ctx context.Context, session *tunnel.Session, kubeHandler http.Handler, dyn dynamic.Interface, kubeClient kubernetes.Interface, baseInfo AgentInfo, clusterName string) {
	sessionCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer session.Close()

	controlTransport := tunnel.NewTransport(func() (*tunnel.Session, error) { return session, nil })
	controlClient := &http.Client{Transport: controlTransport, Timeout: 5 * time.Second}
	session.ServeHTTP(kubeHandler)
	sender := newAgentEventSender(controlClient)
	go sender.Run(sessionCtx)
	state := startAgentInformers(sessionCtx, dyn, sender)

	sendHeartbeat := func() {
		info := baseInfo
		info.NodeCount = collectNodeCount(ctx, kubeClient)
		body, _ := json.Marshal(info)
		beatCtx, beatCancel := context.WithTimeout(sessionCtx, 5*time.Second)
		err := postControl(beatCtx, controlClient, "/__kcloude/heartbeat", body)
		beatCancel()
		if err != nil && sessionCtx.Err() == nil {
			log.Printf("heartbeat for %s failed: %v", clusterName, err)
		}
	}
	sendHeartbeat()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-sessionCtx.Done():
			return
		case <-session.Done():
			return
		case <-ticker.C:
			if version, count := state.nodeInfo(); count > 0 {
				baseInfo.KubernetesVersion = version
				baseInfo.NodeCount = count
			}
			sendHeartbeat()
		}
	}
}

func loadClusterRestConfig() (*rest.Config, error) {
	if path := strings.TrimSpace(os.Getenv("KCLOUDE_KUBECONFIG")); path != "" {
		cfg, err := clientcmd.BuildConfigFromFlags("", path)
		if err != nil {
			return nil, fmt.Errorf("读取 KCLOUDE_KUBECONFIG 失败: %w", err)
		}
		return cfg, nil
	}
	cfg, err := rest.InClusterConfig()
	if err != nil {
		return nil, fmt.Errorf("加载集群内 ServiceAccount 配置失败: %w", err)
	}
	return cfg, nil
}

func collectInitialInfo(ctx context.Context, client kubernetes.Interface, restCfg *rest.Config) AgentInfo {
	info := AgentInfo{AgentVersion: agentVersion, Capabilities: agentCapabilities()}
	version, count := collectNodeDetails(ctx, client)
	info.KubernetesVersion = version
	info.NodeCount = count
	if restCfg != nil {
		info.APIServerURL = reportedAPIServerURL(restCfg)
		caData := restCfg.CAData
		if len(caData) == 0 && strings.TrimSpace(restCfg.CAFile) != "" {
			if raw, err := os.ReadFile(restCfg.CAFile); err == nil {
				caData = raw
			}
		}
		if len(caData) > 0 {
			info.CAData = base64.StdEncoding.EncodeToString(caData)
		}
	}
	return info
}

func reportedAPIServerURL(restCfg *rest.Config) string {
	if override := strings.TrimRight(strings.TrimSpace(os.Getenv("KCLOUDE_APISERVER_URL")), "/"); override != "" {
		return override
	}
	if restCfg == nil {
		return ""
	}
	return strings.TrimRight(strings.TrimSpace(restCfg.Host), "/")
}

func collectNodeCount(ctx context.Context, client kubernetes.Interface) int {
	_, count := collectNodeDetails(ctx, client)
	return count
}

func collectNodeDetails(ctx context.Context, client kubernetes.Interface) (string, int) {
	if client == nil {
		return "", 0
	}
	listCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	nodes, err := client.CoreV1().Nodes().List(listCtx, metav1.ListOptions{})
	if err != nil {
		return "", 0
	}
	version := ""
	if len(nodes.Items) > 0 {
		version = nodes.Items[0].Status.NodeInfo.KubeletVersion
	}
	return version, len(nodes.Items)
}

func sleepContext(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
