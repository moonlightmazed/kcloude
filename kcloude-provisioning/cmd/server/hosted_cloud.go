package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"kcloude/kcloude-common/config"
)

var errCloudNotFound = errors.New("云资源不存在")

var cloudHTTPClient = &http.Client{Timeout: 15 * time.Second}

type hostedCloudState struct {
	Status    string
	Version   string
	Endpoint  string
	CAData    string
	NodeCount int
	NodePools []map[string]any
	Raw       map[string]any
}

type hostedCloudDesired struct {
	Version   string
	NodePools []map[string]any
	Config    map[string]any
}

type hostedCloudProvider interface {
	Create(ctx context.Context, creds, cfg map[string]any, name string, desired hostedCloudDesired) (hostedCloudState, error)
	Get(ctx context.Context, creds, cfg map[string]any, name string) (hostedCloudState, error)
	Update(ctx context.Context, creds, cfg map[string]any, name string, desired hostedCloudDesired) (hostedCloudState, error)
	Delete(ctx context.Context, creds, cfg map[string]any, name string) error
	Kubeconfig(ctx context.Context, creds, cfg map[string]any, name string) (string, error)
	RenewsKubeconfig() bool
}

func newHostedCloudProvider(provider string) (hostedCloudProvider, error) {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "aks":
		return &aksCloudProvider{}, nil
	case "eks":
		return &eksCloudProvider{}, nil
	case "gke":
		return &gkeCloudProvider{}, nil
	default:
		return nil, fmt.Errorf("不支持的托管集群驱动: %s", provider)
	}
}

func cfgString(cfg map[string]any, keys ...string) string {
	for _, key := range keys {
		if value := text(cfg[key]); value != "" {
			return value
		}
	}
	return ""
}

func cloudError(op string, resp *http.Response, body []byte) error {
	if resp.StatusCode == http.StatusNotFound {
		return errCloudNotFound
	}
	snippet := strings.TrimSpace(string(body))
	if len(snippet) > 300 {
		snippet = snippet[:300]
	}
	if snippet != "" {
		return fmt.Errorf("%s失败: HTTP %d: %s", op, resp.StatusCode, snippet)
	}
	return fmt.Errorf("%s失败: HTTP %d", op, resp.StatusCode)
}

func readResponseBody(resp *http.Response) ([]byte, error) {
	defer resp.Body.Close()
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}

func doCloudJSON(ctx context.Context, method, target string, body any, headers map[string]string, op string) ([]byte, int, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := cloudHTTPClient.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("%s失败: %v", op, err)
	}
	raw, readErr := readResponseBody(resp)
	if readErr != nil {
		return nil, resp.StatusCode, fmt.Errorf("%s读取响应失败: %v", op, readErr)
	}
	if resp.StatusCode >= 300 {
		return raw, resp.StatusCode, cloudError(op, resp, raw)
	}
	return raw, resp.StatusCode, nil
}

func parseJSONMap(raw []byte) map[string]any {
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out
}

// ---------- AKS ----------

type aksCloudProvider struct{}

func azureAccessToken(ctx context.Context, creds map[string]any) (string, error) {
	if token := text(creds["accessToken"]); token != "" {
		return token, nil
	}
	tenant := text(creds["tenantId"])
	clientID := text(creds["clientId"])
	clientSecret := text(creds["clientSecret"])
	if tenant == "" || clientID == "" || clientSecret == "" {
		return "", errors.New("Azure 凭据缺少 tenantId/clientId/clientSecret")
	}
	base := strings.TrimRight(config.Get("AZURE_AUTH_BASE_URL", "https://login.microsoftonline.com"), "/")
	target := base + "/" + url.PathEscape(tenant) + "/oauth2/v2.0/token"
	form := url.Values{}
	form.Set("grant_type", "client_credentials")
	form.Set("client_id", clientID)
	form.Set("client_secret", clientSecret)
	form.Set("scope", "https://management.azure.com/.default")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := cloudHTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("获取 Azure Token 失败: %v", err)
	}
	raw, err := readResponseBody(resp)
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 300 {
		return "", cloudError("获取 Azure Token", resp, raw)
	}
	parsed := parseJSONMap(raw)
	token := text(parsed["access_token"])
	if token == "" {
		return "", errors.New("Azure Token 响应缺少 access_token")
	}
	return token, nil
}

func (p *aksCloudProvider) request(ctx context.Context, creds map[string]any, method, path string, body any, op string) ([]byte, error) {
	token, err := azureAccessToken(ctx, creds)
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(config.Get("AKS_API_BASE_URL", "https://management.azure.com"), "/")
	raw, _, err := doCloudJSON(ctx, method, base+path, body, map[string]string{
		"Authorization": "Bearer " + token, "Accept": "application/json",
	}, op)
	return raw, err
}

func aksClusterName(cfg map[string]any, name string) string {
	return mapString(cfg, "name", name)
}

func aksBasePath(creds, cfg map[string]any, clusterName string) string {
	sub := text(creds["subscriptionId"])
	rg := cfgString(cfg, "resourceGroup")
	apiVersion := config.Get("AKS_API_VERSION", "2024-02-01")
	return "/subscriptions/" + url.PathEscape(sub) + "/resourceGroups/" + url.PathEscape(rg) +
		"/providers/Microsoft.ContainerService/managedClusters/" + url.PathEscape(clusterName) + "?api-version=" + apiVersion
}

func aksAgentPoolProfiles(pools []map[string]any) []any {
	out := make([]any, 0, len(pools))
	for index, pool := range pools {
		raw := mapMap(pool, "raw")
		item := map[string]any{
			"name":   text(pool["name"]),
			"count":  mapInt(pool, "count", mapInt(raw, "count", 1)),
			"vmSize": mapString(raw, "vmSize", "Standard_DS2_v2"),
		}
		if mode := mapString(raw, "mode", ""); mode != "" {
			item["mode"] = mode
		} else if index == 0 {
			item["mode"] = "System"
		} else {
			item["mode"] = "User"
		}
		if mapBool(pool, "autoScaling", mapBool(raw, "enableAutoScaling", false)) {
			item["enableAutoScaling"] = true
			item["minCount"] = mapInt(pool, "min", mapInt(raw, "minCount", 1))
			item["maxCount"] = mapInt(pool, "max", mapInt(raw, "maxCount", max(1, mapInt(pool, "count", 1))))
		} else {
			item["enableAutoScaling"] = false
		}
		for _, key := range []string{"osDiskSizeGB", "availabilityZones", "maxPods", "nodeLabels", "nodeTaints", "tags", "osType", "osDiskType"} {
			if value, ok := raw[key]; ok && value != nil {
				item[key] = value
			}
		}
		out = append(out, item)
	}
	return out
}

func (p *aksCloudProvider) Create(ctx context.Context, creds, cfg map[string]any, name string, desired hostedCloudDesired) (hostedCloudState, error) {
	clusterName := aksClusterName(cfg, name)
	version := desired.Version
	if version == "" {
		version = cfgString(cfg, "kubernetesVersion")
	}
	location := cfgString(cfg, "resourceLocation", "location")
	properties := map[string]any{
		"dnsPrefix":         mapString(cfg, "dnsPrefix", clusterName),
		"kubernetesVersion": version,
		"agentPoolProfiles": aksAgentPoolProfiles(desired.NodePools),
	}
	for _, key := range []string{"network", "privateCluster", "managedAAD", "tags", "monitoring"} {
		if value, ok := cfg[key]; ok && value != nil {
			properties[key] = value
		}
	}
	body := map[string]any{"location": location, "properties": properties}
	if _, err := p.request(ctx, creds, http.MethodPut, aksBasePath(creds, cfg, clusterName), body, "创建 AKS 集群"); err != nil {
		return hostedCloudState{}, err
	}
	return p.Get(ctx, creds, cfg, name)
}

func parseAKSState(raw map[string]any) hostedCloudState {
	props := mapMap(raw, "properties")
	state := hostedCloudState{Status: "Provisioning", Raw: raw}
	switch strings.ToLower(text(props["provisioningState"])) {
	case "succeeded":
		state.Status = "Active"
	case "failed", "canceled":
		state.Status = "Failed"
	case "deleting":
		state.Status = "Deleting"
	case "updating", "scaling", "upgrading":
		state.Status = "Updating"
	case "creating":
		state.Status = "Creating"
	}
	state.Version = text(props["kubernetesVersion"])
	if fqdn := text(props["fqdn"]); fqdn != "" {
		if strings.HasPrefix(fqdn, "http://") || strings.HasPrefix(fqdn, "https://") {
			state.Endpoint = fqdn
		} else {
			state.Endpoint = "https://" + fqdn
		}
	}
	for _, item := range asList(props["agentPoolProfiles"]) {
		pool := asMap(item)
		count := mapInt(pool, "count", 0)
		state.NodeCount += count
		auto := mapBool(pool, "enableAutoScaling", false)
		minCount := mapInt(pool, "minCount", count)
		maxCount := mapInt(pool, "maxCount", count)
		state.NodePools = append(state.NodePools, map[string]any{
			"name": text(pool["name"]), "count": count,
			"min": minCount, "max": maxCount, "autoScaling": auto,
			"status": text(pool["provisioningState"]), "version": text(pool["orchestratorVersion"]),
			"vmSize": text(pool["vmSize"]),
		})
	}
	return state
}

func (p *aksCloudProvider) Get(ctx context.Context, creds, cfg map[string]any, name string) (hostedCloudState, error) {
	clusterName := aksClusterName(cfg, name)
	raw, err := p.request(ctx, creds, http.MethodGet, aksBasePath(creds, cfg, clusterName), nil, "读取 AKS 集群")
	if err != nil {
		return hostedCloudState{}, err
	}
	return parseAKSState(parseJSONMap(raw)), nil
}

func (p *aksCloudProvider) Update(ctx context.Context, creds, cfg map[string]any, name string, desired hostedCloudDesired) (hostedCloudState, error) {
	clusterName := aksClusterName(cfg, name)
	current, err := p.Get(ctx, creds, cfg, name)
	if err != nil && !errors.Is(err, errCloudNotFound) {
		return hostedCloudState{}, err
	}
	currentPools := map[string]map[string]any{}
	for _, item := range current.NodePools {
		pool := asMap(item)
		currentPools[text(pool["name"])] = pool
	}
	apiVersion := config.Get("AKS_API_VERSION", "2024-02-01")
	for _, pool := range desired.NodePools {
		poolName := text(pool["name"])
		raw := mapMap(pool, "raw")
		count := mapInt(pool, "count", 1)
		minCount := mapInt(pool, "min", count)
		maxCount := mapInt(pool, "max", count)
		existing := currentPools[poolName]
		autoScaling := mapBool(pool, "autoScaling", false)
		changed := existing == nil || mapInt(existing, "count", -1) != count ||
			mapBool(existing, "autoScaling", false) != autoScaling ||
			(autoScaling && (mapInt(existing, "min", -1) != minCount || mapInt(existing, "max", -1) != maxCount))
		if !changed {
			continue
		}
		properties := map[string]any{
			"count": count, "vmSize": mapString(raw, "vmSize", "Standard_DS2_v2"),
			"enableAutoScaling": autoScaling,
		}
		if autoScaling {
			properties["minCount"] = minCount
			properties["maxCount"] = maxCount
		}
		for _, key := range []string{"mode", "osDiskSizeGB", "availabilityZones", "maxPods", "nodeLabels", "nodeTaints", "tags", "osType", "osDiskType"} {
			if value, ok := raw[key]; ok && value != nil {
				properties[key] = value
			}
		}
		path := "/subscriptions/" + url.PathEscape(text(creds["subscriptionId"])) +
			"/resourceGroups/" + url.PathEscape(cfgString(cfg, "resourceGroup")) +
			"/providers/Microsoft.ContainerService/managedClusters/" + url.PathEscape(clusterName) +
			"/agentPools/" + url.PathEscape(poolName) + "?api-version=" + apiVersion
		if _, err := p.request(ctx, creds, http.MethodPut, path, map[string]any{"properties": properties}, "伸缩 AKS 节点池"); err != nil {
			return hostedCloudState{}, err
		}
	}
	if desired.Version != "" && current.Version != desired.Version {
		location := cfgString(cfg, "resourceLocation", "location")
		body := map[string]any{
			"location": location,
			"properties": map[string]any{
				"kubernetesVersion": desired.Version,
				"dnsPrefix":         mapString(cfg, "dnsPrefix", clusterName),
			},
		}
		if _, err := p.request(ctx, creds, http.MethodPut, aksBasePath(creds, cfg, clusterName), body, "升级 AKS 集群"); err != nil {
			return hostedCloudState{}, err
		}
	}
	return p.Get(ctx, creds, cfg, name)
}

func (p *aksCloudProvider) Delete(ctx context.Context, creds, cfg map[string]any, name string) error {
	clusterName := aksClusterName(cfg, name)
	_, err := p.request(ctx, creds, http.MethodDelete, aksBasePath(creds, cfg, clusterName), nil, "删除 AKS 集群")
	if errors.Is(err, errCloudNotFound) {
		return nil
	}
	return err
}

func (p *aksCloudProvider) Kubeconfig(ctx context.Context, creds, cfg map[string]any, name string) (string, error) {
	clusterName := aksClusterName(cfg, name)
	apiVersion := config.Get("AKS_API_VERSION", "2024-02-01")
	path := "/subscriptions/" + url.PathEscape(text(creds["subscriptionId"])) +
		"/resourceGroups/" + url.PathEscape(cfgString(cfg, "resourceGroup")) +
		"/providers/Microsoft.ContainerService/managedClusters/" + url.PathEscape(clusterName) +
		"/listClusterUserCredential?api-version=" + apiVersion
	raw, err := p.request(ctx, creds, http.MethodPost, path, map[string]any{}, "获取 AKS 凭据")
	if err != nil {
		return "", err
	}
	parsed := parseJSONMap(raw)
	for _, item := range asList(parsed["kubeconfigs"]) {
		value := text(asMap(item)["value"])
		if value == "" {
			continue
		}
		if strings.Contains(value, "apiVersion:") {
			return value, nil
		}
		if decoded, decodeErr := base64.StdEncoding.DecodeString(value); decodeErr == nil && strings.Contains(string(decoded), "apiVersion:") {
			return string(decoded), nil
		}
		return value, nil
	}
	return "", errors.New("AKS 凭据响应缺少 kubeconfig")
}

func (p *aksCloudProvider) RenewsKubeconfig() bool { return false }

// ---------- EKS ----------

type eksCloudProvider struct{}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(data))
	return mac.Sum(nil)
}

func awsCanonicalQuery(values url.Values) string {
	if len(values) == 0 {
		return ""
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		vals := append([]string{}, values[key]...)
		sort.Strings(vals)
		for _, value := range vals {
			parts = append(parts, url.QueryEscape(key)+"="+url.QueryEscape(value))
		}
	}
	return strings.ReplaceAll(strings.Join(parts, "&"), "+", "%20")
}

func signAWSRequest(req *http.Request, accessKey, secretKey, sessionToken, region, service string, now time.Time) {
	now = now.UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	payloadHash := sha256Hex(nil)
	if req.Body != nil && req.ContentLength >= 0 {
		if raw, err := io.ReadAll(req.Body); err == nil {
			req.Body = io.NopCloser(bytes.NewReader(raw))
			payloadHash = sha256Hex(raw)
		}
	}
	req.Header.Set("X-Amz-Date", amzDate)
	if sessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", sessionToken)
	}
	host := req.URL.Host
	canonicalHeaders := "host:" + host + "\n"
	signedHeaders := "host"
	if contentType := req.Header.Get("Content-Type"); contentType != "" {
		canonicalHeaders += "content-type:" + strings.TrimSpace(contentType) + "\n"
		signedHeaders = "content-type;host"
	}
	canonicalHeaders += "x-amz-date:" + amzDate + "\n"
	signedHeaders += ";x-amz-date"
	if sessionToken != "" {
		canonicalHeaders += "x-amz-security-token:" + sessionToken + "\n"
		signedHeaders += ";x-amz-security-token"
	}
	canonicalRequest := strings.Join([]string{
		req.Method, req.URL.EscapedPath(), awsCanonicalQuery(req.URL.Query()),
		canonicalHeaders, signedHeaders, payloadHash,
	}, "\n")
	credentialScope := dateStamp + "/" + region + "/" + service + "/aws4_request"
	stringToSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + credentialScope + "\n" + sha256Hex([]byte(canonicalRequest))
	key := hmacSHA256([]byte("AWS4"+secretKey), dateStamp)
	key = hmacSHA256(key, region)
	key = hmacSHA256(key, service)
	key = hmacSHA256(key, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(key, stringToSign))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+accessKey+"/"+credentialScope+
		", SignedHeaders="+signedHeaders+", Signature="+signature)
}

func eksRegion(creds, cfg map[string]any) string {
	return mapString(cfg, "region", mapString(creds, "region", "us-east-1"))
}

func eksBaseURL(region string) string {
	if base := strings.TrimRight(strings.TrimSpace(config.Get("EKS_API_BASE_URL", "")), "/"); base != "" {
		return base
	}
	return "https://eks." + region + ".amazonaws.com"
}

func (p *eksCloudProvider) request(ctx context.Context, creds, cfg map[string]any, method, path string, body any, op string) ([]byte, error) {
	accessKey := text(creds["accessKey"])
	secretKey := text(creds["secretKey"])
	if accessKey == "" || secretKey == "" {
		return nil, errors.New("AWS 凭据缺少 accessKey/secretKey")
	}
	region := eksRegion(creds, cfg)
	var rawBody []byte
	if body != nil {
		var err error
		rawBody, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, eksBaseURL(region)+path, bytes.NewReader(rawBody))
	if err != nil {
		return nil, err
	}
	req.ContentLength = int64(len(rawBody))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	signAWSRequest(req, accessKey, secretKey, text(creds["sessionToken"]), region, "eks", time.Now())
	resp, err := cloudHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s失败: %v", op, err)
	}
	raw, readErr := readResponseBody(resp)
	if readErr != nil {
		return nil, fmt.Errorf("%s读取响应失败: %v", op, readErr)
	}
	if resp.StatusCode >= 300 {
		return raw, cloudError(op, resp, raw)
	}
	return raw, nil
}

func eksClusterName(cfg map[string]any, name string) string {
	return mapString(cfg, "name", name)
}

func parseEKSClusterState(cluster map[string]any, pools []map[string]any) hostedCloudState {
	state := hostedCloudState{Status: "Provisioning", Raw: cluster, NodePools: pools}
	switch strings.ToUpper(text(cluster["status"])) {
	case "ACTIVE":
		state.Status = "Active"
	case "CREATING":
		state.Status = "Creating"
	case "UPDATING":
		state.Status = "Updating"
	case "DELETING":
		state.Status = "Deleting"
	case "FAILED":
		state.Status = "Failed"
	}
	state.Version = text(cluster["version"])
	state.Endpoint = text(cluster["endpoint"])
	state.CAData = text(mapMap(cluster, "certificateAuthority")["data"])
	for _, pool := range pools {
		state.NodeCount += mapInt(pool, "count", 0)
	}
	return state
}

func (p *eksCloudProvider) nodeGroups(ctx context.Context, creds, cfg map[string]any, clusterName string) ([]map[string]any, error) {
	raw, err := p.request(ctx, creds, cfg, http.MethodGet, "/clusters/"+url.PathEscape(clusterName)+"/node-groups", nil, "读取 EKS 节点组")
	if err != nil {
		return nil, err
	}
	parsed := parseJSONMap(raw)
	pools := make([]map[string]any, 0)
	for _, item := range asList(parsed["nodegroups"]) {
		groupName := text(item)
		detailRaw, detailErr := p.request(ctx, creds, cfg, http.MethodGet, "/clusters/"+url.PathEscape(clusterName)+"/node-groups/"+url.PathEscape(groupName), nil, "读取 EKS 节点组详情")
		if detailErr != nil {
			if errors.Is(detailErr, errCloudNotFound) {
				continue
			}
			return nil, detailErr
		}
		detail := mapMap(parseJSONMap(detailRaw), "nodegroup")
		scaling := mapMap(detail, "scalingConfig")
		status := strings.ToLower(text(detail["status"]))
		if status == "" {
			status = "active"
		}
		pools = append(pools, map[string]any{
			"name": groupName, "count": mapInt(scaling, "desiredSize", 0),
			"min": mapInt(scaling, "minSize", 0), "max": mapInt(scaling, "maxSize", 0),
			"status": status, "version": text(detail["version"]),
		})
	}
	return pools, nil
}

func (p *eksCloudProvider) Create(ctx context.Context, creds, cfg map[string]any, name string, desired hostedCloudDesired) (hostedCloudState, error) {
	clusterName := eksClusterName(cfg, name)
	version := desired.Version
	if version == "" {
		version = cfgString(cfg, "kubernetesVersion", "version")
	}
	vpc := map[string]any{}
	if subnets := mapStrings(cfg, "subnets"); len(subnets) > 0 {
		vpc["subnetIds"] = subnets
	}
	if groups := mapStrings(cfg, "securityGroups"); len(groups) > 0 {
		vpc["securityGroupIds"] = groups
	}
	if value, ok := cfg["privateAccess"]; ok {
		vpc["endpointPrivateAccess"] = mapBool(cfg, "privateAccess", false)
		_ = value
	}
	if value, ok := cfg["publicAccess"]; ok {
		vpc["endpointPublicAccess"] = mapBool(cfg, "publicAccess", true)
		_ = value
	}
	if sources := mapStrings(cfg, "publicAccessSources"); len(sources) > 0 {
		vpc["publicAccessCidrs"] = sources
	}
	body := map[string]any{
		"name": clusterName, "version": version,
		"roleArn":            cfgString(cfg, "serviceRole", "roleArn"),
		"resourcesVpcConfig": vpc,
	}
	if logging := mapStrings(cfg, "loggingTypes"); len(logging) > 0 {
		types := make([]any, 0, len(logging))
		for _, item := range logging {
			types = append(types, map[string]any{"type": item, "enabled": true})
		}
		body["logging"] = map[string]any{"clusterLogging": []any{map[string]any{"types": types}}}
	}
	if mapBool(cfg, "secretsEncryption", false) && cfgString(cfg, "kmsKey") != "" {
		body["encryptionConfig"] = []any{map[string]any{
			"resources": []any{"secrets"}, "provider": map[string]any{"keyArn": cfgString(cfg, "kmsKey")},
		}}
	}
	if tags, ok := cfg["tags"].(map[string]any); ok && len(tags) > 0 {
		body["tags"] = tags
	}
	raw, err := p.request(ctx, creds, cfg, http.MethodPost, "/clusters", body, "创建 EKS 集群")
	if err != nil {
		return hostedCloudState{}, err
	}
	cluster := mapMap(parseJSONMap(raw), "cluster")
	if len(cluster) == 0 {
		return p.Get(ctx, creds, cfg, name)
	}
	state := parseEKSClusterState(cluster, nil)
	return state, nil
}

func (p *eksCloudProvider) Get(ctx context.Context, creds, cfg map[string]any, name string) (hostedCloudState, error) {
	clusterName := eksClusterName(cfg, name)
	raw, err := p.request(ctx, creds, cfg, http.MethodGet, "/clusters/"+url.PathEscape(clusterName), nil, "读取 EKS 集群")
	if err != nil {
		return hostedCloudState{}, err
	}
	cluster := mapMap(parseJSONMap(raw), "cluster")
	pools, poolErr := p.nodeGroups(ctx, creds, cfg, clusterName)
	if poolErr != nil && !errors.Is(poolErr, errCloudNotFound) {
		return hostedCloudState{}, poolErr
	}
	return parseEKSClusterState(cluster, pools), nil
}

func (p *eksCloudProvider) Update(ctx context.Context, creds, cfg map[string]any, name string, desired hostedCloudDesired) (hostedCloudState, error) {
	clusterName := eksClusterName(cfg, name)
	current, err := p.Get(ctx, creds, cfg, name)
	if err != nil && !errors.Is(err, errCloudNotFound) {
		return hostedCloudState{}, err
	}
	existing := map[string]map[string]any{}
	for _, item := range current.NodePools {
		pool := asMap(item)
		existing[text(pool["name"])] = pool
	}
	desiredNames := map[string]bool{}
	for _, pool := range desired.NodePools {
		poolName := text(pool["name"])
		desiredNames[poolName] = true
		rawPool := mapMap(pool, "raw")
		count := mapInt(pool, "count", 1)
		minSize := mapInt(pool, "min", count)
		maxSize := mapInt(pool, "max", count)
		scaling := map[string]any{"desiredSize": count, "minSize": minSize, "maxSize": maxSize}
		existingPool := existing[poolName]
		if existingPool == nil {
			body := map[string]any{
				"nodegroupName": poolName, "clusterName": clusterName, "scalingConfig": scaling,
				"subnets": mapStrings(cfg, "subnets"), "nodeRole": cfgString(cfg, "nodeRoleArn", "serviceRole"),
				"instanceTypes": []any{mapString(rawPool, "instanceType", "t3.medium")},
			}
			for _, key := range []string{"launchTemplate", "diskSize", "labels", "taints", "tags", "version", "userData", "nodeRoleArn"} {
				if value, ok := rawPool[key]; ok && value != nil {
					if key == "nodeRoleArn" {
						body["nodeRole"] = value
					} else {
						body[key] = value
					}
				}
			}
			if _, err := p.request(ctx, creds, cfg, http.MethodPost, "/clusters/"+url.PathEscape(clusterName)+"/node-groups", body, "创建 EKS 节点组"); err != nil {
				return hostedCloudState{}, err
			}
			continue
		}
		if mapInt(existingPool, "count", -1) != count || mapInt(existingPool, "min", -1) != minSize || mapInt(existingPool, "max", -1) != maxSize {
			body := map[string]any{"scalingConfig": scaling}
			if _, err := p.request(ctx, creds, cfg, http.MethodPost, "/clusters/"+url.PathEscape(clusterName)+"/node-groups/"+url.PathEscape(poolName)+"/update", body, "更新 EKS 节点组"); err != nil {
				return hostedCloudState{}, err
			}
		}
		if desired.Version != "" && text(existingPool["version"]) != desired.Version {
			if _, err := p.request(ctx, creds, cfg, http.MethodPost, "/clusters/"+url.PathEscape(clusterName)+"/node-groups/"+url.PathEscape(poolName)+"/update-version", map[string]any{"version": desired.Version}, "升级 EKS 节点组"); err != nil {
				return hostedCloudState{}, err
			}
		}
	}
	for poolName := range existing {
		if desiredNames[poolName] {
			continue
		}
		_, err := p.request(ctx, creds, cfg, http.MethodDelete, "/clusters/"+url.PathEscape(clusterName)+"/node-groups/"+url.PathEscape(poolName), nil, "删除 EKS 节点组")
		if err != nil && !errors.Is(err, errCloudNotFound) {
			return hostedCloudState{}, err
		}
	}
	if desired.Version != "" && current.Version != desired.Version {
		if _, err := p.request(ctx, creds, cfg, http.MethodPost, "/clusters/"+url.PathEscape(clusterName)+"/update-version", map[string]any{"version": desired.Version}, "升级 EKS 集群"); err != nil {
			return hostedCloudState{}, err
		}
	}
	return p.Get(ctx, creds, cfg, name)
}

func (p *eksCloudProvider) Delete(ctx context.Context, creds, cfg map[string]any, name string) error {
	clusterName := eksClusterName(cfg, name)
	raw, err := p.request(ctx, creds, cfg, http.MethodGet, "/clusters/"+url.PathEscape(clusterName)+"/node-groups", nil, "读取 EKS 节点组")
	if err == nil {
		for _, item := range asList(parseJSONMap(raw)["nodegroups"]) {
			groupName := text(item)
			_, delErr := p.request(ctx, creds, cfg, http.MethodDelete, "/clusters/"+url.PathEscape(clusterName)+"/node-groups/"+url.PathEscape(groupName), nil, "删除 EKS 节点组")
			if delErr != nil && !errors.Is(delErr, errCloudNotFound) {
				return delErr
			}
		}
	} else if !errors.Is(err, errCloudNotFound) {
		return err
	}
	_, err = p.request(ctx, creds, cfg, http.MethodDelete, "/clusters/"+url.PathEscape(clusterName), nil, "删除 EKS 集群")
	if errors.Is(err, errCloudNotFound) {
		return nil
	}
	return err
}

func eksBearerToken(accessKey, secretKey, sessionToken, region string, now time.Time) string {
	now = now.UTC()
	host := "sts." + region + ".amazonaws.com"
	values := url.Values{}
	values.Set("Action", "GetCallerIdentity")
	values.Set("Version", "2011-06-15")
	values.Set("X-Amz-Algorithm", "AWS4-HMAC-SHA256")
	values.Set("X-Amz-Credential", accessKey+"/"+now.Format("20060102")+"/"+region+"/sts/aws4_request")
	values.Set("X-Amz-Date", now.Format("20060102T150405Z"))
	values.Set("X-Amz-Expires", "60")
	values.Set("X-Amz-SignedHeaders", "host")
	if sessionToken != "" {
		values.Set("X-Amz-Security-Token", sessionToken)
	}
	canonicalRequest := strings.Join([]string{
		"GET", "/", awsCanonicalQuery(values), "host:" + host + "\n", "host", "UNSIGNED-PAYLOAD",
	}, "\n")
	scope := now.Format("20060102") + "/" + region + "/sts/aws4_request"
	stringToSign := "AWS4-HMAC-SHA256\n" + now.Format("20060102T150405Z") + "\n" + scope + "\n" + sha256Hex([]byte(canonicalRequest))
	key := hmacSHA256([]byte("AWS4"+secretKey), now.Format("20060102"))
	key = hmacSHA256(key, region)
	key = hmacSHA256(key, "sts")
	key = hmacSHA256(key, "aws4_request")
	values.Set("X-Amz-Signature", hex.EncodeToString(hmacSHA256(key, stringToSign)))
	presigned := "https://" + host + "/?" + awsCanonicalQuery(values)
	return "k8s-aws-v1." + base64.RawURLEncoding.EncodeToString([]byte(presigned))
}

func (p *eksCloudProvider) Kubeconfig(ctx context.Context, creds, cfg map[string]any, name string) (string, error) {
	clusterName := eksClusterName(cfg, name)
	state, err := p.Get(ctx, creds, cfg, name)
	if err != nil {
		return "", err
	}
	if state.Endpoint == "" || state.CAData == "" {
		return "", errors.New("EKS 集群缺少端点或 CA 数据")
	}
	region := eksRegion(creds, cfg)
	token := eksBearerToken(text(creds["accessKey"]), text(creds["secretKey"]), text(creds["sessionToken"]), region, time.Now())
	doc := map[string]any{
		"apiVersion": "v1", "kind": "Config",
		"clusters": []any{map[string]any{
			"name": clusterName, "cluster": map[string]any{"server": state.Endpoint, "certificate-authority-data": state.CAData},
		}},
		"contexts": []any{map[string]any{
			"name": clusterName, "context": map[string]any{"cluster": clusterName, "user": clusterName},
		}},
		"current-context": clusterName,
		"users": []any{map[string]any{
			"name": clusterName, "user": map[string]any{"token": token},
		}},
	}
	return toYAML(doc, 0), nil
}

func (p *eksCloudProvider) RenewsKubeconfig() bool { return true }

// ---------- GKE ----------

type gkeCloudProvider struct{}

func gkeServiceAccount(creds map[string]any) (string, string, string, error) {
	raw := text(creds["serviceAccount"])
	if raw == "" {
		return "", "", "", errors.New("GCP 凭据缺少 serviceAccount")
	}
	parsed := map[string]any{}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return "", "", "", errors.New("GCP serviceAccount 不是有效 JSON")
	}
	email := text(parsed["client_email"])
	key := text(parsed["private_key"])
	tokenURI := text(parsed["token_uri"])
	if email == "" || key == "" {
		return "", "", "", errors.New("GCP serviceAccount 缺少 client_email 或 private_key")
	}
	return email, key, tokenURI, nil
}

func gkeAccessToken(ctx context.Context, creds map[string]any) (string, error) {
	email, keyPEM, tokenURI, err := gkeServiceAccount(creds)
	if err != nil {
		return "", err
	}
	tokenURL := strings.TrimRight(config.Get("GKE_AUTH_BASE_URL", ""), "/")
	if tokenURL != "" {
		tokenURL += "/token"
	} else if tokenURI != "" {
		tokenURL = tokenURI
	} else {
		tokenURL = "https://oauth2.googleapis.com/token"
	}
	block, _ := pem.Decode([]byte(strings.ReplaceAll(keyPEM, `\n`, "\n")))
	if block == nil {
		return "", errors.New("GCP serviceAccount private_key 无效")
	}
	var privateKey *rsa.PrivateKey
	if parsed, parseErr := x509.ParsePKCS8PrivateKey(block.Bytes); parseErr == nil {
		if key, ok := parsed.(*rsa.PrivateKey); ok {
			privateKey = key
		}
	}
	if privateKey == nil {
		if key, parseErr := x509.ParsePKCS1PrivateKey(block.Bytes); parseErr == nil {
			privateKey = key
		}
	}
	if privateKey == nil {
		return "", errors.New("无法解析 GCP serviceAccount private_key")
	}
	now := time.Now().UTC()
	header := map[string]any{"alg": "RS256", "typ": "JWT"}
	claims := map[string]any{
		"iss": email, "scope": "https://www.googleapis.com/auth/cloud-platform",
		"aud": tokenURL, "iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	}
	headerRaw, _ := json.Marshal(header)
	claimsRaw, _ := json.Marshal(claims)
	signingInput := base64.RawURLEncoding.EncodeToString(headerRaw) + "." + base64.RawURLEncoding.EncodeToString(claimsRaw)
	digest := sha256.Sum256([]byte(signingInput))
	signature, signErr := rsa.SignPKCS1v15(rand.Reader, privateKey, crypto.SHA256, digest[:])
	if signErr != nil {
		return "", fmt.Errorf("GCP JWT 签名失败: %w", signErr)
	}
	assertion := signingInput + "." + base64.RawURLEncoding.EncodeToString(signature)
	form := url.Values{}
	form.Set("grant_type", "urn:ietf:params:oauth:grant-type:jwt-bearer")
	form.Set("assertion", assertion)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := cloudHTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("获取 GCP Token 失败: %v", err)
	}
	raw, err := readResponseBody(resp)
	if err != nil {
		return "", err
	}
	if resp.StatusCode >= 300 {
		return "", cloudError("获取 GCP Token", resp, raw)
	}
	token := text(parseJSONMap(raw)["access_token"])
	if token == "" {
		return "", errors.New("GCP Token 响应缺少 access_token")
	}
	return token, nil
}

func gkeProject(cfg map[string]any) string {
	return cfgString(cfg, "projectName", "project")
}

func gkeLocation(cfg map[string]any) string {
	return cfgString(cfg, "region", "zone", "location")
}

func gkeClusterName(cfg map[string]any, name string) string {
	return mapString(cfg, "name", name)
}

func (p *gkeCloudProvider) request(ctx context.Context, creds map[string]any, method, path string, body any, op string) ([]byte, error) {
	token, err := gkeAccessToken(ctx, creds)
	if err != nil {
		return nil, err
	}
	base := strings.TrimRight(config.Get("GKE_API_BASE_URL", "https://container.googleapis.com"), "/")
	raw, _, err := doCloudJSON(ctx, method, base+path, body, map[string]string{
		"Authorization": "Bearer " + token, "Accept": "application/json",
	}, op)
	return raw, err
}

func gkeClusterPath(cfg map[string]any, clusterName string) string {
	return "/v1/projects/" + url.PathEscape(gkeProject(cfg)) + "/locations/" + url.PathEscape(gkeLocation(cfg)) + "/clusters/" + url.PathEscape(clusterName)
}

func gkeNodePoolSpecs(pools []map[string]any, version string) []any {
	out := make([]any, 0, len(pools))
	for _, pool := range pools {
		raw := mapMap(pool, "raw")
		config := mapMap(raw, "config")
		if len(config) == 0 {
			config = map[string]any{}
			if machineType := mapString(raw, "machineType", ""); machineType != "" {
				config["machineType"] = machineType
			} else {
				config["machineType"] = "e2-medium"
			}
		}
		item := map[string]any{
			"name":             text(pool["name"]),
			"initialNodeCount": mapInt(pool, "count", mapInt(raw, "initialNodeCount", 1)),
			"config":           config,
		}
		if version != "" {
			item["version"] = version
		}
		autoScaling := mapMap(raw, "autoscaling")
		if mapBool(pool, "autoScaling", mapBool(autoScaling, "enabled", false)) {
			item["autoscaling"] = map[string]any{
				"enabled": true, "minNodeCount": mapInt(pool, "min", mapInt(autoScaling, "minNodeCount", 1)),
				"maxNodeCount": mapInt(pool, "max", mapInt(autoScaling, "maxNodeCount", max(1, mapInt(pool, "count", 1)))),
			}
		}
		out = append(out, item)
	}
	return out
}

func (p *gkeCloudProvider) Create(ctx context.Context, creds, cfg map[string]any, name string, desired hostedCloudDesired) (hostedCloudState, error) {
	clusterName := gkeClusterName(cfg, name)
	version := desired.Version
	if version == "" {
		version = cfgString(cfg, "masterVersion", "kubernetesVersion")
	}
	cluster := map[string]any{
		"name":                  clusterName,
		"initialClusterVersion": version,
		"nodePools":             gkeNodePoolSpecs(desired.NodePools, version),
	}
	for _, key := range []string{"network", "subnetwork", "ipAllocationPolicy", "privateClusterConfig", "masterAuthorizedNetworksConfig", "networkPolicy", "releaseChannel", "locations", "monitoringConfig", "authenticatorGroupsConfig", "databaseEncryption", "workloadIdentityConfig"} {
		if value, ok := cfg[key]; ok && value != nil {
			cluster[key] = value
		}
	}
	if enabled, ok := cfg["networkPolicyEnabled"]; ok {
		cluster["networkPolicy"] = map[string]any{"enabled": mapBool(map[string]any{"value": enabled}, "value", false)}
	}
	path := "/v1/projects/" + url.PathEscape(gkeProject(cfg)) + "/locations/" + url.PathEscape(gkeLocation(cfg)) + "/clusters"
	if _, err := p.request(ctx, creds, http.MethodPost, path, map[string]any{"cluster": cluster}, "创建 GKE 集群"); err != nil {
		return hostedCloudState{}, err
	}
	state, err := p.Get(ctx, creds, cfg, name)
	if errors.Is(err, errCloudNotFound) {
		return hostedCloudState{Status: "Creating"}, nil
	}
	return state, err
}

func parseGKEState(raw map[string]any) hostedCloudState {
	state := hostedCloudState{Status: "Provisioning", Raw: raw}
	switch strings.ToUpper(text(raw["status"])) {
	case "RUNNING":
		state.Status = "Active"
	case "PROVISIONING", "RECONCILING", "STOPPING":
		state.Status = "Creating"
	case "ERROR":
		state.Status = "Failed"
	case "DEGRADED":
		state.Status = "Active"
	}
	state.Version = text(raw["currentMasterVersion"])
	state.Endpoint = text(raw["endpoint"])
	if endpoint := state.Endpoint; endpoint != "" && !strings.HasPrefix(endpoint, "http") {
		state.Endpoint = "https://" + endpoint
	}
	state.CAData = text(mapMap(raw, "masterAuth")["clusterCaCertificate"])
	for _, item := range asList(raw["nodePools"]) {
		pool := asMap(item)
		count := mapInt(pool, "currentNodeCount", mapInt(pool, "initialNodeCount", 0))
		state.NodeCount += count
		autoScaling := mapMap(pool, "autoscaling")
		state.NodePools = append(state.NodePools, map[string]any{
			"name": text(pool["name"]), "count": count,
			"min": mapInt(autoScaling, "minNodeCount", 0), "max": mapInt(autoScaling, "maxNodeCount", 0),
			"status": strings.ToLower(text(pool["status"])), "version": text(pool["version"]),
		})
	}
	return state
}

func (p *gkeCloudProvider) Get(ctx context.Context, creds, cfg map[string]any, name string) (hostedCloudState, error) {
	raw, err := p.request(ctx, creds, http.MethodGet, gkeClusterPath(cfg, gkeClusterName(cfg, name)), nil, "读取 GKE 集群")
	if err != nil {
		return hostedCloudState{}, err
	}
	return parseGKEState(parseJSONMap(raw)), nil
}

func (p *gkeCloudProvider) Update(ctx context.Context, creds, cfg map[string]any, name string, desired hostedCloudDesired) (hostedCloudState, error) {
	clusterName := gkeClusterName(cfg, name)
	current, err := p.Get(ctx, creds, cfg, name)
	if err != nil && !errors.Is(err, errCloudNotFound) {
		return hostedCloudState{}, err
	}
	existing := map[string]map[string]any{}
	for _, item := range current.NodePools {
		pool := asMap(item)
		existing[text(pool["name"])] = pool
	}
	desiredNames := map[string]bool{}
	for _, pool := range desired.NodePools {
		poolName := text(pool["name"])
		desiredNames[poolName] = true
		rawPool := mapMap(pool, "raw")
		count := mapInt(pool, "count", 1)
		minCount := mapInt(pool, "min", count)
		maxCount := mapInt(pool, "max", count)
		autoScaling := mapBool(pool, "autoScaling", false)
		existingPool := existing[poolName]
		if existingPool == nil {
			config := mapMap(rawPool, "config")
			if len(config) == 0 {
				config = map[string]any{"machineType": mapString(rawPool, "machineType", "e2-medium")}
			}
			nodePool := map[string]any{
				"name": poolName, "initialNodeCount": count, "config": config,
				"autoscaling": map[string]any{"enabled": autoScaling, "minNodeCount": minCount, "maxNodeCount": maxCount},
			}
			if _, err := p.request(ctx, creds, http.MethodPost, gkeClusterPath(cfg, clusterName)+"/nodePools", map[string]any{"nodePool": nodePool}, "创建 GKE 节点池"); err != nil {
				return hostedCloudState{}, err
			}
			continue
		}
		if mapInt(existingPool, "count", -1) != count {
			path := gkeClusterPath(cfg, clusterName) + "/nodePools/" + url.PathEscape(poolName) + "/setSize"
			if _, err := p.request(ctx, creds, http.MethodPost, path, map[string]any{"nodeCount": count}, "调整 GKE 节点池"); err != nil {
				return hostedCloudState{}, err
			}
		}
		if mapBool(existingPool, "autoScaling", false) != autoScaling ||
			(autoScaling && (mapInt(existingPool, "min", -1) != minCount || mapInt(existingPool, "max", -1) != maxCount)) {
			path := gkeClusterPath(cfg, clusterName) + "/nodePools/" + url.PathEscape(poolName) + "/autoscaling"
			body := map[string]any{"autoscaling": map[string]any{
				"enabled": autoScaling, "minNodeCount": minCount, "maxNodeCount": maxCount,
			}}
			if _, err := p.request(ctx, creds, http.MethodPost, path, body, "更新 GKE 节点池自动伸缩"); err != nil {
				return hostedCloudState{}, err
			}
		}
	}
	for poolName := range existing {
		if desiredNames[poolName] {
			continue
		}
		_, err := p.request(ctx, creds, http.MethodDelete, gkeClusterPath(cfg, clusterName)+"/nodePools/"+url.PathEscape(poolName), nil, "删除 GKE 节点池")
		if err != nil && !errors.Is(err, errCloudNotFound) {
			return hostedCloudState{}, err
		}
	}
	if desired.Version != "" && current.Version != desired.Version {
		path := gkeClusterPath(cfg, clusterName) + "/upgradeMaster"
		if _, err := p.request(ctx, creds, http.MethodPost, path, map[string]any{"masterVersion": desired.Version}, "升级 GKE 集群"); err != nil {
			return hostedCloudState{}, err
		}
	}
	return p.Get(ctx, creds, cfg, name)
}

func (p *gkeCloudProvider) Delete(ctx context.Context, creds, cfg map[string]any, name string) error {
	_, err := p.request(ctx, creds, http.MethodDelete, gkeClusterPath(cfg, gkeClusterName(cfg, name)), nil, "删除 GKE 集群")
	if errors.Is(err, errCloudNotFound) {
		return nil
	}
	return err
}

func (p *gkeCloudProvider) Kubeconfig(ctx context.Context, creds, cfg map[string]any, name string) (string, error) {
	clusterName := gkeClusterName(cfg, name)
	state, err := p.Get(ctx, creds, cfg, name)
	if err != nil {
		return "", err
	}
	if state.Endpoint == "" || state.CAData == "" {
		return "", errors.New("GKE 集群缺少端点或 CA 数据")
	}
	token, err := gkeAccessToken(ctx, creds)
	if err != nil {
		return "", err
	}
	doc := map[string]any{
		"apiVersion": "v1", "kind": "Config",
		"clusters": []any{map[string]any{
			"name": clusterName, "cluster": map[string]any{"server": state.Endpoint, "certificate-authority-data": state.CAData},
		}},
		"contexts": []any{map[string]any{
			"name": clusterName, "context": map[string]any{"cluster": clusterName, "user": clusterName},
		}},
		"current-context": clusterName,
		"users": []any{map[string]any{
			"name": clusterName, "user": map[string]any{"token": token},
		}},
	}
	return toYAML(doc, 0), nil
}

func (p *gkeCloudProvider) RenewsKubeconfig() bool { return true }
