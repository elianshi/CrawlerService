// budget.go — 分析预算与用量（T-P1-13；docs/01 §预算、docs/03 §3.1）。
//
// 五维：requests / bytes / duration_sec / llm_cost_micros / llm_calls。
// 原子预留语义：每维先查 remaining，超限即停（单 runner 串行执行，
// 无并发写竞争；跨进程恢复时 budget/usage 已落库，恢复不重置）。
package analysis

import (
	"encoding/json"
	"time"
)

// Budget 是分析预算（限额侧）。
type Budget struct {
	MaxRequests     int   `json:"max_requests"`
	MaxBytes        int64 `json:"max_bytes"`
	MaxDurationSec  int   `json:"max_duration_sec"`
	MaxLLMCostMicro int64 `json:"max_llm_cost_micros"`
	MaxLLMCalls     int   `json:"max_llm_calls"`
}

// Usage 是分析用量（消耗侧）。
type Usage struct {
	Requests      int   `json:"requests"`
	Bytes         int64 `json:"bytes"`
	DurationSec   int64 `json:"duration_sec"`
	LLMCostMicros int64 `json:"llm_cost_micros"`
	LLMCalls      int   `json:"llm_calls"`
}

// BudgetExhausted 报告哪一维超限（空 = 未超限）。
// 返回值与 docs/02 stop_reason 同词表（budget_* 前缀）。
func (u Usage) BudgetExhausted(b Budget) string {
	switch {
	case b.MaxRequests > 0 && u.Requests >= b.MaxRequests:
		return "budget_requests"
	case b.MaxBytes > 0 && u.Bytes >= b.MaxBytes:
		return "budget_bytes"
	case b.MaxDurationSec > 0 && u.DurationSec >= int64(b.MaxDurationSec):
		return "budget_duration"
	case b.MaxLLMCostMicro > 0 && u.LLMCostMicros >= b.MaxLLMCostMicro:
		return "budget_llm_cost"
	case b.MaxLLMCalls > 0 && u.LLMCalls >= b.MaxLLMCalls:
		return "budget_llm_calls"
	}
	return ""
}

// CanReserve 报告预留后是否仍在预算内（requests/bytes 预检用）。
func (u Usage) CanReserve(b Budget, nReq int, nBytes int64) bool {
	if b.MaxRequests > 0 && u.Requests+nReq > b.MaxRequests {
		return false
	}
	if b.MaxBytes > 0 && u.Bytes+nBytes > b.MaxBytes {
		return false
	}
	return true
}

// AddUsage 累加一次消耗（请求数 + 字节；duration 由 elapsed 单独计）。
func (u *Usage) AddUsage(reqs int, bytes int64) {
	u.Requests += reqs
	u.Bytes += bytes
}

// ElapsedSeconds 从 startedAt 计算已消耗秒数。
func ElapsedSeconds(startedAt *time.Time, now time.Time) int64 {
	if startedAt == nil {
		return 0
	}
	d := now.Sub(*startedAt)
	if d < 0 {
		return 0
	}
	return int64(d.Seconds())
}

// MarshalBudget 序列化预算（nil → null）。
func MarshalBudget(b *Budget) json.RawMessage {
	if b == nil {
		return nil
	}
	out, err := json.Marshal(b)
	if err != nil {
		return nil
	}
	return out
}

// MarshalUsage 序列化用量。
func MarshalUsage(u *Usage) json.RawMessage {
	if u == nil {
		return nil
	}
	out, err := json.Marshal(u)
	if err != nil {
		return nil
	}
	return out
}
