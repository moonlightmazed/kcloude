package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"kcloude/kcloude-common/config"
)

const secretPrefix = "enc:v1:"

func encryptionKey() []byte {
	raw := strings.TrimSpace(config.Get("PROVISIONING_ENC_KEY", ""))
	if raw == "" {
		raw = strings.TrimSpace(config.Get("KUBECONFIG_ENC_KEY", ""))
	}
	if raw == "" {
		raw = config.JWTSecret()
	}
	sum := sha256.Sum256([]byte("kcloude-provisioning:" + raw))
	return sum[:]
}

func encryptValue(plain string) (string, error) {
	if plain == "" {
		return "", errors.New("待加密内容为空")
	}
	block, err := aes.NewCipher(encryptionKey())
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plain), nil)
	return secretPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

func decryptValue(encoded string) (string, error) {
	if !strings.HasPrefix(encoded, secretPrefix) {
		return "", errors.New("密文格式无效")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encoded, secretPrefix))
	if err != nil {
		return "", fmt.Errorf("密文解码失败: %w", err)
	}
	block, err := aes.NewCipher(encryptionKey())
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("密文长度无效")
	}
	nonce, ciphertext := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", fmt.Errorf("解密失败: %w", err)
	}
	return string(plain), nil
}

func encryptCredentialData(data map[string]any) (string, []string, error) {
	if len(data) == 0 {
		return "", nil, errors.New("凭据数据不能为空")
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return "", nil, err
	}
	enc, err := encryptValue(string(raw))
	if err != nil {
		return "", nil, err
	}
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return enc, keys, nil
}

func decryptCredentialData(enc string) (map[string]any, error) {
	plain, err := decryptValue(enc)
	if err != nil {
		return nil, err
	}
	data := map[string]any{}
	if err := json.Unmarshal([]byte(plain), &data); err != nil {
		return nil, fmt.Errorf("凭据数据损坏: %w", err)
	}
	return data, nil
}

func maskCredentialData(data map[string]any) map[string]any {
	masked := map[string]any{}
	for key, value := range data {
		masked[key] = maskCredentialValue(value)
	}
	return masked
}

func maskCredentialValue(value any) any {
	if value == nil {
		return ""
	}
	text := strings.TrimSpace(fmt.Sprint(value))
	if text == "" || text == "<nil>" {
		return ""
	}
	return "******"
}

func generateSecret(prefix string) (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(buf), nil
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(raw)))
	return hex.EncodeToString(sum[:])
}

func newClusterID() (string, error) {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "c-" + hex.EncodeToString(buf), nil
}
