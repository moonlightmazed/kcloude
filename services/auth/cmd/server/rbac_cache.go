package main

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"

	"kcloude/kcloude-auth/internal/rbac"
)

type rbacCacheEntry struct {
	decision  rbac.Decision
	expiresAt time.Time
}

type rbacDecisionCacheState struct {
	mu        sync.Mutex
	entries   map[string]rbacCacheEntry
	allowTTL  time.Duration
	denyTTL   time.Duration
	fetchedAt time.Time
}

var rbacDecisionCache = &rbacDecisionCacheState{entries: map[string]rbacCacheEntry{}}

func parseRBACCacheTTL(raw string) time.Duration {
	seconds, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || seconds <= 0 {
		return 0
	}
	return time.Duration(seconds) * time.Second
}

func rbacCacheTTLs(ctx context.Context) (time.Duration, time.Duration) {
	rbacDecisionCache.mu.Lock()
	defer rbacDecisionCache.mu.Unlock()
	if !rbacDecisionCache.fetchedAt.IsZero() && time.Since(rbacDecisionCache.fetchedAt) < 15*time.Second {
		return rbacDecisionCache.allowTTL, rbacDecisionCache.denyTTL
	}
	allowRaw, _ := fetchSystemSetting(ctx, "authorization-cache-ttl-seconds")
	denyRaw, _ := fetchSystemSetting(ctx, "authorization-deny-cache-ttl-seconds")
	rbacDecisionCache.allowTTL = parseRBACCacheTTL(allowRaw)
	rbacDecisionCache.denyTTL = parseRBACCacheTTL(denyRaw)
	rbacDecisionCache.fetchedAt = time.Now()
	return rbacDecisionCache.allowTTL, rbacDecisionCache.denyTTL
}

func rbacCacheKey(req rbac.AuthorizeRequest) string {
	raw, _ := json.Marshal(req)
	return string(raw)
}

func cachedRBACAuthorize(ctx context.Context, req rbac.AuthorizeRequest) (rbac.Decision, error) {
	allowTTL, denyTTL := rbacCacheTTLs(ctx)
	if allowTTL <= 0 && denyTTL <= 0 {
		return rbac.Authorize(ctx, authDB, req)
	}
	key := rbacCacheKey(req)
	now := time.Now()
	rbacDecisionCache.mu.Lock()
	if entry, ok := rbacDecisionCache.entries[key]; ok && now.Before(entry.expiresAt) {
		rbacDecisionCache.mu.Unlock()
		return entry.decision, nil
	}
	rbacDecisionCache.mu.Unlock()
	decision, err := rbac.Authorize(ctx, authDB, req)
	if err != nil {
		return decision, err
	}
	ttl := denyTTL
	if decision.Allowed {
		ttl = allowTTL
	}
	if ttl > 0 {
		rbacDecisionCache.mu.Lock()
		if len(rbacDecisionCache.entries) > 5000 {
			for existingKey, entry := range rbacDecisionCache.entries {
				if !now.Before(entry.expiresAt) {
					delete(rbacDecisionCache.entries, existingKey)
				}
			}
		}
		rbacDecisionCache.entries[key] = rbacCacheEntry{decision: decision, expiresAt: now.Add(ttl)}
		rbacDecisionCache.mu.Unlock()
	}
	return decision, nil
}

func clearRBACCache() {
	rbacDecisionCache.mu.Lock()
	rbacDecisionCache.entries = map[string]rbacCacheEntry{}
	rbacDecisionCache.fetchedAt = time.Time{}
	rbacDecisionCache.mu.Unlock()
}
