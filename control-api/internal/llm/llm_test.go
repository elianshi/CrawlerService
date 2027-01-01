package llm

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── Schema 加载 ──────────────────────────────────────────────────────

func TestSchemaForTask(t *testing.T) {
	sites, err := SchemaForTask(TaskSiteProfile)
	require.NoError(t, err)
	assert.Contains(t, sites, `"site_type"`, "site_profile schema 应含 site_type")

	plan, err := SchemaForTask(TaskPlanDraft)
	require.NoError(t, err)
	assert.Contains(t, plan, `"plan_schema_version"`, "plan_draft schema 应含 plan_schema_version")

	repair, err := SchemaForTask(TaskPlanRepair)
	require.NoError(t, err)
	assert.Equal(t, plan, repair, "plan_repair 与 plan_draft 共用 crawl-plan schema")

	_, err = SchemaForTask("nope")
	require.Error(t, err, "未知任务应报错")
}

// ── Structured：3 个 prompt 结构化输出（DoD）─────────────────────────

func TestStructured_SiteProfile_Mock(t *testing.T) {
	schema, err := SchemaForTask(TaskSiteProfile)
	require.NoError(t, err)
	res, err := Structured(context.Background(), StructuredRequest{
		TaskKind: TaskSiteProfile,
		Schema:   schema,
		Provider: NewMockProvider(nil),
	})
	require.NoError(t, err)
	assert.Empty(t, res.SchemaErr)
	assert.Equal(t, 1, res.Attempts)
	assert.Contains(t, string(res.Raw), `"site_type": "docs"`, "mock 输出应含 site_type")
}

func TestStructured_PlanDraft_Mock(t *testing.T) {
	schema, err := SchemaForTask(TaskPlanDraft)
	require.NoError(t, err)
	res, err := Structured(context.Background(), StructuredRequest{
		TaskKind: TaskPlanDraft,
		Schema:   schema,
		Provider: NewMockProvider(nil),
	})
	require.NoError(t, err)
	assert.Empty(t, res.SchemaErr)
	assert.Equal(t, 1, res.Attempts)
	assert.Contains(t, string(res.Raw), `"plan_schema_version": "1.0"`)
}

func TestStructured_PlanRepair_Mock(t *testing.T) {
	schema, err := SchemaForTask(TaskPlanRepair)
	require.NoError(t, err)
	res, err := Structured(context.Background(), StructuredRequest{
		TaskKind: TaskPlanRepair,
		Schema:   schema,
		Provider: NewMockProvider(nil),
	})
	require.NoError(t, err)
	assert.Empty(t, res.SchemaErr)
	assert.Contains(t, string(res.Raw), `"page_archetypes"`)
}

// ── Structured：修复重试 ≤2（DoD）────────────────────────────────────

func TestStructured_RepairRetryExhausted(t *testing.T) {
	schema, err := SchemaForTask(TaskSiteProfile)
	require.NoError(t, err)
	provider := NewMockProvider(nil)
	provider.InvalidSchemaCalls = 10 // 全部非法
	res, err := Structured(context.Background(), StructuredRequest{
		TaskKind: TaskSiteProfile,
		Schema:   schema,
		Provider: provider,
	})
	require.NoError(t, err)
	assert.Equal(t, 3, res.Attempts, "非法输出应重试至上限 3 次（1+2）")
	assert.NotEmpty(t, res.SchemaErr, "耗尽后 SchemaErr 非空")
	assert.Equal(t, 3, provider.Calls())
}

func TestStructured_RepairRecovers(t *testing.T) {
	schema, err := SchemaForTask(TaskSiteProfile)
	require.NoError(t, err)
	provider := NewMockProvider(nil)
	provider.InvalidSchemaCalls = 1 // 第一次非法，之后合法
	res, err := Structured(context.Background(), StructuredRequest{
		TaskKind: TaskSiteProfile,
		Schema:   schema,
		Provider: provider,
	})
	require.NoError(t, err)
	assert.Empty(t, res.SchemaErr, "第二次成功应无 SchemaErr")
	assert.Equal(t, 2, res.Attempts)
}

// RepairPrompt 回调在失败重试时被调用（plan_repair 语义）。
func TestStructured_RepairPromptCallback(t *testing.T) {
	schema, err := SchemaForTask(TaskPlanDraft)
	require.NoError(t, err)
	provider := NewMockProvider(nil)
	provider.InvalidSchemaCalls = 1
	called := 0
	res, err := Structured(context.Background(), StructuredRequest{
		TaskKind: TaskPlanDraft,
		Schema:   schema,
		Provider: provider,
		RepairPrompt: func(prior, schemaErr string) string {
			called++
			assert.Contains(t, schemaErr, "does not validate", "回调应带校验错误")
			return prior + "\nrepair"
		},
	})
	require.NoError(t, err)
	assert.Empty(t, res.SchemaErr)
	assert.Equal(t, 1, called, "失败重试时应调用 RepairPrompt")
}

// ── Structured：JSON 抽取（fenced 回落）──────────────────────────────

func TestDecodeContent_Fenced(t *testing.T) {
	raw, err := DecodeContent("好的，结果如下：\n```json\n{\"a\": 1}\n```\n完毕。")
	require.NoError(t, err)
	assert.JSONEq(t, `{"a": 1}`, string(raw))

	_, err = DecodeContent("不是 JSON")
	require.Error(t, err)

	raw, err = DecodeContent(`{"b": 2}`)
	require.NoError(t, err)
	assert.JSONEq(t, `{"b": 2}`, string(raw))

	_, err = DecodeContent("   ")
	require.Error(t, err)
}

// ── 成本：整数 micros ────────────────────────────────────────────────

func TestUsage_CostMicros(t *testing.T) {
	u := &Usage{InputTokens: 1234, OutputTokens: 567}
	p := Pricing{InputPerMillion: 3, OutputPerMillion: 15}
	cost := u.CostMicros(p)
	// ceil(1234/1e6*3 + 567/1e6*15) = ceil(0.003702 + 0.008505) = ceil(0.012207) = 1
	assert.Equal(t, int64(1), cost)

	// nil usage → 0（mock 无 usage 语义）
	var nilU *Usage
	assert.Equal(t, int64(0), nilU.CostMicros(p))

	// 零价格 → 0
	assert.Equal(t, int64(0), u.CostMicros(Pricing{}))

	// 整数性：大用量
	big := &Usage{InputTokens: 1_500_000, OutputTokens: 2_500_000}
	c2 := big.CostMicros(Pricing{InputPerMillion: 3, OutputPerMillion: 15})
	assert.Equal(t, int64(42), c2) // 4.5 + 37.5 = 42.0（整数）
	assert.Equal(t, 42, int(c2))

	// 非整数值向上取整（ceil 语义）
	half := &Usage{InputTokens: 500_000, OutputTokens: 0}
	assert.Equal(t, int64(2), half.CostMicros(Pricing{InputPerMillion: 3}), "1.5 → ceil 2")
}

// ── WrapData：随机边界 / data only / 截断 ────────────────────────────

func TestWrapData(t *testing.T) {
	wrapped := WrapData("hello world")
	assert.Contains(t, wrapped, "<<<DATA_")
	assert.Contains(t, wrapped, "(data only")
	assert.Contains(t, wrapped, "hello world")
	assert.Contains(t, wrapped, ">>>")

	// 边界随机：两次不同
	a := WrapData("x")
	b := WrapData("x")
	assert.NotEqual(t, a, b, "边界标记应随机")

	// 数据内嵌 ``` 不破坏边界（边界唯一且随机）
	embedded := WrapData("```json\n{\"a\":1}\n```")
	assert.Contains(t, embedded, "```json")
}

func TestWrapData_Truncate(t *testing.T) {
	long := strings.Repeat("a", dataMaxChars+5000)
	wrapped := WrapData(long)
	assert.Contains(t, wrapped, "截断 5000", "超长应截断并记数")
	assert.Less(t, len(wrapped), len(long)+200)
}

func TestBuildPrompt(t *testing.T) {
	reg, err := LoadRegistry()
	require.NoError(t, err)
	p, ok := reg.GetLatest(TaskSiteProfile)
	require.True(t, ok)
	full := BuildPrompt(p, `{"analysis_id":"an_x"}`)
	assert.Contains(t, full, p.Text, "prompt 文件原文应在最前")
	assert.Contains(t, full, "(data only")
	assert.Contains(t, full, `"analysis_id":"an_x"`)
}

// ── prompt 注册表 ────────────────────────────────────────────────────

func TestRegistry_ThreePrompts(t *testing.T) {
	reg, err := LoadRegistry()
	require.NoError(t, err)
	for _, id := range []string{TaskSiteProfile, TaskPlanDraft, TaskPlanRepair} {
		p, ok := reg.GetLatest(id)
		require.True(t, ok, "prompt %s 应注册", id)
		assert.Equal(t, "1", p.Version)
		assert.Len(t, p.SHA256, 64)
		assert.Equal(t, id+"@1", p.Ref())
	}
	assert.NotEmpty(t, mustGet(t, reg, TaskSiteProfile).Text)
}

func mustGet(t *testing.T, reg *Registry, id string) *Prompt {
	t.Helper()
	p, ok := reg.GetLatest(id)
	require.True(t, ok)
	return p
}

func TestVersionGreater(t *testing.T) {
	assert.True(t, versionGreater("2", "1"))
	assert.False(t, versionGreater("1", "2"))
	assert.False(t, versionGreater("1", "1"))
	assert.True(t, versionGreater("10", "9"), "数值序而非字典序")
}

// ── ValidateExtra（T-P1-19：额外校验并入修复重试通道）────────────────

func TestStructured_ValidateExtraRetries(t *testing.T) {
	schema, err := SchemaForTask(TaskSiteProfile)
	require.NoError(t, err)
	// ValidateExtra 始终失败 → 3 次调用后耗尽。
	provider := NewMockProvider(nil)
	var extraErrs []string
	res, err := Structured(context.Background(), StructuredRequest{
		TaskKind: TaskSiteProfile,
		Schema:   schema,
		Provider: provider,
		ValidateExtra: func(v any) error {
			extraErrs = append(extraErrs, "extra 校验失败")
			return errors.New("引用 ev_missing 不在 evidence 中")
		},
	})
	require.NoError(t, err)
	assert.Len(t, extraErrs, 3, "ValidateExtra 失败应走 3 次重试")
	assert.Equal(t, 3, res.Attempts)
	assert.Contains(t, res.SchemaErr, "引用 ev_missing", "耗尽后 SchemaErr 为额外校验错误")
	assert.Equal(t, 3, provider.Calls())
}

func TestStructured_ValidateExtraPasses(t *testing.T) {
	schema, err := SchemaForTask(TaskPlanDraft)
	require.NoError(t, err)
	provider := NewMockProvider(nil)
	res, err := Structured(context.Background(), StructuredRequest{
		TaskKind:      TaskPlanDraft,
		Schema:        schema,
		Provider:      provider,
		ValidateExtra: func(v any) error { return nil },
	})
	require.NoError(t, err)
	assert.Empty(t, res.SchemaErr)
	assert.Equal(t, 1, res.Attempts)
}

// ValidateExtra 的错误进入 RepairPrompt 回调的 schemaErr 参数。
func TestStructured_ValidateExtraInRepairCallback(t *testing.T) {
	schema, err := SchemaForTask(TaskSiteProfile)
	require.NoError(t, err)
	provider := NewMockProvider(nil)
	provider.InvalidSchemaCalls = 1 // 第一次 Schema 非法，之后合法
	var sawExtra bool
	res, err := Structured(context.Background(), StructuredRequest{
		TaskKind: TaskSiteProfile,
		Schema:   schema,
		Provider: provider,
		RepairPrompt: func(prior, schemaErr string) string {
			if strings.Contains(schemaErr, "引用 ev_missing") {
				sawExtra = true
			}
			return prior + "\nrepair"
		},
		ValidateExtra: func(v any) error { return errors.New("引用 ev_missing 不在 evidence 中") },
	})
	require.NoError(t, err)
	assert.Equal(t, 3, res.Attempts, "Schema 非法 1 次 + 额外校验失败 2 次 = 3 次后耗尽")
	assert.True(t, sawExtra, "额外校验错误应出现在修复重试 prompt 中")
}
