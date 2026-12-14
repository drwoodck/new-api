package controller

import (
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRefundLogCaptureTakeOnce(t *testing.T) {
	capture := &refundLogCapture{}
	info := &relaycommon.RelayInfo{TokenId: 3}
	capture.ObserveRefund(40000, info)

	quota, got := capture.take()
	assert.Equal(t, 40000, quota)
	assert.Same(t, info, got)

	quota, got = capture.take()
	assert.Zero(t, quota)
	assert.Nil(t, got)
}

// 缺任务号 / 缺额度时只做早退，不触发写库。
func TestRecordTaskRefundLogSkipsIncompleteInput(t *testing.T) {
	recordTaskRefundLog("", &relaycommon.RelayInfo{}, 100, "x")
	recordTaskRefundLog("task_x", nil, 100, "x")
	recordTaskRefundLog("task_x", &relaycommon.RelayInfo{}, 0, "x")
}

func setupRefundLogTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	common.RedisEnabled = false

	originalDB, originalLogDB := model.DB, model.LOG_DB
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Log{}))

	t.Cleanup(func() {
		model.DB = originalDB
		model.LOG_DB = originalLogDB
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

// 退款必须作为 type=6 记录出现在使用日志里，并带 task_id 供对账。
func TestRecordTaskRefundLogWritesRefundEntry(t *testing.T) {
	db := setupRefundLogTestDB(t)
	require.NoError(t, db.Create(&model.User{Id: 25, Username: "u25"}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 231, UserId: 25, Name: "tk231", Key: "sk-test-refund"}).Error)

	info := &relaycommon.RelayInfo{
		UserId:          25,
		TokenId:         231,
		UsingGroup:      "内部特惠",
		OriginModelName: "muse-image",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: 54},
	}
	info.PriceData = types.PriceData{ModelPrice: 0.06}
	info.PriceData.GroupRatioInfo.GroupRatio = 1

	recordTaskRefundLog("task_refund_log", info, 30000, "上游返回 200 但无可用图片")

	var entry model.Log
	require.NoError(t, db.Where("type = ?", model.LogTypeRefund).First(&entry).Error)
	assert.Equal(t, 30000, entry.Quota)
	assert.Equal(t, 25, entry.UserId)
	assert.Equal(t, 54, entry.ChannelId)
	assert.Equal(t, "muse-image", entry.ModelName)
	assert.Equal(t, 231, entry.TokenId)
	assert.Equal(t, "tk231", entry.TokenName)
	assert.Contains(t, entry.Other, `"task_id":"task_refund_log"`)
	assert.Contains(t, entry.Other, `"reason":"上游返回 200 但无可用图片"`)
}
