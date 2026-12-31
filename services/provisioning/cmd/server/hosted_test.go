package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestKontainerDriverBuiltinsAndPayloadParsing(t *testing.T) {
	for _, name := range []string{"aks", "eks", "gke"} {
		fields, ok := builtinKontainerDriverSchema(name)
		if !ok || len(fields) == 0 {
			t.Fatalf("缺少内置托管驱动 %s schema", name)
		}
	}
	fields, schema, err := parseKontainerDriverPayload([]byte(`{"fields":[{"name":"region","type":"string"}],"configSchema":{"type":"object"}}`))
	if err != nil || len(fields) != 1 || schema["type"] != "object" {
		t.Fatalf("parseKontainerDriverPayload = %v %v %v", fields, schema, err)
	}
	if _, _, err := parseKontainerDriverPayload([]byte(`{"foo":1}`)); err == nil {
		t.Fatal("缺少 fields/configSchema 应被拒绝")
	}
	if err := validateDriverURL("ftp://example.com/driver.json"); err == nil {
		t.Fatal("非 http(s) URL 应被拒绝")
	}
	if err := validateDriverURL("https://example.com/driver.json"); err != nil {
		t.Fatalf("合法 URL 被拒绝: %v", err)
	}
	if hostedCredentialProvider("aks") != "azure" || hostedCredentialProvider("eks") != "amazonec2" || hostedCredentialProvider("gke") != "gce" {
		t.Fatal("托管驱动与云凭据 provider 映射错误")
	}
}

func TestHostedConfigNormalizationHelpers(t *testing.T) {
	cfg := map[string]any{"nodePools": []any{map[string]any{"name": "system", "count": 2, "enableAutoScaling": true, "minCount": 1, "maxCount": 4}}}
	pools, err := normalizeHostedNodePools("aks", cfg, "demo")
	if err != nil || len(pools) != 1 {
		t.Fatalf("normalize AKS pools: %v %v", pools, err)
	}
	pool := asMap(pools[0])
	if mapInt(pool, "count", 0) != 2 || mapInt(pool, "min", 0) != 1 || mapInt(pool, "max", 0) != 4 || !mapBool(pool, "autoScaling", false) {
		t.Fatalf("AKS unified pool = %#v", pool)
	}
	if asMap(asList(cfg["nodePools"])[0])["vmSize"] != "Standard_DS2_v2" {
		t.Fatal("AKS 默认 vmSize 未填充")
	}

	eksCfg := map[string]any{"nodeGroups": []any{map[string]any{"name": "ng1", "desiredSize": 2, "minSize": 1, "maxSize": 3}}}
	eksPools, err := normalizeHostedNodePools("eks", eksCfg, "demo")
	if err != nil || len(eksPools) != 1 || mapInt(asMap(eksPools[0]), "count", 0) != 2 {
		t.Fatalf("normalize EKS pools: %v %v", eksPools, err)
	}
	if asMap(asList(eksCfg["nodeGroups"])[0])["instanceType"] != "t3.medium" {
		t.Fatal("EKS 默认 instanceType 未填充")
	}

	gkeCfg := map[string]any{"nodePools": []any{map[string]any{"name": "pool1", "initialNodeCount": 3, "autoscaling": map[string]any{"enabled": true, "minNodeCount": 1, "maxNodeCount": 5}}}}
	gkePools, err := normalizeHostedNodePools("gke", gkeCfg, "demo")
	if err != nil || len(gkePools) != 1 {
		t.Fatalf("normalize GKE pools: %v %v", gkePools, err)
	}
	gkePool := asMap(gkePools[0])
	if mapInt(gkePool, "count", 0) != 3 || mapInt(gkePool, "max", 0) != 5 || !mapBool(gkePool, "autoScaling", false) {
		t.Fatalf("GKE unified pool = %#v", gkePool)
	}
	if _, err := normalizeHostedNodePools("eks", map[string]any{"nodeGroups": []any{map[string]any{"name": "bad", "desiredSize": 5, "minSize": 1, "maxSize": 3}}}, "demo"); err == nil {
		t.Fatal("EKS 节点数越界应被拒绝")
	}
	if _, err := normalizeHostedNodePools("aks", map[string]any{"nodePools": []any{map[string]any{"name": "a"}, map[string]any{"name": "a"}}}, "demo"); err == nil {
		t.Fatal("重复节点池应被拒绝")
	}

	if hostedVersionFromConfig("aks", map[string]any{"kubernetesVersion": "1.30.0"}, map[string]any{}) != "1.30.0" {
		t.Fatal("AKS 版本读取错误")
	}
	if hostedVersionFromConfig("eks", map[string]any{}, map[string]any{"kubernetesVersion": "1.29"}) != "1.29" {
		t.Fatal("EKS 顶层版本优先错误")
	}
	cfgGKE := map[string]any{"masterVersion": "1.29.5-gke.1000"}
	setHostedConfigVersion("gke", cfgGKE, "1.30.0-gke.1")
	if cfgGKE["masterVersion"] != "1.30.0-gke.1" || cfgGKE["nodeVersion"] != "1.30.0-gke.1" {
		t.Fatalf("GKE 版本写入错误: %#v", cfgGKE)
	}
	if hostedRegion("aks", map[string]any{"resourceLocation": "eastus"}) != "eastus" || hostedRegion("eks", map[string]any{"region": "us-west-2"}) != "us-west-2" {
		t.Fatal("托管集群 region 解析错误")
	}
}

func TestHostedCloudStateAndHelpers(t *testing.T) {
	ready := hostedCloudState{Status: "Active", Version: "1.29.5", NodePools: []map[string]any{{"name": "p1", "count": 2, "status": "active"}}}
	if !hostedCloudReady(ready) {
		t.Fatal("Active 状态应为 ready")
	}
	if hostedCloudReady(hostedCloudState{Status: "Creating"}) {
		t.Fatal("Creating 不应 ready")
	}
	if hostedCloudReady(hostedCloudState{Status: "Active", NodePools: []map[string]any{{"status": "creating"}}}) {
		t.Fatal("节点池 Creating 不应 ready")
	}
	desired := []map[string]any{{"name": "p1", "count": 2}}
	if !hostedPoolsMatch(ready, desired) {
		t.Fatal("节点池数量应匹配")
	}
	desired[0]["count"] = 3
	if hostedPoolsMatch(ready, desired) {
		t.Fatal("节点池数量不一致应返回 false")
	}
	if !hostedDue("") || hostedDue(hostedNextRetry(time.Minute)) {
		t.Fatal("hostedDue 判断错误")
	}
	now := time.Now().UTC()
	token := eksBearerToken("AKIA-TEST", "secret", "", "us-east-1", now)
	if !strings.HasPrefix(token, "k8s-aws-v1.") {
		t.Fatalf("EKS token 前缀错误: %s", token)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(token, "k8s-aws-v1."))
	if err != nil || !strings.Contains(string(decoded), "Action=GetCallerIdentity") || !strings.Contains(string(decoded), "X-Amz-Signature=") {
		t.Fatalf("EKS token 内容错误: %s %v", decoded, err)
	}
	req, _ := http.NewRequest(http.MethodGet, "https://eks.us-east-1.amazonaws.com/clusters/demo", nil)
	signAWSRequest(req, "AKIA-TEST", "secret", "", "us-east-1", "eks", now)
	auth := req.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=AKIA-TEST/") || !strings.Contains(auth, "/eks/aws4_request") || req.Header.Get("X-Amz-Date") == "" {
		t.Fatalf("AWS SigV4 Authorization 头错误: %s", auth)
	}
}

type mockCloud struct {
	mu         sync.Mutex
	clusters   map[string]map[string]any
	nodeGroups map[string]map[string]map[string]any
	calls      []string
	failCreate bool
}

func newMockCloud() *mockCloud {
	return &mockCloud{clusters: map[string]map[string]any{}, nodeGroups: map[string]map[string]map[string]any{}}
}

func (m *mockCloud) record(call string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, call)
}

func (m *mockCloud) hasCall(prefix string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, call := range m.calls {
		if strings.HasPrefix(call, prefix) {
			return true
		}
	}
	return false
}

func (m *mockCloud) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	m.record(r.Method + " " + path)
	writeJSON := func(status int, payload any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(payload)
	}
	readBody := func() map[string]any {
		body := map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		return body
	}
	// Azure token
	if strings.HasPrefix(path, "/azure-auth/") {
		writeJSON(http.StatusOK, map[string]any{"access_token": "azure-token", "expires_in": 3600})
		return
	}
	if strings.HasPrefix(path, "/azure/") {
		if strings.Contains(path, "/listClusterUserCredential") {
			kubeconfig := "apiVersion: v1\nkind: Config\nclusters:\n- name: aks1\n"
			writeJSON(http.StatusOK, map[string]any{"kubeconfigs": []any{map[string]any{"name": "clusterUser", "value": base64.StdEncoding.EncodeToString([]byte(kubeconfig))}}})
			return
		}
		if strings.Contains(path, "/agentPools/") {
			body := readBody()
			props := mapMap(body, "properties")
			name := path[strings.LastIndex(path, "/")+1:]
			m.mu.Lock()
			if cluster := m.clusters["aks1"]; cluster != nil {
				for _, item := range asList(mapMap(cluster, "properties")["agentPoolProfiles"]) {
					pool := asMap(item)
					if text(pool["name"]) == name {
						for k, v := range props {
							pool[k] = v
						}
					}
				}
			}
			m.mu.Unlock()
			writeJSON(http.StatusOK, map[string]any{})
			return
		}
		if strings.HasSuffix(path, "/managedClusters/aks1") {
			switch r.Method {
			case http.MethodPut:
				body := readBody()
				props := mapMap(body, "properties")
				m.mu.Lock()
				fail := m.failCreate
				cluster := m.clusters["aks1"]
				if cluster == nil {
					cluster = map[string]any{"location": text(body["location"]), "properties": map[string]any{"provisioningState": "Succeeded", "kubernetesVersion": text(props["kubernetesVersion"]), "fqdn": "aks1.hcp.eastus.azmk8s.io", "agentPoolProfiles": []any{}}}
					m.clusters["aks1"] = cluster
				}
				clusterProps := mapMap(cluster, "properties")
				if version := text(props["kubernetesVersion"]); version != "" {
					clusterProps["kubernetesVersion"] = version
				}
				if pools, ok := props["agentPoolProfiles"]; ok {
					clusterProps["agentPoolProfiles"] = pools
				}
				m.mu.Unlock()
				if fail {
					writeJSON(http.StatusInternalServerError, map[string]any{"error": "create failed"})
					return
				}
				writeJSON(http.StatusCreated, cluster)
			case http.MethodGet:
				m.mu.Lock()
				cluster := m.clusters["aks1"]
				m.mu.Unlock()
				if cluster == nil {
					writeJSON(http.StatusNotFound, map[string]any{"error": "not found"})
					return
				}
				writeJSON(http.StatusOK, cluster)
			case http.MethodDelete:
				m.mu.Lock()
				delete(m.clusters, "aks1")
				m.mu.Unlock()
				writeJSON(http.StatusOK, map[string]any{})
			}
			return
		}
	}
	if strings.HasPrefix(path, "/eks") {
		rest := strings.TrimPrefix(path, "/eks")
		if rest == "/clusters" && r.Method == http.MethodPost {
			body := readBody()
			name := text(body["name"])
			m.mu.Lock()
			fail := m.failCreate
			if !fail {
				m.clusters["eks/"+name] = map[string]any{"name": name, "status": "ACTIVE", "version": text(body["version"]), "endpoint": "https://eks1.example.com", "certificateAuthority": map[string]any{"data": "Q0E="}}
			}
			m.mu.Unlock()
			if fail {
				writeJSON(http.StatusInternalServerError, map[string]any{"message": "create failed"})
				return
			}
			writeJSON(http.StatusOK, map[string]any{"cluster": m.clusters["eks/"+name]})
			return
		}
		if strings.HasPrefix(rest, "/clusters/") {
			parts := strings.Split(strings.Trim(rest, "/"), "/")
			name := parts[1]
			if len(parts) == 2 {
				switch r.Method {
				case http.MethodGet:
					m.mu.Lock()
					cluster := m.clusters["eks/"+name]
					m.mu.Unlock()
					if cluster == nil {
						writeJSON(http.StatusNotFound, map[string]any{"message": "not found"})
						return
					}
					writeJSON(http.StatusOK, map[string]any{"cluster": cluster})
				case http.MethodDelete:
					m.mu.Lock()
					delete(m.clusters, "eks/"+name)
					delete(m.nodeGroups, name)
					m.mu.Unlock()
					writeJSON(http.StatusOK, map[string]any{})
				}
				return
			}
			if len(parts) == 3 && parts[2] == "node-groups" {
				switch r.Method {
				case http.MethodGet:
					m.mu.Lock()
					names := []any{}
					for group := range m.nodeGroups[name] {
						names = append(names, group)
					}
					m.mu.Unlock()
					writeJSON(http.StatusOK, map[string]any{"nodegroups": names})
				case http.MethodPost:
					body := readBody()
					groupName := text(body["nodegroupName"])
					m.mu.Lock()
					if m.nodeGroups[name] == nil {
						m.nodeGroups[name] = map[string]map[string]any{}
					}
					m.nodeGroups[name][groupName] = map[string]any{"nodegroupName": groupName, "status": "ACTIVE", "scalingConfig": mapMap(body, "scalingConfig"), "version": text(m.clusters["eks/"+name]["version"])}
					m.mu.Unlock()
					writeJSON(http.StatusOK, map[string]any{"nodegroup": m.nodeGroups[name][groupName]})
				}
				return
			}
			if len(parts) == 4 && parts[2] == "node-groups" {
				groupName := parts[3]
				m.mu.Lock()
				group := m.nodeGroups[name][groupName]
				m.mu.Unlock()
				if r.Method == http.MethodDelete {
					m.mu.Lock()
					delete(m.nodeGroups[name], groupName)
					m.mu.Unlock()
					writeJSON(http.StatusOK, map[string]any{})
					return
				}
				if group == nil {
					writeJSON(http.StatusNotFound, map[string]any{"message": "not found"})
					return
				}
				writeJSON(http.StatusOK, map[string]any{"nodegroup": group})
				return
			}
			if len(parts) == 5 && parts[2] == "node-groups" {
				groupName := parts[3]
				action := parts[4]
				body := readBody()
				m.mu.Lock()
				group := m.nodeGroups[name][groupName]
				if group != nil {
					switch action {
					case "update":
						group["scalingConfig"] = mapMap(body, "scalingConfig")
					case "update-version":
						group["version"] = text(body["version"])
					}
				}
				m.mu.Unlock()
				writeJSON(http.StatusOK, map[string]any{"nodegroup": group})
				return
			}
			if len(parts) == 3 && parts[2] == "update-version" {
				body := readBody()
				m.mu.Lock()
				if cluster := m.clusters["eks/"+name]; cluster != nil {
					cluster["version"] = text(body["version"])
				}
				m.mu.Unlock()
				writeJSON(http.StatusOK, map[string]any{"update": map[string]any{"status": "InProgress"}})
				return
			}
		}
	}
	if strings.HasPrefix(path, "/gke-auth/") {
		writeJSON(http.StatusOK, map[string]any{"access_token": "gke-token", "expires_in": 3600})
		return
	}
	if strings.HasPrefix(path, "/gke/v1/projects/") {
		parts := strings.Split(strings.TrimPrefix(path, "/gke/v1/projects/"), "/")
		clusterName := ""
		if len(parts) >= 5 && parts[3] == "clusters" {
			clusterName = parts[4]
		}
		if len(parts) == 4 && parts[3] == "clusters" && r.Method == http.MethodPost {
			body := readBody()
			cluster := copyMap(mapMap(body, "cluster"))
			name := text(cluster["name"])
			cluster["status"] = "RUNNING"
			cluster["endpoint"] = "10.0.0.1"
			cluster["masterAuth"] = map[string]any{"clusterCaCertificate": "Q0E="}
			cluster["currentMasterVersion"] = text(cluster["initialClusterVersion"])
			pools := []any{}
			for _, item := range asList(cluster["nodePools"]) {
				pool := copyMap(asMap(item))
				pool["status"] = "RUNNING"
				pool["currentNodeCount"] = mapInt(pool, "initialNodeCount", 1)
				pool["version"] = text(cluster["initialClusterVersion"])
				pools = append(pools, pool)
			}
			cluster["nodePools"] = pools
			m.mu.Lock()
			fail := m.failCreate
			if !fail {
				m.clusters["gke/"+name] = cluster
			}
			m.mu.Unlock()
			if fail {
				writeJSON(http.StatusInternalServerError, map[string]any{"error": "create failed"})
				return
			}
			writeJSON(http.StatusOK, map[string]any{"name": "operation-1", "status": "DONE"})
			return
		}
		if len(parts) == 5 && parts[3] == "clusters" {
			switch r.Method {
			case http.MethodGet:
				m.mu.Lock()
				cluster := m.clusters["gke/"+clusterName]
				m.mu.Unlock()
				if cluster == nil {
					writeJSON(http.StatusNotFound, map[string]any{"error": "not found"})
					return
				}
				writeJSON(http.StatusOK, cluster)
			case http.MethodDelete:
				m.mu.Lock()
				delete(m.clusters, "gke/"+clusterName)
				m.mu.Unlock()
				writeJSON(http.StatusOK, map[string]any{})
			}
			return
		}
		if len(parts) >= 6 && parts[3] == "clusters" && parts[5] == "upgradeMaster" {
			body := readBody()
			m.mu.Lock()
			if cluster := m.clusters["gke/"+clusterName]; cluster != nil {
				cluster["currentMasterVersion"] = text(body["masterVersion"])
			}
			m.mu.Unlock()
			writeJSON(http.StatusOK, map[string]any{"status": "DONE"})
			return
		}
		if len(parts) >= 6 && parts[3] == "clusters" && parts[5] == "nodePools" {
			m.mu.Lock()
			cluster := m.clusters["gke/"+clusterName]
			m.mu.Unlock()
			if cluster == nil {
				writeJSON(http.StatusNotFound, map[string]any{"error": "not found"})
				return
			}
			if len(parts) == 6 && r.Method == http.MethodPost {
				body := readBody()
				pool := copyMap(mapMap(body, "nodePool"))
				pool["status"] = "RUNNING"
				pool["currentNodeCount"] = mapInt(pool, "initialNodeCount", 1)
				m.mu.Lock()
				pools := asList(cluster["nodePools"])
				pools = append(pools, pool)
				cluster["nodePools"] = pools
				m.mu.Unlock()
				writeJSON(http.StatusOK, map[string]any{"status": "DONE"})
				return
			}
			if len(parts) == 7 && r.Method == http.MethodDelete {
				poolName := parts[6]
				m.mu.Lock()
				kept := []any{}
				for _, item := range asList(cluster["nodePools"]) {
					if text(asMap(item)["name"]) != poolName {
						kept = append(kept, item)
					}
				}
				cluster["nodePools"] = kept
				m.mu.Unlock()
				writeJSON(http.StatusOK, map[string]any{"status": "DONE"})
				return
			}
			if len(parts) == 8 {
				poolName := parts[6]
				action := parts[7]
				body := readBody()
				m.mu.Lock()
				for _, item := range asList(cluster["nodePools"]) {
					pool := asMap(item)
					if text(pool["name"]) == poolName {
						if action == "setSize" {
							pool["currentNodeCount"] = mapInt(body, "nodeCount", 1)
							pool["initialNodeCount"] = mapInt(body, "nodeCount", 1)
						}
						if action == "autoscaling" {
							pool["autoscaling"] = mapMap(body, "autoscaling")
						}
					}
				}
				m.mu.Unlock()
				writeJSON(http.StatusOK, map[string]any{"status": "DONE"})
				return
			}
		}
	}
	writeJSON(http.StatusNotFound, map[string]any{"error": fmt.Sprintf("unhandled %s %s", r.Method, path)})
}

func testGKEServiceAccount(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA key: %v", err)
	}
	der := x509.MarshalPKCS1PrivateKey(key)
	pemText := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: der}))
	payload, _ := json.Marshal(map[string]any{
		"client_email": "p9@example.iam.gserviceaccount.com",
		"private_key":  pemText,
		"token_uri":    "http://127.0.0.1/token",
	})
	return string(payload)
}

func TestHostedCloudProvidersWithMockAPI(t *testing.T) {
	mock := newMockCloud()
	server := httptest.NewServer(mock)
	defer server.Close()
	t.Setenv("AZURE_AUTH_BASE_URL", server.URL+"/azure-auth")
	t.Setenv("AKS_API_BASE_URL", server.URL+"/azure")
	t.Setenv("EKS_API_BASE_URL", server.URL+"/eks")
	t.Setenv("GKE_AUTH_BASE_URL", server.URL+"/gke-auth")
	t.Setenv("GKE_API_BASE_URL", server.URL+"/gke")
	ctx := context.Background()

	aks, err := newHostedCloudProvider("aks")
	if err != nil {
		t.Fatal(err)
	}
	azureCreds := map[string]any{"clientId": "cid", "clientSecret": "secret", "subscriptionId": "sub1", "tenantId": "tenant1"}
	aksCfg := map[string]any{"name": "aks1", "resourceGroup": "rg1", "resourceLocation": "eastus", "dnsPrefix": "aks1"}
	aksDesired := hostedCloudDesired{Version: "1.29.5", NodePools: []map[string]any{{"name": "system", "count": 1, "min": 1, "max": 1, "autoScaling": false, "raw": map[string]any{"vmSize": "Standard_D2s_v5", "mode": "System"}}}}
	state, err := aks.Create(ctx, azureCreds, aksCfg, "aks1", aksDesired)
	if err != nil || state.Status != "Active" || state.Version != "1.29.5" || !strings.Contains(state.Endpoint, "aks1") {
		t.Fatalf("AKS Create = %#v err=%v", state, err)
	}
	kubeconfig, err := aks.Kubeconfig(ctx, azureCreds, aksCfg, "aks1")
	if err != nil || !strings.Contains(kubeconfig, "apiVersion: v1") {
		t.Fatalf("AKS Kubeconfig = %q err=%v", kubeconfig, err)
	}
	aksDesired.Version = "1.30.0"
	aksDesired.NodePools[0]["count"] = 2
	state, err = aks.Update(ctx, azureCreds, aksCfg, "aks1", aksDesired)
	if err != nil || state.Version != "1.30.0" || mapInt(asMap(state.NodePools[0]), "count", 0) != 2 {
		t.Fatalf("AKS Update = %#v err=%v", state, err)
	}
	if err := aks.Delete(ctx, azureCreds, aksCfg, "aks1"); err != nil {
		t.Fatalf("AKS Delete: %v", err)
	}
	if _, err := aks.Get(ctx, azureCreds, aksCfg, "aks1"); err == nil {
		t.Fatal("AKS 删除后 Get 应返回 NotFound")
	}
	if !mock.hasCall("POST /azure-auth/tenant1/oauth2/v2.0/token") || !mock.hasCall("PUT /azure/subscriptions/sub1/resourceGroups/rg1/providers/Microsoft.ContainerService/managedClusters/aks1/agentPools/system") {
		t.Fatalf("AKS 未调用预期端点: %v", mock.calls)
	}

	eks, err := newHostedCloudProvider("eks")
	if err != nil {
		t.Fatal(err)
	}
	awsCreds := map[string]any{"accessKey": "AKIA-TEST", "secretKey": "secret", "region": "us-east-1"}
	eksCfg := map[string]any{"name": "eks1", "region": "us-east-1", "serviceRole": "arn:aws:iam::1:role/eks"}
	eksDesired := hostedCloudDesired{Version: "1.29", NodePools: []map[string]any{{"name": "ng1", "count": 1, "min": 1, "max": 1, "raw": map[string]any{"instanceType": "t3.medium"}}}}
	state, err = eks.Create(ctx, awsCreds, eksCfg, "eks1", eksDesired)
	if err != nil || state.Status != "Active" || state.Version != "1.29" {
		t.Fatalf("EKS Create = %#v err=%v", state, err)
	}
	state, err = eks.Update(ctx, awsCreds, eksCfg, "eks1", eksDesired)
	if err != nil || len(state.NodePools) != 1 || mapInt(asMap(state.NodePools[0]), "count", 0) != 1 {
		t.Fatalf("EKS Update ensure nodegroup = %#v err=%v", state, err)
	}
	kubeconfig, err = eks.Kubeconfig(ctx, awsCreds, eksCfg, "eks1")
	if err != nil || !strings.Contains(kubeconfig, "k8s-aws-v1.") || !strings.Contains(kubeconfig, "certificate-authority-data") {
		t.Fatalf("EKS Kubeconfig = %q err=%v", kubeconfig, err)
	}
	eksDesired.Version = "1.30"
	eksDesired.NodePools[0]["count"] = 2
	state, err = eks.Update(ctx, awsCreds, eksCfg, "eks1", eksDesired)
	if err != nil || state.Version != "1.30" || mapInt(asMap(state.NodePools[0]), "count", 0) != 2 {
		t.Fatalf("EKS Update scale/upgrade = %#v err=%v", state, err)
	}
	if err := eks.Delete(ctx, awsCreds, eksCfg, "eks1"); err != nil {
		t.Fatalf("EKS Delete: %v", err)
	}
	if !mock.hasCall("POST /eks/clusters/eks1/node-groups") || !mock.hasCall("POST /eks/clusters/eks1/update-version") {
		t.Fatalf("EKS 未调用预期端点: %v", mock.calls)
	}

	gke, err := newHostedCloudProvider("gke")
	if err != nil {
		t.Fatal(err)
	}
	gceCreds := map[string]any{"serviceAccount": testGKEServiceAccount(t)}
	gkeCfg := map[string]any{"name": "gke1", "projectName": "p1", "region": "us-central1"}
	gkeDesired := hostedCloudDesired{Version: "1.29.5-gke.1000", NodePools: []map[string]any{{"name": "pool1", "count": 1, "min": 1, "max": 1, "raw": map[string]any{"config": map[string]any{"machineType": "e2-medium"}}}}}
	state, err = gke.Create(ctx, gceCreds, gkeCfg, "gke1", gkeDesired)
	if err != nil || state.Status != "Active" || state.Version != "1.29.5-gke.1000" {
		t.Fatalf("GKE Create = %#v err=%v", state, err)
	}
	kubeconfig, err = gke.Kubeconfig(ctx, gceCreds, gkeCfg, "gke1")
	if err != nil || !strings.Contains(kubeconfig, "token: gke-token") || !strings.Contains(kubeconfig, "certificate-authority-data") {
		t.Fatalf("GKE Kubeconfig = %q err=%v", kubeconfig, err)
	}
	gkeDesired.Version = "1.30.0-gke.1"
	gkeDesired.NodePools[0]["count"] = 2
	state, err = gke.Update(ctx, gceCreds, gkeCfg, "gke1", gkeDesired)
	if err != nil || state.Version != "1.30.0-gke.1" || mapInt(asMap(state.NodePools[0]), "count", 0) != 2 {
		t.Fatalf("GKE Update = %#v err=%v", state, err)
	}
	if err := gke.Delete(ctx, gceCreds, gkeCfg, "gke1"); err != nil {
		t.Fatalf("GKE Delete: %v", err)
	}
	if !mock.hasCall("POST /gke-auth/token") || !mock.hasCall("POST /gke/v1/projects/p1/locations/us-central1/clusters/gke1/nodePools/pool1/setSize") {
		t.Fatalf("GKE 未调用预期端点: %v", mock.calls)
	}
}

func TestHostedCloudProviderErrors(t *testing.T) {
	mock := newMockCloud()
	mock.failCreate = true
	server := httptest.NewServer(mock)
	defer server.Close()
	t.Setenv("AZURE_AUTH_BASE_URL", server.URL+"/azure-auth")
	t.Setenv("AKS_API_BASE_URL", server.URL+"/azure")
	aks, _ := newHostedCloudProvider("aks")
	_, err := aks.Create(context.Background(), map[string]any{"clientId": "c", "clientSecret": "s", "subscriptionId": "sub", "tenantId": "t"},
		map[string]any{"name": "aks1", "resourceGroup": "rg", "resourceLocation": "eastus"},
		"aks1", hostedCloudDesired{Version: "1.29.5", NodePools: []map[string]any{{"name": "p", "count": 1}}})
	if err == nil || !strings.Contains(err.Error(), "创建 AKS 集群失败") {
		t.Fatalf("云 API 失败应返回错误: %v", err)
	}
	if _, err := newHostedCloudProvider("unknown"); err == nil {
		t.Fatal("未知托管驱动应报错")
	}
	gke, _ := newHostedCloudProvider("gke")
	if _, err := gke.Get(context.Background(), map[string]any{"serviceAccount": "{bad"}, map[string]any{"name": "g", "projectName": "p", "zone": "z"}, "g"); err == nil {
		t.Fatal("无效 GCP serviceAccount 应报错")
	}
}
