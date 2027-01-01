package llm

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSchemaFilesMatchContracts 防 contracts/*.schema.json 与
// internal/llm/schemas/*.json 双份漂移：语义相等（JSON 归一化后深比较）。
// 漂移时在此失败，提示同步（T-P1-19 门禁；Dockerfile 只拷 control-api
// 使 embed 必须双份，比较是唯一的漂移防线）。
func TestSchemaFilesMatchContracts(t *testing.T) {
	contractsDir := "../../../contracts"
	for task, file := range taskSchemas {
		embedRaw, err := schemaFS.ReadFile(file)
		require.NoError(t, err, "embed %s", file)
		name := filepath.Base(file)
		repoRaw, err := os.ReadFile(filepath.Join(contractsDir, name))
		if err != nil {
			t.Skipf("仓库契约文件缺失（%s），跳过漂移比较", name)
		}
		assert.JSONEq(t, string(repoRaw), string(embedRaw),
			"%s 与 contracts/%s 应语义相等", task, name)
	}
}
