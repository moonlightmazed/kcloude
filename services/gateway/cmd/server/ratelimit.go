package main

import (
	"strconv"
	"strings"
	"sync"
	"time"

	"kcloude/kcloude-common/config"
)

type loginAttempt struct {
	failures int
	resetAt  time.Time
}

// loginLimiterSweepSize 是限流表的条目上限，超过后清理已过期的条目。
const loginLimiterSweepSize = 10000

// LoginLimiter 按 IP + 用户名统计登录失败次数，超过阈值后在时间窗口内拒绝登录。
type LoginLimiter struct {
	mu      sync.Mutex
	entries map[string]*loginAttempt
	max     int
	window  time.Duration
}

func NewLoginLimiter(max int, window time.Duration) *LoginLimiter {
	if max <= 0 {
		max = 10
	}
	if window <= 0 {
		window = time.Minute
	}
	return &LoginLimiter{entries: map[string]*loginAttempt{}, max: max, window: window}
}

func NewLoginLimiterFromConfig() *LoginLimiter {
	max := 10
	if raw := strings.TrimSpace(config.Get("LOGIN_MAX_FAILURES", "")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			max = n
		}
	}
	window := time.Minute
	if raw := strings.TrimSpace(config.Get("LOGIN_RATE_WINDOW", "")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			window = d
		}
	}
	return NewLoginLimiter(max, window)
}

func (l *LoginLimiter) entryLocked(key string, now time.Time) *loginAttempt {
	e := l.entries[key]
	if e == nil || now.After(e.resetAt) {
		e = &loginAttempt{resetAt: now.Add(l.window)}
		l.entries[key] = e
	}
	// 表无上限增长会被随机用户名撑爆内存：超过阈值时顺手清理已过期的条目。
	if len(l.entries) > loginLimiterSweepSize {
		for k, v := range l.entries {
			if now.After(v.resetAt) {
				delete(l.entries, k)
			}
		}
	}
	return e
}

func (l *LoginLimiter) Blocked(key string) bool {
	if l == nil {
		return false
	}
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entries[key]
	if e == nil {
		return false
	}
	if now.After(e.resetAt) {
		delete(l.entries, key)
		return false
	}
	return e.failures >= l.max
}

func (l *LoginLimiter) Failure(key string) {
	if l == nil {
		return
	}
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.entryLocked(key, now)
	e.failures++
}

func (l *LoginLimiter) Reset(key string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}
