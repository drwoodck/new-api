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
import { useQuery } from '@tanstack/react-query'
import { Plus, Trash2 } from 'lucide-react'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { MultiSelect } from '@/components/multi-select'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import {
  NativeSelect,
  NativeSelectOption,
} from '@/components/ui/native-select'
import { api } from '@/lib/api'

import { getSystemOptions } from '../../../api'
import { useUpdateOption } from '../../../hooks/use-update-option'
import { useCanvasCatalogMeta } from '../hooks/use-canvas-catalog'
import {
  parseGroupProviderPolicy,
  providerOptionLabel,
  serializeGroupProviderPolicy,
  unknownProviderIDs,
  validateGroupProviderPolicyRows,
  type GroupProviderPolicyRow,
  type ProviderPolicyMode,
} from '../lib/provider-policy'

const OPTION_KEY = 'CanvasGroupProviderPolicy'
const GROUP_DATALIST_ID = 'canvas-policy-groups'

/** 编辑期的行身份:分组名可以一边输入一边重复/为空,不能拿来当 React key。 */
type DraftRow = GroupProviderPolicyRow & { rowKey: string }

let rowSequence = 0

function toDraftRow(row: GroupProviderPolicyRow): DraftRow {
  rowSequence += 1
  return { ...row, rowKey: `policy-row-${rowSequence}` }
}

/**
 * 画布「分组供应商可见性」配置面板。
 *
 * 一个分组一行:全部可见 / 只允许以下 / 排除以下。供应商从服务端下发的内置
 * 清单里勾选(带中文名),不要手填 id —— builtin-jinlin-seedance25 这种字符串
 * 拼错一个字符,策略就会静默失效。清单里没有的自定义供应商仍可手动添加
 * (输入后回车),但会以「未识别」提示,便于发现拼写错误。
 *
 * 只改 option,不碰目录条目本身:模型能不能用仍然由渠道分组授权(abilities)
 * 决定,这里只决定「这家供应商对这群用户是否露出来」。
 */
export function GroupProviderPolicyPanel() {
  const { t } = useTranslation()
  // 草稿为 null 时直接展示服务端当前值;一旦开始编辑就以草稿为准,保存成功后
  // 丢弃草稿回到服务端值 —— 这样不需要在 effect 里 setState 去同步远程数据。
  const [draft, setDraft] = useState<DraftRow[] | null>(null)
  const updateOption = useUpdateOption()

  const { data: optionsData } = useQuery({
    queryKey: ['system-options'],
    queryFn: getSystemOptions,
    staleTime: 30 * 1000,
  })

  const { data: groupsData } = useQuery({
    queryKey: ['admin-groups'],
    queryFn: async () => {
      const res = await api.get<{ success: boolean; data: string[] }>(
        '/api/group/'
      )
      return res.data?.data ?? []
    },
    staleTime: 60 * 1000,
  })

  // 内置供应商清单由服务端下发(与画布客户端 profiles/providers/*.toml 同源),
  // 前端不再自己维护一份 —— 那份清单之前就因为「按文件名猜 id」而写错过。
  const { data: meta } = useCanvasCatalogMeta(true)

  const optionValue = useMemo(() => {
    const options = optionsData?.data
    if (!Array.isArray(options)) return ''
    return options.find((item) => item.key === OPTION_KEY)?.value ?? ''
  }, [optionsData])

  const savedRows = useMemo(
    () => parseGroupProviderPolicy(optionValue).map(toDraftRow),
    [optionValue]
  )
  const rows = draft ?? savedRows
  const groups = groupsData ?? []
  // 稳定引用:meta 未变时不能让 knownProviders 每次渲染都换新数组,否则下面的
  // useMemo 每轮都重算(react-hooks/exhaustive-deps 也会报错)。
  const knownProviders = useMemo(() => meta?.providers ?? [], [meta])

  const providerOptions = useMemo(
    () =>
      knownProviders.map((provider) => ({
        value: provider.id,
        label: providerOptionLabel(provider),
      })),
    [knownProviders]
  )

  const unknownIDs = useMemo(
    () =>
      knownProviders.length > 0
        ? unknownProviderIDs(rows, knownProviders)
        : [],
    [rows, knownProviders]
  )

  const updateRow = (index: number, patch: Partial<GroupProviderPolicyRow>) => {
    setDraft(rows.map((row, i) => (i === index ? { ...row, ...patch } : row)))
  }

  const handleSave = () => {
    const error = validateGroupProviderPolicyRows(rows)
    if (error) {
      toast.error(t(error))
      return
    }
    updateOption.mutate(
      { key: OPTION_KEY, value: serializeGroupProviderPolicy(rows) },
      { onSuccess: () => setDraft(null) }
    )
  }

  return (
    <div className='space-y-3'>
      <p className='text-muted-foreground text-sm'>
        {t(
          '按分组控制画布可见的供应商:可只保留某一家(例如只留练功堂 kungai)、全部可见、或排除某一家。供应商从下拉清单勾选即可;策略随目录下发,客户端据此过滤「供应商管理页」与「模型选择列表」。未配置的分组默认全部可见。'
        )}
      </p>

      <div className='overflow-x-auto rounded-md border'>
        <table className='w-full text-sm'>
          <thead className='bg-muted/40 text-muted-foreground'>
            <tr>
              <th className='px-3 py-2 text-left font-medium'>{t('分组')}</th>
              <th className='px-3 py-2 text-left font-medium'>
                {t('可见性')}
              </th>
              <th className='px-3 py-2 text-left font-medium'>
                {t('供应商')}
              </th>
              <th className='w-12 px-3 py-2' />
            </tr>
          </thead>
          <tbody>
            {rows.length === 0 ? (
              <tr>
                <td
                  colSpan={4}
                  className='text-muted-foreground px-3 py-6 text-center'
                >
                  {t('还没有配置:所有分组都能看到全部供应商')}
                </td>
              </tr>
            ) : (
              rows.map((row, index) => (
                <tr key={row.rowKey} className='border-t'>
                  <td className='px-3 py-2 align-top'>
                    <Input
                      list={GROUP_DATALIST_ID}
                      value={row.group}
                      placeholder={t('例如 外部vip3')}
                      onChange={(event) =>
                        updateRow(index, { group: event.target.value })
                      }
                    />
                  </td>
                  <td className='px-3 py-2 align-top'>
                    <NativeSelect
                      size='sm'
                      value={row.mode}
                      onChange={(event) =>
                        updateRow(index, {
                          mode: event.target.value as ProviderPolicyMode,
                        })
                      }
                      aria-label={t('可见性')}
                    >
                      <NativeSelectOption value='all'>
                        {t('全部可见')}
                      </NativeSelectOption>
                      <NativeSelectOption value='only'>
                        {t('只允许以下供应商')}
                      </NativeSelectOption>
                      <NativeSelectOption value='except'>
                        {t('排除以下供应商')}
                      </NativeSelectOption>
                    </NativeSelect>
                  </td>
                  <td className='min-w-[18rem] px-3 py-2 align-top'>
                    <MultiSelect
                      options={providerOptions}
                      selected={row.providers}
                      onChange={(values) =>
                        updateRow(index, { providers: values })
                      }
                      disabled={row.mode === 'all'}
                      allowCreate
                      createLabel='使用自定义供应商 ID "{{value}}"'
                      placeholder={
                        row.mode === 'all'
                          ? t('全部可见,无需选择')
                          : t('搜索并勾选供应商')
                      }
                      emptyText={t('没有匹配的供应商')}
                      maxVisibleChips={4}
                    />
                    {row.mode === 'all' ? null : (
                      <p className='text-muted-foreground mt-1 text-xs'>
                        {t('下拉里勾选中文名即可,不用记 ID')}
                      </p>
                    )}
                  </td>
                  <td className='px-3 py-2 text-right align-top'>
                    <Button
                      size='icon'
                      variant='ghost'
                      aria-label={t('删除该分组策略')}
                      onClick={() =>
                        setDraft(rows.filter((_, i) => i !== index))
                      }
                    >
                      <Trash2 className='h-4 w-4' />
                    </Button>
                  </td>
                </tr>
              ))
            )}
          </tbody>
        </table>
      </div>

      <datalist id={GROUP_DATALIST_ID}>
        {groups.map((group) => (
          <option key={group} value={group} />
        ))}
      </datalist>

      {knownProviders.length === 0 ? (
        <p className='text-muted-foreground text-xs'>
          {t(
            '供应商清单加载失败,可直接输入供应商 ID(字母、数字与 . _ -)。'
          )}
        </p>
      ) : null}

      {unknownIDs.length > 0 ? (
        <p className='text-xs text-amber-600 dark:text-amber-500'>
          {t(
            '未识别的供应商 ID(可能是客户端自建供应商,也可能是拼写错误):'
          )}{' '}
          {unknownIDs.join(', ')}
        </p>
      ) : null}

      <div className='flex items-center gap-2'>
        <Button
          size='sm'
          variant='outline'
          onClick={() =>
            setDraft([
              ...rows,
              {
                group: '',
                mode: 'all',
                providers: [],
                rowKey: `new-${rowSequence++}`,
              },
            ])
          }
        >
          <Plus className='mr-1.5 h-4 w-4' />
          {t('添加分组')}
        </Button>
        <Button size='sm' onClick={handleSave} disabled={updateOption.isPending}>
          {t('保存')}
        </Button>
      </div>
    </div>
  )
}
