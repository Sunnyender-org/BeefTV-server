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

import { expireUserSession } from './user-session';
import { isBeefTVSite, siteBrand } from './site-brand';
import { Toast, Pagination } from '@douyinfe/semi-ui';
import { toastConstants } from '../constants';
import React from 'react';
import { toast } from 'react-toastify';
import {
  THINK_TAG_REGEX,
  MESSAGE_ROLES,
} from '../constants/playground.constants';
import { TABLE_COMPACT_MODES_KEY } from '../constants';
import { MOBILE_BREAKPOINT } from '../hooks/common/useIsMobile';
import { pickModelPricingGroup } from './model-pricing-policy';
import {
  videoSecondPriceRows,
  meteredVideoPriceRows,
} from './video-second-pricing';
import {
  formatContextThreshold,
  longContextPriceItems,
  longContextTierOf,
} from './long-context-pricing';
import {
  createRateLimitToastGate,
  createErrorNotificationGate,
  rateLimitMessage,
  RATE_LIMIT_TOAST_ID,
} from './rate-limit-toast';
import { generateMessageId } from './message-id';
import { isGlobalSiteHost } from './site-context';
import {
  videoCatalogTokenPriceData,
  videoTokenPriceItems,
  videoTokenPriceRows,
} from './video-token-pricing';

export { generateMessageId } from './message-id';

const rateLimitToastGate = createRateLimitToastGate();
const shouldNotifyError = createErrorNotificationGate();

const HTMLToastContent = ({ htmlContent }) => {
  return <div dangerouslySetInnerHTML={{ __html: htmlContent }} />;
};
export default HTMLToastContent;
function readRawStoredUser() {
  try {
    const raw = localStorage.getItem('user');
    if (!raw) return null;
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === 'object' ? parsed : null;
  } catch {
    return null;
  }
}

export function isAdmin() {
  const user = readRawStoredUser();
  return typeof user?.role === 'number' && user.role >= 10;
}

export function isRoot() {
  const user = readRawStoredUser();
  return typeof user?.role === 'number' && user.role >= 100;
}

export function getSystemName() {
  if (isBeefTVSite()) return siteBrand().name;
  let system_name = localStorage.getItem('system_name');
  if (!system_name) return 'BeefAPI';
  return system_name;
}

export function getLogo() {
  if (isBeefTVSite()) return siteBrand().logo;
  let logo = localStorage.getItem('logo');
  if (!logo) return '/logo.png';
  return logo;
}

export function getUserIdFromLocalStorage() {
  const user = readRawStoredUser();
  return user?.id ?? -1;
}

export function getFooterHTML() {
  return localStorage.getItem('footer_html');
}

export async function copy(text) {
  let okay = true;
  try {
    await navigator.clipboard.writeText(text);
  } catch (e) {
    try {
      // 构建 textarea 执行复制命令，保留多行文本格式
      const textarea = window.document.createElement('textarea');
      textarea.value = text;
      textarea.setAttribute('readonly', '');
      textarea.style.position = 'fixed';
      textarea.style.left = '-9999px';
      textarea.style.top = '-9999px';
      window.document.body.appendChild(textarea);
      textarea.select();
      window.document.execCommand('copy');
      window.document.body.removeChild(textarea);
    } catch (e) {
      okay = false;
      console.error(e);
    }
  }
  return okay;
}

// isMobile 函数已移除，请改用 useIsMobile Hook

let showErrorOptions = { autoClose: toastConstants.ERROR_TIMEOUT };
let showWarningOptions = { autoClose: toastConstants.WARNING_TIMEOUT };
let showSuccessOptions = { autoClose: toastConstants.SUCCESS_TIMEOUT };
let showInfoOptions = { autoClose: toastConstants.INFO_TIMEOUT };
let showNoticeOptions = { autoClose: false };

const isMobileScreen = window.matchMedia(
  `(max-width: ${MOBILE_BREAKPOINT - 1}px)`,
).matches;
if (isMobileScreen) {
  showErrorOptions.position = 'top-center';
  // showErrorOptions.transition = 'flip';

  showSuccessOptions.position = 'top-center';
  // showSuccessOptions.transition = 'flip';

  showInfoOptions.position = 'top-center';
  // showInfoOptions.transition = 'flip';

  showNoticeOptions.position = 'top-center';
  // showNoticeOptions.transition = 'flip';
}

export function showError(error) {
  if (!shouldNotifyError(error)) return;
  console.error(error);
  const globalSite = isGlobalSiteHost();
  const errorPrefix = globalSite ? 'Error: ' : '错误：';
  if (error.message) {
    if (error.name === 'AxiosError') {
      switch (error.response?.status) {
        case 401:
          // 清除用户状态
          expireUserSession();
          break;
        case 429:
          if (
            rateLimitToastGate.shouldShow(
              error.response?.headers?.get?.('Retry-After') ??
                error.response?.headers?.['retry-after'],
            )
          ) {
            Toast.error({
              id: RATE_LIMIT_TOAST_ID,
              content: rateLimitMessage(
                error.response?.headers?.get?.('Retry-After') ??
                  error.response?.headers?.['retry-after'],
                globalSite,
              ),
            });
          }
          break;
        case 500:
          Toast.error(
            globalSite
              ? 'Error: The server could not complete the request.'
              : '错误：服务器内部错误，请联系管理员！',
          );
          break;
        case 405:
          Toast.info(
            globalSite
              ? 'This preview does not provide that server action.'
              : '本站仅作演示之用，无服务端！',
          );
          break;
        default:
          Toast.error(errorPrefix + error.message);
      }
      return;
    }
    Toast.error(errorPrefix + error.message);
  } else {
    Toast.error(errorPrefix + error);
  }
}

export function showWarning(message) {
  Toast.warning(message);
}

export function showSuccess(message) {
  Toast.success(message);
}

export function showInfo(message) {
  Toast.info(message);
}

export function showNotice(message, isHTML = false) {
  if (isHTML) {
    toast(<HTMLToastContent htmlContent={message} />, showNoticeOptions);
  } else {
    Toast.info(message);
  }
}

export function openPage(url) {
  window.open(url);
}

export function removeTrailingSlash(url) {
  if (!url) return '';
  if (url.endsWith('/')) {
    return url.slice(0, -1);
  } else {
    return url;
  }
}

export function getTodayStartTimestamp() {
  var now = new Date();
  now.setHours(0, 0, 0, 0);
  return Math.floor(now.getTime() / 1000);
}

export function timestamp2string(timestamp) {
  let date = new Date(timestamp * 1000);
  let year = date.getFullYear().toString();
  let month = (date.getMonth() + 1).toString();
  let day = date.getDate().toString();
  let hour = date.getHours().toString();
  let minute = date.getMinutes().toString();
  let second = date.getSeconds().toString();
  if (month.length === 1) {
    month = '0' + month;
  }
  if (day.length === 1) {
    day = '0' + day;
  }
  if (hour.length === 1) {
    hour = '0' + hour;
  }
  if (minute.length === 1) {
    minute = '0' + minute;
  }
  if (second.length === 1) {
    second = '0' + second;
  }
  return (
    year + '-' + month + '-' + day + ' ' + hour + ':' + minute + ':' + second
  );
}

export function timestamp2string1(
  timestamp,
  dataExportDefaultTime = 'hour',
  showYear = false,
) {
  let date = new Date(timestamp * 1000);
  let year = date.getFullYear();
  let month = (date.getMonth() + 1).toString();
  let day = date.getDate().toString();
  let hour = date.getHours().toString();
  if (month.length === 1) {
    month = '0' + month;
  }
  if (day.length === 1) {
    day = '0' + day;
  }
  if (hour.length === 1) {
    hour = '0' + hour;
  }
  // 仅在跨年时显示年份
  let str = showYear ? year + '-' + month + '-' + day : month + '-' + day;
  if (dataExportDefaultTime === 'hour') {
    str += ' ' + hour + ':00';
  } else if (dataExportDefaultTime === 'week') {
    let nextWeek = new Date(timestamp * 1000 + 6 * 24 * 60 * 60 * 1000);
    let nextWeekYear = nextWeek.getFullYear();
    let nextMonth = (nextWeek.getMonth() + 1).toString();
    let nextDay = nextWeek.getDate().toString();
    if (nextMonth.length === 1) {
      nextMonth = '0' + nextMonth;
    }
    if (nextDay.length === 1) {
      nextDay = '0' + nextDay;
    }
    // 周视图结束日期也仅在跨年时显示年份
    let nextStr = showYear
      ? nextWeekYear + '-' + nextMonth + '-' + nextDay
      : nextMonth + '-' + nextDay;
    str += ' - ' + nextStr;
  }
  return str;
}

// 检查时间戳数组是否跨年
export function isDataCrossYear(timestamps) {
  if (!timestamps || timestamps.length === 0) return false;
  const years = new Set(
    timestamps.map((ts) => new Date(ts * 1000).getFullYear()),
  );
  return years.size > 1;
}

export function downloadTextAsFile(text, filename) {
  let blob = new Blob([text], { type: 'text/plain;charset=utf-8' });
  let url = URL.createObjectURL(blob);
  let a = document.createElement('a');
  a.href = url;
  a.download = filename;
  a.click();
}

export const verifyJSON = (str) => {
  try {
    JSON.parse(str);
  } catch (e) {
    return false;
  }
  return true;
};

export function verifyJSONPromise(value) {
  try {
    JSON.parse(value);
    return Promise.resolve();
  } catch (e) {
    return Promise.reject('不是合法的 JSON 字符串');
  }
}

export function shouldShowPrompt(id) {
  let prompt = localStorage.getItem(`prompt-${id}`);
  return !prompt;
}

export function setPromptShown(id) {
  localStorage.setItem(`prompt-${id}`, 'true');
}

/**
 * 比较两个对象的属性，找出有变化的属性，并返回包含变化属性信息的数组
 * @param {Object} oldObject - 旧对象
 * @param {Object} newObject - 新对象
 * @return {Array} 包含变化属性信息的数组，每个元素是一个对象，包含 key, oldValue 和 newValue
 */
export function compareObjects(oldObject, newObject) {
  const changedProperties = [];

  // 比较两个对象的属性
  for (const key in oldObject) {
    if (oldObject.hasOwnProperty(key) && newObject.hasOwnProperty(key)) {
      if (oldObject[key] !== newObject[key]) {
        changedProperties.push({
          key: key,
          oldValue: oldObject[key],
          newValue: newObject[key],
        });
      }
    }
  }

  return changedProperties;
}

// playground message

// 提取消息中的文本内容
export const getTextContent = (message) => {
  if (!message || !message.content) return '';

  if (Array.isArray(message.content)) {
    const textContent = message.content.find((item) => item.type === 'text');
    return textContent?.text || '';
  }
  return typeof message.content === 'string' ? message.content : '';
};

// 处理 think 标签
export const processThinkTags = (content, reasoningContent = '') => {
  if (!content || !content.includes('<think>')) {
    return { content, reasoningContent };
  }

  const thoughts = [];
  const replyParts = [];
  let lastIndex = 0;
  let match;

  THINK_TAG_REGEX.lastIndex = 0;
  while ((match = THINK_TAG_REGEX.exec(content)) !== null) {
    replyParts.push(content.substring(lastIndex, match.index));
    thoughts.push(match[1]);
    lastIndex = match.index + match[0].length;
  }
  replyParts.push(content.substring(lastIndex));

  const processedContent = replyParts
    .join('')
    .replace(/<\/?think>/g, '')
    .trim();
  const thoughtsStr = thoughts.join('\n\n---\n\n');
  const processedReasoningContent =
    reasoningContent && thoughtsStr
      ? `${reasoningContent}\n\n---\n\n${thoughtsStr}`
      : reasoningContent || thoughtsStr;

  return {
    content: processedContent,
    reasoningContent: processedReasoningContent,
  };
};

// 处理未完成的 think 标签
export const processIncompleteThinkTags = (content, reasoningContent = '') => {
  if (!content) return { content: '', reasoningContent };

  const lastOpenThinkIndex = content.lastIndexOf('<think>');
  if (lastOpenThinkIndex === -1) {
    return processThinkTags(content, reasoningContent);
  }

  const fragmentAfterLastOpen = content.substring(lastOpenThinkIndex);
  if (!fragmentAfterLastOpen.includes('</think>')) {
    const unclosedThought = fragmentAfterLastOpen
      .substring('<think>'.length)
      .trim();
    const cleanContent = content.substring(0, lastOpenThinkIndex);
    const processedReasoningContent = unclosedThought
      ? reasoningContent
        ? `${reasoningContent}\n\n---\n\n${unclosedThought}`
        : unclosedThought
      : reasoningContent;

    return processThinkTags(cleanContent, processedReasoningContent);
  }

  return processThinkTags(content, reasoningContent);
};

// Extension → fenced-code-block language hint. Same approach as the
// Codex CLI / Claude Code: read the file as text, wrap in markdown
// with a `<file name="…">` envelope so the model knows which file
// each block belongs to. The language tag is best-effort — unknown
// extensions just become a bare fence which is still readable.
const FILE_LANG_BY_EXT = {
  py: 'python',
  pyi: 'python',
  js: 'javascript',
  mjs: 'javascript',
  cjs: 'javascript',
  jsx: 'jsx',
  ts: 'typescript',
  tsx: 'tsx',
  go: 'go',
  rs: 'rust',
  java: 'java',
  kt: 'kotlin',
  swift: 'swift',
  rb: 'ruby',
  php: 'php',
  c: 'c',
  h: 'c',
  cpp: 'cpp',
  cc: 'cpp',
  hpp: 'cpp',
  cs: 'csharp',
  sh: 'bash',
  bash: 'bash',
  zsh: 'bash',
  ps1: 'powershell',
  sql: 'sql',
  md: 'markdown',
  markdown: 'markdown',
  json: 'json',
  yaml: 'yaml',
  yml: 'yaml',
  toml: 'toml',
  ini: 'ini',
  cfg: 'ini',
  xml: 'xml',
  html: 'html',
  htm: 'html',
  css: 'css',
  scss: 'scss',
  sass: 'sass',
  less: 'less',
  vue: 'vue',
  svelte: 'svelte',
  graphql: 'graphql',
  gql: 'graphql',
  proto: 'proto',
  dockerfile: 'dockerfile',
  makefile: 'makefile',
  lua: 'lua',
  r: 'r',
  scala: 'scala',
  dart: 'dart',
  ex: 'elixir',
  exs: 'elixir',
  erl: 'erlang',
  hs: 'haskell',
  ml: 'ocaml',
  zig: 'zig',
  nix: 'nix',
  env: 'bash',
  log: '',
  txt: '',
  csv: '',
};

const fenceLangForFilename = (name) => {
  if (!name) return '';
  const lower = String(name).toLowerCase();
  const dot = lower.lastIndexOf('.');
  const ext = dot >= 0 ? lower.slice(dot + 1) : lower;
  return FILE_LANG_BY_EXT[ext] ?? '';
};

// Wrap a staged text file as a fenced block envelope. Same shape Codex
// CLI emits when it inlines a file: opening `<file name=...>`, language-
// tagged fence, content, closing `</file>`. Helps the model attribute
// excerpts back to the right source when the user attaches multiple.
export const formatTextFileAttachment = ({ name, content }) => {
  const safeName = String(name || 'file').replace(/"/g, '\\"');
  const lang = fenceLangForFilename(name);
  return `<file name="${safeName}">\n\`\`\`${lang}\n${content}\n\`\`\`\n</file>`;
};

// Phase 2.7 hotfix: 把 user message 字符串里的 <file>...</file> 块切出来，
// 返 { attachments: [{name, contentLength}], displayText }。
// 让 MessageContent 渲染 user bubble 时只显示干净 typed text + 文件 chip 行，
// 不再把整个解析后的文档全文倾倒到聊天界面（owner 反馈 "体验很差"）。
// API path 不动 —— message.content 仍带完整 `<file>` block, formatMessageForAPI
// 原样上送，上游模型看到完整文件内容。
//
// 注意 message.content 形状：
//   - 纯文本 + 文件：string，含 `<file>...</file>`
//   - 文本 + 文件 + 图片：array，第一个 type:text 的 .text 含 `<file>...</file>`
// 两种都通过 getTextContent 抽 string 后调本函数。
const FILE_BLOCK_RE =
  /<file name="([^"]+)">\n```[^\n]*\n([\s\S]*?)\n```\n<\/file>/g;
export const splitAttachmentsFromText = (text) => {
  if (typeof text !== 'string' || !text) {
    return {
      attachments: [],
      displayText: text || '',
      attachmentBlocksRaw: '',
    };
  }
  const attachments = [];
  const rawBlocks = [];
  // 用 String.replace + 回调一次性收集 metadata + 拼剩余文本（保留分隔的换行）
  // 同时保留原始 `<file>` 块 raw 字符串给 edit/copy 路径用 (Phase 2.7 #1 fix).
  const displayText = text.replace(FILE_BLOCK_RE, (whole, name, body) => {
    attachments.push({ name, contentLength: body.length });
    rawBlocks.push(whole);
    return ''; // strip 块本身
  });
  // 折叠 strip 后留下的多余 blank line（如 `\n\n\n\n` → `\n\n`）
  const trimmedDisplay = displayText
    .replace(/\n{3,}/g, '\n\n')
    .replace(/^\s+|\s+$/g, '');
  return {
    attachments,
    displayText: trimmedDisplay,
    attachmentBlocksRaw: rawBlocks.join('\n\n'),
  };
};

// Phase 2.7 #1 fix: 把用户编辑后的 typed text 跟原始保留的 file 块拼回
// message.content shape。edit 流程 textarea 只 expose 干净 typed text 给用户改;
// save 时调本函数把 file prefix 原样恢复, 让 API 路径继续看到完整文档。
export const recombineWithAttachmentBlocks = (
  newDisplayText,
  attachmentBlocksRaw,
) => {
  const text = (newDisplayText || '').trim();
  const blocks = (attachmentBlocksRaw || '').trim();
  if (!blocks) return text;
  if (!text) return blocks;
  return `${blocks}\n\n${text}`;
};

// 构建消息内容（包含图片 + 文本文件附件）
export const buildMessageContent = (
  textContent,
  imageUrls = [],
  imageEnabled = false,
  textFiles = [],
) => {
  // Prepend staged text files to the user's typed text, so the model
  // sees the attachments first and the question / instruction after.
  // Matches Codex CLI behaviour — there is no separate "file" content
  // block, files are just text in the user message.
  const stagedFiles = Array.isArray(textFiles)
    ? textFiles.filter((f) => f && f.content)
    : [];
  let finalText = textContent || '';
  if (stagedFiles.length > 0) {
    const attachments = stagedFiles.map(formatTextFileAttachment).join('\n\n');
    finalText = finalText ? `${attachments}\n\n${finalText}` : attachments;
  }

  if (!finalText && (!imageUrls || imageUrls.length === 0)) {
    return '';
  }

  const validImageUrls = imageUrls.filter((url) => url && url.trim() !== '');

  if (imageEnabled && validImageUrls.length > 0) {
    return [
      { type: 'text', text: finalText },
      ...validImageUrls.map((url) => ({
        type: 'image_url',
        image_url: { url: url.trim() },
      })),
    ];
  }

  return finalText;
};

// 创建新消息
export const createMessage = (role, content, options = {}) => ({
  role,
  content,
  createAt: Date.now(),
  id: generateMessageId(),
  ...options,
});

// 创建加载中的助手消息
export const createLoadingAssistantMessage = () =>
  createMessage(MESSAGE_ROLES.ASSISTANT, '', {
    reasoningContent: '',
    isReasoningExpanded: true,
    isThinkingComplete: false,
    hasAutoCollapsed: false,
    status: 'loading',
  });

// 检查消息是否包含图片
export const hasImageContent = (message) => {
  return (
    message &&
    Array.isArray(message.content) &&
    message.content.some((item) => item.type === 'image_url')
  );
};

// 格式化消息用于API请求。
// 注意：tool_calls (assistant 触发的 function call) + tool_call_id (tool result
// 关联回 tool_call) 必须透传，否则 follow-up turn 上游模型看不到自己上一轮调了
// 啥工具，会出 "tool result without preceding tool_call" 之类错误。
// Phase 2.5 web_search tool loop 依赖此。
export const formatMessageForAPI = (message) => {
  if (!message) return null;

  const out = {
    role: message.role,
    content: message.content,
  };
  if (Array.isArray(message.tool_calls) && message.tool_calls.length > 0) {
    out.tool_calls = message.tool_calls;
  }
  if (message.tool_call_id) {
    out.tool_call_id = message.tool_call_id;
  }
  return out;
};

// 验证消息是否有效。tool role message 可能 content 是空字符串（tool result
// 序列化失败时 fallback），允许通过。assistant tool_calls turn 也可能 content==''
// 但 tool_calls 非空 —— 这种情况 isValidMessage 仍判 true（content==='' OK）。
export const isValidMessage = (message) => {
  return message && message.role && (message.content || message.content === '');
};

// 获取最后一条用户消息
export const getLastUserMessage = (messages) => {
  if (!Array.isArray(messages)) return null;

  for (let i = messages.length - 1; i >= 0; i--) {
    if (messages[i].role === MESSAGE_ROLES.USER) {
      return messages[i];
    }
  }
  return null;
};

// 获取最后一条助手消息
export const getLastAssistantMessage = (messages) => {
  if (!Array.isArray(messages)) return null;

  for (let i = messages.length - 1; i >= 0; i--) {
    if (messages[i].role === MESSAGE_ROLES.ASSISTANT) {
      return messages[i];
    }
  }
  return null;
};

// 计算相对时间（几天前、几小时前等）
export const getRelativeTime = (publishDate) => {
  if (!publishDate) return '';

  const now = new Date();
  const pubDate = new Date(publishDate);

  // 如果日期无效，返回原始字符串
  if (isNaN(pubDate.getTime())) return publishDate;

  const diffMs = now.getTime() - pubDate.getTime();
  const diffSeconds = Math.floor(diffMs / 1000);
  const diffMinutes = Math.floor(diffSeconds / 60);
  const diffHours = Math.floor(diffMinutes / 60);
  const diffDays = Math.floor(diffHours / 24);
  const diffWeeks = Math.floor(diffDays / 7);
  const diffMonths = Math.floor(diffDays / 30);
  const diffYears = Math.floor(diffDays / 365);

  // 如果是未来时间，显示具体日期
  if (diffMs < 0) {
    return formatDateString(pubDate);
  }

  // 根据时间差返回相应的描述
  if (diffSeconds < 60) {
    return '刚刚';
  } else if (diffMinutes < 60) {
    return `${diffMinutes} 分钟前`;
  } else if (diffHours < 24) {
    return `${diffHours} 小时前`;
  } else if (diffDays < 7) {
    return `${diffDays} 天前`;
  } else if (diffWeeks < 4) {
    return `${diffWeeks} 周前`;
  } else if (diffMonths < 12) {
    return `${diffMonths} 个月前`;
  } else if (diffYears < 2) {
    return '1 年前';
  } else {
    // 超过2年显示具体日期
    return formatDateString(pubDate);
  }
};

// 格式化日期字符串
export const formatDateString = (date) => {
  const year = date.getFullYear();
  const month = String(date.getMonth() + 1).padStart(2, '0');
  const day = String(date.getDate()).padStart(2, '0');
  return `${year}-${month}-${day}`;
};

// 格式化日期时间字符串（包含时间）
export const formatDateTimeString = (date) => {
  const year = date.getFullYear();
  const month = String(date.getMonth() + 1).padStart(2, '0');
  const day = String(date.getDate()).padStart(2, '0');
  const hours = String(date.getHours()).padStart(2, '0');
  const minutes = String(date.getMinutes()).padStart(2, '0');
  return `${year}-${month}-${day} ${hours}:${minutes}`;
};

function readTableCompactModes() {
  try {
    const json = localStorage.getItem(TABLE_COMPACT_MODES_KEY);
    return json ? JSON.parse(json) : {};
  } catch {
    return {};
  }
}

function writeTableCompactModes(modes) {
  try {
    localStorage.setItem(TABLE_COMPACT_MODES_KEY, JSON.stringify(modes));
  } catch {
    // ignore
  }
}

export function getTableCompactMode(tableKey = 'global') {
  const modes = readTableCompactModes();
  return !!modes[tableKey];
}

export function setTableCompactMode(compact, tableKey = 'global') {
  const modes = readTableCompactModes();
  modes[tableKey] = compact;
  writeTableCompactModes(modes);
}

// -------------------------------
// Select 组件统一过滤逻辑
// 使用方式： <Select filter={selectFilter} ... />
// 统一的 Select 搜索过滤逻辑 -- 支持同时匹配 option.value 与 option.label
export const selectFilter = (input, option) => {
  if (!input) return true;

  const keyword = input.trim().toLowerCase();
  const valueText = (option?.value ?? '').toString().toLowerCase();
  const labelText = (option?.label ?? '').toString().toLowerCase();

  return valueText.includes(keyword) || labelText.includes(keyword);
};

// -------------------------------
// 模型定价计算工具函数
export const calculateModelPrice = ({
  record,
  selectedGroup,
  groupRatio,
  candidateGroups,
  tokenUnit,
  displayPrice,
  currency,
  quotaDisplayType = 'USD',
  precision = 4,
}) => {
  // 1. 选择实际使用的分组
  const { usedGroup, usedGroupRatio } = pickModelPricingGroup({
    selectedGroup,
    groupRatio,
    candidateGroups,
    enableGroups: record.enable_groups,
  });

  const catalogTokenPrices = videoCatalogTokenPriceData(
    record,
    usedGroup,
    tokenUnit,
    precision,
  );
  if (catalogTokenPrices) return catalogTokenPrices;
  const meteredRows = meteredVideoPriceRows(
    record,
    usedGroupRatio,
    displayPrice,
  );
  if (meteredRows)
    return {
      videoSecondPrices: meteredRows,
      meteredVideo: true,
      isPerToken: false,
      isPerSecond: true,
      usedGroup,
      usedGroupRatio,
    };
  const secondPrices = videoSecondPriceRows(record, usedGroup);
  if (secondPrices) {
    return {
      videoSecondPrices: secondPrices,
      isPerToken: false,
      isPerSecond: true,
      usedGroup,
      usedGroupRatio: 1,
    };
  }
  // 2. 根据计费类型计算价格
  if (record.quota_type === 0) {
    // 按量计费
    const isTokensDisplay = quotaDisplayType === 'TOKENS';
    const inputRatioPriceUSD = record.model_ratio * 2 * usedGroupRatio;
    const unitDivisor = tokenUnit === 'K' ? 1000 : 1;
    const unitLabel = tokenUnit === 'K' ? 'K' : 'M';
    const hasRatioValue = (value) =>
      value !== undefined &&
      value !== null &&
      value !== '' &&
      Number.isFinite(Number(value));

    const formatRatio = (value) =>
      hasRatioValue(value) ? Number(Number(value).toFixed(6)) : null;
    const tier = longContextTierOf(record);

    if (isTokensDisplay) {
      return {
        inputRatio: formatRatio(record.model_ratio),
        completionRatio: formatRatio(record.completion_ratio),
        cacheRatio: formatRatio(record.cache_ratio),
        createCacheRatio: formatRatio(record.create_cache_ratio),
        imageRatio: formatRatio(record.image_ratio),
        audioInputRatio: formatRatio(record.audio_ratio),
        audioOutputRatio: formatRatio(record.audio_completion_ratio),
        longContext: tier
          ? {
              thresholdLabel: formatContextThreshold(tier.threshold_tokens),
              inputRatio: formatRatio(tier.input_ratio),
              outputRatio: formatRatio(tier.output_ratio),
              cacheRatio: formatRatio(tier.cache_ratio),
            }
          : null,
        isPerToken: true,
        isTokensDisplay: true,
        usedGroup,
        usedGroupRatio,
      };
    }

    let symbol = '$';
    if (currency === 'CNY') {
      symbol = '¥';
    } else if (currency === 'CUSTOM') {
      try {
        const statusStr = localStorage.getItem('status');
        if (statusStr) {
          const s = JSON.parse(statusStr);
          symbol = s?.custom_currency_symbol || '¤';
        } else {
          symbol = '¤';
        }
      } catch (e) {
        symbol = '¤';
      }
    }

    const formatTokenPrice = (priceUSD) => {
      const rawDisplayPrice = displayPrice(priceUSD);
      const numericPrice =
        parseFloat(rawDisplayPrice.replace(/[^0-9.]/g, '')) / unitDivisor;
      return `${symbol}${numericPrice.toFixed(precision)}`;
    };

    const inputPrice = formatTokenPrice(inputRatioPriceUSD);
    const audioInputPrice = hasRatioValue(record.audio_ratio)
      ? formatTokenPrice(inputRatioPriceUSD * Number(record.audio_ratio))
      : null;

    return {
      inputPrice,
      videoTokenRates: videoTokenPriceRows(record, inputRatioPriceUSD, Number),
      videoTokenPrices: videoTokenPriceRows(
        record,
        inputRatioPriceUSD,
        // Seedance video ratios are CNY rates, as in the existing seconds table.
        (price) => `¥${(price / unitDivisor).toFixed(precision)}`,
      ),
      completionPrice: formatTokenPrice(
        inputRatioPriceUSD * Number(record.completion_ratio),
      ),
      cachePrice: hasRatioValue(record.cache_ratio)
        ? formatTokenPrice(inputRatioPriceUSD * Number(record.cache_ratio))
        : null,
      createCachePrice: hasRatioValue(record.create_cache_ratio)
        ? formatTokenPrice(
            inputRatioPriceUSD * Number(record.create_cache_ratio),
          )
        : null,
      imagePrice: hasRatioValue(record.image_ratio)
        ? formatTokenPrice(inputRatioPriceUSD * Number(record.image_ratio))
        : null,
      audioInputPrice,
      audioOutputPrice:
        audioInputPrice && hasRatioValue(record.audio_completion_ratio)
          ? formatTokenPrice(
              inputRatioPriceUSD *
                Number(record.audio_ratio) *
                Number(record.audio_completion_ratio),
            )
          : null,
      longContext: tier
        ? {
            thresholdLabel: formatContextThreshold(tier.threshold_tokens),
            inputPrice: formatTokenPrice(
              inputRatioPriceUSD * Number(tier.input_ratio),
            ),
            completionPrice: formatTokenPrice(
              inputRatioPriceUSD *
                Number(record.completion_ratio) *
                Number(tier.output_ratio),
            ),
            cachePrice: hasRatioValue(record.cache_ratio)
              ? formatTokenPrice(
                  inputRatioPriceUSD *
                    Number(record.cache_ratio) *
                    Number(tier.cache_ratio),
                )
              : null,
            createCachePrice: hasRatioValue(record.create_cache_ratio)
              ? formatTokenPrice(
                  inputRatioPriceUSD *
                    Number(record.create_cache_ratio) *
                    Number(tier.cache_ratio),
                )
              : null,
          }
        : null,
      unitLabel,
      isPerToken: true,
      isTokensDisplay: false,
      usedGroup,
      usedGroupRatio,
    };
  }

  if (record.quota_type === 1) {
    // 按次计费
    const priceUSD = parseFloat(record.model_price) * usedGroupRatio;
    const displayVal = displayPrice(priceUSD);

    return {
      price: displayVal,
      isPerToken: false,
      isTokensDisplay: false,
      usedGroup,
      usedGroupRatio,
    };
  }

  // 未知计费类型，返回占位信息
  return {
    price: '-',
    isPerToken: false,
    isTokensDisplay: false,
    usedGroup,
    usedGroupRatio,
  };
};

export const getModelPriceItems = (priceData, t, quotaDisplayType = 'USD') => {
  if (priceData?.meteredVideo)
    return priceData.videoSecondPrices.map((row) => ({
      key: row.resolution,
      label: row.resolution,
      value: row.outputPrice,
      suffix: t('每秒'),
    }));
  if (priceData?.videoSecondPrices?.length) {
    return priceData.videoSecondPrices.flatMap((row) => [
      {
        key: `${row.resolution}-output`,
        label: `${row.resolution} ${t('不含视频输入')}`,
        value: row.outputPrice,
        suffix: t('每秒'),
      },
      {
        key: `${row.resolution}-video-output`,
        label: `${row.resolution} ${t('含视频输入')}`,
        value: row.videoOutputPrice,
        suffix: t('每秒'),
      },
    ]);
  }
  if (priceData?.videoTokenPrices?.length) {
    return videoTokenPriceItems(priceData, t);
  }
  if (priceData.isPerToken) {
    if (quotaDisplayType === 'TOKENS' || priceData.isTokensDisplay) {
      return [
        {
          key: 'input-ratio',
          label: t('输入倍率'),
          value: priceData.inputRatio,
          suffix: 'x',
        },
        {
          key: 'completion-ratio',
          label: t('补全倍率'),
          value: priceData.completionRatio,
          suffix: 'x',
        },
        {
          key: 'cache-ratio',
          label: t('缓存读取倍率'),
          value: priceData.cacheRatio,
          suffix: 'x',
        },
        {
          key: 'create-cache-ratio',
          label: t('缓存创建倍率'),
          value: priceData.createCacheRatio,
          suffix: 'x',
        },
        {
          key: 'image-ratio',
          label: t('图片输入倍率'),
          value: priceData.imageRatio,
          suffix: 'x',
        },
        {
          key: 'audio-input-ratio',
          label: t('音频输入倍率'),
          value: priceData.audioInputRatio,
          suffix: 'x',
        },
        {
          key: 'audio-output-ratio',
          label: t('音频补全倍率'),
          value: priceData.audioOutputRatio,
          suffix: 'x',
        },
        ...longContextPriceItems(priceData.longContext, t, 'x'),
      ].filter(
        (item) =>
          item.value !== null && item.value !== undefined && item.value !== '',
      );
    }

    const unitSuffix = ` / 1${priceData.unitLabel} Tokens`;
    return [
      {
        key: 'input',
        label: t('输入价格'),
        value: priceData.inputPrice,
        suffix: unitSuffix,
      },
      {
        key: 'completion',
        label: t('补全价格'),
        value: priceData.completionPrice,
        suffix: unitSuffix,
      },
      {
        key: 'cache',
        label: t('缓存读取价格'),
        value: priceData.cachePrice,
        suffix: unitSuffix,
      },
      {
        key: 'create-cache',
        label: t('缓存创建价格'),
        value: priceData.createCachePrice,
        suffix: unitSuffix,
      },
      {
        key: 'image',
        label: t('图片输入价格'),
        value: priceData.imagePrice,
        suffix: unitSuffix,
      },
      {
        key: 'audio-input',
        label: t('音频输入价格'),
        value: priceData.audioInputPrice,
        suffix: unitSuffix,
      },
      {
        key: 'audio-output',
        label: t('音频补全价格'),
        value: priceData.audioOutputPrice,
        suffix: unitSuffix,
      },
      ...longContextPriceItems(priceData.longContext, t, unitSuffix),
    ].filter(
      (item) =>
        item.value !== null && item.value !== undefined && item.value !== '',
    );
  }

  return [
    {
      key: 'fixed',
      label: t('模型价格'),
      value: priceData.price,
      suffix: ` / ${t('次')}`,
    },
  ].filter(
    (item) =>
      item.value !== null && item.value !== undefined && item.value !== '',
  );
};

// 格式化价格信息（用于卡片视图）
export const formatPriceInfo = (priceData, t, quotaDisplayType = 'USD') => {
  const items = getModelPriceItems(priceData, t, quotaDisplayType);
  return (
    <>
      {items.map((item) => (
        <span key={item.key} style={{ color: 'var(--semi-color-text-1)' }}>
          {item.label} {item.value}
          {item.suffix}
        </span>
      ))}
    </>
  );
};

// -------------------------------
// CardPro 分页配置函数
// 用于创建 CardPro 的 paginationArea 配置
export const createCardProPagination = ({
  currentPage,
  pageSize,
  total,
  onPageChange,
  onPageSizeChange,
  isMobile = false,
  pageSizeOpts = [10, 20, 50, 100],
  showSizeChanger = true,
  t = (key) => key,
}) => {
  if (!total || total <= 0) return null;

  const start = (currentPage - 1) * pageSize + 1;
  const end = Math.min(currentPage * pageSize, total);
  const totalText = `${t('显示第')} ${start} ${t('条 - 第')} ${end} ${t('条，共')} ${total} ${t('条')}`;

  return (
    <>
      {/* 桌面端左侧总数信息 */}
      {!isMobile && (
        <span
          className='text-sm select-none'
          style={{ color: 'var(--semi-color-text-2)' }}
        >
          {totalText}
        </span>
      )}

      {/* 右侧分页控件 */}
      <Pagination
        currentPage={currentPage}
        pageSize={pageSize}
        total={total}
        pageSizeOpts={pageSizeOpts}
        showSizeChanger={showSizeChanger}
        onPageSizeChange={onPageSizeChange}
        onPageChange={onPageChange}
        size={isMobile ? 'small' : 'default'}
        showQuickJumper={isMobile}
        showTotal
      />
    </>
  );
};

// 模型定价筛选条件默认值
const DEFAULT_PRICING_FILTERS = {
  search: '',
  showWithRecharge: false,
  currency: 'USD',
  showRatio: false,
  viewMode: 'card',
  tokenUnit: 'M',
  filterGroup: 'all',
  filterQuotaType: 'all',
  filterEndpointType: 'all',
  filterVendor: 'all',
  filterTag: 'all',
  currentPage: 1,
};

// 重置模型定价筛选条件
export const resetPricingFilters = ({
  handleChange,
  setShowWithRecharge,
  setCurrency,
  setShowRatio,
  setViewMode,
  setFilterGroup,
  setFilterQuotaType,
  setFilterEndpointType,
  setFilterVendor,
  setFilterTag,
  setCurrentPage,
  setTokenUnit,
}) => {
  handleChange?.(DEFAULT_PRICING_FILTERS.search);
  setShowWithRecharge?.(DEFAULT_PRICING_FILTERS.showWithRecharge);
  setCurrency?.(DEFAULT_PRICING_FILTERS.currency);
  setShowRatio?.(DEFAULT_PRICING_FILTERS.showRatio);
  setViewMode?.(DEFAULT_PRICING_FILTERS.viewMode);
  setTokenUnit?.(DEFAULT_PRICING_FILTERS.tokenUnit);
  setFilterGroup?.(DEFAULT_PRICING_FILTERS.filterGroup);
  setFilterQuotaType?.(DEFAULT_PRICING_FILTERS.filterQuotaType);
  setFilterEndpointType?.(DEFAULT_PRICING_FILTERS.filterEndpointType);
  setFilterVendor?.(DEFAULT_PRICING_FILTERS.filterVendor);
  setFilterTag?.(DEFAULT_PRICING_FILTERS.filterTag);
  setCurrentPage?.(DEFAULT_PRICING_FILTERS.currentPage);
};

// 判断是否为图像生成模型（路由到 /v1/images/generations）
export const isImageGenerationModel = (modelName) => {
  if (!modelName) return false;
  const name = modelName.toLowerCase();
  return (
    name === 'remove-bg' ||
    name.includes('upscaler') ||
    name.includes('dall-e') ||
    name.includes('gpt-image') ||
    name.includes('flux') ||
    name.includes('stable-diffusion') ||
    name.startsWith('sd-') ||
    name.includes('imagen-4') ||
    name.includes('image-preview') ||
    name.includes('flash-image') ||
    name.includes('nano-banana') ||
    name.includes('cogview') ||
    name.includes('wanx') ||
    name.includes('jimeng') ||
    name.includes('kolors') ||
    name.includes('hunyuan-dit')
  );
};
