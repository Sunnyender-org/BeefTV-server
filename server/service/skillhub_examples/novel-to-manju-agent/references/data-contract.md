# 交付数据契约 1

`delivery.json` 是成果的结构索引，文稿和图像是创作实物。字段使用 UTF-8 JSON，ID 全局唯一且稳定。无数值来源就保留未决，不伪造秒数或完成状态。所有相对文件路径以 JSON 所在项目目录为根，禁止越界和外链；原著可先只读复制到项目 `输入/` 并记录哈希，不改原件。

## 顶层字段

- `schema_version`: 整数 1。
- `project`: `title` 非空；可选 `target_episode_seconds` 正数及 `duration_tolerance_seconds` 非负数（默认 0）。目标对每集使用；不同集长项目以 episode 自己的目标覆盖。
- `source_files`: 非空数组；每项 `id, path, sha256, chapter_ids`。path 是实际原著的本地相对路径；chapter_ids 是该文件本次应分析的章节全集，非空、全局不重复。要求文档不冒充小说原著。sha256 是原文件字节哈希。
- `analyzed_chapters`: 实际完成分析的 chapter ID 数组。plan/media 要求与所有 source_files 中声明的章全集完全一致。只证明声明内覆盖，不证明这张全集未漏章；分析 Agent 和审查 Agent另查原始章节边界。
- `events`: `id, summary, required`（布尔），`depends_on`（事件 ID 数组），`source_refs`（`source_id, chapter_id, locator`），`scene_ids, shot_ids`。required 是承重事件，必须落到场景和镜头；每章至少一个来源事件。非承重事件允许不进入改编，但记录原因，不能用它消灭必要人物/资产。
- `assets`: `id, kind, name, definition, anchors, variants`。kind 是 `character/scene/prop/costume/creature/vehicle/text/effect/other`，锚点为非空具体短语数组。每个变体含 `id, description, required_views, prompts, media`；required_views 为非空视图名数组，prompts 是每个视图名→完整独立提示词。必要视图由资产监制按 assets.md 判断，校验器不会凭类型自动证明视图够用。
- `occurrences`: 逐次视觉提及/出现表：`id, scene_id, asset_id, variant_id`。从剧本逐场枚举，不能只从已建 assets 倒算后声称没有漏项。与 scenes 的资产集合双向一致。
- `episodes`: `id`，可选 `target_seconds, tolerance_seconds`；集时长由其镜头求和，目标存在时不得超允许偏差。
- `scenes`: `id, episode_id, event_ids, asset_refs, purpose, start_state, end_state`。asset_refs 项为 `asset_id, variant_id, visibility`，visibility 为 visible 或 offscreen。每场至少一个事件和可见视觉资产，场景本身也属于视觉资产。必需出现但暂不入画的角色可标 offscreen，不等于删资产。
- `shots`: `id, scene_id, event_ids, duration_seconds, visible_assets, purpose, start_state, end_state, frame_prompt, motion_prompt`。visible_assets 的项为 `asset_id, variant_id`；每镜至少有场景或其他可见视觉资产。purpose 具体，起止相同的静场仍需有情绪/信息职责，由语义审查判断。
- `review`: `mode` 为 `independent_agent` 或 `self_review`；`findings` 数组各项含 `id,severity,status,location,evidence,owner,required_fix`。severity 为 blocker/major/minor/note；status 为 open/closed。plan/media 不允许未关闭 blocker/major；`content_status` 为 passed/revise/provisional，报告存在于 `report_path`。媒体时还要求 `visual_status: passed`。

events.scene_ids/shot_ids 与 scenes.event_ids/shots.event_ids 必须互相一致；镜头的事件须属于该场景。每场和每集必须有镜头。资产与变体引用必须存在，场中标 visible 的每一项至少在该场一镜可见；所有登记资产都须有明确出现记录，防止生成无出处资产，但这仍不能自动证明原文没有漏项。

## 媒体文件与验收记录

`variants[].media` 在 plan 可为空。media 阶段每个必需视图都须对应一份本地非空图文件（png/jpg/jpeg/webp/tif/tiff/bmp/avif）；每份记录是：

```json
{
  "view": "front",
  "path": "视觉资产/CHAR-001/LOOK-001/front.png",
  "inspection": {
    "complete": true,
    "clear": true,
    "consistent": true,
    "reviewer": "实际检查者",
    "evidence": "文件名、看过的区域和能支持判断的具体观察"
  }
}
```

同一变体同一视图只列一份最终主图，细节补图使用不同 view 名并加入 required_views。视频成片不由此校验器验证；需要单独检查逐帧清晰、运动连续性、剪辑和实际声音/文字容量。

## 对白台账与剧本标注（Markdown 层）

对白台账是独立 Markdown（`对白台账.md`），不进入 `delivery.json`：结构校验只证明场景/镜头的事件覆盖成立，逐句对账靠台账与剧本内联标注完成，硬塞进 JSON 会诱导用布尔值冒充保真。剧本表格每行用 DLG 列引用台账 ID，台账每条必须有来源定位、原文原句、类型、说话人、承接事件、剧本落点、处理状态与说明；台账末尾给覆盖率与未用清单。审查报告的"对白保真"结论必须引用这份台账，并附按章的原文对白条数统计。

## 校验结果边界

退出 0：结构、交叉引用、声明覆盖、文件和本阶段检查记录通过；退出 1：违反契约；退出 2：输入/读取错误。输出 JSON 的 `ok` 和 `issues` 是机械结果。绝不写“0 = 故事质量/图像清晰通过”。

`plan`：完整文字制作资料的结构门；原著文件与哈希须真实，审查报告存在且内容审查声明 passed。`media`：加查图片及记录和 visual_status。校验器不解码图像；会拒绝空文件与非图扩展名，但扩展名正确仍可能是假文件或坏图，因此视觉 Agent 仍须打开验收。脚本不联网、不执行 shell、不修改任何项目数据。

`scripts/selftest.py` 使用原创短篇和临时目录，验证保留事件、资产覆盖、图片缺失/虚假通过等失败能被拦截。样例仅用于演示，不是用户实际小说或成片成绩。
