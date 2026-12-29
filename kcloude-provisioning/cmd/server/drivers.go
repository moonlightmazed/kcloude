package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/response"
)

var driverNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,62}$`)

func schemaField(name, label, fieldType string, required bool, defaultValue any, description string, options ...string) map[string]any {
	field := map[string]any{
		"name": name, "label": label, "type": fieldType,
		"required": required, "description": description,
	}
	if defaultValue != nil {
		field["default"] = defaultValue
	}
	if len(options) > 0 {
		field["options"] = options
	}
	return field
}

func builtinDriverSchemas() map[string][]map[string]any {
	return map[string][]map[string]any{
		"amazonec2": {
			schemaField("accessKey", "Access Key", "string", true, nil, "AWS Access Key"),
			schemaField("secretKey", "Secret Key", "password", true, nil, "AWS Secret Key"),
			schemaField("region", "Region", "select", true, "us-east-1", "AWS 区域", "us-east-1", "us-west-2", "ap-northeast-1", "ap-southeast-1", "eu-west-1"),
			schemaField("zone", "Availability Zone", "string", false, "a", "可用区后缀"),
			schemaField("vpcId", "VPC ID", "string", false, nil, "VPC 标识"),
			schemaField("subnetId", "Subnet ID", "string", false, nil, "子网标识"),
			schemaField("securityGroup", "Security Group", "string", false, nil, "安全组名称"),
			schemaField("ami", "AMI", "string", false, nil, "镜像 ID，留空使用默认"),
			schemaField("instanceType", "Instance Type", "string", true, "t3.medium", "实例规格"),
			schemaField("sshUser", "SSH User", "string", true, "ubuntu", "SSH 用户"),
			schemaField("sshKey", "SSH Key", "string", false, nil, "SSH 密钥名称"),
			schemaField("rootSize", "Root Disk Size", "int", false, 40, "根磁盘大小（GB）"),
		},
		"azure": {
			schemaField("clientId", "Client ID", "string", true, nil, "Azure 应用客户端 ID"),
			schemaField("clientSecret", "Client Secret", "password", true, nil, "Azure 应用客户端密钥"),
			schemaField("subscriptionId", "Subscription ID", "string", true, nil, "订阅 ID"),
			schemaField("tenantId", "Tenant ID", "string", true, nil, "租户 ID"),
			schemaField("location", "Location", "string", true, "eastus", "区域"),
			schemaField("resourceGroup", "Resource Group", "string", true, "rancher-rg", "资源组"),
			schemaField("image", "Image", "string", false, "canonical:ubuntu-24_04-lts:server:latest", "镜像"),
			schemaField("vmSize", "VM Size", "string", true, "Standard_D2s_v5", "虚拟机规格"),
		},
		"digitalocean": {
			schemaField("accessToken", "Access Token", "password", true, nil, "DigitalOcean Token"),
			schemaField("region", "Region", "select", true, "nyc3", "区域", "nyc3", "sfo3", "sgp1", "fra1"),
			schemaField("size", "Size", "string", true, "s-2vcpu-4gb", "实例规格"),
			schemaField("image", "Image", "string", true, "ubuntu-24-04-x64", "镜像"),
			schemaField("sshKey", "SSH Key", "string", false, nil, "SSH 密钥指纹"),
		},
		"gce": {
			schemaField("serviceAccount", "Service Account", "password", true, nil, "GCP Service Account JSON"),
			schemaField("project", "Project", "string", true, nil, "项目 ID"),
			schemaField("zone", "Zone", "string", true, "us-central1-a", "可用区"),
			schemaField("machineType", "Machine Type", "string", true, "e2-medium", "机器类型"),
			schemaField("image", "Image", "string", false, "ubuntu-os-cloud/ubuntu-2404-lts-amd64", "镜像"),
		},
		"linode": {
			schemaField("token", "Token", "password", true, nil, "Linode API Token"),
			schemaField("region", "Region", "string", true, "us-east", "区域"),
			schemaField("type", "Type", "string", true, "g6-standard-2", "实例规格"),
			schemaField("image", "Image", "string", true, "linode/ubuntu24.04", "镜像"),
		},
		"openstack": {
			schemaField("authUrl", "Auth URL", "string", true, nil, "Keystone 地址"),
			schemaField("username", "Username", "string", true, nil, "用户名"),
			schemaField("password", "Password", "password", true, nil, "密码"),
			schemaField("tenantName", "Tenant", "string", true, nil, "项目/租户"),
			schemaField("region", "Region", "string", false, nil, "区域"),
			schemaField("flavorName", "Flavor", "string", true, "m1.medium", "规格"),
			schemaField("imageName", "Image", "string", true, "ubuntu-24.04", "镜像"),
		},
		"packet": {
			schemaField("apiKey", "API Key", "password", true, nil, "Equinix Metal API Key"),
			schemaField("projectId", "Project ID", "string", true, nil, "项目 ID"),
			schemaField("facility", "Facility", "string", true, "ny5", "机房"),
			schemaField("plan", "Plan", "string", true, "c3.small.x86", "规格"),
			schemaField("os", "OS", "string", true, "ubuntu_24_04", "操作系统"),
		},
		"vmwarevsphere": {
			schemaField("vcenter", "vCenter", "string", true, nil, "vCenter 地址"),
			schemaField("username", "Username", "string", true, nil, "vCenter 用户名"),
			schemaField("password", "Password", "password", true, nil, "vCenter 密码"),
			schemaField("datacenter", "Datacenter", "string", true, nil, "数据中心"),
			schemaField("datastore", "Datastore", "string", true, nil, "数据存储"),
			schemaField("network", "Network", "string", true, nil, "网络"),
			schemaField("folder", "Folder", "string", false, nil, "虚拟机目录"),
			schemaField("template", "Template", "string", true, nil, "模板名称"),
		},
		"oci": {
			schemaField("tenancyOcid", "Tenancy OCID", "string", true, nil, "租户 OCID"),
			schemaField("userOcid", "User OCID", "string", true, nil, "用户 OCID"),
			schemaField("privateKey", "Private Key", "password", true, nil, "API 私钥"),
			schemaField("region", "Region", "string", true, "us-ashburn-1", "区域"),
			schemaField("compartmentOcid", "Compartment OCID", "string", true, nil, "隔离区 OCID"),
			schemaField("availabilityDomain", "Availability Domain", "string", true, nil, "可用域"),
			schemaField("shape", "Shape", "string", true, "VM.Standard.E4.Flex", "规格"),
			schemaField("imageId", "Image ID", "string", true, nil, "镜像 OCID"),
		},
		"nutanix": {
			schemaField("endpoint", "Endpoint", "string", true, nil, "Prism Central 地址"),
			schemaField("username", "Username", "string", true, nil, "用户名"),
			schemaField("password", "Password", "password", true, nil, "密码"),
			schemaField("cluster", "Cluster", "string", true, nil, "集群名称"),
			schemaField("imageName", "Image Name", "string", true, nil, "镜像名称"),
			schemaField("subnetName", "Subnet", "string", true, nil, "子网名称"),
		},
		"custom": {},
	}
}

func credentialOnlyFields(provider string) map[string]bool {
	provider = strings.ToLower(strings.TrimSpace(provider))
	switch provider {
	case "amazonec2":
		return map[string]bool{"accessKey": true, "secretKey": true}
	case "azure":
		return map[string]bool{"clientId": true, "clientSecret": true, "subscriptionId": true, "tenantId": true}
	case "digitalocean":
		return map[string]bool{"accessToken": true}
	case "gce":
		return map[string]bool{"serviceAccount": true}
	case "linode":
		return map[string]bool{"token": true}
	case "openstack":
		return map[string]bool{"authUrl": true, "username": true, "password": true, "tenantName": true}
	case "packet":
		return map[string]bool{"apiKey": true, "projectId": true}
	case "vmwarevsphere":
		return map[string]bool{"vcenter": true, "username": true, "password": true}
	case "oci":
		return map[string]bool{"tenancyOcid": true, "userOcid": true, "privateKey": true}
	case "nutanix":
		return map[string]bool{"endpoint": true, "username": true, "password": true}
	default:
		return map[string]bool{}
	}
}

func credentialRequiredFields(provider string) []string {
	provider = strings.ToLower(strings.TrimSpace(provider))
	switch provider {
	case "amazonec2":
		return []string{"accessKey", "secretKey"}
	case "azure":
		return []string{"clientId", "clientSecret", "subscriptionId", "tenantId"}
	case "digitalocean":
		return []string{"accessToken"}
	case "gce":
		return []string{"serviceAccount"}
	case "linode":
		return []string{"token"}
	case "openstack":
		return []string{"authUrl", "username", "password", "tenantName"}
	case "packet":
		return []string{"apiKey"}
	case "vmwarevsphere":
		return []string{"vcenter", "username", "password"}
	case "oci":
		return []string{"tenancyOcid", "userOcid", "privateKey"}
	case "nutanix":
		return []string{"endpoint", "username", "password"}
	default:
		return nil
	}
}

func builtinDriverDisplayNames() map[string]string {
	return map[string]string{
		"amazonec2": "Amazon EC2", "azure": "Microsoft Azure", "digitalocean": "DigitalOcean",
		"gce": "Google Compute Engine", "linode": "Linode", "openstack": "OpenStack",
		"packet": "Equinix Metal", "vmwarevsphere": "VMware vSphere", "oci": "Oracle Cloud",
		"nutanix": "Nutanix", "custom": "Custom",
	}
}

func builtinDriverSchema(name string) ([]any, bool) {
	schemas := builtinDriverSchemas()
	fields, ok := schemas[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return nil, false
	}
	out := make([]any, 0, len(fields))
	for _, field := range fields {
		out = append(out, field)
	}
	return out, true
}

func (a *provisioningApp) ensureBuiltinDrivers(ctx context.Context) error {
	names := builtinDriverDisplayNames()
	order := make([]string, 0, len(names))
	for name := range names {
		order = append(order, name)
	}
	sortStrings(order)
	for _, name := range order {
		if _, _, err := a.loadByName(ctx, "provisioning_node_drivers", name); err == nil {
			continue
		}
		fields, _ := builtinDriverSchema(name)
		record := map[string]any{
			"name": name, "displayName": names[name], "builtin": true, "active": true,
			"uiUrl": "", "whitelistDomains": []any{}, "schema": fields,
			"refreshedAt": nowRFC(), "lastError": "",
		}
		if _, err := a.insert(ctx, "provisioning_node_drivers", name, record); err != nil {
			return err
		}
	}
	return nil
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

func (a *provisioningApp) driverRecordByName(ctx context.Context, name string) (map[string]any, error) {
	_, data, err := a.loadByName(ctx, "provisioning_node_drivers", strings.ToLower(strings.TrimSpace(name)))
	if err != nil {
		return nil, err
	}
	return data, nil
}

func (a *provisioningApp) resolveDriverID(ctx context.Context, ref string) (uint64, map[string]any, error) {
	if id := asUint64(ref); id > 0 {
		data, err := a.loadByID(ctx, "provisioning_node_drivers", id)
		return id, data, err
	}
	id, data, err := a.loadByName(ctx, "provisioning_node_drivers", strings.ToLower(strings.TrimSpace(ref)))
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, errNotFound("节点驱动不存在")
	}
	return id, data, err
}

func (a *provisioningApp) listNodeDrivers(ctx context.Context, c *app.RequestContext) {
	rows, err := a.listRows(ctx, "provisioning_node_drivers", "")
	if err != nil {
		writeError(c, err)
		return
	}
	if strings.EqualFold(string(c.Query("active")), "true") {
		filtered := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			if mapBool(row, "active", false) {
				filtered = append(filtered, row)
			}
		}
		rows = filtered
	}
	sortedDriverRows(rows)
	response.List(c, rows, int64(len(rows)), 1, max(1, len(rows)))
}

func (a *provisioningApp) createNodeDriver(ctx context.Context, c *app.RequestContext) {
	body, err := decodeBody(c)
	if err != nil {
		writeError(c, err)
		return
	}
	name := strings.ToLower(strings.TrimSpace(text(body["name"])))
	if !driverNamePattern.MatchString(name) {
		writeError(c, errUnprocessable("驱动名称必须为 2-63 位小写字母、数字或连字符"))
		return
	}
	url := strings.TrimSpace(text(body["url"]))
	if url == "" {
		writeError(c, errUnprocessable("缺少驱动 URL"))
		return
	}
	if _, err := a.driverRecordByName(ctx, name); err == nil {
		writeError(c, errConflict("节点驱动 %s 已存在", name))
		return
	}
	record := map[string]any{
		"name": name, "displayName": mapString(body, "displayName", name), "builtin": false,
		"active": true, "url": url, "checksum": text(body["checksum"]),
		"uiUrl": text(body["uiUrl"]), "whitelistDomains": mapStrings(body, "whitelistDomains"),
		"binaryUrl": text(body["binaryUrl"]), "binaryChecksum": text(body["binaryChecksum"]),
		"schema": []any{}, "refreshedAt": "", "lastError": "",
	}
	id, err := a.insert(ctx, "provisioning_node_drivers", name, record)
	if err != nil {
		writeError(c, err)
		return
	}
	record["_id"] = id
	_ = a.refreshNodeDriver(ctx, id, record)
	response.Created(c, record)
}

func (a *provisioningApp) deleteNodeDriver(ctx context.Context, c *app.RequestContext) {
	id, record, err := a.resolveDriverID(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	if mapBool(record, "builtin", false) {
		writeError(c, errConflict("内置节点驱动不能删除，可停用"))
		return
	}
	if err := a.deleteRow(ctx, "provisioning_node_drivers", id); err != nil {
		writeError(c, err)
		return
	}
	response.OK(c, map[string]any{"deleted": true, "_id": id})
}

func (a *provisioningApp) nodeDriverAction(ctx context.Context, c *app.RequestContext) {
	id, record, err := a.resolveDriverID(ctx, string(c.Param("id")))
	if err != nil {
		writeError(c, err)
		return
	}
	action := string(c.Param("action"))
	switch action {
	case "activate", "deactivate":
		record["active"] = action == "activate"
		record["updatedAt"] = nowRFC()
		if err := a.update(ctx, "provisioning_node_drivers", id, text(record["name"]), record); err != nil {
			writeError(c, err)
			return
		}
		response.OK(c, record)
	case "refresh":
		if err := a.refreshNodeDriver(ctx, id, record); err != nil {
			record["lastError"] = err.Error()
			record["refreshedAt"] = nowRFC()
			_ = a.update(ctx, "provisioning_node_drivers", id, text(record["name"]), record)
			writeError(c, err)
			return
		}
		response.OK(c, record)
	default:
		writeError(c, errNotFound("不支持的操作: %s", action))
	}
}

func sha256Hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func verifyChecksum(expected string, raw []byte) error {
	expected = strings.TrimSpace(strings.TrimPrefix(strings.ToLower(expected), "sha256:"))
	if expected == "" {
		return nil
	}
	if sha256Hex(raw) != expected {
		return errors.New("驱动校验和不匹配")
	}
	return nil
}

func parseDriverSchemaPayload(raw []byte) ([]any, error) {
	var payload any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("驱动元数据不是有效 JSON: %w", err)
	}
	switch typed := payload.(type) {
	case []any:
		return typed, nil
	case map[string]any:
		if fields, ok := typed["fields"].([]any); ok {
			return fields, nil
		}
		if schema, ok := typed["schema"].(map[string]any); ok {
			if fields, ok := schema["fields"].([]any); ok {
				return fields, nil
			}
		}
		if schema, ok := typed["schema"].([]any); ok {
			return schema, nil
		}
	}
	return nil, errors.New("驱动元数据缺少 fields")
}

func (a *provisioningApp) refreshNodeDriver(ctx context.Context, id uint64, record map[string]any) error {
	name := text(record["name"])
	record["refreshedAt"] = nowRFC()
	if mapBool(record, "builtin", false) {
		fields, _ := builtinDriverSchema(name)
		record["schema"] = fields
		record["lastError"] = ""
		return a.update(ctx, "provisioning_node_drivers", id, name, record)
	}
	url := text(record["url"])
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return errBadRequest("驱动 URL 无效: %v", err)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return errBadRequest("下载驱动元数据失败: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return errBadRequest("下载驱动元数据失败: HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return errBadRequest("读取驱动元数据失败: %v", err)
	}
	if err := verifyChecksum(text(record["checksum"]), raw); err != nil {
		return errBadRequest("%s", err.Error())
	}
	fields, err := parseDriverSchemaPayload(raw)
	if err != nil {
		return errBadRequest("%s", err.Error())
	}
	record["schema"] = fields
	record["lastError"] = ""
	if binaryURL := text(record["binaryUrl"]); binaryURL != "" {
		binReq, err := http.NewRequestWithContext(ctx, http.MethodGet, binaryURL, nil)
		if err != nil {
			return errBadRequest("驱动二进制 URL 无效: %v", err)
		}
		binResp, err := client.Do(binReq)
		if err != nil {
			return errBadRequest("下载驱动二进制失败: %v", err)
		}
		defer binResp.Body.Close()
		if binResp.StatusCode >= 300 {
			return errBadRequest("下载驱动二进制失败: HTTP %d", binResp.StatusCode)
		}
		binRaw, err := io.ReadAll(io.LimitReader(binResp.Body, 64<<20))
		if err != nil {
			return errBadRequest("读取驱动二进制失败: %v", err)
		}
		if err := verifyChecksum(text(record["binaryChecksum"]), binRaw); err != nil {
			return errBadRequest("驱动二进制%s", err.Error())
		}
		dir := strings.TrimSpace(config.Get("PROVISIONING_DRIVER_DIR", "/tmp/kcloude-provisioning-drivers"))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return errBadRequest("创建驱动缓存目录失败: %v", err)
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, binRaw, 0o700); err != nil {
			return errBadRequest("保存驱动二进制失败: %v", err)
		}
		record["binaryPath"] = path
		record["binarySha256"] = sha256Hex(binRaw)
	}
	return a.update(ctx, "provisioning_node_drivers", id, name, record)
}

func (a *provisioningApp) machineConfigDriver(ctx context.Context, provider string) (map[string]any, error) {
	driver, err := a.driverRecordByName(ctx, provider)
	if err != nil {
		return nil, errUnprocessable("不支持的机器驱动 %s", provider)
	}
	if !mapBool(driver, "active", true) {
		return nil, errUnprocessable("节点驱动 %s 已停用", provider)
	}
	return driver, nil
}
