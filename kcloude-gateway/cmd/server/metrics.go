package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

const metricMinutes = 1440

type metricBucket struct {
	minute    int64
	requests  int
	durations []float64
}

// MetricsTracker 只保存最近 15 分钟的门关请求计数与耗时，不依赖外部存储。
type MetricsTracker struct {
	mu      sync.Mutex
	buckets [metricMinutes]metricBucket
}

func NewMetricsTracker() *MetricsTracker {
	return &MetricsTracker{}
}

func (m *MetricsTracker) Record(d time.Duration) {
	minute := time.Now().Unix() / 60
	ms := float64(d.Microseconds()) / 1000
	m.mu.Lock()
	defer m.mu.Unlock()
	b := &m.buckets[minute%metricMinutes]
	if b.minute != minute {
		*b = metricBucket{minute: minute}
	}
	b.requests++
	if len(b.durations) < 2048 {
		b.durations = append(b.durations, ms)
	}
}

func (m *MetricsTracker) Snapshot(minutes int) (float64, float64, []float64, []float64) {
	if minutes < 1 {
		minutes = 15
	}
	if minutes > metricMinutes {
		minutes = metricMinutes
	}
	nowMinute := time.Now().Unix() / 60
	qpsSeries := make([]float64, minutes)
	p99Series := make([]float64, minutes)
	var allDurations []float64

	m.mu.Lock()
	for i := minutes - 1; i >= 0; i-- {
		minute := nowMinute - int64(i)
		b := m.buckets[minute%metricMinutes]
		idx := minutes - 1 - i
		if b.minute != minute {
			continue
		}
		qpsSeries[idx] = math.Round(float64(b.requests)/60*100) / 100
		p99Series[idx] = percentile(b.durations, 0.99)
		allDurations = append(allDurations, b.durations...)
	}
	m.mu.Unlock()

	if minutes == 0 {
		return 0, 0, qpsSeries, p99Series
	}
	return qpsSeries[minutes-1], percentile(allDurations, 0.99), qpsSeries, p99Series
}

func percentile(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	idx := int(math.Ceil(p*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return math.Round(sorted[idx]*100) / 100
}

func (gw *Gateway) observeMetrics(ctx context.Context, c *app.RequestContext) {
	start := time.Now()
	c.Next(ctx)
	if string(c.Request.URI().Path()) != "/api/overview/metrics" {
		gw.Metrics.Record(time.Since(start))
	}
}

func (gw *Gateway) metrics(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	minutes := 15
	switch string(c.Query("range")) {
	case "1h":
		minutes = 60
	case "6h":
		minutes = 360
	case "24h":
		minutes = 1440
	}
	qps, p99, qpsSeries, p99Series := gw.Metrics.Snapshot(minutes)
	callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	alertQuery := "&status=Firing"
	if cluster != "" {
		alertQuery += "&cluster=" + url.QueryEscape(cluster)
	}
	response.OK(c, map[string]any{
		"qps":          qps,
		"p99":          p99,
		"qpsSeries":    qpsSeries,
		"p99Series":    p99Series,
		"firingAlerts": gw.count(callCtx, "observability", "alert-events", alertQuery),
		"namespaces":   gw.namespaceUsage(callCtx, cluster),
	})
}

func (gw *Gateway) listRows(ctx context.Context, module, resource, cluster string) ([]map[string]any, error) {
	target := gw.Services[module]
	if target == "" {
		return nil, fmt.Errorf("unknown module %s", module)
	}
	rowURL := target + "/api/" + module + "/" + resource + "?page=1&pageSize=100"
	if cluster != "" {
		rowURL += "&cluster=" + url.QueryEscape(cluster)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rowURL, nil)
	if err != nil {
		return nil, err
	}
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := gw.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var parsed response.ListEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, err
	}
	return parsed.Data, nil
}

type namespaceUsage struct {
	name     string
	usedCPU  float64
	limitCPU float64
	usedMem  float64
	limitMem float64
}

type namespaceMetric struct {
	Name string `json:"name"`
	CPU  int    `json:"cpu"`
	Mem  int    `json:"mem"`
}

func (gw *Gateway) namespaceUsage(ctx context.Context, cluster string) []namespaceMetric {
	rows, err := gw.listRows(ctx, "workload", "deployments", cluster)
	if err != nil || len(rows) == 0 {
		return []namespaceMetric{}
	}
	usage := map[string]*namespaceUsage{}
	for _, row := range rows {
		ns := fmt.Sprint(row["namespace"])
		if ns == "" || ns == "<nil>" {
			ns = "default"
		}
		u := usage[ns]
		if u == nil {
			u = &namespaceUsage{name: ns}
			usage[ns] = u
		}
		usedCPU, limitCPU := parsePair(fmt.Sprint(row["cpu"]), false)
		usedMem, limitMem := parsePair(fmt.Sprint(row["mem"]), true)
		u.usedCPU += usedCPU
		u.limitCPU += limitCPU
		u.usedMem += usedMem
		u.limitMem += limitMem
	}
	out := make([]namespaceMetric, 0, len(usage))
	for _, u := range usage {
		out = append(out, namespaceMetric{
			Name: u.name,
			CPU:  percent(u.usedCPU, u.limitCPU),
			Mem:  percent(u.usedMem, u.limitMem),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CPU != out[j].CPU {
			return out[i].CPU > out[j].CPU
		}
		return out[i].Mem > out[j].Mem
	})
	if len(out) > 5 {
		out = out[:5]
	}
	return out
}

func percent(used, limit float64) int {
	if limit <= 0 {
		return 0
	}
	return int(math.Round(used / limit * 100))
}

func parsePair(raw string, memory bool) (float64, float64) {
	parts := strings.Split(raw, "/")
	if len(parts) < 2 {
		return 0, 0
	}
	return parseQuantity(parts[0], memory), parseQuantity(parts[1], memory)
}

func parseQuantity(raw string, memory bool) float64 {
	fields := strings.Fields(strings.TrimSpace(raw))
	if len(fields) == 0 {
		return 0
	}
	var value float64
	if _, err := fmt.Sscanf(fields[0], "%f", &value); err != nil {
		return 0
	}
	unit := ""
	if len(fields) > 1 {
		unit = fields[1]
	}
	if memory {
		switch unit {
		case "Mi":
			return value / 1024
		case "Gi", "GB":
			return value
		case "Ti":
			return value * 1024
		case "MB":
			return value / 1000
		default:
			return value
		}
	}
	if unit == "m" {
		return value / 1000
	}
	return value
}
