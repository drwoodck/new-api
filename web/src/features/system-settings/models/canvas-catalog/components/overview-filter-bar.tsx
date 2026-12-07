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
import { X } from 'lucide-react'
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'

import {
  buildCatalogFilterOptions,
  EMPTY_CATALOG_FILTERS,
  hasActiveCatalogFilters,
  type CatalogFilters,
} from '../lib/overview-filters'
import type { CanvasCatalogOverviewRow } from '../types'
import { CatalogMultiSelect } from './catalog-multi-select'
import { TableSearchInput } from './table-search-input'

type OverviewFilterBarProps = {
  mode: 'configured' | 'unconfigured'
  /** 本页签的全量行 —— 下拉选项与计数都从它现算,不用过滤后的行。 */
  rows: CanvasCatalogOverviewRow[]
  query: string
  onQueryChange: (value: string) => void
  filters: CatalogFilters
  onFiltersChange: (next: CatalogFilters) => void
  /** 搜索 + 筛选后还剩多少行,只在有筛选条件时显示。 */
  shownCount: number
}

/**
 * 总览表的筛选栏:自由搜索 + 四组多选(渠道 / 状态 / 启用分组 / 分组价格)。
 *
 * 四组条件同时生效、彼此是「且」;组内多选是「或」。没有「全部」选项 ——
 * 不选就是全部,选了才有条件,这样四组叠起来的状态不会自相矛盾。
 */
export function OverviewFilterBar(props: OverviewFilterBarProps) {
  const { t } = useTranslation()

  const options = useMemo(
    () => buildCatalogFilterOptions(props.rows, props.mode, t),
    [props.rows, props.mode, t]
  )
  const active = hasActiveCatalogFilters(props.filters)

  return (
    <div className='flex flex-wrap items-center gap-2'>
      <TableSearchInput
        value={props.query}
        onChange={props.onQueryChange}
        placeholder={t('搜索模型名 / 显示名 / 说明 / 分组')}
        clearLabel={t('清除搜索')}
      />
      <CatalogMultiSelect
        title={t('Channel')}
        options={options.channels}
        selected={props.filters.channels}
        onChange={(channels) =>
          props.onFiltersChange({ ...props.filters, channels })
        }
      />
      <CatalogMultiSelect
        title={t('Status')}
        options={options.statuses}
        selected={props.filters.statuses}
        onChange={(statuses) =>
          props.onFiltersChange({
            ...props.filters,
            statuses: statuses as CatalogFilters['statuses'],
          })
        }
      />
      <CatalogMultiSelect
        title={t('Enable Groups')}
        options={options.enableGroups}
        selected={props.filters.enableGroups}
        onChange={(enableGroups) =>
          props.onFiltersChange({ ...props.filters, enableGroups })
        }
      />
      <CatalogMultiSelect
        // 「分组价格」与总览表那一列表头用的是同一个键,两处措辞必然一致。
        title={t('分组价格')}
        options={options.priceGroups}
        selected={props.filters.priceGroups}
        onChange={(priceGroups) =>
          props.onFiltersChange({ ...props.filters, priceGroups })
        }
      />
      {active && (
        <>
          <Button
            variant='ghost'
            size='sm'
            onClick={() => props.onFiltersChange(EMPTY_CATALOG_FILTERS)}
          >
            <X className='mr-1.5 h-4 w-4' />
            {t('Clear filters')}
          </Button>
          <span className='text-muted-foreground text-sm'>
            {t('Filtered {{shown}} of {{total}}', {
              shown: props.shownCount,
              total: props.rows.length,
            })}
          </span>
        </>
      )}
    </div>
  )
}
