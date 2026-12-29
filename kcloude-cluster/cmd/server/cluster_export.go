package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"

	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/response"
)

func clusterExportMap(cluster map[string]any) map[string]any {
	out := map[string]any{}
	for _, key := range []string{"name", "clusterId", "env", "provider", "region", "description", "fleetWorkspaceName", "kubernetesVersion", "agentDeploymentCustomization", "annotations"} {
		if value, ok := cluster[key]; ok && value != nil && fmt.Sprint(value) != "<nil>" {
			out[key] = value
		}
	}
	out["apiVersion"] = "management.cattle.io/v3"
	out["kind"] = "Cluster"
	return out
}

func simpleYAML(value any, indent int) string {
	padding := strings.Repeat("  ", indent)
	switch t := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var b strings.Builder
		for _, k := range keys {
			v := t[k]
			switch v.(type) {
			case map[string]any:
				b.WriteString(padding + k + ":\n" + simpleYAML(v, indent+1))
			default:
				raw := fmt.Sprint(v)
				if s, ok := v.(string); ok {
					raw = s
				}
				b.WriteString(padding + k + ": " + yamlScalar(raw) + "\n")
			}
		}
		return b.String()
	default:
		return padding + yamlScalar(fmt.Sprint(t)) + "\n"
	}
}

func clusterExportYAMLHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		ref := strings.TrimSpace(string(c.Param("id")))
		record, err := loadClusterRecordByRef(ctx, conn, ref)
		if err == sql.ErrNoRows {
			response.Fail(c, http.StatusNotFound, "集群不存在")
			return
		}
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取集群失败")
			return
		}
		export := clusterExportMap(record)
		response.OK(c, map[string]any{"yaml": simpleYAML(export, 0), "cluster": export})
	}
}

func parseClusterYAML(raw []byte) (map[string]any, error) {
	out := map[string]any{}
	decoder := utilyaml.NewYAMLOrJSONDecoder(strings.NewReader(string(raw)), 4096)
	if err := decoder.Decode(&out); err != nil {
		return nil, fmt.Errorf("解析 YAML 失败: %w", err)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("YAML 内容为空")
	}
	if nested, ok := out["spec"].(map[string]any); ok {
		for k, v := range nested {
			if _, exists := out[k]; !exists {
				out[k] = v
			}
		}
	}
	if metadata, ok := out["metadata"].(map[string]any); ok {
		if name := crud.TextField(metadata, "name"); name != "" {
			if _, exists := out["name"]; !exists {
				out["name"] = name
			}
		}
		if annotations, ok := metadata["annotations"].(map[string]any); ok {
			out["annotations"] = annotations
		}
	}
	return out, nil
}

func clusterImportYAMLHandler(conn *sql.DB, invalidate func()) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		body := map[string]any{}
		raw, err := c.Body()
		if err != nil || len(raw) == 0 {
			response.Fail(c, http.StatusBadRequest, "缺少 YAML 内容")
			return
		}
		if json.Unmarshal(raw, &body) == nil && body != nil {
			if yamlText, ok := body["yaml"].(string); ok && strings.TrimSpace(yamlText) != "" {
				parsed, err := parseClusterYAML([]byte(yamlText))
				if err != nil {
					response.Fail(c, http.StatusBadRequest, err.Error())
					return
				}
				for k, v := range body {
					if k != "yaml" && k != "kubeconfig" {
						if _, exists := parsed[k]; !exists {
							parsed[k] = v
						}
					}
				}
				if kc, ok := body["kubeconfig"].(string); ok {
					parsed["kubeconfig"] = kc
				}
				body = parsed
			}
		} else {
			parsed, parseErr := parseClusterYAML(raw)
			if parseErr != nil {
				response.Fail(c, http.StatusBadRequest, parseErr.Error())
				return
			}
			body = parsed
		}
		if kubeconfig := crud.TextField(body, "kubeconfig"); strings.TrimSpace(kubeconfig) != "" {
			result, err := importKubeconfig(ctx, conn, body)
			if invalidate != nil {
				invalidate()
			}
			if err != nil {
				response.Fail(c, http.StatusBadRequest, err.Error())
				return
			}
			response.OK(c, result)
			return
		}
		name := strings.TrimSpace(crud.TextField(body, "name"))
		if name == "" {
			response.Fail(c, http.StatusBadRequest, "缺少集群名称")
			return
		}
		var rawExisting []byte
		existing := map[string]any{}
		if err := conn.QueryRowContext(ctx, "SELECT data FROM `cluster_clusters` WHERE name = ? ORDER BY id LIMIT 1", name).Scan(&rawExisting); err == nil {
			_ = json.Unmarshal(rawExisting, &existing)
		}
		for _, key := range []string{"env", "provider", "region", "description", "fleetWorkspaceName", "agentDeploymentCustomization", "annotations"} {
			if value, ok := body[key]; ok && value != nil {
				existing[key] = value
			}
		}
		existing["name"] = name
		existing["id"] = name
		if targetName(existing["clusterId"]) == "" {
			clusterID, err := newClusterID()
			if err != nil {
				response.Fail(c, http.StatusInternalServerError, "生成 clusterId 失败")
				return
			}
			existing["clusterId"] = clusterID
		}
		if targetName(existing["status"]) == "" {
			existing["status"] = "Pending"
		}
		if targetName(existing["importMode"]) == "" {
			existing["importMode"] = "agent"
		}
		if targetName(existing["driver"]) == "" {
			existing["driver"] = "imported"
		}
		if targetName(existing["fleetWorkspaceName"]) == "" {
			existing["fleetWorkspaceName"] = fleetDefaultWorkspace(ctx)
		}
		existing["updatedAt"] = crud.Now()
		saved, err := upsertCluster(ctx, conn, existing)
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "保存集群失败")
			return
		}
		if invalidate != nil {
			invalidate()
		}
		delete(saved, "kubeconfigEnc")
		response.OK(c, map[string]any{"cluster": saved})
	}
}
