package model

import (
	"os"
	"strings"
	"time"
)

func firstNonEmptyShowcaseEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func showcaseMediaRootURL() string {
	if explicit := strings.TrimRight(strings.TrimSpace(os.Getenv("BEEFTV_SHOWCASE_MEDIA_BASE_URL")), "/"); explicit != "" {
		return explicit
	}
	if bucket := strings.TrimSpace(os.Getenv("COS_OBJECT_BUCKET")); bucket != "" {
		region := firstNonEmptyShowcaseEnv("COS_OBJECT_REGION", "COS_REGION", "TENCENT_COS_REGION")
		if region == "" {
			region = "ap-guangzhou"
		}
		return "https://" + bucket + ".cos." + region + ".myqcloud.com/static/showcase"
	}
	if bucket := strings.TrimSpace(os.Getenv("COS_VIDEO_BUCKET")); bucket != "" {
		region := firstNonEmptyShowcaseEnv("COS_VIDEO_REGION", "COS_REGION", "TENCENT_COS_REGION")
		if region == "" {
			region = "ap-guangzhou"
		}
		return "https://" + bucket + ".cos." + region + ".myqcloud.com/static/showcase"
	}
	return "https://cdn.beeftv.cn/static/showcase"
}

func showcaseCOSDirectPrefixes() []string {
	pairs := [][2]string{
		{"COS_OBJECT_BUCKET", "COS_OBJECT_REGION"},
		{"COS_VIDEO_BUCKET", "COS_VIDEO_REGION"},
	}
	seen := make(map[string]struct{}, 2)
	prefixes := make([]string, 0, 2)
	for _, pair := range pairs {
		bucket := strings.ToLower(strings.TrimSpace(os.Getenv(pair[0])))
		if bucket == "" {
			continue
		}
		region := strings.ToLower(firstNonEmptyShowcaseEnv(pair[1], "COS_REGION", "TENCENT_COS_REGION"))
		if region == "" {
			region = "ap-guangzhou"
		}
		prefix := "https://" + bucket + ".cos." + region + ".myqcloud.com/static/showcase"
		if _, ok := seen[prefix]; ok {
			continue
		}
		seen[prefix] = struct{}{}
		prefixes = append(prefixes, prefix)
	}
	return prefixes
}

// rewriteShowcaseMediaURL rewrites legacy COS direct showcase URLs to the
// validated BEEFTV_SHOWCASE_MEDIA_BASE_URL CDN root on public read paths
// without mutating custom third-party URLs or admin DB records.
func rewriteShowcaseMediaURL(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ""
	}
	explicit := strings.TrimRight(strings.TrimSpace(os.Getenv("BEEFTV_SHOWCASE_MEDIA_BASE_URL")), "/")
	if explicit == "" {
		return trimmed
	}
	normalized, err := ValidateBeefTVShowcaseURL(explicit, false)
	if err != nil {
		return trimmed
	}
	explicit = strings.TrimRight(normalized, "/")
	lower := strings.ToLower(trimmed)
	for _, prefix := range showcaseCOSDirectPrefixes() {
		if lower == prefix {
			return explicit
		}
		if strings.HasPrefix(lower, prefix+"/") {
			return explicit + trimmed[len(prefix):]
		}
	}
	return trimmed
}

func boolRef(v bool) *bool { return &v }

func defaultBeefTVShowcaseCases(now time.Time) []BeefTVShowcaseCase {
	mediaRoot := showcaseMediaRootURL()
	showcasePreviewV2Base := mediaRoot + "/v2"
	showcasePreviewLegacyBase := mediaRoot + "/v1"
	showcaseTemplateBase := mediaRoot + "/templates"
	encodeHints := func(items []BeefTVShowcaseReplacementHint) string {
		b, _ := encodeJSONCompact(items)
		return b
	}
	encodeStrings := func(items []string) string {
		b, _ := encodeJSONCompact(items)
		return b
	}
	encodeStarters := func(items []BeefTVShowcaseStarterAsset) string {
		b, _ := encodeJSONCompact(items)
		return b
	}
	return []BeefTVShowcaseCase{
		{
			ID:                 "showcase-director3d-titan-45s",
			Category:           "漫剧短剧",
			Mode:               "multi_step",
			Badge:              "3D 白模锁运镜 · 45s 9 切镜",
			Title:              "3D 导演台 · 45 秒 9 切镜一镜大片",
			Subtitle:           "告别运镜抽卡：3D 白模锁死 9 个硬切机位与巨物走位，一次直出 45 秒 1080p 有声大片（点原片参考可看 3D 白模）",
			DurationLabel:      "45s",
			Aspect:             "16:9",
			CoverVariant:       "drama-wuxia",
			PosterURL:          showcasePreviewV2Base + "/director3d-titan-45s.webp",
			PreviewVideoURL:    showcasePreviewV2Base + "/director3d-titan-45s.mp4",
			ReferenceVideoURL:  showcasePreviewV2Base + "/director3d-titan-45s-previs.mp4",
			TemplateBundleURL:  showcaseTemplateBase + "/director3d-titan-45s.zip",
			DefaultImageModel:  "gpt-image-2.6",
			DefaultVideoModel:  "happywan",
			FeaturedModelsJSON: encodeStrings([]string{"wand-vega-previs-1.0-flash", "gpt-image-2.6", "happywan"}),
			SeedReferenceVideo: boolRef(false),
			HasAudio:           boolRef(true),
			WorkflowSummary:    "3D 白模锁运镜 · 默认先跑 8 秒 2 镜低成本试样（本地免费 3D 白模或 WAND Previs + 720p HappyWan），满意后再一键扩至 45 秒 1080p 终片",
			SkillID:            "beeftv-director-stage",
			SlotPlaceholder:    "【替换为你的多镜大片题材、角色与镜头冲突】",
			SlotMediaKind:      "image",
			SlotLabel:          "主角或场景设定图（可选，不传可由助手先出首帧）",
			PromptTemplate:     "请使用 BeefTV 3D 导演片场工作流，为我制作一条多镜连贯电影动作短片：【替换为你的多镜大片题材、角色与镜头冲突】。为避免首次试错成本过高，请默认先按「8 秒 2 镜低成本试样」起步：1）普通走位/对峙优先搭免费本地 3D 白模片场，涉及巨型机甲、怪兽或高空腾跃时用 WAND Previs 1.0 Flash 生成 8 秒 2 镜动态白模；2）用 gpt-image-2.6 基于白模第 1 帧精修一张原创高清首帧锁定画风与光影；3）把精修首帧和白模视频一起连入 HappyWan（先用 720p 试样并开启原生音频），等我确认分镜与质感满意后，再由你帮我扩充至 45 秒 9 切镜 1080p 终片。",
			ReplacementHintsJSON: encodeHints([]BeefTVShowcaseReplacementHint{
				{ID: "titan-kaiju", Label: "深海机甲大战熔岩巨兽", Value: "暴雨暗夜港口，重工业哑光白橙涂装巨型机甲迎战黑曜石熔岩海兽，从低角仰拍对峙切至重拳交锋、熔岩吐息与 35 米火箭跃斩"},
				{ID: "cyber-moto", Label: "雨夜旧巷复古机车对峙", Value: "雨夜港风霓虹旧巷，红衣女信使与复古咖啡赛车机车及远景追击者对峙，35mm 低角推镜接平视右环绕"},
				{ID: "rooftop-blade", Label: "暴雨天台双人凌空剑决", Value: "暴雨香港高楼天台探照灯光柱下，红衣女武者与深蓝风衣对手隔空对峙，硬切高空俯拍凌空跃斩火星四溅"},
			}),
			SortOrder: 10,
			Enabled:   true,
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:                 "showcase-h3-t2va-cinema",
			Category:           "模型直出",
			Mode:               "prompt_direct",
			Title:              "自部署 H3 · 一句话直出有声电影短片",
			Subtitle:           "零素材开拍：发挥自部署 MiniMax H3 原生音画同步优势，一句提示词直出带对白、环境音与配乐的电影短片",
			DurationLabel:      "8s",
			Aspect:             "16:9",
			CoverVariant:       "viral-style",
			PosterURL:          showcasePreviewV2Base + "/h3-t2va-ramen.webp",
			PreviewVideoURL:    showcasePreviewV2Base + "/h3-t2va-ramen.mp4",
			ReferenceVideoURL:  "",
			DefaultImageModel:  "gpt-image-2.6",
			DefaultVideoModel:  "minimax-h3-beeftv",
			FeaturedModelsJSON: encodeStrings([]string{"minimax-h3-beeftv", "flashvsr-plus-beeftv"}),
			SeedReferenceVideo: boolRef(false),
			HasAudio:           boolRef(true),
			WorkflowSummary:    "零素材直接出片 · 自动使用自部署 MiniMax H3 撰写五段式英文电影音画提示词并生成 480p 试样，满意再一键 2× 升清 1080p",
			SkillID:            "beeftv-h3-prompt",
			SlotPlaceholder:    "【替换为你要直出的电影场景、人物动作、对白与声音氛围】",
			SlotMediaKind:      "none",
			PromptTemplate:     "请使用自部署 MiniMax H3（model: minimax-h3-beeftv）走零素材文生有声视频（T2VA）流程，围绕【替换为你要直出的电影场景、人物动作、对白与声音氛围】直接创作一条 10 秒 16:9 有声短片：先查明可用模型规格，再严格按 H3 五段式结构把景别运镜、人物表演、精准对白、真实环境音效与氛围配乐写进单个配置齐全的 480p 视频节点并发起确认；不要额外索要参考图，也不要写入占位文案。",
			ReplacementHintsJSON: encodeHints([]BeefTVShowcaseReplacementHint{
				{ID: "ramen-rain", Label: "雨夜深夜拉面馆独白", Value: "深夜东京小巷暖黄灯笼下的拉面馆：中年店主擦拭热气腾腾的瓷碗，低声对镜头说一句英文对白“It’s still warm, stay a minute.”，门外雨水淅沥落瓦与门铃轻响交织，35mm 胶片推镜特写"},
				{ID: "space-window", Label: "空间站舷窗回望地球", Value: "近地轨道空间站观察舱内：宇航员轻飘悬浮在蓝色地球微光前摘下头盔微笑，舱内低频仪器蜂鸣与呼吸声清晰可辨，缓慢环绕镜头拉出孤独与震撼感"},
				{ID: "tea-house", Label: "雨落古镇茶馆听琴", Value: "江南古镇临河木窗茶馆：蒸汽从青瓷茶杯袅袅升起，远景细雨击打青石板与若有若无的古筝拨弦声，镜头从雨滴微距滑向凭栏望雨的旅人侧颜"},
			}),
			SortOrder: 20,
			Enabled:   true,
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:                 "showcase-kling45-one-take",
			Category:           "模型直出",
			Mode:               "prompt_direct",
			Title:              "Kling 4.5 · 高动态电影一镜到底",
			Subtitle:           "零素材开拍：发挥 Kling 4.5 强物理运动连贯性与常驻原生音效，一句提示词拉通高燃动作跟拍长镜",
			DurationLabel:      "6s",
			Aspect:             "16:9",
			CoverVariant:       "drama-wuxia",
			PosterURL:          showcasePreviewV2Base + "/kling45-one-take.webp",
			PreviewVideoURL:    showcasePreviewV2Base + "/kling45-one-take.mp4",
			ReferenceVideoURL:  "",
			DefaultImageModel:  "gpt-image-2.6",
			DefaultVideoModel:  "kling-4.5-preview",
			FeaturedModelsJSON: encodeStrings([]string{"kling-4.5-preview"}),
			SeedReferenceVideo: boolRef(false),
			HasAudio:           boolRef(true),
			WorkflowSummary:    "零素材直接出片 · 调用 Kling 4.5 Preview 生成 480p 高动态原生有声一镜试样，验收动作物理感后再切 1080p 出终版",
			SkillID:            "beeftv-kling4-prompt",
			SlotPlaceholder:    "【替换为高动态动作与镜头轨迹】",
			SlotMediaKind:      "none",
			PromptTemplate:     "请使用 Kling 4.5 Preview（model: kling-4.5-preview）直接生成一条 10 秒 16:9 高动态一镜到底有声短片：【替换为高动态动作与镜头轨迹】。按物理动作轨迹、速度变化、布料与粒子惯性、现场原生音效清晰撰写提示词，先以 480p 试样锁动态，不要把内部术语或空占位文案留给用户。",
			ReplacementHintsJSON: encodeHints([]BeefTVShowcaseReplacementHint{
				{ID: "bamboo-duel", Label: "竹林雨夜飞檐过招", Value: "雨夜翠绿深竹林，青衫剑客足尖轻点弯竹凌空挥剑斩落雨幕，低机位高速无人机跟拍穿过竹叶，伴随清脆剑鸣与风竹碰撞声"},
				{ID: "neon-chase", Label: "霓虹立交桥极速追车", Value: "湿滑反光的午夜高架桥上银色超跑贴弯漂移甩尾，紧贴轮毂与尾翼的低俯穿梭运镜，发动机轰鸣与轮胎抓地啸叫爆发力十足"},
				{ID: "sunset-skate", Label: "日落天台滑板穿跃", Value: "金色夕阳逆光下少年踩滑板冲过城市楼顶斜坡纵身豚跳越过通风管，广角鱼眼低角度无缝跟拍，轮滑摩擦声与呼啸晚风同步收音"},
			}),
			SortOrder: 30,
			Enabled:   true,
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:                 "showcase-seedance25-drama-hook",
			Category:           "漫剧短剧",
			Mode:               "prompt_direct",
			Title:              "Seedance 2.5 · 前 3 秒强反转短剧开场",
			Subtitle:           "零素材开拍：先出高颜值冲突首帧定妆图，再由 Seedance 2.5 原生有声生成拉出高完播黄金 3 秒",
			DurationLabel:      "6s",
			Aspect:             "9:16",
			CoverVariant:       "drama-hook",
			PosterURL:          showcasePreviewV2Base + "/seedance25-drama-hook.webp",
			PreviewVideoURL:    showcasePreviewV2Base + "/seedance25-drama-hook.mp4",
			ReferenceVideoURL:  "",
			DefaultImageModel:  "gpt-image-2.6",
			DefaultVideoModel:  "seedance-2.5",
			FeaturedModelsJSON: encodeStrings([]string{"gpt-image-2.6", "seedance-2.5"}),
			SeedReferenceVideo: boolRef(false),
			HasAudio:           boolRef(true),
			WorkflowSummary:    "先定妆再成片 · 先用 GPT Image 2.6 出主角冲突首帧锚点图，过目后由 Seedance 2.5（开启原生配音）跑 480p 黄金 3 秒试样",
			SkillID:            "14811816970252",
			SlotPlaceholder:    "【替换为短剧开场强冲突剧情】",
			SlotMediaKind:      "none",
			PromptTemplate:     "请制作一条 9:16 强钩子漫剧/短剧开场，主题为【替换为短剧开场强冲突剧情】。第一步先用 gpt-image-2.6 生成 1 张前 3 秒高冲击力主角近景首帧定妆图（先向用户确认发起），拿到满意首帧后再连线 Seedance 2.5（务必显式开启 generateAudio: true）生成 480p 试样，回复用自然大白话说明接下来准备做的画面。",
			ReplacementHintsJSON: encodeHints([]BeefTVShowcaseReplacementHint{
				{ID: "heiress", Label: "真千金宴会反杀", Value: "水晶吊灯宴会厅内红酒泼下瞬间，真千金抬眼冷笑亮出股权转让书，全场宾客哗然失色"},
				{ID: "sci-time", Label: "倒计时 10 秒重生救妻", Value: "暴雨深夜车祸倒计时最后一秒，主角猛然睁眼回到十年前新婚礼堂门外"},
				{ID: "ancient-court", Label: "宫廷暗卫银针验毒", Value: "烛火摇曳的金殿内银针触酒瞬间乌黑，原本低头奉茶的侍女冷眼亮出鎏金暗卫令"},
			}),
			SortOrder: 40,
			Enabled:   true,
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:                 "showcase-h3-multimodal-ugc",
			Category:           "电商带货",
			Mode:               "reference_media",
			Title:              "自部署 H3 · 参考图 + 音色多模态带货（进阶）",
			Subtitle:           "支持上传商品图、模特图或参考音频，发挥自部署 H3 多模态参考锁定能力，生成高转化真人种草成片",
			DurationLabel:      "8s",
			Aspect:             "9:16",
			CoverVariant:       "ugc-skincare",
			PosterURL:          showcasePreviewV2Base + "/h3-multimodal-ugc.webp",
			PreviewVideoURL:    showcasePreviewV2Base + "/h3-multimodal-ugc.mp4",
			ReferenceVideoURL:  "",
			DefaultImageModel:  "gpt-image-2.6",
			DefaultVideoModel:  "minimax-h3-beeftv",
			FeaturedModelsJSON: encodeStrings([]string{"minimax-h3-beeftv", "gpt-image-2.6"}),
			SeedReferenceVideo: boolRef(false),
			HasAudio:           boolRef(true),
			WorkflowSummary:    "多模态参考实战 · 已附带的商品图或参考音频会直接喂给自部署 H3 锁定外观与声线；若暂未传图，助手先为你生成手持商品首帧定妆图再出片",
			StarterAssetsJSON: encodeStarters([]BeefTVShowcaseStarterAsset{
				{
					Kind:  "image",
					Label: "冷萃咖啡瓶示例图",
					URL:   showcasePreviewV2Base + "/starter-coffee-product.webp",
					Role:  "商品参考图",
				},
			}),
			SkillID:         "product-multilingual-ugc",
			SlotPlaceholder: "【替换为你的商品特点或带货场景】",
			SlotMediaKind:   "image_or_audio",
			SlotLabel:       "商品图 / 达人图或参考音频（支持多选，不传也可先文字生图）",
			PromptTemplate:  "请使用自部署 MiniMax H3 多模态参考（model: minimax-h3-beeftv，支持同时融合图片与参考音频）为【替换为你的商品特点或带货场景】制作 15 秒 9:16 真人种草带货短片。如果用户已经上传商品图/音频，直接把它们接入参考链出 480p 试样；如果暂未传图，先用 gpt-image-2.6 为该商品设计 1 张手持定妆首帧图并征得用户确认，再进入 H3 视频试样，严禁写空占位文案。",
			ReplacementHintsJSON: encodeHints([]BeefTVShowcaseReplacementHint{
				{ID: "ice-coffee", Label: "冷萃便携黑咖啡液", Value: "0 糖便携冷萃黑咖啡液（特写倒入冰杯瞬间翻涌融合，主打早八 3 秒提神、顺滑不酸涩）"},
				{ID: "mini-cam", Label: "拇指磁吸口袋相机", Value: "拇指大小磁吸随身 Vlog 相机（第一视角吸在衣领出街夜景防抖实拍，对比直出通透画质）"},
				{ID: "serum-bottle", Label: "抗氧精华实测种草", Value: "玻璃滴管亮肤精华液（自然窗光下达人手背涂抹水润光泽特写，口播语调亲切真诚）"},
			}),
			SortOrder: 50,
			Enabled:   true,
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:                 "showcase-viral-character-swap",
			Category:           "爆款复刻",
			Mode:               "video_clone",
			Title:              "HappyWan · 原片运镜一键换主角（进阶）",
			Subtitle:           "保留参考原片的高燃运镜、打光与群演互动，仅把主角换成你的人物图；原片自动导入素材库随时可复刻",
			DurationLabel:      "4s",
			Aspect:             "9:16",
			CoverVariant:       "viral-swap",
			PosterURL:          showcasePreviewV2Base + "/happywan-character-swap.webp",
			PreviewVideoURL:    showcasePreviewV2Base + "/happywan-character-swap.mp4",
			ReferenceVideoURL:  showcasePreviewLegacyBase + "/viral-character-swap.mp4",
			DefaultImageModel:  "gpt-image-2.6",
			DefaultVideoModel:  "happywan",
			FeaturedModelsJSON: encodeStrings([]string{"happywan", "gpt-image-2.6"}),
			SeedReferenceVideo: boolRef(true),
			HasAudio:           boolRef(true),
			WorkflowSummary:    "自动导入参考原片 · 已传主角图时直接按原片运镜做换角 480p 试样；未传图时助手先按你选的造型生成主角定妆图，拒绝空节点卡壳",
			SkillID:            "viral-video-clone",
			SlotPlaceholder:    "【替换为你要换上去的新主角形象】",
			SlotMediaKind:      "image",
			SlotLabel:          "你的新主角参考图（不传可先由助手生成定妆图）",
			PromptTemplate:     "请帮用户做短视频原片换主角：画布左侧已导入并准备好本地参考原片节点，请直接用 media.overview / media.check 查看真实规格；如果用户已附带主角参考图，直接用 HappyWan（480p 试样）保留原片运镜、光影和群演将其主角完整替换为【替换为你要换上去的新主角形象】；如果用户还没有传主角图，先用 gpt-image-2.6 为【替换为你要换上去的新主角形象】生成 1 张清晰正面半身定妆锚点图给用户确认（不要提前建填满“等图就位”占位字样的扣费视频空壳，也不要对用户说“路线 C”“4 句替换公式”这类黑话）。",
			ReplacementHintsJSON: encodeHints([]BeefTVShowcaseReplacementHint{
				{ID: "cyber-girl", Label: "换成赛博机车少女", Value: "身穿银黑短款机甲夹克、冷冽短发的赛博朋克机车少女"},
				{ID: "cat-mask", Label: "换成拟人化橘猫主理人", Value: "戴复古墨镜、穿工装夹克的拟人化橘猫潮牌主理人"},
				{ID: "wuxia-lady", Label: "换成国风红衣侠女", Value: "身着飘逸赤红刺绣侠客服、腰佩长剑的冷艳国风女侠"},
			}),
			SortOrder: 60,
			Enabled:   true,
			CreatedAt: now,
			UpdatedAt: now,
		},
		{
			ID:                 "showcase-talk-broll-auto",
			Category:           "口播剪辑",
			Mode:               "reference_media",
			Title:              "口播免费去气口 + H3 空镜自动补镜",
			Subtitle:           "本地免费切除静音停顿与语气废话、对齐高亮字幕，并用自部署 H3 为单调长段自动生成氛围空镜 B-Roll",
			DurationLabel:      "8s",
			Aspect:             "9:16",
			CoverVariant:       "talk-broll",
			PosterURL:          showcasePreviewV2Base + "/h3-talk-broll.webp",
			PreviewVideoURL:    showcasePreviewV2Base + "/h3-talk-broll.mp4",
			ReferenceVideoURL:  "",
			DefaultImageModel:  "gpt-image-2.6",
			DefaultVideoModel:  "minimax-h3-beeftv",
			FeaturedModelsJSON: encodeStrings([]string{"minimax-h3-beeftv", "seed-audio-1.5"}),
			SeedReferenceVideo: boolRef(false),
			HasAudio:           boolRef(true),
			WorkflowSummary:    "不塞假原片 · 上传或拖入你的真实口播视频后，先免费本地去气口和识别字幕，再由自部署 H3 智能补齐氛围 B-Roll",
			SkillID:            "talking-head-auto-edit",
			SlotPlaceholder:    "【替换为你的口播主题与期望风格】",
			SlotMediaKind:      "video",
			SlotLabel:          "你的口播原片视频（也可进入画布后再上传或从资产库选择）",
			PromptTemplate:     "请按口播精剪与补镜流程处理用户的真实口播视频（风格方向：【替换为你的口播主题与期望风格】）：如果本轮用户尚未附带口播视频，先简明引导用户点击上传或从资产库选中口播素材；素材就位后免费做静音气口切除与真实字幕转写，再挑出单调片段用自部署 MiniMax H3 补出高匹配度 B-Roll 并排轨成片。",
			ReplacementHintsJSON: encodeHints([]BeefTVShowcaseReplacementHint{
				{ID: "ai-news", Label: "AI 科技资讯硬核风", Value: "AI 前沿产品拆解口播，关键词亮色卡点字幕，枯燥段补终端代码/算力实验室科技空镜"},
				{ID: "founder-story", Label: "创业复盘真诚访谈风", Value: "创始人日常复盘口播，字幕清爽克制，干货段补暖调工作室与笔记本记录特写 B-Roll"},
			}),
			SortOrder: 70,
			Enabled:   true,
			CreatedAt: now,
			UpdatedAt: now,
		},
	}
}
