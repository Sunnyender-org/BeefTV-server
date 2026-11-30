package service

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

const imageRouteInputKey = "image_route_input"

// CaptureImageRouteInput reads parameter metadata once, without retaining image
// bytes or URLs. Existing validation still owns the complete image request.
func CaptureImageRouteInput(c *gin.Context) error {
	if _, ok := c.Get(imageRouteInputKey); ok {
		return nil
	}
	path := c.Request.URL.Path
	if !strings.Contains(path, "/images/generations") && !strings.Contains(path, "/images/edits") {
		return nil
	}
	input := dto.ImageRouteInput{Operation: "generate", Outputs: 1}
	if strings.HasSuffix(path, "/edits") {
		input.Operation = "edit"
	}
	if strings.Contains(c.GetHeader("Content-Type"), "multipart/form-data") {
		form, err := c.MultipartForm()
		if err != nil {
			return err
		}
		input.Quality, input.Size = dto.DefaultImageQuality(c.PostForm("model"), c.PostForm("quality")), c.PostForm("size")
		input.Prompt = c.PostForm("prompt")
		input.Transparent = c.PostForm("background") == "transparent"
		if n := c.PostForm("n"); n != "" {
			input.Outputs, err = strconv.Atoi(n)
			if err != nil {
				return fmt.Errorf("invalid image count")
			}
		}
		for _, name := range []string{"image", "image[]", "images", "images[]", "reference_images", "reference_images[]", "ref_assets", "ref_assets[]"} {
			for _, value := range form.Value[name] {
				if strings.TrimSpace(value) != "" {
					input.References++
				}
			}
		}
		for name, files := range form.File {
			if name == "image" || name == "images" || strings.HasPrefix(name, "image[") || strings.HasPrefix(name, "images[") {
				input.References += len(files)
			}
			if name == "mask" {
				input.Mask = len(files) > 0
			}
		}
		input.Mask = input.Mask || strings.TrimSpace(c.PostForm("mask")) != "" || strings.TrimSpace(c.PostForm("mask_image_url")) != ""
	} else {
		var request dto.ImageRequest
		if err := common.UnmarshalBodyReusable(c, &request); err != nil {
			return err
		}
		var err error
		request.Quality = dto.DefaultImageQuality(request.Model, request.Quality)
		input, err = ImageRouteInputFromRequest(request, input.Operation)
		if err != nil {
			return err
		}
	}
	if input.Outputs < 1 {
		return fmt.Errorf("invalid image count")
	}
	c.Set(imageRouteInputKey, input)
	return nil
}

func ImageRouteInputFromRequest(request dto.ImageRequest, operation string) (dto.ImageRouteInput, error) {
	input := dto.ImageRouteInput{Quality: request.Quality, Size: request.Size, Operation: operation, Prompt: request.Prompt, Outputs: 1}
	if request.N != nil {
		input.Outputs = int(*request.N)
	}
	for _, raw := range [][]byte{request.Image, request.Images, request.ReferenceImages, request.RefAssets} {
		refs, err := dto.ImageReferenceURLs(raw)
		if err != nil {
			return input, err
		}
		input.References += len(refs)
	}
	input.Mask = len(request.Mask) > 0 && string(request.Mask) != "null" || len(request.MaskImageURL) > 0 && string(request.MaskImageURL) != "null"
	var background string
	_ = common.Unmarshal(request.Background, &background)
	input.Transparent = background == "transparent"
	return input, nil
}

func ResolveImageModelRoute(c *gin.Context, publicModel string, settings dto.ChannelSettings) (string, bool, error) {
	if _, managed := settings.ImageRoutes[publicModel]; !managed {
		return "", false, nil
	}
	if err := CaptureImageRouteInput(c); err != nil {
		return "", true, err
	}
	value, ok := c.Get(imageRouteInputKey)
	input, typed := value.(dto.ImageRouteInput)
	if !ok || !typed {
		return "", true, fmt.Errorf("image route parameters are unavailable")
	}
	return settings.ResolveImageRoute(publicModel, input)
}

func ImageChannelAllowsRequest(c *gin.Context, publicModel string, channel *model.Channel) bool {
	if channel == nil {
		return false
	}
	if c == nil || c.Request == nil || (!strings.Contains(c.Request.URL.Path, "/images/generations") && !strings.Contains(c.Request.URL.Path, "/images/edits")) {
		return true
	}
	var settings dto.ChannelSettings
	if channel.Setting != nil && *channel.Setting != "" {
		if common.UnmarshalJsonStr(*channel.Setting, &settings) != nil {
			return false
		}
	}
	_, _, err := ResolveImageModelRoute(c, publicModel, settings)
	return err == nil
}

// Frozen online inputs bypass new-request defaults, including historical auto.
func SetImageRouteInput(c *gin.Context, input dto.ImageRouteInput) { c.Set(imageRouteInputKey, input) }
