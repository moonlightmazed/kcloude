package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

var allowedKubectlVerbs = map[string]bool{
	"get": true, "describe": true, "logs": true, "exec": true, "explain": true,
	"api-resources": true, "api-versions": true, "cluster-info": true, "top": true,
	"version": true, "apply": true, "create": true, "delete": true, "edit": true,
	"patch": true, "replace": true, "scale": true, "rollout": true, "label": true,
	"annotate": true, "taint": true, "cordon": true, "uncordon": true, "drain": true,
	"attach": true, "port-forward": true, "cp": true, "auth": true, "config": true,
	"diff": true, "wait": true, "run": true, "expose": true, "autoscale": true,
}

var forbiddenKubectlFlags = []string{
	"--as", "--as-group", "--kubeconfig", "--server", "--token", "--username",
	"--password", "--user", "--cluster", "--context", "--client-certificate",
	"--client-key", "--certificate-authority", "--insecure-skip-tls-verify", "-s",
}

func parseKubectlCommand(command string) ([]string, error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return nil, fmt.Errorf("命令不能为空")
	}
	args, err := splitCommandArgs(command)
	if err != nil {
		return nil, err
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("命令不能为空")
	}
	explicitKubectl := false
	if args[0] == "kubectl" {
		explicitKubectl = true
		args = args[1:]
	} else if strings.Contains(args[0], "/") || strings.Contains(args[0], `\`) || !allowedKubectlVerbs[strings.ToLower(args[0])] {
		return nil, fmt.Errorf("只允许执行 kubectl 命令")
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("缺少 kubectl 子命令")
	}
	if !explicitKubectl && !allowedKubectlVerbs[strings.ToLower(args[0])] {
		return nil, fmt.Errorf("只允许执行 kubectl 命令")
	}
	afterDoubleDash := false
	for _, arg := range args {
		if arg == "--" {
			afterDoubleDash = true
			continue
		}
		if afterDoubleDash {
			continue
		}
		lower := strings.ToLower(arg)
		for _, forbidden := range forbiddenKubectlFlags {
			if lower == forbidden || strings.HasPrefix(lower, forbidden+"=") {
				return nil, fmt.Errorf("不允许覆盖 kubectl 身份或集群参数: %s", forbidden)
			}
		}
	}
	return args, nil
}

func splitCommandArgs(command string) ([]string, error) {
	args := make([]string, 0)
	var current strings.Builder
	quote := byte(0)
	escaped := false
	flush := func() {
		if current.Len() > 0 {
			args = append(args, current.String())
			current.Reset()
		}
	}
	for i := 0; i < len(command); i++ {
		ch := command[i]
		if ch == '\n' || ch == '\r' || ch == 0 {
			return nil, fmt.Errorf("命令不允许包含换行或控制字符")
		}
		if escaped {
			current.WriteByte(ch)
			escaped = false
			continue
		}
		if ch == '\\' && quote != '\'' {
			escaped = true
			continue
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
			} else {
				current.WriteByte(ch)
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			continue
		}
		if ch == '`' {
			return nil, fmt.Errorf("命令不允许包含 shell 反引号")
		}
		if ch == '$' && i+1 < len(command) && command[i+1] == '(' {
			return nil, fmt.Errorf("命令不允许包含 shell 命令替换")
		}
		if strings.ContainsRune(";|&<>", rune(ch)) {
			return nil, fmt.Errorf("命令不允许包含 shell 操作符 %q", ch)
		}
		if ch == ' ' || ch == '\t' {
			flush()
			continue
		}
		current.WriteByte(ch)
	}
	if escaped || quote != 0 {
		return nil, fmt.Errorf("命令引号未闭合")
	}
	flush()
	return args, nil
}

func writeKubectlKubeconfig(cfg *rest.Config) (string, error) {
	if cfg == nil {
		return "", fmt.Errorf("缺少集群配置")
	}
	apiConfig := clientcmdapi.NewConfig()
	apiConfig.Clusters["kcloude"] = &clientcmdapi.Cluster{
		Server:                   cfg.Host,
		CertificateAuthorityData: cfg.TLSClientConfig.CAData,
		CertificateAuthority:     cfg.TLSClientConfig.CAFile,
		InsecureSkipTLSVerify:    cfg.TLSClientConfig.Insecure,
	}
	authInfo := &clientcmdapi.AuthInfo{
		Token:                 cfg.BearerToken,
		TokenFile:             cfg.BearerTokenFile,
		ClientCertificateData: cfg.TLSClientConfig.CertData,
		ClientCertificate:     cfg.TLSClientConfig.CertFile,
		ClientKeyData:         cfg.TLSClientConfig.KeyData,
		ClientKey:             cfg.TLSClientConfig.KeyFile,
		Username:              cfg.Username,
		Password:              cfg.Password,
	}
	apiConfig.AuthInfos["kcloude-agent"] = authInfo
	apiConfig.Contexts["kcloude"] = &clientcmdapi.Context{
		Cluster:  "kcloude",
		AuthInfo: "kcloude-agent",
	}
	apiConfig.CurrentContext = "kcloude"
	raw, err := clientcmd.Write(*apiConfig)
	if err != nil {
		return "", err
	}
	path := filepath.Join(os.TempDir(), fmt.Sprintf("kcloude-kubectl-%d.yaml", os.Getpid()))
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return "", err
	}
	return path, nil
}

type kubectlRequest struct {
	Command  string   `json:"command"`
	AsUser   string   `json:"asUser"`
	AsGroups []string `json:"asGroups"`
}

type kubectlResponse struct {
	Output   string `json:"output"`
	ExitCode int    `json:"exitCode"`
	Error    string `json:"error,omitempty"`
}

func newKubectlHandler(kubeconfigPath string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var request kubectlRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		request.AsUser = strings.TrimSpace(request.AsUser)
		if request.AsUser == "" {
			http.Error(w, "缺少 impersonation 用户", http.StatusBadRequest)
			return
		}
		args, err := parseKubectlCommand(request.Command)
		response := kubectlResponse{}
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(kubectlResponse{Error: err.Error(), ExitCode: -1})
			return
		}
		fullArgs := []string{"--kubeconfig=" + kubeconfigPath, "--as=" + request.AsUser}
		seenGroups := map[string]bool{}
		for _, group := range request.AsGroups {
			group = strings.TrimSpace(group)
			if group == "" || seenGroups[group] {
				continue
			}
			seenGroups[group] = true
			fullArgs = append(fullArgs, "--as-group="+group)
		}
		fullArgs = append(fullArgs, args...)
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "kubectl", fullArgs...)
		output, runErr := cmd.CombinedOutput()
		response.Output = string(output)
		if runErr != nil {
			response.ExitCode = 1
			if exitErr, ok := runErr.(*exec.ExitError); ok {
				response.ExitCode = exitErr.ExitCode()
			} else {
				response.Error = runErr.Error()
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(response)
	})
}
