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
import { useNavigate } from '@tanstack/react-router'
import { Download, Plus, Power, PowerOff, X } from 'lucide-react'
import { useEffect, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import {
  NativeSelect,
  NativeSelectOption,
} from '@/components/ui/native-select'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import {
  exportExcel,
  type ExcelCellValue,
  type ExcelSheet,
} from '@/lib/excel-export'

import { SettingsSection } from '../../components/settings-section'
import { CanvasNoticesPanel } from '../canvas-notices/canvas-notices-panel'
import {
  isMetadataConfigured,
  useModelMetadataRows,
} from '../model-metadata/hooks/use-metadata-rows'
import { ModelMetadataPanel } from '../model-metadata/model-metadata-panel'
import { getCanvasCatalogModel } from './api'
import { CanvasCatalogFormDialog } from './components/canvas-catalog-form-dialog'
import { GroupProviderPolicyPanel } from './components/group-provider-policy-panel'
import {
  CanvasCatalogOverviewTable,
  formatOverviewStatus,
} from './components/canvas-catalog-overview-table'
import { formatOverviewGroupPrice } from './lib/overview-price-format'
import {
  matchesOverviewStatusFilter,
  type CatalogStatusFilter,
} from './components/overview-status-filter'
import {
  matchesQuery,
  TableSearchInput,
} from './components/table-search-input'
import { useCanvasCatalogOverview } from './hooks/use-canvas-catalog'
import {
  useBatchUpdateCanvasCatalogEnabled,
  useDeleteCanvasCatalogModel,
  useUpdateCanvasCatalogModel,
} from './hooks/use-canvas-catalog-mutations'
import type { CanvasCatalogModelMeta, CanvasCatalogOverviewRow } from './types'

// 编辑对话框「当前计费(自动文案)」预览行:多分组用「 · 」连接。单分组文案
// 直接复用 overview 表徽标那一份,数据源都是 overview 行的 group_prices
// (编辑对话框内部经 GET :id 拿全量条目但不含该列)。
function buildEffectivePriceSummary(
  row: CanvasCatalogOverviewRow,
  t: (key: string) => string
): string {
  return row.group_prices
    .map((gp) => formatOverviewGroupPrice(gp, t))
    .join(' · ')
}

// 导出的就是屏幕上那张总览表(操作列除外):列顺序与文案都对齐
// canvas-catalog-overview-table,免得导出一份对不上的数据。
function buildOverviewExportSheet(
  rows: CanvasCatalogOverviewRow[],
  mode: 'configured' | 'unconfigured',
  sheetName: string,
  t: (key: string) => string
): ExcelSheet {
  return {
    name: sheetName,
    columns: [
      { header: t('中转站模型名'), width: 32 },
      { header: t('模型 ID'), width: 10 },
      { header: t('画布显示名'), width: 24 },
      { header: t('模型说明'), width: 60 },
      { header: t('状态'), width: 20 },
      { header: t('Enable Groups'), width: 24 },
      { header: t('分组价格'), width: 48 },
    ],
    rows: rows.map((row): ExcelCellValue[] => [
      row.model_name,
      row.model_id > 0 ? row.model_id : '',
      row.display_name,
      row.description,
      formatOverviewStatus(row, mode, t),
      row.enable_groups.join(', '),
      buildEffectivePriceSummary(row, t),
    ]),
  }
}

// 目录行的可检索字段:模型名(remote_id)、画布显示名、模型说明、启用分组。
// 不搜契约名 —— 按契约筛是另一种意图,混进来只会让搜索结果难以预期。
function overviewRowMatches(query: string, row: CanvasCatalogOverviewRow) {
  return matchesQuery(query, [
    row.model_name,
    row.display_name,
    row.description,
    row.enable_groups.join(' '),
  ])
}

export function CanvasCatalogSection() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const { data: overviewRows = [], isLoading } = useCanvasCatalogOverview()
  const deleteModel = useDeleteCanvasCatalogModel()
  const updateModel = useUpdateCanvasCatalogModel()
  const batchToggleEnabled = useBatchUpdateCanvasCatalogEnabled()

  const [dialogOpen, setDialogOpen] = useState(false)
  const [editingId, setEditingId] = useState<number | null>(null)
  // 正在快捷切换上下架的行:同一时刻只允许一行在途,按钮 pending 期间禁用
  const [togglingId, setTogglingId] = useState<number | null>(null)
  // 已配置页的批量选择(按 catalog_id)。搜索收窄不改变勾选集合 —— 全选只
  // 增删当前可见行的 id;批量操作成功后由处理函数清空。
  const [selectedConfiguredIds, setSelectedConfiguredIds] = useState<number[]>(
    []
  )
  const [prefillRemoteId, setPrefillRemoteId] = useState<string | undefined>(
    undefined
  )
  const [deleteTarget, setDeleteTarget] =
    useState<CanvasCatalogOverviewRow | null>(null)
  // 受控页签:导出按钮导的是当前这一页,得知道看的是哪一页。
  // 'notices' 是单独一页(画布分组通知管理),与目录/参数表无关,导出与
  // 新增条目按钮在那页要收起来。
  const [activeTab, setActiveTab] = useState<
    'configured' | 'unconfigured' | 'metadata' | 'notices' | 'providers'
  >('configured')

  // Handle URL prefill parameter from model metadata page
  useEffect(() => {
    const params = new URLSearchParams(window.location.search)
    const prefill = params.get('prefill')
    if (prefill && overviewRows.length > 0) {
      const row = overviewRows.find((r) => r.model_name === prefill)
      if (row) {
        if (row.catalog_id) {
          // Model already exists in canvas_catalog, edit it
          // eslint-disable-next-line react-hooks/set-state-in-effect
          setEditingId(row.catalog_id)
        } else {
          // Model not in canvas_catalog, create with prefill
          // eslint-disable-next-line react-hooks/set-state-in-effect
          setPrefillRemoteId(prefill)
        }
        setDialogOpen(true)
        // Clear URL param after opening dialog by replacing history
        window.history.replaceState({}, '', window.location.pathname)
      }
    }
  }, [overviewRows])

  const { configured, unconfigured } = useMemo(() => {
    const configuredRows: CanvasCatalogOverviewRow[] = []
    const unconfiguredRows: CanvasCatalogOverviewRow[] = []
    for (const row of overviewRows) {
      if (row.ready) configuredRows.push(row)
      else unconfiguredRows.push(row)
    }
    return { configured: configuredRows, unconfigured: unconfiguredRows }
  }, [overviewRows])

  // 参数表页签的计数。口径是**参数表语境**的「配没配 param_schema」,不是
  // 目录的 ready —— 目录 ready 决定模型能不能被画布选中,param_schema 决定
  // 选中后有哪些参数可调,是独立的两件事。标题里的数字必须和参数表「状态」
  // 列数出来的完全一致,否则看的人会以为哪里对不上。
  //
  // 与列表同源(useModelMetadataRows),react-query 同 key 不会多发一次请求。
  const { rows: metadataRows } = useModelMetadataRows()
  const metadataCounts = useMemo(() => {
    let configuredCount = 0
    for (const row of metadataRows) {
      if (isMetadataConfigured(row)) configuredCount++
    }
    return {
      configured: configuredCount,
      unconfigured: metadataRows.length - configuredCount,
    }
  }, [metadataRows])

  // 两个页签各用各的搜索词 —— 它们看的是两批不相干的模型,共用一份查询
  // 会让「切过去发现上一条搜索还生效」变成常态。状态筛选同理,而且两个
  // 页签的档位本就不同(未配置页签没有目录条目,只有模型启用/停用),
  // 共用一份状态还会出现「带着『目录上架』切页签、表格被筛成空」的怪相。
  const [configuredQuery, setConfiguredQuery] = useState('')
  const [unconfiguredQuery, setUnconfiguredQuery] = useState('')
  const [configuredStatus, setConfiguredStatus] =
    useState<CatalogStatusFilter>('all')
  const [unconfiguredStatus, setUnconfiguredStatus] =
    useState<CatalogStatusFilter>('all')

  // 过滤只作用于表格内容,页签上的计数仍取全量:计数代表「这一类有多少个」,
  // 搜索时跟着变会让人以为数据被删了。搜索与状态筛选是「且」的关系。
  const visibleConfigured = useMemo(
    () =>
      configured.filter(
        (row) =>
          overviewRowMatches(configuredQuery, row) &&
          matchesOverviewStatusFilter(configuredStatus, 'configured', row)
      ),
    [configured, configuredQuery, configuredStatus]
  )
  const visibleUnconfigured = useMemo(
    () =>
      unconfigured.filter(
        (row) =>
          overviewRowMatches(unconfiguredQuery, row) &&
          matchesOverviewStatusFilter(unconfiguredStatus, 'unconfigured', row)
      ),
    [unconfigured, unconfiguredQuery, unconfiguredStatus]
  )

  const handleCreate = () => {
    setEditingId(null)
    setPrefillRemoteId(undefined)
    setDialogOpen(true)
  }

  const handleConfigure = (row: CanvasCatalogOverviewRow) => {
    setEditingId(null)
    setPrefillRemoteId(row.model_name)
    setDialogOpen(true)
  }

  const handleEdit = (row: CanvasCatalogOverviewRow) => {
    // 按 id 打开编辑;对话框内部会 GET /api/canvas/admin/models/:id 拉全量
    // 条目再渲染 —— overview 行不含 description/pricing 等列,用它拼表单会
    // 把库里的文字覆盖成空(2026-09-04 修复的数据丢失 bug)。
    setEditingId(row.catalog_id)
    setPrefillRemoteId(undefined)
    setDialogOpen(true)
  }

  const handleDialogChange = (open: boolean) => {
    setDialogOpen(open)
    if (!open) {
      setEditingId(null)
      setPrefillRemoteId(undefined)
    }
  }

  const handleDeleteConfirm = async () => {
    if (!deleteTarget) return
    await deleteModel.mutateAsync(deleteTarget.catalog_id)
    setDeleteTarget(null)
  }

  // 快捷上下架(与编辑对话框里的「启用」开关同一字段)。
  //
  // **必须**先用 GET :id 取回全量条目再整体 PUT:overview 行不含
  // description/pricing 等列,拿它拼请求体会把库里那些文字覆盖成空 ——
  // 与 handleEdit 同一条约束(2026-09-04 修过一次的数据丢失 bug)。
  const handleToggleEnabled = async (row: CanvasCatalogOverviewRow) => {
    setTogglingId(row.catalog_id)
    try {
      const res = await getCanvasCatalogModel(row.catalog_id)
      const full = res.data
      if (!full) {
        toast.error(t('未取到该目录条目，请刷新后重试'))
        return
      }
      await updateModel.mutateAsync({ ...full, enabled: !full.enabled })
    } catch {
      // 失败提示由 useUpdateCanvasCatalogModel 的 onError 统一给出
    } finally {
      setTogglingId(null)
    }
  }

  // 「去定价」→ 模型管理页 metadata 分区,highlight=该模型名自动打开编辑抽屉。
  const handleGoPricing = (row: CanvasCatalogOverviewRow) => {
    void navigate({
      to: '/models/$section',
      params: { section: 'metadata' },
      search: { highlight: row.model_name },
    })
  }

  // 批量上架/下架选中的目录条目。成功后清空选择(invalidate 会刷新 overview,
  // 状态徽标随之更新);失败提示由 mutation 的 onError 统一给出。
  const handleBatchToggle = async (enabled: boolean) => {
    if (selectedConfiguredIds.length === 0) return
    try {
      await batchToggleEnabled.mutateAsync({
        ids: selectedConfiguredIds,
        enabled,
      })
      setSelectedConfiguredIds([])
    } catch {
      // 已由 onError 弹 toast
    }
  }

  // 元信息页的显示名/说明,按模型名索引后交给编辑对话框 —— 新建条目时用它
  // 预填「显示名称」并展示「说明」,数据源就是已经拉好的 overview 行。
  const modelMetaByRemoteId = useMemo(() => {
    const metaByName: Record<string, CanvasCatalogModelMeta> = {}
    for (const row of overviewRows) {
      metaByName[row.model_name] = {
        display_name: row.meta_display_name,
        description: row.description,
      }
    }
    return metaByName
  }, [overviewRows])

  const handleExport = (mode: 'configured' | 'unconfigured') => {
    const rows = mode === 'configured' ? configured : unconfigured
    const sheetName = mode === 'configured' ? t('已配置完成') : t('未配置')
    exportExcel(`${t('画布模型目录')}-${sheetName}`, [
      buildOverviewExportSheet(rows, mode, sheetName, t),
    ])
  }

  // 编辑对话框的「当前计费(自动文案)」预览:从 overview 行拼一行摘要,
  // 不新拉接口。新建(无 editingId/prefillRemoteId)或该行没有分组价格时
  // 返回 undefined,对话框内不渲染预览块。
  const effectivePriceSummary = useMemo(() => {
    let row: CanvasCatalogOverviewRow | undefined
    if (editingId != null) {
      row = overviewRows.find((r) => r.catalog_id === editingId)
    } else if (prefillRemoteId) {
      row = overviewRows.find((r) => r.model_name === prefillRemoteId)
    }
    if (!row || row.group_prices.length === 0) return undefined
    return buildEffectivePriceSummary(row, t)
  }, [editingId, prefillRemoteId, overviewRows, t])

  if (isLoading) {
    return (
      <SettingsSection title={t('画布模型目录')}>
        <div className='text-muted-foreground py-8 text-center text-sm'>
          {t('加载中...')}
        </div>
      </SettingsSection>
    )
  }

  return (
    // h-full min-h-0 是这一页能滚起来的前提:models 页的内容区是
    // `flex-1 min-h-0` 但**不是 flex 容器**,子元素高度由内容决定 ——
    // 不给这一层确定高度,下面的 flex-1/overflow-y-auto 全落空,内容
    // 会被外层 overflow-hidden 直接裁掉(表现为「显示不全且不能滚」)。
    <SettingsSection
      title={t('画布模型目录')}
      className='h-full min-h-0'
    >
      <Tabs
        value={activeTab}
        onValueChange={(value) =>
          setActiveTab(
            value as
              | 'configured'
              | 'unconfigured'
              | 'metadata'
              | 'notices'
              | 'providers'
          )
        }
        className='flex min-h-0 flex-1 flex-col space-y-3'
      >
        {/* 标签栏固定在顶部,不随内容滚 */}
        <div className='flex shrink-0 items-center justify-between'>
          <TabsList>
            <TabsTrigger value='configured'>
              {t('已配置完成')} ({configured.length})
            </TabsTrigger>
            <TabsTrigger value='unconfigured'>
              {t('未配置')} ({unconfigured.length})
            </TabsTrigger>
            {/* 参数表与目录是一件事的两面：目录决定模型能不能被选中,
                参数表决定选中后有哪些参数可调。放同一个分区里,配模型时
                不必在两个菜单之间来回跳。 */}
            <TabsTrigger value='metadata'>
              {t('模型参数表')} ({t('已配置')} {metadataCounts.configured} ·{' '}
              {t('未配置')} {metadataCounts.unconfigured})
            </TabsTrigger>
            {/* 分组通知跟目录/参数表都不是一回事:它不发模型,只给用户发消息。
                放同一页是因为入口位置就这么定的 —— 配画布相关的东西集中在一处。 */}
            <TabsTrigger value='notices'>{t('画布通知')}</TabsTrigger>
            {/* 分组供应商可见性:哪些供应商对哪些分组可见。 */}
            <TabsTrigger value='providers'>{t('分组供应商')}</TabsTrigger>
          </TabsList>
          {(activeTab === 'configured' || activeTab === 'unconfigured') && (
            <div className='flex items-center gap-2'>
              <Button
                size='sm'
                variant='outline'
                onClick={() => handleExport(activeTab)}
              >
                <Download className='mr-1.5 h-4 w-4' />
                {t('导出 Excel')}
              </Button>
              <Button size='sm' variant='outline' onClick={handleCreate}>
                <Plus className='mr-1.5 h-4 w-4' />
                {t('手动新增条目')}
              </Button>
            </div>
          )}
        </div>

        <TabsContent
          value='configured'
          className='min-h-0 flex-1 space-y-3 overflow-auto'
        >
          <p className='text-muted-foreground text-sm'>
            {t('画布客户端通过 /api/canvas/catalog 拉取以下条目。')}
          </p>
          <div className='flex items-center gap-2'>
            <TableSearchInput
              value={configuredQuery}
              onChange={setConfiguredQuery}
              placeholder={t('搜索模型名 / 显示名 / 说明 / 分组')}
              clearLabel={t('清除搜索')}
            />
            <NativeSelect
              size='sm'
              value={configuredStatus}
              onChange={(event) =>
                setConfiguredStatus(event.target.value as CatalogStatusFilter)
              }
              aria-label={t('按状态筛选')}
            >
              <NativeSelectOption value='all'>{t('全部状态')}</NativeSelectOption>
              <NativeSelectOption value='listed'>
                {t('目录上架')}
              </NativeSelectOption>
              <NativeSelectOption value='unlisted'>
                {t('目录下架')}
              </NativeSelectOption>
              <NativeSelectOption value='model_enabled'>
                {t('模型启用')}
              </NativeSelectOption>
              <NativeSelectOption value='model_disabled'>
                {t('模型停用')}
              </NativeSelectOption>
            </NativeSelect>
          </div>
          {selectedConfiguredIds.length > 0 && (
            <div className='flex items-center gap-2'>
              <span className='text-muted-foreground text-sm'>
                {t('已选 {{count}} 个模型', {
                  count: selectedConfiguredIds.length,
                })}
              </span>
              <Button
                size='sm'
                variant='outline'
                disabled={batchToggleEnabled.isPending}
                onClick={() => handleBatchToggle(true)}
              >
                <Power className='mr-1.5 h-3.5 w-3.5' />
                {t('批量上架')}
              </Button>
              <Button
                size='sm'
                variant='outline'
                disabled={batchToggleEnabled.isPending}
                onClick={() => handleBatchToggle(false)}
              >
                <PowerOff className='mr-1.5 h-3.5 w-3.5' />
                {t('批量下架')}
              </Button>
              <Button
                size='sm'
                variant='ghost'
                disabled={batchToggleEnabled.isPending}
                onClick={() => setSelectedConfiguredIds([])}
              >
                <X className='mr-1 h-3.5 w-3.5' />
                {t('取消选择')}
              </Button>
            </div>
          )}
          <CanvasCatalogOverviewTable
            rows={visibleConfigured}
            mode='configured'
            selectable
            selectedIds={selectedConfiguredIds}
            onSelectedChange={setSelectedConfiguredIds}
            emptyContent={
              configuredQuery.trim() === '' && configuredStatus === 'all'
                ? t('尚未有画布可用的模型。')
                : t('没有匹配的模型。')
            }
            onConfigure={handleConfigure}
            onEdit={handleEdit}
            onDelete={(row) => setDeleteTarget(row)}
            onGoPricing={handleGoPricing}
            onToggleEnabled={handleToggleEnabled}
            togglingId={togglingId}
          />
        </TabsContent>

        <TabsContent
          value='unconfigured'
          className='min-h-0 flex-1 space-y-3 overflow-auto'
        >
          <p className='text-muted-foreground text-sm'>
            {t(
              '这些模型还没有画布目录配置(缺显示名或契约,画布同步时会跳过)。既包含已在中转站启用、只差目录配置的,也包含已在元信息页配过、但还没接渠道的。'
            )}
          </p>
          <div className='flex items-center gap-2'>
            <TableSearchInput
              value={unconfiguredQuery}
              onChange={setUnconfiguredQuery}
              placeholder={t('搜索模型名 / 显示名 / 说明 / 分组')}
              clearLabel={t('清除搜索')}
            />
            {/* 未配置页签的行没有目录条目,状态列也不显示上架徽标,
                所以上架/下架两档不出现 —— 出现了只会筛出恒空的表。 */}
            <NativeSelect
              size='sm'
              value={unconfiguredStatus}
              onChange={(event) =>
                setUnconfiguredStatus(event.target.value as CatalogStatusFilter)
              }
              aria-label={t('按状态筛选')}
            >
              <NativeSelectOption value='all'>{t('全部状态')}</NativeSelectOption>
              <NativeSelectOption value='model_enabled'>
                {t('模型启用')}
              </NativeSelectOption>
              <NativeSelectOption value='model_disabled'>
                {t('模型停用')}
              </NativeSelectOption>
            </NativeSelect>
          </div>
          <CanvasCatalogOverviewTable
            rows={visibleUnconfigured}
            mode='unconfigured'
            emptyContent={
              unconfiguredQuery.trim() === '' && unconfiguredStatus === 'all'
                ? t('所有已启用模型都已配置完成。')
                : t('没有匹配的模型。')
            }
            onConfigure={handleConfigure}
            onEdit={handleEdit}
            onDelete={(row) => setDeleteTarget(row)}
            onGoPricing={handleGoPricing}
          />
        </TabsContent>

        <TabsContent
          value='metadata'
          className='min-h-0 flex-1 space-y-3 overflow-auto'
        >
          <ModelMetadataPanel />
        </TabsContent>

        <TabsContent
          value='notices'
          className='min-h-0 flex-1 space-y-3 overflow-auto'
        >
          <CanvasNoticesPanel />
        </TabsContent>

        {/* 分组供应商可见性:与目录条目正交 —— 目录决定「有哪些模型」,
            这一页决定「哪些供应商对哪些分组露出来」。 */}
        <TabsContent
          value='providers'
          className='min-h-0 flex-1 space-y-3 overflow-auto'
        >
          <GroupProviderPolicyPanel />
        </TabsContent>
      </Tabs>

      <CanvasCatalogFormDialog
        open={dialogOpen}
        onOpenChange={handleDialogChange}
        editingId={editingId}
        prefillRemoteId={prefillRemoteId}
        effectivePriceSummary={effectivePriceSummary}
        modelMetaByRemoteId={modelMetaByRemoteId}
      />

      <ConfirmDialog
        open={!!deleteTarget}
        onOpenChange={(open) => !open && setDeleteTarget(null)}
        title={t('删除画布配置')}
        desc={t(
          '确定删除 "{{name}}" 的画布目录配置吗?这只会移除画布同步用的显示名/契约等配置,不影响中转站里的模型本身,画布客户端下次同步后将不再看到此模型。',
          { name: deleteTarget?.display_name || deleteTarget?.model_name || '' }
        )}
        confirmText={t('删除')}
        destructive
        handleConfirm={handleDeleteConfirm}
        isLoading={deleteModel.isPending}
      />
    </SettingsSection>
  )
}
