export const AGENT_PROMPT_MODES = [
  { id: 'integrate', label: '新项目接入' },
  { id: 'migrate', label: '迁移已有项目' },
];

export const DEFAULT_ENV_KEY_PLACEHOLDER = 'sk-替换为你的完整密钥';
export const AUTO_CREATE_KEY_PREVIEW_PLACEHOLDER = 'sk-点击复制时自动生成完整密钥';
export const DEFAULT_AGENT_AUTO_KEY_NAME = 'Agent 快捷接入';

function stripTrailingSlashes(value) {
  return String(value ?? '').trim().replace(/\/+$/, '');
}

function sanitizeSingleLineSecret(value) {
  return String(value ?? '').replace(/[\r\n\0]+/g, '').trim();
}

export function resolveAgentDocsOrigin({ docsOrigin = '' } = {}) {
  return stripTrailingSlashes(docsOrigin) || 'https://docs.beeftv.cn';
}

export function normalizeAgentEndpoints({
  apiBase = '',
  originUrl = '',
  docsOrigin = '',
} = {}) {
  const rawOrigin = stripTrailingSlashes(originUrl);
  const rawBase = stripTrailingSlashes(apiBase);
  const resolvedOrigin = rawOrigin || (rawBase ? rawBase.replace(/\/v1$/i, '') : 'https://beeftv.cn');
  const resolvedBase = rawBase || `${resolvedOrigin}/v1`;
  const resolvedDocs = resolveAgentDocsOrigin({
    originUrl: resolvedOrigin,
    docsOrigin,
  });
  return {
    originUrl: resolvedOrigin,
    apiBase: resolvedBase,
    docsOrigin: resolvedDocs,
    tokenPageUrl: `${resolvedOrigin}/console/token`,
    openApiUrl: `${resolvedDocs}/openapi.json`,
    llmsUrl: `${resolvedDocs}/llms.txt`,
  };
}

export function maskApiKeyForPreview(raw) {
  const clean = sanitizeSingleLineSecret(raw);
  if (!clean) return DEFAULT_ENV_KEY_PLACEHOLDER;
  const normalized = clean.startsWith('sk-') ? clean : `sk-${clean}`;
  if (normalized.includes('*')) return normalized;
  return normalized.length > 12
    ? `${normalized.slice(0, 7)}**********${normalized.slice(-4)}`
    : 'sk-**********';
}

function escapeDoubleQuotedShell(value) {
  return String(value ?? '').replace(/[\\"$`]/g, '\\$&');
}

export function buildAgentEnvSnippet({
  apiBase = '',
  originUrl = '',
  apiKey = '',
  format = 'dotenv',
} = {}) {
  const endpoints = normalizeAgentEndpoints({ apiBase, originUrl });
  const key = sanitizeSingleLineSecret(apiKey) || DEFAULT_ENV_KEY_PLACEHOLDER;
  if (format === 'export') {
    return [
      `export BEEFTV_BASE_URL="${escapeDoubleQuotedShell(endpoints.apiBase)}"`,
      `export BEEFTV_API_KEY="${escapeDoubleQuotedShell(key)}"`,
    ].join('\n');
  }
  return [
    `BEEFTV_BASE_URL=${endpoints.apiBase}`,
    `BEEFTV_API_KEY=${key}`,
  ].join('\n');
}

export function buildAgentSetupPrompt({
  mode = 'integrate',
  apiBase = '',
  originUrl = '',
  docsOrigin = '',
  apiKey = '',
  maskKey = false,
  autoCreateKey = false,
} = {}) {
  const isMigrate = mode === 'migrate';
  const endpoints = normalizeAgentEndpoints({ apiBase, originUrl, docsOrigin });
  const rawKey = sanitizeSingleLineSecret(apiKey);
  const hasProvidedKey = Boolean(rawKey);
  const showEnvBlock = hasProvidedKey || Boolean(autoCreateKey);
  const keyForPrompt = hasProvidedKey
    ? maskKey
      ? maskApiKeyForPreview(rawKey)
      : rawKey
    : AUTO_CREATE_KEY_PREVIEW_PLACEHOLDER;

  const title = isMigrate
    ? '# 任务：将当前项目的模型调用迁移到 BeefTV 云端 API'
    : '# 任务：为当前项目接入 BeefTV 云端 API';

  const envSection = showEnvBlock
    ? [
        `- 管理与创建密钥：${endpoints.tokenPageUrl}`,
        `- Base URL（OpenAI 兼容）：\`${endpoints.apiBase}\`（自动补全 \`/v1\` 的客户端或 Anthropic Messages 协议填 \`${endpoints.originUrl}\`）`,
        '- 请求鉴权头：`Authorization: Bearer $BEEFTV_API_KEY`',
        '- 将下面配置写入项目本地 `.env`（先确认 `.env` 已加入 `.gitignore`），并在 `.env.example` 中仅保留占位符；严禁硬编码到源码、提交进 Git 或在日志和回复中复述完整密钥：',
        '```dotenv',
        `BEEFTV_BASE_URL=${endpoints.apiBase}`,
        `BEEFTV_API_KEY=${keyForPrompt}`,
        '```',
      ]
    : [
        `- 管理与创建密钥：${endpoints.tokenPageUrl}`,
        `- Base URL（OpenAI 兼容）：\`${endpoints.apiBase}\`（自动补全 \`/v1\` 的客户端或 Anthropic Messages 协议填 \`${endpoints.originUrl}\`）`,
        '- 请求鉴权头：`Authorization: Bearer $BEEFTV_API_KEY`',
        `- 检查本地 \`.env\`（没有则新建并确认已加入 \`.gitignore\`）及 \`.env.example\`，配置 \`BEEFTV_BASE_URL=${endpoints.apiBase}\` 与 \`BEEFTV_API_KEY\`。若当前环境尚无 \`BEEFTV_API_KEY\`，先向我索取从 ${endpoints.tokenPageUrl} 复制的完整 \`sk-\` 密钥并原样写入 \`.env\`，不要拆解密钥或硬编码进源码。`,
      ];

  const migrateSteps = isMigrate
    ? [
        '',
        '## 2. 迁移步骤',
        '1. 先扫描当前仓库中现有的图像、视频、音频、文本模型调用及旧环境变量（例如 `FAL_KEY`、`OPENAI_API_KEY`、`REPLICATE_API_TOKEN` 等）。',
        '2. 将请求地址与鉴权统一切换到 `BEEFTV_BASE_URL` 和 `Authorization: Bearer $BEEFTV_API_KEY`，保持现有业务入参与页面交互不变。',
        '3. 现有 OpenAI 兼容代码可直接切 Base URL；异步生图、视频队列类调用统一改为 `POST /v1/media/tasks` 提交并轮询 `GET /v1/media/tasks/{task_ref}`（或配置 `webhook` 签名回调），每次请求生成并持久化唯一 `task_ref` 防止重复扣费。',
        '4. 本地参考素材改走 `POST /v1/media/uploads` 预签名直传，生成结果按需保存到项目自有存储。',
      ]
    : [];

  const discoveryStepNumber = isMigrate ? '3' : '2';
  const routingStepNumber = isMigrate ? '4' : '3';
  const verifyStepNumber = isMigrate ? '5' : '4';

  return [
    title,
    '',
    'BeefTV 提供统一的多模态云端 API，覆盖文本、生图、视频生成、画质增强与擦除、语音音乐及联网搜索，按账户人民币余额结算。',
    '',
    '## 1. 环境与 API Key 配置',
    ...envSection,
    ...migrateSteps,
    '',
    `## ${discoveryStepNumber}. 实时模型目录与接口规范`,
    `- 先调用 \`GET ${endpoints.apiBase}/models\` 读取当前可用模型 ID、\`supported_endpoint_types\` 与能力参数（\`image_capabilities\` / \`video_capabilities\` / \`media_capabilities\`），不要猜写模型名或分辨率。`,
    `- 完整 OpenAPI 3.1 规范：${endpoints.openApiUrl}`,
    `- 完整文档索引：${endpoints.llmsUrl}`,
    '',
    `## ${routingStepNumber}. 推荐接口路由`,
    '- 文本与多模态理解：`POST /v1/chat/completions`（兼容 `POST /v1/responses`、`POST /v1/messages`）',
    '- 图片、视频、画质增强、擦除、音频统一入口：`POST /v1/media/tasks`（传 `media_type`、`model`、`operation`、`input`、`options`，建议传 URL-safe 幂等 `task_ref` 且避免 `task_` 前缀，并保存响应头 `X-Oneapi-Request-Id` 用于对账；收到 HTTP `202` 后先判断 `status`，仅 `queued`/`in_progress` 时轮询），用**提交时的同一个 API Key** 轮询 `GET /v1/media/tasks/{task_ref}`（也兼容传入 `task_id`）至终态（`in_progress` 勿仅凭 `error` 判失败；`unknown` 严禁换新 `task_ref` 重提）',
    `- 自部署高性价比模型（\`-beeftv\` 系列，如 \`minimax-h3-beeftv\`、\`qwen3-tts-beeftv\`）差异与示例：${endpoints.docsOrigin}/docs/api/self-hosted-models`,
    '- 本地参考素材直传：`POST /v1/media/uploads` -> `PUT <upload_url>`（严禁带 `Authorization`）-> `POST /v1/media/uploads/complete`（返回 `/v1/media/refs/...` 短链，直接填入生成请求 `url`）',
    '- 联网搜索与网页读取：`POST /v1/tools/search`、`POST /v1/tools/fetch`',
    '- 兼容存量 SDK：`/v1/images/generations`、`/v1/images/edits`、`/v1/videos`、`/v1/audio/speech`、`/v1/audio/transcriptions`',
    '- 生成前预估与账务核对：`POST /v1/pricing/estimate`、`GET /v1/balance`、`GET /v1/usage/requests`',
    '',
    `## ${verifyStepNumber}. 连通性验证与交付`,
    `1. 配置完成后，先执行一次 \`GET ${endpoints.apiBase}/balance\`（只读、不扣费）确认密钥与网络连通。`,
    '2. 下载成片链接（`outputs[].url` 等）一律不要携带 `Authorization` 请求头（`curl -L` 切勿加 `--location-trusted`，后端请使用独立无鉴权 HTTP Client）。',
    '3. 完成后汇报改动的文件、配置的环境变量名（仅脱敏展示）与验证结果。',
  ].join('\n');
}
