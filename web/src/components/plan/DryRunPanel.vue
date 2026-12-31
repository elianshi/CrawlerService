<script setup lang="ts">
import { computed } from 'vue'
import CsBadge from '../base/CsBadge.vue'
import CsSpinner from '../base/CsSpinner.vue'
import { formatCostMicros, formatDateTime, formatDuration } from '../../api/types'
import { texts } from '../../i18n/texts'
import type { DryRunSummary, RevisionItem } from '../../api/types'

/**
 * 干跑面板（u2-plan-review.md §4.2 / T-P1-25）：状态与摘要、检查项列表（失败展开详情）、
 * 估算（页数/时长/成本/抽样产出）、自动修订记录（每轮 diff：原值→新值 + 原因）。
 * 进行中：检查项逐条出现、估算显示「—」、不推挤已读内容。
 */
const props = defineProps<{
  dryRun: DryRunSummary | null
  revisions: RevisionItem[]
  running?: boolean
}>()

const CHECK_LABEL: Record<string, string> = {
  schema: 'Schema 校验',
  selector_content: '选择器命中',
  scope_sanity: '范围仿真',
  budget_consistency: '预算一致性',
  extraction_yield: '抽取产出',
  regex_safety: '正则安全',
  fetch_mode: '抓取模式',
}

const statusBadge = computed(() => {
  if (props.running) return { tone: 'warning' as const, label: texts.u2.dry.running }
  switch (props.dryRun?.status) {
    case 'passed':
      return {
        tone: 'success' as const,
        label: texts.u2.dry.passed(
          props.revisions.filter((r) => r.source === 'dry_run_fix').length,
        ),
      }
    case 'failed':
      return { tone: 'danger' as const, label: texts.u2.dry.failed }
    case 'running':
      return { tone: 'warning' as const, label: texts.u2.dry.running }
    default:
      return { tone: 'neutral' as const, label: texts.u2.dry.notRun }
  }
})

const repairRounds = computed(() =>
  props.revisions
    .filter((item) => item.source === 'dry_run_fix' && item.changes && item.changes.length > 0)
    .sort((a, b) => (a.round ?? 0) - (b.round ?? 0)),
)

function changeText(value: unknown): string {
  if (value === undefined) return '—'
  if (typeof value === 'string') return value
  return JSON.stringify(value)
}
</script>

<template>
  <div class="flex flex-col gap-4">
    <div class="flex items-center gap-2">
      <CsSpinner v-if="props.running" :label="texts.u2.dry.running" />
      <CsBadge v-else :tone="statusBadge.tone">{{ statusBadge.label }}</CsBadge>
    </div>

    <template v-if="props.dryRun">
      <section>
        <h3 class="mb-2 text-[length:var(--text-sm)] font-medium text-[var(--ink-muted)]">
          {{ texts.u2.dryTab.checks }}
        </h3>
        <ol class="flex flex-col gap-1">
          <li
            v-for="check in props.dryRun.checks ?? []"
            :key="check.check_id"
            :data-testid="`u2-dry-check-${check.check_id}`"
            class="rounded-[var(--radius-xs)] px-2 py-1"
            :class="
              check.status === 'failed'
                ? 'bg-[var(--danger-tint)]'
                : check.status === 'requires_human'
                  ? 'bg-[var(--warning-tint)]'
                  : ''
            "
          >
            <div class="flex items-baseline gap-2">
              <span
                :class="
                  check.status === 'passed'
                    ? 'text-[var(--success)]'
                    : check.status === 'failed'
                      ? 'text-[var(--danger)]'
                      : 'text-[var(--warning)]'
                "
              >
                {{ check.status === 'passed' ? '✓' : check.status === 'failed' ? '✕' : '!' }}
              </span>
              <span class="text-[length:var(--text-base)]">{{
                CHECK_LABEL[check.check_id] ?? check.check_id
              }}</span>
              <span
                v-if="check.detail"
                class="text-[length:var(--text-sm)] text-[var(--ink-muted)]"
                >{{ check.detail }}</span
              >
            </div>
          </li>
        </ol>
      </section>

      <section data-testid="u2-dry-estimate">
        <h3 class="mb-2 text-[length:var(--text-sm)] font-medium text-[var(--ink-muted)]">
          {{ texts.u2.dryTab.estimate }}
        </h3>
        <dl class="grid grid-cols-2 gap-2 font-mono text-[length:var(--text-sm)] text-[var(--ink)]">
          <dt class="text-[var(--ink-muted)]">页数</dt>
          <dd>{{ props.dryRun.estimated_pages ?? '—' }}</dd>
          <dt class="text-[var(--ink-muted)]">时长</dt>
          <dd>{{ formatDuration(props.dryRun.estimated_duration_sec) }}</dd>
          <dt class="text-[var(--ink-muted)]">LLM 成本</dt>
          <dd>{{ formatCostMicros(props.dryRun.estimated_llm_cost_micros) }}</dd>
        </dl>
        <div v-if="props.dryRun.sample_yield?.length" class="mt-3">
          <h4 class="mb-1 text-[length:var(--text-sm)] font-medium text-[var(--ink-muted)]">
            {{ texts.u2.dryTab.sampleYield }}
          </h4>
          <ul class="flex flex-col gap-1">
            <li
              v-for="sample in props.dryRun.sample_yield"
              :key="sample.url"
              class="font-mono text-[length:var(--text-xs)] text-[var(--ink)]"
            >
              {{ sample.url }} · {{ sample.markdown_chars }} 字 · 质量 {{ sample.quality }}
            </li>
          </ul>
        </div>
      </section>
    </template>

    <p v-else-if="!props.running" class="text-[length:var(--text-sm)] text-[var(--ink-muted)]">
      {{ texts.u2.dryTab.notRun }}
    </p>

    <section v-if="repairRounds.length">
      <h3 class="mb-2 text-[length:var(--text-sm)] font-medium text-[var(--ink-muted)]">
        {{ texts.u2.dryTab.repairs }}（{{ repairRounds.length }} 轮）
      </h3>
      <ol class="flex flex-col gap-2">
        <li
          v-for="(round, index) in repairRounds"
          :key="round.version"
          :data-testid="`u2-repair-row-${index + 1}`"
          class="rounded-[var(--radius-xs)] border border-[var(--border)] p-2"
        >
          <p class="font-mono text-[length:var(--text-xs)] text-[var(--ink-muted)]">
            轮 {{ round.round ?? index + 1 }} · {{ formatDateTime(round.created_at) }}
            <template v-if="round.note"> · {{ round.note }}</template>
          </p>
          <ul class="mt-1 flex flex-col gap-1">
            <li
              v-for="change in round.changes"
              :key="change.path"
              class="text-[length:var(--text-sm)]"
            >
              <code class="font-mono text-[length:var(--text-xs)] text-[var(--ink-muted)]">{{
                change.path
              }}</code>
              <span
                class="ml-2 rounded-[var(--radius-xs)] bg-[var(--diff-del-bg)] px-1 font-mono text-[length:var(--text-xs)] text-[var(--diff-del-ink)] line-through"
              >
                {{ changeText(change.old_value) }}
              </span>
              <span class="mx-1 text-[var(--ink-faint)]">→</span>
              <span
                class="rounded-[var(--radius-xs)] bg-[var(--diff-add-bg)] px-1 font-mono text-[length:var(--text-xs)] text-[var(--diff-add-ink)]"
              >
                {{ changeText(change.new_value) }}
              </span>
              <span v-if="change.reason" class="ml-2 text-[var(--ink-muted)]">{{
                change.reason
              }}</span>
            </li>
          </ul>
        </li>
      </ol>
    </section>
  </div>
</template>
