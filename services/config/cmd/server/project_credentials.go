package main

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"golang.org/x/crypto/ssh"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

func projectCredentialKindForSecretType(secretType corev1.SecretType) string {
	switch secretType {
	case corev1.SecretTypeTLS:
		return "certificate"
	case corev1.SecretTypeDockerConfigJson, corev1.SecretTypeDockercfg:
		return "registrycredential"
	case corev1.SecretTypeBasicAuth:
		return "basicauth"
	case corev1.SecretTypeSSHAuth:
		return "sshauth"
	default:
		return ""
	}
}

func registryCredentialView(description string, raw map[string]any) map[string]any {
	out := map[string]any{}
	for registry, value := range raw {
		entry := map[string]any{}
		switch typed := value.(type) {
		case map[string]any:
			for _, key := range []string{"description", "username", "email"} {
				if v, ok := typed[key]; ok {
					entry[key] = v
				}
			}
		case map[string]string:
			for _, key := range []string{"description", "username", "email"} {
				if v, ok := typed[key]; ok {
					entry[key] = v
				}
			}
		}
		out[registry] = entry
	}
	if description != "" {
		out["_description"] = description
	}
	return out
}

func certificateMetadata(certPEM []byte) map[string]any {
	block, _ := pem.Decode(certPEM)
	if block == nil {
		return map[string]any{}
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return map[string]any{}
	}
	sans := make([]string, 0, len(cert.DNSNames)+len(cert.IPAddresses))
	sans = append(sans, cert.DNSNames...)
	for _, ip := range cert.IPAddresses {
		sans = append(sans, ip.String())
	}
	return map[string]any{
		"cn": cert.Subject.CommonName, "issuer": cert.Issuer.CommonName,
		"expiresAt":    cert.NotAfter.UTC().Format(time.RFC3339),
		"issuedAt":     cert.NotBefore.UTC().Format(time.RFC3339),
		"serialNumber": cert.SerialNumber.String(), "version": cert.Version,
		"algorithm": cert.SignatureAlgorithm.String(), "keySize": cert.PublicKeyAlgorithm.String(),
		"subjectAlternativeNames": sans,
	}
}

func projectCredentialViewFromSecret(secret *corev1.Secret, cluster string) map[string]any {
	kind := projectCredentialKindForSecretType(secret.Type)
	if kind == "" {
		return nil
	}
	view := map[string]any{
		"name": secret.Name, "namespace": secret.Namespace, "cluster": cluster,
		"kind": kind, "type": string(secret.Type), "keys": len(secret.Data),
		"description": secret.Annotations["kcloude.io/description"],
		"immutable":   secret.Immutable != nil && *secret.Immutable,
		"updated":     secret.CreationTimestamp.Format("2006-01-02 15:04:05"),
	}
	switch kind {
	case "certificate":
		for key, value := range certificateMetadata(secret.Data["tls.crt"]) {
			view[key] = value
		}
		view["certs"] = string(secret.Data["tls.crt"])
	case "registrycredential":
		raw := map[string]any{}
		data := secret.Data[corev1.DockerConfigJsonKey]
		if len(data) == 0 {
			data = secret.Data[corev1.DockerConfigKey]
		}
		_ = json.Unmarshal(data, &raw)
		if auths, ok := raw["auths"].(map[string]any); ok {
			view["registries"] = registryCredentialView(secret.Annotations["kcloude.io/description"], auths)
		} else {
			view["registries"] = registryCredentialView(secret.Annotations["kcloude.io/description"], raw)
		}
	case "basicauth":
		view["username"] = string(secret.Data[corev1.BasicAuthUsernameKey])
	case "sshauth":
		view["fingerprint"] = secret.Annotations["kcloude.io/fingerprint"]
	}
	return view
}

func projectCredentialViewFromServiceAccount(sa *corev1.ServiceAccount, cluster string) map[string]any {
	return map[string]any{
		"name": sa.Name, "namespace": sa.Namespace, "cluster": cluster,
		"kind": "serviceaccount", "type": "ServiceAccount",
		"description": sa.Annotations["kcloude.io/description"],
		"updated":     sa.CreationTimestamp.Format("2006-01-02 15:04:05"),
	}
}

func projectClusterQuery(c *app.RequestContext) string {
	return strings.TrimSpace(string(c.Query("cluster")))
}

func projectClients(ctx context.Context, c *app.RequestContext) (*kubeclient.Clients, error) {
	cluster := projectClusterQuery(c)
	if cluster == "" {
		return nil, fmt.Errorf("缺少 cluster 参数")
	}
	ctx = middleware.WithIdentityGroups(ctx, string(c.GetHeader(middleware.HeaderAuthUser)), middleware.RolesFromRequest(c), middleware.GroupsFromRequest(c))
	return kubeclient.ClientsForClusterFromContext(ctx, cluster)
}

func projectCredentialWriteAllowed(namespace string, c *app.RequestContext) error {
	if kubeclient.IsProtectedNamespace(namespace) && !middleware.IsAdminRequest(c) {
		return fmt.Errorf("系统命名空间 %s 只允许管理员修改", namespace)
	}
	return nil
}

func projectCredentialCreate(ctx context.Context, clients *kubeclient.Clients, body map[string]any, allowUpdate bool) (map[string]any, error) {
	cluster := fieldText(body, "cluster", "")
	name := fieldText(body, "name", "")
	namespace := fieldText(body, "namespace", "default")
	kind := strings.ToLower(fieldText(body, "kind", ""))
	if name == "" || kind == "" {
		return nil, fmt.Errorf("缺少 name 或 kind")
	}
	description := fieldText(body, "description", "")
	annotations := map[string]string{"kcloude.io/description": description}
	switch kind {
	case "serviceaccount":
		client := clients.Kube.CoreV1().ServiceAccounts(namespace)
		desired := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Annotations: annotations}}
		existing, err := client.Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			created, err := client.Create(ctx, desired, metav1.CreateOptions{})
			if err != nil {
				return nil, fmt.Errorf("创建 ServiceAccount 失败: %v", err)
			}
			return projectCredentialViewFromServiceAccount(created, cluster), nil
		}
		if err != nil {
			return nil, err
		}
		if !allowUpdate {
			return nil, fmt.Errorf("ServiceAccount %s 已存在", name)
		}
		if existing.Annotations == nil {
			existing.Annotations = map[string]string{}
		}
		existing.Annotations["kcloude.io/description"] = description
		updated, err := client.Update(ctx, existing, metav1.UpdateOptions{})
		if err != nil {
			return nil, fmt.Errorf("更新 ServiceAccount 失败: %v", err)
		}
		return projectCredentialViewFromServiceAccount(updated, cluster), nil
	case "certificate":
		certs := fieldText(body, "certs", "")
		key := fieldText(body, "key", "")
		if certs == "" || key == "" {
			return nil, fmt.Errorf("Certificate 需要 certs 和 key")
		}
		// Validate before writing so malformed PEM never reaches Kubernetes.
		metadata := certificateMetadata([]byte(certs))
		if len(metadata) == 0 {
			return nil, fmt.Errorf("certs 不是有效的 PEM X.509 证书")
		}
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Annotations: annotations},
			Type:       corev1.SecretTypeTLS,
			Data:       map[string][]byte{corev1.TLSCertKey: []byte(certs), corev1.TLSPrivateKeyKey: []byte(key)},
		}
		if err := upsertProjectSecret(ctx, clients, secret, allowUpdate); err != nil {
			return nil, err
		}
		view := projectCredentialViewFromSecret(secret, cluster)
		for k, v := range metadata {
			view[k] = v
		}
		return view, nil
	case "registrycredential":
		rawRegistries, ok := body["registries"].(map[string]any)
		if !ok || len(rawRegistries) == 0 {
			return nil, fmt.Errorf("Registry Credential 需要 registries 对象")
		}
		auths := map[string]any{}
		for registry, raw := range rawRegistries {
			entry, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			username := fieldText(entry, "username", "")
			password := fieldText(entry, "password", "")
			auth := fieldText(entry, "auth", "")
			if auth == "" && username != "" {
				auth = base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
			}
			auths[strings.TrimSpace(registry)] = map[string]any{
				"username": username, "password": password, "auth": auth,
				"email": fieldText(entry, "email", ""), "description": fieldText(entry, "description", ""),
			}
		}
		raw, _ := json.Marshal(map[string]any{"auths": auths})
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Annotations: annotations},
			Type:       corev1.SecretTypeDockerConfigJson,
			Data:       map[string][]byte{corev1.DockerConfigJsonKey: raw},
		}
		if err := upsertProjectSecret(ctx, clients, secret, allowUpdate); err != nil {
			return nil, err
		}
		return projectCredentialViewFromSecret(secret, cluster), nil
	case "basicauth":
		username := fieldText(body, "username", "")
		password := fieldText(body, "password", "")
		if username == "" || password == "" {
			return nil, fmt.Errorf("BasicAuth 需要 username 和 password")
		}
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Annotations: annotations},
			Type:       corev1.SecretTypeBasicAuth,
			Data: map[string][]byte{
				corev1.BasicAuthUsernameKey: []byte(username),
				corev1.BasicAuthPasswordKey: []byte(password),
			},
		}
		if err := upsertProjectSecret(ctx, clients, secret, allowUpdate); err != nil {
			return nil, err
		}
		return projectCredentialViewFromSecret(secret, cluster), nil
	case "sshauth":
		privateKey := fieldText(body, "privateKey", "")
		if privateKey == "" {
			return nil, fmt.Errorf("SSHAuth 需要 privateKey")
		}
		signer, err := ssh.ParsePrivateKey([]byte(privateKey))
		if err != nil {
			return nil, fmt.Errorf("privateKey 不是有效的 SSH 私钥: %v", err)
		}
		annotations["kcloude.io/fingerprint"] = ssh.FingerprintSHA256(signer.PublicKey())
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Annotations: annotations},
			Type:       corev1.SecretTypeSSHAuth,
			Data:       map[string][]byte{corev1.SSHAuthPrivateKey: []byte(privateKey)},
		}
		if err := upsertProjectSecret(ctx, clients, secret, allowUpdate); err != nil {
			return nil, err
		}
		return projectCredentialViewFromSecret(secret, cluster), nil
	default:
		return nil, fmt.Errorf("不支持的 Project 凭据类型 %s", kind)
	}
}

func upsertProjectSecret(ctx context.Context, clients *kubeclient.Clients, desired *corev1.Secret, allowUpdate bool) error {
	client := clients.Kube.CoreV1().Secrets(desired.Namespace)
	existing, err := client.Get(ctx, desired.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = client.Create(ctx, desired, metav1.CreateOptions{})
		if err != nil {
			return fmt.Errorf("创建 Project 凭据失败: %v", err)
		}
		return nil
	}
	if err != nil {
		return err
	}
	if !allowUpdate {
		return fmt.Errorf("Project 凭据 %s 已存在", desired.Name)
	}
	if existing.Type != desired.Type {
		return fmt.Errorf("Project 凭据类型创建后不可修改")
	}
	if existing.Immutable != nil && *existing.Immutable {
		return fmt.Errorf("Project 凭据 %s 已设为 immutable，不能轮换或修改", desired.Name)
	}
	existing.Annotations = desired.Annotations
	existing.Data = desired.Data
	_, err = client.Update(ctx, existing, metav1.UpdateOptions{})
	if err != nil {
		return fmt.Errorf("更新 Project 凭据失败: %v", err)
	}
	return nil
}

func projectResourcesListHandler(ctx context.Context, c *app.RequestContext) {
	clients, err := projectClients(ctx, c)
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	cluster := projectClusterQuery(c)
	namespace := strings.TrimSpace(string(c.Query("namespace")))
	kind := strings.ToLower(strings.TrimSpace(string(c.Query("kind"))))
	items := make([]map[string]any, 0)
	if kind == "" || kind == "serviceaccount" {
		list, err := clients.Kube.CoreV1().ServiceAccounts(namespace).List(ctx, metav1.ListOptions{})
		if err != nil {
			response.Fail(c, http.StatusBadGateway, err.Error())
			return
		}
		for i := range list.Items {
			items = append(items, projectCredentialViewFromServiceAccount(&list.Items[i], cluster))
		}
	}
	if kind != "serviceaccount" {
		list, err := clients.Kube.CoreV1().Secrets(namespace).List(ctx, metav1.ListOptions{})
		if err != nil {
			response.Fail(c, http.StatusBadGateway, err.Error())
			return
		}
		for i := range list.Items {
			secretKind := projectCredentialKindForSecretType(list.Items[i].Type)
			if secretKind == "" || (kind != "" && secretKind != kind) {
				continue
			}
			if view := projectCredentialViewFromSecret(&list.Items[i], cluster); view != nil {
				items = append(items, view)
			}
		}
	}
	response.OK(c, map[string]any{"items": items, "total": len(items)})
}

func projectResourcesCreateHandler(ctx context.Context, c *app.RequestContext) {
	clients, err := projectClients(ctx, c)
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	body := map[string]any{}
	raw, err := c.Body()
	if err != nil || json.Unmarshal(raw, &body) != nil {
		response.Fail(c, http.StatusBadRequest, "请求体必须是 JSON 对象")
		return
	}
	body["cluster"] = projectClusterQuery(c)
	namespace := fieldText(body, "namespace", "default")
	if err := projectCredentialWriteAllowed(namespace, c); err != nil {
		response.Fail(c, http.StatusForbidden, err.Error())
		return
	}
	if metadata, ok := body["metadata"].(map[string]any); ok {
		if body["name"] == nil {
			body["name"] = metadata["name"]
		}
		if body["namespace"] == nil {
			body["namespace"] = metadata["namespace"]
		}
	}
	view, err := projectCredentialCreate(ctx, clients, body, false)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "已存在") {
			status = http.StatusConflict
		}
		response.Fail(c, status, err.Error())
		return
	}
	response.Created(c, view)
}

func projectResourcesItemHandler(ctx context.Context, c *app.RequestContext) {
	clients, err := projectClients(ctx, c)
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	kind := strings.ToLower(strings.TrimSpace(c.Param("kind")))
	namespace := strings.TrimSpace(c.Param("namespace"))
	name := strings.TrimSpace(c.Param("name"))
	if err := projectCredentialWriteAllowed(namespace, c); err != nil {
		response.Fail(c, http.StatusForbidden, err.Error())
		return
	}
	method := strings.ToUpper(string(c.Request.Method()))
	if method == http.MethodDelete {
		if kind == "serviceaccount" {
			err = clients.Kube.CoreV1().ServiceAccounts(namespace).Delete(ctx, name, metav1.DeleteOptions{})
		} else {
			err = clients.Kube.CoreV1().Secrets(namespace).Delete(ctx, name, metav1.DeleteOptions{})
		}
		if err != nil && !apierrors.IsNotFound(err) {
			response.Fail(c, http.StatusBadGateway, err.Error())
			return
		}
		response.OK(c, map[string]any{"deleted": true, "kind": kind, "namespace": namespace, "name": name})
		return
	}
	body := map[string]any{}
	raw, err := c.Body()
	if err != nil || json.Unmarshal(raw, &body) != nil {
		response.Fail(c, http.StatusBadRequest, "请求体必须是 JSON 对象")
		return
	}
	body["kind"] = kind
	body["name"] = name
	body["namespace"] = namespace
	body["cluster"] = projectClusterQuery(c)
	view, err := projectCredentialCreate(ctx, clients, body, true)
	if err != nil {
		response.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	response.OK(c, view)
}

func serviceAccountTokenHandler(ctx context.Context, c *app.RequestContext) {
	clients, err := projectClients(ctx, c)
	if err != nil {
		response.Fail(c, http.StatusBadGateway, err.Error())
		return
	}
	body := map[string]any{}
	raw, err := c.Body()
	if err != nil || json.Unmarshal(raw, &body) != nil {
		response.Fail(c, http.StatusBadRequest, "请求体必须是 JSON 对象")
		return
	}
	namespace := fieldText(body, "namespace", "default")
	name := fieldText(body, "name", "")
	if err := projectCredentialWriteAllowed(namespace, c); err != nil {
		response.Fail(c, http.StatusForbidden, err.Error())
		return
	}
	expiration := int64(3600)
	if n, ok := crudInt(body["expirationSeconds"]); ok && n > 0 {
		expiration = int64(n)
	}
	req := &authenticationv1.TokenRequest{Spec: authenticationv1.TokenRequestSpec{ExpirationSeconds: &expiration}}
	result, err := clients.Kube.CoreV1().ServiceAccounts(namespace).CreateToken(ctx, name, req, metav1.CreateOptions{})
	if err != nil {
		response.Fail(c, http.StatusBadGateway, "创建 ServiceAccount Token 失败: "+err.Error())
		return
	}
	caCrt := ""
	if cm, cmErr := clients.Kube.CoreV1().ConfigMaps(namespace).Get(ctx, "kube-root-ca.crt", metav1.GetOptions{}); cmErr == nil {
		caCrt = base64.StdEncoding.EncodeToString([]byte(cm.Data["ca.crt"]))
	}
	response.OK(c, map[string]any{
		"namespace": namespace, "name": name, "token": result.Status.Token,
		"expiresAt": result.Status.ExpirationTimestamp.UTC().Format(time.RFC3339),
		"caCrt":     caCrt,
	})
}
