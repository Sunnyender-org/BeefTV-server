export const REQUIREMENT_LABELS = {
  "beeftv.canvas": "BeefTV 画布操作",
  "model.image": "图片理解模型",
  "model.video": "视频理解模型",
  "model.audio": "音频理解模型",
};

export const TARGET_LABELS = { beeftv: "BeefTV", codex: "Codex", "claude-code": "Claude Code" };

export function splitRequirements(metadata) {
  const requirements = (metadata.requirements || []).filter((item) => REQUIREMENT_LABELS[item]);
  const legacy = (metadata.requirements || []).filter((item) => !REQUIREMENT_LABELS[item]);
  return { requirements, requirementNotes: [metadata.requirementNotes, ...legacy].filter(Boolean).join("\n") };
}
