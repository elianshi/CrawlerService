// Package gateway — 就绪检查聚合（/readyz：PG / Redis / 对象存储）。
package gateway

import (
	"context"
	"sync"
)

// ReadinessFunc 单项检查：返回 "ok" 或失败描述。
type ReadinessFunc func(ctx context.Context) string

// CheckItem 一项就绪检查结果。
type CheckItem struct {
	Name  string
	Check ReadinessFunc
}

// AggregateChecker 并发执行全部检查，合并为 map（key → ok|fail）。
type AggregateChecker struct {
	items []CheckItem
}

// NewAggregateChecker 构造聚合检查器。
func NewAggregateChecker(items ...CheckItem) *AggregateChecker {
	return &AggregateChecker{items: items}
}

// Check 并发执行；单项 3s 超时兜底（各项自带 ctx 超时）。
func (a *AggregateChecker) Check(ctx context.Context) map[string]string {
	results := make([]string, len(a.items))
	var wg sync.WaitGroup
	for i, item := range a.items {
		wg.Add(1)
		go func(i int, item CheckItem) {
			defer wg.Done()
			v := item.Check(ctx)
			if v == "" {
				v = "ok"
			}
			results[i] = v
		}(i, item)
	}
	wg.Wait()
	out := make(map[string]string, len(a.items))
	for i, item := range a.items {
		out[item.Name] = results[i]
	}
	return out
}
