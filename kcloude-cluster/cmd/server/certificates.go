package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"kcloude/kcloude-common/config"
	"kcloude/kcloude-common/crud"
	kubeclient "kcloude/kcloude-common/k8s"
	"kcloude/kcloude-common/logger"
	"kcloude/kcloude-common/middleware"
	"kcloude/kcloude-common/response"
)

type certificateInfo struct {
	Cluster       string   `json:"cluster,omitempty"`
	Namespace     string   `json:"namespace"`
	Name          string   `json:"name"`
	CommonName    string   `json:"commonName"`
	SANs          []string `json:"sans"`
	ExpiresAt     string   `json:"expiresAt"`
	DaysRemaining int      `json:"daysRemaining"`
	Algorithm     string   `json:"algorithm"`
	Issuer        string   `json:"issuer"`
	SelfSigned    bool     `json:"selfSigned"`
}

func loadClusterRecordByRef(ctx context.Context, conn *sql.DB, ref string) (map[string]any, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, sql.ErrNoRows
	}
	var raw []byte
	var err error
	if id, parseErr := strconv.ParseUint(ref, 10, 64); parseErr == nil {
		err = conn.QueryRowContext(ctx, "SELECT data FROM `cluster_clusters` WHERE id = ?", id).Scan(&raw)
	} else {
		err = conn.QueryRowContext(ctx, "SELECT data FROM `cluster_clusters` WHERE name = ? ORDER BY id LIMIT 1", ref).Scan(&raw)
	}
	if err != nil {
		return nil, err
	}
	data := map[string]any{}
	if err := json.Unmarshal(raw, &data); err != nil {
		return nil, err
	}
	return data, nil
}

func parseCertificateSecret(namespace, name string, certPEM []byte, now time.Time) []certificateInfo {
	out := make([]certificateInfo, 0)
	rest := certPEM
	for {
		block, remaining := pem.Decode(rest)
		if block == nil {
			break
		}
		rest = remaining
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			continue
		}
		sans := append([]string{}, cert.DNSNames...)
		for _, ip := range cert.IPAddresses {
			sans = append(sans, ip.String())
		}
		days := int(cert.NotAfter.Sub(now).Hours() / 24)
		if days < 0 {
			days = 0
		}
		selfSigned := len(cert.RawIssuer) > 0 && len(cert.RawSubject) > 0 && string(cert.RawIssuer) == string(cert.RawSubject)
		out = append(out, certificateInfo{
			Namespace: namespace, Name: name, CommonName: cert.Subject.CommonName,
			SANs: sans, ExpiresAt: cert.NotAfter.UTC().Format(time.RFC3339), DaysRemaining: days,
			Algorithm: cert.SignatureAlgorithm.String(), Issuer: cert.Issuer.CommonName, SelfSigned: selfSigned,
		})
	}
	return out
}

func listClusterCertificates(ctx context.Context, cluster, namespace string, expiringInDays int) ([]certificateInfo, error) {
	clients, err := kubeclient.ClientsForCluster(ctx, cluster)
	if err != nil {
		return nil, err
	}
	secrets, err := clients.Kube.CoreV1().Secrets(namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	now := time.Now()
	out := make([]certificateInfo, 0)
	for _, secret := range secrets.Items {
		if secret.Type != "kubernetes.io/tls" {
			continue
		}
		certPEM := secret.Data["tls.crt"]
		if len(certPEM) == 0 {
			continue
		}
		for _, info := range parseCertificateSecret(secret.Namespace, secret.Name, certPEM, now) {
			if expiringInDays > 0 && info.DaysRemaining > expiringInDays {
				continue
			}
			info.Cluster = cluster
			out = append(out, info)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ExpiresAt == out[j].ExpiresAt {
			return out[i].Namespace+"/"+out[i].Name < out[j].Namespace+"/"+out[j].Name
		}
		return out[i].ExpiresAt < out[j].ExpiresAt
	})
	return out, nil
}

func clusterCertificatesHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		ref := strings.TrimSpace(string(c.Param("id")))
		record, err := loadClusterRecordByRef(ctx, conn, ref)
		if err == sql.ErrNoRows {
			response.Fail(c, http.StatusNotFound, "集群不存在")
			return
		}
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取集群失败")
			return
		}
		cluster := targetName(record["name"])
		namespace := strings.TrimSpace(string(c.Query("namespace")))
		expiring := 0
		if raw := strings.TrimSpace(string(c.Query("expiringInDays"))); raw != "" {
			if value, parseErr := strconv.Atoi(raw); parseErr == nil && value > 0 {
				expiring = value
			}
		}
		items, err := listClusterCertificates(ctx, cluster, namespace, expiring)
		if err != nil {
			response.Fail(c, http.StatusBadGateway, "读取集群证书失败: "+err.Error())
			return
		}
		response.OK(c, items)
	}
}

func globalCertificatesHandler(conn *sql.DB) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		expiring := 0
		if raw := strings.TrimSpace(string(c.Query("expiringInDays"))); raw != "" {
			if value, parseErr := strconv.Atoi(raw); parseErr == nil && value > 0 {
				expiring = value
			}
		}
		rows, err := conn.QueryContext(ctx, "SELECT data FROM `cluster_clusters` ORDER BY id")
		if err != nil {
			response.Fail(c, http.StatusInternalServerError, "读取集群列表失败")
			return
		}
		clusters := make([]string, 0)
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				continue
			}
			data := map[string]any{}
			if json.Unmarshal(raw, &data) != nil {
				continue
			}
			if name := targetName(data["name"]); name != "" {
				clusters = append(clusters, name)
			}
		}
		_ = rows.Close()
		var mu sync.Mutex
		var wg sync.WaitGroup
		items := make([]certificateInfo, 0)
		errorsList := make([]map[string]any, 0)
		for _, cluster := range clusters {
			wg.Add(1)
			go func(cluster string) {
				defer wg.Done()
				list, err := listClusterCertificates(ctx, cluster, "", expiring)
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					errorsList = append(errorsList, map[string]any{"cluster": cluster, "error": err.Error()})
					return
				}
				items = append(items, list...)
			}(cluster)
		}
		wg.Wait()
		sort.Slice(items, func(i, j int) bool {
			if items[i].ExpiresAt == items[j].ExpiresAt {
				return items[i].Cluster+"/"+items[i].Namespace+"/"+items[i].Name < items[j].Cluster+"/"+items[j].Namespace+"/"+items[j].Name
			}
			return items[i].ExpiresAt < items[j].ExpiresAt
		})
		response.OK(c, map[string]any{"items": items, "errors": errorsList})
	}
}

func registerCertificateRoutes(h *server.Hertz, conn *sql.DB) {
	h.GET("/api/cluster/clusters/:id/certificates", clusterCertificatesHandler(conn))
	h.GET("/api/cluster/certificates", globalCertificatesHandler(conn))
}

func scanCertificateExpiry(ctx context.Context, conn *sql.DB) (int, int) {
	rows, err := conn.QueryContext(ctx, "SELECT data FROM `cluster_clusters` ORDER BY id")
	if err != nil {
		return 0, 0
	}
	type clusterRef struct {
		clusterID string
		name      string
	}
	refs := make([]clusterRef, 0)
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			continue
		}
		data := map[string]any{}
		if json.Unmarshal(raw, &data) != nil {
			continue
		}
		if name := targetName(data["name"]); name != "" {
			refs = append(refs, clusterRef{clusterID: targetName(data["clusterId"]), name: name})
		}
	}
	_ = rows.Close()
	scanned, failed := 0, 0
	for _, ref := range refs {
		if ctx.Err() != nil || ref.clusterID == "" {
			continue
		}
		items, err := listClusterCertificates(ctx, ref.name, "", 90)
		if err != nil {
			failed++
			continue
		}
		scanned++
		now := crud.Now()
		status := "False"
		reason := "CertificatesHealthy"
		message := "未发现 90 天内到期的证书"
		if len(items) > 0 {
			status = "True"
			reason = "CertificatesExpiring"
			names := make([]string, 0, len(items))
			for i, item := range items {
				if i >= 5 {
					break
				}
				names = append(names, fmt.Sprintf("%s/%s(%d天)", item.Namespace, item.Name, item.DaysRemaining))
			}
			message = fmt.Sprintf("发现 %d 张 90 天内到期的证书: %s", len(items), strings.Join(names, ", "))
		}
		previousStatus, previousMessage := "", ""
		if _, err := updateClusterRecord(ctx, conn, ref.clusterID, func(cluster map[string]any) {
			previousStatus, previousMessage = clusterConditionState(cluster["conditions"], "CertificatesExpiring")
			cluster["conditions"] = updateClusterConditionList(cluster["conditions"], map[string]any{
				"type": "CertificatesExpiring", "status": status, "reason": reason, "message": message,
			}, now)
			cluster["updatedAt"] = now
		}); err != nil {
			logger.Printf("[cluster] 更新集群 %s 证书到期条件失败: %v", ref.name, err)
			continue
		}
		if len(items) > 0 && (previousStatus != status || previousMessage != message) {
			notifyCertificateExpiry(ctx, ref.name, message)
		}
	}
	return scanned, failed
}

func clusterConditionState(existing any, conditionType string) (string, string) {
	list, ok := existing.([]any)
	if !ok {
		return "", ""
	}
	for _, item := range list {
		record, ok := item.(map[string]any)
		if !ok || targetName(record["type"]) != conditionType {
			continue
		}
		return targetName(record["status"]), targetName(record["message"])
	}
	return "", ""
}

func notifyCertificateExpiry(ctx context.Context, cluster, message string) {
	payload, _ := json.Marshal(map[string]any{
		"title": "集群证书即将到期", "content": message, "cluster": cluster, "actor": "system",
	})
	target := strings.TrimRight(config.Get("SVC_SYSTEM", "http://127.0.0.1:9011"), "/") + "/internal/notify"
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	middleware.ApplyInternalHeaders(req.Header, config.InternalToken(), config.JWTSecret())
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		logger.Printf("[cluster] 发送集群 %s 证书到期通知失败: %v", cluster, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		logger.Printf("[cluster] 发送集群 %s 证书到期通知失败: HTTP %d", cluster, resp.StatusCode)
	}
}

func startCertificateExpiryLoop(conn *sql.DB) {
	go func() {
		// 启动初期集群服务可能尚未开始监听，首次巡检失败时短暂重试，避免要等 6 小时才写入到期条件。
		for attempt := 0; attempt < 10; attempt++ {
			time.Sleep(10 * time.Second)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			scanned, failed := scanCertificateExpiry(ctx, conn)
			cancel()
			if scanned > 0 || failed == 0 {
				break
			}
		}
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			scanCertificateExpiry(ctx, conn)
			cancel()
		}
	}()
}
