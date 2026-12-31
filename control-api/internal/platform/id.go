// Package platform — ULID 生成（docs/05：ID 带前缀，an_/pl_/ev_/req_/dr_/ct_/pp_…）。
//
// 排序单调：同一毫秒内递增（monotonic entropy），跨进程冲突概率可忽略；
// 26 字符 Crockford base32，总长 = 前缀 + 26。
package platform

import (
	"crypto/rand"
	"io"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"
)

// idPrefixes：任务卡 T-P1-04 要求的 an_/pl_/ev_ 及契约中出现的其余前缀。
var idPrefixes = map[string]struct{}{
	"an": {}, "pl": {}, "ev": {}, "dr": {}, "ct": {}, "pp": {},
	"pg": {}, "kb": {}, "sp": {}, "req": {}, "inv": {},
}

var (
	idMu    sync.Mutex
	idEntro = ulid.Monotonic(rand.Reader, 0)
)

// NewID 生成带前缀的 ULID，如 NewID("an") → "an_01J…"。
// prefix 为空时返回裸 ULID。
func NewID(prefix string) string {
	idMu.Lock()
	defer idMu.Unlock()
	id := ulid.MustNew(ulid.Timestamp(time.Now()), idEntro)
	s := id.String()
	if prefix == "" {
		return s
	}
	return prefix + "_" + s
}

// ValidPrefix 报告前缀是否在允许集合内（供测试/校验）。
func ValidPrefix(prefix string) bool {
	_, ok := idPrefixes[prefix]
	return ok
}