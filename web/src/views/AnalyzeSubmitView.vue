<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import CsButton from '../components/base/CsButton.vue'
import CsCheckbox from '../components/base/CsCheckbox.vue'
import CsErrorSummary from '../components/base/CsErrorSummary.vue'
import CsField from '../components/base/CsField.vue'
import CsTextInput from '../components/base/CsTextInput.vue'
import CsTextarea from '../components/base/CsTextarea.vue'
import { createAnalysis } from '../api/analyses'
import { texts } from '../i18n/texts'
import type { CreateAnalysisRequest } from '../api/types'

/**
 * U1 提交页（US-1；u1-submit.md）。
 * 前端只做语法与协议预校验，DNS/私网/重定向判定以后端 URL Guard 为准；
 * 提交用 Idempotency-Key（新提交重新生成，重试沿用），201 后跳 /analyses/:analysisId。
 */

const router = useRouter()
const INTENT_MAX = 500
const LANGUAGE_OPTIONS = [
  { value: 'zh-CN', label: 'zh-CN 简体中文' },
  { value: 'zh-TW', label: 'zh-TW 繁体中文' },
  { value: 'en', label: 'en 英语' },
  { value: 'ja', label: 'ja 日语' },
  { value: 'ko', label: 'ko 韩语' },
  { value: 'de', label: 'de 德语' },
  { value: 'fr', label: 'fr 法语' },
  { value: 'es', label: 'es 西班牙语' },
]

const form = reactive({
  url: '',
  intent: '',
  autoLanguage: true,
  languages: [] as string[],
  maxPages: '',
  budgetUsd: '',
})

const advancedOpen = ref(false)
const submitting = ref(false)
const slowSubmit = ref(false)
const submitError = ref<unknown>(null)
const urlTouched = ref(false)
const idempotencyKey = ref(newIdempotencyKey())
const urlInput = ref<InstanceType<typeof CsTextInput> | null>(null)

let slowTimer: ReturnType<typeof setTimeout> | undefined

const urlError = computed(() => {
  const value = form.url.trim()
  if (!value) return urlTouched.value ? texts.u1.url.errEmpty : null
  if (value.length > 2048) return texts.u1.url.errTooLong
  if (/\/\//.test(value.slice(value.indexOf('//') + 2))) {
    // user:pass@ 形式
    const authority = value.slice(value.indexOf('//') + 2).split('/')[0] ?? ''
    if (authority.includes('@')) return texts.u1.url.errCredentials
  }
  let parsed: URL
  try {
    parsed = new URL(value)
  } catch {
    return texts.u1.url.errNotAbsolute
  }
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') return texts.u1.url.errScheme
  return null
})

const intentError = computed(() =>
  form.intent.length > INTENT_MAX ? texts.u1.intent.errTooLong : null,
)
const maxPagesError = computed(() => {
  if (form.maxPages === '') return null
  const value = Number(form.maxPages)
  if (!Number.isInteger(value) || value < 1) return texts.u1.adv.maxPagesErr
  return null
})
const budgetError = computed(() => {
  if (form.budgetUsd === '') return null
  const value = Number(form.budgetUsd)
  if (Number.isNaN(value) || value < 0) return texts.u1.adv.budgetErr
  return null
})

const canSubmit = computed(
  () =>
    !urlError.value &&
    !intentError.value &&
    !maxPagesError.value &&
    !budgetError.value &&
    form.url.trim() !== '',
)

const advancedSummary = computed(() => {
  const lang = form.autoLanguage
    ? '自动'
    : form.languages.length
      ? form.languages.join('+')
      : '未选'
  const pages = form.maxPages === '' ? '默认' : `${form.maxPages} 页`
  const cost = form.budgetUsd === '' ? '$0.10' : `$${Number(form.budgetUsd).toFixed(2)}`
  return texts.u1.adv.dynamic([`语言 ${lang}`, `页数上限 ${pages}`, `LLM 预算 ${cost}`])
})

function toggleLanguage(value: string, checked: boolean) {
  if (checked) {
    form.autoLanguage = false
    if (!form.languages.includes(value)) form.languages.push(value)
  } else {
    form.languages = form.languages.filter((item) => item !== value)
    if (form.languages.length === 0) form.autoLanguage = true
  }
}

function clearForm() {
  form.url = ''
  form.intent = ''
  form.autoLanguage = true
  form.languages = []
  form.maxPages = ''
  form.budgetUsd = ''
  submitError.value = null
  urlTouched.value = false
  idempotencyKey.value = newIdempotencyKey()
  focusUrl()
}

async function submit() {
  urlTouched.value = true
  if (!canSubmit.value || submitting.value) {
    if (urlError.value) focusUrl()
    return
  }
  submitting.value = true
  submitError.value = null
  slowSubmit.value = false
  slowTimer = setTimeout(() => (slowSubmit.value = true), 2000)

  const body: CreateAnalysisRequest = { url: form.url.trim() }
  if (form.intent.trim()) body.intent = form.intent.trim()
  const options: NonNullable<CreateAnalysisRequest['options']> = { auto_approve: false }
  if (!form.autoLanguage && form.languages.length) options.language_hints = [...form.languages]
  if (form.maxPages !== '') options.max_pages = Number(form.maxPages)
  if (form.budgetUsd !== '')
    options.max_llm_cost_micros = Math.round(Number(form.budgetUsd) * 1_000_000)
  const hasOptions =
    options.language_hints !== undefined ||
    options.max_pages !== undefined ||
    options.max_llm_cost_micros !== undefined
  if (hasOptions) body.options = options

  try {
    const created = await createAnalysis(body, idempotencyKey.value)
    void router.push(`/analyses/${created.analysis_id}`)
  } catch (error) {
    submitError.value = error
    // 失败后保留已填内容；下次提交换新 key（避免同一 key 重放旧结果）
    idempotencyKey.value = newIdempotencyKey()
  } finally {
    submitting.value = false
    if (slowTimer) clearTimeout(slowTimer)
    slowSubmit.value = false
  }
}

function onIntentKeydown(event: KeyboardEvent) {
  if (event.key === 'Enter' && (event.ctrlKey || event.metaKey)) {
    event.preventDefault()
    void submit()
  }
}

/** 焦点移到 URL 输入（提交被拒或校验失败时）。 */
function focusUrl(): void {
  urlInput.value?.$el?.focus()
}

function newIdempotencyKey(): string {
  return typeof crypto !== 'undefined' && 'randomUUID' in crypto
    ? crypto.randomUUID()
    : `idem-${Date.now()}-${Math.random().toString(36).slice(2)}`
}
</script>

<template>
  <div class="py-[var(--space-8)]">
    <div class="w-full max-w-[720px]">
      <p
        class="font-mono text-[length:var(--text-xs)] tracking-[var(--tracking-wide)] text-[var(--ink-faint)]"
      >
        {{ texts.u1.eyebrow }}
      </p>
      <h1 class="mt-2 text-[length:var(--text-2xl)] leading-[var(--leading-2xl)]">
        {{ texts.u1.title }}
      </h1>
      <p class="mt-2 max-w-[var(--measure)] text-[var(--ink-muted)]">{{ texts.u1.subtitle }}</p>

      <form class="mt-[var(--space-7)] flex flex-col gap-[var(--space-6)]" @submit.prevent="submit">
        <CsField
          :label="texts.u1.url.label"
          :hint="texts.u1.url.help"
          required
          for-id="u1-url"
          hint-id="u1-url-help"
          error-id="u1-url-error"
        >
          <CsTextInput
            id="u1-url"
            ref="urlInput"
            v-model="form.url"
            type="url"
            input-mode="url"
            autocomplete="off"
            :spellcheck="false"
            :placeholder="texts.u1.url.placeholder"
            :invalid="Boolean(urlError)"
            :described-by="urlError ? 'u1-url-error' : 'u1-url-help'"
            mono
            @blur="urlTouched = true"
            @keydown.enter.prevent="submit"
          />
          <p
            v-if="urlError"
            id="u1-url-error"
            data-testid="u1-url-error"
            class="text-[length:var(--text-sm)] text-[var(--danger)]"
          >
            {{ urlError }}
          </p>
        </CsField>

        <CsField
          :label="texts.u1.intent.label"
          :hint="texts.u1.intent.help"
          for-id="u1-intent"
          hint-id="u1-intent-help"
        >
          <CsTextarea
            id="u1-intent"
            v-model="form.intent"
            :rows="3"
            :maxlength="INTENT_MAX"
            :placeholder="texts.u1.intent.placeholder"
            :invalid="Boolean(intentError)"
            described-by="u1-intent-help"
            @keydown="onIntentKeydown"
          />
          <p v-if="intentError" class="text-[length:var(--text-sm)] text-[var(--danger)]">
            {{ intentError }}
          </p>
        </CsField>

        <div class="rounded-[var(--radius-sm)] border border-[var(--border)]">
          <button
            id="u1-adv-toggle"
            type="button"
            class="cs-focus flex w-full items-center justify-between gap-2 px-4 py-3 text-left"
            :aria-expanded="advancedOpen"
            data-testid="u1-adv-toggle"
            @click="advancedOpen = !advancedOpen"
          >
            <span class="text-[length:var(--text-base)] font-medium">
              {{ texts.u1.adv.summary }}
              <span class="ml-2 text-[length:var(--text-sm)] font-normal text-[var(--ink-muted)]">
                {{ advancedSummary }}
              </span>
            </span>
            <span
              aria-hidden="true"
              class="transition-transform duration-[var(--dur-2)]"
              :class="advancedOpen ? 'rotate-180' : ''"
              >▾</span
            >
          </button>
          <div
            v-show="advancedOpen"
            class="grid gap-[var(--space-5)] border-t border-[var(--border)] px-4 py-4 md:grid-cols-2"
          >
            <fieldset class="flex flex-col gap-2">
              <legend class="text-[length:var(--text-base)] font-medium">
                {{ texts.u1.adv.langLabel }}
              </legend>
              <CsCheckbox
                :model-value="form.autoLanguage"
                data-testid="u1-lang-auto"
                @update:model-value="form.autoLanguage = $event"
              >
                {{ texts.u1.adv.langAuto }}
              </CsCheckbox>
              <CsCheckbox
                v-for="option in LANGUAGE_OPTIONS"
                :id="`u1-lang-${option.value}`"
                :key="option.value"
                :model-value="form.languages.includes(option.value)"
                :data-testid="`u1-lang-${option.value}`"
                @update:model-value="toggleLanguage(option.value, $event)"
              >
                {{ option.label }}
              </CsCheckbox>
            </fieldset>

            <CsField
              :label="texts.u1.adv.maxPagesLabel"
              :hint="texts.u1.adv.maxPagesHelp"
              for-id="u1-max-pages"
              hint-id="u1-max-pages-help"
            >
              <CsTextInput
                id="u1-max-pages"
                v-model="form.maxPages"
                type="number"
                input-mode="numeric"
                placeholder="默认（系统估算）"
                :invalid="Boolean(maxPagesError)"
                :described-by="maxPagesError ? 'u1-max-pages-error' : 'u1-max-pages-help'"
              />
              <p
                v-if="maxPagesError"
                id="u1-max-pages-error"
                class="text-[length:var(--text-sm)] text-[var(--danger)]"
              >
                {{ maxPagesError }}
              </p>
            </CsField>

            <CsField
              :label="texts.u1.adv.budgetLabel"
              :hint="texts.u1.adv.budgetHelp"
              for-id="u1-llm-budget"
              hint-id="u1-llm-budget-help"
            >
              <CsTextInput
                id="u1-llm-budget"
                v-model="form.budgetUsd"
                type="number"
                input-mode="decimal"
                placeholder="0.10"
                :invalid="Boolean(budgetError)"
                :described-by="budgetError ? 'u1-llm-budget-error' : 'u1-llm-budget-help'"
              />
              <p v-if="budgetError" class="text-[length:var(--text-sm)] text-[var(--danger)]">
                {{ budgetError }}
              </p>
            </CsField>
          </div>
        </div>

        <CsErrorSummary v-if="submitError" :error="submitError" title="提交被拒" />

        <div
          class="flex items-center justify-between gap-3 border-t border-[var(--border)] pt-[var(--space-4)]"
        >
          <p v-if="!canSubmit" class="text-[length:var(--text-sm)] text-[var(--ink-faint)]">
            {{ texts.u1.submitDisabledReason }}
          </p>
          <p v-else-if="slowSubmit" class="text-[length:var(--text-sm)] text-[var(--ink-faint)]">
            {{ texts.u1.submitSlowHint }}
          </p>
          <span v-else />
          <div class="flex items-center gap-2">
            <CsButton variant="ghost" @click="clearForm">{{ texts.u1.clear }}</CsButton>
            <CsButton
              variant="primary"
              size="lg"
              type="submit"
              :loading="submitting"
              :disabled="!canSubmit"
              data-testid="u1-submit"
            >
              {{ submitting ? texts.u1.submitBusy : texts.u1.submit }}
            </CsButton>
          </div>
        </div>
      </form>
    </div>
  </div>
</template>
