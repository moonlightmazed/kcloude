package middleware

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestIdentitySignatureCompatibility(t *testing.T) {
	expires := time.Now().Add(time.Minute)
	sig := SignIdentity("secret", "alice", "viewer", "prod", expires)
	ok, valid := IdentityFromHeaders("secret", "alice", "viewer", "prod", expires.Format(time.RFC3339), sig, time.Now())
	_ = ok
	// 签名使用 Unix 秒，而不是 RFC3339；使用正确格式验证。
	expiresUnix := expires.Unix()
	sig = SignIdentity("secret", "alice", "viewer", "prod", time.Unix(expiresUnix, 0))
	ok, valid = IdentityFromHeaders("secret", "alice", "viewer", "prod", intString(expiresUnix), sig, time.Now())
	if !ok || !valid {
		t.Fatal("无命名空间范围的身份签名应通过校验")
	}
}

func intString(v int64) string {
	if v == 0 {
		return "0"
	}
	out := make([]byte, 0, 20)
	for v > 0 {
		out = append([]byte{byte('0' + v%10)}, out...)
		v /= 10
	}
	return string(out)
}

func TestIdentitySignatureWithNamespaces(t *testing.T) {
	expires := time.Unix(time.Now().Add(time.Minute).Unix(), 0)
	sig := SignIdentityWithNamespaces("secret", "alice", "project-member", "prod", "team-a-dev,team-a-prod", expires)
	ok, valid := IdentityFromHeadersWithNamespaces("secret", "alice", "project-member", "prod", "team-a-dev,team-a-prod", intString(expires.Unix()), sig, time.Now())
	if !ok || !valid {
		t.Fatal("带命名空间范围的身份签名应通过校验")
	}
	if _, valid := IdentityFromHeadersWithNamespaces("secret", "alice", "project-member", "prod", "team-a-dev", intString(expires.Unix()), sig, time.Now()); valid {
		t.Fatal("篡改命名空间范围后签名不应通过")
	}
	if _, valid := IdentityFromHeaders("secret", "alice", "project-member", "prod", intString(expires.Unix()), sig, time.Now()); valid {
		t.Fatal("带命名空间范围的签名不能降级当作旧签名通过")
	}
}

func TestSetGatewayIdentityWithNamespaces(t *testing.T) {
	h := http.Header{}
	SetGatewayIdentityWithNamespaces(h, "secret", "bob", "project-member", "prod", "team-a-dev")
	if h.Get(HeaderAuthNamespaces) != "team-a-dev" {
		t.Fatalf("namespaces header = %q", h.Get(HeaderAuthNamespaces))
	}
	ok, valid := IdentityFromHeadersWithNamespaces(
		"secret", h.Get(HeaderAuthUser), h.Get(HeaderAuthRoles), h.Get(HeaderAuthClusters),
		h.Get(HeaderAuthNamespaces), h.Get(HeaderAuthExpires), h.Get(HeaderAuthSignature), time.Now(),
	)
	if !ok || !valid {
		t.Fatal("SetGatewayIdentityWithNamespaces 生成的签名应可验证")
	}
}

func TestParsedScopeSpecialValues(t *testing.T) {
	if _, restricted := ParsedNamespaceScope(""); restricted {
		t.Fatal("空命名空间头应表示不限制")
	}
	allowed, restricted := ParsedNamespaceScope("-")
	if !restricted || len(allowed) != 0 {
		t.Fatalf("'-' 应表示受限且无命名空间，得到 %v %v", allowed, restricted)
	}
	allowed, restricted = ParsedNamespaceScope("a, b，c")
	if !restricted || len(allowed) != 3 || !allowed["a"] || !allowed["c"] {
		t.Fatalf("命名空间列表解析失败: %v %v", allowed, restricted)
	}
	scope, restricted := ParsedClusterScope("-")
	if !restricted || len(scope) != 0 {
		t.Fatalf("集群 '-' 应表示受限且无权限，得到 %v %v", scope, restricted)
	}
	if strings.TrimSpace(HeaderAuthNamespaces) == "" {
		t.Fatal("HeaderAuthNamespaces 常量不能为空")
	}
}

func TestGroupIdentitySignature(t *testing.T) {
	expires := time.Unix(time.Now().Add(time.Minute).Unix(), 0)
	sig := SignIdentityWithGroups("secret", "alice", "project-member", "prod", "team-a-dev", "github:ops", expires)
	ok, valid := IdentityFromHeadersWithGroups(
		"secret", "alice", "project-member", "prod", "team-a-dev", "github:ops",
		intString(expires.Unix()), sig, time.Now(),
	)
	if !ok || !valid {
		t.Fatal("带组身份签名应通过校验")
	}
	if _, valid := IdentityFromHeadersWithGroups(
		"secret", "alice", "project-member", "prod", "team-a-dev", "github:other",
		intString(expires.Unix()), sig, time.Now(),
	); valid {
		t.Fatal("篡改组后签名不应通过")
	}
}
