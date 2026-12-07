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
import {
  matchesOverviewStatusFilter,
  type CatalogStatusFilter,
} from '../components/overview-status-filter'
import type { CanvasCatalogOverviewRow } from '../types'
import { isOverviewGroupPriceConfigured } from './overview-price-format'

/** 状态筛选的取值:去掉「全部」—— 多选下「没选」就代表全部。 */
export type CatalogStatusValue = Exclude<CatalogStatusFilter, 'all'>

/**
 * 总览表的四组筛选条件。四组之间是「且」,同一组内是「或」:
 * 选了渠道 A、B + 分组 default,得到的是「走 A 或 B,且 default 分组有启用」的行。
 * 任何一组为空即该组不参与过滤。
 */
export type CatalogFilters = {
  /** 渠道 ID。存字符串是为了和下拉选项的 value 直接对齐,比较时不必来回转换。 */
  channels: string[]
  statuses: CatalogStatusValue[]
  /** 启用分组名 —— 行内有这个分组即命中(OR)。 */
  enableGroups: string[]
  /** 价格分组名 —— 该分组「已填过价格」才算命中(OR)。 */
  priceGroups: string[]
}

export const EMPTY_CATALOG_FILTERS: CatalogFilters = {
  channels: [],
  statuses: [],
  enableGroups: [],
  priceGroups: [],
}

export type CatalogFilterOption = {
  value: string
  label: string
  count: number
}

/** 状态档位的文案键:与状态列徽标同一套词,两处措辞必须一致。 */
const STATUS_LABEL_KEYS: Record<CatalogStatusValue, string> = {
  listed: '目录上架',
  unlisted: '目录下架',
  model_enabled: '模型启用',
  model_disabled: '模型停用',
}

// 未配置页签的行没有目录条目,状态列也不渲染上架徽标 —— 那两档不会出现在
// 它的下拉里(出现了只会筛出恒空的表,见 overview-status-filter 的注释)。
const STATUS_VALUES_BY_MODE: Record<
  'configured' | 'unconfigured',
  CatalogStatusValue[]
> = {
  configured: ['listed', 'unlisted', 'model_enabled', 'model_disabled'],
  unconfigured: ['model_enabled', 'model_disabled'],
}

export function hasActiveCatalogFilters(filters: CatalogFilters): boolean {
  return (
    filters.channels.length > 0 ||
    filters.statuses.length > 0 ||
    filters.enableGroups.length > 0 ||
    filters.priceGroups.length > 0
  )
}

/**
 * 行是否命中当前筛选。四组之间「且」,组内「或」。
 *
 * 分组价格这一组的口径与表格徽标一致:用 isOverviewGroupPriceConfigured 判断
 * 「已填过价格」,而不是只看 price != null —— 表达式计费和档位计费都没有单值
 * price,只认 price 会把它们误判成未配置。
 */
export function matchesCatalogFilters(
  filters: CatalogFilters,
  mode: 'configured' | 'unconfigured',
  row: CanvasCatalogOverviewRow
): boolean {
  // 响应里没有 channels(旧后端把 nil 切片 marshal 成 null,或被缓存的旧响应)
  // 时按「没有渠道」处理。在这里抛错会让整页白屏,而它只是筛选的一个维度。
  const rowChannels = Array.isArray(row.channels) ? row.channels : []
  if (filters.channels.length > 0) {
    const selected = new Set(filters.channels)
    if (!rowChannels.some((channel) => selected.has(String(channel.id)))) {
      return false
    }
  }
  if (filters.statuses.length > 0) {
    const hit = filters.statuses.some((status) =>
      matchesOverviewStatusFilter(status, mode, row)
    )
    if (!hit) return false
  }
  if (filters.enableGroups.length > 0) {
    if (!row.enable_groups.some((g) => filters.enableGroups.includes(g))) {
      return false
    }
  }
  if (filters.priceGroups.length > 0) {
    const selected = new Set(filters.priceGroups)
    const hit = row.group_prices.some(
      (gp) => selected.has(gp.group_name) && isOverviewGroupPriceConfigured(gp)
    )
    if (!hit) return false
  }
  return true
}

/**
 * 下拉选项由当前页签的行现算,不写死任何清单:
 * 渠道是运营方自己加的,分组是比例设置里配的,硬编码一份必然与库里的对不上。
 *
 * count 是「本页签内有多少行带这个值」,取的是未过滤的全量行 —— 筛选后数字
 * 不跟着变,否则勾一个值就看到所有计数塌下来,像是数据被删了。
 */
export function buildCatalogFilterOptions(
  rows: CanvasCatalogOverviewRow[],
  mode: 'configured' | 'unconfigured',
  t: (key: string) => string
): {
  channels: CatalogFilterOption[]
  statuses: CatalogFilterOption[]
  enableGroups: CatalogFilterOption[]
  priceGroups: CatalogFilterOption[]
} {
  const channels = new Map<
    string,
    { label: string; id: number; count: number }
  >()
  const enableGroups = new Map<string, number>()
  const priceGroups = new Map<string, number>()

  for (const row of rows) {
    // 同 matchesCatalogFilters:null/缺失的 channels 按空处理,不能在这里抛错。
    const rowChannels = Array.isArray(row.channels) ? row.channels : []
    for (const channel of rowChannels) {
      const value = String(channel.id)
      const existing = channels.get(value)
      if (existing) {
        existing.count += 1
        continue
      }
      channels.set(value, {
        id: channel.id,
        label: channel.name
          ? `${channel.name} (#${channel.id})`
          : `#${channel.id}`,
        count: 1,
      })
    }
    for (const group of row.enable_groups) {
      enableGroups.set(group, (enableGroups.get(group) ?? 0) + 1)
    }
    for (const gp of row.group_prices) {
      const count = priceGroups.get(gp.group_name) ?? 0
      priceGroups.set(
        gp.group_name,
        isOverviewGroupPriceConfigured(gp) ? count + 1 : count
      )
    }
  }

  return {
    channels: [...channels.entries()]
      .sort((a, b) => a[1].id - b[1].id)
      .map(([value, item]) => ({
        value,
        label: item.label,
        count: item.count,
      })),
    statuses: STATUS_VALUES_BY_MODE[mode].map((value) => ({
      value,
      label: t(STATUS_LABEL_KEYS[value]),
      count: rows.filter((row) => matchesOverviewStatusFilter(value, mode, row))
        .length,
    })),
    enableGroups: [...enableGroups.entries()]
      .sort((a, b) => a[0].localeCompare(b[0]))
      .map(([value, count]) => ({ value, label: value, count })),
    priceGroups: [...priceGroups.entries()]
      .sort((a, b) => a[0].localeCompare(b[0]))
      .map(([value, count]) => ({ value, label: value, count })),
  }
}
