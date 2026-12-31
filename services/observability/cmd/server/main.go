package main

import (
	"context"
	"database/sql"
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
var obsDB *sql.DB
var obsCache *cache.Client

func textOr(v any, fallback string) string {
	s := strings.TrimSpace(fmt.Sprint(v))
	if s == "" || s == "<nil>" {
		return fallback
	}
	return s
}

var currentLogConsumer *mq.Consumer

func start(h *server.Hertz, _ *crud.Registry, conn *sql.DB) error {
	cacheClient := cache.New(config.Get("REDIS_ADDR", ""), config.Get("REDIS_PASSWORD", ""), 0)
	obsDB = conn
	obsCache = cacheClient

	h.POST("/internal/logs", logIngestHandler(conn, cacheClient, obsES))
	registerObservabilityStackRoutes(h)
	registerMonitoringQueryRoutes(h)
	registerMonitoringResourceRoutes(h)
	registerAlertmanagerRoutes(h)
	registerLoggingResourceRoutes(h)
	registerEventsCenterRoutes(h)
	registerGrafanaRoutes(h)
	// 告警由 Prometheus 规则求值、Alertmanager 负责通知与静默，与 Rancher 一致；
	// 平台只轮询 Alertmanager 同步告警事件历史，不再在本地评估规则。
	startAlertmanagerPolling(context.Background(), conn, cacheClient)

	logTopic := config.Get("KCLOUDE_LOG_TOPIC", "kcloudde.logs")
	logConsumer := mq.NewConsumer(config.GetList("KAFKA_BROKERS"), logTopic, func(raw []byte) error {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return consumeLogMessage(ctx, conn, cacheClient, obsES, raw)
	})
	currentLogConsumer = logConsumer
	logger.Printf("[observability] 日志 Kafka 消费已启动 topic=%s enabled=%v", logTopic, logConsumer != nil)
	return nil
}

// 可观测性模块：告警事件历史、日志。默认端口 9007。
// 配置 ES_URL 后，日志检索优先走 Elasticsearch，失败或无配置时回退 MySQL。
// 告警规则与通知分别由 PrometheusRule、AlertmanagerConfig 实时管理，不落 MySQL。
func main() {
	es := search.New(config.Get("ES_URL", ""), config.Get("ES_INDEX", "kcloudde-logs"))
	obsES = es
	if es != nil {
		ensureCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		if err := es.EnsureLogsIndex(ensureCtx); err != nil {
			logger.Printf("[observability] 初始化 ES 索引失败，将回退 MySQL: %v", err)
		}
		cancel()
	}

	resources := []*crud.Resource{
		{
			Name:      "alert-events",
			Table:     "observability_alert_events",
			NameField: "id",
			Search:    []string{"rule", "target", "cluster", "severity", "status", "value"},
			Filter:    []string{"status", "severity", "cluster"},
			Sort:      []string{"time", "id", "severity"},
			Numeric:   []string{"id"},
			// 告警事件默认按时间倒序，最新告警排在最前。
			DefaultSort:   "time",
			DefaultOrder:  "descend",
			ClusterScoped: true,
			Actions: map[string]crud.ActionFunc{
				"related-logs": alertEventRelatedLogsAction,
				"silence":      alertEventSilenceAction,
				"ack":          alertEventAckAction,
			},
		},
		logsResource(es),
	}
	if err := crud.Serve("observability", "127.0.0.1:9007", resources, start); err != nil {
		logger.Fatal(err)
	}
}
