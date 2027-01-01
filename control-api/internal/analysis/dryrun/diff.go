// diff.go — 计划深 diff（T-P1-24：plan_revisions.changes 来源）。
//
// 递归 map/slice 对比 → JSON Pointer 路径（/budget/max_pages、
// /scope/include_patterns/0/pattern）。数组不做元素对齐：整体替换
// （old_value=旧数组、new_value=新数组）——P1 简化，理由：修订数组多为
// 模式/样本 URL 列表，元素对齐收益低且对齐规则本身要设计；reason 来自
// 校验错误列表（failed checks detail）。
package dryrun

import (
	"encoding/json"
)

// DiffChange 是单条变更（plan_revisions.changes 项形状）。
type DiffChange struct {
	Path     string `json:"path"`      // JSON Pointer
	OldValue any    `json:"old_value"` // 旧值（缺失为 nil）
	NewValue any    `json:"new_value"` // 新值（缺失为 nil）
	Reason   string `json:"reason"`    // 触发原因（校验错误列表文本）
}

// deepDiff 对比旧/新计划 JSON，返回变更列表（含服务端字段变化）。
// 解析失败时返回空列表（best-effort：diff 失败不阻塞修订落库）。
func deepDiff(oldJSON, newJSON []byte, reason string) []DiffChange {
	var oldV, newV any
	if err := json.Unmarshal(oldJSON, &oldV); err != nil {
		return nil
	}
	if err := json.Unmarshal(newJSON, &newV); err != nil {
		return nil
	}
	var out []DiffChange
	diffValue("", oldV, newV, reason, &out)
	return out
}

// diffValue 递归对比：map 按键合并；slice 整体替换（不对齐元素）。
func diffValue(path string, oldV, newV any, reason string, out *[]DiffChange) {
	if sameJSON(oldV, newV) {
		return
	}
	switch ov := oldV.(type) {
	case map[string]any:
		nv, ok := newV.(map[string]any)
		if !ok {
			emit(out, path, oldV, newV, reason)
			return
		}
		for k, o := range ov {
			if n, exists := nv[k]; exists {
				diffValue(path+"/"+k, o, n, reason, out)
				continue
			}
			emit(out, path+"/"+k, o, nil, reason) // 删除
		}
		for k, n := range nv {
			if _, exists := ov[k]; !exists {
				emit(out, path+"/"+k, nil, n, reason) // 新增
			}
		}
	case []any:
		// 数组：整体替换（P1 无元素对齐；理由见包注释）。
		emit(out, path, oldV, newV, reason)
	default:
		emit(out, path, oldV, newV, reason)
	}
}

// emit 追加一条变更（nil 路径 = 根，JSON Pointer 记 ""）。
func emit(out *[]DiffChange, path string, oldV, newV any, reason string) {
	*out = append(*out, DiffChange{Path: path, OldValue: oldV, NewValue: newV, Reason: reason})
}

// sameJSON 对比两个 any（经序列化，消除数值类型差异 float64/int 等）。
func sameJSON(a, b any) bool {
	ab, err := json.Marshal(a)
	if err != nil {
		return false
	}
	bb, err := json.Marshal(b)
	if err != nil {
		return false
	}
	return string(ab) == string(bb)
}
