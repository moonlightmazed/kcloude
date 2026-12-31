package search

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Client 是可选的 Elasticsearch 检索客户端，用于日志中心。url 为空时返回 nil。
type Client struct {
	baseURL string
	index   string
	http    *http.Client
}

func New(baseURL, index string) *Client {
	if baseURL == "" {
		return nil
	}
	if index == "" {
		index = "kcloudde-logs"
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		index:   index,
		http:    &http.Client{Timeout: 3 * time.Second},
	}
}

type hit struct {
	ID     string         `json:"_id"`
	Source map[string]any `json:"_source"`
}

type searchResp struct {
	Hits struct {
		Total struct {
			Value int64 `json:"value"`
		} `json:"total"`
		Hits []hit `json:"hits"`
	} `json:"hits"`
}

// EnsureLogsIndex 在索引不存在时创建日志索引映射。
func (c *Client) EnsureLogsIndex(ctx context.Context) error {
	return c.ensureIndex(ctx, map[string]any{
		"id":        map[string]any{"type": "keyword"},
		"time":      map[string]any{"type": "keyword"},
		"level":     map[string]any{"type": "keyword"},
		"pod":       map[string]any{"type": "keyword"},
		"namespace": map[string]any{"type": "keyword"},
		"cluster":   map[string]any{"type": "keyword"},
		"container": map[string]any{"type": "keyword"},
		"stream":    map[string]any{"type": "keyword"},
		"msg":       map[string]any{"type": "text"},
		// Kubernetes 元数据里的标签、注解键带点号（如 app 与 app.kubernetes.io/name），
		// 交给动态映射会在不同 Pod 之间产生「同一字段既是值又是对象」的冲突，导致整条日志写入失败。
		// 这些字段不参与检索，整体按 flattened 原样保存即可。
		"kubernetes":           map[string]any{"type": "flattened"},
		"kubernetes_namespace": map[string]any{"type": "flattened"},
	})
}

// EnsureAuditIndex 在索引不存在时创建审计日志索引映射。
func (c *Client) EnsureAuditIndex(ctx context.Context) error {
	return c.ensureIndex(ctx, map[string]any{
		"id":       map[string]any{"type": "keyword"},
		"time":     map[string]any{"type": "keyword"},
		"user":     map[string]any{"type": "keyword"},
		"action":   map[string]any{"type": "keyword"},
		"resource": map[string]any{"type": "keyword"},
		"cluster":  map[string]any{"type": "keyword"},
		"result":   map[string]any{"type": "keyword"},
		"ip":       map[string]any{"type": "keyword"},
		"detail":   map[string]any{"type": "text"},
	})
}

func (c *Client) ensureIndex(ctx context.Context, properties map[string]any) error {
	if c == nil {
		return nil
	}
	headReq, err := http.NewRequestWithContext(ctx, http.MethodHead, c.baseURL+"/"+c.index, nil)
	if err != nil {
		return err
	}
	if resp, err := c.http.Do(headReq); err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			// 索引已存在时补充新增字段映射（ES 允许向已有 mapping 追加新字段）。
			// 追加失败（例如既有字段类型与现在不一致）要反馈给调用方，否则部分文档会一直写入失败而无人察觉。
			patchBody, _ := json.Marshal(map[string]any{"properties": properties})
			patchReq, reqErr := http.NewRequestWithContext(ctx, http.MethodPut, c.baseURL+"/"+c.index+"/_mapping", bytes.NewReader(patchBody))
			if reqErr != nil {
				return reqErr
			}
			patchReq.Header.Set("Content-Type", "application/json")
			patchResp, patchErr := c.http.Do(patchReq)
			if patchErr != nil {
				return patchErr
			}
			defer patchResp.Body.Close()
			if patchResp.StatusCode >= 300 {
				data, _ := io.ReadAll(io.LimitReader(patchResp.Body, 512))
				return fmt.Errorf("es update mapping %s: status %d %s", c.index, patchResp.StatusCode, strings.TrimSpace(string(data)))
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(patchResp.Body, 4<<10))
			return nil
		}
	} else {
		return err
	}
	body, err := json.Marshal(map[string]any{"mappings": map[string]any{"properties": properties}})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.baseURL+"/"+c.index, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("es create index %s: status %d %s", c.index, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	return nil
}

// IndexDoc 以指定文档 ID 写入当前索引（存在则覆盖），用于审计日志等双写场景。
func (c *Client) IndexDoc(ctx context.Context, id string, doc map[string]any) error {
	if c == nil {
		return nil
	}
	body, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	url := fmt.Sprintf("%s/%s/_doc/%s", c.baseURL, c.index, url.PathEscape(id))
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("es status %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	return nil
}

func (c *Client) searchDocs(ctx context.Context, keyword string, searchFields []string, filters map[string]string, exactFilters bool, from, size int, defaultSort string, sortField, sortOrder, start, end string) ([]map[string]any, int64, error) {
	if c == nil {
		return nil, 0, nil
	}
	must := make([]any, 0, 1)
	if keyword != "" {
		must = append(must, map[string]any{
			"multi_match": map[string]any{
				"query":  keyword,
				"fields": searchFields,
			},
		})
	}
	filter := make([]any, 0, len(filters))
	keys := make([]string, 0, len(filters))
	for k := range filters {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := strings.TrimSpace(filters[k])
		if v == "" {
			continue
		}
		if exactFilters {
			filter = append(filter, map[string]any{"term": map[string]any{k: v}})
		} else {
			filter = append(filter, map[string]any{"match_phrase": map[string]any{k: v}})
		}
	}
	if start = strings.TrimSpace(start); start != "" || strings.TrimSpace(end) != "" {
		timeRange := map[string]any{}
		if start != "" {
			timeRange["gte"] = start
		}
		if end = strings.TrimSpace(end); end != "" {
			timeRange["lte"] = end
		}
		filter = append(filter, map[string]any{"range": map[string]any{"time": timeRange}})
	}
	var q map[string]any
	switch {
	case len(must) == 0 && len(filter) == 0:
		q = map[string]any{"match_all": map[string]any{}}
	default:
		boolQuery := map[string]any{}
		if len(must) > 0 {
			boolQuery["must"] = must
		}
		if len(filter) > 0 {
			boolQuery["filter"] = filter
		}
		q = map[string]any{"bool": boolQuery}
	}
	payload := map[string]any{
		"from":             from,
		"size":             size,
		"query":            q,
		"track_total_hits": true,
	}
	if sortField == "" {
		sortField = defaultSort
	}
	if sortField != "" {
		order := "desc"
		if sortOrder == "ascend" {
			order = "asc"
		}
		payload["sort"] = []map[string]any{{sortField: map[string]any{"order": order, "unmapped_type": "keyword"}}}
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("%s/%s/_search", c.baseURL, c.index), bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, 0, fmt.Errorf("es status %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	var parsed searchResp
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return nil, 0, err
	}
	rows := make([]map[string]any, 0, len(parsed.Hits.Hits))
	for _, h := range parsed.Hits.Hits {
		row := h.Source
		if row == nil {
			row = map[string]any{}
		}
		if _, ok := row["_id"]; !ok && h.ID != "" {
			row["_id"] = h.ID
		}
		rows = append(rows, row)
	}
	return rows, parsed.Hits.Total.Value, nil
}

// SearchLogs 按关键字与精确筛选条件检索日志；keyword 为空时返回最新记录。
// filters 支持 level、pod 等字段的精确匹配。
func (c *Client) SearchLogs(ctx context.Context, keyword string, filters map[string]string, from, size int, sortField, sortOrder string) ([]map[string]any, int64, error) {
	return c.searchDocs(ctx, keyword, []string{"msg^2", "pod", "level", "time"}, filters, true, from, size, "time", sortField, sortOrder, "", "")
}

// SearchLogsWithRange 在日志检索中增加服务端时间范围过滤；时间字段沿用 Kcloude 规范化的 time。
func (c *Client) SearchLogsWithRange(ctx context.Context, keyword string, filters map[string]string, from, size int, sortField, sortOrder, start, end string) ([]map[string]any, int64, error) {
	return c.searchDocs(ctx, keyword, []string{"msg^2", "pod", "level", "time", "namespace", "cluster"}, filters, true, from, size, "time", sortField, sortOrder, start, end)
}

// SearchAuditLogs 按关键字与筛选条件检索审计日志（用户 / 集群 / 结果 / 操作等）。
func (c *Client) SearchAuditLogs(ctx context.Context, keyword string, filters map[string]string, from, size int, sortField, sortOrder string) ([]map[string]any, int64, error) {
	fields := []string{"user^2", "action^2", "resource", "cluster", "detail", "result", "time", "ip"}
	return c.searchDocs(ctx, keyword, fields, filters, false, from, size, "time", sortField, sortOrder, "", "")
}
