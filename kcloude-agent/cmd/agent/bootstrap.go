package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type nodeBootstrapConfig struct {
	ServerURL string
	Token     string
	Role      string
	NodeName  string
	Hostname  string
	IP        string
	Insecure  bool
	StatePath string
	Interval  time.Duration
	DryRun    bool
}

type nodeBootstrapState struct {
	NodeID            uint64 `json:"nodeId"`
	NodeToken         string `json:"nodeToken"`
	ClusterName       string `json:"clusterName"`
	AppliedGeneration int    `json:"appliedGeneration"`
	PlanHash          string `json:"planHash"`
}

func loadNodeBootstrapConfig() (nodeBootstrapConfig, error) {
	hostname, _ := os.Hostname()
	cfg := nodeBootstrapConfig{
		ServerURL: strings.TrimRight(strings.TrimSpace(os.Getenv("KCLOUDE_SERVER_URL")), "/"),
		Token:     strings.TrimSpace(os.Getenv("KCLOUDE_NODE_BOOTSTRAP_TOKEN")),
		Role:      strings.TrimSpace(os.Getenv("KCLOUDE_NODE_ROLE")),
		NodeName:  strings.TrimSpace(os.Getenv("KCLOUDE_NODE_NAME")),
		Hostname:  defaultString(strings.TrimSpace(os.Getenv("KCLOUDE_HOSTNAME")), hostname),
		IP:        strings.TrimSpace(os.Getenv("KCLOUDE_NODE_IP")),
		Insecure:  strings.EqualFold(strings.TrimSpace(os.Getenv("KCLOUDE_INSECURE")), "true"),
		StatePath: defaultString(strings.TrimSpace(os.Getenv("KCLOUDE_NODE_STATE")), "/var/lib/kcloude-node/state.json"),
		Interval:  15 * time.Second,
		DryRun:    strings.EqualFold(strings.TrimSpace(os.Getenv("KCLOUDE_NODE_DRY_RUN")), "true"),
	}
	if cfg.ServerURL == "" {
		return cfg, fmt.Errorf("KCLOUDE_SERVER_URL 不能为空")
	}
	if cfg.NodeName == "" {
		cfg.NodeName = cfg.Hostname
	}
	if cfg.Role == "" {
		cfg.Role = "worker"
	}
	if cfg.IP == "" {
		cfg.IP = detectNodeIP()
	}
	if raw := strings.TrimSpace(os.Getenv("KCLOUDE_NODE_POLL_INTERVAL")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d >= time.Second {
			cfg.Interval = d
		}
	}
	return cfg, nil
}

func detectNodeIP() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if !ok || ipNet.IP == nil || ipNet.IP.IsLoopback() {
			continue
		}
		if v4 := ipNet.IP.To4(); v4 != nil && !v4.IsLinkLocalUnicast() {
			return v4.String()
		}
	}
	return ""
}

func httpBaseFromServerURL(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return "", fmt.Errorf("服务地址为空")
	}
	if strings.HasPrefix(raw, "ws://") {
		return "http://" + strings.TrimPrefix(raw, "ws://"), nil
	}
	if strings.HasPrefix(raw, "wss://") {
		return "https://" + strings.TrimPrefix(raw, "wss://"), nil
	}
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		return raw, nil
	}
	return "", fmt.Errorf("服务地址必须以 http/https/ws/wss 开头")
}

type nodeRegisterResponse struct {
	NodeID      uint64         `json:"nodeId"`
	NodeToken   string         `json:"nodeToken"`
	ClusterName string         `json:"clusterName"`
	Role        string         `json:"role"`
	Plan        map[string]any `json:"plan"`
}

func registerBootstrapNode(ctx context.Context, client *http.Client, cfg nodeBootstrapConfig) (nodeRegisterResponse, error) {
	base, err := httpBaseFromServerURL(cfg.ServerURL)
	if err != nil {
		return nodeRegisterResponse{}, err
	}
	payload, err := json.Marshal(map[string]any{
		"token": cfg.Token, "nodeName": cfg.NodeName, "hostname": cfg.Hostname,
		"role": cfg.Role, "internalIP": cfg.IP,
	})
	if err != nil {
		return nodeRegisterResponse{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/provisioning/register", bytes.NewReader(payload))
	if err != nil {
		return nodeRegisterResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nodeRegisterResponse{}, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	var envelope struct {
		Code    int                  `json:"code"`
		Message string               `json:"message"`
		Data    nodeRegisterResponse `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nodeRegisterResponse{}, fmt.Errorf("解析节点注册响应失败: %w", err)
	}
	if resp.StatusCode >= 300 || envelope.Code != 0 {
		msg := strings.TrimSpace(envelope.Message)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return nodeRegisterResponse{}, fmt.Errorf("节点注册失败: %s", msg)
	}
	if envelope.Data.NodeID == 0 || envelope.Data.NodeToken == "" {
		return nodeRegisterResponse{}, fmt.Errorf("节点注册响应缺少节点凭据")
	}
	return envelope.Data, nil
}

func fetchBootstrapPlan(ctx context.Context, client *http.Client, serverURL string, nodeID uint64, nodeToken string) (map[string]any, int, int, error) {
	base, err := httpBaseFromServerURL(serverURL)
	if err != nil {
		return nil, 0, 0, err
	}
	u := base + "/v1/provisioning/plan?nodeId=" + url.QueryEscape(fmt.Sprint(nodeID))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+nodeToken)
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	var envelope struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Plan              map[string]any `json:"plan"`
			Generation        int            `json:"generation"`
			AppliedGeneration int            `json:"appliedGeneration"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, 0, 0, fmt.Errorf("解析节点 Plan 响应失败: %w", err)
	}
	if resp.StatusCode >= 300 || envelope.Code != 0 {
		msg := strings.TrimSpace(envelope.Message)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return nil, 0, 0, fmt.Errorf("获取节点 Plan 失败: %s", msg)
	}
	return envelope.Data.Plan, envelope.Data.Generation, envelope.Data.AppliedGeneration, nil
}

func planContentHash(plan map[string]any) string {
	raw, _ := json.Marshal(plan)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func applyBootstrapPlan(ctx context.Context, plan map[string]any, dryRun bool, execFn func(context.Context, string) error) error {
	spec := map[string]any{}
	if typed, ok := plan["spec"].(map[string]any); ok {
		spec = typed
	}
	if wait, _ := spec["waiting"].(bool); wait {
		return fmt.Errorf("节点 Plan 等待首个 server 节点，暂不执行")
	}
	files, _ := spec["files"].([]any)
	for _, item := range files {
		file, _ := item.(map[string]any)
		path, _ := file["path"].(string)
		content, _ := file["content"].(string)
		if strings.TrimSpace(path) == "" {
			continue
		}
		if dryRun {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return fmt.Errorf("创建配置目录失败: %w", err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			return fmt.Errorf("写入配置文件 %s 失败: %w", path, err)
		}
	}
	install := ""
	applyInstall := true
	if installMap, ok := spec["install"].(map[string]any); ok {
		install, _ = installMap["script"].(string)
		if apply, ok := installMap["apply"].(bool); ok {
			applyInstall = apply
		}
	}
	if install == "" {
		if commands, ok := spec["commands"].([]any); ok && len(commands) > 0 {
			if first, ok := commands[0].(map[string]any); ok {
				install, _ = first["command"].(string)
			}
		}
	}
	operations, _ := spec["operations"].([]any)
	if applyInstall && strings.TrimSpace(install) == "" {
		return fmt.Errorf("节点 Plan 缺少安装命令")
	}
	if dryRun {
		return nil
	}
	if execFn == nil {
		execFn = func(ctx context.Context, command string) error {
			cmd := exec.CommandContext(ctx, "sh", "-c", command)
			output, err := cmd.CombinedOutput()
			if err != nil {
				return fmt.Errorf("执行节点命令失败: %w: %s", err, strings.TrimSpace(string(output)))
			}
			return nil
		}
	}
	if applyInstall {
		if err := execFn(ctx, install); err != nil {
			return err
		}
	}
	for _, raw := range operations {
		op, _ := raw.(map[string]any)
		command, _ := op["command"].(string)
		if strings.TrimSpace(command) == "" {
			return fmt.Errorf("节点 Plan 操作 %v 缺少执行命令", op["type"])
		}
		if err := execFn(ctx, command); err != nil {
			return fmt.Errorf("执行节点操作 %v 失败: %w", op["type"], err)
		}
	}
	return nil
}

func planOperationReports(plan map[string]any) map[string]any {
	reports := map[string]any{}
	spec, _ := plan["spec"].(map[string]any)
	operations, _ := spec["operations"].([]any)
	for _, raw := range operations {
		op, _ := raw.(map[string]any)
		generation := 0
		switch typed := op["generation"].(type) {
		case float64:
			generation = int(typed)
		case int:
			generation = typed
		case int64:
			generation = int(typed)
		}
		if generation <= 0 {
			continue
		}
		switch op["type"] {
		case "etcd-snapshot":
			reports["etcdSnapshotGeneration"] = generation
		case "etcd-restore":
			reports["restoreGeneration"] = generation
		case "rotate-certificates":
			reports["certificateRotationGeneration"] = generation
		case "rotate-encryption-keys":
			reports["encryptionKeyRotationGeneration"] = generation
		}
	}
	return reports
}

func reportBootstrapPlanStatus(ctx context.Context, client *http.Client, serverURL string, nodeID uint64, nodeToken string, appliedGeneration int, status, version, message string, extra ...map[string]any) error {
	base, err := httpBaseFromServerURL(serverURL)
	if err != nil {
		return err
	}
	body := map[string]any{
		"nodeId": nodeID, "appliedGeneration": appliedGeneration,
		"status": status, "kubernetesVersion": version, "message": message,
	}
	for _, fields := range extra {
		for k, v := range fields {
			body[k] = v
		}
	}
	payload, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/provisioning/plan/status", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+nodeToken)
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("上报节点状态失败: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return nil
}

func loadNodeState(path string) (nodeBootstrapState, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nodeBootstrapState{}, err
	}
	state := nodeBootstrapState{}
	if err := json.Unmarshal(raw, &state); err != nil {
		return nodeBootstrapState{}, err
	}
	return state, nil
}

func saveNodeState(path string, state nodeBootstrapState) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

func runNodeBootstrap(ctx context.Context) error {
	cfg, err := loadNodeBootstrapConfig()
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 30 * time.Second}
	state, stateErr := loadNodeState(cfg.StatePath)
	if stateErr != nil || state.NodeID == 0 || state.NodeToken == "" {
		if cfg.Token == "" {
			return fmt.Errorf("未找到节点状态且缺少 KCLOUDE_NODE_BOOTSTRAP_TOKEN")
		}
		registered, err := registerBootstrapNode(ctx, client, cfg)
		if err != nil {
			return err
		}
		state = nodeBootstrapState{
			NodeID: registered.NodeID, NodeToken: registered.NodeToken, ClusterName: registered.ClusterName,
		}
		if err := saveNodeState(cfg.StatePath, state); err != nil {
			return fmt.Errorf("保存节点状态失败: %w", err)
		}
		log.Printf("node bootstrap registered nodeId=%d cluster=%s role=%s", state.NodeID, state.ClusterName, cfg.Role)
		if registered.Plan != nil {
			if err := applyBootstrapPlan(ctx, registered.Plan, cfg.DryRun, nil); err == nil {
				state.AppliedGeneration = 1
				state.PlanHash = planContentHash(registered.Plan)
				_ = saveNodeState(cfg.StatePath, state)
				_ = reportBootstrapPlanStatus(ctx, client, cfg.ServerURL, state.NodeID, state.NodeToken, state.AppliedGeneration, "Active", "", "node bootstrap applied plan", planOperationReports(registered.Plan))
			}
		}
	}
	lastHash := state.PlanHash
	for ctx.Err() == nil {
		plan, generation, _, err := fetchBootstrapPlan(ctx, client, cfg.ServerURL, state.NodeID, state.NodeToken)
		if err != nil {
			log.Printf("node bootstrap fetch plan failed: %v", err)
		} else if plan != nil {
			hash := planContentHash(plan)
			if hash != lastHash || state.AppliedGeneration < generation {
				if err := applyBootstrapPlan(ctx, plan, cfg.DryRun, nil); err != nil {
					log.Printf("node bootstrap apply plan failed: %v", err)
					_ = reportBootstrapPlanStatus(ctx, client, cfg.ServerURL, state.NodeID, state.NodeToken, state.AppliedGeneration, "Failed", "", err.Error())
				} else {
					state.AppliedGeneration = generation
					state.PlanHash = hash
					_ = saveNodeState(cfg.StatePath, state)
					lastHash = hash
					_ = reportBootstrapPlanStatus(ctx, client, cfg.ServerURL, state.NodeID, state.NodeToken, state.AppliedGeneration, "Active", "", "node bootstrap applied plan", planOperationReports(plan))
					log.Printf("node bootstrap applied plan generation=%d", generation)
				}
			}
		}
		if !sleepContext(ctx, cfg.Interval) {
			return nil
		}
	}
	return nil
}
