package ratelimit

import (
	"context"
	"sync"
	"time"

	"bengaluru-food-pulse/api/internal/db"
)

// QuotaStore records quota usage (quota_usage in production).
type QuotaStore interface {
	AddQuota(ctx context.Context, day time.Time, platform, metric string, n, limit int64) (int64, error)
	GetQuota(ctx context.Context, day time.Time, platform, metric string) (int64, error)
}

// BreakerStore persists breaker state (platform_breakers in production).
type BreakerStore interface {
	LoadBreaker(ctx context.Context, platform string) (db.Breaker, error)
	SaveBreaker(ctx context.Context, b db.Breaker) error
}

// DBStore implements QuotaStore and BreakerStore on Postgres.
type DBStore struct{ Q db.DBTX }

func (s DBStore) AddQuota(ctx context.Context, day time.Time, platform, metric string, n, limit int64) (int64, error) {
	return db.AddQuota(ctx, s.Q, day, platform, metric, n, limit)
}

func (s DBStore) GetQuota(ctx context.Context, day time.Time, platform, metric string) (int64, error) {
	return db.GetQuota(ctx, s.Q, day, platform, metric)
}

func (s DBStore) LoadBreaker(ctx context.Context, platform string) (db.Breaker, error) {
	b, _, err := db.GetBreaker(ctx, s.Q, platform)
	return b, err
}

func (s DBStore) SaveBreaker(ctx context.Context, b db.Breaker) error {
	return db.SaveBreaker(ctx, s.Q, b)
}

// MemStore is an in-memory QuotaStore and BreakerStore for tests. It follows
// db.AddQuota's semantics (nothing recorded on ErrQuotaExceeded).
type MemStore struct {
	mu       sync.Mutex
	quota    map[string]int64
	breakers map[string]db.Breaker
	saves    int
}

func NewMemStore() *MemStore {
	return &MemStore{quota: map[string]int64{}, breakers: map[string]db.Breaker{}}
}

func quotaKey(day time.Time, platform, metric string) string {
	return day.Format("2006-01-02") + "|" + platform + "|" + metric
}

func (m *MemStore) AddQuota(_ context.Context, day time.Time, platform, metric string, n, limit int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := quotaKey(day, platform, metric)
	if limit > 0 && m.quota[k]+n > limit {
		return 0, db.ErrQuotaExceeded
	}
	m.quota[k] += n
	return m.quota[k], nil
}

func (m *MemStore) GetQuota(_ context.Context, day time.Time, platform, metric string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.quota[quotaKey(day, platform, metric)], nil
}

// SetQuota sets a usage value directly (test setup).
func (m *MemStore) SetQuota(day time.Time, platform, metric string, used int64) {
	m.mu.Lock()
	m.quota[quotaKey(day, platform, metric)] = used
	m.mu.Unlock()
}

func (m *MemStore) LoadBreaker(_ context.Context, platform string) (db.Breaker, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if b, ok := m.breakers[platform]; ok {
		return b, nil
	}
	return db.NewBreaker(platform), nil
}

func (m *MemStore) SaveBreaker(_ context.Context, b db.Breaker) error {
	m.mu.Lock()
	m.breakers[b.Platform] = b
	m.saves++
	m.mu.Unlock()
	return nil
}

// Saves counts SaveBreaker calls.
func (m *MemStore) Saves() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.saves
}
