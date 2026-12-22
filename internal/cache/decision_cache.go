package cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/revincx/ai-captcha-bot/internal/config"
	"github.com/revincx/ai-captcha-bot/internal/domain"
	"github.com/revincx/ai-captcha-bot/internal/store"
)

type memItem struct {
	chatID    int64
	userID    int64
	result    domain.EvaluationResult
	expiresAt time.Time
	createdAt time.Time
}

// KeyParams identifies a cached evaluation entry.
type KeyParams struct {
	ChatID            int64
	UserID            int64
	ProviderName      string
	Model             string
	PolicyFingerprint string
	ProfileHash       string
}

// DecisionCache implements an L1 in-memory TTL map + L2 SQLite persistent cache
// with singleflight deduplication to avoid duplicate upstream AI API calls.
type DecisionCache struct {
	mu         sync.RWMutex
	mem        map[string]memItem
	maxEntries int
	keyMode    string
	repo       *store.CacheRepo
	sf         singleflight.Group
	nowFn      func() time.Time
	logger     *slog.Logger
}

func NewDecisionCache(repo *store.CacheRepo, keyMode string, maxEntries int, logger *slog.Logger) *DecisionCache {
	if maxEntries <= 0 {
		maxEntries = 4096
	}
	if keyMode == "" {
		keyMode = config.CacheKeyUserGroup
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &DecisionCache{
		mem:        make(map[string]memItem),
		maxEntries: maxEntries,
		keyMode:    keyMode,
		repo:       repo,
		nowFn:      func() time.Time { return time.Now().UTC() },
		logger:     logger,
	}
}

// KeyMode returns the configured cache key mode ("user_group" or "profile_aware").
func (c *DecisionCache) KeyMode() string {
	return c.keyMode
}

// Get performs a read-only L1/L2 cache lookup without invoking singleflight or computeFn.
// L2 hits are promoted into L1. Returns (nil, false) on miss or expiration.
func (c *DecisionCache) Get(ctx context.Context, params KeyParams) (*domain.EvaluationResult, bool) {
	key := c.BuildKey(params)
	sk := shortKey(key)
	now := c.nowFn()

	if res, ok := c.getL1(key, now); ok {
		c.logger.DebugContext(ctx, "decision cache hit", "tier", "L1", "chat_id", params.ChatID, "user_id", params.UserID, "key", sk)
		res.FromCache = true
		return &res, true
	}
	if c.repo != nil {
		if entry, ok, err := c.repo.Get(ctx, key, now); err == nil && ok {
			c.setL1(key, memItem{
				chatID:    entry.ChatID,
				userID:    entry.UserID,
				result:    entry.Result,
				expiresAt: entry.ExpiresAt,
				createdAt: entry.CreatedAt,
			})
			c.logger.DebugContext(ctx, "decision cache hit", "tier", "L2", "chat_id", params.ChatID, "user_id", params.UserID, "key", sk)
			res := entry.Result
			res.FromCache = true
			return &res, true
		}
	}
	return nil, false
}

// BuildKey returns the deterministic SHA-256 cache key according to keyMode.
func (c *DecisionCache) BuildKey(p KeyParams) string {
	base := fmt.Sprintf("%d|%d|%s|%s|%s", p.ChatID, p.UserID, p.ProviderName, p.Model, p.PolicyFingerprint)
	if c.keyMode == config.CacheKeyProfileAware {
		base += "|" + p.ProfileHash
	}
	sum := sha256.Sum256([]byte(base))
	return hex.EncodeToString(sum[:])
}

// GetOrCompute returns a cached EvaluationResult if valid, otherwise runs computeFn
// deduplicated across concurrent callers via singleflight.
func (c *DecisionCache) GetOrCompute(
	ctx context.Context,
	params KeyParams,
	ttl time.Duration,
	computeFn func(ctx context.Context) (*domain.EvaluationResult, error),
) (*domain.EvaluationResult, error) {
	key := c.BuildKey(params)
	sk := shortKey(key)
	now := c.nowFn()

	if res, ok := c.getL1(key, now); ok {
		c.logger.DebugContext(ctx, "decision cache hit", "tier", "L1", "chat_id", params.ChatID, "user_id", params.UserID, "key", sk)
		res.FromCache = true
		return &res, nil
	}
	if c.repo != nil {
		if entry, ok, err := c.repo.Get(ctx, key, now); err == nil && ok {
			c.setL1(key, memItem{
				chatID:    entry.ChatID,
				userID:    entry.UserID,
				result:    entry.Result,
				expiresAt: entry.ExpiresAt,
				createdAt: entry.CreatedAt,
			})
			c.logger.DebugContext(ctx, "decision cache hit", "tier", "L2", "chat_id", params.ChatID, "user_id", params.UserID, "key", sk)
			res := entry.Result
			res.FromCache = true
			return &res, nil
		}
	}

	c.logger.DebugContext(ctx, "decision cache miss", "chat_id", params.ChatID, "user_id", params.UserID, "key", sk, "key_mode", c.keyMode)

	v, err, shared := c.sf.Do(key, func() (any, error) {
		nowInner := c.nowFn()
		if res, ok := c.getL1(key, nowInner); ok {
			res.FromCache = true
			return res, nil
		}
		res, err := computeFn(ctx)
		if err != nil {
			return nil, err
		}
		stored := *res
		stored.FromCache = false
		if ttl > 0 {
			expires := nowInner.Add(ttl)
			c.setL1(key, memItem{
				chatID:    params.ChatID,
				userID:    params.UserID,
				result:    stored,
				expiresAt: expires,
				createdAt: nowInner,
			})
			if c.repo != nil {
				if err := c.repo.Set(ctx, store.CacheEntry{
					Key:         key,
					ChatID:      params.ChatID,
					UserID:      params.UserID,
					ProfileHash: params.ProfileHash,
					Result:      stored,
					ExpiresAt:   expires,
					CreatedAt:   nowInner,
				}); err != nil {
					c.logger.WarnContext(ctx, "persist decision cache failed", "err", err)
				}
			}
			c.logger.DebugContext(ctx, "decision cache stored", "chat_id", params.ChatID, "user_id", params.UserID, "key", sk, "ttl_sec", int(ttl.Seconds()))
		}
		return stored, nil
	})
	if err != nil {
		return nil, err
	}
	out := v.(domain.EvaluationResult)
	if shared && !out.FromCache {
		// Waiters deduplicated onto the in-flight call count as cache-saved hits.
		c.logger.DebugContext(ctx, "decision cache singleflight deduplicated", "chat_id", params.ChatID, "user_id", params.UserID, "key", sk)
		out.FromCache = true
	}
	return &out, nil
}

// InvalidateUser removes all cached evaluations for a specific user in a chat.
func (c *DecisionCache) InvalidateUser(ctx context.Context, chatID, userID int64) (int64, error) {
	var memRemoved int64
	c.mu.Lock()
	for k, item := range c.mem {
		if item.chatID == chatID && item.userID == userID {
			delete(c.mem, k)
			memRemoved++
		}
	}
	c.mu.Unlock()

	removed := memRemoved
	if c.repo != nil {
		dbRemoved, err := c.repo.DeleteUser(ctx, chatID, userID)
		if err != nil {
			return memRemoved, err
		}
		if dbRemoved > removed {
			removed = dbRemoved
		}
	}
	c.logger.InfoContext(ctx, "decision cache invalidated", "scope", "user", "chat_id", chatID, "user_id", userID, "removed", removed)
	return removed, nil
}

// InvalidateGroup removes all cached evaluations for a chat.
func (c *DecisionCache) InvalidateGroup(ctx context.Context, chatID int64) (int64, error) {
	var memRemoved int64
	c.mu.Lock()
	for k, item := range c.mem {
		if item.chatID == chatID {
			delete(c.mem, k)
			memRemoved++
		}
	}
	c.mu.Unlock()

	removed := memRemoved
	if c.repo != nil {
		dbRemoved, err := c.repo.DeleteGroup(ctx, chatID)
		if err != nil {
			return memRemoved, err
		}
		if dbRemoved > removed {
			removed = dbRemoved
		}
	}
	c.logger.InfoContext(ctx, "decision cache invalidated", "scope", "group", "chat_id", chatID, "removed", removed)
	return removed, nil
}

// GroupEntryCount returns the number of active cached entries for a group.
func (c *DecisionCache) GroupEntryCount(ctx context.Context, chatID int64) (int, error) {
	if c.repo != nil {
		return c.repo.CountByGroup(ctx, chatID, c.nowFn())
	}
	now := c.nowFn()
	count := 0
	c.mu.RLock()
	for _, item := range c.mem {
		if item.chatID == chatID && item.expiresAt.After(now) {
			count++
		}
	}
	c.mu.RUnlock()
	return count, nil
}

// StartCleaner periodically removes expired entries from both memory and SQLite.
func (c *DecisionCache) StartCleaner(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 10 * time.Minute
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				c.prune(ctx)
			}
		}
	}()
}

func (c *DecisionCache) prune(ctx context.Context) {
	now := c.nowFn()
	var memRemoved int
	c.mu.Lock()
	for k, item := range c.mem {
		if !item.expiresAt.After(now) {
			delete(c.mem, k)
			memRemoved++
		}
	}
	c.mu.Unlock()

	var dbRemoved int64
	if c.repo != nil {
		n, err := c.repo.PruneExpired(ctx, now)
		if err != nil {
			c.logger.WarnContext(ctx, "prune decision_cache failed", "err", err)
		} else {
			dbRemoved = n
		}
	}
	if memRemoved > 0 || dbRemoved > 0 {
		c.logger.DebugContext(ctx, "decision cache pruned expired", "mem_removed", memRemoved, "db_removed", dbRemoved)
	}
}

func shortKey(key string) string {
	if len(key) <= 12 {
		return key
	}
	return key[:12]
}

func (c *DecisionCache) getL1(key string, now time.Time) (domain.EvaluationResult, bool) {
	c.mu.RLock()
	item, ok := c.mem[key]
	c.mu.RUnlock()
	if !ok {
		return domain.EvaluationResult{}, false
	}
	if !item.expiresAt.After(now) {
		c.mu.Lock()
		delete(c.mem, key)
		c.mu.Unlock()
		return domain.EvaluationResult{}, false
	}
	return item.result, true
}

func (c *DecisionCache) setL1(key string, item memItem) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if len(c.mem) >= c.maxEntries {
		now := c.nowFn()
		for k, v := range c.mem {
			if !v.expiresAt.After(now) {
				delete(c.mem, k)
			}
		}
	}
	if len(c.mem) >= c.maxEntries {
		// Evict the oldest entry.
		var oldestKey string
		var oldestTime time.Time
		for k, v := range c.mem {
			if oldestKey == "" || v.createdAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.createdAt
			}
		}
		if oldestKey != "" {
			delete(c.mem, oldestKey)
		}
	}
	c.mem[key] = item
}
