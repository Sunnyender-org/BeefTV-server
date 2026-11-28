import { beefTVSiteOrigin } from "../../helpers/site-brand.js";

export const PREFIX = "/api/beeftv/skillhub/v1";
export const PUBLISHING_SKILL_URL =
  "https://beeftv.app/publishing/beeftv-skill-publish/SKILL.md";

export function publishingSkillURL(hostname) {
  return `${beefTVSiteOrigin(hostname)}/publishing/beeftv-skill-publish/SKILL.md`;
}

export function createSkillHubAPI({
  fetcher = fetch,
  userId = () => null,
} = {}) {
  return async function request(
    path,
    { method = "GET", body, key, signal } = {},
  ) {
    const form = typeof FormData !== "undefined" && body instanceof FormData;
    const id = userId();
    const response = await fetcher(PREFIX + path, {
      method,
      credentials: "same-origin",
      signal,
      headers: {
        ...(body && !form ? { "Content-Type": "application/json" } : {}),
        ...(id ? { "New-Api-User": String(id) } : {}),
        ...(key ? { "Idempotency-Key": key } : {}),
        ...(!["GET", "HEAD"].includes(method)
          ? { "X-Requested-With": "XMLHttpRequest" }
          : {}),
      },
      ...(body ? { body: form ? body : JSON.stringify(body) } : {}),
    });
    const payload = await response.json().catch(() => null);
    if (!response.ok || !payload?.success) throw apiError(response, payload);
    return payload.data;
  };
}

const NOT_OPEN_REASONS = new Set([
  "enterprise_service_not_configured",
  "skillhub_disabled",
]);

// Turns a failed response into an Error whose message is safe to show.
// Service failures keep their own wording so the market never looks empty
// when the backend is unavailable.
export function apiError(response, payload) {
  const status = response.status;
  const reason = payload?.reason || payload?.error?.code || "";
  const retryAfter = retryAfterSeconds(response.headers?.get?.("Retry-After"));
  let message = payload?.message || "";
  if (status === 401 && !message) message = "请先登录，再继续操作。";
  else if (status === 429)
    message = retryAfter
      ? `请求太频繁，请 ${retryAfter} 秒后重试。`
      : "请求太频繁，请稍后重试。";
  else if (status === 503 && reason === "enterprise_service_not_configured")
    message = "技能市场暂未开放，请稍后再来。";
  else if (status === 503 && !message) message = "服务暂时不可用，请稍后重试。";
  else if (status === 404 && !message) message = "内容不存在或已停止分发。";
  else if (!message) message = "暂时无法连接，请稍后重试。";
  const error = new Error(message);
  error.status = status;
  error.reason = reason || undefined;
  error.retryAfter = retryAfter || undefined;
  error.notOpen = status === 503 && NOT_OPEN_REASONS.has(reason);
  return error;
}

function retryAfterSeconds(value) {
  if (!value) return 0;
  const seconds = Number(value);
  if (Number.isFinite(seconds) && seconds > 0) return Math.ceil(seconds);
  const date = Date.parse(value);
  if (Number.isNaN(date)) return 0;
  return Math.max(1, Math.ceil((date - Date.now()) / 1000));
}

// Compatibility is judged per target. Anything the service has not stated
// explicitly is "unverified"; the page never assumes a skill works.
export const BEEFTV_TARGET = "beeftv";
const COMPATIBILITY_LABELS = {
  supported: "满足使用条件",
  unsupported: "缺少所需能力",
  unverified: "使用条件待确认",
};
const TARGET_LABELS = {
  beeftv: "BeefTV 桌面端",
  codex: "Codex",
  "claude-code": "Claude Code",
};

export const COMPATIBILITY_TARGETS = Object.keys(TARGET_LABELS);

function compatibilityReason(reason) {
  if (reason.startsWith("capability_not_checked:"))
    return "请在使用时确认已配置所需模型和工具。";
  if (reason === "missing_capability:beeftv.canvas") return "需要 BeefTV 画布操作。";
  if (reason.startsWith("missing_capability:"))
    return "需要此环境尚未提供的额外能力，请查看技能说明。";
  if (reason === "client_version_not_checked") return "请在客户端确认版本是否满足要求。";
  return "部分使用条件尚待确认，请查看技能说明。";
}

// These are per-target discovery responses, kept outside the signed Release.
export function compatibilityFor(checks, target) {
  const item = checks?.[target];
  const status = COMPATIBILITY_LABELS[item?.compatibility?.status]
    ? item.compatibility.status
    : "unverified";
  const reasons = Array.isArray(item?.compatibility?.reasons)
    ? item.compatibility.reasons.filter((reason) => typeof reason === "string")
    : [];
  return {
    target,
    label: TARGET_LABELS[target] || target,
    status,
    statusLabel: COMPATIBILITY_LABELS[status],
    reason: [...new Set(reasons.map(compatibilityReason))].join(" "),
    loading: !item || !!item.loading,
    error: item?.error,
  };
}

export function compatibilityList(checks) {
  return COMPATIBILITY_TARGETS.map((target) => compatibilityFor(checks, target));
}

export async function readReleaseCompatibility(api, release, target, { signal } = {}) {
  if (!COMPATIBILITY_TARGETS.includes(target)) throw new Error("不支持的使用环境。");
  const query = new URLSearchParams({ target, capabilitiesKnown: "false" });
  if (target === BEEFTV_TARGET) query.append("capability", "beeftv.canvas");
  const data = await api(
    `/skills/${encodeURIComponent(release.skillId)}/releases/${encodeURIComponent(release.releaseId)}/discovery?${query}`,
    { signal },
  );
  if (data?.release?.skillId !== release.skillId || data?.release?.releaseId !== release.releaseId)
    throw Object.assign(new Error("无法核对这个版本的使用条件，请重试。"), { reason: "invalid_discovery", status: 502 });
  return data;
}

export function releaseTags(release) {
  const tags = Array.isArray(release?.tags) ? release.tags : [];
  return [...new Set(tags.filter((tag) => typeof tag === "string").map((tag) => tag.trim()).filter(Boolean))];
}

export function safeWebURL(value) {
  try {
    const url = new URL(value);
    return ["https:", "http:"].includes(url.protocol) ? url.href : "";
  } catch {
    return "";
  }
}

export function installURL(release) {
  const query = new URLSearchParams({
    id: release.skillId,
    version: release.releaseId,
  });
  return "beeftv://skills/install?" + query;
}

export function archiveURL(release) {
  return `${PREFIX}/skills/${encodeURIComponent(release.skillId)}/releases/${encodeURIComponent(release.releaseId)}/archive`;
}

export function publishingInstruction(hostname) {
  return `请读取官方发布 Skill：${publishingSkillURL(hostname)}\n帮我整理准备投稿的 Skill，先展示将上传的文件、说明和示例，得到我确认后再上传草稿。上传后检查并展示完整预览，再等我确认公开发布。`;
}

export function statusLabel(status) {
  return (
    {
      draft: "草稿",
      validated: "待确认发布",
      ready_to_submit: "待确认发布",
      submitted: "审核中",
      pending: "审核中",
      rejected: "需修改",
      approved: "已发布",
      published: "已发布",
      withdrawn: "已撤回",
    }[status] ||
    status ||
    "草稿"
  );
}

export function authorName(author) {
  return typeof author === "string"
    ? author
    : author?.displayName || author?.name || "创作者";
}

export function metadataFromForm(form) {
  return {
    name: form.name.trim(),
    description: form.description.trim(),
    versionLabel: form.versionLabel.trim(),
    license: form.license.trim(),
    sourceUrl: form.sourceUrl.trim(),
    minClientVersion: form.minClientVersion?.trim() || "",
    requirementNotes: form.requirementNotes?.trim() || "",
    requirements: (Array.isArray(form.requirements) ? form.requirements : form.requirements.split("\n"))
      .map((item) => item.trim())
      .filter(Boolean),
    showcase: form.showcase
      .split("\n")
      .map((item) => item.trim())
      .filter(Boolean)
      .map((url) => form.showcaseOriginal?.find(item => item.url === url) || ({
        url,
        type: /\.(mp4|webm)(?:\?|$)/i.test(url) ? "video" : "image",
      })),
  };
}
