// schemas.go — 契约 JSON Schema（T-P1-17）。
//
// contracts/*.schema.json 复制进 schemas/ 经 embed 加载（Dockerfile 只拷
// control-api + migrations，embed 不能越出包目录）。SchemaForTask 按任务
// 返回对应契约原文：site_profile → site-profile.schema.json；
// plan_draft / plan_repair → crawl-plan.schema.json。
package llm

import (
	"embed"
	"fmt"
)

//go:embed schemas/*.json
var schemaFS embed.FS

// taskSchemas 是任务 → schema 文件映射。
var taskSchemas = map[string]string{
	TaskSiteProfile: "schemas/site-profile.schema.json",
	TaskPlanDraft:   "schemas/crawl-plan.schema.json",
	TaskPlanRepair:  "schemas/crawl-plan.schema.json",
}

// SchemaForTask 返回任务对应 JSON Schema 原文。
func SchemaForTask(task string) (string, error) {
	file, ok := taskSchemas[task]
	if !ok {
		return "", fmt.Errorf("llm: 未知任务 %q", task)
	}
	b, err := schemaFS.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("llm: 读 schema %s: %w", file, err)
	}
	return string(b), nil
}
