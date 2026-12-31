package auth

import (
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// StatusMFARequired 表示平台强制 MFA 而用户尚未绑定：令牌有效，但网关只放行个人中心接口用于完成绑定。
const StatusMFARequired = "MFARequired"

// StatusMustChangePassword 表示管理员要求用户下次登录后修改密码：网关只放行个人中心改密接口。
const StatusMustChangePassword = "MustChangePassword"

type Claims struct {
	Username string   `json:"username"`
	Name     string   `json:"name"`
	Email    string   `json:"email"`
	Roles    []string `json:"roles"`
	Clusters string   `json:"clusters"`
	MFA      bool     `json:"mfa"`
	Status   string   `json:"status"`
	// TokenVersion 用于在禁用、重置密码等场景撤销旧令牌。
	TokenVersion int `json:"tv,omitempty"`
	jwt.RegisteredClaims
}

func Sign(secret string, claims Claims, ttl time.Duration) (string, error) {
	now := time.Now()
	claims.IssuedAt = jwt.NewNumericDate(now)
	claims.ExpiresAt = jwt.NewNumericDate(now.Add(ttl))
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString([]byte(secret))
}

func Parse(secret, tokenStr string) (*Claims, error) {
	token, err := jwt.ParseWithClaims(tokenStr, &Claims{}, func(t *jwt.Token) (any, error) {
		return []byte(secret), nil
	}, jwt.WithValidMethods([]string{"HS256"}))
	if err != nil {
		return nil, err
	}
	claims, ok := token.Claims.(*Claims)
	if !ok || !token.Valid {
		return nil, errors.New("invalid token")
	}
	return claims, nil
}
