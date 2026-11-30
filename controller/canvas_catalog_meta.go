package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"

	"github.com/gin-gonic/gin"
)

// GetCanvasCatalogMetaAdmin 下发画布目录表单需要的元数据:画布客户端支持的
// 契约清单、capability→contract 映射,以及内置供应商清单。
//
// 契约映射此前在前端硬编码过一份,与 constant/canvas_contract.go 双源漂移;
// 供应商清单同理 —— 「分组供应商可见性」要勾选 builtin-jinlin-seedance25
// 这种 id,前端再抄一份必然写错。统一由这里下发,前端只做展示。
func GetCanvasCatalogMetaAdmin(c *gin.Context) {
	contracts := constant.SupportedContracts()
	mapping := constant.CapabilityToContractMap()
	providers := constant.CanvasPresetProviders()

	common.SysLog("canvas_catalog_meta: supported_contracts=" + common.GetJsonString(contracts))
	common.SysLog("canvas_catalog_meta: capability_to_contract=" + common.GetJsonString(mapping))

	common.ApiSuccess(c, gin.H{
		"supported_contracts":    contracts,
		"capability_to_contract": mapping,
		"providers":              providers,
	})
}
