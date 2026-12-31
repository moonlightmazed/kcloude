package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"encoding/xml"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/crewjam/saml"
	"github.com/crewjam/saml/samlsp"
	dsig "github.com/russellhaering/goxmldsig"

	"kcloude/kcloude-common/crud"
	kubeutil "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/netguard"
	"kcloude/kcloude-common/response"
)

func startSAMLProviderHTTP(h *server.Hertz, conn *sql.DB) {
	h.GET("/api/auth/saml/:provider/metadata", func(ctx context.Context, c *app.RequestContext) {
		provider := string(c.Param("provider"))
		cfg, err := loadEnabledProvider(ctx, conn, provider)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		sp, err := buildSAMLServiceProvider(ctx, conn, provider, cfg)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		raw, err := xml.MarshalIndent(sp.Metadata(), "", "  ")
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "生成 SAML Metadata 失败")
			return
		}
		c.Data(http.StatusOK, "application/samlmetadata+xml; charset=utf-8", raw)
	})
	h.GET("/api/auth/saml/:provider/start", func(ctx context.Context, c *app.RequestContext) {
		provider := string(c.Param("provider"))
		cfg, err := loadEnabledProvider(ctx, conn, provider)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		sp, err := buildSAMLServiceProvider(ctx, conn, provider, cfg)
		if err != nil {
			response.Fail(c, http.StatusBadRequest, err.Error())
			return
		}
		state := createProviderState(provider, "", sp.AcsURL.String())
		if ssoURL := sp.GetSSOBindingLocation(saml.HTTPRedirectBinding); ssoURL != "" {
			req, err := sp.MakeAuthenticationRequest(ssoURL, saml.HTTPRedirectBinding, saml.HTTPPostBinding)
			if err != nil {
				response.Fail(c, http.StatusBadRequest, "生成 SAML AuthnRequest 失败: "+err.Error())
				return
			}
			setProviderRequestID(state, req.ID)
			redirectURL, err := req.Redirect(state, sp)
			if err != nil {
				response.Fail(c, http.StatusBadRequest, "生成 SAML Redirect 失败: "+err.Error())
				return
			}
			c.Response.Header.Set("Location", redirectURL.String())
			c.String(http.StatusFound, "")
			return
		}
		if ssoURL := sp.GetSSOBindingLocation(saml.HTTPPostBinding); ssoURL != "" {
			req, err := sp.MakeAuthenticationRequest(ssoURL, saml.HTTPPostBinding, saml.HTTPPostBinding)
			if err != nil {
				response.Fail(c, http.StatusBadRequest, "生成 SAML AuthnRequest 失败: "+err.Error())
				return
			}
			setProviderRequestID(state, req.ID)
			c.Data(http.StatusOK, "text/html; charset=utf-8", req.Post(state))
			return
		}
		response.Fail(c, http.StatusBadRequest, "IdP Metadata 未提供可用的 SAML SSO Binding")
	})
	h.POST("/api/auth/saml/:provider/acs", func(ctx context.Context, c *app.RequestContext) {
		provider := string(c.Param("provider"))
		rawBody, _ := c.Body()
		form, err := url.ParseQuery(string(rawBody))
		if err != nil {
			redirectLoginError(c, "SAML ACS 表单格式错误")
			return
		}
		relayState := strings.TrimSpace(form.Get("RelayState"))
		samlResponse := strings.TrimSpace(form.Get("SAMLResponse"))
		if relayState == "" || samlResponse == "" {
			redirectLoginError(c, "SAML ACS 缺少 RelayState 或 SAMLResponse")
			return
		}
		state, ok := consumeProviderState(relayState)
		if !ok || state.Provider != provider {
			redirectLoginError(c, "SAML 登录 state 无效或已过期")
			return
		}
		cfg, err := loadEnabledProvider(ctx, conn, provider)
		if err != nil {
			redirectLoginError(c, err.Error())
			return
		}
		sp, err := buildSAMLServiceProvider(ctx, conn, provider, cfg)
		if err != nil {
			redirectLoginError(c, err.Error())
			return
		}
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, sp.AcsURL.String(), strings.NewReader(form.Encode()))
		if err != nil {
			redirectLoginError(c, "构造 SAML 响应请求失败")
			return
		}
		httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if err := httpReq.ParseForm(); err != nil {
			redirectLoginError(c, "解析 SAML 表单失败")
			return
		}
		assertion, err := sp.ParseResponse(httpReq, []string{state.RequestID})
		if err != nil {
			if invalid, ok := err.(*saml.InvalidResponseError); ok && invalid.PrivateErr != nil {
				logger.Printf("[auth] SAML %s ACS 断言校验失败: %v", provider, invalid.PrivateErr)
			}
			redirectLoginError(c, "SAML 断言校验失败: "+err.Error())
			return
		}
		loginName, displayName, email, groups := extractSAMLIdentity(assertion)
		if loginName == "" {
			redirectLoginError(c, "SAML 断言未包含可用的用户标识")
			return
		}
		result, err := issueExternalLoginToken(ctx, conn, provider, loginName, displayName, email, groups, "")
		if err != nil {
			redirectLoginError(c, err.Error())
			return
		}
		target := publicBaseURL() + "/login#token=" + url.QueryEscape(crud.TextField(result, "token"))
		c.Response.Header.Set("Location", target)
		c.String(http.StatusFound, "")
	})
	h.GET("/api/auth/saml/:provider/slo", func(ctx context.Context, c *app.RequestContext) {
		handleSAMLProviderLogoutResponse(ctx, c, conn, false)
	})
	h.POST("/api/auth/saml/:provider/slo", func(ctx context.Context, c *app.RequestContext) {
		handleSAMLProviderLogoutResponse(ctx, c, conn, true)
	})
}

func setProviderRequestID(state, requestID string) {
	providerStatesMu.Lock()
	if v, ok := providerStates[state]; ok {
		v.RequestID = requestID
		providerStates[state] = v
	}
	providerStatesMu.Unlock()
}

func buildSAMLServiceProvider(ctx context.Context, conn *sql.DB, provider string, cfg map[string]any) (*saml.ServiceProvider, error) {
	metadataURL := strings.TrimSpace(crud.TextField(cfg, "idpMetadataUrl"))
	if metadataURL == "" {
		return nil, fmt.Errorf("缺少 IdP Metadata URL")
	}
	if _, err := netguard.ValidateURL(ctx, metadataURL); err != nil {
		return nil, fmt.Errorf("IdP Metadata URL 无效: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, metadataURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := netguard.SafeHTTPClient(10 * time.Second).Do(req)
	if err != nil {
		return nil, fmt.Errorf("读取 IdP Metadata 失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("IdP Metadata 返回 HTTP %d", resp.StatusCode)
	}
	rawMeta, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	idpMeta, err := samlsp.ParseMetadata(rawMeta)
	if err != nil {
		return nil, fmt.Errorf("解析 IdP Metadata 失败: %w", err)
	}
	key, cert, err := loadOrCreateSAMLKey(ctx, conn, provider, cfg)
	if err != nil {
		return nil, err
	}
	base := publicBaseURL()
	metadataURLParsed, _ := url.Parse(base + "/api/auth/saml/" + url.PathEscape(provider) + "/metadata")
	acsURLParsed, _ := url.Parse(base + "/api/auth/saml/" + url.PathEscape(provider) + "/acs")
	sloURLParsed, _ := url.Parse(base + "/api/auth/saml/" + url.PathEscape(provider) + "/slo")
	entityID := crud.TextField(cfg, "entityId")
	if entityID == "" {
		entityID = metadataURLParsed.String()
	}
	return &saml.ServiceProvider{
		EntityID:           entityID,
		Key:                key,
		Certificate:        cert,
		MetadataURL:        *metadataURLParsed,
		AcsURL:             *acsURLParsed,
		SloURL:             *sloURLParsed,
		SignatureMethod:    dsig.RSASHA256SignatureMethod,
		IDPMetadata:        idpMeta,
		AllowIDPInitiated:  false,
		DefaultRedirectURI: base + "/login",
	}, nil
}

func loadOrCreateSAMLKey(ctx context.Context, conn *sql.DB, provider string, cfg map[string]any) (*rsa.PrivateKey, *x509.Certificate, error) {
	if enc := crud.TextField(cfg, "spKeyEnc"); enc != "" {
		certPEM := crud.TextField(cfg, "spCertPEM")
		if certPEM != "" {
			plain, err := kubeutil.DecryptSecret(enc)
			if err == nil {
				if key, cert, err := parseSAMLKeyPair(plain, certPEM); err == nil {
					return key, cert, nil
				}
			}
		}
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	tmpl := x509.Certificate{
		SerialNumber:          big.NewInt(now.UnixNano()),
		Subject:               pkix.Name{CommonName: "kcloude-saml-" + provider},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	certPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	enc, err := kubeutil.EncryptSecret(string(keyPEM))
	if err != nil {
		return nil, nil, err
	}
	cfg["spKeyEnc"] = enc
	cfg["spCertPEM"] = certPEM
	var id uint64
	if err := conn.QueryRowContext(ctx, "SELECT id FROM `security_auth_configs` WHERE name = ? ORDER BY id LIMIT 1", provider).Scan(&id); err == nil {
		raw, _ := json.Marshal(cfg)
		_, _ = conn.ExecContext(ctx, "UPDATE `security_auth_configs` SET data = ? WHERE id = ?", raw, id)
	}
	return key, cert, nil
}

func parseSAMLKeyPair(keyPEM, certPEM string) (*rsa.PrivateKey, *x509.Certificate, error) {
	keyBlock, _ := pem.Decode([]byte(keyPEM))
	if keyBlock == nil {
		return nil, nil, fmt.Errorf("SP 私钥 PEM 无效")
	}
	key, err := x509.ParsePKCS1PrivateKey(keyBlock.Bytes)
	if err != nil {
		return nil, nil, err
	}
	certBlock, _ := pem.Decode([]byte(certPEM))
	if certBlock == nil {
		return nil, nil, fmt.Errorf("SP 证书 PEM 无效")
	}
	cert, err := x509.ParseCertificate(certBlock.Bytes)
	if err != nil {
		return nil, nil, err
	}
	return key, cert, nil
}

func extractSAMLIdentity(assertion *saml.Assertion) (login, displayName, email string, groups []string) {
	if assertion == nil {
		return "", "", "", nil
	}
	if assertion.Subject != nil && assertion.Subject.NameID != nil {
		login = strings.TrimSpace(assertion.Subject.NameID.Value)
	}
	attrMap := map[string][]string{}
	for _, stmt := range assertion.AttributeStatements {
		for _, attr := range stmt.Attributes {
			values := make([]string, 0, len(attr.Values))
			for _, v := range attr.Values {
				if value := strings.TrimSpace(v.Value); value != "" {
					values = append(values, value)
				}
			}
			for _, key := range []string{attr.Name, attr.FriendlyName} {
				if key != "" {
					attrMap[strings.ToLower(key)] = append(attrMap[strings.ToLower(key)], values...)
				}
			}
		}
	}
	pick := func(keys ...string) string {
		for _, key := range keys {
			for k, values := range attrMap {
				if strings.Contains(k, strings.ToLower(key)) && len(values) > 0 {
					return values[0]
				}
			}
		}
		return ""
	}
	if login == "" {
		login = pick("preferred_username", "username", "uid", "emailaddress", "email", "name")
	}
	displayName = pick("displayname", "fullname", "name", "cn")
	if displayName == "" {
		displayName = login
	}
	email = pick("emailaddress", "email", "mail")
	groupSet := map[string]bool{}
	for k, values := range attrMap {
		if strings.Contains(k, "group") || strings.Contains(k, "role") ||
			strings.Contains(k, "member") || strings.Contains(k, "affiliation") {
			for _, value := range values {
				if strings.TrimSpace(value) != "" {
					groupSet[value] = true
				}
			}
		}
	}
	for group := range groupSet {
		groups = append(groups, group)
	}
	sortStrings(groups)
	return login, displayName, email, groups
}

func sortStrings(items []string) {
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && items[j] < items[j-1]; j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
}
