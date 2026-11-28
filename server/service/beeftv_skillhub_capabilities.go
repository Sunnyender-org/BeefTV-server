package service

type SkillHubCapability struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

func SkillHubCapabilities() []SkillHubCapability {
	return []SkillHubCapability{
		{ID: "beeftv.canvas", Label: "BeefTV 画布", Description: "需要读取或整理 BeefTV 画布中的内容"},
		{ID: "model.image", Label: "图片理解", Description: "需要配置支持图片理解的模型"},
		{ID: "model.video", Label: "视频理解", Description: "需要配置支持视频理解的模型"},
		{ID: "model.audio", Label: "音频理解", Description: "需要配置支持音频理解的模型"},
	}
}

func validHubCapability(id string) bool {
	for _, c := range SkillHubCapabilities() {
		if id == c.ID {
			return true
		}
	}
	return false
}
