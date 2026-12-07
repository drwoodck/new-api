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
// @vitest-environment jsdom
import { fireEvent, render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'

import {
  EMPTY_CATALOG_FILTERS,
  type CatalogFilters,
} from '../../lib/overview-filters'
import type { CanvasCatalogOverviewRow } from '../../types'
import { OverviewFilterBar } from '../overview-filter-bar'

function makeRow(
  overrides: Partial<CanvasCatalogOverviewRow>
): CanvasCatalogOverviewRow {
  return {
    model_name: 'test-model',
    model_id: 1,
    catalog_id: 10,
    display_name: '',
    meta_display_name: '',
    description: '',
    enable_groups: ['default'],
    channels: [{ id: 3, name: 'openai-main' }],
    contract: '',
    capabilities: '',
    catalog_enabled: true,
    model_status: 1,
    ready: true,
    group_pricing_enabled: false,
    group_prices: [],
    ...overrides,
  }
}

function renderBar(overrides: {
  rows?: CanvasCatalogOverviewRow[]
  filters?: CatalogFilters
  shownCount?: number
  onFiltersChange?: (next: CatalogFilters) => void
}) {
  const onFiltersChange = overrides.onFiltersChange ?? vi.fn()
  render(
    <OverviewFilterBar
      mode='configured'
      rows={overrides.rows ?? [makeRow({ model_name: 'a' })]}
      query=''
      onQueryChange={vi.fn()}
      filters={overrides.filters ?? EMPTY_CATALOG_FILTERS}
      onFiltersChange={onFiltersChange}
      shownCount={overrides.shownCount ?? 1}
    />
  )
  return { onFiltersChange }
}

describe('OverviewFilterBar', () => {
  it('四组筛选触发器与搜索框始终在位 —— 没选条件时也能直接开始筛', () => {
    renderBar({})
    expect(
      screen.getByPlaceholderText('搜索模型名 / 显示名 / 说明 / 分组')
    ).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Channel' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Status' })).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Enable Groups' })
    ).toBeInTheDocument()
    expect(screen.getByRole('button', { name: '分组价格' })).toBeInTheDocument()
  })

  it('没有任何筛选条件时不显示计数与清除按钮', () => {
    renderBar({})
    expect(screen.queryByText(/Filtered/)).toBeNull()
    expect(screen.queryByRole('button', { name: /Clear filters/ })).toBeNull()
  })

  it('有筛选条件时显示「已筛选 X / 共 Y」并允许一键清空', () => {
    const { onFiltersChange } = renderBar({
      rows: [makeRow({ model_name: 'a' }), makeRow({ model_name: 'b' })],
      filters: { ...EMPTY_CATALOG_FILTERS, enableGroups: ['default'] },
      shownCount: 2,
    })
    // 测试环境里 i18n 没有装载词条,t() 只会回显键名按需插值 —— 断言用键名
    // 语义(Filtered ...),不把某一种语言的完整文案当成契约。
    expect(screen.getByText(/Filtered/)).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: /Clear filters/ }))
    expect(onFiltersChange).toHaveBeenCalledWith(EMPTY_CATALOG_FILTERS)
  })

  it('本页签没有任何渠道时渠道筛选器禁用 —— 空下拉只会是死路', () => {
    renderBar({ rows: [makeRow({ model_name: 'a', channels: [] })] })
    expect(screen.getByRole('button', { name: 'Channel' })).toBeDisabled()
    // 有渠道的行则可用:同一份数据下另一组选项不受影响。
    expect(screen.getByRole('button', { name: 'Enable Groups' })).toBeEnabled()
  })
})
