package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

type s3Config struct {
	Endpoint              string `json:"endpoint"`
	Bucket                string `json:"bucket"`
	Region                string `json:"region"`
	Folder                string `json:"folder"`
	AccessKeySecretName   string `json:"accessKeySecretName"`
	SecretKeySecretName   string `json:"secretKeySecretName"`
	EndpointCA            string `json:"endpointCA"`
	InsecureSkipTLSVerify bool   `json:"insecureSkipTLSVerify"`
}

type s3Client struct {
	cfg        s3Config
	accessKey  string
	secretKey  string
	httpClient *http.Client
}

type s3Object struct {
	Key          string `xml:"Key"`
	Size         int64  `xml:"Size"`
	LastModified string `xml:"LastModified"`
}

type s3ListResult struct {
	Contents []s3Object `xml:"Contents"`
}

func newS3Client(cfg s3Config, accessKey, secretKey string) (*s3Client, error) {
	cfg.Endpoint = strings.TrimRight(strings.TrimSpace(cfg.Endpoint), "/")
	cfg.Bucket = strings.TrimSpace(cfg.Bucket)
	if cfg.Endpoint == "" || cfg.Bucket == "" {
		return nil, fmt.Errorf("S3 配置缺少 endpoint 或 bucket")
	}
	if !strings.HasPrefix(cfg.Endpoint, "http://") && !strings.HasPrefix(cfg.Endpoint, "https://") {
		cfg.Endpoint = "https://" + cfg.Endpoint
	}
	if strings.TrimSpace(cfg.Region) == "" {
		cfg.Region = "us-east-1"
	}
	if accessKey == "" || secretKey == "" {
		return nil, fmt.Errorf("S3 访问密钥为空")
	}
	tlsConfig := &tls.Config{InsecureSkipVerify: cfg.InsecureSkipTLSVerify}
	if strings.TrimSpace(cfg.EndpointCA) != "" {
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		pemBytes := []byte(cfg.EndpointCA)
		if decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(cfg.EndpointCA)); err == nil && len(decoded) > 0 {
			pemBytes = decoded
		}
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, fmt.Errorf("S3 endpointCA 无法解析")
		}
		tlsConfig.RootCAs = pool
	}
	return &s3Client{
		cfg: cfg, accessKey: accessKey, secretKey: secretKey,
		httpClient: &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{TLSClientConfig: tlsConfig}},
	}, nil
}

func (c *s3Client) objectKey(key string) string {
	folder := strings.Trim(c.cfg.Folder, "/")
	key = strings.TrimLeft(key, "/")
	if folder == "" {
		return key
	}
	return folder + "/" + key
}

func (c *s3Client) objectURL(key string, query url.Values) string {
	base := strings.TrimRight(c.cfg.Endpoint, "/") + "/" + url.PathEscape(c.cfg.Bucket)
	if key != "" {
		parts := strings.Split(c.objectKey(key), "/")
		for i := range parts {
			parts[i] = url.PathEscape(parts[i])
		}
		base += "/" + strings.Join(parts, "/")
	}
	if len(query) > 0 {
		base += "?" + query.Encode()
	}
	return base
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(data))
	return mac.Sum(nil)
}

func (c *s3Client) signRequest(req *http.Request, payloadHash string, now time.Time) {
	amzDate := now.UTC().Format("20060102T150405Z")
	dateStamp := now.UTC().Format("20060102")
	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payloadHash)
	host := req.URL.Host
	canonicalHeaders := "host:" + host + "\n" + "x-amz-content-sha256:" + payloadHash + "\n" + "x-amz-date:" + amzDate + "\n"
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonicalURI := req.URL.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalQuery := req.URL.Query().Encode()
	canonicalRequest := strings.Join([]string{
		req.Method, canonicalURI, canonicalQuery, canonicalHeaders, signedHeaders, payloadHash,
	}, "\n")
	scope := dateStamp + "/" + c.cfg.Region + "/s3/aws4_request"
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256", amzDate, scope, sha256Hex([]byte(canonicalRequest)),
	}, "\n")
	kDate := hmacSHA256([]byte("AWS4"+c.secretKey), dateStamp)
	kRegion := hmacSHA256(kDate, c.cfg.Region)
	kService := hmacSHA256(kRegion, "s3")
	kSigning := hmacSHA256(kService, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(kSigning, stringToSign))
	req.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s", c.accessKey, scope, signedHeaders, signature))
}

func (c *s3Client) do(ctx context.Context, method, key string, query url.Values, body []byte, contentType string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.objectURL(key, query), bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	payloadHash := sha256Hex(body)
	c.signRequest(req, payloadHash, time.Now())
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if resp.StatusCode >= 300 {
		return raw, resp.StatusCode, fmt.Errorf("S3 %s %s 失败: HTTP %d %s", method, key, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return raw, resp.StatusCode, nil
}

func (c *s3Client) putObject(ctx context.Context, key string, data []byte, contentType string) error {
	_, _, err := c.do(ctx, http.MethodPut, key, nil, data, contentType)
	return err
}

func (c *s3Client) getObject(ctx context.Context, key string) ([]byte, error) {
	raw, _, err := c.do(ctx, http.MethodGet, key, nil, nil, "")
	return raw, err
}

func (c *s3Client) deleteObject(ctx context.Context, key string) error {
	_, _, err := c.do(ctx, http.MethodDelete, key, nil, nil, "")
	return err
}

func (c *s3Client) listObjects(ctx context.Context, prefix string) ([]s3Object, error) {
	query := url.Values{}
	query.Set("list-type", "2")
	if prefix != "" {
		query.Set("prefix", c.objectKey(prefix))
	}
	raw, _, err := c.do(ctx, http.MethodGet, "", query, nil, "")
	if err != nil {
		return nil, err
	}
	var parsed s3ListResult
	if err := xml.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("解析 S3 列表失败: %w", err)
	}
	sort.Slice(parsed.Contents, func(i, j int) bool { return parsed.Contents[i].Key < parsed.Contents[j].Key })
	return parsed.Contents, nil
}
