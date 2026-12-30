package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"kcloude/kcloude-common/config"
)

func yamlScalar(value any) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case float64:
		if typed == float64(int64(typed)) {
			return strconv.FormatInt(int64(typed), 10)
		}
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case string:
		if typed == "" {
			return `""`
		}
		plain := true
		for _, r := range typed {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._/@:+=-", r)) {
				plain = false
				break
			}
		}
		lower := strings.ToLower(typed)
		if plain && lower != "true" && lower != "false" && lower != "null" && lower != "yes" && lower != "no" && lower != "on" && lower != "off" {
			if _, err := strconv.ParseFloat(typed, 64); err != nil {
				return typed
			}
		}
		return strconv.Quote(typed)
	default:
		return strconv.Quote(fmt.Sprint(typed))
	}
}

func toYAML(value any, indent int) string {
	pad := strings.Repeat("  ", indent)
	switch typed := value.(type) {
	case map[string]any:
		if len(typed) == 0 {
			return pad + "{}\n"
		}
		keys := make([]string, 0, len(typed))
		for k := range typed {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var b strings.Builder
		for _, key := range keys {
			v := typed[key]
			switch child := v.(type) {
			case map[string]any:
				if len(child) == 0 {
					b.WriteString(pad + key + ": {}\n")
				} else {
					b.WriteString(pad + key + ":\n" + toYAML(child, indent+1))
				}
			case []any:
				if len(child) == 0 {
					b.WriteString(pad + key + ": []\n")
				} else {
					b.WriteString(pad + key + ":\n" + toYAML(child, indent+1))
				}
			case []string:
				if len(child) == 0 {
					b.WriteString(pad + key + ": []\n")
				} else {
					list := make([]any, 0, len(child))
					for _, item := range child {
						list = append(list, item)
					}
					b.WriteString(pad + key + ":\n" + toYAML(list, indent+1))
				}
			case string:
				if strings.Contains(child, "\n") {
					b.WriteString(pad + key + ": |\n")
					lines := strings.Split(strings.TrimRight(child, "\n"), "\n")
					for _, line := range lines {
						b.WriteString(pad + "  " + line + "\n")
					}
				} else {
					b.WriteString(pad + key + ": " + yamlScalar(child) + "\n")
				}
			default:
				b.WriteString(pad + key + ": " + yamlScalar(child) + "\n")
			}
		}
		return b.String()
	case []any:
		if len(typed) == 0 {
			return pad + "[]\n"
		}
		var b strings.Builder
		for _, item := range typed {
			switch child := item.(type) {
			case map[string]any:
				if len(child) == 0 {
					b.WriteString(pad + "- {}\n")
					continue
				}
				keys := make([]string, 0, len(child))
				for k := range child {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				first := true
				for _, key := range keys {
					v := child[key]
					prefix := pad + "  "
					if first {
						prefix = pad + "- "
						first = false
					}
					switch nested := v.(type) {
					case map[string]any:
						if len(nested) == 0 {
							b.WriteString(prefix + key + ": {}\n")
						} else {
							b.WriteString(prefix + key + ":\n" + toYAML(nested, indent+2))
						}
					case []any:
						if len(nested) == 0 {
							b.WriteString(prefix + key + ": []\n")
						} else {
							b.WriteString(prefix + key + ":\n" + toYAML(nested, indent+2))
						}
					case string:
						if strings.Contains(nested, "\n") {
							b.WriteString(prefix + key + ": |\n")
							for _, line := range strings.Split(strings.TrimRight(nested, "\n"), "\n") {
								b.WriteString(prefix + "  " + line + "\n")
							}
						} else {
							b.WriteString(prefix + key + ": " + yamlScalar(nested) + "\n")
						}
					default:
						b.WriteString(prefix + key + ": " + yamlScalar(nested) + "\n")
					}
				}
			default:
				b.WriteString(pad + "- " + yamlScalar(child) + "\n")
			}
		}
		return b.String()
	default:
		return pad + yamlScalar(typed) + "\n"
	}
}

func machineLabelSelectorMatches(selector map[string]any, labels map[string]any) bool {
	if len(selector) == 0 {
		return true
	}
	for key, want := range mapStringMap(selector["matchLabels"]) {
		if text(labels[key]) != want {
			return false
		}
	}
	for _, raw := range mapList(selector, "matchExpressions") {
		expr := asMap(raw)
		key := text(expr["key"])
		operator := text(expr["operator"])
		values := asStringList(expr["values"])
		actual, exists := labels[key]
		value := text(actual)
		switch operator {
		case "In":
			found := false
			for _, candidate := range values {
				if value == candidate {
					found = true
					break
				}
			}
			if !exists || !found {
				return false
			}
		case "NotIn":
			if exists {
				for _, candidate := range values {
					if value == candidate {
						return false
					}
				}
			}
		case "Exists":
			if !exists {
				return false
			}
		case "DoesNotExist":
			if exists {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func renderClusterConfig(cluster, machine map[string]any) map[string]any {
	rke := mapMap(cluster, "rkeConfig")
	config := map[string]any{}
	for k, v := range mapMap(rke, "machineGlobalConfig") {
		config[k] = v
	}
	labels := mapStringMap(machine["labels"])
	for _, raw := range mapList(rke, "machineSelectorConfig") {
		entry := asMap(raw)
		selector := mapMap(entry, "machineLabelSelector")
		if len(selector) == 0 {
			selector = mapMap(entry, "match")
		}
		if !machineLabelSelectorMatches(selector, labels) {
			continue
		}
		for k, v := range mapMap(entry, "config") {
			config[k] = v
		}
	}
	etcd := mapMap(rke, "etcd")
	if mapBool(etcd, "disableSnapshots", false) {
		config["etcd-disable-snapshots"] = true
	}
	if cron := strings.TrimSpace(text(etcd["snapshotScheduleCron"])); cron != "" {
		config["etcd-snapshot-schedule-cron"] = cron
	}
	if retention := mapInt(etcd, "snapshotRetention", 0); retention > 0 {
		config["etcd-snapshot-retention"] = retention
	}
	if s3 := mapMap(etcd, "s3"); len(s3) > 0 {
		config["etcd-s3"] = true
		if v := strings.TrimSpace(text(s3["endpoint"])); v != "" {
			config["etcd-s3-endpoint"] = v
		}
		bucket := strings.TrimSpace(text(s3["bucket"]))
		if bucket == "" {
			bucket = strings.TrimSpace(text(s3["bucketName"]))
		}
		if bucket != "" {
			config["etcd-s3-bucket"] = bucket
		}
		if v := strings.TrimSpace(text(s3["region"])); v != "" {
			config["etcd-s3-region"] = v
		}
		if v := strings.TrimSpace(text(s3["folder"])); v != "" {
			config["etcd-s3-folder"] = v
		}
		if v := strings.TrimSpace(text(s3["accessKey"])); v != "" {
			config["etcd-s3-access-key"] = v
		}
		if v := strings.TrimSpace(text(s3["secretKey"])); v != "" {
			config["etcd-s3-secret-key"] = v
		}
		if mapBool(s3, "skipSSLVerify", false) {
			config["etcd-s3-skip-ssl-verify"] = true
		}
	}
	role := text(machine["role"])
	if role == "" {
		role = "server"
	}
	if mapBool(cluster, "enableNetworkPolicy", false) {
		if _, exists := config["disable-network-policy"]; !exists {
			config["disable-network-policy"] = false
		}
	}
	if role == "worker" {
		if server := clusterServerEndpoint(cluster); server != "" {
			config["server"] = server
		}
	}
	if _, exists := config["write-kubeconfig-mode"]; !exists && role == "server" {
		config["write-kubeconfig-mode"] = "0644"
	}
	return config
}

func clusterServerEndpoint(cluster map[string]any) string {
	if endpoint := text(cluster["apiServerURL"]); endpoint != "" {
		return endpoint
	}
	return ""
}

func firstServerMachine(machines []map[string]any) map[string]any {
	for _, machine := range machines {
		role := strings.ToLower(text(machine["role"]))
		if role == "server" || role == "controlplane" || role == "etcd" {
			if text(machine["internalIP"]) != "" || text(machine["externalIP"]) != "" {
				return machine
			}
		}
	}
	return nil
}

func clusterJoinServer(cluster map[string]any, machines []map[string]any) string {
	if endpoint := clusterServerEndpoint(cluster); endpoint != "" {
		return endpoint
	}
	first := firstServerMachine(machines)
	if first == nil {
		return ""
	}
	ip := text(first["internalIP"])
	if ip == "" {
		ip = text(first["externalIP"])
	}
	if ip == "" {
		return ""
	}
	return "https://" + ip + ":6443"
}

func renderRegistriesConfig(cluster map[string]any) string {
	rke := mapMap(cluster, "rkeConfig")
	registries := mapMap(rke, "registries")
	if len(registries) == 0 {
		return ""
	}
	return toYAML(registries, 0)
}

func renderMachineConfigSummary(machineConfig map[string]any) map[string]any {
	if machineConfig == nil {
		return map[string]any{}
	}
	out := map[string]any{}
	for k, v := range mapMap(machineConfig, "fields") {
		out[k] = v
	}
	return out
}

func installCommand(distro, version, role, serverURL, token string, insecure bool) string {
	lower := strings.ToLower(strings.TrimSpace(version))
	if !strings.HasPrefix(lower, "v") && version != "" {
		version = "v" + version
	}
	if distro == "rke2" {
		env := fmt.Sprintf("INSTALL_RKE2_VERSION=%s", version)
		if role == "worker" {
			env += fmt.Sprintf(" INSTALL_RKE2_TYPE=agent INSTALL_RKE2_SERVER=%s INSTALL_RKE2_TOKEN=%s", shellQuote(serverURL), shellQuote(token))
		} else {
			env += fmt.Sprintf(" INSTALL_RKE2_TYPE=server INSTALL_RKE2_TOKEN=%s", shellQuote(token))
		}
		if insecure {
			env += " INSTALL_RKE2_INSECURE_SKIP_VERIFY=true"
		}
		return fmt.Sprintf("curl -sfL https://get.rke2.io | %s sh -", env)
	}
	env := fmt.Sprintf("INSTALL_K3S_VERSION=%s", version)
	if role == "worker" {
		env += fmt.Sprintf(" K3S_URL=%s K3S_TOKEN=%s", shellQuote(serverURL), shellQuote(token))
	} else {
		env += fmt.Sprintf(" K3S_TOKEN=%s", shellQuote(token))
	}
	if insecure {
		env += " INSTALL_K3S_SKIP_SELINUX_RPM=true"
	}
	return fmt.Sprintf("curl -sfL https://get.k3s.io | %s sh -", env)
}

func shellQuote(value string) string {
	if value == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func planHash(plan map[string]any) string {
	raw, _ := json.Marshal(plan)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (a *provisioningApp) joinTokenForCluster(cluster map[string]any) (string, error) {
	if enc := text(cluster["joinTokenEnc"]); enc != "" {
		return decryptValue(enc)
	}
	return "", fmt.Errorf("集群缺少 join token")
}

func (a *provisioningApp) fetchAgentManifest(ctx context.Context, name string) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", fmt.Errorf("集群名称为空")
	}
	var out struct {
		Manifest string `json:"manifest"`
	}
	if err := callServiceInternal(ctx, "SVC_CLUSTER", "http://127.0.0.1:9001", "POST",
		"/internal/provisioning/clusters/"+name+"/registration-token", map[string]any{}, &out); err != nil {
		return "", err
	}
	if strings.TrimSpace(out.Manifest) == "" {
		return "", fmt.Errorf("集群服务返回的 Agent manifest 为空")
	}
	return out.Manifest, nil
}

func (a *provisioningApp) agentManifestForCluster(ctx context.Context, cluster map[string]any) string {
	if enc := text(cluster["agentManifestEnc"]); enc != "" {
		if manifest, err := decryptValue(enc); err == nil {
			return manifest
		}
	}
	return ""
}

func etcdBinaryForDistro(distro string) string {
	if distro == "rke2" {
		return "rke2"
	}
	return "k3s"
}

func etcdServiceName(distro string) string {
	if distro == "rke2" {
		return "rke2-server"
	}
	return "k3s"
}

func etcdS3Args(s3 map[string]any) string {
	if len(s3) == 0 {
		return ""
	}
	args := " --s3"
	if v := strings.TrimSpace(text(s3["endpoint"])); v != "" {
		args += " --s3-endpoint " + shellQuote(v)
	}
	bucket := strings.TrimSpace(text(s3["bucket"]))
	if bucket == "" {
		bucket = strings.TrimSpace(text(s3["bucketName"]))
	}
	if bucket != "" {
		args += " --s3-bucket " + shellQuote(bucket)
	}
	if v := strings.TrimSpace(text(s3["region"])); v != "" {
		args += " --s3-region " + shellQuote(v)
	}
	if v := strings.TrimSpace(text(s3["folder"])); v != "" {
		args += " --s3-folder " + shellQuote(v)
	}
	if v := strings.TrimSpace(text(s3["accessKey"])); v != "" {
		args += " --s3-access-key " + shellQuote(v)
	}
	if v := strings.TrimSpace(text(s3["secretKey"])); v != "" {
		args += " --s3-secret-key " + shellQuote(v)
	}
	if mapBool(s3, "skipSSLVerify", false) {
		args += " --s3-skip-ssl-verify"
	}
	return args
}

func buildPlanOperations(cluster map[string]any, role, distro string) []any {
	if role != "server" {
		return []any{}
	}
	binary := etcdBinaryForDistro(distro)
	etcd := mapMap(mapMap(cluster, "rkeConfig"), "etcd")
	s3 := mapMap(etcd, "s3")
	ops := []any{}
	if create := mapMap(cluster, "etcdSnapshotCreate"); len(create) > 0 && text(create["status"]) != "Completed" {
		if generation := mapInt(create, "generation", 0); generation > 0 {
			name := text(create["snapshotName"])
			command := binary + " etcd-snapshot --name " + shellQuote(name) + etcdS3Args(s3)
			ops = append(ops, map[string]any{
				"type": "etcd-snapshot", "generation": generation, "name": name,
				"command": command, "s3": s3,
			})
		}
	}
	if restore := mapMap(cluster, "etcdSnapshotRestore"); len(restore) > 0 && text(restore["status"]) != "Completed" {
		if generation := mapInt(restore, "generation", 0); generation > 0 {
			name := text(restore["snapshotName"])
			service := etcdServiceName(distro)
			command := "systemctl stop " + service + " || true; " + binary + " etcd-snapshot restore" + etcdS3Args(s3) + " " + shellQuote(name) + "; systemctl start " + service
			ops = append(ops, map[string]any{
				"type": "etcd-restore", "generation": generation, "name": name,
				"restoreRKE2NodeConfig": mapBool(restore, "restoreRKE2NodeConfig", true),
				"command":               command, "s3": s3,
			})
		}
	}
	if rotation := mapMap(cluster, "rotateCertificates"); len(rotation) > 0 && text(rotation["status"]) != "Completed" {
		if generation := mapInt(rotation, "generation", 0); generation > 0 {
			services := asStringList(rotation["services"])
			command := binary + " certificate rotate && systemctl restart " + etcdServiceName(distro)
			ops = append(ops, map[string]any{
				"type": "rotate-certificates", "generation": generation,
				"services": services, "command": command,
			})
		}
	}
	if rotation := mapMap(cluster, "rotateEncryptionKeys"); len(rotation) > 0 && text(rotation["status"]) != "Completed" {
		if generation := mapInt(rotation, "generation", 0); generation > 0 {
			command := binary + " secrets-encrypt rotate && systemctl restart " + etcdServiceName(distro)
			ops = append(ops, map[string]any{
				"type": "rotate-encryption-keys", "generation": generation, "command": command,
			})
		}
	}
	return ops
}

func planTargetVersion(cluster, machine map[string]any) string {
	if staged := strings.TrimSpace(text(machine["upgradeTargetVersion"])); staged != "" {
		return staged
	}
	return text(cluster["kubernetesVersion"])
}

func (a *provisioningApp) buildNodePlan(ctx context.Context, cluster, machine map[string]any, machines []map[string]any) (map[string]any, error) {
	distro := text(cluster["distro"])
	if distro == "" {
		distro = distroForVersion(text(cluster["kubernetesVersion"]))
	}
	version := planTargetVersion(cluster, machine)
	role := strings.ToLower(text(machine["role"]))
	if role == "" {
		role = "server"
	}
	if role == "etcd" || role == "controlplane" || role == "control-plane" {
		role = "server"
	}
	if role != "server" && role != "worker" {
		role = "worker"
	}
	joinToken, err := a.joinTokenForCluster(cluster)
	if err != nil {
		return nil, err
	}
	joinServer := clusterJoinServer(cluster, machines)
	waiting := role == "worker" && joinServer == ""
	config := renderClusterConfig(cluster, machine)
	if role == "worker" && joinServer != "" {
		config["server"] = joinServer
	}
	if joinToken != "" {
		config["token"] = joinToken
	}
	configYAML := toYAML(config, 0)
	configPath := "/etc/rancher/k3s/config.yaml"
	if distro == "rke2" {
		configPath = "/etc/rancher/rke2/config.yaml"
	}
	files := []any{
		map[string]any{"path": configPath, "content": configYAML},
	}
	if registriesYAML := renderRegistriesConfig(cluster); registriesYAML != "" {
		regPath := "/etc/rancher/k3s/registries.yaml"
		if distro == "rke2" {
			regPath = "/etc/rancher/rke2/registries.yaml"
		}
		files = append(files, map[string]any{"path": regPath, "content": registriesYAML})
	}
	manifests := []any{}
	rke := mapMap(cluster, "rkeConfig")
	if additional := text(rke["additionalManifest"]); strings.TrimSpace(additional) != "" {
		manifests = append(manifests, map[string]any{"name": "additional-manifest", "content": additional})
	}
	if manifest := a.agentManifestForCluster(ctx, cluster); strings.TrimSpace(manifest) != "" {
		manifests = append(manifests, map[string]any{"name": "kcloude-agent", "content": manifest})
	}
	insecure := mapBool(rke, "insecure", false)
	install := installCommand(distro, version, role, joinServer, joinToken, insecure)
	operations := buildPlanOperations(cluster, role, distro)
	applyInstall := mapInt(machine, "planAppliedGeneration", 0) == 0 || strings.TrimSpace(text(machine["version"])) != version
	if text(machine["version"]) == "" && mapInt(machine, "planAppliedGeneration", 0) > 0 {
		applyInstall = true
	}
	plan := map[string]any{
		"apiVersion": "rke.cattle.io/v1",
		"kind":       "Plan",
		"metadata": map[string]any{
			"name":      text(cluster["name"]) + "-" + text(machine["name"]),
			"namespace": text(cluster["name"]),
		},
		"spec": map[string]any{
			"clusterName": text(cluster["name"]), "nodeName": text(machine["name"]),
			"role": role, "distro": distro, "kubernetesVersion": version,
			"install": map[string]any{"script": install, "apply": applyInstall, "env": map[string]any{
				"INSTALL_K3S_VERSION": version,
			}},
			"operations": operations,
			"files":      files, "join": map[string]any{
				"server": joinServer, "token": joinToken, "insecure": insecure,
			},
			"manifests": manifests,
			"commands": []any{
				map[string]any{"name": "install", "command": install},
			},
			"waiting": waiting,
			"machineConfig": renderMachineConfigSummary(func() map[string]any {
				if configName := text(machine["configName"]); configName != "" {
					if _, cfg, err := a.findMachineConfig(ctx, text(machine["provider"]), configName); err == nil {
						return cfg
					}
				}
				return nil
			}()),
		},
		"status": map[string]any{
			"appliedGeneration": mapInt(machine, "planAppliedGeneration", 0),
			"conditions":        []any{},
		},
	}
	if waiting {
		plan["status"].(map[string]any)["conditions"] = []any{map[string]any{
			"type": "Waiting", "status": "True", "reason": "WaitingForServer", "message": "等待首个 server 节点就绪",
		}}
	}
	return plan, nil
}

func (a *provisioningApp) findNodePlan(ctx context.Context, clusterName, nodeName string) (uint64, map[string]any, error) {
	rows, err := a.listRows(ctx, "provisioning_node_plans",
		"JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.nodeName')) = ?",
		clusterName, nodeName)
	if err != nil {
		return 0, nil, err
	}
	if len(rows) == 0 {
		return 0, nil, nil
	}
	return asUint64(rows[0]["_id"]), rows[0], nil
}

func (a *provisioningApp) syncNodePlans(ctx context.Context, cluster map[string]any, machines []map[string]any) (int, error) {
	clusterName := text(cluster["name"])
	updated := 0
	generation := mapInt(cluster, "generation", 1)
	for _, machine := range machines {
		nodeName := text(machine["name"])
		if nodeName == "" {
			continue
		}
		plan, err := a.buildNodePlan(ctx, cluster, machine, machines)
		if err != nil {
			return updated, err
		}
		hash := planHash(plan)
		existingID, existing, err := a.findNodePlan(ctx, clusterName, nodeName)
		if err == nil && existing != nil {
			if text(existing["planHash"]) == hash && mapInt(existing, "generation", 0) == generation {
				continue
			}
			existing["plan"] = plan
			existing["planHash"] = hash
			existing["generation"] = generation
			existing["status"] = "Pending"
			existing["updatedAt"] = nowRFC()
			existing["cluster"] = clusterName
			existing["nodeName"] = nodeName
			existing["machineName"] = nodeName
			if err := a.update(ctx, "provisioning_node_plans", existingID, fmt.Sprintf("%s-%s", clusterName, nodeName), existing); err != nil {
				return updated, err
			}
			updated++
			continue
		}
		record := map[string]any{
			"cluster": clusterName, "nodeName": nodeName, "machineName": nodeName,
			"generation": generation, "planHash": hash, "plan": plan,
			"appliedGeneration": 0, "status": "Pending", "conditions": []any{},
			"createdAt": nowRFC(), "updatedAt": nowRFC(),
		}
		if _, err := a.insert(ctx, "provisioning_node_plans", fmt.Sprintf("%s-%s", clusterName, nodeName), record); err != nil {
			return updated, err
		}
		updated++
	}
	return updated, nil
}

func publicBaseURL() string {
	base := strings.TrimRight(strings.TrimSpace(config.Get("PUBLIC_URL", "")), "/")
	if base == "" {
		base = strings.TrimRight(strings.TrimSpace(config.Get("KCLOUDE_AGENT_SERVER_URL", "")), "/")
	}
	if base == "" {
		base = "http://127.0.0.1:8080"
	}
	return base
}

func bootstrapScript(role string, insecure bool) string {
	role = strings.ToLower(strings.TrimSpace(role))
	if role != "worker" && role != "server" {
		role = "server"
	}
	lines := []string{
		"#!/bin/sh",
		"set -eu",
		": \"${KCLOUDE_TOKEN:?KCLOUDE_TOKEN is required}\"",
		"SERVER_URL=\"${KCLOUDE_SERVER_URL:-" + publicBaseURL() + "}\"",
		"ROLE=\"${KCLOUDE_ROLE:-" + role + "}\"",
		"INSECURE=\"${KCLOUDE_INSECURE:-" + map[bool]string{true: "true", false: "false"}[insecure] + "}\"",
		"export KCLOUDE_NODE_BOOTSTRAP_TOKEN=\"$KCLOUDE_TOKEN\"",
		"export KCLOUDE_NODE_ROLE=\"$ROLE\"",
		"export KCLOUDE_SERVER_URL=\"$SERVER_URL\"",
		"export KCLOUDE_INSECURE=\"$INSECURE\"",
		"if command -v kcloude-agent >/dev/null 2>&1; then",
		"  exec kcloude-agent",
		"fi",
		"if [ -n \"${KCLOUDE_AGENT_BINARY_URL:-}\" ]; then",
		"  curl -fsSL \"$KCLOUDE_AGENT_BINARY_URL\" -o /usr/local/bin/kcloude-agent",
		"  chmod 0755 /usr/local/bin/kcloude-agent",
		"  exec /usr/local/bin/kcloude-agent",
		"fi",
		"echo \"kcloude-agent binary not found; set KCLOUDE_AGENT_BINARY_URL or install kcloude-agent in PATH\" >&2",
		"exit 1",
	}
	return strings.Join(lines, "\n") + "\n"
}

func windowsBootstrapScript() string {
	return "param([string]$Token=$env:KCLOUDE_TOKEN)\r\n" +
		"$env:KCLOUDE_NODE_BOOTSTRAP_TOKEN=$Token\r\n" +
		"$env:KCLOUDE_NODE_ROLE='worker'\r\n" +
		"$env:KCLOUDE_SERVER_URL=$env:KCLOUDE_SERVER_URL\r\n" +
		"kcloude-agent.exe\r\n"
}

func renderNodeManifest(cluster map[string]any, token, role string) string {
	role = strings.ToLower(strings.TrimSpace(role))
	if role != "worker" {
		role = "server"
	}
	image := "rancher/kcloude-agent:latest"
	if configured := strings.TrimSpace(config.Get("AGENT_IMAGE", "")); configured != "" {
		image = configured
	}
	manifest := map[string]any{
		"apiVersion": "batch/v1",
		"kind":       "Job",
		"metadata": map[string]any{
			"name":      "kcloude-node-bootstrap-" + text(cluster["name"]),
			"namespace": "kcloude-system",
			"labels":    map[string]any{"kcloude.io/managed": "true", "kcloude.io/cluster": text(cluster["name"])},
		},
		"spec": map[string]any{
			"backoffLimit": 3,
			"template": map[string]any{
				"metadata": map[string]any{"labels": map[string]any{"app.kubernetes.io/name": "kcloude-node-bootstrap"}},
				"spec": map[string]any{
					"restartPolicy": "OnFailure",
					"hostNetwork":   true,
					"containers": []any{
						map[string]any{
							"name": "bootstrap", "image": image,
							"securityContext": map[string]any{"privileged": true},
							"env": []any{
								map[string]any{"name": "KCLOUDE_NODE_BOOTSTRAP_TOKEN", "value": token},
								map[string]any{"name": "KCLOUDE_NODE_ROLE", "value": role},
								map[string]any{"name": "KCLOUDE_SERVER_URL", "value": publicBaseURL()},
							},
						},
					},
				},
			},
		},
	}
	return toYAML(manifest, 0)
}

func (a *provisioningApp) registrationCommands(ctx context.Context, cluster map[string]any, rawToken string) map[string]any {
	base := publicBaseURL()
	wsBase := base
	if strings.HasPrefix(wsBase, "http://") {
		wsBase = "ws://" + strings.TrimPrefix(wsBase, "http://")
	} else if strings.HasPrefix(wsBase, "https://") {
		wsBase = "wss://" + strings.TrimPrefix(wsBase, "https://")
	}
	scriptURL := base + "/v1/provisioning/bootstrap.sh"
	serverCommand := fmt.Sprintf("curl -sfL %s | KCLOUDE_TOKEN=%s KCLOUDE_ROLE=server KCLOUDE_SERVER_URL=%s sh", shellQuote(scriptURL), shellQuote(rawToken), shellQuote(wsBase))
	workerCommand := fmt.Sprintf("curl -sfL %s | KCLOUDE_TOKEN=%s KCLOUDE_ROLE=worker KCLOUDE_SERVER_URL=%s sh", shellQuote(scriptURL), shellQuote(rawToken), shellQuote(wsBase))
	insecureCommand := fmt.Sprintf("curl -sfL %s | KCLOUDE_TOKEN=%s KCLOUDE_ROLE=server KCLOUDE_INSECURE=true KCLOUDE_SERVER_URL=%s sh", shellQuote(scriptURL), shellQuote(rawToken), shellQuote(wsBase))
	windowsCommand := fmt.Sprintf("powershell -Command \"$env:KCLOUDE_TOKEN='%s'; $env:KCLOUDE_SERVER_URL='%s'; irm '%s/v1/provisioning/bootstrap.ps1' | iex\"", rawToken, base, base)
	manifest := renderNodeManifest(cluster, rawToken, "server")
	return map[string]any{
		"cluster": cluster, "nodeCommand": serverCommand, "workerCommand": workerCommand,
		"windowsNodeCommand": windowsCommand, "insecureCommand": insecureCommand,
		"manifest": manifest, "manifestUrl": base + "/v1/provisioning/bootstrap.sh",
		"token": rawToken,
	}
}
