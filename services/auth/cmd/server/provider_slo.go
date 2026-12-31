package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/crewjam/saml"

	"kcloude/kcloude-common/crud"
)

func safeProviderLogoutRedirect(raw string) string {
	base := strings.TrimRight(publicBaseURL(), "/")
	fallback := base + "/login"
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback
	}
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		return base + raw
	}
	candidate, err := url.Parse(raw)
	if err != nil || candidate.Scheme == "" || candidate.Host == "" {
		return fallback
	}
	baseURL, err := url.Parse(base)
	if err != nil || !strings.EqualFold(candidate.Scheme, baseURL.Scheme) || !strings.EqualFold(candidate.Host, baseURL.Host) {
		return fallback
	}
	return candidate.String()
}

func buildSAMLProviderLogoutAction(sp *saml.ServiceProvider, provider, nameID, finalRedirectURL string) (map[string]any, error) {
	if sp == nil {
		return nil, fmt.Errorf("SAML Service Provider 未初始化")
	}
	nameID = strings.TrimSpace(nameID)
	if nameID == "" {
		return nil, fmt.Errorf("SAML 用户缺少 IdP NameID，无法发起单点注销")
	}
	if location := sp.GetSLOBindingLocation(saml.HTTPRedirectBinding); location != "" {
		request, err := sp.MakeLogoutRequest(location, nameID)
		if err != nil {
			return nil, fmt.Errorf("生成 SAML LogoutRequest 失败: %w", err)
		}
		state := createProviderState(provider, "", finalRedirectURL)
		setProviderRequestID(state, request.ID)
		redirectURL := request.Redirect(state)
		return map[string]any{"idpRedirectUrl": redirectURL.String()}, nil
	}
	if location := sp.GetSLOBindingLocation(saml.HTTPPostBinding); location != "" {
		state := createProviderState(provider, "", finalRedirectURL)
		postForm, err := sp.MakePostLogoutRequest(nameID, state)
		if err != nil {
			return nil, fmt.Errorf("生成 SAML POST LogoutRequest 失败: %w", err)
		}
		return map[string]any{"postForm": string(postForm)}, nil
	}
	return nil, fmt.Errorf("IdP Metadata 未提供可用的 SAML SLO Binding")
}

func completeProviderLogout(ctx context.Context, conn *sql.DB, provider, username, finalRedirectURL string) (map[string]any, error) {
	provider = strings.TrimSpace(provider)
	if provider == "" {
		return nil, fmt.Errorf("缺少认证 Provider")
	}
	id, data, err := lookupUserProfile(ctx, conn, username)
	if err != nil {
		return nil, fmt.Errorf("查询用户失败: %w", err)
	}
	if id == 0 || data == nil {
		return nil, fmt.Errorf("用户不存在")
	}
	authProvider := crud.TextField(data, "authProvider")
	if authProvider == "" {
		authProvider = providerModeLocal
	}
	if authProvider != provider {
		return nil, fmt.Errorf("当前用户不是通过认证 Provider %s 登录", provider)
	}
	result := map[string]any{
		"ok":       true,
		"provider": provider,
		"all":      true,
	}
	cfg, err := loadProviderConfig(ctx, conn, provider)
	if err != nil {
		return nil, fmt.Errorf("读取认证 Provider 失败: %w", err)
	}
	if crud.TextField(cfg, "mode") == providerModeSAML {
		if sloEnabled, _ := crud.Bool(cfg, "logoutAllEnabled"); sloEnabled {
			sp, err := buildSAMLServiceProvider(ctx, conn, provider, cfg)
			if err != nil {
				return nil, err
			}
			nameID := crud.TextField(data, "loginName")
			if nameID == "" {
				nameID = strings.TrimPrefix(username, provider+":")
			}
			action, err := buildSAMLProviderLogoutAction(sp, provider, nameID, safeProviderLogoutRedirect(finalRedirectURL))
			if err != nil {
				return nil, err
			}
			for key, value := range action {
				result[key] = value
			}
		}
	}
	data["tokenVersion"] = bumpTokenVersion(data["tokenVersion"])
	delete(data, "providerAccessTokenEnc")
	raw, _ := json.Marshal(data)
	if _, err := conn.ExecContext(ctx, "UPDATE `security_users` SET data = ? WHERE id = ?", raw, id); err != nil {
		return nil, fmt.Errorf("注销会话失败")
	}
	return result, nil
}

func enforceProviderLogoutPolicy(ctx context.Context, conn *sql.DB, user map[string]any) error {
	provider := strings.TrimSpace(crud.TextField(user, "authProvider"))
	if provider == "" || provider == providerModeLocal {
		return nil
	}
	cfg, err := loadProviderConfig(ctx, conn, provider)
	if err != nil || crud.TextField(cfg, "mode") != providerModeSAML {
		return nil
	}
	forced, _ := crud.Bool(cfg, "logoutAllForced")
	if !forced {
		return nil
	}
	return fmt.Errorf("Provider %s 已强制启用 IdP 单点注销，请通过 /api/auth/providers/%s/logout 注销", provider, provider)
}

func handleSAMLProviderLogoutResponse(ctx context.Context, c *app.RequestContext, conn *sql.DB, isPost bool) {
	provider := string(c.Param("provider"))
	var form url.Values
	if isPost {
		rawBody, _ := c.Body()
		parsed, err := url.ParseQuery(string(rawBody))
		if err != nil {
			redirectLoginError(c, "SAML SLO 表单格式错误")
			return
		}
		form = parsed
	} else {
		form = url.Values{}
		for _, key := range []string{"RelayState", "SAMLResponse"} {
			if value := strings.TrimSpace(string(c.Query(key))); value != "" {
				form.Set(key, value)
			}
		}
	}
	relayState := strings.TrimSpace(form.Get("RelayState"))
	samlResponse := strings.TrimSpace(form.Get("SAMLResponse"))
	if relayState == "" || samlResponse == "" {
		redirectLoginError(c, "SAML SLO 缺少 RelayState 或 SAMLResponse")
		return
	}
	state, ok := consumeProviderState(relayState)
	if !ok || state.Provider != provider {
		redirectLoginError(c, "SAML SLO state 无效或已过期")
		return
	}
	cfg, err := loadProviderConfig(ctx, conn, provider)
	if err != nil {
		redirectLoginError(c, err.Error())
		return
	}
	sp, err := buildSAMLServiceProvider(ctx, conn, provider, cfg)
	if err != nil {
		redirectLoginError(c, err.Error())
		return
	}
	if isPost {
		err = sp.ValidateLogoutResponseForm(samlResponse)
	} else {
		err = sp.ValidateLogoutResponseRedirect(samlResponse)
	}
	if err != nil {
		redirectLoginError(c, "SAML SLO 响应校验失败: "+err.Error())
		return
	}
	target := safeProviderLogoutRedirect(state.RedirectURI)
	c.Response.Header.Set("Location", target)
	c.String(http.StatusFound, "")
}
