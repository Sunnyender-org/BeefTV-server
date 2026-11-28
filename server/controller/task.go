package controller

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

// UpdateTaskBulk 薄入口，实际轮询逻辑在 service 层
func UpdateTaskBulk() {
	service.TaskPollingLoop()
}

func GetAllTask(c *gin.Context) {
	market, valid := adminMarketQuery(c)
	if !valid {
		return
	}
	pageInfo := common.GetPageQuery(c)

	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	// 解析其他查询参数
	queryParams := model.SyncTaskQueryParams{
		Market:         market,
		Platform:       constant.TaskPlatform(c.Query("platform")),
		TaskID:         c.Query("task_id"),
		ModelName:      c.Query("model_name"),
		Group:          c.Query("group"),
		Username:       c.Query("username"),
		Status:         c.Query("status"),
		Action:         c.Query("action"),
		StartTimestamp: startTimestamp,
		EndTimestamp:   endTimestamp,
		ChannelID:      c.Query("channel_id"),
	}

	items := model.TaskGetAllTasks(pageInfo.GetStartIdx(), pageInfo.GetPageSize(), queryParams)
	total := model.TaskCountAllTasks(queryParams)
	pageInfo.SetTotal(int(total))
	rows, err := tasksToDto(c, items, true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetItems(rows)
	common.ApiSuccess(c, pageInfo)
}

func GetUserTask(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)

	userId := c.GetInt("id")

	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)

	queryParams := model.SyncTaskQueryParams{
		SiteMarket:     service.ResolveSiteContext(c.Request.Host).Market,
		Platform:       constant.TaskPlatform(c.Query("platform")),
		TaskID:         c.Query("task_id"),
		ModelName:      c.Query("model_name"),
		Group:          c.Query("group"),
		Status:         c.Query("status"),
		Action:         c.Query("action"),
		StartTimestamp: startTimestamp,
		EndTimestamp:   endTimestamp,
	}

	items := model.TaskGetAllUserTask(userId, pageInfo.GetStartIdx(), pageInfo.GetPageSize(), queryParams)
	total := model.TaskCountAllUserTask(userId, queryParams)
	pageInfo.SetTotal(int(total))
	rows, err := tasksToDto(c, items, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetItems(rows)
	common.ApiSuccess(c, pageInfo)
}

func tasksToDto(c *gin.Context, tasks []*model.Task, fillUser bool) ([]*dto.TaskDto, error) {
	var userIdMap map[int]*model.UserBase
	if fillUser {
		userIdMap = make(map[int]*model.UserBase)
		userIds := types.NewSet[int]()
		for _, task := range tasks {
			userIds.Add(task.UserId)
		}
		for _, userId := range userIds.Items() {
			cacheUser, err := model.GetUserCache(userId)
			if err == nil {
				userIdMap[userId] = cacheUser
			}
		}
	}
	model.HydrateOriginalReservedQuota(tasks)
	var site service.SiteContext
	hasSite := c != nil && c.Request != nil && strings.TrimSpace(c.Request.Host) != ""
	if hasSite {
		site = service.ResolveSiteContext(c.Request.Host)
	}
	adminSession := common.IsDashboardAdminSession(c)
	result := make([]*dto.TaskDto, len(tasks))
	for i, task := range tasks {
		if fillUser {
			if user, ok := userIdMap[task.UserId]; ok {
				task.Username = user.Username
			}
		}
		service.EnsureOfficialVideoTaskID(c.Request.Context(), task)
		dtoRow := relay.TaskModel2Dto(task)
		if !adminSession {
			dtoRow.FailReason = service.TaskFailReasonForSite(c, dtoRow.FailReason, task.ChannelId)
		}
		if fillUser && adminSession {
			dtoRow = relay.TaskModel2AdminDto(task)
		}
		if hasSite {
			dtoRow.ResultURL = rewriteDashboardVideoContentURL(dtoRow.ResultURL, task, site, adminSession)
		}
		result[i] = dtoRow
	}
	// The admin list spans every user; the viewer decides who may open a result.
	viewer := service.TaskLogViewer{
		UserID:       c.GetInt("id"),
		AdminSession: adminSession,
	}
	if err := service.EnrichTaskLogReceipts(c.Request.Context(), result, viewer); err != nil {
		return nil, err
	}
	return result, nil
}

func rewriteDashboardVideoContentURL(rawURL string, task *model.Task, site service.SiteContext, adminSession bool) string {
	if task == nil || rawURL == "" || strings.TrimSpace(site.APIBase) == "" {
		return rawURL
	}
	if !adminSession && !model.TaskMatchesEnterpriseBoundary(task, site.Market) {
		return rawURL
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return rawURL
	}
	escapedID := url.PathEscape(task.TaskID)
	if parsed.Path != "/v1/videos/"+task.TaskID+"/content" && parsed.Path != "/v1/videos/"+escapedID+"/content" {
		return rawURL
	}
	rewritten := strings.TrimRight(site.APIBase, "/") + "/videos/" + escapedID + "/content"
	if parsed.RawQuery != "" {
		rewritten += "?" + parsed.RawQuery
	}
	return rewritten
}
