package controller

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// setupFailedTaskTestDB 建一个只有 tasks 表的私有库，并在用例结束后还原 model.DB。
func setupFailedTaskTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	gin.SetMode(gin.TestMode)
	common.RedisEnabled = false

	originalDB := model.DB
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.Task{}))

	t.Cleanup(func() {
		model.DB = originalDB
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return db
}

func failedTaskTestRelayInfo() *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		UserId:          25,
		UsingGroup:      "default",
		TokenId:         231,
		BillingSource:   "wallet",
		OriginModelName: "lec-c1-qn-2-5-3010",
		// ChannelMeta 非空才会把模型名写进 properties：成功链路里 InitChannelMeta
		// 一定会填它，失败链路同样如此，用例必须还原这个前提，否则 model_name 为空。
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: 55, ChannelId: 31},
		// Action / PublicTaskID 挂在嵌入的 TaskRelayInfo 上，RelayTask 的
		// GenRelayInfo(RelayFormatTask) 一定会初始化它。
		TaskRelayInfo: &relaycommon.TaskRelayInfo{
			Action:       "generate",
			PublicTaskID: "task_2fK7Ry7lXWoqQikrL9h8r2jVPcufNoZs",
		},
	}
}

func failedTaskTestContext() *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("channel_type", 55)
	return c
}

func TestFailedTaskFailReason(t *testing.T) {
	cases := []struct {
		name    string
		taskErr *taskdto.TaskError
		want    string
	}{
		{
			name:    "4xx 原样保留上游原话",
			taskErr: &taskdto.TaskError{Message: "该模型最多上传 10 张参考图", StatusCode: 400},
			want:    "该模型最多上传 10 张参考图",
		},
		{
			name:    "5xx 标注上游结果未知",
			taskErr: &taskdto.TaskError{Message: "bad gateway", StatusCode: 502},
			want:    "[上游结果未知，可能已建任务] bad gateway",
		},
		{
			name:    "请求层失败标注上游结果未知",
			taskErr: &taskdto.TaskError{Code: "do_request_failed", Message: "do request failed: timeout", StatusCode: 500},
			want:    "[上游结果未知，可能已建任务] do request failed: timeout",
		},
		{
			name:    "空消息回退到错误码",
			taskErr: &taskdto.TaskError{Code: "invalid_response", StatusCode: 500},
			want:    "[上游结果未知，可能已建任务] invalid_response",
		},
		{
			name:    "消息与错误码都为空时仍留一句话",
			taskErr: &taskdto.TaskError{StatusCode: 500},
			want:    "[上游结果未知，可能已建任务] 提交失败",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, failedTaskFailReason(tc.taskErr))
		})
	}
}

// TestRecordFailedTaskPersistsTerminalRow 钉住「提交失败也要在任务日志里留一行」：
// 行必须是终态、不占额度、带得上游原话，且不会被任务轮询再提交一次。
func TestRecordFailedTaskPersistsTerminalRow(t *testing.T) {
	db := setupFailedTaskTestDB(t)

	recordFailedTask(
		failedTaskTestContext(),
		failedTaskTestRelayInfo(),
		&taskdto.TaskError{Message: "该模型最多上传 10 张参考图", StatusCode: 400},
	)

	var task model.Task
	require.NoError(t, db.Where("task_id = ?", "task_2fK7Ry7lXWoqQikrL9h8r2jVPcufNoZs").First(&task).Error)
	assert.Equal(t, model.TaskStatus(model.TaskStatusFailure), task.Status)
	assert.Equal(t, "100%", task.Progress)
	assert.Zero(t, task.Quota, "失败行不能再带额度，否则会被当成预扣/结算对象")
	assert.Equal(t, "该模型最多上传 10 张参考图", task.FailReason)
	assert.Equal(t, "lec-c1-qn-2-5-3010", task.ModelName)
	assert.Equal(t, 25, task.UserId)
	assert.Equal(t, 31, task.ChannelId)
	assert.Equal(t, "55", string(task.Platform))
	assert.Equal(t, 231, task.PrivateData.TokenId)
	assert.NotZero(t, task.FinishTime)

	// 终态行不能被轮询当成"还没跑完的任务"——否则会被反复提交给上游。
	assert.Empty(t, model.GetAllUnFinishSyncTasks(10))
}

func TestRecordFailedTaskMarksUnknownUpstreamResult(t *testing.T) {
	db := setupFailedTaskTestDB(t)

	recordFailedTask(
		failedTaskTestContext(),
		failedTaskTestRelayInfo(),
		&taskdto.TaskError{Code: "do_request_failed", Message: "do request failed: i/o timeout", StatusCode: 500},
	)

	var task model.Task
	require.NoError(t, db.First(&task).Error)
	assert.Contains(t, task.FailReason, "上游结果未知")
	assert.Contains(t, task.FailReason, "i/o timeout")
}

func TestRecordFailedTaskSkipsLocalErrors(t *testing.T) {
	db := setupFailedTaskTestDB(t)

	// 本地错误：请求没发出去，上游不可能有任务，写进行里只会让任务日志失真。
	recordFailedTask(
		failedTaskTestContext(),
		failedTaskTestRelayInfo(),
		&taskdto.TaskError{Message: "参数错误", StatusCode: 400, LocalError: true},
	)
	// 缺参数时不能 panic，也不能落行。
	recordFailedTask(failedTaskTestContext(), nil, &taskdto.TaskError{Message: "x", StatusCode: 400})
	recordFailedTask(failedTaskTestContext(), failedTaskTestRelayInfo(), nil)

	var count int64
	require.NoError(t, db.Model(&model.Task{}).Count(&count).Error)
	assert.Zero(t, count)
}
