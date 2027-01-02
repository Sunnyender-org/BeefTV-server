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

export const TASK_USAGE_PENDING = 'pending';

// An unresolved submission returns its reservation at this instant. Showing the
// clock time is what stops "pending settlement" from looking open-ended.
export const formatReconcileDeadline = (value) => {
  const seconds = Number(value);
  if (!Number.isFinite(seconds) || seconds <= 0) return '';
  const at = new Date(seconds * 1000);
  const pad = (n) => String(n).padStart(2, '0');
  return `${pad(at.getHours())}:${pad(at.getMinutes())}`;
};
export const TASK_USAGE_COMPLETED = 'completed';
export const TASK_USAGE_FAILED = 'failed';

export const taskLogModelName = (record) => {
  const named = String(record?.model_name || '').trim();
  if (named) return named;
  const props = record?.properties;
  if (props && typeof props === 'object') {
    return String(
      props.origin_model_name || props.OriginModelName || '',
    ).trim();
  }
  return '';
};

export const taskLogDurationSeconds = (record) => {
  const submit = Number(record?.submit_time || 0);
  const finish = Number(record?.finish_time || 0);
  if (!submit || !finish || finish < submit) return null;
  return finish - submit;
};

const QUEUED_TASK_STATUSES = new Set([
  'QUEUED',
  'SUBMITTED',
  'SUBMITTING',
  'NOT_START',
]);

export const formatTaskDuration = (seconds, { en = false } = {}) => {
  const total = Math.max(0, Math.floor(Number(seconds)));
  if (!Number.isFinite(total)) return '';
  if (en) {
    if (total < 60) return `${total}s`;
    const pad = (n) => String(n).padStart(2, '0');
    const minutes = Math.floor(total / 60);
    if (minutes < 60) return `${minutes}m ${pad(total % 60)}s`;
    return `${Math.floor(minutes / 60)}h ${pad(minutes % 60)}m`;
  }
  if (total < 60) return `${total}秒`;
  const pad = (n) => String(n).padStart(2, '0');
  const minutes = Math.floor(total / 60);
  if (minutes < 60) return `${minutes}分${pad(total % 60)}秒`;
  return `${Math.floor(minutes / 60)}时${pad(minutes % 60)}分`;
};

export const taskLogTimingBreakdown = (
  record,
  nowUnix = Math.floor(Date.now() / 1000),
) => {
  const submit = Number(record?.submit_time || 0);
  const start = Number(record?.start_time || 0);
  const finish = Number(record?.finish_time || 0);
  const status = String(record?.status || '');
  const isQueued = QUEUED_TASK_STATUSES.has(status);
  const inFlight = isTaskInFlight(record);
  const now = Number(nowUnix || 0);

  let totalSeconds = null;
  if (submit > 0 && finish >= submit) {
    totalSeconds = finish - submit;
  } else if (inFlight && submit > 0 && now >= submit) {
    totalSeconds = now - submit;
  }

  let queueSeconds = null;
  if (submit > 0 && start > submit && (finish === 0 || start <= finish)) {
    queueSeconds = start - submit;
  } else if (isQueued && submit > 0 && now >= submit) {
    queueSeconds = now - submit;
  }

  let runSeconds = null;
  if (start > 0 && finish >= start) {
    runSeconds = finish - start;
  } else if (status === 'IN_PROGRESS' && start > 0 && now >= start) {
    runSeconds = now - start;
  }

  return {
    totalSeconds,
    queueSeconds,
    runSeconds,
    isQueued,
    isInFlight: inFlight,
  };
};

export const isTaskInFlight = (record) => {
  const status = String(record?.status || '');
  return status !== 'SUCCESS' && status !== 'FAILURE';
};

const asQuota = (value, fallback = 0) => {
  const n = Number(value);
  return Number.isFinite(n) ? n : fallback;
};

export const taskLogUsageFromRecord = (record) => {
  const state = record?.usage_state;
  if (
    state === TASK_USAGE_PENDING ||
    state === TASK_USAGE_COMPLETED ||
    state === TASK_USAGE_FAILED
  ) {
    const reserved = asQuota(record?.reserved_quota, asQuota(record?.quota));
    const charged = asQuota(record?.charged_quota, asQuota(record?.quota));
    const adjustment = Number.isFinite(Number(record?.adjustment_quota))
      ? Number(record.adjustment_quota)
      : charged - reserved;
    return { state, reserved, charged, adjustment };
  }

  const quota = asQuota(record?.quota);
  if (record?.status === 'FAILURE') {
    return {
      state: quota === 0 ? TASK_USAGE_FAILED : TASK_USAGE_PENDING,
      reserved: quota,
      charged: 0,
      adjustment: -quota,
    };
  }
  if (record?.status === 'SUCCESS') {
    return {
      state: TASK_USAGE_COMPLETED,
      reserved: quota,
      charged: quota,
      adjustment: 0,
    };
  }
  return {
    state: TASK_USAGE_PENDING,
    reserved: quota,
    charged: quota,
    adjustment: 0,
  };
};

const label = (t, key) => (typeof t === 'function' ? t(key) : key);

export const buildTaskLogTimingItems = (
  record,
  { t, nowUnix, en = false } = {},
) => {
  const timing = taskLogTimingBreakdown(record, nowUnix);
  const items = [];
  if (timing.totalSeconds != null) {
    items.push({
      key: label(
        t,
        timing.isInFlight ? (timing.isQueued ? '已排队' : '已用时') : '总用时',
      ),
      value: formatTaskDuration(timing.totalSeconds, { en }),
    });
  }
  if (!timing.isQueued && timing.queueSeconds != null && timing.queueSeconds > 0) {
    items.push({
      key: label(t, '排队时长'),
      value: formatTaskDuration(timing.queueSeconds, { en }),
    });
  }
  if (timing.runSeconds != null && timing.queueSeconds != null && timing.queueSeconds > 0) {
    items.push({
      key: label(t, '执行时长'),
      value: formatTaskDuration(timing.runSeconds, { en }),
    });
  }
  return items;
};

export const buildTaskLogExpandItems = ({
  record,
  formatQuota,
  t,
  isAdminUser = false,
} = {}) => {
  const usage = taskLogUsageFromRecord(record);
  const money = (n) =>
    typeof formatQuota === 'function' ? formatQuota(n) : String(n);
  const taskId = String(record?.task_id || '').trim();
  const official = String(record?.official_task_id || '').trim();
  const platform = String(record?.platform || '').trim();
  const items = [];

  if (taskId) {
    items.push({ key: label(t, '任务ID'), value: taskId });
  }
  if (isAdminUser) {
    items.push({
      key: label(t, '官方任务号'),
      value:
        official ||
        (taskId.startsWith('task_') ? label(t, '官方编号尚未写入') : '-'),
    });
  }
  if (platform) {
    items.push({ key: label(t, '平台'), value: platform });
  }
  items.push(...buildTaskLogTimingItems(record, { t }));

  const secondBilling = videoSecondBillingLabel(
    record?.video_second_billing,
    t,
    {
      chargedQuota: usage.charged,
      usageState: usage.state,
    },
  );
  if (secondBilling)
    items.push({ key: label(t, '计费方式'), value: secondBilling });
  items.push({ key: label(t, '预扣'), value: money(usage.reserved) });

  if (usage.state !== TASK_USAGE_PENDING) {
    if (usage.adjustment !== 0) {
      items.push({
        key: usage.adjustment > 0 ? label(t, '补扣') : label(t, '退回'),
        value: money(Math.abs(usage.adjustment)),
      });
    }
    items.push({
      key: label(t, '最终费用'),
      value:
        usage.state === TASK_USAGE_FAILED
          ? label(t, '已退回')
          : money(usage.charged),
    });
  }

  const reason = String(record?.fail_reason || '').trim();
  if (reason) {
    items.push({ key: label(t, '失败原因'), value: reason });
  }
  return items;
};

const MEDIA_PROCESSING_MODEL_LABELS = {
  'video-subtitle-erase': '字幕擦除',
  'video-subtitle-erase-mega': '字幕擦除',
  'video-watermark-erase': '水印擦除',
  'video-privacy-protect': '隐私打码',
  'tencent-video-enhance-real': '画质增强',
  'tencent-video-enhance-anime': '画质增强',
  'tencent-video-enhance-seedance2': '画质增强',
  'tencent-video-restore': '画质修复',
  'video-depth-anything-small-beeftv': '视频深度动作捕捉',
};

const VIDEO_TYPE_LABELS = {
  text2video: '文生视频',
  image2video: '图生视频',
  textGenerate: '文生视频',
  firstTailGenerate: '首尾生视频',
  referenceGenerate: '参考生视频',
  remixGenerate: '视频Remix',
  generate: '生成视频',
  upscale_video: '视频超分',
  subtitle_erase: '视频擦除',
  watermark_erase: '水印擦除',
  privacy_protect: '隐私打码',
  video_enhance: '画质增强',
  video_restore: '画质修复',
  depth_capture: '视频深度动作捕捉',
  video_edit: '视频局部精修',
};

// Platforms whose results are images, whatever the operation is named. A failed
// row has no result_media_type, so the platform decides.
const IMAGE_TASK_PLATFORMS = ['online_image', 'sync_image'];

const MEDIA_PROCESSING_MODEL_LABELS_EN = {
  'video-subtitle-erase': 'Subtitle erase',
  'video-subtitle-erase-mega': 'Subtitle erase',
  'video-watermark-erase': 'Watermark erase',
  'video-privacy-protect': 'Privacy blur',
  'tencent-video-enhance-real': 'Video enhancement',
  'tencent-video-enhance-anime': 'Video enhancement',
  'tencent-video-enhance-seedance2': 'Video enhancement',
  'tencent-video-restore': 'Video restoration',
  'video-depth-anything-small-beeftv': 'Depth motion capture',
};

const VIDEO_TYPE_LABELS_EN = {
  text2video: 'Text to video',
  image2video: 'Image to video',
  textGenerate: 'Text to video',
  firstTailGenerate: 'First & last frame video',
  referenceGenerate: 'Reference to video',
  remixGenerate: 'Video remix',
  generate: 'Video generation',
  upscale_video: 'Video upscale',
  subtitle_erase: 'Subtitle erase',
  watermark_erase: 'Watermark erase',
  privacy_protect: 'Privacy blur',
  video_enhance: 'Video enhancement',
  video_restore: 'Video restoration',
  depth_capture: 'Depth motion capture',
  video_edit: 'Video edit',
};

const mediaProcessingModelLabel = (record, options = {}) => {
  const key = String(record?.model_name || record?.model || '')
    .trim()
    .toLowerCase();
  return options?.en
    ? MEDIA_PROCESSING_MODEL_LABELS_EN[key] || ''
    : MEDIA_PROCESSING_MODEL_LABELS[key] || '';
};

export const taskLogIsVideo = (record) => {
  if (record?.result_media_type) return record.result_media_type === 'video';
  if (
    IMAGE_TASK_PLATFORMS.includes(record?.platform) ||
    record?.platform === 'presentation' ||
    record?.platform === 'managed_audio'
  )
    return false;
  if (mediaProcessingModelLabel(record)) return true;
  return (
    typeof VIDEO_TYPE_LABELS[record?.operation || record?.action] === 'string'
  );
};

// Operations belong to the online product; action remains the legacy relay field.
export const taskLogTypeLabel = (record, options = {}) => {
  const en = Boolean(options?.en);
  const mediaLabel = mediaProcessingModelLabel(record, options);
  if (mediaLabel) return mediaLabel;
  const operation = record?.operation || record?.action;
  if (operation === 'upscale_image') return en ? 'Image upscale' : '图像超分';
  if (operation === 'upscale_video') return en ? 'Video upscale' : '视频超分';
  if (operation === 'subtitle_erase') return en ? 'Subtitle erase' : '视频擦除';
  if (operation === 'watermark_erase') return en ? 'Watermark erase' : '水印擦除';
  if (operation === 'privacy_protect') return en ? 'Privacy blur' : '隐私打码';
  if (operation === 'video_enhance') return en ? 'Video enhancement' : '画质增强';
  if (operation === 'video_restore') return en ? 'Video restoration' : '画质修复';
  if (operation === 'depth_capture') return en ? 'Depth motion capture' : '视频深度动作捕捉';
  if (operation === 'video_edit') return en ? 'Video edit' : '视频局部精修';
  if (operation === 'audio_synthesize') return en ? 'Speech synthesis' : '语音合成';
  if (operation === 'audio_generate') return en ? 'Music generation' : '生成音乐';
  if (
    record?.result_media_type === 'image' ||
    IMAGE_TASK_PLATFORMS.includes(record?.platform)
  ) {
    return operation === 'edit'
      ? (en ? 'Image edit' : '编辑图片')
      : (en ? 'Image generation' : '生成图片');
  }
  if (record?.platform === 'presentation') return en ? 'Slides generation' : '生成 PPT';
  const labels = en
    ? { MUSIC: 'Music generation', LYRICS: 'Lyrics generation', ...VIDEO_TYPE_LABELS_EN }
    : { MUSIC: '生成音乐', LYRICS: '生成歌词', ...VIDEO_TYPE_LABELS };
  const label = Object.hasOwn(labels, operation) ? labels[operation] : undefined;
  return typeof label === 'string' ? label : (en ? 'Unknown' : '未知');
};

const MANAGED_MEDIA_ORIGINS = [
  'https://beeftv.app',
  'https://www.beeftv.app',
  'https://beeftv.cn',
  'https://www.beeftv.cn',
  'https://enterprise.beefapi.com',
  'https://beefapi.com',
  'https://global.beefapi.com',
];

export const taskLogResultUrl = (record) => {
  if (record?.status !== 'SUCCESS') return '';
  if (record?.result_status && record.result_status !== 'ready') return '';
  const url = String(record?.result_url || '').trim();
  // Managed media still contains the shared service's historical origin.
  // Use this site's signed session when opening a result in another tab.
  try {
    const parsed = new URL(url, 'https://beeftv.app');
    if (
      MANAGED_MEDIA_ORIGINS.includes(parsed.origin) &&
      !parsed.username && !parsed.password &&
      /^\/v1\/videos\/[A-Za-z0-9_-]+\/content$/.test(parsed.pathname) &&
      (url.startsWith('/') && !url.startsWith('//') || /^https:\/\//.test(url))
    ) return parsed.pathname + parsed.search + parsed.hash;
  } catch { /* Other results retain the existing URL validation below. */ }
  return /^https?:\/\//.test(url) ||
    /^\/api\/artifacts\/[A-Za-z0-9_-]+\/download$/.test(url)
    ? url
    : '';
};

export const taskLogResultLabel = (record, options = {}) => {
  const en = Boolean(options?.en);
  if (record?.result_status === 'deleted') return en ? 'Deleted' : '作品已删除';
  if (record?.result_status === 'ready') return en ? 'Saved' : '作品已保存';
  if (record?.result_status === 'uploading') return en ? 'Saving…' : '作品保存中';
  if (record?.result_status === 'failed') return en ? 'Save failed' : '作品保存失败';
  return en ? '—' : '无';
};

const DEFAULT_QUOTA_PER_UNIT = 500000;
const resolveQuotaPerUnit = (explicit) => {
  const numeric = Number(explicit);
  if (Number.isFinite(numeric) && numeric > 0) return numeric;
  try {
    const stored =
      (typeof sessionStorage !== 'undefined' &&
        sessionStorage.getItem('enterprise-quota-unit')) ||
      (typeof localStorage !== 'undefined' &&
        localStorage.getItem('quota_per_unit'));
    const parsed = Number(stored);
    if (Number.isFinite(parsed) && parsed > 0) return parsed;
  } catch {
    // ignore storage errors in non-browser runtimes
  }
  return DEFAULT_QUOTA_PER_UNIT;
};
const formatBillingNumber = (value) => String(Number(Number(value).toFixed(6)));
const formatIntegerCount = (value) => Math.round(value).toLocaleString('en-US');

const resolveSettledAmount = ({
  explicitSettled,
  rawAmount,
  displayedLHS,
  chargedQuota,
  quotaPerUnit,
  usageState,
}) => {
  if (
    usageState === TASK_USAGE_PENDING ||
    usageState === TASK_USAGE_FAILED ||
    (usageState === TASK_USAGE_COMPLETED &&
      chargedQuota != null &&
      Number(chargedQuota) <= 0)
  ) {
    return { amountText: '', operator: '=' };
  }
  const unit = resolveQuotaPerUnit(quotaPerUnit);
  let amount = null;
  if (Number.isFinite(explicitSettled) && explicitSettled > 0) {
    amount = explicitSettled;
  } else if (Number.isFinite(chargedQuota) && chargedQuota > 0) {
    amount = chargedQuota / unit;
  } else if (Number.isFinite(rawAmount) && rawAmount > 0) {
    amount = Math.trunc(rawAmount * unit + 1e-9) / unit;
  }
  if (!Number.isFinite(amount) || amount <= 0) {
    return { amountText: '', operator: '=' };
  }
  const formatted = formatBillingNumber(amount);
  const operator =
    Math.abs(displayedLHS - Number(formatted)) <= 5e-7 ? '=' : '≈';
  return { amountText: formatted, operator };
};

// Unit prices are frozen CNY or USD values captured at submission. This parses
// both per-second (video_seconds) and per-token (video_tokens) calculation
// bases with an explicit arithmetic formula; final/refund fields still own totals.
export const parseVideoSecondBilling = (billing, options = {}) => {
  const { usageState, chargedQuota, quotaPerUnit } = options || {};
  const mode = billing?.billing_mode;
  if (
    mode !== 'video_seconds' &&
    mode !== 'video_tokens' &&
    mode !== 'kling_v4_seconds'
  )
    return null;

  const resolution = String(billing.resolution || '').trim();

  if (mode === 'kling_v4_seconds') {
    const isUSD =
      String(billing.currency || '').toUpperCase() === 'USD' ||
      (billing.output_price_cny == null &&
        billing.video_input_price_cny == null &&
        Number(billing.output_price_usd) > 0);
    const symbol = isUSD ? '$' : '¥';
    const outputSeconds = Number(billing.output_seconds);
    if (!Number.isFinite(outputSeconds) || outputSeconds <= 0) return null;
    const rawInputSec = Number(billing.input_video_seconds || 0);
    const inputSeconds =
      Number.isFinite(rawInputSec) && rawInputSec > 0 ? rawInputSec : 0;
    const hasInput = inputSeconds > 0;
    const outRate = Number(
      isUSD ? billing.output_price_usd : billing.output_price_cny,
    );
    const inRate = Number(
      isUSD ? billing.video_input_price_usd : billing.video_input_price_cny,
    );
    const baseRate = hasInput ? inRate : outRate;
    if (!Number.isFinite(baseRate) || baseRate <= 0) return null;
    const baseSeconds = hasInput
      ? Math.max(outputSeconds * 2, inputSeconds + outputSeconds)
      : outputSeconds;
    const isHDR =
      String(billing.dynamic_range || '').trim().toLowerCase() === 'hdr';
    const hdrRate = isHDR
      ? Number(isUSD ? billing.hdr_price_usd : billing.hdr_price_cny)
      : 0;
    if (isHDR && (!Number.isFinite(hdrRate) || hdrRate <= 0)) return null;
    const rawCost = baseSeconds * baseRate + (isHDR ? outputSeconds * hdrRate : 0);
    const baseRateStr = formatBillingNumber(baseRate);
    const hdrRateStr = isHDR ? formatBillingNumber(hdrRate) : '';
    const displayedLHS =
      Number(formatBillingNumber(baseSeconds)) * Number(baseRateStr) +
      (isHDR
        ? Number(formatBillingNumber(outputSeconds)) * Number(hdrRateStr)
        : 0);
    const explicitSettled = Number(
      isUSD ? billing.settled_amount_usd : billing.settled_amount_cny,
    );
    const { amountText: settledStr, operator } = resolveSettledAmount({
      explicitSettled,
      rawAmount: rawCost,
      displayedLHS,
      chargedQuota: chargedQuota != null ? Number(chargedQuota) : null,
      quotaPerUnit,
      usageState,
    });
    const amountText = settledStr ? `${symbol}${settledStr}` : '';
    const basePart = hasInput
      ? `max(${formatBillingNumber(outputSeconds)}×2, ${formatBillingNumber(inputSeconds)}+${formatBillingNumber(outputSeconds)}) = ${formatBillingNumber(baseSeconds)} s × ${symbol}${baseRateStr}/s`
      : `${formatBillingNumber(outputSeconds)} s × ${symbol}${baseRateStr}/s`;
    const hdrPart = isHDR
      ? ` + ${formatBillingNumber(outputSeconds)} s × ${symbol}${hdrRateStr}/s (HDR)`
      : '';
    const formulaText = amountText
      ? `${basePart}${hdrPart} ${operator} ${amountText}`
      : '';
    return {
      mode: 'kling_v4_seconds',
      resolution: isHDR && resolution ? `${resolution} HDR` : resolution,
      currency: isUSD ? 'USD' : 'CNY',
      symbol,
      rate: baseRate,
      rateText: `${symbol}${baseRateStr}/s`,
      outputSeconds,
      inputSeconds: hasInput ? inputSeconds : null,
      totalSeconds: baseSeconds,
      outputSecondsText: `${formatBillingNumber(outputSeconds)} s`,
      inputSecondsText: hasInput ? `${formatBillingNumber(inputSeconds)} s` : '',
      totalSecondsText: `${formatBillingNumber(baseSeconds)} s`,
      amountText,
      formulaOperator: operator,
      formulaText,
      hasSplit: hasInput,
    };
  }

  if (mode === 'video_tokens') {
    const totalTokens = Number(billing.total_tokens);
    if (!Number.isFinite(totalTokens) || totalTokens <= 0) return null;

    const rawCnyRate = billing.price_per_million_cny;
    const isUSD =
      String(billing.currency || '').toUpperCase() === 'USD' ||
      (rawCnyRate == null && Number(billing.price_per_million_usd) > 0);
    const symbol = isUSD ? '$' : '¥';
    const rate = Number(isUSD ? billing.price_per_million_usd : rawCnyRate);
    if (!Number.isFinite(rate) || rate <= 0) return null;

    const hasOutput = billing.output_seconds != null;
    const outputSeconds = hasOutput ? Number(billing.output_seconds) : null;
    if (hasOutput && (!Number.isFinite(outputSeconds) || outputSeconds < 0))
      return null;

    const hasInput = billing.input_video_seconds != null;
    const inputSeconds = hasInput ? Number(billing.input_video_seconds) : null;
    if (hasInput && (!Number.isFinite(inputSeconds) || inputSeconds < 0))
      return null;

    const normalizedOutput = outputSeconds > 0 ? outputSeconds : null;
    const normalizedInput = inputSeconds > 0 ? inputSeconds : null;
    const hasSplit = normalizedOutput != null && normalizedInput != null;
    const rateStr = formatBillingNumber(rate);
    const explicitSettled = Number(
      isUSD ? billing.settled_amount_usd : billing.settled_amount_cny,
    );
    const displayedLHS = (totalTokens / 1e6) * Number(rateStr);
    const { amountText: settledStr, operator } = resolveSettledAmount({
      explicitSettled,
      rawAmount: (totalTokens * rate) / 1e6,
      displayedLHS,
      chargedQuota: chargedQuota != null ? Number(chargedQuota) : null,
      quotaPerUnit,
      usageState,
    });
    const amountText = settledStr ? `${symbol}${settledStr}` : '';
    const totalTokensText = formatIntegerCount(totalTokens);
    const totalSeconds = hasSplit
      ? normalizedOutput + normalizedInput
      : (normalizedOutput ?? normalizedInput);
    const formulaText = amountText
      ? `${totalTokensText} ÷ 1,000,000 × ${symbol}${rateStr} ${operator} ${amountText}`
      : '';
    return {
      mode: 'video_tokens',
      resolution,
      currency: isUSD ? 'USD' : 'CNY',
      symbol,
      rate,
      rateText: `${symbol}${rateStr}/百万 tokens`,
      outputSeconds: normalizedOutput,
      inputSeconds: normalizedInput,
      totalSeconds,
      outputSecondsText:
        normalizedOutput != null
          ? `${formatBillingNumber(normalizedOutput)} s`
          : '',
      inputSecondsText:
        normalizedInput != null
          ? `${formatBillingNumber(normalizedInput)} s`
          : '',
      totalSecondsText:
        totalSeconds != null ? `${formatBillingNumber(totalSeconds)} s` : '',
      totalTokens,
      totalTokensText,
      amountText,
      formulaOperator: operator,
      formulaText,
      hasSplit,
    };
  }

  const rawCnyRate = billing.output_price_cny ?? billing.per_second_cny;
  const isUSD =
    String(billing.currency || '').toUpperCase() === 'USD' ||
    (rawCnyRate == null && Number(billing.output_price_usd) > 0);
  const symbol = isUSD ? '$' : '¥';
  const rate = Number(isUSD ? billing.output_price_usd : rawCnyRate);
  if (!Number.isFinite(rate) || rate <= 0) return null;

  const rawInputRate = isUSD
    ? billing.video_input_price_usd
    : billing.video_input_price_cny;
  const hasExplicitInputRate = rawInputRate != null;
  const parsedInputRate = hasExplicitInputRate ? Number(rawInputRate) : null;
  if (
    hasExplicitInputRate &&
    (!Number.isFinite(parsedInputRate) || parsedInputRate <= 0)
  ) {
    return null;
  }

  const hasOutput = billing.output_seconds != null;
  const outputSeconds = hasOutput ? Number(billing.output_seconds) : null;
  if (hasOutput && (!Number.isFinite(outputSeconds) || outputSeconds < 0))
    return null;

  const hasInput = billing.input_video_seconds != null;
  const inputSeconds = hasInput ? Number(billing.input_video_seconds) : null;
  if (hasInput && (!Number.isFinite(inputSeconds) || inputSeconds < 0))
    return null;

  const hasBillableInput = billing.billable_input_seconds != null;
  const billableInput = hasBillableInput
    ? Number(billing.billable_input_seconds)
    : null;
  if (
    hasBillableInput &&
    (!Number.isFinite(billableInput) || billableInput < 0)
  )
    return null;

  const hasTotal = billing.total_seconds != null;
  const rawTotal = hasTotal ? Number(billing.total_seconds) : null;
  if (hasTotal && (!Number.isFinite(rawTotal) || rawTotal <= 0)) return null;

  const normalizedInput = inputSeconds > 0 ? inputSeconds : null;
  const effectiveInput =
    billableInput != null && billableInput > 0
      ? billableInput
      : normalizedInput;
  const hasSplit = effectiveInput != null && outputSeconds != null;
  let totalSeconds;
  if (hasSplit) {
    totalSeconds = rawTotal ?? outputSeconds + effectiveInput;
    if (Math.abs(outputSeconds + effectiveInput - totalSeconds) > 1e-4) {
      return null;
    }
  } else {
    totalSeconds = rawTotal ?? outputSeconds;
  }
  if (!Number.isFinite(totalSeconds) || totalSeconds <= 0) return null;

  const outputValue = hasSplit
    ? outputSeconds
    : outputSeconds > 0
      ? outputSeconds
      : null;
  const inputRate = parsedInputRate != null ? parsedInputRate : rate;
  const hasDifferentInputRate = hasSplit && Math.abs(inputRate - rate) > 1e-9;
  const rateStr = formatBillingNumber(rate);
  const rateText = `${symbol}${rateStr}/s`;
  const inputRateStr = hasDifferentInputRate
    ? formatBillingNumber(inputRate)
    : rateStr;
  const inputRateText = hasDifferentInputRate
    ? `${symbol}${inputRateStr}/s`
    : '';
  const totalStr = formatBillingNumber(totalSeconds);
  const rawCost = hasDifferentInputRate
    ? outputSeconds * rate + effectiveInput * inputRate
    : totalSeconds * rate;
  const displayedLHS = hasDifferentInputRate
    ? outputValue > 0
      ? Number(formatBillingNumber(outputValue)) * Number(rateStr) +
        Number(formatBillingNumber(effectiveInput)) * Number(inputRateStr)
      : Number(formatBillingNumber(effectiveInput)) * Number(inputRateStr)
    : hasSplit && outputValue > 0
      ? (Number(formatBillingNumber(outputValue)) +
          Number(formatBillingNumber(effectiveInput))) *
        Number(rateStr)
      : Number(totalStr) * Number(rateStr);
  const explicitSettled = Number(
    isUSD ? billing.settled_amount_usd : billing.settled_amount_cny,
  );
  const minimumCharge = Number(billing.minimum_charge_cny);
  const hasMinimumCharge =
    !isUSD &&
    Number.isFinite(minimumCharge) &&
    minimumCharge > 0 &&
    displayedLHS < minimumCharge - 1e-6;
  const resolved = resolveSettledAmount({
    explicitSettled,
    rawAmount: hasMinimumCharge
      ? Math.max(rawCost, minimumCharge)
      : rawCost,
    displayedLHS: hasMinimumCharge ? minimumCharge : displayedLHS,
    chargedQuota: chargedQuota != null ? Number(chargedQuota) : null,
    quotaPerUnit,
    usageState,
  });
  const settledStr = resolved.amountText;
  const operator = resolved.operator;
  const minimumChargeText = hasMinimumCharge
    ? `${symbol}${formatBillingNumber(minimumCharge)}`
    : '';
  const minimumNote = minimumChargeText ? `（最低 ${minimumChargeText}）` : '';
  const amountText = settledStr ? `${symbol}${settledStr}` : '';
  const formulaText = amountText
    ? hasDifferentInputRate
      ? outputValue > 0
        ? `${formatBillingNumber(outputValue)} s × ${rateText} + ${formatBillingNumber(effectiveInput)} s × ${inputRateText}${minimumNote} ${operator} ${amountText}`
        : `${formatBillingNumber(effectiveInput)} s × ${inputRateText}${minimumNote} ${operator} ${amountText}`
      : hasSplit && outputValue > 0
        ? `(${formatBillingNumber(outputValue)} + ${formatBillingNumber(effectiveInput)}) s × ${rateText}${minimumNote} ${operator} ${amountText}`
        : `${totalStr} s × ${rateText}${minimumNote} ${operator} ${amountText}`
    : '';
  const inputSecondsText =
    effectiveInput != null
      ? normalizedInput != null && effectiveInput > normalizedInput
        ? `${formatBillingNumber(normalizedInput)} s（最低按 ${formatBillingNumber(effectiveInput)} s 计费）`
        : `${formatBillingNumber(effectiveInput)} s`
      : '';
  const isHDR =
    String(billing.dynamic_range || '').trim().toLowerCase() === 'hdr';
  const displayResolution =
    isHDR && resolution ? `${resolution} HDR` : resolution;
  return {
    mode: 'video_seconds',
    resolution: displayResolution,
    currency: isUSD ? 'USD' : 'CNY',
    symbol,
    rate,
    rateText,
    ...(hasDifferentInputRate ? { inputRate, inputRateText } : {}),
    outputSeconds: outputValue,
    inputSeconds: effectiveInput,
    totalSeconds,
    outputSecondsText:
      outputValue != null ? `${formatBillingNumber(outputValue)} s` : '',
    inputSecondsText,
    totalSecondsText: `${totalStr} s`,
    totalTokens: null,
    totalTokensText: '',
    amountText,
    ...(minimumChargeText ? { minimumChargeText } : {}),
    formulaOperator: operator,
    formulaText,
    hasSplit,
  };
};

export const videoSecondBillingLabel = (billing, t, options = {}) => {
  const parsed = parseVideoSecondBilling(billing, options);
  if (!parsed) return '';
  if (parsed.mode === 'video_tokens') {
    const parts = [label(t, '按 Token 计费')];
    if (parsed.resolution) parts.push(parsed.resolution);
    if (parsed.hasSplit) {
      parts.push(
        `${label(t, '生成视频')} ${parsed.outputSecondsText} + ${label(t, '参考视频')} ${parsed.inputSecondsText}`,
      );
    } else if (parsed.outputSecondsText) {
      parts.push(parsed.outputSecondsText);
    }
    if (parsed.formulaText) {
      parts.push(parsed.formulaText);
    } else {
      parts.push(`${parsed.totalTokensText} tokens × ${parsed.rateText}`);
    }
    return parts.join(' · ');
  }
  if (parsed.mode === 'kling_v4_seconds') {
    const parts = [label(t, '按秒计费')];
    if (parsed.resolution) parts.push(parsed.resolution);
    if (parsed.formulaText) {
      parts.push(parsed.formulaText);
    } else {
      parts.push(`${parsed.totalSecondsText} × ${parsed.rateText}`);
    }
    return parts.join(' · ');
  }
  const parts = [label(t, '按秒计费')];
  if (parsed.resolution) parts.push(parsed.resolution);
  const minSuffix = parsed.minimumChargeText
    ? `（最低 ${parsed.minimumChargeText}）`
    : '';
  const amountSuffix = parsed.amountText
    ? `${minSuffix} ${parsed.formulaOperator} ${parsed.amountText}`
    : minSuffix;
  if (parsed.hasSplit) {
    const breakdown = parsed.inputRateText
      ? parsed.outputSeconds > 0
        ? `${label(t, '生成视频')} ${parsed.outputSecondsText} × ${parsed.rateText} + ${label(t, '参考视频')} ${parsed.inputSecondsText} × ${parsed.inputRateText}${amountSuffix}`
        : `${label(t, '参考视频')} ${parsed.inputSecondsText} × ${parsed.inputRateText}${amountSuffix}`
      : parsed.outputSeconds > 0
        ? `${label(t, '生成视频')} ${parsed.outputSecondsText} + ${label(t, '参考视频')} ${parsed.inputSecondsText} = ${parsed.totalSecondsText} × ${parsed.rateText}${amountSuffix}`
        : `${label(t, '参考视频')} ${parsed.inputSecondsText} × ${parsed.rateText}${amountSuffix}`;
    parts.push(breakdown);
  } else {
    parts.push(`${parsed.totalSecondsText} × ${parsed.rateText}${amountSuffix}`);
  }
  return parts.join(' · ');
};

// Task logs may carry a legacy fixed model_price alongside the frozen seconds receipt.
export const usesTaskBillingProcess = (other) =>
  (other?.is_task === true || other?.task_id != null) &&
  (Boolean(videoSecondBillingLabel(other?.video_second_billing)) ||
    other?.model_price === -1);
