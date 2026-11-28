# GitHub 筛选与整合依据

核查日期：2026-10-27，Asia/Shanghai。Star/Fork 是当日 GitHub API 快照，随时会变；精确数据见 [source-lock.json](source-lock.json)。Star、Fork 及 Watch 不同，watchers_count 在 API 中常等同 stars，不能误当活跃观众数。

## 选入的两个主仓库

| 项目 | 当日 Star / Fork | 用途 | 选择依据与限制 |
|---|---|---|---|
| [shuohao-skills](https://github.com/eternityspring/shuohao-skills) | 5480 / 754 | 工程与资产流程 | 小说到大纲、资产、站位和分镜的结构明确，有离线确定性校验思路；编剧效果在公开小样本评测中有争议，不作为编剧主脑 |
| [drama-skills](https://github.com/zenstory-ai/drama-skills) | 3414 / 645 | 主要创作方法与质检 | 原著来源定位、可拍选择、人物/物件状态、关键帧和审查分层，与用户文档的因果、人物、视听和情绪要求吻合 |

查阅的是固定提交中的具体 SKILL.md，不只读仓库宣传语。两个版本及组件路径在 THIRD_PARTY_NOTICES.md 和 source-lock.json 中固定，未来不会自动从网络更新或执行上游内容。

## “受众、评分极好”的证据边界

没有找到可直接证明这些技能具有大量真实成片观众高分的公开统一数据库。能核实的是 GitHub 关注度，以及维护者公开的一轮 AI 盲比。不能据此承诺观众评分、播放量、留存或爆款。

[第一轮公开记录](https://shortdramaskills.com/evals/round-1/) 说明：10 套技能与无技能对照，各运行 3 次，使用同一个写作模型，由两种 AI 评审换序比较剧本与人物大纲。drama-skills 的两类输出均获两名评审 3 胜；shuohao-skills 的剧本判断分歧明显。因此本次采用 drama-skills 的创作方法，借鉴 shuohao 的工程机制。它是单题、小样本、AI 评审，且未证明当前固定提交相对对照的效果；也没有测试本次新组合或真实小说成片。

评测方法与版本信息可从 [GitHub evals](https://github.com/UnderleveledBuilder/awesome-short-drama-skills/tree/edcedf628041780ed197e884a5f6ac688a1c4c72/evals) 回查。本次没有独立重跑其付费评测。

## 其他候选与未纳入原因

这些候选只做元数据/仓库说明筛查，未全部实测。不能把未入选等同质量差。

| 候选 | 当日 Star / Fork | 本次决定 |
|---|---|---|
| [Seedance2-Storyboard-Generator](https://github.com/liangdabiao/Seedance2-Storyboard-Generator) | 2692 / 384 | 偏特定视频平台；API 未识别许可证。本轮不引入额外格式或复制内容 |
| [manju-laoli-skill](https://github.com/lixiaoxiao9888-create/manju-laoli-skill) | 1716 / 186 | 整合型测试项目，公开评测波动；已有两个上游足以覆盖核心，不叠加重复规则 |
| [shanyin-screenwriting-master](https://github.com/Shanyin-ai/shanyin-screenwriting-master) | 1398 / 195 | 公开评测表现好，但 README 另写技能禁止二次打包商用，与 LICENSE 的 MIT 标示存在文本差异；本轮不复制或集成其内容，不作许可结论 |
| [novel-to-manju](https://github.com/senmanx/novel-to-manju) | 66 / 8 | 流程贴题，但关注度较低且 API 许可证标 NOASSERTION；不作为用户要求的高关注主干 |
| [ManjuForge](https://github.com/mengxiujie/ManjuForge) | 24 / 4 | 有长线记忆思路，但高关注及独立评测证据不足；本轮自行实现精简交接，不引入更多依赖 |

## 规则冲突如何整合

| 来源做法 | 用户目标下的处理 |
|---|---|
| 抽核、合人物、砍支线来适配短剧容量 | 改为保留承重结构；增加表达复用，必要时提出调整时长/集数 |
| 角色档、主场景或叙事道具数量上限 | 全部移除；用实际覆盖和清晰度检查代替数量门 |
| 只收关键/跨集道具 | 扩展到所有非音频可见资产；一次性物件也有完整定义 |
| 固定反应、近景比例或镜长 | 按当前戏剧职责、可读容量和已确定工具限制设计 |
| 每步骤都停下等待批准 | 本轮授权内自动推进与修复，仅缺关键选择时询问 |
| 有提示词/路径即算出图 | 明确区分设定、提示词、文件、真实图像验收 |
| 重复多套工具与生成服务 | 单技能自包含，离线 Python 标准库校验；服务仅在实际需要且授权时使用 |

本技能的新增价值是：把用户文档七项能力变成可回查的语义验收，把全量非音频资产与剧情覆盖变成必须持续核对的工作流。结构脚本不能自动量化情感、主题、OOC 或图片实际清晰，仍须真实审阅。
