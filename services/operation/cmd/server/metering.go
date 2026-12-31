package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

// serviceBaseDefaults 是未配置 SVC_* 时使用的本机默认地址；basePath 为空时请求会发往 "/api/..." 并必然失败。
var serviceBaseDefaults = map[string]string{
	"SVC_SECURITY": "http://127.0.0.1:9006",
	"SVC_CLUSTER":  "http://127.0.0.1:9001",
}

func fetchServiceList(ctx context.Context, basePath, path string) ([]map[string]any, error) {
	base := strings.TrimRight(config.Get(basePath, serviceBaseDefaults[basePath]), "/")
	client := &http.Client{Timeout: 3 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return nil, err
	}
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("请求 %s 失败: HTTP %d", path, resp.StatusCode)
	}
	var parsed struct {
		Code int              `json:"code"`
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	if parsed.Code != 0 {
		return nil, fmt.Errorf("请求 %s 返回错误码 %d", path, parsed.Code)
	}
	return parsed.Data, nil
}

func splitValues(raw any) []string {
	text := strings.TrimSpace(fmt.Sprint(raw))
	if text == "" || text == "<nil>" {
		return nil
	}
	out := make([]string, 0)
	for _, part := range strings.FieldsFunc(text, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；' || r == ' ' || r == '\n'
	}) {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func priceFromEnv(key string, fallback float64) float64 {
	raw := strings.TrimSpace(config.Get(key, ""))
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || v < 0 {
		return fallback
	}
	return v
}

func tenantCostRow(ctx context.Context, conn *sql.DB, tenant, cluster, cpuText, memText, storageText, monthText string) error {
	var id uint64
	var oldRaw []byte
	err := conn.QueryRowContext(ctx,
		"SELECT id, data FROM `operation_cost_rows` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.tenant')) = ? AND JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ? ORDER BY id LIMIT 1",
		tenant, cluster,
	).Scan(&id, &oldRaw)
	now := crud.Now()
	if errors.Is(err, sql.ErrNoRows) {
		row := map[string]any{
			"tenant": tenant, "cluster": cluster,
			"cpu": cpuText, "mem": memText, "storage": storageText,
			"month": monthText, "trend": "-", "budget": 0,
			"updatedAt": now, "source": "metering",
		}
		raw, _ := json.Marshal(row)
		_, err = conn.ExecContext(ctx, "INSERT INTO `operation_cost_rows` (name, data) VALUES (?, ?)", tenant, raw)
		return err
	}
	if err != nil {
		return err
	}
	existing := map[string]any{}
	if json.Unmarshal(oldRaw, &existing) != nil {
		existing = map[string]any{}
	}
	existing["tenant"] = tenant
	existing["cluster"] = cluster
	existing["cpu"] = cpuText
	existing["mem"] = memText
	existing["storage"] = storageText
	oldAmount := costOfText(fmt.Sprint(existing["month"]))
	newAmount := costOfText(monthText)
	existing["month"] = monthText
	if oldAmount > 0 {
		delta := (newAmount - oldAmount) / oldAmount * 100
		existing["trend"] = fmt.Sprintf("%+.1f%%", delta)
	}
	existing["updatedAt"] = now
	existing["source"] = "metering"
	if _, ok := existing["trend"]; !ok {
		existing["trend"] = "0.0%"
	}
	if _, ok := existing["budget"]; !ok {
		existing["budget"] = 0
	}
	raw, _ := json.Marshal(existing)
	_, err = conn.ExecContext(ctx, "UPDATE `operation_cost_rows` SET name = ?, data = ? WHERE id = ?", tenant, raw, id)
	return err
}

func costOfText(raw string) float64 {
	cleaned := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(raw, "¥", ""), "￥", ""))
	var amount float64
	_, _ = fmt.Sscanf(cleaned, "%f", &amount)
	return amount
}

func refreshCostRows(ctx context.Context, conn *sql.DB, cacheClient *cache.Client) (int, error) {
	tenants, err := fetchServiceList(ctx, "SVC_SECURITY", "/api/security/tenants?page=1&pageSize=100")
	if err != nil {
		return 0, fmt.Errorf("读取租户列表失败: %w", err)
	}
	clusterRows, err := fetchServiceList(ctx, "SVC_CLUSTER", "/api/cluster/clusters?page=1&pageSize=100")
	if err != nil {
		return 0, fmt.Errorf("读取集群列表失败: %w", err)
	}
	allClusters := make([]string, 0, len(clusterRows))
	for _, row := range clusterRows {
		name := strings.TrimSpace(fmt.Sprint(row["name"]))
		if name != "" && name != "<nil>" {
			allClusters = append(allClusters, name)
		}
	}
	cpuPrice := priceFromEnv("PRICE_CPU_CORE_HOUR", 0.5)
	memPrice := priceFromEnv("PRICE_MEM_GIB_HOUR", 0.05)
	storagePrice := priceFromEnv("PRICE_STORAGE_GIB_MONTH", 0.2)
	const hoursPerMonth = 730.0
	updated := 0
	for _, tenantRow := range tenants {
		tenant := strings.TrimSpace(fmt.Sprint(tenantRow["name"]))
		if tenant == "" || tenant == "<nil>" {
			continue
		}
		nsList := splitValues(tenantRow["namespaces"])
		nsSet := map[string]bool{}
		for _, ns := range nsList {
			nsSet[ns] = true
		}
		if len(nsSet) == 0 {
			logger.Printf("[operation] 租户 %s 未配置 namespaces，跳过成本计量，避免统计整个集群", tenant)
			continue
		}
		clusterList := splitValues(tenantRow["clusters"])
		targetClusters := make([]string, 0)
		if len(clusterList) == 0 || (len(clusterList) == 1 && (clusterList[0] == "全部" || clusterList[0] == "*")) {
			targetClusters = append(targetClusters, allClusters...)
		} else {
			for _, allowed := range clusterList {
				for _, c := range allClusters {
					if c == allowed {
						targetClusters = append(targetClusters, c)
					}
				}
			}
		}
		for _, cluster := range targetClusters {
			clients, err := kubeclient.ClientsForCluster(ctx, cluster)
			if err != nil {
				logger.Printf("[operation] 计量读取集群 %s 失败: %v", cluster, err)
				continue
			}
			pods, err := clients.Kube.CoreV1().Pods(metav1.NamespaceAll).List(ctx, metav1.ListOptions{})
			if err != nil {
				logger.Printf("[operation] 计量读取集群 %s Pod 失败: %v", cluster, err)
				continue
			}
			var cpuMilli, memBytes float64
			for _, pod := range pods.Items {
				if !nsSet[pod.Namespace] {
					continue
				}
				if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
					continue
				}
				containers := append([]corev1.Container{}, pod.Spec.Containers...)
				// init container 是串行峰值，不应与业务容器直接叠加；只计业务容器 requests。
				for _, c := range containers {
					if q, ok := c.Resources.Requests[corev1.ResourceCPU]; ok {
						cpuMilli += float64(q.MilliValue())
					} else if q, ok := c.Resources.Limits[corev1.ResourceCPU]; ok {
						cpuMilli += float64(q.MilliValue())
					}
					if q, ok := c.Resources.Requests[corev1.ResourceMemory]; ok {
						memBytes += float64(q.Value())
					} else if q, ok := c.Resources.Limits[corev1.ResourceMemory]; ok {
						memBytes += float64(q.Value())
					}
				}
			}
			var storageBytes float64
			if pvcs, err := clients.Kube.CoreV1().PersistentVolumeClaims(metav1.NamespaceAll).List(ctx, metav1.ListOptions{}); err == nil {
				for _, pvc := range pvcs.Items {
					if !nsSet[pvc.Namespace] {
						continue
					}
					if q, ok := pvc.Spec.Resources.Requests[corev1.ResourceStorage]; ok {
						storageBytes += float64(q.Value())
					}
				}
			}
			cores := cpuMilli / 1000.0
			memGiB := memBytes / (1024 * 1024 * 1024)
			storageGiB := storageBytes / (1024 * 1024 * 1024)
			cost := cores*hoursPerMonth*cpuPrice + memGiB*hoursPerMonth*memPrice + storageGiB*storagePrice
			if err := tenantCostRow(ctx, conn, tenant, cluster,
				fmt.Sprintf("%.2f 核", cores),
				fmt.Sprintf("%.2f GiB", memGiB),
				fmt.Sprintf("%.3f TiB", storageGiB/1024),
				fmt.Sprintf("¥ %.2f", cost),
			); err != nil {
				logger.Printf("[operation] 写入成本记录失败 %s/%s: %v", tenant, cluster, err)
				continue
			}
			updated++
		}
	}
	if cacheClient != nil {
		cacheClient.Bump(ctx, "kcloudde:crud:operation_cost_rows:ver")
	}
	return updated, nil
}

func calculateBudgetUsage(costText string, budget float64) float64 {
	if budget <= 0 {
		return 0
	}
	amount := 0.0
	cleaned := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(costText, "¥", ""), "￥", ""))
	_, _ = fmt.Sscanf(cleaned, "%f", &amount)
	return amount / budget * 100
}

func meteringLoop(ctx context.Context, conn *sql.DB, cacheClient *cache.Client, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	// 启动后先刷新一次，否则首次部署的成本页要等满一个周期才有数据。
	initial := time.NewTimer(20 * time.Second)
	defer initial.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-initial.C:
			runMeteringRefresh(ctx, conn, cacheClient)
		case <-ticker.C:
			runMeteringRefresh(ctx, conn, cacheClient)
		}
	}
}

func runMeteringRefresh(ctx context.Context, conn *sql.DB, cacheClient *cache.Client) {
	evalCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	updated, err := refreshCostRows(evalCtx, conn, cacheClient)
	if err != nil {
		logger.Printf("[operation] 成本计量刷新失败: %v", err)
	} else {
		logger.Printf("[operation] 成本计量刷新完成，更新 %d 条记录", updated)
	}
}

func start(h *server.Hertz, _ *crud.Registry, conn *sql.DB) error {
	cacheClient := cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0)
	h.POST("/api/operation/metering/refresh", func(ctx context.Context, c *app.RequestContext) {
		evalCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
		updated, err := refreshCostRows(evalCtx, conn, cacheClient)
		if err != nil {
			response.Fail(c, http.StatusBadGateway, "成本计量刷新失败: "+err.Error())
			logger.Printf("[operation] metering refresh: %v", err)
			return
		}
		response.OK(c, map[string]any{"updated": updated, "refreshedAt": crud.Now()})
	})
	interval := 5 * time.Minute
	if raw := strings.TrimSpace(config.Get("METERING_INTERVAL", "")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d >= 10*time.Second {
			interval = d
		}
	}
	go meteringLoop(context.Background(), conn, cacheClient, interval)
	logger.Printf("[operation] 成本计量定时刷新已启动，间隔 %s", interval)
	return nil
}
