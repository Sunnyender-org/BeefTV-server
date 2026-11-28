package ratio_setting

type FalH3Style struct {
	Slug, Label string
	PromptMax   int
}

var falH3Styles = map[string]FalH3Style{
	"minimax-h3-max-style-hand-drawn":     {"hand-drawn", "H3 手绘", 49868},
	"minimax-h3-max-style-16bit-pixel":    {"16bit-pixel", "H3 16 位像素", 49815},
	"minimax-h3-max-style-low-poly":       {"low-poly", "H3 低多边形", 49914},
	"minimax-h3-max-style-retro-toon-70s": {"retro-toon-70s", "H3 70 年代动画", 49864},
	"minimax-h3-max-style-vhs":            {"vhs", "H3 VHS", 49910},
}

func FalH3StyleForModel(model string) (FalH3Style, bool) { v, ok := falH3Styles[model]; return v, ok }
func FalH3StyleModels() []string {
	return []string{"minimax-h3-max-style-hand-drawn", "minimax-h3-max-style-16bit-pixel", "minimax-h3-max-style-low-poly", "minimax-h3-max-style-retro-toon-70s", "minimax-h3-max-style-vhs"}
}
