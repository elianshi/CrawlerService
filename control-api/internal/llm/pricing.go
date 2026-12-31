// pricing.go — 价格表（T-P1-17；llm_invocations 成本换算，整数 micros）。
//
// 默认价目（qwen4-35b-a3b 直连；LLM_PRICE_* 环境变量可覆盖）：
//
//	LLM_PRICE_INPUT_PER_MILLION  输入 token 每百万单价（USD；默认 0.0）
//	LLM_PRICE_OUTPUT_PER_MILLION 输出 token 每百万单价（USD；默认 0.0）
//
// 默认 0：R-003 单模型直连无网关计费；真实价格确定前成本记 0（mock 同 0）。
// 配置后 cost_micros = ceil(in/1e6×in_price + out/1e6×out_price)，整数。
package llm

import (
	"os"
	"strconv"
)

// Pricing 是价格表（每百万 token USD）。
type Pricing struct {
	InputPerMillion  float64
	OutputPerMillion float64
}

// DefaultPricing 返回默认价格表（LLM_PRICE_* 覆盖）。
func DefaultPricing() Pricing {
	return Pricing{
		InputPerMillion:  envFloat("LLM_PRICE_INPUT_PER_MILLION", 0.0),
		OutputPerMillion: envFloat("LLM_PRICE_OUTPUT_PER_MILLION", 0.0),
	}
}

// envFloat 读环境变量浮点（空/非法 → 默认值）。
func envFloat(key string, def float64) float64 {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return def
	}
	return f
}
