/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/

/**
 * 画布「分组供应商可见性」的纯逻辑。
 *
 * 服务端 option `CanvasGroupProviderPolicy` 存的是:
 *   { "<分组>": { "mode": "all" | "only" | "except", "providers": ["builtin-kungai", ...] } }
 *
 * 语义:
 *   - all    :该分组看到画布配置的全部供应商(默认);
 *   - only   :只允许 providers 里的供应商(例如只留练功堂 kungai);
 *   - except :允许除 providers 以外的供应商(例如屏蔽 kungai)。
 *
 * 这里只做解析/序列化/校验,不发请求 —— 便于单测,也避免 UI 与存储格式耦合。
 */

export type ProviderPolicyMode = 'all' | 'only' | 'except'

export const PROVIDER_POLICY_MODES: ProviderPolicyMode[] = [
  'all',
  'only',
  'except',
]

export type GroupProviderPolicyRow = {
  group: string
  mode: ProviderPolicyMode
  providers: string[]
}

/** 画布客户端里承载远程目录的供应商 id(与服务端 catalog provider id 一致)。 */
export const CATALOG_PROVIDER_ID = 'builtin-kungai'

/** 画布客户端内置供应商(服务端 /api/canvas/admin/meta 下发)。 */
export type CanvasProviderOption = {
  id: string
  name: string
}

/**
 * 供应商 id 的合法形态,与服务端 canvas_setting.providerIDPattern 一致。
 *
 * 这条规则挡的是「把中文名/空格/逗号填进 id」这类必然不生效的值;
 * 合法但不在内置清单里的自定义 id 仍然允许。
 */
export const PROVIDER_ID_PATTERN = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/

/** 下拉与 chip 上显示的文案:中文名 + id,避免只看到名字分不清是哪一家。 */
export function providerOptionLabel(option: CanvasProviderOption): string {
  return option.name ? `${option.name}（${option.id}）` : option.id
}

/**
 * 找出策略里出现、但不在内置清单中的供应商 id。
 *
 * 不阻断保存:画布客户端允许用户自建供应商(id 由客户端生成),这些 id
 * 服务端不可能预知。这里只用来给管理员一个「可能拼错了」的提示 ——
 * 拼错的 id 永远不会被客户端任何一家供应商命中,策略会静默失效。
 */
export function unknownProviderIDs(
  rows: readonly GroupProviderPolicyRow[],
  known: readonly CanvasProviderOption[]
): string[] {
  const knownSet = new Set(known.map((option) => option.id))
  const seen = new Set<string>()
  const out: string[] = []
  for (const row of rows) {
    if (row.mode === 'all') continue
    for (const id of row.providers) {
      const trimmed = id.trim()
      if (!trimmed || knownSet.has(trimmed) || seen.has(trimmed)) continue
      seen.add(trimmed)
      out.push(trimmed)
    }
  }
  return out.sort()
}
/** 去空、去重并按字典序排序:与服务端归一化一致,往返不会产生无意义 diff。 */
export function normalizeProviderIDs(values: readonly string[]): string[] {
  const seen = new Set<string>()
  const out: string[] = []
  for (const value of values) {
    const id = value.trim()
    if (!id || seen.has(id)) continue
    seen.add(id)
    out.push(id)
  }
  return out.sort()
}

function parseMode(value: unknown): ProviderPolicyMode {
  if (typeof value !== 'string') return 'all'
  const mode = value.trim().toLowerCase()
  return PROVIDER_POLICY_MODES.includes(mode as ProviderPolicyMode)
    ? (mode as ProviderPolicyMode)
    : 'all'
}

/**
 * 把 option 的 JSON 文本解析成表格行。
 *
 * 脏数据一律降级(非法 JSON → 空表;未知 mode → all),不抛异常:这是管理端
 * 展示层,读不懂的配置应该还能被重写,而不是让整页崩掉。
 */
export function parseGroupProviderPolicy(
  raw: string | null | undefined
): GroupProviderPolicyRow[] {
  const text = (raw ?? '').trim()
  if (!text || text === 'null') return []

  let doc: unknown
  try {
    doc = JSON.parse(text)
  } catch {
    return []
  }
  if (!doc || typeof doc !== 'object' || Array.isArray(doc)) return []

  const rows: GroupProviderPolicyRow[] = []
  for (const [group, value] of Object.entries(doc as Record<string, unknown>)) {
    const name = group.trim()
    if (!name) continue
    const record =
      value && typeof value === 'object' && !Array.isArray(value)
        ? (value as Record<string, unknown>)
        : {}
    const mode = parseMode(record.mode)
    const providers =
      mode === 'all'
        ? []
        : normalizeProviderIDs(
            Array.isArray(record.providers)
              ? record.providers.filter(
                  (item): item is string => typeof item === 'string'
                )
              : []
          )
    rows.push({ group: name, mode, providers })
  }
  return rows.sort((a, b) => a.group.localeCompare(b.group))
}

/**
 * 把表格行序列化成 option 值。
 *
 * 空分组、以及 only/except 下没有供应商的行直接跳过 —— 保存前会先跑
 * validateGroupProviderPolicyRows,走到这里说明调用方已经确认过或主动丢弃。
 * mode=all 不写 providers,避免切换模式后残留旧 id。
 */
export function serializeGroupProviderPolicy(
  rows: readonly GroupProviderPolicyRow[]
): string {
  const doc: Record<string, { mode: ProviderPolicyMode; providers?: string[] }> =
    {}
  for (const row of rows) {
    const group = row.group.trim()
    if (!group) continue
    if (row.mode === 'all') {
      doc[group] = { mode: 'all' }
      continue
    }
    const providers = normalizeProviderIDs(row.providers)
    if (providers.length === 0) continue
    doc[group] = { mode: row.mode, providers }
  }
  return JSON.stringify(doc)
}

/**
 * 保存前校验。返回 null 表示通过;否则返回可直接展示的错误文案(调用方 t())。
 */
export function validateGroupProviderPolicyRows(
  rows: readonly GroupProviderPolicyRow[]
): string | null {
  const seen = new Set<string>()
  for (const row of rows) {
    const group = row.group.trim()
    if (!group) return '分组名不能为空'
    if (seen.has(group)) return '分组名重复'
    seen.add(group)
    if (row.mode === 'all') continue
    const providers = normalizeProviderIDs(row.providers)
    if (providers.length === 0) {
      return '选择「只允许」或「排除」时,必须勾选或填写至少一个供应商'
    }
    for (const id of providers) {
      if (!PROVIDER_ID_PATTERN.test(id)) {
        return `供应商 ID 不合法: ${id}(只允许字母、数字与 . _ -,且不超过 64 个字符)`
      }
    }
  }
  return null
}
