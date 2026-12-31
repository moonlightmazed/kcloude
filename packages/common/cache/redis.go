package cache

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"

	"kcloude/kcloude-common/logger"
)

// Client 是基于 Redis 的可选缓存。addr 为空时返回 nil，调用方应降级为直接查库。
type Client struct {
	rdb *redis.Client
}

func New(addr, password string, db int) *Client {
	if addr == "" {
		return nil
	}
	rdb := redis.NewClient(&redis.Options{
		Addr:         addr,
		Password:     password,
		DB:           db,
		DialTimeout:  2 * time.Second,
		ReadTimeout:  1 * time.Second,
		WriteTimeout: 1 * time.Second,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := rdb.Ping(ctx).Err(); err != nil {
		logger.Printf("[cache] redis %s 不可用，已降级为直连 MySQL: %v", addr, err)
		_ = rdb.Close()
		return nil
	}
	return &Client{rdb: rdb}
}

func (c *Client) Get(ctx context.Context, key string) (string, bool) {
	if c == nil {
		return "", false
	}
	val, err := c.rdb.Get(ctx, key).Result()
	if err != nil {
		return "", false
	}
	return val, true
}

func (c *Client) Set(ctx context.Context, key, val string, ttl time.Duration) {
	if c == nil {
		return
	}
	_ = c.rdb.Set(ctx, key, val, ttl).Err()
}

func (c *Client) Version(ctx context.Context, key string) int64 {
	if c == nil {
		return 0
	}
	v, err := c.rdb.Get(ctx, key).Int64()
	if err != nil {
		return 0
	}
	return v
}

// Bump 自增版本号，旧版本缓存键自然失效。
func (c *Client) Bump(ctx context.Context, key string) {
	if c == nil {
		return
	}
	_ = c.rdb.Incr(ctx, key).Err()
}
