package service

import (
	"bytes"
	"fmt"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"

	"github.com/gin-gonic/gin"
)

func CloseResponseBodyGracefully(httpResponse *http.Response) {
	if httpResponse == nil || httpResponse.Body == nil {
		return
	}
	err := httpResponse.Body.Close()
	if err != nil {
		common.SysError("failed to close response body: " + err.Error())
	}
}

func IOCopyBytesGracefully(c *gin.Context, src *http.Response, data []byte) {
	if err := IOCopyBytes(c, src, data); err != nil {
		logger.LogError(c, fmt.Sprintf("failed to copy response body: %s", err.Error()))
	}
}

// IOCopyBytes writes a complete buffered response and reports downstream
// delivery failures to callers that own settlement or recovery semantics.
func IOCopyBytes(c *gin.Context, src *http.Response, data []byte) error {
	if c.Writer == nil {
		return nil
	}

	body := io.NopCloser(bytes.NewBuffer(data))

	// We shouldn't set the header before we parse the response body, because the parse part may fail.
	// And then we will have to send an error response, but in this case, the header has already been set.
	// So the httpClient will be confused by the response.
	// For example, Postman will report error, and we cannot check the response at all.
	if src != nil {
		for k, v := range src.Header {
			if len(v) == 0 {
				continue
			}
			key := http.CanonicalHeaderKey(k)
			switch key {
			case "Content-Length", common.RequestIdKey, DirectImageDeliveryHeader, DirectVideoDeliveryHeader:
				continue
			case "X-New-Api-Version", "X-New-Api-Commit", "X-New-Api-Build-Source":
				// Middleware's local build identity must survive upstream headers,
				// including when a locally owned value is empty.
				if _, exists := c.Writer.Header()[key]; exists {
					continue
				}
			}
			c.Writer.Header().Set(k, v[0])
		}
	}

	// set Content-Length header manually BEFORE calling WriteHeader
	c.Writer.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))

	// Write header with status code (this sends the headers)
	if src != nil {
		c.Writer.WriteHeader(src.StatusCode)
	} else {
		c.Writer.WriteHeader(http.StatusOK)
	}

	_, err := io.Copy(c.Writer, body)
	c.Writer.Flush()
	return err
}
