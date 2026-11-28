package service

import (
	"archive/zip"
	"bytes"
	"embed"
	"io/fs"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/model"
)

//go:embed skillhub_examples
var officialSkillHubFS embed.FS
var officialHubOnce sync.Once
var officialHubViews []SkillHubReleaseView
var officialHubArchives map[string][]byte

type embeddedSkillHubPackageSpec struct {
	dir         string
	skillID     string
	version     string
	name        string
	description string
	author      string
	sourceURL   string
	publishedAt int64
	tags        []string
	aliases     []string
}

func initOfficialSkillHub() {
	officialHubArchives = map[string][]byte{}
	examples := []embeddedSkillHubPackageSpec{
		{
			dir:         "storyboard-text",
			skillID:     "official-storyboard-text",
			version:     "1.0.0",
			name:        "双镜头文字分镜",
			description: "把创意整理成双镜头文字分镜，先确认故事和画面。",
			author:      "BeefTV 官方",
			sourceURL:   "",
			publishedAt: 1792108800,
		},
		{
			dir:         "interview-outline",
			skillID:     "official-interview-outline",
			version:     "1.0.0",
			name:        "采访提纲",
			description: "整理开放问题、条件追问和补拍素材清单。",
			author:      "BeefTV 官方",
			sourceURL:   "",
			publishedAt: 1792108800,
		},
		{
			dir:         "material-inventory",
			skillID:     "official-material-inventory",
			version:     "1.0.0",
			name:        "素材清单整理",
			description: "依据已提供信息整理素材用途、授权状态和缺口。",
			author:      "BeefTV 官方",
			sourceURL:   "",
			publishedAt: 1792108800,
		},
		{
			dir:         "novel-to-manju-agent",
			skillID:     "novel-to-manju-agent",
			version:     "1.1.0",
			name:        "小说改编漫剧 Agent",
			description: "将网文、长篇小说或故事大纲系统化拆解为漫剧/短剧全套工业化生产文档（世界观、角色圣经、集纲、剧本与拆镜包），支持单集精修与批量规划。",
			author:      "lucky加一",
			sourceURL:   "builtin://beeftv/skills/novel-to-manju-agent",
			publishedAt: 1793433600,
			tags:        []string{"script_writing", "内置技能", "lucky加一"},
			aliases:     []string{"novel-to-manju-agent", "漫剧", "拆解小说", "小说转漫剧", "短剧改编"},
		},
		{
			dir:         "ai-drama-reference-art",
			skillID:     "ai-drama-reference-art",
			version:     "1.0.0",
			name:        "AI短剧参考图提示词编写",
			description: "根据漫剧或短剧剧本提取核心角色、服装、场景与道具资产，生成结构化一致性参考图提示词（三视图、换装变体、四宫格多角度场景与关键道具设定）。",
			author:      "lucky加一",
			sourceURL:   "builtin://beeftv/skills/ai-drama-reference-art",
			publishedAt: 1793433600,
			tags:        []string{"character_design", "内置技能", "lucky加一"},
			aliases:     []string{"ai-drama-reference-art", "资产设定", "角色三视图", "参考图提示词", "四宫格场景"},
		},
		{
			dir:         "seedance-clip-writer",
			skillID:     "seedance-clip-writer",
			version:     "9.3.0",
			name:        "Seedance 视频提示词编写",
			description: "将剧本大纲拆解为符合 Seedance 2.0 规范的连续视频生成 Clip 提示词，支持首帧参考（@图）、多镜头衔接、运镜调度、张力曲线与角色对白锚定。",
			author:      "lucky加一",
			sourceURL:   "builtin://beeftv/skills/seedance-clip-writer",
			publishedAt: 1793433600,
			tags:        []string{"video_generation", "内置技能", "lucky加一"},
			aliases:     []string{"seedance-clip-writer", "Seedance", "视频提示词", "Clip编写"},
		},
	}
	for _, x := range examples {
		root := "skillhub_examples/" + x.dir
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		err := fs.WalkDir(officialSkillHubFS, root, func(filePath string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			relPath := strings.TrimPrefix(filePath, root+"/")
			b, readErr := officialSkillHubFS.ReadFile(filePath)
			if readErr != nil {
				return readErr
			}
			w, createErr := zw.Create(relPath)
			if createErr != nil {
				return createErr
			}
			_, writeErr := w.Write(b)
			return writeErr
		})
		if err != nil {
			panic(err)
		}
		if err := zw.Close(); err != nil {
			panic(err)
		}
		p, e := parseSkillHubPackage(buf.Bytes())
		if e != nil {
			panic(e)
		}
		skillID := x.skillID
		releaseID := skillID + "-" + x.version
		m := SkillHubMetadata{
			SkillID:          skillID,
			Name:             x.name,
			Description:      x.description,
			VersionLabel:     x.version,
			License:          "CC0-1.0",
			SourceURL:        x.sourceURL,
			Tags:             x.tags,
			Aliases:          x.aliases,
			Requirements:     []string{},
			Showcase:         []SkillHubShowcase{},
			MinClientVersion: "",
		}
		r := model.SkillHubSubmission{
			SkillID:       skillID,
			MetadataJSON:  hubJSON(m),
			ManifestJSON:  hubJSON(p.Files),
			WarningsJSON:  "[]",
			ContentHash:   p.ContentHash,
			ArchiveSHA256: p.ArchiveSHA256,
			ArchiveBytes:  int64(len(p.Archive)),
		}
		view := makeRelease(r, x.author, releaseID, x.publishedAt)
		officialHubViews = append(officialHubViews, view)
		officialHubArchives[releaseID] = p.Archive
	}
}

func officialSkillHubReleases() []SkillHubReleaseView {
	officialHubOnce.Do(initOfficialSkillHub)
	web := SkillHubWebURL()
	out := append([]SkillHubReleaseView{}, officialHubViews...)
	for i := range out {
		if out[i].SourceURL == "" {
			out[i].SourceURL = web
		}
	}
	return out
}

func officialSkillHubArchive(skillID, releaseID string) ([]byte, bool) {
	officialHubOnce.Do(initOfficialSkillHub)
	for _, v := range officialHubViews {
		if v.SkillID == skillID && v.ReleaseID == releaseID {
			return append([]byte{}, officialHubArchives[releaseID]...), true
		}
	}
	return nil, false
}
