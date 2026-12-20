package middleware

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/response"
)

const (
	HeaderAuthUser      = "X-Auth-User"
	HeaderAuthRoles     = "X-Auth-Roles"
	HeaderAuthClusters  = "X-Auth-Clusters"
	HeaderAuthExpires   = "X-Auth-Expires"
	HeaderAuthSignature = "X-Auth-Signature"
)

// SignIdentity 为网关转发的用户身份生成短期 HMAC 签名，避免业务服务仅凭明文头信任用户身份。
func SignIdentity(secret, username, roles, clusters string, expires time.Time) string {
	payload := strings.Join([]string{
		strings.TrimSpace(username),
		strings.TrimSpace(roles),
		strings.TrimSpace(clusters),
		strconv.FormatInt(expires.Unix(), 10),
	}, "\n")
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// IdentityFromHeaders 校验并返回网关转发的身份；没有身份头时 ok=false 表示内部调用。
func IdentityFromHeaders(secret, username, roles, clusters, expiresRaw, signature string, now time.Time) (bool, bool) {
	if strings.TrimSpace(username) == "" && strings.TrimSpace(signature) == "" {
		return false, true
	}
	if strings.TrimSpace(username) == "" || strings.TrimSpace(signature) == "" || strings.TrimSpace(expiresRaw) == "" {
		return false, false
	}
	expiresUnix, err := strconv.ParseInt(strings.TrimSpace(expiresRaw), 10, 64)
	if err != nil || now.Unix() > expiresUnix {
		return false, false
	}
	expected := SignIdentity(secret, username, roles, clusters, time.Unix(expiresUnix, 0))
	if subtleCompare(expected, strings.TrimSpace(signature)) != 1 {
		return false, false
	}
	return true, true
}

func subtleCompare(a, b string) int {
	if len(a) != len(b) {
		return 0
	}
	var result byte
	for i := 0; i < len(a); i++ {
		result |= a[i] ^ b[i]
	}
	if result == 0 {
		return 1
	}
	return 0
}

const HeaderGatewayAuth = "X-Gateway-Auth"

func GatewayAuthValue(secret string) string {
	sum := sha256.Sum256([]byte("kcloudde-gateway-auth:" + secret))
	return hex.EncodeToString(sum[:])
}

// ApplyInternalHeaders 为服务间调用补上内部令牌与网关门标记。
func ApplyInternalHeaders(h http.Header, internalToken, jwtSecret string) {
	h.Set("X-Internal-Token", internalToken)
	h.Set(HeaderGatewayAuth, GatewayAuthValue(jwtSecret))
}

// IdentityGuard 拒绝伪造、过期或缺少签名的网关身份头。
// requireGatewayAuth=true 用于浏览器业务服务；内部服务间调用应显式关闭。
func IdentityGuard(secret string, gatewayAuth func(*app.RequestContext) string) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		hasIdentity := strings.TrimSpace(string(c.GetHeader(HeaderAuthUser))) != "" ||
			strings.TrimSpace(string(c.GetHeader(HeaderAuthSignature))) != ""
		// 带用户身份的浏览器请求必须同时带网关认证标记；内部调用无用户头，仅校验 X-Internal-Token。
		if hasIdentity && gatewayAuth != nil && subtleCompare(gatewayAuth(c), GatewayAuthValue(secret)) != 1 {
			response.Fail(c, http.StatusUnauthorized, "缺少网关认证标记")
			c.Abort()
			return
		}
		ok, valid := IdentityFromHeaders(
			secret,
			string(c.GetHeader(HeaderAuthUser)),
			string(c.GetHeader(HeaderAuthRoles)),
			string(c.GetHeader(HeaderAuthClusters)),
			string(c.GetHeader(HeaderAuthExpires)),
			string(c.GetHeader(HeaderAuthSignature)),
			time.Now(),
		)
		if valid {
			c.Next(ctx)
			return
		}
		_ = ok
		response.Fail(c, http.StatusUnauthorized, "网关用户身份签名无效或已过期")
		c.Abort()
	}
}

// SetGatewayIdentity 写入网关转发的签名身份。
func SetGatewayIdentity(h http.Header, secret, username, roles, clusters string) {
	expires := time.Now().Add(30 * time.Second)
	h.Set(HeaderAuthUser, username)
	h.Set(HeaderAuthRoles, roles)
	h.Set(HeaderAuthClusters, clusters)
	h.Set(HeaderAuthExpires, strconv.FormatInt(expires.Unix(), 10))
	h.Set(HeaderAuthSignature, SignIdentity(secret, username, roles, clusters, expires))
}

// ParsedClusterScope 解析用户的可访问集群白名单；restricted=false 表示全部集群。
func ParsedClusterScope(raw string) (allowed map[string]bool, restricted bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "全部" || raw == "*" || strings.EqualFold(raw, "all") {
		return nil, false
	}
	allowed = map[string]bool{}
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；'
	}) {
		if c := strings.TrimSpace(part); c != "" {
			allowed[c] = true
		}
	}
	if len(allowed) == 0 {
		return nil, false
	}
	return allowed, true
}

// ClusterScopeFromRequest 返回当前请求的集群白名单与是否受限。
func ClusterScopeFromRequest(c *app.RequestContext) (map[string]bool, bool) {
	return ParsedClusterScope(string(c.GetHeader(HeaderAuthClusters)))
}
