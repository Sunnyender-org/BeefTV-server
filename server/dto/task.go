package dto

import (
	"encoding/json"
)

type TaskError struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	Data       any    `json:"data"`
	StatusCode int    `json:"-"`
	LocalError bool   `json:"-"`
	UserFacing bool   `json:"-"`
	Error      error  `json:"-"`
}

type TaskData interface {
	SunoDataResponse | []SunoDataResponse | string | any
}

const TaskSuccessCode = "success"

type TaskResponse[T TaskData] struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Data    T      `json:"data"`
}

func (t *TaskResponse[T]) IsSuccess() bool {
	return t.Code == TaskSuccessCode
}

type TaskDto struct {
	VideoSecondBilling map[string]any `json:"video_second_billing,omitempty"`
	Market             string         `json:"market,omitempty"`
	ID                 int64          `json:"id"`
	CreatedAt          int64          `json:"created_at"`
	UpdatedAt          int64          `json:"updated_at"`
	TaskID             string         `json:"task_id"`
	OfficialTaskID     string         `json:"official_task_id,omitempty"`
	ModelName          string         `json:"model_name,omitempty"`
	Platform           string         `json:"platform"`
	UserId             int            `json:"user_id"`
	Group              string         `json:"group"`
	ChannelId          int            `json:"channel_id"`
	Quota              int            `json:"quota"`
	ReservedQuota      int            `json:"reserved_quota"`
	ChargedQuota       int            `json:"charged_quota"`
	AdjustmentQuota    int            `json:"adjustment_quota"`
	UsageState         string         `json:"usage_state"`
	// ReconcileDeadline is when an unresolved submission stops waiting and the
	// reservation is returned; zero when nothing is pending or expiry is off.
	ReconcileDeadline int64           `json:"reconcile_deadline,omitempty"`
	Operation         string          `json:"operation,omitempty"`
	ResultMediaType   string          `json:"result_media_type,omitempty"`
	ResultStatus      string          `json:"result_status,omitempty"`
	Action            string          `json:"action"`
	Status            string          `json:"status"`
	FailReason        string          `json:"fail_reason"`
	FailureErrorCode  string          `json:"failure_error_code,omitempty"`
	ResultURL         string          `json:"result_url,omitempty"` // 任务结果 URL（视频地址等）
	SubmitTime        int64           `json:"submit_time"`
	StartTime         int64           `json:"start_time"`
	FinishTime        int64           `json:"finish_time"`
	Progress          string          `json:"progress"`
	Properties        any             `json:"properties"`
	Username          string          `json:"username,omitempty"`
	TokenName         string          `json:"token_name,omitempty"`
	Data              json.RawMessage `json:"data"`
}

type FetchReq struct {
	IDs []string `json:"ids"`
}
