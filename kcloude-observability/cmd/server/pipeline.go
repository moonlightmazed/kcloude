package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/response"
	"kcloude/kcloude-common/search"
)

var prometheusHTTPClient = &http.Client{Timeout: 5 * time.Second}

func nowString() string {
	return time.Now().Format("2006-01-02 15:04:05")
}

func parseAlertFor(raw string) time.Duration {
	raw = strings.TrimSpace(strings.ToLower(raw))
	if raw == "" || raw == "0" || raw == "-" {
		return 0
	}
	if strings.Contains(raw, "分") {
		var n float64
		_, _ = fmt.Sscanf(raw, "%f", &n)
		return time.Duration(n * float64(time.Minute))
	}
	if strings.Contains(raw, "秒") {
		var n float64
		_, _ = fmt.Sscanf(raw, "%f", &n)
		return time.Duration(n * float64(time.Second))
	}
	if d, err := time.ParseDuration(raw); err == nil {
		return d
	}
	return 0
}

// storeLogEntry 将一条日志写入 MySQL，并在配置 ES 时异步双写。
// name 列必须使用全局唯一的日志 id：observability_logs 在 name 上有唯一约束，
// 若用 Pod 名作为 name，每个 Pod 只能保存一条日志，后续写入全部因唯一键冲突失败。
func storeLogEntry(ctx context.Context, conn *sql.DB, cacheClient *cache.Client, es *search.Client, entry map[string]any) error {
	return storeLogEntryWithExecutor(ctx, conn, cacheClient, es, entry)
}

type logSQLExecutor interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func storeLogEntryWithExecutor(ctx context.Context, executor logSQLExecutor, cacheClient *cache.Client, es *search.Client, input map[string]any) error {
	entry := normalizeLogEntry(input)
	pod := textOr(entry["pod"], "")
	msg := textOr(entry["msg"], "")
	if pod == "" || msg == "" {
		return fmt.Errorf("日志缺少 pod 或 msg 字段")
	}
	entry["pod"] = pod
	entry["msg"] = msg
	entry["time"] = textOr(entry["time"], nowString())
	entry["level"] = strings.ToUpper(textOr(entry["level"], "INFO"))
	if _, ok := entry["cluster"]; !ok {
		entry["cluster"] = ""
	}
	docID := strings.TrimSpace(textOr(entry["id"], ""))
	if docID == "" {
		docID = fmt.Sprintf("log-%d", time.Now().UnixNano())
	}
	entry["id"] = docID
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	if _, err := executor.ExecContext(ctx, "INSERT INTO `observability_logs` (name, data) VALUES (?, ?)", docID, raw); err != nil {
		if crud.IsDuplicateKeyError(err) {
			// 重复投递的日志按幂等处理，不能让消费位点卡在这里。
			return nil
		}
		return err
	}
	if cacheClient != nil {
		cacheClient.Bump(ctx, "kcloudde:crud:observability_logs:ver")
	}
	if es != nil {
		doc := map[string]any{}
		for k, v := range entry {
			doc[k] = v
		}
		doc["id"] = docID
		go func() {
			idxCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := es.IndexDoc(idxCtx, docID, doc); err != nil {
				logger.Printf("[observability] 日志写入 ES 失败: %v", err)
			}
		}()
	}
	return nil
}

func consumeLogMessage(ctx context.Context, conn *sql.DB, cacheClient *cache.Client, es *search.Client, raw []byte) error {
	entry := map[string]any{}
	if err := json.Unmarshal(raw, &entry); err != nil {
		logger.Printf("[observability] 日志消息格式错误: %v", err)
		return nil
	}
	if err := storeLogEntry(ctx, conn, cacheClient, es, entry); err != nil {
		logger.Printf("[observability] 写入日志失败: %v", err)
		return err
	}
	return nil
}

func logIngestHandler(conn *sql.DB, cacheClient *cache.Client, es *search.Client) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		raw, err := c.Body()
		if err != nil || len(raw) == 0 {
			response.Fail(c, http.StatusBadRequest, "请求体不能为空")
			return
		}
		entry := map[string]any{}
		if err := json.Unmarshal(raw, &entry); err != nil || entry == nil {
			response.Fail(c, http.StatusBadRequest, "请求体必须是 JSON 对象")
			return
		}
		if err := storeLogEntry(ctx, conn, cacheClient, es, entry); err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		response.OK(c, map[string]any{"ingested": true, "id": entry["id"]})
	}
}

// promSeries 是 Prometheus 即时查询返回的一条序列。
type promSeries struct {
	Labels map[string]string
	Value  float64
}

func maxSeries(series []promSeries) float64 {
	maxValue := 0.0
	for _, s := range series {
		if s.Value > maxValue {
			maxValue = s.Value
		}
	}
	return maxValue
}
