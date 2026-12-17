package search

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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

// SearchLogs 按关键字检索日志；keyword 为空时返回最新记录。
func (c *Client) SearchLogs(ctx context.Context, keyword string, from, size int) ([]map[string]any, int64, error) {
	if c == nil {
		return nil, 0, nil
	}
	query := map[string]any{"match_all": map[string]any{}}
	var q map[string]any
	if keyword != "" {
		q = map[string]any{
			"multi_match": map[string]any{
				"query":  keyword,
				"fields": []string{"msg^2", "pod", "level", "time"},
			},
		}
	} else {
		q = query
	}
	body, _ := json.Marshal(map[string]any{
		"from":  from,
		"size":  size,
		"query": q,
	})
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
		rows = append(rows, h.Source)
	}
	return rows, parsed.Hits.Total.Value, nil
}
