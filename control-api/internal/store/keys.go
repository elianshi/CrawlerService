// Package store — API Key 查询（骨架：内存种子；T-P1-12 换 PG api_keys 表）。
package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sync"
)

// KeyRecord 与 gateway.KeyRecord 字段一致。
type KeyRecord struct {
	KeyID    string
	TenantID string
	Scopes   []string
	Status   string // active | revoked
}

// MemoryKeyStore 实现 gateway.KeyStore：按 sha256(token) 查记录。
type MemoryKeyStore struct {
	mu     sync.RWMutex
	byHash map[string]*KeyRecord
}

// NewMemoryKeyStore 建空存储。
func NewMemoryKeyStore() *MemoryKeyStore {
	return &MemoryKeyStore{byHash: make(map[string]*KeyRecord)}
}

// Seed 注入一条种子 Key（明文 token → sha256 存储；dev/test 引导用）。
func (s *MemoryKeyStore) Seed(keyID, tenantID, token string, scopes []string) {
	sum := sha256.Sum256([]byte(token))
	s.mu.Lock()
	defer s.mu.Unlock()
	s.byHash[hex.EncodeToString(sum[:])] = &KeyRecord{
		KeyID:    keyID,
		TenantID: tenantID,
		Scopes:   scopes,
		Status:   "active",
	}
}

// LookupByKey 按 sha256 hex 查记录；未找到返回 (nil, nil)。
func (s *MemoryKeyStore) LookupByKey(_ context.Context, keyHash string) (*KeyRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.byHash[keyHash]
	if !ok {
		return nil, nil
	}
	cp := *rec
	return &cp, nil
}
