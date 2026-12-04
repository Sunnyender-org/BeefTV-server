package ali

import (
	"github.com/QuantumNous/new-api/dto"
	"github.com/samber/lo"
)

// https://help.aliyun.com/document_detail/613695.html?spm=a2c4g.2399480.0.0.1adb778fAdzP9w#341800c0f8w0r

const EnableSearchModelSuffix = "-internet"

func requestOpenAI2Ali(request dto.GeneralOpenAIRequest) *dto.GeneralOpenAIRequest {
	// DashScope Chat Completions built-in web search incurs separate per-search
	// upstream charges that text_quota.go does not bill; strip it so callers use
	// billed Responses web_search tools or managed /v1/tools/search instead.
	request.EnableSearch = nil
	if request.TopP != nil {
		topP := *request.TopP
		if topP >= 1 {
			request.TopP = lo.ToPtr(0.999)
		} else if topP <= 0 {
			request.TopP = lo.ToPtr(0.001)
		}
	}
	return &request
}
