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
	HeaderAuthUser       = "X-Auth-User"
	HeaderAuthRoles      = "X-Auth-Roles"
	HeaderAuthClusters   = "X-Auth-Clusters"
	HeaderAuthGroups     = "X-Auth-Groups"
	HeaderAuthNamespaces = "X-Auth-Namespaces"
	HeaderAuthExpires    = "X-Auth-Expires"
	HeaderAuthSignature  = "X-Auth-Signature"
)

// SignIdentity 为网关转发的用户身份生成短期 HMAC 签名，避免业务服务仅凭明文头信任用户身份。
func SignIdentity(secret, username, roles, clusters string, expires time.Time) string {
	return SignIdentityWithGroups(secret, username, roles, clusters, "", "", expires)
}

// SignIdentityWithGroups signs the platform identity including external group
// principals used by Kubernetes impersonation.
func SignIdentityWithGroups(secret, username, roles, clusters, namespaces, groups string, expires time.Time) string {
	payload := strings.Join([]string{
		strings.TrimSpace(username),
		strings.TrimSpace(roles),
		strings.TrimSpace(clusters),
		strings.TrimSpace(namespaces),
		strings.TrimSpace(groups),
		strconv.FormatInt(expires.Unix(), 10),
	}, "\n")
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// SignIdentityWithNamespaces 在集群范围之外增加可访问命名空间列表，用于 Project 级权限过滤。
// namespaces 为空表示不限制命名空间；"-" 表示受限且没有任何可访问命名空间。
func SignIdentityWithNamespaces(secret, username, roles, clusters, namespaces string, expires time.Time) string {
	return signIdentity(secret, username, roles, clusters, namespaces, expires, true)
}

func signIdentity(secret, username, roles, clusters, namespaces string, expires time.Time, includeNamespaces bool) string {
	if includeNamespaces {
		return SignIdentityWithGroups(secret, username, roles, clusters, namespaces, "", expires)
	}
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
	return identityFromHeaders(secret, username, roles, clusters, "", expiresRaw, signature, now)
}

func IdentityFromHeadersWithGroups(secret, username, roles, clusters, namespaces, groups, expiresRaw, signature string, now time.Time) (bool, bool) {
	return identityFromHeaders(secret, username, roles, clusters, namespaces, expiresRaw, signature, now, groups)
}

// IdentityFromHeadersWithNamespaces 校验带命名空间范围的网关身份签名。
func IdentityFromHeadersWithNamespaces(secret, username, roles, clusters, namespaces, expiresRaw, signature string, now time.Time) (bool, bool) {
	return identityFromHeaders(secret, username, roles, clusters, namespaces, expiresRaw, signature, now)
}

func identityFromHeaders(secret, username, roles, clusters, namespaces, expiresRaw, signature string, now time.Time, groups ...string) (bool, bool) {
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
	groupText := ""
	if len(groups) > 0 {
		groupText = groups[0]
	}
	var expected string
	if strings.TrimSpace(groupText) != "" || strings.TrimSpace(namespaces) != "" {
		expected = SignIdentityWithGroups(secret, username, roles, clusters, namespaces, groupText, time.Unix(expiresUnix, 0))
	} else {
		expected = SignIdentity(secret, username, roles, clusters, time.Unix(expiresUnix, 0))
	}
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
		namespaces := string(c.GetHeader(HeaderAuthNamespaces))
		groups := string(c.GetHeader(HeaderAuthGroups))
		ok, valid := IdentityFromHeadersWithGroups(
			secret,
			string(c.GetHeader(HeaderAuthUser)),
			string(c.GetHeader(HeaderAuthRoles)),
			string(c.GetHeader(HeaderAuthClusters)),
			namespaces,
			groups,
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
	SetGatewayIdentityWithNamespaces(h, secret, username, roles, clusters, "")
}

// SetGatewayIdentityWithNamespaces 写入集群与命名空间范围均已签名的网关身份。
func SetGatewayIdentityWithGroups(h http.Header, secret, username, roles, clusters, namespaces, groups string) {
	SetGatewayIdentityScope(h, secret, username, roles, clusters, namespaces, groups)
}

func SetGatewayIdentityWithNamespaces(h http.Header, secret, username, roles, clusters, namespaces string) {
	SetGatewayIdentityScope(h, secret, username, roles, clusters, namespaces, "")
}

func SetGatewayIdentityScope(h http.Header, secret, username, roles, clusters, namespaces, groups string) {
	expires := time.Now().Add(30 * time.Second)
	h.Set(HeaderAuthUser, username)
	h.Set(HeaderAuthRoles, roles)
	h.Set(HeaderAuthClusters, clusters)
	if strings.TrimSpace(namespaces) != "" {
		h.Set(HeaderAuthNamespaces, namespaces)
	}
	if strings.TrimSpace(groups) != "" {
		h.Set(HeaderAuthGroups, groups)
	}
	h.Set(HeaderAuthExpires, strconv.FormatInt(expires.Unix(), 10))
	if strings.TrimSpace(namespaces) != "" || strings.TrimSpace(groups) != "" {
		h.Set(HeaderAuthSignature, SignIdentityWithGroups(secret, username, roles, clusters, namespaces, groups, expires))
	} else {
		h.Set(HeaderAuthSignature, SignIdentity(secret, username, roles, clusters, expires))
	}
}

// ParsedClusterScope 解析用户的可访问集群白名单；restricted=false 表示全部集群。
func ParsedClusterScope(raw string) (allowed map[string]bool, restricted bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "全部" || raw == "*" || strings.EqualFold(raw, "all") {
		return nil, false
	}
	if raw == "-" {
		return map[string]bool{}, true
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

// ParsedNamespaceScope 解析 Project 级可访问命名空间。
// 空、*、all、全部表示不限制；"-" 表示受限但没有任何命名空间。
func ParsedNamespaceScope(raw string) (allowed map[string]bool, restricted bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "*" || strings.EqualFold(raw, "all") || raw == "全部" {
		return nil, false
	}
	if raw == "-" {
		return map[string]bool{}, true
	}
	allowed = map[string]bool{}
	for _, part := range SplitList(raw) {
		allowed[part] = true
	}
	return allowed, true
}

// NamespaceScopeFromRequest 返回当前请求的可访问命名空间范围。
func NamespaceScopeFromRequest(c *app.RequestContext) (map[string]bool, bool) {
	return ParsedNamespaceScope(string(c.GetHeader(HeaderAuthNamespaces)))
}

// NamespacesFromRequest 返回以逗号分隔的可访问命名空间原始列表。
func NamespacesFromRequest(c *app.RequestContext) string {
	return string(c.GetHeader(HeaderAuthNamespaces))
}

// RolesFromRequest 返回网关签名的角色列表；内部调用没有身份头，返回 nil。
func RolesFromRequest(c *app.RequestContext) []string {
	return SplitList(string(c.GetHeader(HeaderAuthRoles)))
}

// IsAdminRequest 判断请求身份是否为管理员（platform-admin/admin）。
func IsAdminRequest(c *app.RequestContext) bool {
	return HasAdminRole(RolesFromRequest(c))
}

// SplitList 拆分逗号分隔的角色/集群列表。
func SplitList(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；'
	})
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if v := strings.TrimSpace(part); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// HasAdminRole 判断角色列表中是否包含管理员角色。
func HasAdminRole(roles []string) bool {
	for _, role := range roles {
		switch strings.ToLower(strings.TrimSpace(role)) {
		case "platform-admin", "admin":
			return true
		}
	}
	return false
}

type identityCtxKey struct{}

// WithIdentity 把网关转发的操作人与角色写入 context，供 BeforeCreate 等钩子记录操作者、判断权限。
func WithIdentity(ctx context.Context, actor string, roles []string) context.Context {
	return WithIdentityGroups(ctx, actor, roles, nil)
}

func WithIdentityGroups(ctx context.Context, actor string, roles, groups []string) context.Context {
	return context.WithValue(ctx, identityCtxKey{}, &RequestIdentity{Actor: strings.TrimSpace(actor), Roles: roles, Groups: groups})
}

// RequestIdentity 是当前请求的操作者与角色。
type RequestIdentity struct {
	Actor  string
	Roles  []string
	Groups []string
}

// IdentityFromContext 返回写入 context 的请求身份；后台任务没有身份时返回 nil。
func IdentityFromContext(ctx context.Context) *RequestIdentity {
	if ctx == nil {
		return nil
	}
	v, _ := ctx.Value(identityCtxKey{}).(*RequestIdentity)
	return v
}

// ActorFromContext 返回当前请求的操作人用户名，没有身份时返回空串。
func ActorFromContext(ctx context.Context) string {
	if id := IdentityFromContext(ctx); id != nil {
		return id.Actor
	}
	return ""
}

// IsAdminContext 判断当前请求身份是否为管理员；没有身份的后台任务视为系统发起，允许执行。
func IsAdminContext(ctx context.Context) bool {
	id := IdentityFromContext(ctx)
	if id == nil {
		return true
	}
	return HasAdminRole(id.Roles)
}

// GroupsFromRequest returns signed external group principals; internal calls return nil.
func GroupsFromRequest(c *app.RequestContext) []string {
	return SplitList(string(c.GetHeader(HeaderAuthGroups)))
}

// SetGatewayIdentityForUser writes a scoped identity containing namespace and group data.
func SetGatewayIdentityForUser(h http.Header, secret string, username string, roles, clusters, namespaces, groups []string) {
	SetGatewayIdentityScope(h, secret, username, strings.Join(roles, ","), strings.Join(clusters, ","), strings.Join(namespaces, ","), strings.Join(groups, ","))
}
