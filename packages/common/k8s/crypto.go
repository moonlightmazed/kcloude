package k8s

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"

	"kcloude/kcloude-common/config"
)

const secretPrefix = "enc:v1:"

func secretKey() []byte {
	raw := strings.TrimSpace(config.Get("KUBECONFIG_ENC_KEY", ""))
	if raw == "" {
		raw = config.JWTSecret()
	}
	sum := sha256.Sum256([]byte("kcloude-kubeconfig:" + raw))
	return sum[:]
}

// EncryptSecret 使用 AES-256-GCM 加密 kubeconfig 等敏感配置。
func EncryptSecret(plain string) (string, error) {
	if plain == "" {
		return "", errors.New("待加密内容为空")
	}
	block, err := aes.NewCipher(secretKey())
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

// DecryptSecret 解密 EncryptSecret 生成的内容。
func DecryptSecret(encoded string) (string, error) {
	if !strings.HasPrefix(encoded, secretPrefix) {
		return "", errors.New("密文格式无效")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encoded, secretPrefix))
	if err != nil {
		return "", fmt.Errorf("密文解码失败: %w", err)
	}
	block, err := aes.NewCipher(secretKey())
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
