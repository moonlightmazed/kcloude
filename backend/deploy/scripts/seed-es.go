// 把 MySQL 中的 observability_logs 同步到 Elasticsearch，供本地验证日志检索。
// 用法：cd backend && go run deploy/scripts/seed-es.go
// 环境变量：MYSQL_DSN、ES_URL、ES_INDEX（与后端一致，均有默认值）。
//go:build ignore

package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	_ "github.com/go-sql-driver/mysql"
)

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func main() {
	dsn := getenv("MYSQL_DSN", "root:root@tcp(127.0.0.1:13306)/kcloudde?parseTime=true&charset=utf8mb4&loc=Local")
	esURL := strings.TrimRight(getenv("ES_URL", "http://127.0.0.1:19200"), "/")
	index := getenv("ES_INDEX", "kcloudde-logs")
	client := &http.Client{Timeout: 10 * time.Second}

	conn, err := sql.Open("mysql", dsn)
	if err != nil {
		panic(err)
	}
	defer conn.Close()
	rows, err := conn.Query("SELECT data FROM `observability_logs` ORDER BY id")
	if err != nil {
		panic(err)
	}
	defer rows.Close()

	var bulk bytes.Buffer
	count := 0
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			panic(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			fmt.Fprintf(os.Stderr, "跳过无法解析的日志: %v\n", err)
			continue
		}
		line, _ := json.Marshal(map[string]any{"index": map[string]any{"_index": index}})
		bulk.Write(line)
		bulk.WriteByte('\n')
		bulk.Write(raw)
		bulk.WriteByte('\n')
		count++
	}

	// 删除旧索引后重建，保证结果与 MySQL 一致。
	req, _ := http.NewRequest(http.MethodDelete, esURL+"/"+index, nil)
	if resp, err := client.Do(req); err == nil {
		resp.Body.Close()
	}

	req, _ = http.NewRequest(http.MethodPut, esURL+"/"+index, strings.NewReader(`{
  "mappings": {
    "properties": {
      "time":  { "type": "keyword" },
      "level": { "type": "keyword" },
      "pod":   { "type": "keyword" },
      "cluster": { "type": "keyword" },
      "msg":   { "type": "text" }
    }
  }
}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		panic(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		panic(fmt.Sprintf("创建索引失败: %d %s", resp.StatusCode, body))
	}

	req, _ = http.NewRequest(http.MethodPost, esURL+"/_bulk", &bulk)
	req.Header.Set("Content-Type", "application/x-ndjson")
	resp, err = client.Do(req)
	if err != nil {
		panic(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		panic(fmt.Sprintf("写入文档失败: %d %s", resp.StatusCode, body))
	}
	var result struct {
		Errors bool `json:"errors"`
	}
	_ = json.Unmarshal(body, &result)
	if result.Errors {
		panic(fmt.Sprintf("批量写入有错误: %s", body))
	}

	// 刷新索引，使立即可搜。
	req, _ = http.NewRequest(http.MethodPost, esURL+"/"+index+"/_refresh", nil)
	if resp, err := client.Do(req); err == nil {
		resp.Body.Close()
	}
	fmt.Printf("已写入 ES 索引 %s，共 %d 条日志\n", index, count)
}
