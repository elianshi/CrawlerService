// Package store — 幂等键存取（骨架内存实现；T-P1-12 换 PG idempotency_keys 表）。
//
// 实现 gateway.IdempotencyStore 接口（结构对齐，无循环导入：store 不 import gateway，
// 由 app 装配时做类型断言——接口方法签名一致即可）。
package store

import (
	"context"
	"sync"
	"time"
)

// IdempotentRecord 与 gateway.IdempotentRecord 字段一致。
type IdempotentRecord struct {
	StatusCode int
	Body       []byte
}

// MemoryIdempotencyStore 是 24h TTL 的内存幂等存储（P1 单实例；多实例时换 PG）。
type MemoryIdempotencyStore struct {
	mu   sync.Mutex
	ents map[string]*memoEntry
	ttl  time.Duration
}

type memoEntry struct {
	code      int
	body      []byte
	expiresAt time.Time
}

// NewMemoryIdempotencyStore 建存储（ttl 默认 24h）。
func NewMemoryIdempotencyStore(ttl time.Duration) *MemoryIdempotencyStore {
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	return &MemoryIdempotencyStore{ents: make(map[string]*memoEntry), ttl: ttl}
}

func memoKey(tenantID, scope, key string) string {
	return tenantID + "|" + scope + "|" + key
}

// Get 返回未过期记录。
func (s *MemoryIdempotencyStore) Get(_ context.Context, tenantID, scope, key string) (*IdempotentRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := memoKey(tenantID, scope, key)
	e, ok := s.ents[k]
	if !ok {
		return nil, false
	}
	if time.Now().After(e.expiresAt) {
		delete(s.ents, k)
		return nil, false
	}
	return &IdempotentRecord{StatusCode: e.code, Body: e.body}, true
}

// Put 存记录（覆盖旧值；过期时间 now+ttl）。
func (s *MemoryIdempotencyStore) Put(_ context.Context, tenantID, scope, key string, rec IdempotentRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ents[memoKey(tenantID, scope, key)] = &memoEntry{
		code:      rec.StatusCode,
		body:      rec.Body,
		expiresAt: time.Now().Add(s.ttl),
	}
	return nil
}
