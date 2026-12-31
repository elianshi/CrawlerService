/**
 * 契约 → 前端类型（T-P1-15）。
 * 1) openapi-typescript 从 contracts/openapi/control-api.yaml 生成 src/api/generated/openapi.d.ts（含 paths，按 operationId 命名）；
 * 2) 内联 schema（JSON Schema 子集）派生为 src/api/generated/schemas.d.ts：CrawlPlan / SiteProfile / 分析事件信封；
 * 3) src/api/types.ts 只做展示派生，不重命名契约字段。
 * CI 用 `npm run gen:api` + `git diff --exit-code` 校验无漂移。
 */
import { execFileSync } from 'node:child_process'
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, relative, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const here = dirname(fileURLToPath(import.meta.url))
const webRoot = resolve(here, '..')
const repoRoot = resolve(webRoot, '..')
const outDir = resolve(webRoot, 'src/api/generated')

const contracts = {
  openapi: relative(webRoot, resolve(repoRoot, 'contracts/openapi/control-api.yaml')),
  plan: relative(webRoot, resolve(repoRoot, 'contracts/crawl-plan.schema.json')),
  profile: relative(webRoot, resolve(repoRoot, 'contracts/site-profile.schema.json')),
  events: relative(webRoot, resolve(repoRoot, 'contracts/events/analysis.schema.json')),
}

mkdirSync(outDir, { recursive: true })

const openapiOut = resolve(outDir, 'openapi.d.ts')
execFileSync(
  process.execPath,
  [
    resolve(webRoot, 'node_modules/openapi-typescript/bin/cli.js'),
    contracts.openapi,
    '-o',
    openapiOut,
  ],
  { stdio: 'inherit', cwd: webRoot },
)

// openapi-typescript 会把被 $ref 的 schema 文件自身的 `$defs` 渲染成对象属性（如 crawl-plan.schema 的 $defs）。
// 这是 schema 元数据而非数据字段，剥掉以免污染视图类型。
{
  let text = readFileSync(openapiOut, 'utf8')
  let index = text.indexOf('$defs: {')
  while (index !== -1) {
    let depth = 0
    let end = -1
    for (let i = index + '$defs: '.length; i < text.length; i += 1) {
      const ch = text[i]
      if (ch === '{') depth += 1
      else if (ch === '}') {
        depth -= 1
        if (depth === 0) {
          end = i + 1
          break
        }
      }
    }
    if (end === -1) break
    // 连同前置的换行/缩进与后继分隔符（逗号或分号）一起删；若删除后留下 `;;` 收敛为 `;`
    let start = index
    while (start > 0 && (text[start - 1] === ' ' || text[start - 1] === '\t')) start -= 1
    if (text[start - 1] === '\n') start -= 1
    let after = end
    while (after < text.length && (text[after] === ' ' || text[after] === '\t')) after += 1
    if (text[after] === ',' || text[after] === ';') after += 1
    if (text[after] === ';') after += 1
    text = text.slice(0, start) + text.slice(after)
    index = text.indexOf('$defs: {')
  }
  writeFileSync(openapiOut, text)
}

// ---------- 内联 JSON Schema（子集）→ TS ----------

const DEF_RE = /#\/\$defs\/([A-Za-z0-9_]+)/g

function refName(ref) {
  return ref.replace(DEF_RE, '$1')
}

function tsType(schema, defs, depth = 0) {
  if (depth > 14) return 'unknown'
  if (!schema || typeof schema !== 'object') return 'unknown'
  if (typeof schema.$ref === 'string') return defTypeName(refName(schema.$ref), defs)
  if (schema.const !== undefined) return JSON.stringify(schema.const)
  if (Array.isArray(schema.enum)) return schema.enum.map((v) => JSON.stringify(v)).join(' | ')
  if (Array.isArray(schema.type)) {
    return schema.type.map((t) => tsType({ ...schema, type: t }, defs, depth + 1)).join(' | ')
  }
  const union = [schema.oneOf, schema.anyOf].find((v) => Array.isArray(v))
  if (union) return union.map((s) => tsType(s, defs, depth + 1)).join(' | ')
  if (Array.isArray(schema.allOf)) {
    const parts = schema.allOf.map((s) => tsType(s, defs, depth + 1))
    const unique = [...new Set(parts.filter((p) => p !== 'unknown' && p !== 'null'))]
    return unique.length ? (unique.length === 1 ? unique[0] : `(${unique.join(' & ')})`) : 'unknown'
  }
  switch (schema.type) {
    case 'string':
      return 'string'
    case 'integer':
    case 'number':
      return 'number'
    case 'boolean':
      return 'boolean'
    case 'null':
      return 'null'
    case 'array':
      return `Array<${tsType(schema.items, defs, depth + 1)}>`
    case 'object': {
      if (!schema.properties) return 'Record<string, unknown>'
      const required = new Set(Array.isArray(schema.required) ? schema.required : [])
      const body = Object.entries(schema.properties).map(([key, value]) => {
        const optional = required.has(key) ? '' : '?'
        return `  ${propName(key)}${optional}: ${tsType(value, defs, depth + 1)}`
      })
      return `{\n${body.join(',\n')}\n}`
    }
    default:
      return 'unknown'
  }
}

function propName(key) {
  return /^[_A-Za-z][$\w]*$/.test(key) ? key : JSON.stringify(key)
}

/** $ref 目标在生成产物里的实际类型名（$defs 键 → PascalCase；避免 urlPattern/UrlPattern 漂移）。 */
function defTypeName(name, defs) {
  if (name in defs) return toPascal(name)
  return name
}

function toPascal(name) {
  return name
    .split(/[^A-Za-z0-9]+/)
    .filter(Boolean)
    .map((part) => part[0].toUpperCase() + part.slice(1))
    .join('')
}

/** 展开所有 $defs 为具名类型，再输出根类型。 */
function emitSchemaFile(schema, rootName, header) {
  const defs = schema.$defs ?? schema.definitions ?? {}
  const indent = (text) =>
    text
      .split('\n')
      .map((line, i) => (i === 0 ? line : `  ${line}`))
      .join('\n')
  const blocks = Object.entries(defs).map(([name, value]) => {
    const rendered = tsType(value, defs)
    const label = `type ${toPascal(name)}`
    return rendered.includes('\n')
      ? `export ${label} = ${indent(rendered)}`
      : `export ${label} = ${rendered}`
  })
  // 根类型：剥掉 schema 自身元数据键（$defs/$id/title/description 等），只保留数据属性
  const rootSchema = { ...schema }
  for (const key of Object.keys(defs)) delete rootSchema[key]
  for (const key of ['$id', '$schema', '$defs', 'definitions', 'title', 'description'])
    delete rootSchema[key]
  const root = tsType(rootSchema, defs)
  const rootBlock = root.includes('\n')
    ? `export type ${rootName} = ${indent(root)}`
    : `export type ${rootName} = ${root}`
  return `${header}\n${blocks.join('\n\n')}\n\n${rootBlock}\n`
}

const planSchema = JSON.parse(readFileSync(resolve(webRoot, contracts.plan), 'utf8'))
const profileSchema = JSON.parse(readFileSync(resolve(webRoot, contracts.profile), 'utf8'))
const eventsSchema = JSON.parse(readFileSync(resolve(webRoot, contracts.events), 'utf8'))

writeFileSync(
  resolve(outDir, 'plan.schema.d.ts'),
  emitSchemaFile(
    planSchema,
    'CrawlPlan',
    '/** 由 contracts/crawl-plan.schema.json 生成（scripts/gen-api.mjs）；勿手改。 */',
  ),
)
writeFileSync(
  resolve(outDir, 'site-profile.schema.d.ts'),
  emitSchemaFile(
    profileSchema,
    'SiteProfile',
    '/** 由 contracts/site-profile.schema.json 生成（scripts/gen-api.mjs）；勿手改。 */',
  ),
)
writeFileSync(
  resolve(outDir, 'events.schema.d.ts'),
  emitSchemaFile(
    eventsSchema,
    'AnalysisEventEnvelope',
    '/** 由 contracts/events/analysis.schema.json 生成（scripts/gen-api.mjs）；勿手改。信封字段见 AnalysisEventEnvelope。 */',
  ),
)

writeFileSync(
  resolve(outDir, 'index.ts'),
  [
    '/** 契约派生类型入口：openapi（paths/components）+ 三个 schema。业务模块从这里取类型。 */',
    "export type * from './openapi'",
    "export * from './plan.schema'",
    "export * from './site-profile.schema'",
    "export * from './events.schema'",
    '',
  ].join('\n'),
)

console.log(`gen:api ok → ${relative(repoRoot, openapiOut)}、schemas（plan/profile/events）`)
