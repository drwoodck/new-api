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
import { Check as CheckIcon, PlusCircle as PlusCircledIcon } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
  CommandSeparator,
} from '@/components/ui/command'
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover'
import { Separator } from '@/components/ui/separator'
import { cn } from '@/lib/utils'

import type { CatalogFilterOption } from '../lib/overview-filters'

type CatalogMultiSelectProps = {
  /** 触发器与搜索框上的标题,调用方传已翻译的文案。 */
  title: string
  options: CatalogFilterOption[]
  selected: string[]
  onChange: (next: string[]) => void
}

/**
 * 总览表的单选「筛选控件」:多选 + 每项计数 + 就地清空。
 *
 * 为什么不直接用 DataTableFacetedFilter:那个组件绑在 @tanstack/react-table
 * 的 Column 上读写 filterValue,而画布模型目录这几张表是 StaticDataTable,
 * 没有 table 实例可挂(同 table-search-input.tsx 的取舍)。这里只保留同一套
 * 视觉与交互,筛选状态由调用方持有,四组筛选才好叠在一起算「且」。
 */
export function CatalogMultiSelect(props: CatalogMultiSelectProps) {
  const { t } = useTranslation()
  const selectedSet = new Set(props.selected)
  const hasOptions = props.options.length > 0

  const toggleOption = (value: string) => {
    const next = new Set(props.selected)
    if (next.has(value)) next.delete(value)
    else next.add(value)
    props.onChange([...next])
  }

  return (
    <Popover>
      <PopoverTrigger
        render={
          <Button
            variant='outline'
            size='sm'
            className='h-8 border-dashed'
            disabled={!hasOptions}
            aria-label={props.title}
          />
        }
      >
        <PlusCircledIcon className='size-4' />
        {props.title}
        {selectedSet.size > 0 && (
          <>
            <Separator orientation='vertical' className='mx-2 h-4' />
            <Badge
              variant='secondary'
              className='rounded-sm px-1 font-normal lg:hidden'
            >
              {selectedSet.size}
            </Badge>
            <div className='hidden space-x-1 lg:flex'>
              {selectedSet.size > 2 ? (
                <Badge
                  variant='secondary'
                  className='rounded-sm px-1 font-normal'
                >
                  {selectedSet.size} {t('selected')}
                </Badge>
              ) : (
                props.options
                  .filter((option) => selectedSet.has(option.value))
                  .map((option) => (
                    <Badge
                      variant='secondary'
                      key={option.value}
                      className='max-w-[160px] truncate rounded-sm px-1 font-normal'
                      title={option.label}
                    >
                      {option.label}
                    </Badge>
                  ))
              )}
            </div>
          </>
        )}
      </PopoverTrigger>
      <PopoverContent className='max-w-[360px] min-w-[220px] p-0' align='start'>
        <Command>
          <CommandInput placeholder={props.title} />
          <CommandList>
            <CommandEmpty>{t('No results found.')}</CommandEmpty>
            <CommandGroup>
              {props.options.map((option) => {
                const isSelected = selectedSet.has(option.value)
                return (
                  <CommandItem
                    key={option.value}
                    // cmdk 的 value 默认取文本内容,渠道名可能重名(不同 ID 同名),
                    // 显式给 value 才能保证唯一命中。
                    value={`${option.value} ${option.label}`}
                    onSelect={() => toggleOption(option.value)}
                  >
                    <div
                      className={cn(
                        'border-primary flex size-4 shrink-0 items-center justify-center rounded-sm border',
                        isSelected
                          ? 'bg-primary text-primary-foreground'
                          : 'opacity-50 [&_svg]:invisible'
                      )}
                    >
                      <CheckIcon className='text-background h-4 w-4' />
                    </div>
                    <span
                      className='min-w-0 flex-1 truncate'
                      title={option.label}
                    >
                      {option.label}
                    </span>
                    <span className='text-muted-foreground ms-auto flex h-4 min-w-4 items-center justify-center font-mono text-xs'>
                      {option.count}
                    </span>
                  </CommandItem>
                )
              })}
            </CommandGroup>
            {selectedSet.size > 0 && (
              <>
                <CommandSeparator />
                <CommandGroup>
                  <CommandItem
                    onSelect={() => props.onChange([])}
                    className='justify-center text-center'
                  >
                    {t('Clear filters')}
                  </CommandItem>
                </CommandGroup>
              </>
            )}
          </CommandList>
        </Command>
      </PopoverContent>
    </Popover>
  )
}
