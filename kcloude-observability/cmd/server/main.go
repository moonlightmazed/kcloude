package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"

	"kcloude/kcloude-common/cache"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/mq"
	"kcloude/kcloude-common/search"
)

var obsES *search.Client
var obsProducer *mq.Producer

func textOr(v any, fallback string) string {
	s := strings.TrimSpace(fmt.Sprint(v))
	if s == "" || s == "<nil>" {
		return fallback
	}
	return s
}

// consumeAlertEvent 消费 Kafka 告警事件并幂等写入 observability_alert_events。
func consumeAlertEvent(ctx context.Context, conn *sql.DB, cacheClient *cache.Client, raw []byte) error {
	payload := map[string]any{}
	if err := json.Unmarshal(raw, &payload); err != nil {
		logger.Printf("[observability] 告警事件格式错误: %v", err)
		return err
	}
	rule := textOr(payload["rule"], "")
	if rule == "" {
		logger.Printf("[observability] 告警事件缺少 rule，已忽略")
		return nil
	}
	eventID := textOr(payload["id"], fmt.Sprintf("evt-kafka-%d", time.Now().UnixNano()))
	item := map[string]any{
		"id":       eventID,
		"rule":     rule,
		"target":   textOr(payload["target"], "-"),
		"cluster":  textOr(payload["cluster"], "全局"),
		"time":     textOr(payload["time"], crud.Now()),
		"severity": textOr(payload["severity"], "警告"),
		"value":    textOr(payload["value"], "-"),
		"status":   textOr(payload["status"], "Firing"),
		"source":   "kafka",
	}
	var existing uint64
	err := conn.QueryRowContext(ctx, "SELECT id FROM `observability_alert_events` WHERE name = ? LIMIT 1", eventID).Scan(&existing)
	if err == nil {
		return nil
	}
	if err != sql.ErrNoRows {
		logger.Printf("[observability] 查询告警事件失败: %v", err)
		return err
	}
	rawItem, err := json.Marshal(item)
	if err != nil {
		return err
	}
	if _, err := conn.ExecContext(ctx, "INSERT INTO `observability_alert_events` (name, data) VALUES (?, ?)", eventID, rawItem); err != nil {
		logger.Printf("[observability] 写入告警事件失败: %v", err)
		return err
	}
	if cacheClient != nil {
		cacheClient.Bump(ctx, "kcloudde:crud:observability_alert_events:ver")
	}
	logger.Printf("[observability] 已消费 Kafka 告警事件 %s（%s）", eventID, rule)
	return nil
}

type kafkaConsumers struct {
	alert *mq.Consumer
	logs  *mq.Consumer
}

var currentAlertConsumer kafkaConsumers

func (c kafkaConsumers) Close() {
	if c.alert != nil {
		c.alert.Close()
	}
	if c.logs != nil {
		c.logs.Close()
	}
}

func start(h *server.Hertz, _ *crud.Registry, conn *sql.DB) error {
	cacheClient := cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0)

	h.POST("/internal/logs", logIngestHandler(conn, cacheClient, obsES))

	alertTopic := config.Get("KCLOUDE_ALERT_TOPIC", "kcloudde.alerts")
	alertConsumer := mq.NewConsumer(config.GetList("KAFKA_BROKERS"), alertTopic, func(raw []byte) error {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return consumeAlertEvent(ctx, conn, cacheClient, raw)
	})
	logger.Printf("[observability] 告警事件 Kafka 消费已启动 topic=%s enabled=%v", alertTopic, alertConsumer != nil)

	logTopic := config.Get("KCLOUDE_LOG_TOPIC", "kcloudde.logs")
	logConsumer := mq.NewConsumer(config.GetList("KAFKA_BROKERS"), logTopic, func(raw []byte) error {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return consumeLogMessage(ctx, conn, cacheClient, obsES, raw)
	})
	currentAlertConsumer = kafkaConsumers{alert: alertConsumer, logs: logConsumer}
	logger.Printf("[observability] 日志 Kafka 消费已启动 topic=%s enabled=%v", logTopic, logConsumer != nil)

	if strings.TrimSpace(config.Get("PROMETHEUS_URL", "")) != "" {
		interval := 30 * time.Second
		if raw := config.Get("ALERT_EVAL_INTERVAL", ""); raw != "" {
			if d, err := time.ParseDuration(raw); err == nil && d >= time.Second {
				interval = d
			}
		}
		go alertEvaluationLoop(context.Background(), conn, cacheClient, obsProducer, interval)
		logger.Printf("[observability] 告警规则自动评估已启动，间隔 %s", interval)
	} else {
		logger.Printf("[observability] 未配置 PROMETHEUS_URL，告警规则自动评估未启用")
	}
	return nil
}

// 可观测性模块：告警规则、告警事件、日志。默认端口 9007。
// 配置 ES_URL 后，日志检索优先走 Elasticsearch，失败或无配置时回退 MySQL。
func main() {
	es := search.New(config.Get("ES_URL", ""), config.Get("ES_INDEX", "kcloudde-logs"))
	obsES = es
	obsProducer = mq.New(config.GetList("KAFKA_BROKERS"), config.Get("KCLOUDE_ALERT_TOPIC", "kcloudde.alerts"))
	if es != nil {
		ensureCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if err := es.EnsureLogsIndex(ensureCtx); err != nil {
			logger.Printf("[observability] 初始化 ES 索引失败，将回退 MySQL: %v", err)
		}
		cancel()
	}

	resources := []*crud.Resource{
		{
			Name:          "alert-rules",
			Table:         "observability_alert_rules",
			NameField:     "name",
			Search:        []string{"name", "cluster", "expr", "severity", "channel", "status"},
			Filter:        []string{"cluster", "severity", "status"},
			Sort:          []string{"name", "lastTriggered", "severity"},
			ClusterScoped: true,
			Actions: map[string]crud.ActionFunc{
				"test":    alertRuleTestAction,
				"silence": alertRuleSilenceAction,
			},
		},
		{
			Name:          "alert-events",
			Table:         "observability_alert_events",
			NameField:     "id",
			Search:        []string{"rule", "target", "cluster", "severity", "status", "value"},
			Filter:        []string{"status", "severity", "cluster"},
			Sort:          []string{"time", "id", "severity"},
			Numeric:       []string{"id"},
			ClusterScoped: true,
			Actions: map[string]crud.ActionFunc{
				"related-logs": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
					logCluster := textOr(a.Current["cluster"], "")
					query := "SELECT data FROM `observability_logs` ORDER BY id DESC LIMIT 1000"
					args := []any{}
					if logCluster != "" && logCluster != "全局" {
						query = "SELECT data FROM `observability_logs` WHERE JSON_UNQUOTE(JSON_EXTRACT(data, '$.cluster')) = ? ORDER BY id DESC LIMIT 1000"
						args = append(args, logCluster)
					}
					rows, err := a.DB.QueryContext(ctx, query, args...)
					if err != nil {
						return nil, fmt.Errorf("查询日志失败: %w", err)
					}
					defer rows.Close()
					rule := fmt.Sprint(a.Current["rule"])
					target := fmt.Sprint(a.Current["target"])
					token := target
					if i := strings.LastIndex(token, "/"); i >= 0 {
						token = token[i+1:]
					}
					token = strings.ToLower(strings.TrimSpace(token))
					direct := make([]string, 0)
					fallback := make([]string, 0)
					eventTime := textOr(a.Current["time"], "")
					windowStart := ""
					if t, parseErr := time.Parse("2006-01-02 15:04:05", eventTime); parseErr == nil {
						windowStart = t.Add(-10 * time.Minute).Format("2006-01-02 15:04:05")
					}
					for rows.Next() {
						var raw []byte
						if err := rows.Scan(&raw); err != nil {
							continue
						}
						var log map[string]any
						if err := json.Unmarshal(raw, &log); err != nil {
							continue
						}
						parts := make([]string, 0, 4)
						for _, key := range []string{"time", "level", "pod", "msg"} {
							if v := fmt.Sprint(log[key]); v != "<nil>" && v != "" {
								parts = append(parts, v)
							}
						}
						line := strings.Join(parts, " ")
						haystack := strings.ToLower(line)
						logTime := textOr(log["time"], "")
						if windowStart != "" && logTime != "" && logTime < windowStart {
							continue
						}
						level := strings.ToUpper(fmt.Sprint(log["level"]))
						if token != "" && strings.Contains(haystack, token) {
							direct = append(direct, line)
						} else if level == "ERROR" || level == "WARN" {
							fallback = append(fallback, line)
						}
					}
					if err := rows.Err(); err != nil {
						return nil, fmt.Errorf("读取日志失败: %w", err)
					}
					lines := direct
					if len(lines) == 0 {
						lines = fallback
					}
					if len(lines) > 50 {
						lines = lines[:50]
					}
					if len(lines) == 0 {
						lines = []string{"未找到与该告警关联的日志记录"}
					}
					return map[string]any{
						"name":   rule,
						"rule":   rule,
						"target": target,
						"lines":  lines,
					}, nil
				},
				"silence": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
					a.Current["status"] = "Resolved"
					a.Current["silencedUntil"] = time.Now().Add(time.Hour).Format("2006-01-02 15:04:05")
					return a.Save(ctx)
				},
				"ack": func(ctx context.Context, a *crud.ActionContext) (map[string]any, error) {
					a.Current["acked"] = true
					a.Current["ackAt"] = crud.Now()
					return a.Save(ctx)
				},
			},
		},
		{
			Name:          "logs",
			Table:         "observability_logs",
			NameField:     "pod",
			Search:        []string{"pod", "level", "msg", "time", "cluster"},
			Filter:        []string{"level", "pod", "cluster"},
			Sort:          []string{"time", "level", "pod", "cluster"},
			ClusterScoped: true,
			ExternalList: func(ctx context.Context, q crud.ListQuery) (crud.ListResult, bool, error) {
				if es == nil {
					return crud.ListResult{}, false, nil
				}
				rows, total, err := es.SearchLogs(ctx, q.Keyword, q.Filters, (q.Page-1)*q.PageSize, q.PageSize, q.SortField, q.SortOrder)
				if err != nil {
					return crud.ListResult{}, false, err
				}
				return crud.ListResult{Rows: rows, Total: total}, true, nil
			},
		},
	}

	if err := crud.Serve("observability", "127.0.0.1:9007", resources, start); err != nil {
		logger.Fatal(err)
	}
}
