package model

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/samber/lo"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Ability struct {
	Group     string  `json:"group" gorm:"type:varchar(64);primaryKey;autoIncrement:false"`
	Model     string  `json:"model" gorm:"type:varchar(255);primaryKey;autoIncrement:false"`
	ChannelId int     `json:"channel_id" gorm:"primaryKey;autoIncrement:false;index"`
	Enabled   bool    `json:"enabled"`
	Priority  *int64  `json:"priority" gorm:"bigint;default:0;index"`
	Weight    uint    `json:"weight" gorm:"default:0;index"`
	Tag       *string `json:"tag" gorm:"index"`
}

type AbilityWithChannel struct {
	Ability
	ChannelType int `json:"channel_type"`
}

func GetAllEnableAbilityWithChannels() ([]AbilityWithChannel, error) {
	var abilities []AbilityWithChannel
	err := DB.Table("abilities").
		Select("abilities.*, channels.type as channel_type").
		Joins("left join channels on abilities.channel_id = channels.id").
		Where("abilities.enabled = ?", true).
		Scan(&abilities).Error
	return abilities, err
}

// GetGroupEnabledModels 返回该分组已启用的去重模型名。
//
// 返回 error 而不是把它吞掉:调用方必须能区分「这个分组确实没有可用模型」
// 与「查询失败了」。两者都返回空切片,但含义完全相反 ——
// 目录端点靠这个区分决定是收窄可见性还是放行全部(见 GetCanvasCatalog),
// 吞掉 error 会让一次瞬时 DB 故障把整份目录判成对所有人不可见。
func GetGroupEnabledModels(group string) ([]string, error) {
	var models []string
	err := DB.Table("abilities").
		Joins("INNER JOIN channels ON abilities.channel_id = channels.id").
		// 列名必须带 abilities. 前缀:channels 也有 group 列,JOIN 之后未限定的
		// commonGroupCol 是歧义列名(MySQL 1052 / SQLite "ambiguous column name"),
		// 会让这句 SQL 恒报错、本函数恒返回空集 —— 而调用方正是靠 error 区分
		// 「真的没有可用模型」与「查询失败」,一旦恒错,/v1/models 就恒空。
		Where("abilities."+commonGroupCol+" = ? AND abilities.enabled = ? AND channels.status = ?", group, true, 1).
		Distinct("abilities.model").
		Pluck("abilities.model", &models).Error
	if err != nil {
		return nil, err
	}
	return models, nil
}

// ModelChannelRef 是一个正在为某模型供能的渠道(id + 名称),供管理端按渠道
// 筛选目录行时做行匹配。只含启用中的渠道,判据与 GetEnabledModels 逐字一致。
type ModelChannelRef struct {
	ChannelId   int
	ChannelName string
}

// GetEnabledModelChannelRefs 一次查出「模型 → 启用渠道」的全量映射。
//
// 与 GetModelEnableGroups 的分组缓存刻意分开:分组缓存里只有 group 名,回答不了
// 「这个模型到底走哪条渠道」。总览接口一次取全量再按模型回填,避免 N 个模型
// 各查一次(N×1 查询)。
func GetEnabledModelChannelRefs() (map[string][]ModelChannelRef, error) {
	var rows []struct {
		Model       string
		ChannelId   int
		ChannelName string
	}
	// GROUP BY 而不是 DISTINCT:同一个渠道可能以多个分组出现在 abilities 里,
	// 这里要的是「模型 × 渠道」去重,不是整行去重。三个库都支持这种写法。
	err := DB.Table("abilities").
		Select("abilities.model AS model, abilities.channel_id AS channel_id, channels.name AS channel_name").
		Joins("INNER JOIN channels ON abilities.channel_id = channels.id").
		Where("abilities.enabled = ? AND channels.status = ?", true, 1).
		Group("abilities.model, abilities.channel_id, channels.name").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}

	refs := make(map[string][]ModelChannelRef, len(rows))
	for _, row := range rows {
		refs[row.Model] = append(refs[row.Model], ModelChannelRef{
			ChannelId:   row.ChannelId,
			ChannelName: row.ChannelName,
		})
	}
	return refs, nil
}

func GetEnabledModels() []string {
	var models []string
	// Find distinct models from enabled abilities with enabled channels (status = 1)
	DB.Table("abilities").
		Joins("INNER JOIN channels ON abilities.channel_id = channels.id").
		Where("abilities.enabled = ? AND channels.status = ?", true, 1).
		Distinct("abilities.model").
		Pluck("abilities.model", &models)
	return models
}

// GetEnabledModelsAmong 是 GetEnabledModels 的按名收窄版:只回答 names 里的哪些
// 模型当前仍被至少一个启用渠道提供,返回集合而非切片(调用方只需判断有无)。
//
// 判据与 GetEnabledModels 逐字相同,为什么另起一个而不是复用它:
//
//  1. **要 error**。GetEnabledModels 把 Pluck 的错误吞掉、失败时返回空切片 —— 它
//     的调用方都是「拿到空集就什么都不显示」的场景,吞掉是安全的。但状态级联的
//     调用方反过来:空集意味着「没有任何渠道提供」,会被解读成「该停用」。一次查询
//     失败就静默把在线的模型全停掉,是不可逆的对外表现。这里必须把错误交出去,
//     让调用方决定「这次什么都别写」。
//  2. **要收窄**。级联只关心本次渠道变更涉及的那几个名字,没必要把全表模型名拉回
//     来再取交集。
func GetEnabledModelsAmong(names []string) (map[string]struct{}, error) {
	if len(names) == 0 {
		return map[string]struct{}{}, nil
	}

	var models []string
	err := DB.Table("abilities").
		Joins("INNER JOIN channels ON abilities.channel_id = channels.id").
		Where("abilities.enabled = ? AND channels.status = ?", true, 1).
		Where("abilities.model IN ?", names).
		Distinct("abilities.model").
		Pluck("abilities.model", &models).Error
	if err != nil {
		return nil, err
	}

	covered := make(map[string]struct{}, len(models))
	for _, name := range models {
		covered[name] = struct{}{}
	}
	return covered, nil
}

func GetAllEnableAbilities() []Ability {
	var abilities []Ability
	DB.Find(&abilities, "enabled = ?", true)
	return abilities
}

func getPriority(group string, model string, retry int) (int, error) {

	var priorities []int
	err := DB.Model(&Ability{}).
		Select("DISTINCT(priority)").
		Where(commonGroupCol+" = ? and model = ? and enabled = ?", group, model, true).
		Order("priority DESC").              // 按优先级降序排序
		Pluck("priority", &priorities).Error // Pluck用于将查询的结果直接扫描到一个切片中

	if err != nil {
		// 处理错误
		return 0, err
	}

	if len(priorities) == 0 {
		// 如果没有查询到优先级，则返回错误
		return 0, errors.New("数据库一致性被破坏")
	}

	// 确定要使用的优先级
	var priorityToUse int
	if retry >= len(priorities) {
		// 如果重试次数大于优先级数，则使用最小的优先级
		priorityToUse = priorities[len(priorities)-1]
	} else {
		priorityToUse = priorities[retry]
	}
	return priorityToUse, nil
}

func getChannelQuery(group string, model string, retry int) (*gorm.DB, error) {
	maxPrioritySubQuery := DB.Model(&Ability{}).Select("MAX(priority)").Where(commonGroupCol+" = ? and model = ? and enabled = ?", group, model, true)
	channelQuery := DB.Where(commonGroupCol+" = ? and model = ? and enabled = ? and priority = (?)", group, model, true, maxPrioritySubQuery)
	if retry != 0 {
		priority, err := getPriority(group, model, retry)
		if err != nil {
			return nil, err
		} else {
			channelQuery = DB.Where(commonGroupCol+" = ? and model = ? and enabled = ? and priority = ?", group, model, true, priority)
		}
	}

	return channelQuery, nil
}

func GetChannel(group string, model string, retry int, requestPath string) (*Channel, error) {
	var abilities []Ability

	var err error = nil
	channelQuery, err := getChannelQuery(group, model, retry)
	if err != nil {
		return nil, err
	}
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) || common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		err = channelQuery.Order("weight DESC").Find(&abilities).Error
	} else {
		err = channelQuery.Order("weight DESC").Find(&abilities).Error
	}
	if err != nil {
		return nil, err
	}
	abilities = filterAbilitiesByRequestPathAndModel(abilities, requestPath, model)
	channel := Channel{}
	if len(abilities) > 0 {
		// Randomly choose one
		weightSum := uint(0)
		for _, ability_ := range abilities {
			weightSum += ability_.Weight + 10
		}
		// Randomly choose one
		weight := common.GetRandomInt(int(weightSum))
		for _, ability_ := range abilities {
			weight -= int(ability_.Weight) + 10
			//log.Printf("weight: %d, ability weight: %d", weight, *ability_.Weight)
			if weight <= 0 {
				channel.Id = ability_.ChannelId
				break
			}
		}
	} else {
		return nil, nil
	}
	err = DB.First(&channel, "id = ?", channel.Id).Error
	return &channel, err
}

// filterAbilitiesByRequestPathAndModel restricts candidates by request path and
// model for the DB (non-memory-cache) selection path. Only Advanced Custom
// (type 58) channels are path-checked: kept only when one of their routes matches
// requestPath and model; all other channel types always pass. When requestPath is
// empty, filtering is skipped.
func filterAbilitiesByRequestPathAndModel(abilities []Ability, requestPath string, model string) []Ability {
	if requestPath == "" || len(abilities) == 0 {
		return abilities
	}

	channelIds := make([]int, 0, len(abilities))
	seen := make(map[int]struct{}, len(abilities))
	for _, ability := range abilities {
		if _, ok := seen[ability.ChannelId]; ok {
			continue
		}
		seen[ability.ChannelId] = struct{}{}
		channelIds = append(channelIds, ability.ChannelId)
	}

	var channels []*Channel
	if err := DB.Where("id IN ?", channelIds).Find(&channels).Error; err != nil {
		// On error, fall back to unfiltered candidates to avoid blocking selection
		return abilities
	}

	advancedConfigs := make(map[int]*dto.AdvancedCustomConfig)
	for _, channel := range channels {
		if channel.Type == constant.ChannelTypeAdvancedCustom {
			advancedConfigs[channel.Id] = channel.GetOtherSettings().AdvancedCustom
		}
	}

	filtered := make([]Ability, 0, len(abilities))
	for _, ability := range abilities {
		config, isAdvancedCustom := advancedConfigs[ability.ChannelId]
		if !isAdvancedCustom {
			filtered = append(filtered, ability)
			continue
		}
		if config != nil && config.SupportsPathForModel(requestPath, model) {
			filtered = append(filtered, ability)
		}
	}
	return filtered
}

func (channel *Channel) AddAbilities(tx *gorm.DB) error {
	models_ := strings.Split(channel.Models, ",")
	groups_ := strings.Split(channel.Group, ",")
	abilitySet := make(map[string]struct{})
	abilities := make([]Ability, 0, len(models_))
	uniqueModels := make(map[string]struct{})
	for _, model := range models_ {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		uniqueModels[model] = struct{}{}
		for _, group := range groups_ {
			key := group + "|" + model
			if _, exists := abilitySet[key]; exists {
				continue
			}
			abilitySet[key] = struct{}{}
			ability := Ability{
				Group:     group,
				Model:     model,
				ChannelId: channel.Id,
				Enabled:   channel.Status == common.ChannelStatusEnabled,
				Priority:  channel.Priority,
				Weight:    uint(channel.GetWeight()),
				Tag:       channel.Tag,
			}
			abilities = append(abilities, ability)
		}
	}
	if len(abilities) == 0 {
		return nil
	}
	// choose DB or provided tx
	useDB := DB
	if tx != nil {
		useDB = tx
	}

	// Auto-create model meta records for models that don't exist
	if err := ensureModelsExist(useDB, uniqueModels); err != nil {
		return fmt.Errorf("failed to ensure models exist: %w", err)
	}

	for _, chunk := range lo.Chunk(abilities, 50) {
		err := useDB.Clauses(clause.OnConflict{DoNothing: true}).Create(&chunk).Error
		if err != nil {
			return err
		}
	}
	return nil
}

func (channel *Channel) DeleteAbilities() error {
	return DB.Where("channel_id = ?", channel.Id).Delete(&Ability{}).Error
}

// UpdateAbilities updates abilities of this channel.
// Make sure the channel is completed before calling this function.
func (channel *Channel) UpdateAbilities(tx *gorm.DB) error {
	isNewTx := false
	// 如果没有传入事务，创建新的事务
	if tx == nil {
		tx = DB.Begin()
		if tx.Error != nil {
			return tx.Error
		}
		isNewTx = true
		defer func() {
			if r := recover(); r != nil {
				tx.Rollback()
			}
		}()
	}

	// First delete all abilities of this channel
	err := tx.Where("channel_id = ?", channel.Id).Delete(&Ability{}).Error
	if err != nil {
		if isNewTx {
			tx.Rollback()
		}
		return err
	}

	// Then add new abilities
	models_ := strings.Split(channel.Models, ",")
	groups_ := strings.Split(channel.Group, ",")
	abilitySet := make(map[string]struct{})
	abilities := make([]Ability, 0, len(models_))
	uniqueModels := make(map[string]struct{})
	for _, model := range models_ {
		model = strings.TrimSpace(model)
		if model == "" {
			continue
		}
		uniqueModels[model] = struct{}{}
		for _, group := range groups_ {
			key := group + "|" + model
			if _, exists := abilitySet[key]; exists {
				continue
			}
			abilitySet[key] = struct{}{}
			ability := Ability{
				Group:     group,
				Model:     model,
				ChannelId: channel.Id,
				Enabled:   channel.Status == common.ChannelStatusEnabled,
				Priority:  channel.Priority,
				Weight:    uint(channel.GetWeight()),
				Tag:       channel.Tag,
			}
			abilities = append(abilities, ability)
		}
	}

	if len(abilities) > 0 {
		// Auto-create model meta records for models that don't exist
		if err = ensureModelsExist(tx, uniqueModels); err != nil {
			if isNewTx {
				tx.Rollback()
			}
			return fmt.Errorf("failed to ensure models exist: %w", err)
		}

		for _, chunk := range lo.Chunk(abilities, 50) {
			err = tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&chunk).Error
			if err != nil {
				if isNewTx {
					tx.Rollback()
				}
				return err
			}
		}
	}

	// 如果是新创建的事务，需要提交
	if isNewTx {
		return tx.Commit().Error
	}

	return nil
}

func UpdateAbilityStatus(channelId int, status bool) error {
	return DB.Model(&Ability{}).Where("channel_id = ?", channelId).Select("enabled").Update("enabled", status).Error
}

func UpdateAbilityStatusByTag(tag string, status bool) error {
	return DB.Model(&Ability{}).Where("tag = ?", tag).Select("enabled").Update("enabled", status).Error
}

func UpdateAbilityByTag(tag string, newTag *string, priority *int64, weight *uint) error {
	ability := Ability{}
	if newTag != nil {
		ability.Tag = newTag
	}
	if priority != nil {
		ability.Priority = priority
	}
	if weight != nil {
		ability.Weight = *weight
	}
	return DB.Model(&Ability{}).Where("tag = ?", tag).Updates(ability).Error
}

// ensureModelsExist creates Model records for any models that don't already exist in the models table.
// This ensures all models added through channels automatically have corresponding metadata entries.
func ensureModelsExist(db *gorm.DB, modelNames map[string]struct{}) error {
	if len(modelNames) == 0 {
		return nil
	}

	// Get list of model names
	names := make([]string, 0, len(modelNames))
	for name := range modelNames {
		name = strings.TrimSpace(name)
		if name != "" {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil
	}

	// Check which models already exist
	var existingModels []Model
	if err := db.Select("model_name").Where("model_name IN ?", names).Find(&existingModels).Error; err != nil {
		return err
	}

	existingMap := make(map[string]struct{}, len(existingModels))
	for _, m := range existingModels {
		existingMap[m.ModelName] = struct{}{}
	}

	// Create missing models
	now := common.GetTimestamp()
	modelsToCreate := make([]Model, 0)
	for _, name := range names {
		if _, exists := existingMap[name]; !exists {
			modelsToCreate = append(modelsToCreate, Model{
				ModelName:   name,
				Description: "",
				Status:      1,
				// 显式写 1，不靠 default:1 的数据库默认值兜底。该标签只在字段
				// 为零值时才接管（GORM 会把零值列整个从 INSERT 里省略），所以
				// 字面写 0 的净效果与写 1 相同 —— 但那是巧合，不是语义，而
				// sync_official 是「本行是否跟随自动同步」的闸门（元信息富化
				// 与 status 级联都以它为准），取 0 会让整行被静默跳过。
				SyncOfficial: 1,
				NameRule:     NameRuleExact,
				CreatedTime:  now,
				UpdatedTime:  now,
			})
		}
	}

	if len(modelsToCreate) > 0 {
		// Batch insert with conflict handling (in case of concurrent inserts)
		for _, chunk := range lo.Chunk(modelsToCreate, 50) {
			if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&chunk).Error; err != nil {
				return err
			}
		}
	}

	return nil
}

var fixLock = sync.Mutex{}

func FixAbility() (int, int, error) {
	lock := fixLock.TryLock()
	if !lock {
		return 0, 0, errors.New("已经有一个修复任务在运行中，请稍后再试")
	}
	defer fixLock.Unlock()

	// truncate abilities table
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		err := DB.Exec("DELETE FROM abilities").Error
		if err != nil {
			common.SysLog(fmt.Sprintf("Delete abilities failed: %s", err.Error()))
			return 0, 0, err
		}
	} else {
		err := DB.Exec("TRUNCATE TABLE abilities").Error
		if err != nil {
			common.SysLog(fmt.Sprintf("Truncate abilities failed: %s", err.Error()))
			return 0, 0, err
		}
	}
	var channels []*Channel
	// Find all channels
	err := DB.Model(&Channel{}).Find(&channels).Error
	if err != nil {
		return 0, 0, err
	}
	if len(channels) == 0 {
		return 0, 0, nil
	}
	successCount := 0
	failCount := 0
	for _, chunk := range lo.Chunk(channels, 50) {
		ids := lo.Map(chunk, func(c *Channel, _ int) int { return c.Id })
		// Delete all abilities of this channel
		err = DB.Where("channel_id IN ?", ids).Delete(&Ability{}).Error
		if err != nil {
			common.SysLog(fmt.Sprintf("Delete abilities failed: %s", err.Error()))
			failCount += len(chunk)
			continue
		}
		// Then add new abilities
		for _, channel := range chunk {
			err = channel.AddAbilities(nil)
			if err != nil {
				common.SysLog(fmt.Sprintf("Add abilities for channel %d failed: %s", channel.Id, err.Error()))
				failCount++
			} else {
				successCount++
			}
		}
	}
	InitChannelCache()
	return successCount, failCount, nil
}
