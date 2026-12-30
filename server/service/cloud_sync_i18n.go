package service

import (
	"strings"
	"unicode"
)

// ContainsHan reports whether s contains any CJK Han ideograph rune.
func ContainsHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// LocalizePlanNameForMarket returns an English display name for global-market
// responses while leaving domestic/enterprise plan names untouched.
func LocalizePlanNameForMarket(market, planCode, planName string) string {
	if market != SiteMarketGlobal {
		return planName
	}
	trimmed := strings.TrimSpace(planName)
	code := strings.ToLower(strings.TrimSpace(planCode))
	switch trimmed {
	case "Free 免费版", "免费版":
		return "Free"
	case "Pro 个人版", "Pro 会员":
		return "Pro"
	case "Studio 团队版", "Studio 团队云空间":
		return "Studio"
	case "Team 团队版", "团队版":
		return "Team"
	case "未开通团队云空间":
		return "No team cloud plan"
	}
	if !ContainsHan(trimmed) && trimmed != "" {
		return trimmed
	}
	switch code {
	case "free":
		return "Free"
	case "pro":
		return "Pro"
	case "studio":
		return "Studio"
	case "team":
		return "Team"
	default:
		return "Plan"
	}
}

// LocalizePlanDescriptionForMarket returns an English description for built-in
// plans on global-market responses while preserving enterprise/domestic copy.
func LocalizePlanDescriptionForMarket(market, planCode, desc string) string {
	if market != SiteMarketGlobal {
		return desc
	}
	trimmed := strings.TrimSpace(desc)
	if trimmed != "" && !ContainsHan(trimmed) {
		return trimmed
	}
	switch strings.ToLower(strings.TrimSpace(planCode)) {
	case "free":
		return "Personal creation with 1 GB cloud space and cross-device sync."
	case "pro":
		return "Multi-device sync and high-frequency personal creation."
	case "studio":
		return "Shared team cloud workspace with assignable sync seats and shared credit pool."
	default:
		return ""
	}
}

// LocalizePlanFeaturesForMarket returns English bullet items for built-in
// plans on global-market responses while preserving enterprise/domestic copy.
func LocalizePlanFeaturesForMarket(market, planCode string, features []string) []string {
	if market != SiteMarketGlobal {
		return features
	}
	hasHan := false
	for _, f := range features {
		if ContainsHan(f) {
			hasHan = true
			break
		}
	}
	if !hasHan {
		return features
	}
	switch strings.ToLower(strings.TrimSpace(planCode)) {
	case "free":
		return []string{
			"1 GB personal cloud space (manual sync per project)",
			"7-day version history",
			"Pay-as-you-go personal compute credits",
		}
	case "pro":
		return []string{
			"50 GB personal cloud space (100 GB monthly download)",
			"30-day version history with one-click restore",
			"Deduplicated fast uploads and multi-device sync",
		}
	case "studio":
		return []string{
			"200 GB shared team cloud space (1 TB monthly download)",
			"Includes 5 assignable sync seats",
			"90-day version history and shared team compute pool",
		}
	default:
		out := make([]string, 0, len(features))
		for _, f := range features {
			if !ContainsHan(f) {
				out = append(out, f)
			}
		}
		return out
	}
}

// LocalizeSpaceNameForMarket returns English labels for built-in space names
// on global-market responses while preserving custom user/team names.
func LocalizeSpaceNameForMarket(market, spaceName string) string {
	if market != SiteMarketGlobal {
		return spaceName
	}
	trimmed := strings.TrimSpace(spaceName)
	switch trimmed {
	case "个人空间", "":
		return "Personal Space"
	case "团队空间":
		return "Team Space"
	default:
		return spaceName
	}
}

var cloudSyncErrorExactEn = map[string]string{
	// Common request / JSON / team selector errors
	"请求体不能为空":                       "Request body cannot be empty.",
	"请求体超过大小限制":                     "Request body exceeds the size limit.",
	"请求体 JSON 格式无效":                 "Invalid JSON request body.",
	"请求参数格式无效或包含不支持的字段":             "Invalid request parameters or unsupported fields.",
	"请求体包含多余内容":                     "Request body contains unexpected trailing data.",
	"请求头与查询参数中的 team_id 不一致":        "The team_id header does not match the query parameter.",
	"请求体与查询参数中的 team_id 不一致":        "The team_id field does not match the query parameter.",
	"当前 API Key 已绑定固定团队空间，不允许切换至其他团队": "This API key is bound to a fixed team space and cannot access another team.",
	"未登录或凭证无效":                      "Unauthorized. Please sign in and try again.",
	"数据库服务暂不可用":                     "Database service is temporarily unavailable.",
	"云同步请求处理失败":                     "Cloud sync request failed.",
	"since 参数无效":                    "Invalid since parameter.",
	"limit 参数无效":                    "Invalid limit parameter.",
	"cursor 时间戳无效":                  "Invalid cursor timestamp.",
	"cursor 格式无效":                   "Invalid cursor format.",
	"cursor 画布标识无效":                 "Invalid cursor canvas ID.",
	"base_revision 不能为负数":           "base_revision cannot be negative.",
	"base_revision 必须为正整数":          "base_revision must be a positive integer.",
	"版本号必须为正整数":                     "Version number must be a positive integer.",
	"canvas_id 格式无效":                "Invalid canvas_id format.",
	"session_id 格式无效":               "Invalid session_id format.",
	"size_bytes 必须大于 0":             "size_bytes must be greater than 0.",
	"无效的 sha256 摘要格式":               "Invalid sha256 digest format.",
	"mime_type 长度超过限制":              "mime_type exceeds maximum length.",
	"mime_type 包含非法字符":              "mime_type contains invalid characters.",
	"mime_type 格式无效":                "Invalid mime_type format.",
	"不支持的 mime_type 类型":             "Unsupported mime_type.",
	"mode 仅支持 attachment、inline 或 preview": "mode must be one of: attachment, inline, or preview.",
	"仅支持常见光栅图片使用 preview 预览模式":      "preview mode is only supported for standard raster images.",
	"当前存储未开启图片预览缩放服务，请使用 inline 或 attachment 模式": "Image preview resizing is not enabled for this storage backend. Use inline or attachment mode.",
	"source_type 仅支持 mps_output 或 remote_url":    "source_type must be mps_output or remote_url.",
	"source_url 不能为空":               "source_url cannot be empty.",
	"job_id 或 object_key 参数无效":      "Invalid job_id or object_key.",
	"偏好设置仅属于个人账号，不支持团队空间或团队绑定密钥访问": "Preferences belong to personal accounts and cannot be accessed with a team space or team-bound key.",

	// Media MPS validation & errors
	"output_name 仅支持字母、数字、下划线和连字符，长度 1-64 位": "output_name must be 1-64 characters using only letters, digits, underscores, and hyphens.",
	"container 仅支持 mp4 或 mov":                "container must be mp4 or mov.",
	"quality 仅支持 standard 或 top_speed":       "quality must be standard or top_speed.",
	"label 操作仅支持 mp4 容器":                     "The label operation only supports the mp4 container.",
	"fps 必须在 0 到 60 之间":                      "fps must be between 0 and 60.",
	"width/height 必须在 0 到 3840 之间":           "width and height must be between 0 and 3840.",
	"merge 操作需要至少 1 个 clips 片段":              "The merge operation requires at least 1 clip.",
	"merge 片段数量不能超过 64 个":                    "The merge operation supports at most 64 clips.",
	"不支持的媒体编辑操作类型":                           "Unsupported media edit operation.",
	"缺少输入素材 sha256":                          "Missing input asset sha256.",
	"输入素材必须为合法的 sha256 摘要":                   "Input asset must be a valid sha256 digest.",
	"输入素材不存在或尚未完成上传确认":                       "Input asset does not exist or has not finished upload confirmation.",
	"相同的 request_id 不允许用于不同的请求参数":            "The same request_id cannot be reused with different parameters.",
	"云端媒体处理服务尚未启用":                           "Cloud media processing is not enabled.",
	"当前账号暂无权使用云端媒体处理":                        "Your account does not have access to cloud media processing.",
	"当前套餐暂未开通云端媒体处理权益，请升级支持网页版的套餐":           "Your current plan does not include cloud media processing. Please upgrade to a Web-enabled plan.",
	"当前空间会员状态不允许发起媒体处理":                      "Your space membership status does not allow starting media processing jobs.",
	"媒体任务尚未完成":                               "Media job is not yet completed.",
	"媒体任务输出与当前存储地域不一致":                       "Media job output does not match the current storage region.",
	"任务不存在":                                  "Job not found.",
	"任务输出对象不存在":                              "Job output object does not exist.",
	"任务输出路径校验失败":                             "Job output path validation failed.",
	"输出文件尚未落盘，请稍后重试":                         "Output file is not ready yet. Please try again shortly.",
	"转写任务缺少有效字幕输出":                           "Transcription job did not produce a valid subtitle output.",
	"算力余额不足，请先充值后再试":                         "Insufficient credit balance. Please top up and try again.",
	"海外云同步 COS 存储桶未配置":                       "Global cloud sync storage bucket is not configured.",
	"海外媒体处理美元单价未配置":                          "Global media processing USD pricing is not configured.",
	"海外腾讯 MPS 凭证文件配置不完整":                     "Global media processing credentials are incomplete.",
	"海外腾讯 MPS SecretId 文件读取失败":               "Failed to read global media processing credentials.",
	"海外腾讯 MPS SecretKey 文件读取失败":              "Failed to read global media processing credentials.",
	"海外腾讯 MPS 凭证格式无效":                        "Global media processing credentials are invalid.",
	"腾讯 MPS 媒体处理渠道未配置":                       "Cloud media processing channel is not configured.",
	"腾讯 MPS 渠道凭证格式无效":                        "Cloud media processing credentials are invalid.",
	"原任务关联的腾讯 MPS 渠道已不可用":                    "The media processing channel associated with this job is no longer available.",
	"创建媒体处理任务失败":                             "Failed to create media processing job.",
	"查询媒体任务失败":                               "Failed to retrieve media processing job.",
	"查询媒体处理额度失败":                             "Failed to retrieve media processing quota.",
	"提交云端合成任务失败，已自动退回预扣额度":                   "Failed to submit compose job. Reserved credits have been refunded.",
	"提交云端处理任务失败，已自动退回预扣额度":                   "Failed to submit media job. Reserved credits have been refunded.",
	"提交媒体编辑任务失败，已自动退回预扣额度":                   "Failed to submit media edit job. Reserved credits have been refunded.",
	"提交语音转写任务失败，已自动退回预扣额度":                   "Failed to submit transcription job. Reserved credits have been refunded.",
	"云端媒体处理超时，已自动退回预扣额度":                     "Cloud media processing timed out. Reserved credits have been refunded.",
	"任务提交超时中断，已自动退回预扣额度":                     "Media job submission timed out. Reserved credits have been refunded.",
	"任务失败结算异常":                               "Failed to finalize billing for the failed media job.",
	"任务超时结算失败":                               "Failed to finalize billing for the timed-out media job.",
	"结算媒体处理任务失败":                             "Failed to settle billing for the media job.",
	"任务异常恢复失败":                               "Failed to recover the media job state.",
	"更新任务状态失败":                               "Failed to update job status.",
	"查询任务失败":                                 "Failed to retrieve job.",
	"校验输出文件失败，请稍后重试":                         "Failed to validate output file. Please try again.",
	"签名媒体输出读取地址失败":                           "Failed to sign media output download URL.",

	// Cloud sync storage, quota, canvas, team errors
	"云同步服务尚未启用":                              "Cloud sync service is not enabled.",
	"云同步服务已暂停维护，请稍后再试":                       "Cloud sync is temporarily paused for maintenance. Please try again later.",
	"云同步功能当前仅对内测用户开放":                        "Cloud sync is currently limited to beta users.",
	"云同步 COS 存储桶未配置":                         "Cloud sync storage bucket is not configured.",
	"云同步存储空间不足":                              "Cloud storage quota exceeded.",
	"云端画布不存在":                                "Cloud canvas not found.",
	"云端画布已有更新版本，请先同步最新内容":                    "A newer version of this canvas exists in the cloud. Please sync the latest version first.",
	"指定的历史版本不存在或已超出保留周期":                     "The requested revision does not exist or is beyond the retention period.",
	"无权访问该素材对象":                              "You do not have permission to access this asset.",
	"无权访问其他空间的素材对象":                          "You do not have permission to access assets from another space.",
	"云端尚未检测到已上传的素材对象":                        "Uploaded asset object was not found in cloud storage.",
	"云端素材字节数与声明不一致":                          "Uploaded asset size does not match the declared size.",
	"素材记录不存在":                                "Asset record not found.",
	"素材大小超过允许上限":                             "Asset size exceeds the allowed limit.",
	"素材声明大小已变化，请重新确认":                        "Declared asset size has changed. Please confirm again.",
	"素材大小与已存记录不一致":                           "Asset size does not match the stored record.",
	"素材状态已变更，请重试":                            "Asset status has changed. Please try again.",
	"素材来源校验失败，请确认文件格式与大小":                    "Asset source validation failed. Please check the file format and size.",
	"该素材正在后台清理中，请稍后重试":                       "This asset is being cleaned up in the background. Please try again later.",
	"待上传素材在有效期内不允许变更大小":                      "Asset size cannot be changed while the upload session is active.",
	"同一请求中重复 sha256 的 size_bytes 不一致":        "Duplicate sha256 entries in the same request have conflicting size_bytes values.",
	"部分引用素材尚未完成上传，请先上传并确认":                   "Some referenced assets have not finished uploading. Please upload and confirm them first.",
	"部分素材记录不存在，请先申请上传凭证":                     "Some asset records do not exist. Please request upload URLs first.",
	"部分素材记录已失效，请重新申请上传凭证":                    "Some asset records have expired. Please request new upload URLs.",
	"服务端直导入服务暂未启用":                           "Server-side asset import is not enabled.",
	"服务端素材校验结果无效":                            "Server-side asset validation returned an invalid result.",
	"该来源地址暂不支持服务端内网直导入":                      "This source URL is not supported for server-side import.",
	"目标团队空间不存在":                              "Target team space not found.",
	"该团队空间已停用":                               "This team space has been disabled.",
	"你不是该团队的有效成员":                            "You are not an active member of this team.",
	"仅团队所有者或管理员可清理团队回收站":                     "Only team owners or admins can purge the team trash.",
	"你在当前团队的个人存储上限已满，请联系团队管理员调额":             "Your member storage limit in this team has been reached. Please contact a team admin.",
	"你尚未获分配该团队的云同步席位，请联系团队管理员在「团队」页分配席位":    "You have not been assigned a cloud sync seat in this team. Please ask a team admin to assign one.",
	"已达到你在当前团队的消费限额":                         "You have reached your spending limit in this team.",
	"团队云空间套餐已到期，当前仅支持拉取备份，请续费后再上传新内容":        "The team cloud plan has expired. Downloads remain available for backup; please renew to upload new content.",
	"团队云空间套餐已进入宽限期，当前仅支持拉取备份，请续费后再上传新内容":     "The team cloud plan is in its grace period. Downloads remain available for backup; please renew to upload new content.",
	"当前套餐暂不支持写入云端，请续费后再试":                    "Your current plan does not allow cloud writes. Please renew and try again.",
	"本月云端下载流量已达上限，可升级会员或等待下月 1 日自动重置":        "Monthly cloud download quota exceeded. Upgrade your plan or wait until the 1st of next month.",
	"团队本月云端下载流量已达上限，请等待下月 1 日自动重置或联系管理员扩容":   "Team monthly cloud download quota exceeded. Wait until the 1st of next month or ask an admin to upgrade.",
	"该团队暂未开通团队云空间":                           "This team does not have an active Studio cloud plan.",
	"该团队暂未开通团队云空间（Studio），不影响团队共享算力池使用":      "This team does not have an active Studio cloud plan. Shared team compute credits remain available.",
	"画布数据体积超过 16 MiB 上限":                     "Canvas payload exceeds the 16 MiB limit.",
	"画布标题长度超过限制":                             "Canvas title exceeds the maximum length.",
	"画笔数据体积超过上限":                             "Drawings payload exceeds the size limit.",
	"素材清单体积超过上限":                             "Resource manifest exceeds the size limit.",
	"素材清单序列化失败":                              "Failed to serialize resource manifest.",
	"drawings 序列化失败":                         "Failed to serialize drawings.",
	"drawings 数组包含非法 JSON 项":                 "drawings array contains an invalid JSON entry.",
	"drawings_json 必须为合法 JSON":               "drawings_json must be valid JSON.",
	"payload_json 不能为空":                      "payload_json cannot be empty.",
	"payload_json 必须为合法 JSON":                "payload_json must be valid JSON.",
	"resource_manifest_json 必须为合法 JSON 数组":   "resource_manifest_json must be a valid JSON array.",
	"resources 数组项包含无效的 sha256":              "resources array contains an invalid sha256.",
	"resources 数组项必须为合法 JSON 对象":             "Each entry in resources must be a valid JSON object.",
	"resources 数组项缺少合法的 sha256 字段":           "Each entry in resources must include a valid sha256 field.",
	"项目文件夹标识长度超过限制":                          "Project folder identifier exceeds the maximum length.",
	"云同步画布元数据总容量超出上限":                        "Total cloud canvas metadata size exceeds the limit.",
	"偏好设置内容不能为空":                             "Preferences payload cannot be empty.",
	"偏好设置必须为合法 JSON 对象":                      "Preferences payload must be a valid JSON object.",
	"偏好设置体积超过 512 KB 上限":                     "Preferences payload exceeds the 512 KB limit.",
	"云端尚无偏好设置记录，请刷新后重试":                      "No cloud preferences found. Please refresh and try again.",
	"云端偏好设置存在并发更新，请重试":                       "Cloud preferences were updated concurrently. Please retry.",
	"云端偏好设置已在其他设备更新，请先拉取最新偏好或确认覆盖":           "Cloud preferences were updated on another device. Pull the latest version or confirm overwrite.",
	"助手会话内容不能为空":                             "Assistant session payload cannot be empty.",
	"助手会话 payload 必须为合法 JSON 对象":             "Assistant session payload must be a valid JSON object.",
	"单个助手会话快照超过 1 MB 上限":                     "Assistant session snapshot exceeds the 1 MB limit.",
	"请先将画布上传到云端后再同步助手会话":                     "Please sync the canvas to the cloud before syncing assistant sessions.",
	"云端尚无该助手会话记录，请刷新后重试":                     "Cloud assistant session not found. Please refresh and try again.",
	"云端助手会话存在并发更新，请重试":                       "Cloud assistant session was updated concurrently. Please retry.",
	"云端助手会话已在其他设备更新":                         "Cloud assistant session was updated on another device.",

	// Sandbox errors
	"云端技能脚本沙箱尚未启用":                           "Cloud skill sandbox is not enabled.",
	"云端沙箱凭证未配置":                              "Cloud sandbox credentials are not configured.",
	"云端沙箱暂不支持当前区域的产物持久化":                     "Cloud sandbox does not support artifact persistence in this region.",
	"当前账号同时运行的脚本任务已达上限，请等待完成后重试":             "Maximum concurrent sandbox jobs reached for this account. Please wait and retry.",
	"云端技能沙箱当前繁忙，请稍后重试":                       "Cloud skill sandbox is busy. Please try again later.",
	"启动云端隔离沙箱失败，请稍后重试":                       "Failed to start cloud sandbox. Please try again later.",
	"上传技能文件到隔离沙箱失败":                          "Failed to upload skill files to the cloud sandbox.",
	"上传脚本输入到隔离沙箱失败":                          "Failed to upload script input to the cloud sandbox.",
	"写入沙箱运行配置失败":                             "Failed to write cloud sandbox runtime configuration.",
	"写入沙箱引导脚本失败":                             "Failed to write cloud sandbox bootstrap script.",
	"隔离沙箱执行异常，请重试":                           "Cloud sandbox execution failed. Please retry.",
	"仅支持 python3、node 或 bash 脚本解释器":          "Only python3, node, and bash interpreters are supported.",
	"script_path 必须位于 scripts/ 或 script/ 目录下且不含越界路径": "script_path must be under scripts/ or script/ without path traversal.",
	"script_path 不在提交的技能文件清单中":                "script_path is not included in the submitted skill files.",
	"技能包包含无效文件路径":                            "Skill bundle contains an invalid file path.",
	"技能包包含重复文件路径":                            "Skill bundle contains duplicate file paths.",
	"技能包总大小超过 4 MiB 上限":                      "Skill bundle exceeds the 4 MiB size limit.",
	"技能包文件内容 Base64 解码失败":                    "Failed to Base64-decode a skill bundle file.",
	"技能包文件数量超出限制（1-200）":                     "Skill bundle must contain between 1 and 200 files.",
	"脚本参数数量不能超过 64 个":                        "Script supports at most 64 arguments.",
	"脚本参数长度超出限制或包含非法字符":                      "Script argument exceeds length limit or contains invalid characters.",
	"脚本参数总长度超过 64 KiB":                       "Total script arguments exceed 64 KiB.",
	"脚本标准输入超过 64 KiB 或包含非法字符":                "Script stdin exceeds 64 KiB or contains invalid characters.",
}

// LocalizeCloudSyncErrorMessage translates Chinese cloud-sync, media, and
// sandbox error messages to English for global-market API responses, with a
// deterministic Han-free fallback keyed by error code.
func LocalizeCloudSyncErrorMessage(code, msg string) string {
	trimmed := strings.TrimSpace(msg)
	if trimmed == "" {
		return defaultEnglishErrorForCode(code)
	}
	if en, ok := cloudSyncErrorExactEn[trimmed]; ok {
		return en
	}
	if strings.HasSuffix(trimmed, " 参数无效") {
		param := strings.TrimSpace(strings.TrimSuffix(trimmed, " 参数无效"))
		if param != "" && !ContainsHan(param) {
			return "Invalid " + param + " parameter."
		}
		return "Invalid request parameter."
	}
	if !ContainsHan(trimmed) {
		return trimmed
	}
	return defaultEnglishErrorForCode(code)
}

func defaultEnglishErrorForCode(code string) string {
	switch strings.TrimSpace(code) {
	case "unauthorized":
		return "Unauthorized. Please sign in and try again."
	case "invalid_request", "media_invalid_request":
		return "Invalid request parameters."
	case "sync_payload_too_large", "media_payload_too_large":
		return "Request body exceeds the size limit."
	case "sync_quota_exceeded":
		return "Cloud storage quota exceeded."
	case "sync_member_storage_quota_exceeded":
		return "Your member storage limit in this team has been reached."
	case "sync_download_quota_exceeded":
		return "Monthly cloud download quota exceeded."
	case "media_quota_exceeded":
		return "Monthly cloud media processing quota exceeded."
	case "sync_team_access_denied", "sync_access_denied":
		return "Access denied."
	case "sync_team_not_found":
		return "Target team space not found."
	case "sync_team_inactive":
		return "This team space has been disabled."
	case "sync_team_member_frozen":
		return "Your team access is paused. Please contact a team admin."
	case "sync_team_seat_required":
		return "A cloud sync seat is required for this team space."
	case "sync_canvas_not_found", "sync_not_found", "media_job_not_found":
		return "Requested resource was not found."
	case "sync_conflict", "idempotency_conflict":
		return "Request conflicts with the current resource state."
	case "sync_disabled", "media_service_disabled":
		return "This cloud service is currently unavailable."
	case "sync_beta_restricted":
		return "This feature is not enabled for your account yet."
	case "web_membership_required":
		return "Your current plan does not include Web edition access. Please upgrade your plan."
	case "sync_internal_error", "media_internal_error":
		return "Cloud request failed. Please try again later."
	case "sandbox_busy":
		return "Cloud skill sandbox is busy. Please try again later."
	default:
		return "Request failed. Please check your parameters and try again."
	}
}
