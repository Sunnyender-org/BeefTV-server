// Package controller —— playground_web_search.go
//
// POST /pg/web_search —— V2 ChatPlayground 联网搜索 tool 回灌入口。
//
// 前端 useApiRequest 拦截 web_search function tool_call 时调本 endpoint。
// 复用 /pg 已有 middleware：UserAuth + SystemPerformanceCheck + Distribute。
//
// 详细 spec / 架构: see service/web_search.go header comment.

package controller

import (
	"context"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// PlaygroundWebSearch —— POST /pg/web_search handler.
//
// Body:
//
//	{ "query": "...", "max_results": 5, "language": "zh-CN", "fetch_body": true }
//
// Response 200:
//
//	{ "success": true, "data": [{title, url, snippet, content}, ...] }
//
// 错误:
//
//	400 query 缺失 / JSON 错
//	500 SearXNG 不通 / 上游异常
//
// 单次请求总超时 30s（SearXNG 5-10s + 并行抓全文最长 5s + buffer）。
func PlaygroundWebSearch(c *gin.Context) {
	var opts service.WebSearchOptions
	if err := c.ShouldBindJSON(&opts); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "invalid json body: " + err.Error(),
		})
		return
	}
	if opts.Query == "" {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "query is required",
		})
		return
	}

	// 单次搜索硬上限 30s（SearXNG 30s + readability per-url 5s 并行 + 缓冲）
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()

	results, err := service.SearchWeb(ctx, opts)
	if err != nil {
		common.SysLog("playground web_search error: " + err.Error())
		c.JSON(http.StatusInternalServerError, gin.H{
			"success": false,
			"message": err.Error(),
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    results,
	})
}
