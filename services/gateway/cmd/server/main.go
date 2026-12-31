package main

import (
	"context"
	"net/http"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/middlewares/server/recovery"
	"github.com/cloudwego/hertz/pkg/app/server"

	"kcloude/kcloude-api/kitex_gen/security/securityservice"
	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-gateway/internal/rpc"
)

// Gateway 对外提供 Hertz HTTP 入口：
//   - 登录 / 令牌校验 / 审计写入通过 Kitex RPC 调用安全服务
//   - 其余 /api/<module>/* 请求校验令牌后转发到对应模块的 Hertz 服务
type Gateway struct {
	Security securityservice.Client
	Services map[string]string
	HTTP     *http.Client
	Metrics  *MetricsTracker
	Limiter  *LoginLimiter
}

func main() {
	if err := config.EnsureProductionSecrets(); err != nil {
		logger.Fatal(err)
	}
	addr := config.Get("GATEWAY_LISTEN", "127.0.0.1:8080")

	secClient, err := rpc.NewSecurityClient(config.SecurityRPCAddr())
	if err != nil {
		logger.Fatalf("创建安全服务 Kitex 客户端失败: %v", err)
	}

	gw := &Gateway{
		Security: secClient,
		HTTP: &http.Client{
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		Metrics: NewMetricsTracker(),
		Limiter: NewLoginLimiterFromConfig(),
		Services: map[string]string{
			"k8s":           config.Get("SVC_CLUSTER", "http://127.0.0.1:9001"),
			"cluster":       config.Get("SVC_CLUSTER", "http://127.0.0.1:9001"),
			"workload":      config.Get("SVC_WORKLOAD", "http://127.0.0.1:9002"),
			"network":       config.Get("SVC_NETWORK", "http://127.0.0.1:9003"),
			"storage":       config.Get("SVC_STORAGE", "http://127.0.0.1:9004"),
			"config":        config.Get("SVC_CONFIG", "http://127.0.0.1:9005"),
			"security":      config.Get("SVC_SECURITY", "http://127.0.0.1:9006"),
			"auth":          config.Get("SVC_SECURITY", "http://127.0.0.1:9006"),
			"observability": config.Get("SVC_OBSERVABILITY", "http://127.0.0.1:9007"),
			"ops":           config.Get("SVC_OPS", "http://127.0.0.1:9008"),
			"delivery":      config.Get("SVC_DELIVERY", "http://127.0.0.1:9009"),
			"fleet":         config.Get("SVC_FLEET", "http://127.0.0.1:9012"),
			"operation":     config.Get("SVC_OPERATION", "http://127.0.0.1:9010"),
			"system":        config.Get("SVC_SYSTEM", "http://127.0.0.1:9011"),
			"provisioning":  config.Get("SVC_PROVISIONING", "http://127.0.0.1:9013"),
		},
	}

	h := server.Default(server.WithHostPorts(addr))
	h.Use(recovery.Recovery())
	h.Use(gw.observeMetrics)
	h.Use(gw.auditMiddleware())
	h.GET("/healthz", func(ctx context.Context, c *app.RequestContext) {
		c.String(http.StatusOK, "gateway ok")
	})
	h.POST("/api/auth/login", gw.login)
	// Public external identity provider entrypoints. These endpoints perform
	// their own state/nonce/credential validation in the security service.
	h.GET("/api/auth/providers", gw.proxy)
	h.GET("/api/auth/providers/catalog", gw.proxy)
	h.GET("/api/auth/oauth/:provider/start", gw.proxy)
	h.GET("/api/auth/oauth/:provider/callback", gw.proxy)
	h.POST("/api/auth/ldap/login", gw.proxy)
	h.GET("/api/system/settings-public", gw.proxy)
	// Public Agent/bootstrap endpoints authenticate with one-time
	// registration tokens or Agent credentials carried by the request.
	h.GET("/v1/import/*file", gw.publicProxy(gw.Services["cluster"]))
	h.Any("/v1/provisioning/*path", gw.publicProxy(gw.Services["provisioning"]))
	h.POST("/v1/agent/register", gw.publicProxy(gw.Services["cluster"]))
	h.GET("/v1/agent/connect", gw.publicProxy(gw.Services["cluster"]))
	h.GET("/v1/cluster-shell", gw.publicProxy(gw.Services["cluster"]))
	h.GET("/v1/k8s-events", gw.publicProxy(gw.Services["cluster"]))
	h.GET("/v1/pod-terminal", gw.publicProxy(gw.Services["workload"]))
	// Grafana 入口由观测服务用一次性票据换取会话 cookie，浏览器导航无法携带访问令牌。
	h.Any("/v1/grafana/*path", gw.publicProxy(gw.Services["observability"]))
	// 集群工具 UI（NeuVector / Longhorn）同样使用一次性票据换会话 cookie。
	h.Any("/v1/tool-proxy/*path", gw.publicProxy(gw.Services["workload"]))
	h.Any("/k8s/clusters/:clusterId/*path", gw.proxyKubeconfig)
	h.POST("/api/auth/providers/:provider/refresh", middleware.Auth(gw.verifyToken), gw.authorize, gw.proxy)
	h.POST("/api/auth/providers/:provider/logout", middleware.Auth(gw.verifyToken), gw.authorize, gw.proxy)
	h.GET("/api/auth/saml/:provider/metadata", gw.proxy)
	h.GET("/api/auth/saml/:provider/start", gw.proxy)
	h.POST("/api/auth/saml/:provider/acs", gw.proxy)
	h.GET("/api/overview", middleware.Auth(gw.verifyToken), gw.authorize, gw.overview)
	h.GET("/api/overview/metrics", middleware.Auth(gw.verifyToken), gw.authorize, gw.metrics)
	h.NoRoute(middleware.Auth(gw.verifyToken), gw.maintenance, gw.authorize, gw.proxy)

	logger.Printf("[gateway] HTTP 网关启动: %s", addr)
	h.Spin()
}
