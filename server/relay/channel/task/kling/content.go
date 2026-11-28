package kling

import (
	"fmt"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

func normalizeKlingContent(c *gin.Context, req *rc.TaskSubmitReq) error {
	if len(req.Content) == 0 || string(req.Content) == "null" {
		return nil
	}
	var raw map[string]any
	if err := rc.UnmarshalVideoRequest(c, &raw); err != nil {
		return err
	}
	items, _, err := rc.ParseVideoContent(raw)
	if err != nil {
		return err
	}
	operation, err := rc.VideoOperation(raw)
	if err != nil {
		return err
	}
	if operation != "" && operation != "text_to_video" && operation != "image_to_video" {
		return fmt.Errorf("this Kling route does not support the selected operation")
	}
	if req.Image != "" || len(req.Images) > 0 || req.InputReference != "" || req.Metadata["image_tail"] != nil {
		return fmt.Errorf("supply Kling frames only once")
	}
	if len(items) > 2 {
		return fmt.Errorf("Kling accepts first and last frame only")
	}
	if operation == "text_to_video" && len(items) > 0 || operation == "image_to_video" && len(items) == 0 {
		return fmt.Errorf("Kling operation and frames disagree")
	}
	if req.Metadata == nil {
		req.Metadata = map[string]any{}
	}
	for _, item := range items {
		if item.Kind != "image_url" {
			return fmt.Errorf("this Kling route accepts image frames only")
		}
		switch item.Role {
		case "", "reference_image", "first_frame":
			if req.Image != "" {
				return fmt.Errorf("duplicate Kling first frame")
			}
			req.Image = item.URL
		case "last_frame":
			req.Metadata["image_tail"] = item.URL
		default:
			return fmt.Errorf("unsupported Kling frame role")
		}
	}
	if req.Metadata["image_tail"] != nil && req.Image == "" {
		return fmt.Errorf("Kling last frame requires first frame")
	}
	return nil
}
