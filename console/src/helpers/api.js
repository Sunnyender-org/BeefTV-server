/*
Copyright (C) 2025 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/

import {
  getUserIdFromLocalStorage,
  showError,
  formatMessageForAPI,
  isValidMessage,
} from './utils';
import { buildOAuthStatePath, readStoredAffCode } from './affiliate-capture';
import axios from 'axios';
import i18next from 'i18next';
import { MESSAGE_ROLES } from '../constants/playground.constants';
import { modelSupportsReasoning } from './model-capabilities';
import { bindAPIRefresh, configureAPIInstance } from './api-instance';
import { resolveGoogleOAuthNavigation } from './google-oauth-redirect';

export const BILLING_DATA_CACHE_TTL_MS = 15000;

let invalidateCurrentGetCache = () => {};

function requestUserScope(config = {}) {
  const headers = config.headers;
  return (
    headers?.get?.('New-API-User') ??
    headers?.['New-API-User'] ??
    headers?.['New-Api-User'] ??
    getUserIdFromLocalStorage()
  );
}

function createAPIInstance() {
  const instance = axios.create({
    baseURL: '',
    headers: {
      'New-API-User': getUserIdFromLocalStorage(),
      'Cache-Control': 'no-store',
    },
  });
  const configured = configureAPIInstance(instance, {
    getUserScope: requestUserScope,
    onResponseError: showError,
    getIdentityHeader: getUserIdFromLocalStorage,
    getLocaleHeader: () => {
      const lang = String(i18next?.language || '').trim();
      if (!lang) return '';
      const lower = lang.toLowerCase();
      if (lower.startsWith('en')) return 'en';
      if (lower === 'zh-tw' || lower.startsWith('zh-tw-') || lower === 'zh-hk' || lower.startsWith('zh-hant')) {
        return 'zh-TW';
      }
      if (lower.startsWith('zh')) return 'zh-CN';
      return '';
    },
  });
  invalidateCurrentGetCache = configured.invalidate;
  return instance;
}

export let API = createAPIInstance();

function redirectToOAuthUrl(url, options = {}) {
  const { openInNewTab = false } = options;
  const targetUrl = typeof url === 'string' ? url : url.toString();

  if (openInNewTab) {
    window.open(targetUrl, '_blank');
    return;
  }

  window.location.assign(targetUrl);
}

export function updateAPI() {
  API = createAPIInstance();
}
bindAPIRefresh(updateAPI);

export function invalidateAPIGetCache(url) {
  invalidateCurrentGetCache(url);
}

// playground

// OpenAI 协议要求：assistant 消息的每个 tool_calls 后面必须紧跟覆盖其全部
// id 的 tool 结果消息。PlaygroundCore dispatcher 的放弃分支（未知工具名 /
// 空 query / 空 prompt / power mode 不处理 tool_calls）以及 524 打断会留下
// 孤儿 tool_calls 或孤儿 tool 消息，原样发上游必返 400 "No tool output found
// for function call"。这里在发请求前成对校验：tool_calls 与其后连续 tool
// 消息按 id 全部配对才保留；否则剥掉 assistant 的 tool_calls 字段并丢弃半截
// tool 消息，未配对的孤儿 tool 消息也丢弃。
const sanitizeToolMessages = (messages) => {
  const result = [];
  let i = 0;
  while (i < messages.length) {
    const m = messages[i];
    const toolCalls =
      m.role === MESSAGE_ROLES.ASSISTANT && Array.isArray(m.tool_calls)
        ? m.tool_calls
        : null;
    if (toolCalls && toolCalls.length > 0) {
      let j = i + 1;
      const followingTools = [];
      while (j < messages.length && messages[j].role === MESSAGE_ROLES.TOOL) {
        followingTools.push(messages[j]);
        j++;
      }
      const requiredIds = toolCalls.map((tc) => tc && tc.id).filter(Boolean);
      const providedIds = new Set(
        followingTools.map((t) => t.tool_call_id).filter(Boolean),
      );
      const allMatched =
        requiredIds.length === toolCalls.length &&
        requiredIds.every((id) => providedIds.has(id));
      if (allMatched) {
        const requiredSet = new Set(requiredIds);
        result.push(m);
        for (const t of followingTools) {
          if (requiredSet.has(t.tool_call_id)) result.push(t);
        }
      } else {
        const { tool_calls, ...rest } = m;
        result.push(rest);
      }
      i = j;
    } else if (m.role === MESSAGE_ROLES.TOOL) {
      // 没有前驱 assistant tool_calls 配对（上面未被消费）→ 孤儿，丢弃
      i++;
    } else {
      result.push(m);
      i++;
    }
  }
  return result;
};

const hasPayloadContent = (content) => {
  if (typeof content === 'string') return content.trim() !== '';
  if (Array.isArray(content)) return content.length > 0;
  return content !== undefined && content !== null;
};

const sanitizePayloadMessages = (messages) => {
  const toolSafeMessages = sanitizeToolMessages(messages);
  return toolSafeMessages.filter((message) => {
    if (!message) return false;
    if (message.role === MESSAGE_ROLES.TOOL) return true;
    if (
      message.role === MESSAGE_ROLES.ASSISTANT &&
      Array.isArray(message.tool_calls) &&
      message.tool_calls.length > 0
    ) {
      return true;
    }
    return hasPayloadContent(message.content);
  });
};

// 构建API请求负载
// tools (optional) — 数组形式注入 tools + tool_choice='auto'，给 playground
// Auto 模式用（让 chat 模型自己决定何时调画图 tool）。null/undefined 则不注入。
export const buildApiPayload = (
  messages,
  systemPrompt,
  inputs,
  parameterEnabled,
  tools = null,
) => {
  const processedMessages = sanitizePayloadMessages(
    messages.filter(isValidMessage).map(formatMessageForAPI).filter(Boolean),
  );

  // 如果有系统提示，插入到消息开头
  if (systemPrompt && systemPrompt.trim()) {
    processedMessages.unshift({
      role: MESSAGE_ROLES.SYSTEM,
      content: systemPrompt.trim(),
    });
  }

  const payload = {
    model: inputs.model,
    group: inputs.group,
    messages: processedMessages,
    stream: inputs.stream,
  };

  // 添加启用的参数
  const parameterMappings = {
    temperature: 'temperature',
    top_p: 'top_p',
    max_tokens: 'max_tokens',
    frequency_penalty: 'frequency_penalty',
    presence_penalty: 'presence_penalty',
    seed: 'seed',
  };

  Object.entries(parameterMappings).forEach(([key, param]) => {
    const enabled = parameterEnabled[key];
    const value = inputs[param];
    const hasValue = value !== undefined && value !== null;

    if (!enabled) {
      return;
    }

    if (param === 'max_tokens') {
      if (typeof value === 'number') {
        payload[param] = value;
      }
      return;
    }

    if (hasValue) {
      payload[param] = value;
    }
  });

  // Phase 2.6 web search routing —— **统一走自家 SearXNG FC fallback**
  //
  // 历史决策 (2026-05-18, prod 实测后)：
  //   - prod 所有 Claude channel (id 9/19/27) 都是第三方 OpenAI 兼容中转
  //     (xuedingtoken.com / penguinsaichat.dpdns.org)，不是真 Anthropic 直连。
  //     第三方代理不识别 web_search_20250305 tool → native passthrough 返
  //     "I don't have web access"。
  //   - prod OpenAI gpt-5.x 用第三方 channel + 默认未启 ChatCompletionsToResponsesPolicy
  //     → web_search_options 也无效。
  //   → 既然两条 native 路径在 prod 都 fail，干脆全模型统一 FC tool fallback。
  //     不维护 NATIVE_WEB_SEARCH_PATTERNS 名单（避免 owner 加新模型时漏维护）。
  //
  // 当前架构：
  //   toggle 联网 ON → v2/index.jsx autoToolsDefinition 注入 FC web_search tool →
  //   model tool_call → PlaygroundCore dispatcher 拦 → POST /pg/web_search →
  //   SearXNG SERP + Go readability 抓正文 → tool_result 回灌。
  //   适配任意模型，prod 已多次验证可用。
  //
  // 未来如果接入真 Anthropic 直连 (api.anthropic.com) 或开启 Codex Responses 路由：
  //   1. backend service/openaicompat/chat_to_responses.go 的 hosted web_search_preview
  //      tool 注入逻辑已就位 (no-op until web_search_options 进 request)
  //   2. backend relay/channel/claude/relay-claude.go 的 web_search_20250305 转换
  //      逻辑已就位
  //   3. 前端这里恢复 NATIVE_WEB_SEARCH_PATTERNS 白名单 (按真支持的 channel 列模型)
  //      + 加 modelHasNativeSearch 分支发 web_search_options
  // 见 git log: feat(playground-v2): backend Responses-API hosted web_search...
  const effectiveTools = Array.isArray(tools) ? tools.slice() : null;

  // Phase 2 V2 reasoning_effort —— low / medium / high
  // 仅在 inputs.reasoning_effort 显式有值且当前不是图像生成模型时发送。
  // 后端 OpenAI 兼容层把 o-系 / GPT-5 字段透传，Claude 4+ 转 thinking budget，
  // 上游不支持时通常忽略；但 OpenAI image endpoints 严格 schema 校验会 400，
  // 所以 image 模型主动剔除（Codex review finding）。
  // 当前 image gen 走独立的 handleImageGenerationRequest 不经此函数，
  // 这层是 defense-in-depth：将来若 buildApiPayload 被复用到 image 路径不会泄漏。
  if (
    inputs.reasoning_effort &&
    modelSupportsReasoning(inputs.model) &&
    !/(image|imagen|flux|sd-|midjourney)/i.test(inputs.model || '')
  ) {
    payload.reasoning_effort = inputs.reasoning_effort;
  }

  // Playground Auto tool calling：注入 tools + tool_choice='auto'
  // 让 chat 模型自主决定何时调用 generate_image / web_search 等 tool。
  if (Array.isArray(effectiveTools) && effectiveTools.length > 0) {
    payload.tools = effectiveTools;
    payload.tool_choice = 'auto';
  }

  return payload;
};

// 处理API错误响应
export const handleApiError = (error, response = null) => {
  const errorInfo = {
    error: error.message || '未知错误',
    timestamp: new Date().toISOString(),
    stack: error.stack,
  };

  if (response) {
    errorInfo.status = response.status;
    errorInfo.statusText = response.statusText;
  }

  if (error.message.includes('HTTP error')) {
    errorInfo.details = '服务器返回了错误状态码';
  } else if (error.message.includes('Failed to fetch')) {
    errorInfo.details = '网络连接失败或服务器无响应';
  }

  return errorInfo;
};

// 处理模型数据
export const processModelsData = (data, currentModel) => {
  const modelOptions = data.map((model) => ({
    label: model,
    value: model,
  }));

  const hasCurrentModel = modelOptions.some(
    (option) => option.value === currentModel,
  );
  const selectedModel =
    hasCurrentModel && modelOptions.length > 0
      ? currentModel
      : modelOptions[0]?.value;

  return { modelOptions, selectedModel };
};

// 处理分组数据
export const processGroupsData = (data, userGroup) => {
  let groupOptions = Object.entries(data).map(([group, info]) => ({
    label:
      info.desc.length > 20 ? info.desc.substring(0, 20) + '...' : info.desc,
    value: group,
    ratio: info.ratio,
    fullLabel: info.desc,
  }));

  if (groupOptions.length === 0) {
    groupOptions = [
      {
        label: '用户分组',
        value: '',
        ratio: 1,
      },
    ];
  } else if (userGroup) {
    const userGroupIndex = groupOptions.findIndex((g) => g.value === userGroup);
    if (userGroupIndex > -1) {
      const userGroupOption = groupOptions.splice(userGroupIndex, 1)[0];
      groupOptions.unshift(userGroupOption);
    }
  }

  return groupOptions;
};

// 原来components中的utils.js

export async function getOAuthState(affCode, intent = '') {
  const code = affCode === undefined ? readStoredAffCode() : affCode;
  const res = await API.get(buildOAuthStatePath(code, intent));
  const { success, message, data } = res.data;
  if (success) {
    return data;
  } else {
    showError(message);
    return '';
  }
}

export async function prepareOAuthState(options = {}) {
  const { shouldLogout = false, intent = '', affCode } = options;
  const resolvedIntent =
    intent === 'login' || intent === 'bind'
      ? intent
      : shouldLogout
        ? 'login'
        : '';
  return await getOAuthState(affCode, resolvedIntent);
}

export async function onDiscordOAuthClicked(client_id, options = {}) {
  const state = await prepareOAuthState(options);
  if (!state) return;
  const redirect_uri = `${window.location.origin}/oauth/discord`;
  const response_type = 'code';
  const scope = 'identify+openid';
  redirectToOAuthUrl(
    `https://discord.com/oauth2/authorize?client_id=${client_id}&redirect_uri=${redirect_uri}&response_type=${response_type}&scope=${scope}&state=${state}`,
  );
}

export async function onOIDCClicked(
  auth_url,
  client_id,
  openInNewTab = false,
  options = {},
) {
  const state = await prepareOAuthState(options);
  if (!state) return;
  const url = new URL(auth_url);
  url.searchParams.set('client_id', client_id);
  url.searchParams.set('redirect_uri', `${window.location.origin}/oauth/oidc`);
  url.searchParams.set('response_type', 'code');
  url.searchParams.set('scope', 'openid profile email');
  url.searchParams.set('state', state);
  redirectToOAuthUrl(url, { openInNewTab });
}

export async function onGitHubOAuthClicked(github_client_id, options = {}) {
  const state = await prepareOAuthState(options);
  if (!state) return;
  redirectToOAuthUrl(
    `https://github.com/login/oauth/authorize?client_id=${github_client_id}&state=${state}&scope=user:email`,
  );
}

export async function onGoogleOAuthClicked(google_client_id, options = {}) {
  const nav = resolveGoogleOAuthNavigation(
    options?.redirectUri,
    window.location,
    { allowOriginSwitch: options?.allowOriginSwitch },
  );
  if (nav.action === 'switch_origin') {
    window.location.href = nav.targetUrl;
    return;
  }
  const state = await prepareOAuthState(options);
  if (!state) return;
  const url = new URL('https://accounts.google.com/o/oauth2/v2/auth');
  url.searchParams.set('client_id', google_client_id);
  url.searchParams.set('redirect_uri', nav.redirectUri);
  url.searchParams.set('response_type', 'code');
  url.searchParams.set('scope', 'openid email profile');
  url.searchParams.set('state', state);
  redirectToOAuthUrl(url);
}

export async function onLinuxDOOAuthClicked(
  linuxdo_client_id,
  options = { shouldLogout: false },
) {
  const state = await prepareOAuthState(options);
  if (!state) return;
  redirectToOAuthUrl(
    `https://connect.linux.do/oauth2/authorize?response_type=code&client_id=${linuxdo_client_id}&state=${state}`,
  );
}

/**
 * Initiate custom OAuth login
 * @param {Object} provider - Custom OAuth provider config from status API
 * @param {string} provider.slug - Provider slug (used for callback URL)
 * @param {string} provider.client_id - OAuth client ID
 * @param {string} provider.authorization_endpoint - Authorization URL
 * @param {string} provider.scopes - OAuth scopes (space-separated)
 * @param {Object} options - Options
 * @param {boolean} options.shouldLogout - Whether to logout first
 */
export async function onCustomOAuthClicked(provider, options = {}) {
  const state = await prepareOAuthState(options);
  if (!state) return;

  try {
    const redirect_uri = `${window.location.origin}/oauth/${provider.slug}`;

    // Check if authorization_endpoint is a full URL or relative path
    let authUrl;
    if (
      provider.authorization_endpoint.startsWith('http://') ||
      provider.authorization_endpoint.startsWith('https://')
    ) {
      authUrl = new URL(provider.authorization_endpoint);
    } else {
      // Relative path - this is a configuration error, show error message
      console.error(
        'Custom OAuth authorization_endpoint must be a full URL:',
        provider.authorization_endpoint,
      );
      showError(
        'OAuth 配置错误：授权端点必须是完整的 URL（以 http:// 或 https:// 开头）',
      );
      return;
    }

    authUrl.searchParams.set('client_id', provider.client_id);
    authUrl.searchParams.set('redirect_uri', redirect_uri);
    authUrl.searchParams.set('response_type', 'code');
    authUrl.searchParams.set(
      'scope',
      provider.scopes || 'openid profile email',
    );
    authUrl.searchParams.set('state', state);

    redirectToOAuthUrl(authUrl);
  } catch (error) {
    console.error('Failed to initiate custom OAuth:', error);
    showError('OAuth 登录失败：' + (error.message || '未知错误'));
  }
}

let channelModels = undefined;
export async function loadChannelModels() {
  const res = await API.get('/api/models');
  const { success, data } = res.data;
  if (!success) {
    return;
  }
  channelModels = data;
  localStorage.setItem('channel_models', JSON.stringify(data));
}

export function getChannelModels(type) {
  if (channelModels !== undefined && type in channelModels) {
    if (!channelModels[type]) {
      return [];
    }
    return channelModels[type];
  }
  let models = localStorage.getItem('channel_models');
  if (!models) {
    return [];
  }
  channelModels = JSON.parse(models);
  if (type in channelModels) {
    return channelModels[type];
  }
  return [];
}
