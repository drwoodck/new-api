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
import { describe, expect, it } from 'vitest'

import type {
  CanvasCatalogOverviewChannel,
  CanvasCatalogOverviewGroupPrice,
  CanvasCatalogOverviewRow,
} from '../../types'
import {
  buildCatalogFilterOptions,
  EMPTY_CATALOG_FILTERS,
  hasActiveCatalogFilters,
  matchesCatalogFilters,
  type CatalogFilters,
} from '../overview-filters'

/** 合成一行 overview 数据,只给测试关心的字段,其余走合法默认值。 */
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
    enable_groups: [],
    channels: [],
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

function makeGroupPrice(
  overrides: Partial<CanvasCatalogOverviewGroupPrice> & { group_name: string }
): CanvasCatalogOverviewGroupPrice {
  return { quota_type: 1, price: 1, ...overrides }
}

function makeFilters(overrides: Partial<CatalogFilters>): CatalogFilters {
  return { ...EMPTY_CATALOG_FILTERS, ...overrides }
}

/** 测试用的 t:直接把键原样返回,断言看的是键而不是某种语言的文案。 */
const identityT = (key: string) => key

describe('hasActiveCatalogFilters', () => {
  it('四组都为空时视为没有条件', () => {
    expect(hasActiveCatalogFilters(EMPTY_CATALOG_FILTERS)).toBe(false)
  })

  it('任意一组有条件即为有条件', () => {
    expect(hasActiveCatalogFilters(makeFilters({ channels: ['3'] }))).toBe(true)
    expect(
      hasActiveCatalogFilters(makeFilters({ statuses: ['model_disabled'] }))
    ).toBe(true)
    expect(
      hasActiveCatalogFilters(makeFilters({ enableGroups: ['default'] }))
    ).toBe(true)
    expect(hasActiveCatalogFilters(makeFilters({ priceGroups: ['vip'] }))).toBe(
      true
    )
  })
})

describe('matchesCatalogFilters', () => {
  it('没选任何条件时每一行都通过', () => {
    expect(
      matchesCatalogFilters(EMPTY_CATALOG_FILTERS, 'configured', makeRow({}))
    ).toBe(true)
  })

  it('按渠道筛选:命中任一所选渠道即通过,一个都没走才排除', () => {
    const row = makeRow({
      channels: [
        { id: 3, name: 'openai-main' },
        { id: 9, name: 'openai-backup' },
      ],
    })
    expect(
      matchesCatalogFilters(makeFilters({ channels: ['3'] }), 'configured', row)
    ).toBe(true)
    expect(
      matchesCatalogFilters(makeFilters({ channels: ['9'] }), 'configured', row)
    ).toBe(true)
    expect(
      matchesCatalogFilters(
        makeFilters({ channels: ['11'] }),
        'configured',
        row
      )
    ).toBe(false)
    expect(
      matchesCatalogFilters(
        makeFilters({ channels: ['11', '9'] }),
        'configured',
        row
      )
    ).toBe(true)
  })

  it('没有任何供能渠道的行,按渠道筛时一条都不命中', () => {
    expect(
      matchesCatalogFilters(
        makeFilters({ channels: ['3'] }),
        'unconfigured',
        makeRow({ channels: [] })
      )
    ).toBe(false)
  })

  it('channels 为 null 时按没有渠道处理,不抛错(旧后端把 nil 切片序列化成 null)', () => {
    // 2026-12-03 线上事故:接口给 null,筛选栏 for...of 直接抛错,整页白屏。
    const row = makeRow({
      channels: null as unknown as CanvasCatalogOverviewChannel[],
    })
    expect(
      matchesCatalogFilters(EMPTY_CATALOG_FILTERS, 'configured', row)
    ).toBe(true)
    expect(
      matchesCatalogFilters(makeFilters({ channels: ['3'] }), 'configured', row)
    ).toBe(false)
    expect(
      buildCatalogFilterOptions([row], 'configured', identityT).channels
    ).toEqual([])
  })

  it('按状态筛选:同一组内是或的关系', () => {
    const listedButEnabled = makeRow({ catalog_enabled: true, model_status: 1 })
    const unlistedAndEnabled = makeRow({
      catalog_enabled: false,
      model_status: 1,
    })
    const filters = makeFilters({ statuses: ['listed', 'model_disabled'] })
    expect(matchesCatalogFilters(filters, 'configured', listedButEnabled)).toBe(
      true
    )
    expect(
      matchesCatalogFilters(filters, 'configured', unlistedAndEnabled)
    ).toBe(false)
  })

  it('未配置页签下上架/下架两档不产生命中 —— 那里的行没有目录条目', () => {
    expect(
      matchesCatalogFilters(
        makeFilters({ statuses: ['listed'] }),
        'unconfigured',
        makeRow({ catalog_enabled: true })
      )
    ).toBe(false)
  })

  it('按启用分组筛选:行内任一分组被选中即通过', () => {
    const row = makeRow({ enable_groups: ['default', 'vip'] })
    expect(
      matchesCatalogFilters(
        makeFilters({ enableGroups: ['vip'] }),
        'configured',
        row
      )
    ).toBe(true)
    expect(
      matchesCatalogFilters(
        makeFilters({ enableGroups: ['svip'] }),
        'configured',
        row
      )
    ).toBe(false)
  })

  it('按分组价格筛选:只有该分组已填过价格才算命中', () => {
    const row = makeRow({
      group_prices: [
        makeGroupPrice({ group_name: 'default', price: 2 }),
        makeGroupPrice({ group_name: 'vip', price: null }),
      ],
    })
    expect(
      matchesCatalogFilters(
        makeFilters({ priceGroups: ['default'] }),
        'configured',
        row
      )
    ).toBe(true)
    // vip 这一行的 price 是 null(没填价),不能因为「有这个分组」就算命中。
    expect(
      matchesCatalogFilters(
        makeFilters({ priceGroups: ['vip'] }),
        'configured',
        row
      )
    ).toBe(false)
  })

  it('分组价格筛选把免费(0 元)与表达式计费都算作已填价', () => {
    const row = makeRow({
      group_prices: [
        makeGroupPrice({ group_name: 'free', price: 0 }),
        makeGroupPrice({
          group_name: 'expr',
          price: null,
          billing_mode: 'tiered_expr',
          billing_expr: 'x * 1',
        }),
      ],
    })
    expect(
      matchesCatalogFilters(
        makeFilters({ priceGroups: ['free'] }),
        'configured',
        row
      )
    ).toBe(true)
    expect(
      matchesCatalogFilters(
        makeFilters({ priceGroups: ['expr'] }),
        'configured',
        row
      )
    ).toBe(true)
  })

  it('四组条件之间是且的关系,任一组不满足即排除', () => {
    const row = makeRow({
      channels: [{ id: 3, name: 'openai-main' }],
      enable_groups: ['default'],
      catalog_enabled: true,
      model_status: 1,
      group_prices: [makeGroupPrice({ group_name: 'default', price: 2 })],
    })
    const allMatch = makeFilters({
      channels: ['3'],
      statuses: ['listed'],
      enableGroups: ['default'],
      priceGroups: ['default'],
    })
    expect(matchesCatalogFilters(allMatch, 'configured', row)).toBe(true)

    expect(
      matchesCatalogFilters(
        { ...allMatch, priceGroups: ['vip'] },
        'configured',
        row
      )
    ).toBe(false)
    expect(
      matchesCatalogFilters(
        { ...allMatch, enableGroups: ['vip'] },
        'configured',
        row
      )
    ).toBe(false)
    expect(
      matchesCatalogFilters(
        { ...allMatch, channels: ['11'] },
        'configured',
        row
      )
    ).toBe(false)
  })
})

describe('buildCatalogFilterOptions', () => {
  it('渠道选项去重、按渠道 ID 升序,并带上「名称 (#ID)」与行数', () => {
    const rows = [
      makeRow({
        model_name: 'a',
        channels: [
          { id: 9, name: 'backup' },
          { id: 3, name: 'main' },
        ],
      }),
      makeRow({ model_name: 'b', channels: [{ id: 3, name: 'main' }] }),
      makeRow({ model_name: 'c', channels: [{ id: 12, name: '' }] }),
    ]
    const options = buildCatalogFilterOptions(rows, 'configured', identityT)
    expect(options.channels).toEqual([
      { value: '3', label: 'main (#3)', count: 2 },
      { value: '9', label: 'backup (#9)', count: 1 },
      // 渠道名为空时只显示 ID,不要拼出 " (#12)" 这种半截标签。
      { value: '12', label: '#12', count: 1 },
    ])
  })

  it('状态选项按页签出档位,并数出该档位下的行数', () => {
    const rows = [
      makeRow({ model_name: 'a', catalog_enabled: true, model_status: 1 }),
      makeRow({ model_name: 'b', catalog_enabled: false, model_status: 1 }),
      makeRow({ model_name: 'c', catalog_enabled: false, model_status: 2 }),
    ]
    const configured = buildCatalogFilterOptions(rows, 'configured', identityT)
    expect(configured.statuses.map((option) => option.value)).toEqual([
      'listed',
      'unlisted',
      'model_enabled',
      'model_disabled',
    ])
    expect(configured.statuses.map((option) => option.count)).toEqual([
      1, 2, 2, 1,
    ])

    const unconfigured = buildCatalogFilterOptions(
      rows,
      'unconfigured',
      identityT
    )
    expect(unconfigured.statuses.map((option) => option.value)).toEqual([
      'model_enabled',
      'model_disabled',
    ])
  })

  it('启用分组选项列出本页签出现过的分组并计数', () => {
    const rows = [
      makeRow({ model_name: 'a', enable_groups: ['vip', 'default'] }),
      makeRow({ model_name: 'b', enable_groups: ['default'] }),
    ]
    const options = buildCatalogFilterOptions(rows, 'configured', identityT)
    expect(options.enableGroups).toEqual([
      { value: 'default', label: 'default', count: 2 },
      { value: 'vip', label: 'vip', count: 1 },
    ])
  })

  it('分组价格选项只把已填过价格的行算进计数,未定价的行不计数', () => {
    const rows = [
      makeRow({
        model_name: 'a',
        group_prices: [
          makeGroupPrice({ group_name: 'default', price: 2 }),
          makeGroupPrice({ group_name: 'vip', price: null }),
        ],
      }),
      makeRow({
        model_name: 'b',
        group_prices: [
          makeGroupPrice({ group_name: 'default', price: null }),
          makeGroupPrice({ group_name: 'vip', price: 5 }),
        ],
      }),
    ]
    const options = buildCatalogFilterOptions(rows, 'configured', identityT)
    expect(options.priceGroups).toEqual([
      { value: 'default', label: 'default', count: 1 },
      { value: 'vip', label: 'vip', count: 1 },
    ])
  })

  it('没有任何行时四组选项都是空数组,不会渲染出空下拉', () => {
    const options = buildCatalogFilterOptions([], 'configured', identityT)
    expect(options.channels).toEqual([])
    expect(options.enableGroups).toEqual([])
    expect(options.priceGroups).toEqual([])
    expect(options.statuses.map((option) => option.value)).toEqual([
      'listed',
      'unlisted',
      'model_enabled',
      'model_disabled',
    ])
  })
})
