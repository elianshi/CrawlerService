## 关联需求
- 用户故事 / 任务：US-x（或 issue 链接）
- 变更类型：feat / fix / chore / docs / test / refactor / ci

## 变更范围
- 改了什么（按服务 / 目录）：
- 明确不包含（非目标）：

## 契约与规范同步（勾选或说明不涉及）
- [ ] `specs/` 已同步（`ai-surface.json` / `mcp/tools.json` / `skills/`，影响 AI 可观察行为时必需）
- [ ] `docs/` 与 `contracts/` 已同步（接口 / 状态机 / 枚举 / 阈值变化时必需）
- [ ] `python scripts/check-ai-surface.py` 通过（贴输出）
- [ ] 若为里程碑证据，已更新 `MILESTONES.md`

## 测试与验证
- [ ] 本地 lint / test / build 通过（列出命令与结果）
- [ ] 新增/修改的测试对应用户故事的验收标准（Given/When/Then）：
- [ ] 安全底线相关测试（URL Guard / robots / 注入隔离 / 预算 / 凭据不落地）：

## 安全与数据
- [ ] 未提交密钥、Cookie、真实网页正文或客户数据
- [ ] 迁移（如有）带 up/down，未回写已合并的迁移
- [ ] 已同步更新 `.env.example`（新增/变更环境变量时）

## 可观测性
- [ ] 新增路径有结构化日志、指标；必要时更新运行手册

## 发布与回滚
- 影响面 / 风险等级：
- 回滚方式：

## 评审
- 评审人：tech-lead（必须）；涉及验收故事附 qa 质量结论
