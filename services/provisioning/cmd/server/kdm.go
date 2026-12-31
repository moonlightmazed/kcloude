package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/response"
)

const kdmCacheTTL = 24 * time.Hour

type kdmVersion struct {
	Version     string `json:"version"`
	Recommended bool   `json:"recommended"`
	Deprecated  bool   `json:"deprecated"`
	ReleaseDate string `json:"releaseDate,omitempty"`
}

var builtinVersions = map[string][]kdmVersion{
	"k3s": {
		{Version: "v1.32.5+k3s1", Recommended: true, ReleaseDate: "2026-11-20"},
		{Version: "v1.31.6+k3s1", ReleaseDate: "2026-10-18"},
		{Version: "v1.30.8+k3s1", ReleaseDate: "2026-09-12"},
		{Version: "v1.29.10+k3s1", Deprecated: true, ReleaseDate: "2026-08-01"},
	},
	"rke2": {
		{Version: "v1.32.5+rke2r1", Recommended: true, ReleaseDate: "2026-11-20"},
		{Version: "v1.31.6+rke2r1", ReleaseDate: "2026-10-18"},
		{Version: "v1.30.8+rke2r1", ReleaseDate: "2026-09-12"},
		{Version: "v1.29.10+rke2r1", Deprecated: true, ReleaseDate: "2026-08-01"},
	},
}

func normalizeDistro(raw string) (string, error) {
	distro := strings.ToLower(strings.TrimSpace(raw))
	if distro == "" {
		distro = "k3s"
	}
	if distro != "k3s" && distro != "rke2" {
		return "", errBadRequest("distro 必须是 k3s 或 rke2")
	}
	return distro, nil
}

func distroForVersion(version string) string {
	lower := strings.ToLower(strings.TrimSpace(version))
	if strings.Contains(lower, "rke2") {
		return "rke2"
	}
	return "k3s"
}

func builtinKDMVersions(distro string) []map[string]any {
	list := builtinVersions[distro]
	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		out = append(out, map[string]any{
			"version": item.Version, "recommended": item.Recommended,
			"deprecated": item.Deprecated, "releaseDate": item.ReleaseDate,
		})
	}
	return out
}

func parseVersionsPayload(payload any) ([]map[string]any, error) {
	var list []any
	switch typed := payload.(type) {
	case []any:
		list = typed
	case map[string]any:
		if raw, ok := typed["versions"]; ok {
			switch v := raw.(type) {
			case []any:
				list = v
			case []map[string]any:
				out := make([]map[string]any, 0, len(v))
				for _, item := range v {
					out = append(out, item)
				}
				return out, nil
			}
		}
	}
	if len(list) == 0 {
		return nil, errors.New("版本数据为空")
	}
	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		switch v := item.(type) {
		case string:
			if strings.TrimSpace(v) != "" {
				out = append(out, map[string]any{"version": strings.TrimSpace(v), "recommended": false, "deprecated": false})
			}
		case map[string]any:
			version := text(v["version"])
			if version == "" {
				continue
			}
			out = append(out, map[string]any{
				"version": version, "recommended": mapBool(v, "recommended", false),
				"deprecated": mapBool(v, "deprecated", false), "releaseDate": text(v["releaseDate"]),
			})
		}
	}
	if len(out) == 0 {
		return nil, errors.New("版本数据无有效条目")
	}
	return out, nil
}

func (a *provisioningApp) kdmConfigBaseURL(ctx context.Context) string {
	raw := strings.TrimSpace(config.Get("KDM_URL", ""))
	if raw == "" {
		raw = a.setting(ctx, "rke-metadata-config", "")
	}
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "{") {
		parsed := map[string]any{}
		if json.Unmarshal([]byte(raw), &parsed) == nil {
			if u := text(parsed["url"]); u != "" {
				return strings.TrimRight(u, "/")
			}
		}
		return ""
	}
	return strings.TrimRight(raw, "/")
}

func (a *provisioningApp) kdmBranch(ctx context.Context) string {
	return a.setting(ctx, "kdm-branch", "latest")
}

func (a *provisioningApp) fetchKDMVersions(ctx context.Context, distro string) ([]map[string]any, string, error) {
	base := a.kdmConfigBaseURL(ctx)
	if base == "" {
		return builtinKDMVersions(distro), "builtin", nil
	}
	branch := a.kdmBranch(ctx)
	url := base + "/" + branch + "/" + distro + ".json"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, "", err
	}
	client := &http.Client{Timeout: 8 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("KDM 返回 HTTP %d", resp.StatusCode)
	}
	var payload any
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, "", fmt.Errorf("解析 KDM 版本数据失败: %w", err)
	}
	versions, err := parseVersionsPayload(payload)
	if err != nil {
		return nil, "", err
	}
	return versions, url, nil
}

func (a *provisioningApp) loadKdmCache(ctx context.Context, name string) (map[string]any, error) {
	_, data, err := a.loadByName(ctx, "provisioning_kdm_cache", name)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (a *provisioningApp) saveKdmCache(ctx context.Context, name string, payload any, source string, stale bool, errMsg string) error {
	record := map[string]any{
		"payload": payload, "source": source, "stale": stale,
		"fetchedAt": nowRFC(), "error": errMsg,
	}
	id, _, err := a.loadByName(ctx, "provisioning_kdm_cache", name)
	if err == nil && id > 0 {
		return a.update(ctx, "provisioning_kdm_cache", id, name, record)
	}
	_, err = a.insert(ctx, "provisioning_kdm_cache", name, record)
	return err
}

func (a *provisioningApp) cachedKdm(ctx context.Context, name string) (map[string]any, bool) {
	data, err := a.loadKdmCache(ctx, name)
	if err != nil {
		return nil, false
	}
	if fetchedAt := text(data["fetchedAt"]); fetchedAt != "" {
		if t, err := time.Parse(time.RFC3339, fetchedAt); err == nil {
			data["fresh"] = time.Since(t) < kdmCacheTTL
		}
	}
	return data, true
}

func recommendedVersion(versions []map[string]any) string {
	for _, item := range versions {
		if mapBool(item, "recommended", false) {
			return text(item["version"])
		}
	}
	if len(versions) > 0 {
		return text(versions[0]["version"])
	}
	return ""
}

func (a *provisioningApp) kdmVersionsPayload(ctx context.Context, distro string, force bool) map[string]any {
	distro, err := normalizeDistro(distro)
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	cache, hasCache := a.cachedKdm(ctx, distro)
	if hasCache && !force && mapBool(cache, "fresh", false) {
		versions, _ := parseVersionsPayload(cache["payload"])
		return a.kdmVersionResponse(ctx, distro, versions, mapBool(cache, "stale", false), text(cache["source"]), text(cache["fetchedAt"]), text(cache["error"]))
	}
	versions, source, fetchErr := a.fetchKDMVersions(ctx, distro)
	if fetchErr == nil {
		_ = a.saveKdmCache(ctx, distro, versions, source, false, "")
		return a.kdmVersionResponse(ctx, distro, versions, false, source, nowRFC(), "")
	}
	if hasCache {
		versions, parseErr := parseVersionsPayload(cache["payload"])
		if parseErr == nil {
			_ = a.saveKdmCache(ctx, distro, cache["payload"], text(cache["source"]), true, fetchErr.Error())
			return a.kdmVersionResponse(ctx, distro, versions, true, text(cache["source"]), text(cache["fetchedAt"]), fetchErr.Error())
		}
	}
	versions = builtinKDMVersions(distro)
	_ = a.saveKdmCache(ctx, distro, versions, "builtin", true, fetchErr.Error())
	return a.kdmVersionResponse(ctx, distro, versions, true, "builtin", nowRFC(), fetchErr.Error())
}

func (a *provisioningApp) kdmVersionResponse(ctx context.Context, distro string, versions []map[string]any, stale bool, source, fetchedAt, errMsg string) map[string]any {
	recommended := recommendedVersion(versions)
	defaultVersion := recommended
	settingKey := distro + "-default-version"
	if configured := a.setting(ctx, settingKey, ""); configured != "" {
		for _, item := range versions {
			if text(item["version"]) == configured {
				defaultVersion = configured
				break
			}
		}
	}
	out := map[string]any{
		"distro": distro, "versions": versions, "recommendedVersion": recommended,
		"defaultVersion": defaultVersion, "stale": stale, "source": source, "fetchedAt": fetchedAt,
	}
	if errMsg != "" {
		out["error"] = errMsg
	}
	return out
}

func (a *provisioningApp) kdmVersions(ctx context.Context, c *app.RequestContext) {
	distro, err := normalizeDistro(string(c.Query("distro")))
	if err != nil {
		writeError(c, err)
		return
	}
	payload := a.kdmVersionsPayload(ctx, distro, false)
	if msg, ok := payload["error"].(string); ok && msg != "" && payload["versions"] == nil {
		writeError(c, errBadRequest("%s", msg))
		return
	}
	response.OK(c, payload)
}

func (a *provisioningApp) kdmDriverSchemaPayload(ctx context.Context, name string, force bool) map[string]any {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" {
		return map[string]any{"error": "缺少驱动名称"}
	}
	cacheName := "driver-schema:" + name
	cache, hasCache := a.cachedKdm(ctx, cacheName)
	if hasCache && !force && mapBool(cache, "fresh", false) {
		payload := mapMap(cache, "payload")
		return map[string]any{
			"name": name, "fields": asList(payload["fields"]), "schema": payload,
			"stale": mapBool(cache, "stale", false), "source": text(cache["source"]),
			"fetchedAt": text(cache["fetchedAt"]), "error": text(cache["error"]),
		}
	}
	driver, err := a.driverRecordByName(ctx, name)
	if err == nil {
		fields := asList(driver["schema"])
		if len(fields) == 0 {
			if builtin, ok := builtinDriverSchema(name); ok {
				fields = builtin
			}
		}
		payload := map[string]any{"fields": fields}
		_ = a.saveKdmCache(ctx, cacheName, payload, "driver", false, "")
		return map[string]any{
			"name": name, "fields": fields, "schema": payload,
			"stale": false, "source": "driver", "fetchedAt": nowRFC(),
		}
	}
	if builtin, ok := builtinDriverSchema(name); ok {
		payload := map[string]any{"fields": builtin}
		_ = a.saveKdmCache(ctx, cacheName, payload, "builtin", false, "")
		return map[string]any{
			"name": name, "fields": builtin, "schema": payload,
			"stale": false, "source": "builtin", "fetchedAt": nowRFC(),
		}
	}
	if hasCache {
		payload := mapMap(cache, "payload")
		return map[string]any{
			"name": name, "fields": asList(payload["fields"]), "schema": payload,
			"stale": true, "source": text(cache["source"]), "fetchedAt": text(cache["fetchedAt"]),
			"error": "驱动不存在，返回缓存",
		}
	}
	return map[string]any{"error": "驱动 schema 不存在"}
}

func (a *provisioningApp) kdmDriverSchema(ctx context.Context, c *app.RequestContext) {
	name := strings.TrimSpace(string(c.Query("name")))
	payload := a.kdmDriverSchemaPayload(ctx, name, false)
	if msg, ok := payload["error"].(string); ok && msg != "" && payload["fields"] == nil {
		writeError(c, errNotFound("%s", msg))
		return
	}
	response.OK(c, payload)
}

func (a *provisioningApp) kdmRefresh(ctx context.Context, c *app.RequestContext) {
	errorsList := make([]string, 0)
	distroResults := map[string]any{}
	for _, distro := range []string{"k3s", "rke2"} {
		result := a.kdmVersionsPayload(ctx, distro, true)
		if msg, ok := result["error"].(string); ok && msg != "" {
			errorsList = append(errorsList, distro+": "+msg)
		}
		distroResults[distro] = result
	}
	drivers, _ := a.listRows(ctx, "provisioning_node_drivers", "")
	for _, driver := range drivers {
		name := text(driver["name"])
		payload := a.kdmDriverSchemaPayload(ctx, name, true)
		if msg, ok := payload["error"].(string); ok && msg != "" {
			errorsList = append(errorsList, name+": "+msg)
		}
	}
	response.OK(c, map[string]any{
		"refreshedAt": nowRFC(), "distros": distroResults,
		"driverCount": len(drivers), "errors": errorsList,
	})
}

func sortedDriverRows(rows []map[string]any) {
	sort.SliceStable(rows, func(i, j int) bool {
		bi := mapBool(rows[i], "builtin", false)
		bj := mapBool(rows[j], "builtin", false)
		if bi != bj {
			return bi
		}
		return text(rows[i]["name"]) < text(rows[j]["name"])
	})
}
