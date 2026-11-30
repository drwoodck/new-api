package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/canvas_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// setupCatalogGroupFilterTestDB 与 setupCatalogTestDB(canvas_catalog_test.go)同一
// 建库方式,额外迁移 abilities 与 model_group_prices 表 —— 目录下发现在同时
// 读取「分组授权(abilities)」与「分组价格(model_group_prices)」,但只有前者
// 决定可见性。
// 路由前插入一个中间件,把 constant.ContextKeyUsingGroup 写进 context ——
// 模拟 TokenAuthReadOnly 已经算好的有效分组,不重新走完整鉴权链路。
func setupCatalogGroupFilterTestDB(t *testing.T, effectiveGroup string) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)

	// model.GetGroupEnabledModels builds its WHERE clause with the unexported
	// commonGroupCol (backtick- or quote-escaped "group" column name), which is
	// only populated by model.InitDB() -> initCol(). Reuse the same
	// initModelListColumnNames helper model_list_test.go already uses for this
	// exact reason, rather than inventing new test infra.
	initModelListColumnNames(t)

	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			sqlDB.Close()
		}
	})
	model.DB = db
	require.NoError(t, db.AutoMigrate(
		&model.CanvasCatalogModel{},
		&model.Ability{},
		&model.Channel{},
		&model.Model{},
		&model.ModelGroupPrice{},
		&model.Vendor{},
	))
	// GetGroupEnabledModels 是 abilities INNER JOIN channels 且只认 status=1;
	// 没有这条渠道行就一行都匹配不到。
	require.NoError(t, db.Create(&model.Channel{
		Id: 1, Key: "group-filter-key", Status: common.ChannelStatusEnabled,
		Name: "group-filter-channel",
	}).Error)

	// 分组供应商策略是包级状态:每个用例从「全部可见」开始并复位。
	require.NoError(t, canvas_setting.UpdateGroupProviderPoliciesByJSONString("{}"))
	t.Cleanup(func() {
		_ = canvas_setting.UpdateGroupProviderPoliciesByJSONString("{}")
	})

	router := gin.New()
	router.Use(func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyUsingGroup, effectiveGroup)
		c.Next()
	})
	router.GET("/api/canvas/catalog", GetCanvasCatalog)
	return router
}

func createCatalogModel(t *testing.T, remoteID string) {
	t.Helper()
	createCatalogModelEnabled(t, remoteID, true)
}

func createCatalogModelEnabled(t *testing.T, remoteID string, enabled bool) {
	t.Helper()
	require.NoError(t, model.DB.Create(&model.CanvasCatalogModel{
		RemoteID: remoteID, DisplayName: remoteID, Capabilities: "video_gen",
		Enabled: boolPtr(enabled), Contract: "c1", RequiresVocab: 1,
	}).Error)
}

// createGroupPricedModel 建一个「开了分组分别定价 + 某个分组有价」的模型。
// 价格行只影响价格下发,永远不能把模型变成「该分组可见」。
func createGroupPricedModel(t *testing.T, remoteID, group string, price float64) {
	t.Helper()
	require.NoError(t, model.DB.Create(&model.Model{
		ModelName: remoteID, Status: 1, GroupPricingEnabled: true,
	}).Error)
	model.RefreshPricing()
	require.NoError(t, model.DB.Create(&model.ModelGroupPrice{
		ModelName: remoteID, GroupName: group, ModelPrice: float64Ptr(price),
	}).Error)
}

func fetchCatalog(t *testing.T, router *gin.Engine) catalogResponse {
	t.Helper()
	w := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/api/canvas/catalog", nil)
	router.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var resp catalogResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	return resp
}

// visibleByRemote 把 wire 结果折成 remote_id → group_visible,便于断言「谁可见」。
func visibleByRemote(resp catalogResponse) map[string]bool {
	out := make(map[string]bool, len(resp.Models))
	for _, m := range resp.Models {
		out[m.RemoteID] = m.GroupVisible
	}
	return out
}

// TestGetCanvasCatalogMarksOnlyGrantedModelsVisible 锁住分组可见性的唯一口径:
// 只有 abilities 里被授权的模型 group_visible=true;条目仍然全量下发,
// 不可见的用 false 表达(客户端据此把本地行的可见性翻下去)。
func TestGetCanvasCatalogMarksOnlyGrantedModelsVisible(t *testing.T) {
	router := setupCatalogGroupFilterTestDB(t, "vip")

	createCatalogModel(t, "vip-granted")   // 授权 + 有价 → 可见
	createCatalogModel(t, "vip-unpriced")  // 授权但没价 → 可见(价格由客户端按无价隐藏)
	createCatalogModel(t, "other-granted") // 只有别的分组有授权 → 不可见
	createCatalogModelEnabled(t, "vip-retired", false)

	require.NoError(t, model.DB.Create(&model.Ability{Group: "vip", Model: "vip-granted", ChannelId: 1, Enabled: true}).Error)
	require.NoError(t, model.DB.Create(&model.Ability{Group: "vip", Model: "vip-unpriced", ChannelId: 1, Enabled: true}).Error)
	require.NoError(t, model.DB.Create(&model.Ability{Group: "vip", Model: "vip-retired", ChannelId: 1, Enabled: true}).Error)
	require.NoError(t, model.DB.Create(&model.Ability{Group: "default", Model: "other-granted", ChannelId: 1, Enabled: true}).Error)
	// 给 other-granted 配了调用者分组的价格:价格不能让一个未授权的模型可见。
	createGroupPricedModel(t, "other-granted", "vip", 2)

	resp := fetchCatalog(t, router)
	require.Len(t, resp.Models, 4, "目录条目全量下发,不可见只体现在 group_visible 上")

	visible := visibleByRemote(resp)
	assert.True(t, visible["vip-granted"])
	assert.True(t, visible["vip-unpriced"], "有授权但没配价 ≠ 不可见,价格由客户端按无价隐藏")
	assert.True(t, visible["vip-retired"], "运营方下架用 enabled=false 表达,与分组可见性正交")
	assert.False(t, visible["other-granted"], "只有别的分组授权 + 本分组价格行 → 仍然不可见")
}

// TestGetCanvasCatalogGroupWithoutAbilitiesHidesEverything 是本次 bug 的回归测试:
// 新建分组(如 外部vip3)在渠道里还没有任何授权行,却可能已经配了分组价格。
// 旧实现把「空授权」当成「配置漏了」,把整份目录按可见下发;正确行为是
// 一条都不可见 —— 授权只认 abilities,价格行永远不授予可见性。
func TestGetCanvasCatalogGroupWithoutAbilitiesHidesEverything(t *testing.T) {
	router := setupCatalogGroupFilterTestDB(t, "外部vip3")

	createCatalogModel(t, "priced-only")  // 配了该分组价格,但没授权
	createCatalogModel(t, "unpriced")     // 没价格也没授权
	createCatalogModel(t, "granted-else") // 只在别的分组授权
	createGroupPricedModel(t, "priced-only", "外部vip3", 3)
	createGroupPricedModel(t, "unpriced", "外部vip3", 4)
	require.NoError(t, model.DB.Create(&model.Ability{Group: "内部特惠", Model: "granted-else", ChannelId: 1, Enabled: true}).Error)

	resp := fetchCatalog(t, router)
	require.Len(t, resp.Models, 3, "条目仍然全量下发,客户端才能把上一轮的行翻成隐藏")
	for _, m := range resp.Models {
		assert.False(t, m.GroupVisible, "分组没有任何授权:模型 %s 不能可见", m.RemoteID)
	}
}

// TestGetCanvasCatalogAbilitiesQueryErrorHidesEverything 查询失败必须 fail-closed:
// 一次瞬时 DB 故障不能把整份目录放大给所有人。
func TestGetCanvasCatalogAbilitiesQueryErrorHidesEverything(t *testing.T) {
	router := setupCatalogGroupFilterTestDB(t, "vip")

	createCatalogModel(t, "vip-model")
	require.NoError(t, model.DB.Create(&model.Ability{Group: "vip", Model: "vip-model", ChannelId: 1, Enabled: true}).Error)

	// 迁移后删表:GetGroupEnabledModels 必然报错。
	require.NoError(t, model.DB.Migrator().DropTable(&model.Ability{}))

	resp := fetchCatalog(t, router)
	require.Len(t, resp.Models, 1)
	assert.False(t, resp.Models[0].GroupVisible, "查询失败按无授权处理")
}

// TestGetCanvasCatalogNoGroupContextHidesEverything 取不到有效分组时没有授权,
// 不能退化成「全部可见」。
func TestGetCanvasCatalogNoGroupContextHidesEverything(t *testing.T) {
	router := setupCatalogGroupFilterTestDB(t, "")

	createCatalogModel(t, "any-model")
	createCatalogModel(t, "another-model")

	resp := fetchCatalog(t, router)
	require.Len(t, resp.Models, 2)
	for _, m := range resp.Models {
		assert.False(t, m.GroupVisible)
	}
}

// TestGetCanvasCatalogProviderPolicyExcludingCatalogProvider 分组策略禁止目录
// 供应商(kungai)时,整份目录都不可见 —— 即使模型本身有授权。
func TestGetCanvasCatalogProviderPolicyExcludingCatalogProvider(t *testing.T) {
	router := setupCatalogGroupFilterTestDB(t, "外部vip1")

	createCatalogModel(t, "granted-model")
	require.NoError(t, model.DB.Create(&model.Ability{Group: "外部vip1", Model: "granted-model", ChannelId: 1, Enabled: true}).Error)
	require.NoError(t, canvas_setting.UpdateGroupProviderPoliciesByJSONString(
		`{"外部vip1": {"mode": "except", "providers": ["builtin-kungai"]}}`))

	resp := fetchCatalog(t, router)
	require.Len(t, resp.Models, 1)
	assert.False(t, resp.Models[0].GroupVisible, "kungai 被策略禁止时它的模型一律不可见")
	assert.Equal(t, canvas_setting.ProviderModeExcept, resp.ProviderPolicy.Mode)
	assert.Equal(t, []string{"builtin-kungai"}, resp.ProviderPolicy.Providers)
}

// TestGetCanvasCatalogProviderPolicyOnlyCatalogProviderKeepsGrants 只允许
// kungai 的分组:授权判定照旧,其它供应商由客户端按策略隐藏。
func TestGetCanvasCatalogProviderPolicyOnlyCatalogProviderKeepsGrants(t *testing.T) {
	router := setupCatalogGroupFilterTestDB(t, "外部vip3")

	createCatalogModel(t, "granted-model")
	createCatalogModel(t, "ungranted-model")
	require.NoError(t, model.DB.Create(&model.Ability{Group: "外部vip3", Model: "granted-model", ChannelId: 1, Enabled: true}).Error)
	require.NoError(t, canvas_setting.UpdateGroupProviderPoliciesByJSONString(
		`{"外部vip3": {"mode": "only", "providers": ["builtin-kungai"]}}`))

	resp := fetchCatalog(t, router)
	visible := visibleByRemote(resp)
	assert.True(t, visible["granted-model"])
	assert.False(t, visible["ungranted-model"])
	assert.Equal(t, canvas_setting.ProviderModeOnly, resp.ProviderPolicy.Mode)
}

// TestGetCanvasCatalogDeliversEmptyProviderPolicyByDefault 未配置策略的分组
// 收到 mode=all,客户端据此不做供应商收窄。
func TestGetCanvasCatalogDeliversEmptyProviderPolicyByDefault(t *testing.T) {
	router := setupCatalogGroupFilterTestDB(t, "default")

	createCatalogModel(t, "m")
	resp := fetchCatalog(t, router)
	assert.Equal(t, canvas_setting.ProviderModeAll, resp.ProviderPolicy.Mode)
	assert.Empty(t, resp.ProviderPolicy.Providers)
	assert.Equal(t, "default", resp.Group)
}

// TestGetCanvasCatalogUnifiedModeModelStaysDeliverable 统一模式(未开分组定价、
// 价格配在全局 ratio_setting)的模型同样只是一条目条目 —— 可见性由授权决定,
// 与价格模式无关。
func TestGetCanvasCatalogUnifiedModeModelStaysDeliverable(t *testing.T) {
	router := setupCatalogGroupFilterTestDB(t, "vip")

	savedModelPrice := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(savedModelPrice)) })
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"unified-priced":0.4}`))

	createCatalogModel(t, "unified-priced")
	createCatalogModel(t, "unified-unpriced")
	require.NoError(t, model.DB.Create(&model.Ability{Group: "vip", Model: "unified-priced", ChannelId: 1, Enabled: true}).Error)
	require.NoError(t, model.DB.Create(&model.Ability{Group: "vip", Model: "unified-unpriced", ChannelId: 1, Enabled: true}).Error)

	resp := fetchCatalog(t, router)
	visible := visibleByRemote(resp)
	assert.True(t, visible["unified-priced"])
	assert.True(t, visible["unified-unpriced"])
}
