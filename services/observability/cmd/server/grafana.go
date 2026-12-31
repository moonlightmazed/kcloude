package main

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/adaptor"
	"github.com/cloudwego/hertz/pkg/protocol"

	authorizationv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-common/config"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

// Grafana 入口：浏览器无法携带 Kcloude 的 Authorization 头，因此沿用 /v1/pod-terminal 的
// 「票据换会话」模式——页面先申请一次性票据，公开入口用票据换取会话 cookie，
// 之后的请求都带 cookie，由观测服务以调用者身份经 Kubernetes 服务代理转发到 Grafana。
const (
	grafanaPublicPrefix = "/v1/grafana"
	grafanaCookieName   = "kcloude_grafana"
	grafanaTicketTTL    = time.Minute
	grafanaSessionTTL   = 12 * time.Hour
	grafanaServiceProxy = "/api/v1/namespaces/" + monitoringNamespace + "/services/http:rancher-monitoring-grafana:80/proxy"
)

type grafanaTicket struct {
	cluster   string
	session   grafanaSession
	expiresAt time.Time
}

// grafanaSession 是 cookie 中保存的身份信息；管理员与平台其他下游访问一样使用服务身份，不做 impersonation。
type grafanaSession struct {
	Actor       string   `json:"actor"`
	Groups      []string `json:"groups,omitempty"`
	Cluster     string   `json:"cluster"`
	ExpiresAt   int64    `json:"expiresAt"`
	Impersonate bool     `json:"impersonate"`
}

var (
	grafanaTicketsMu sync.Mutex
	grafanaTickets   = map[string]grafanaTicket{}
)

func registerGrafanaRoutes(h *server.Hertz) {
	h.POST("/api/observability/grafana/ticket", grafanaTicketHandler)
	h.Any("/v1/grafana/:cluster", grafanaEntryHandler)
	h.Any("/v1/grafana/:cluster/*path", grafanaProxyHandler)
}

// grafanaPathSegment 校验集群名能否安全地出现在入口路径中。
func grafanaPathSegment(cluster string) string {
	cluster = strings.TrimSpace(cluster)
	if cluster == "" || len(cluster) > 63 || cluster == "." || cluster == ".." {
		return ""
	}
	for _, r := range cluster {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return ""
		}
	}
	return cluster
}

func grafanaTicketHandler(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Query("cluster")))
	if cluster == "" {
		response.Fail(c, http.StatusBadRequest, "缺少 cluster 参数")
		return
	}
	if grafanaPathSegment(cluster) == "" {
		response.Fail(c, http.StatusBadRequest, "集群名称包含无法用于入口路径的字符，无法提供 Grafana 入口")
		return
	}
	requestCtx := observabilityRequestContext(ctx, c)
	clients, err := kubeclient.ClientsForClusterFromContext(requestCtx, cluster)
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	status, err := queryComponentStatus(requestCtx, clients, "monitoring")
	if err != nil {
		failObservabilityRequest(c, fmt.Errorf("读取 Monitoring 组件状态失败: %w", err))
		return
	}
	if installed, _ := status["installed"].(bool); !installed {
		response.Fail(c, http.StatusPreconditionFailed, "Monitoring 组件未安装，无法打开 Grafana")
		return
	}
	identity := middleware.IdentityFromContext(requestCtx)
	if identity == nil || strings.TrimSpace(identity.Actor) == "" {
		response.Fail(c, http.StatusUnauthorized, "无法识别当前用户")
		return
	}
	if !middleware.HasAdminRole(identity.Roles) && !canProxyGrafana(requestCtx, clients) {
		// 与 Rancher 一致：Grafana 入口是集群级服务的代理，集群成员及以上权限才可访问，
		// Project 角色没有该权限；在签发票据前就给出明确原因，而不是打开后再被拒绝。
		response.Fail(c, http.StatusForbidden, "当前账号无权访问 Grafana（需要集群成员或更高权限）")
		return
	}
	ticket, err := newGrafanaTicket()
	if err != nil {
		failObservabilityRequest(c, err)
		return
	}
	issueGrafanaTicket(ticket, grafanaTicket{
		cluster: cluster,
		session: grafanaSession{
			Actor:       identity.Actor,
			Groups:      append([]string{}, identity.Groups...),
			Cluster:     cluster,
			ExpiresAt:   time.Now().Add(grafanaSessionTTL).Unix(),
			Impersonate: !middleware.HasAdminRole(identity.Roles),
		},
		expiresAt: time.Now().Add(grafanaTicketTTL),
	})
	response.OK(c, map[string]any{
		"path":      grafanaPublicPrefix + "/" + cluster + "/",
		"ticket":    ticket,
		"expiresIn": int(grafanaTicketTTL.Seconds()),
	})
}

// canProxyGrafana 以调用者身份询问集群：是否有权代理 Grafana 服务。
// 自查失败时按放行处理，后续代理请求仍会被 Kubernetes RBAC 拒绝。
func canProxyGrafana(ctx context.Context, clients *kubeclient.Clients) bool {
	if clients == nil || clients.Kube == nil {
		return true
	}
	review, err := clients.Kube.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authorizationv1.SelfSubjectAccessReview{
		Spec: authorizationv1.SelfSubjectAccessReviewSpec{
			ResourceAttributes: &authorizationv1.ResourceAttributes{
				Namespace:   monitoringNamespace,
				Verb:        "get",
				Resource:    "services",
				Subresource: "proxy",
				Name:        "http:" + monitoringGrafanaService + ":80",
			},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		logger.Printf("[observability] 检查 Grafana 访问权限失败，交由代理阶段判定: %v", err)
		return true
	}
	return review.Status.Allowed
}

func newGrafanaTicket() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("生成 Grafana 入口票据失败: %w", err)
	}
	return hex.EncodeToString(raw), nil
}

func issueGrafanaTicket(id string, ticket grafanaTicket) {
	now := time.Now()
	grafanaTicketsMu.Lock()
	defer grafanaTicketsMu.Unlock()
	for key, item := range grafanaTickets {
		if item.expiresAt.Before(now) {
			delete(grafanaTickets, key)
		}
	}
	grafanaTickets[id] = ticket
}

// consumeGrafanaTicket 取出一次性票据；票据只能使用一次，且必须属于同一集群。
func consumeGrafanaTicket(cluster, id string) (grafanaSession, bool) {
	grafanaTicketsMu.Lock()
	defer grafanaTicketsMu.Unlock()
	ticket, ok := grafanaTickets[id]
	if !ok {
		return grafanaSession{}, false
	}
	delete(grafanaTickets, id)
	if ticket.cluster != cluster || ticket.expiresAt.Before(time.Now()) {
		return grafanaSession{}, false
	}
	return ticket.session, true
}

func grafanaEntryHandler(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Param("cluster")))
	if grafanaPathSegment(cluster) == "" {
		response.Fail(c, http.StatusNotFound, "集群无效")
		return
	}
	target := grafanaPublicPrefix + "/" + cluster + "/"
	if query := strings.TrimSpace(string(c.Request.URI().QueryString())); query != "" {
		target += "?" + query
	}
	c.Redirect(http.StatusFound, []byte(target))
}

func grafanaProxyHandler(ctx context.Context, c *app.RequestContext) {
	cluster := strings.TrimSpace(string(c.Param("cluster")))
	if grafanaPathSegment(cluster) == "" {
		response.Fail(c, http.StatusNotFound, "集群无效")
		return
	}
	if ticket := strings.TrimSpace(string(c.Query("ticket"))); ticket != "" {
		session, ok := consumeGrafanaTicket(cluster, ticket)
		if !ok {
			response.Fail(c, http.StatusForbidden, "Grafana 入口票据无效或已过期，请回到 Kcloude 页面重新打开")
			return
		}
		value, err := signGrafanaSession(session)
		if err != nil {
			failObservabilityRequest(c, err)
			return
		}
		secure := strings.EqualFold(strings.TrimSpace(string(c.GetHeader("X-Forwarded-Proto"))), "https")
		c.SetCookie(grafanaCookieName, value, int(grafanaSessionTTL.Seconds()), grafanaPublicPrefix+"/"+cluster+"/", "", protocol.CookieSameSiteLaxMode, secure, true)
		c.Redirect(http.StatusFound, []byte(grafanaPublicPrefix+"/"+cluster+"/"))
		return
	}
	cookie := strings.TrimSpace(string(c.Cookie(grafanaCookieName)))
	if cookie == "" {
		response.Fail(c, http.StatusUnauthorized, "Grafana 会话不存在或已过期，请回到 Kcloude 页面重新打开")
		return
	}
	session, err := verifyGrafanaSession(cookie, cluster)
	if err != nil {
		response.Fail(c, http.StatusUnauthorized, "Grafana 会话无效或已过期，请回到 Kcloude 页面重新打开")
		return
	}

	target, err := url.Parse(strings.TrimRight(config.Get("SVC_CLUSTER", "http://127.0.0.1:9001"), "/"))
	if err != nil || target.Host == "" {
		response.Fail(c, http.StatusServiceUnavailable, "集群服务地址无效")
		return
	}
	prefix := grafanaPublicPrefix + "/" + cluster
	downstream := strings.TrimPrefix(string(c.Request.URI().Path()), prefix)
	if downstream == "" || !strings.HasPrefix(downstream, "/") {
		downstream = "/"
	}
	forwardCookies := make([]string, 0, 4)
	for _, line := range strings.Split(string(c.GetHeader("Cookie")), ";") {
		line = strings.TrimSpace(line)
		if name, _, ok := strings.Cut(line, "="); ok && name != "" && name != grafanaCookieName {
			forwardCookies = append(forwardCookies, line)
		}
	}
	query, _ := url.ParseQuery(string(c.Request.URI().QueryString()))
	query.Del("ticket")
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.FlushInterval = -1
	proxy.Director = nil
	proxy.Rewrite = func(pr *httputil.ProxyRequest) {
		pr.Out.URL.Scheme = target.Scheme
		pr.Out.URL.Host = target.Host
		pr.Out.URL.Path = "/internal/k8s-proxy/" + url.PathEscape(cluster) + grafanaServiceProxy + downstream
		pr.Out.URL.RawPath = ""
		pr.Out.URL.RawQuery = query.Encode()
		pr.Out.Host = target.Host
		pr.Out.Header.Del("X-Internal-Token")
		pr.Out.Header.Del("X-Gateway-Auth")
		pr.Out.Header.Del("Authorization")
		// 只把 Grafana 自己的 cookie 转发回去，Kcloude 的会话 cookie 不离开平台。
		pr.Out.Header.Del("Cookie")
		for _, line := range forwardCookies {
			pr.Out.Header.Add("Cookie", line)
		}
		pr.Out.Header.Del("X-Forwarded-Prefix")
		pr.Out.Header.Set("X-Forwarded-Prefix", prefix)
		if session.Impersonate {
			pr.Out.Header.Set("Impersonate-User", session.Actor)
			pr.Out.Header.Set("Impersonate-Group", "system:authenticated")
			for _, group := range session.Groups {
				if group = strings.TrimSpace(group); group != "" {
					pr.Out.Header.Add("Impersonate-Group", group)
				}
			}
		}
		middleware.ApplyInternalHeaders(pr.Out.Header, config.InternalToken(), config.JWTSecret())
	}
	proxy.ErrorHandler = func(w http.ResponseWriter, _ *http.Request, proxyErr error) {
		logger.Printf("[observability] Grafana 代理失败 cluster=%s: %v", cluster, proxyErr)
		http.Error(w, "Grafana 暂不可访问: "+proxyErr.Error(), http.StatusBadGateway)
	}
	adaptor.HertzHandler(proxy)(ctx, c)
}

func signGrafanaSession(session grafanaSession) (string, error) {
	payload, err := json.Marshal(session)
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	return encoded + "." + grafanaSignature(encoded), nil
}

func grafanaSignature(encoded string) string {
	mac := hmac.New(sha256.New, []byte(config.JWTSecret()))
	mac.Write([]byte(grafanaCookieName + "." + encoded))
	return hex.EncodeToString(mac.Sum(nil))
}

func verifyGrafanaSession(cookie, cluster string) (grafanaSession, error) {
	encoded, signature, ok := strings.Cut(strings.TrimSpace(cookie), ".")
	if !ok {
		return grafanaSession{}, fmt.Errorf("Grafana 会话格式无效")
	}
	expected := grafanaSignature(encoded)
	if !hmac.Equal([]byte(signature), []byte(expected)) {
		return grafanaSession{}, fmt.Errorf("Grafana 会话签名无效")
	}
	payload, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return grafanaSession{}, fmt.Errorf("Grafana 会话内容无效")
	}
	session := grafanaSession{}
	if err := json.Unmarshal(payload, &session); err != nil {
		return grafanaSession{}, fmt.Errorf("Grafana 会话内容无效")
	}
	if session.Cluster != cluster || strings.TrimSpace(session.Actor) == "" {
		return grafanaSession{}, fmt.Errorf("Grafana 会话与集群不匹配")
	}
	if session.ExpiresAt <= time.Now().Unix() {
		return grafanaSession{}, fmt.Errorf("Grafana 会话已过期")
	}
	return session, nil
}
