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

// 对应 Go 端 model.CanvasCatalogModel (model/canvas_catalog.go)。
import type { PriceTier } from '@/features/models/types'

export type CanvasCatalogModel = {
  id: number
  remote_id: string
  display_name: string
  capabilities: string
  enabled: boolean
  description?: string
  pricing?: string
  limitations?: string
  contract: string
  param_schema?: string
  schema_override?: string
  requires_vocab: number
  sort_order: number
  created_time?: number
  updated_time?: number
  // 派生自 abilities,不是这一行自己存的列;/api/canvas/admin/models 的
  // GetAllCanvasCatalogModelsAdmin 直接 marshal 这个 struct,该字段 Go 侧
  // 早已存在(见 controller/canvas_catalog.go 的 GroupVisible),这里之前漏加。
  group_visible?: boolean
  /** pricing 文案来源:auto = 后端按计费真源生成;custom = 管理员手填。 */
  pricing_source?: 'auto' | 'custom'
}

// 对应 Go 端 controller.canvasCatalogOverviewRow (controller/canvas_catalog_admin.go)。
// GET /api/canvas/admin/catalog-overview 的一行:中转站一个已启用模型,
// 关联它(可能没有的)models 行与(可能没有的)canvas_catalog_model 行。
export type CanvasCatalogOverviewRow = {
  model_name: string
  model_id: number
  catalog_id: number
  /** 画布目录条目自己的显示名(目录侧可改);未配置的模型为空。 */
  display_name: string
  /** 元信息页(models 表)维护的显示名 —— 新增条目时用它预填表单。 */
  meta_display_name: string
  /** 元信息页(models 表)维护的模型说明,目录侧只读。 */
  description: string
  /**
   * 当前能调用该模型的用户分组,与元信息页「启用分组」列同源(abilities 缓存)。
   * 后端已排序,因此两页对同一模型给出的顺序也一致。
   */
  enable_groups: string[]
  /**
   * 正在为这个模型供能的启用渠道,与 abilities/channels 同源(后端已按渠道 ID
   * 升序排好)。管理端「按渠道筛选」拿它做行匹配 —— 只含启用中的渠道,停用或
   * 删除的渠道不会出现在这里,因此按渠道筛出来的就是「现在真的能走这条渠道」。
   */
  channels: CanvasCatalogOverviewChannel[]
  contract: string
  capabilities: string
  catalog_enabled: boolean
  model_status: number
  ready: boolean
  group_pricing_enabled: boolean
  group_prices: CanvasCatalogOverviewGroupPrice[]
}

/** 一个为模型供能的启用渠道:筛选项按 id 取值、按「名称 (#id)」展示。 */
export type CanvasCatalogOverviewChannel = {
  id: number
  name: string
}

/**
 * 一个模型在元信息页(models 表)里的展示字段。目录侧只读,用途是「新增条目」
 * 时把管理员已经填过的显示名/说明直接带进表单,免得重打一遍、也免得两处对不上。
 */
export type CanvasCatalogModelMeta = {
  display_name: string
  description: string
}

export type CanvasCatalogOverviewGroupPrice = {
  group_name: string
  /**
   * 这一行的价格来自哪条计费路径，展示必须按它分支：
   * per_call 按次固定价 / tier_table 档表 / ratio 按 token 倍率 /
   * tiered_expr 表达式计费（价格不在任何价格表里）。空 = 未定价。
   */
  billing_mode?: string
  quota_type: number
  // null = 分别定价模式下这个分组没配置价格(不可用)。区分 null 与 0 ——
  // 0 是"这个分组免费",null 是"没配置",两者语义不同,渲染时不能混用。
  price: number | null
  // 档位计费的档表。非空时该分组的计费以档表为准，展示"档表 ×N"徽章。
  price_tiers?: PriceTier[] | null
  /** 表达式计费的原文（billing_mode=tiered_expr 时有值）。 */
  billing_expr?: string
  /** 按 token 倍率折算出的每百万 token 美元价（billing_mode=ratio 时有值）。 */
  input_price_per_m?: number
  output_price_per_m?: number
}
