import FeedbackState from '../../../components/workspace/FeedbackState';
import { formatCNY } from './runtime';
import { beefTVDocsOrigin, isBeefTVSite, siteBrand } from '../../../helpers/site-brand';
import {
  seedanceDisplayName,
  visibleSeedanceModels,
} from '../../../helpers/seedance-presentation';
export { formatCNY } from './runtime';
import React, { useEffect, useMemo, useRef, useState } from 'react';
import { Check, Copy } from 'lucide-react';
import { API } from './runtime';
import '../../GlobalConsole/global-console.css';
import './enterprise-video-pricing.css';
import { formatOfficialDiscountRange } from '../../../helpers/official-price-comparison';
import { videoTokenSecondCNY } from '../../../helpers/video-token-pricing';
import {
  buildModelParameterSpecs,
  hasModelParameters,
  summarizeModelCapabilities,
} from './model-parameters.mjs';

export const GLOBAL_PRICING_COPY = {
  title: '模型与价格',
  loading: '正在读取价格',
  error: '无法读取价格',
  retry: '重试',
  empty: '当前尚未配置企业模型价格。',
  sections: {
    text: { title: '文本模型' },
    image: { title: '图像模型' },
    audio: { title: '音频模型' },
    video: { title: '视频模型' },
    upscale: { title: '超分模型' },
    mediaProcessing: { title: '媒体处理' },
    webTools: { title: '联网搜索' },
  },
  columns: {
    model: '模型',
    input: '输入',
    output: '输出',
    cacheRead: '缓存读取',
    cacheWrite: '缓存写入',
    vsOfficial: '相对官方价格',
    perImage: '每张图像',
    inputImage: '参考输入',
  },
  perRequest: '/ 次',
  perImage: '/ 张',
  perSecond: '/ 秒',
  noReference: '暂无同口径官方参考价',
};

const FAMILY_ORDER = [
  'Claude',
  'GPT',
  'Grok',
  'DeepSeek',
  'GLM',
  'Gemini',
  'Kimi',
  'Other',
];

const VIDEO_RESOLUTION_ORDER = ['480p', '720p', '768p', '1080p', '2k', '4k'];

export function videoPricingResolutions(rows = []) {
  const resolutions = new Set();
  for (const row of rows) {
    for (const rate of row.video_token_rates || []) {
      if (typeof rate.resolution === 'string' && rate.resolution.trim())
        resolutions.add(rate.resolution);
    }
    for (const map of [row.per_second_cny, row.video_input_per_second_cny]) {
      for (const [resolution, amount] of Object.entries(map || {})) {
        if (Number(amount) > 0) resolutions.add(resolution);
      }
    }
  }
  const rank = (resolution) => {
    const known = VIDEO_RESOLUTION_ORDER.indexOf(resolution.toLowerCase());
    return known < 0 ? VIDEO_RESOLUTION_ORDER.length : known;
  };
  return [...resolutions].sort(
    (a, b) =>
      rank(a) - rank(b) || a.localeCompare(b, undefined, { numeric: true }),
  );
}

export function pricingFamily(modelName = '') {
  const name = String(modelName).trim().toLowerCase();
  if (name.startsWith('claude')) return 'Claude';
  if (name.startsWith('gpt') || name.startsWith('o1') || name.startsWith('o3'))
    return 'GPT';
  if (name.startsWith('grok')) return 'Grok';
  if (name.startsWith('deepseek')) return 'DeepSeek';
  if (name.startsWith('glm')) return 'GLM';
  if (name.startsWith('gemini')) return 'Gemini';
  if (name.startsWith('kimi')) return 'Kimi';
  return 'Other';
}

export function hasOfficialComparison(rows = []) {
  return rows.some((row) => {
    const ratios = row?.official_price_ratios;
    return (
      (ratios != null &&
        typeof ratios === 'object' &&
        Object.keys(ratios).length > 0) ||
      Boolean(row?.official_source)
    );
  });
}

export function videoOfficialRatios(row) {
  const values = [];
  for (const item of row?.video_official || []) {
    for (const key of ['output_ratio', 'input_ratio']) {
      const n = Number(item?.[key]);
      if (Number.isFinite(n) && n > 0) values.push(n);
    }
  }
  return values;
}

export function formatVideoModelDiscount(row) {
  return formatOfficialDiscountRange(videoOfficialRatios(row));
}

export function formatOfficialComparison(row) {
  const ratios = row?.official_price_ratios || {};
  const values = Object.values(ratios).filter(
    (v) => Number.isFinite(Number(v)) && Number(v) > 0,
  );
  if (values.length === 0) {
    return { text: '—', title: GLOBAL_PRICING_COPY.noReference };
  }
  const text = formatOfficialDiscountRange(values);
  if (!text) {
    return { text: '—', title: GLOBAL_PRICING_COPY.noReference };
  }
  const preferredOrder = [
    '输入',
    '输出',
    '缓存读取',
    '缓存写入',
    '每张图像',
    '每首',
    '每分钟',
    '每次',
    'Per second',
  ];
  const labels = [
    ...preferredOrder.filter((label) => label in ratios),
    ...Object.keys(ratios).filter((label) => !preferredOrder.includes(label)),
  ];
  const parts = labels.map(
    (label) => `${label}: ${formatOfficialDiscountRange([ratios[label]]) || '—'}`,
  );
  if (row.official_comparison_note) {
    parts.push(row.official_comparison_note);
  }
  return {
    text: row.official_comparison_note ? `${text}*` : text,
    title: parts.join('; '),
  };
}

const DISPLAY_KIND_TO_SECTION = {
  video: 'video',
  image: 'image',
  audio: 'audio',
  text: 'text',
  upscale: 'upscale',
  media_processing: 'mediaProcessing',
  web_tools: 'webTools',
};

const UPSCALE_MODELS = {
  'flashvsr-plus-beeftv': { order: 1, name: 'FlashVSR+ 视频超分', project: '视频超分' },
  'seedvr2-beeftv': { order: 2, name: 'SeedVR2 图片超分', project: '图片超分' },
  'topaz-proteus': { order: 3, name: 'Topaz Proteus', project: '视频超分' },
  'topaz-starlight-fast-2': { order: 4, name: 'Topaz Starlight Fast 2', project: '视频超分' },
  'topaz-standard-v2': { order: 5, name: 'Topaz Standard v2', project: '图片超分' },
  'topaz-wonder-3.5': { order: 6, name: 'Topaz Wonder 3.5', project: '图片超分' },
};

const AUDIO_MODEL_PROJECTS = {
  'seed-audio-1.5': '语音与音效合成',
  'seed-audio-1.5-stem-separation': '音频分轨',
  'seed-audio-1.5-video-dubbing': '视频配音',
  'seed-audio-1.5-video-translation': '视频翻译配音',
};

function customSortRank(row) {
  const value = row?.sort_order;
  if (value === null || value === undefined || value === '') return null;
  const n = Number(value);
  return Number.isFinite(n) ? n : null;
}

function compareWithCustomOrder(a, b, fallbackCompare) {
  const sa = customSortRank(a);
  const sb = customSortRank(b);
  if (sa !== null && sb !== null) {
    if (sa !== sb) return sa - sb;
    return fallbackCompare(a, b);
  }
  if (sa !== null) return -1;
  if (sb !== null) return 1;
  return fallbackCompare(a, b);
}

const MEDIA_PROCESSING_FEATURES = {
  'video-subtitle-erase': {
    order: 1,
    featureName: '视频去字幕（标准无痕）',
    project: '字幕擦除',
  },
  'video-subtitle-erase-mega': {
    order: 2,
    featureName: '视频去字幕（大模型精擦）',
    project: '字幕精擦',
  },
  'video-watermark-erase': {
    order: 3,
    featureName: '视频去水印',
    project: '水印擦除',
  },
  'video-privacy-protect': {
    order: 4,
    featureName: '隐私打码',
    project: '人脸与车牌打码',
  },
  'tencent-video-enhance-real': {
    order: 5,
    mergeGroup: 'video-enhance',
    mergedFeatureName: '视频画质增强',
    variantLabel: '通用实拍',
    featureName: '通用实拍增强',
    project: '画质增强',
  },
  'tencent-video-enhance-anime': {
    order: 6,
    mergeGroup: 'video-enhance',
    mergedFeatureName: '视频画质增强',
    variantLabel: '动漫短剧',
    featureName: '动漫短剧增强',
    project: '画质增强',
  },
  'tencent-video-enhance-seedance2': {
    order: 7,
    mergeGroup: 'video-enhance',
    mergedFeatureName: '视频画质增强',
    variantLabel: 'AI 生成视频',
    featureName: 'AI 生成视频增强',
    project: '画质增强',
  },
  'tencent-video-restore': {
    order: 8,
    featureName: '老片画质修复',
    project: '画质去噪修复',
  },
  'birefnet-beeftv': {
    order: 9,
    featureName: 'BiRefNet 图片抠图',
    project: '透明底去背景',
    showModelId: true,
  },
};

export function mediaProcessingSpec(row) {
  const key = String(row?.model_name || '').trim().toLowerCase();
  const customDisplayName = typeof row?.display_name === 'string' ? row.display_name.trim() : '';
  const customProject = typeof row?.feature_project === 'string' ? row.feature_project.trim() : '';
  if (MEDIA_PROCESSING_FEATURES[key]) {
    const base = MEDIA_PROCESSING_FEATURES[key];
    return {
      ...base,
      featureName: customDisplayName || base.featureName,
      project: customProject || base.project,
    };
  }
  if (row?.display_kind === 'media_processing') {
    return {
      order: 99,
      featureName: customDisplayName || row?.feature_name || row?.model_name || '媒体处理',
      project: customProject || row?.feature_project || (videoPricingResolutions([row]).length > 0 ? '按时长处理' : '媒体处理'),
      showModelId: Boolean(row?.display_kind_override),
    };
  }
  return null;
}

const WEB_TOOL_FEATURES = {
  'beeftv-web-search': {
    order: 1,
    featureName: '联网搜索',
    project: '实时网页搜索与摘要',
  },
  'beeftv-web-fetch': {
    order: 2,
    featureName: '网页读取',
    project: '公开网页正文提取',
  },
};

export function webToolSpec(row) {
  const key = String(row?.model_name || '').trim().toLowerCase();
  const customDisplayName = typeof row?.display_name === 'string' ? row.display_name.trim() : '';
  const customProject = typeof row?.feature_project === 'string' ? row.feature_project.trim() : '';
  if (WEB_TOOL_FEATURES[key]) {
    const base = WEB_TOOL_FEATURES[key];
    return {
      ...base,
      featureName: customDisplayName || base.featureName,
      project: customProject || base.project,
    };
  }
  if (row?.display_kind === 'web_tools') {
    return {
      order: 99,
      featureName: customDisplayName || row?.feature_name || row?.model_name || '联网搜索',
      project: customProject || row?.feature_project || '按次调用',
    };
  }
  return null;
}

export function pricingKind(row) {
  if (row?.display_kind_override) {
    const overridden = DISPLAY_KIND_TO_SECTION[row.display_kind];
    if (overridden) return overridden;
  }
  const key = String(row?.model_name || '').trim().toLowerCase();
  if (
    row?.display_kind === 'upscale' ||
    row?.invoice_billing != null ||
    Boolean(UPSCALE_MODELS[key])
  ) {
    return 'upscale';
  }
  if (mediaProcessingSpec(row)) return 'mediaProcessing';
  if (webToolSpec(row)) return 'webTools';
  if (DISPLAY_KIND_TO_SECTION[row?.display_kind]) {
    return DISPLAY_KIND_TO_SECTION[row.display_kind];
  }
  if (row?.video_token_rates?.length) return 'video';
  if (/music|speech|asr|-tts/.test(key)) return 'audio';
  if (row?.mode !== 'per_request') return 'text';
  const perSecond = row.per_second_cny;
  return perSecond && Object.keys(perSecond).length ? 'video' : 'image';
}

// Text rows keep the family grouping; image and video rows are flat lists
// because each of those sections is short and has its own unit.
export function groupPricingRows(rows = []) {
  const defaultTextCompare = (a, b) => {
    const fa = FAMILY_ORDER.indexOf(pricingFamily(a.model_name));
    const fb = FAMILY_ORDER.indexOf(pricingFamily(b.model_name));
    if (fa !== fb) return fa - fb;
    return String(a.model_name).localeCompare(String(b.model_name));
  };
  const sorted = [...rows.filter((row) => pricingKind(row) === 'text')].sort(
    (a, b) => compareWithCustomOrder(a, b, defaultTextCompare),
  );
  const groups = [];
  for (const row of sorted) {
    const family = pricingFamily(row.model_name);
    const last = groups[groups.length - 1];
    if (last && last.family === family) last.rows.push(row);
    else groups.push({ family, rows: [row] });
  }
  return groups;
}

const VIDEO_MODEL_PRIORITY = [
  'minimax-h3-beeftv',
  'seedance-2.0-fast',
  'seedance-2.0-mini',
  'seedance-2.0',
  'seedance-2.0-portrait',
  'seedance-2.5',
  'seedance-2.5-portrait',
];

export function videoModelRank(modelName = '') {
  const name = String(modelName).trim().toLowerCase();
  const exact = VIDEO_MODEL_PRIORITY.indexOf(name);
  if (exact >= 0) return exact;
  if (name.startsWith('seedance')) return VIDEO_MODEL_PRIORITY.length;
  if (name.startsWith('minimax-h3') || name.startsWith('minimax'))
    return VIDEO_MODEL_PRIORITY.length + 1;
  if (name.startsWith('kling')) return VIDEO_MODEL_PRIORITY.length + 2;
  return VIDEO_MODEL_PRIORITY.length + 3;
}

export function upscaleModelRank(modelName = '') {
  const name = String(modelName).trim().toLowerCase();
  return UPSCALE_MODELS[name]?.order ?? 99;
}

function mediaProcessingRateKey(row) {
  const resolutions = videoPricingResolutions([row]);
  const rates = resolutions.map((res) => `${res}:${Number(row?.per_second_cny?.[res] ?? NaN)}`);
  const comparison = (formatVideoModelDiscount(row) || formatOfficialComparison(row).text) + `::${row?.official_source || ''}`;
  return `${rates.join('|')}||${row?.per_request_cny ?? ''}||${comparison}`;
}

export function buildMediaProcessingEntries(rows = []) {
  const candidates = rows
    .filter((row) => pricingKind(row) === 'mediaProcessing')
    .map((row) => ({ row, spec: mediaProcessingSpec(row) }))
    .sort((a, b) =>
      compareWithCustomOrder(
        a.row,
        b.row,
        () =>
          a.spec.order - b.spec.order ||
          String(a.row.model_name).localeCompare(String(b.row.model_name)),
      ),
    );

  const grouped = [];
  const mergeBuckets = new Map();
  for (const item of candidates) {
    const hasCustomPresentation = Boolean(
      item.row?.display_name?.trim() ||
        item.row?.feature_project?.trim() ||
        customSortRank(item.row) !== null,
    );
    if (item.spec.mergeGroup && !hasCustomPresentation) {
      const sig = `${item.spec.mergeGroup}::${mediaProcessingRateKey(item.row)}`;
      let bucket = mergeBuckets.get(sig);
      if (!bucket) {
        bucket = { items: [] };
        mergeBuckets.set(sig, bucket);
        grouped.push(bucket);
      }
      bucket.items.push(item);
    } else {
      grouped.push({ items: [item] });
    }
  }

  return grouped.map(({ items }) => {
    const first = items[0];
    const merged = items.length > 1;
    const featureName = merged
      ? first.spec.mergedFeatureName
      : first.spec.featureName;
    const projectLabel = merged
      ? items.map((entry) => entry.spec.variantLabel).filter(Boolean).join(' / ')
      : first.spec.project;
    const resolutions = videoPricingResolutions([first.row]);
    const priceItems = resolutions.length > 0
      ? resolutions.map((resolution) => ({
          spec: resolution,
          project: projectLabel,
          value: first.row.per_second_cny?.[resolution],
          unit: '秒',
        }))
      : [{
          spec: '—',
          project: projectLabel,
          value: first.row.per_request_cny,
          unit: unitLabel(first.row.unit, first.row.mode === 'per_request' ? '次' : '—'),
        }];
    return {
      key: items.map((entry) => entry.row.model_name).join('+'),
      featureName,
      showModelId: Boolean(!merged && first.spec.showModelId),
      row: first.row,
      items: priceItems,
    };
  });
}

export function buildWebToolEntries(rows = []) {
  return rows
    .filter((row) => pricingKind(row) === 'webTools')
    .map((row) => ({ row, spec: webToolSpec(row) }))
    .sort((a, b) =>
      compareWithCustomOrder(
        a.row,
        b.row,
        () =>
          a.spec.order - b.spec.order ||
          String(a.row.model_name).localeCompare(String(b.row.model_name)),
      ),
    )
    .map(({ row, spec }) => ({
      key: row.model_name,
      featureName: spec.featureName,
      project: spec.project,
      value: row.per_request_cny,
      unit: unitLabel(row.unit, '次'),
      row,
    }));
}

export function splitPricingRows(rows = []) {
  rows = visibleSeedanceModels(rows);
  const byName = (a, b) =>
    String(a.model_name).localeCompare(String(b.model_name));
  const imagePriority = ['dola-seedream-5-5-261028', 'dola-seedream-5-0-flash-260915', 'dola-seedream-5-0-pro-260628', 'seedream-5-0-260128'];
  const imageRank = row => {
    const rank = imagePriority.indexOf(row.model_name);
    return rank < 0 ? imagePriority.length : rank;
  };
  const byImageOrder = (a, b) =>
    compareWithCustomOrder(a, b, (ra, rb) => imageRank(ra) - imageRank(rb) || byName(ra, rb));
  const byAudioOrder = (a, b) => compareWithCustomOrder(a, b, byName);
  const byVideoOrder = (a, b) =>
    compareWithCustomOrder(a, b, (ra, rb) => {
      const rankA = videoModelRank(ra.model_name);
      const rankB = videoModelRank(rb.model_name);
      if (rankA !== rankB) return rankA - rankB;
      return byName(ra, rb);
    });
  const byUpscaleOrder = (a, b) =>
    compareWithCustomOrder(
      a,
      b,
      (ra, rb) =>
        upscaleModelRank(ra.model_name) - upscaleModelRank(rb.model_name) || byName(ra, rb),
    );
  return {
    text: groupPricingRows(rows),
    image: rows.filter((row) => pricingKind(row) === 'image').sort(byImageOrder),
    audio: rows.filter((row) => pricingKind(row) === 'audio').sort(byAudioOrder),
    video: rows.filter((row) => pricingKind(row) === 'video').sort(byVideoOrder),
    upscale: rows.filter((row) => pricingKind(row) === 'upscale').sort(byUpscaleOrder),
    mediaProcessing: buildMediaProcessingEntries(rows),
    webTools: buildWebToolEntries(rows),
  };
}

const isPrice = (value) => (typeof value === 'number' ||
  (typeof value === 'string' && value.trim() !== '')) &&
  Number.isFinite(Number(value)) && Number(value) >= 0;
const isPositivePrice = (value) => isPrice(value) && Number(value) > 0;
const priceText = (value) => {
  if (!isPrice(value)) return '—';
  const amount = Number(value);
  if (amount === 0) return '¥0';
  if (amount < 0.01) return '<¥0.01';
  return `¥${amount.toLocaleString('zh-CN', { maximumFractionDigits: 2 })}`;
};
export const exactPriceText = (value) => {
  if (!isPrice(value)) return null;
  const amount = Number(value);
  if (amount <= 0) return null;
  const roundedTwo = Math.round(amount * 100) / 100;
  if (amount >= 0.01 && Math.abs(amount - roundedTwo) < 1e-12) return null;
  const formatted = amount.toFixed(8).replace(/\.?0+$/, '');
  return `精确单价：¥${formatted}（实际按精确小数结算）`;
};
async function copyModelIdText(text) {
  if (globalThis.navigator?.clipboard?.writeText) {
    try {
      await globalThis.navigator.clipboard.writeText(text);
      return true;
    } catch {
      // Fall through to execCommand copy.
    }
  }
  const doc = globalThis.document;
  if (!doc?.createElement || !doc?.body) return false;
  let textarea;
  try {
    textarea = doc.createElement('textarea');
    textarea.value = text;
    textarea.setAttribute('readonly', '');
    textarea.style.position = 'fixed';
    textarea.style.left = '-9999px';
    textarea.style.top = '-9999px';
    doc.body.appendChild(textarea);
    textarea.select();
    return doc.execCommand?.('copy') === true;
  } catch {
    return false;
  } finally {
    if (textarea?.parentNode) textarea.parentNode.removeChild(textarea);
  }
}
const isDemoNote = (note) => note === '虚拟演示价格';
const TOKEN_UNIT = '百万 Token';
const VIDEO_TOKEN_REFERENCE_NOTE =
  '含参考视频时，生成与参考视频合并按实际视频 Token 结算；参考视频较短时按最低时长保底，总价不低于无参考视频。';
const UNIT_LABELS = {
  request: '次', image: '张', song: '首', second: '秒', minute: '分钟',
  token: TOKEN_UNIT, tokens: TOKEN_UNIT, million_tokens: TOKEN_UNIT,
  character: '字符', characters: '字符',
};
const unitLabel = (unit, fallback) => typeof unit === 'string' && unit.trim()
  ? UNIT_LABELS[unit] || unit : fallback;

function Price({ value, title }) {
  const resolvedTitle = title ?? exactPriceText(value) ?? undefined;
  return <span className='workspace-pricing-money' title={resolvedTitle}>{priceText(value)}</span>;
}

function formatVideoOfficialTitle(row) {
  const rank = (res) => {
    const idx = VIDEO_RESOLUTION_ORDER.indexOf(String(res || '').toLowerCase());
    return idx < 0 ? VIDEO_RESOLUTION_ORDER.length : idx;
  };
  const ordered = [...(row?.video_official || [])].sort(
    (a, b) =>
      rank(a?.resolution) - rank(b?.resolution) ||
      String(a?.resolution || '').localeCompare(String(b?.resolution || ''), undefined, { numeric: true }),
  );
  const parts = [];
  for (const item of ordered) {
    const out = Number(item?.output_ratio);
    const inp = Number(item?.input_ratio);
    const values = [];
    if (Number.isFinite(out) && out > 0) values.push(out);
    if (Number.isFinite(inp) && inp > 0) values.push(inp);
    if (values.length > 0 && item?.resolution) {
      parts.push(`${item.resolution}: ${formatOfficialDiscountRange(values) || '—'}`);
    }
  }
  return parts.length > 0 ? parts.join('; ') : '按该模型已配置的同口径官方价格对比展示。';
}

function OfficialComparison({ row, video = false }) {
  const videoDiscount = video ? formatVideoModelDiscount(row) : null;
  const comparison = formatOfficialComparison(row);
  const text = videoDiscount || comparison.text;
  const title = text === '—' ? GLOBAL_PRICING_COPY.noReference :
    videoDiscount ? formatVideoOfficialTitle(row) : comparison.title;
  return <span className='workspace-pricing-comparison' title={title}>
    {text !== '—' && row.official_source ? (
      <a href={row.official_source} target='_blank' rel='noopener noreferrer'>{text}</a>
    ) : text}
  </span>;
}

function ModelName({ row, video = false, fallbackName = '' }) {
  const modelId = typeof row?.model_name === 'string' ? row.model_name.trim() : '';
  const customDisplayName = typeof row?.display_name === 'string' ? row.display_name.trim() : '';
  const defaultName = video
    ? seedanceDisplayName(modelId)
    : SEEDREAM_MODELS[modelId]?.name || fallbackName || modelId;
  const name = customDisplayName || defaultName;
  const showDistinctId = Boolean(modelId && name && name !== modelId);
  const [copied, setCopied] = useState(false);
  const timerRef = useRef(null);

  useEffect(() => () => {
    if (timerRef.current) clearTimeout(timerRef.current);
  }, []);

  const handleCopy = async () => {
    if (!modelId) return;
    const ok = await copyModelIdText(modelId);
    if (!ok) return;
    setCopied(true);
    if (timerRef.current) clearTimeout(timerRef.current);
    timerRef.current = setTimeout(() => setCopied(false), 1600);
  };

  if (!modelId) {
    return <div className='workspace-pricing-model'><strong>{name || '—'}</strong></div>;
  }

  if (showDistinctId) {
    return (
      <div className='workspace-pricing-model'>
        <strong title={modelId}>{name}</strong>
        <button
          type='button'
          className={`workspace-pricing-model-id${copied ? ' is-copied' : ''}`}
          onClick={handleCopy}
          aria-label={copied ? `已复制模型 ID ${modelId}` : `复制模型 ID ${modelId}`}
          title={copied ? '已复制精确模型 ID' : `点击复制精确模型 ID：${modelId}`}
        >
          <code>{modelId}</code>
          {copied ? <Check size={12} strokeWidth={2} aria-hidden='true' /> : <Copy size={12} strokeWidth={1.75} aria-hidden='true' />}
        </button>
      </div>
    );
  }

  return (
    <div className='workspace-pricing-model workspace-pricing-model--inline'>
      <strong title={modelId}>{name}</strong>
      <button
        type='button'
        className={`workspace-pricing-copy-btn${copied ? ' is-copied' : ''}`}
        onClick={handleCopy}
        aria-label={copied ? `已复制模型 ID ${modelId}` : `复制模型 ID ${modelId}`}
        title={copied ? '已复制精确模型 ID' : `点击复制精确模型 ID：${modelId}`}
      >
        {copied ? <Check size={13} strokeWidth={2} aria-hidden='true' /> : <Copy size={13} strokeWidth={1.75} aria-hidden='true' />}
      </button>
    </div>
  );
}

function PriceTable({ label, columns, children, text = false, specs = false }) {
  const allColumns = [...columns, GLOBAL_PRICING_COPY.columns.vsOfficial];
  const middleCount = allColumns.length - 2;
  return (
    <div className='workspace-pricing-scroll' role='region' aria-label={label} tabIndex={0}>
      <table className={`workspace-pricing-table${text ? ' workspace-pricing-table--text' : ''}${specs ? ' workspace-pricing-table--specs' : ''}`}
        style={{ '--pricing-middle-width': `calc((100% - var(--pricing-model-width) - var(--pricing-comparison-width)) / ${middleCount})` }}>
        <colgroup>{allColumns.map((column, index) => <col key={column} className={index === 0 ? 'workspace-pricing-col-model' : index === allColumns.length - 1 ? 'workspace-pricing-col-comparison' : 'workspace-pricing-col-middle'} />)}</colgroup>
        <thead><tr>{allColumns.map(column => <th scope='col' key={column}>{column}</th>)}</tr></thead>
        {children}
      </table>
    </div>
  );
}

function tokenRateToSecondPrice(tokenCNY, resolution) {
  if (!isPrice(tokenCNY)) return undefined;
  const amount = Number(tokenCNY);
  if (amount === 0) return 0;
  return videoTokenSecondCNY(amount, resolution);
}

export function videoPriceItems(row) {
  const tokenBased = Boolean(row.video_token_rates?.length);
  const items = [];
  for (const resolution of videoPricingResolutions([row])) {
    if (tokenBased) {
      const rate = row.video_token_rates.find(
        item => String(item.resolution || '').toLowerCase() === resolution.toLowerCase(),
      );
      const outputSecond = tokenRateToSecondPrice(rate?.output_cny, resolution);
      items.push({
        spec: resolution,
        project: '无参考视频',
        value: outputSecond ?? undefined,
        unit: '秒',
        title: outputSecond != null && isPositivePrice(rate?.output_cny)
          ? `按 16:9 24fps 折算（${priceText(rate.output_cny)} / ${TOKEN_UNIT}），实际按视频 Token 结算`
          : undefined,
      });
      if (isPositivePrice(rate?.input_cny)) {
        const inputSecond = tokenRateToSecondPrice(rate.input_cny, resolution);
        items.push({
          spec: resolution,
          project: '有参考视频',
          value: inputSecond ?? undefined,
          unit: '秒',
          title: inputSecond != null
            ? `按 16:9 24fps 折算（${priceText(rate.input_cny)} / ${TOKEN_UNIT}）。${VIDEO_TOKEN_REFERENCE_NOTE}`
            : undefined,
        });
      }
    } else {
      const customProject = typeof row.feature_project === 'string' ? row.feature_project.trim() : '';
      items.push({ spec: resolution, project: customProject || '视频生成', value: row.per_second_cny?.[resolution], unit: '秒' });
      if (isPositivePrice(row.video_input_per_second_cny?.[resolution])) items.push({
        spec: resolution, project: '参考视频输入', value: row.video_input_per_second_cny[resolution], unit: '秒',
      });
    }
  }
  if (items.length === 0) {
    const customProject = typeof row.feature_project === 'string' ? row.feature_project.trim() : '';
    items.push({ spec: '—', project: customProject || '视频生成', value: row.per_request_cny, unit: unitLabel(row.unit, row.mode === 'per_request' ? '次' : '—') });
  }
  if (isPositivePrice(row.reference_image_cny)) items.push({ spec: '—', project: '参考图片', value: row.reference_image_cny, unit: '张' });
  return items;
}

export function upscalePriceItems(row) {
  const key = String(row?.model_name || '').trim().toLowerCase();
  const specMeta = UPSCALE_MODELS[key];
  const customProject = typeof row?.feature_project === 'string' ? row.feature_project.trim() : '';
  if (row?.invoice_billing != null) {
    const mediaType = String(row.invoice_billing.media_type || '').toLowerCase();
    const defaultProject = specMeta?.project || (mediaType === 'video' ? '视频超分' : '图片超分');
    const reservation = row.invoice_billing.reservation_cny;
    return [{
      spec: '按上游实账',
      project: customProject || defaultProject,
      invoiceBilling: true,
      title: isPositivePrice(reservation)
        ? `提交时预扣上限 ${priceText(reservation)}，完成后按上游实际账单多退少补`
        : '完成后按上游实际账单结算',
      unit: '次',
    }];
  }
  const resolutions = videoPricingResolutions([row]);
  if (resolutions.length > 0) {
    const project = customProject || specMeta?.project || '视频超分';
    return resolutions.map((resolution) => ({
      spec: resolution,
      project,
      value: row.per_second_cny?.[resolution],
      unit: '秒',
    }));
  }
  if (row.mode !== 'per_request' && (TOKEN_PROJECTS.some(([field]) => field in row) || !('per_request_cny' in row))) {
    const positive = TOKEN_PROJECTS.filter(([field]) => isPositivePrice(row[field]));
    const selected = positive.length > 0
      ? positive
      : TOKEN_PROJECTS.filter(([field], index) => index < 2 || row[field] != null);
    return selected.map(([field, project]) => ({
      spec: '—',
      project,
      value: row[field],
      unit: TOKEN_UNIT,
    }));
  }
  const defaultProject = specMeta?.project || (row.unit === 'image' ? '图片超分' : '超分处理');
  return [{
    spec: '—',
    project: customProject || defaultProject,
    value: row.per_request_cny,
    unit: unitLabel(row.unit, row.unit === 'image' ? '张' : '次'),
  }];
}

function ModelCapabilityTags({ capability }) {
  const { tags } = useMemo(() => summarizeModelCapabilities(capability), [capability]);
  if (tags.length === 0) return null;
  return (
    <div className='workspace-pricing-model-caps' aria-label='模型支持能力'>
      {tags.map((tag) => (
        <span
          key={tag.label}
          className={`workspace-pricing-cap-tag${tag.primary ? ' workspace-pricing-cap-tag--primary' : ''}`}
        >
          {tag.label}
        </span>
      ))}
    </div>
  );
}

function ModelParametersDetails({ modelId, capability }) {
  const specs = useMemo(
    () => buildModelParameterSpecs(modelId, capability),
    [modelId, capability],
  );
  const [copiedId, setCopiedId] = useState(null);
  const timerRef = useRef(null);

  useEffect(() => () => {
    if (timerRef.current) clearTimeout(timerRef.current);
  }, []);

  if (specs.rows.length === 0) return null;

  const handleCopyExample = async (example) => {
    const text = JSON.stringify(example.payload, null, 2);
    const ok = await copyModelIdText(text);
    if (!ok) return;
    setCopiedId(example.id);
    if (timerRef.current) clearTimeout(timerRef.current);
    timerRef.current = setTimeout(() => setCopiedId(null), 1600);
  };

  return (
    <details className='workspace-pricing-details workspace-model-params-details'>
      <summary aria-label={`${modelId} 接口参数`}>接口参数</summary>
      <div>
        <table className='workspace-model-params-table'>
          <colgroup>
            <col className='workspace-model-params-col-field' />
            <col className='workspace-model-params-col-values' />
            <col className='workspace-model-params-col-note' />
          </colgroup>
          <thead>
            <tr>
              <th scope='col'>参数字段</th>
              <th scope='col'>可选值与默认</th>
              <th scope='col'>说明与生效条件</th>
            </tr>
          </thead>
          <tbody>
            {specs.rows.map((item) => (
              <tr key={item.field}>
                <th scope='row'><code>{item.field}</code></th>
                <td>{item.values}</td>
                <td>{item.note}</td>
              </tr>
            ))}
          </tbody>
        </table>
        <div className='workspace-model-params-footer'>
          <span className='workspace-model-params-source'>
            {specs.asyncEndpoint ? (
              <>
                同步 <code>{specs.endpoint}</code> · 异步 <code>{specs.asyncEndpoint}</code>（传 <code>async: true</code>） · 与 <code>GET /v1/models</code> 实时同步
              </>
            ) : (
              <>
                入口 <code>{specs.endpoint}</code> · 与 <code>GET /v1/models</code> 实时同步
              </>
            )}
          </span>
          {specs.examples.length > 0 && (
            <div className='workspace-model-params-actions'>
              {specs.examples.map((example) => {
                const isCopied = copiedId === example.id;
                return (
                  <button
                    key={example.id}
                    type='button'
                    className={`workspace-model-params-copy-btn${isCopied ? ' is-copied' : ''}`}
                    onClick={() => handleCopyExample(example)}
                  >
                    {isCopied ? <Check size={12} strokeWidth={2} aria-hidden='true' /> : <Copy size={12} strokeWidth={1.75} aria-hidden='true' />}
                    <span>{isCopied ? '已复制 JSON' : example.label}</span>
                  </button>
                );
              })}
            </div>
          )}
        </div>
      </div>
    </details>
  );
}

function VideoTable({ rows, capabilities }) {
  const hasTokenVideoRef = rows.some(row =>
    (row.video_token_rates || []).some(rate => isPositivePrice(rate?.input_cny)),
  );
  return <>
    <PriceTable label='视频模型价格' columns={['模型', '分辨率', '计费项目', '单价', '单位']} specs>
      {rows.map(row => {
        const items = videoPriceItems(row);
        const cap = capabilities?.[row.model_name];
        const hasParams = hasModelParameters(row.model_name, cap);
        return <tbody key={row.model_name}>{items.map((item, index) => <tr key={index}>
          {index === 0 && <th scope='rowgroup' rowSpan={items.length}><ModelName row={row} video /><ModelCapabilityTags capability={cap} /></th>}
          <td>{item.spec}</td><td>{item.project}</td><td><Price value={item.value} title={item.title} /></td><td>{item.unit}</td>
          {index === 0 && <td className='workspace-pricing-comparison-cell' rowSpan={items.length}><OfficialComparison row={row} video /></td>}
        </tr>)}{hasParams && <tr className='workspace-pricing-details-row'><td colSpan={6}><ModelParametersDetails modelId={row.model_name} capability={cap} /></td></tr>}</tbody>;
      })}
    </PriceTable>
    {hasTokenVideoRef && <p className='workspace-pricing-section-note'>{VIDEO_TOKEN_REFERENCE_NOTE}</p>}
  </>;
}

function UpscaleTable({ rows, capabilities }) {
  return <PriceTable label='超分模型价格' columns={['模型', '规格', '计费项目', '单价', '单位']} specs>
    {rows.map(row => {
      const items = upscalePriceItems(row);
      const key = String(row.model_name || '').trim().toLowerCase();
      const fallbackName = UPSCALE_MODELS[key]?.name || '';
      const cap = capabilities?.[row.model_name];
      const hasParams = hasModelParameters(row.model_name, cap);
      return <tbody key={row.model_name}>{items.map((item, index) => <tr key={index}>
        {index === 0 && <th scope='rowgroup' rowSpan={items.length}><ModelName row={row} fallbackName={fallbackName} /><ModelCapabilityTags capability={cap} /></th>}
        <td>{item.spec}</td>
        <td>{item.project}</td>
        <td>{item.invoiceBilling ? <span className='workspace-pricing-money' title={item.title}>按实账结算</span> : <Price value={item.value} title={item.title} />}</td>
        <td>{item.unit}</td>
        {index === 0 && <td className='workspace-pricing-comparison-cell' rowSpan={items.length}><OfficialComparison row={row} video /></td>}
      </tr>)}{hasParams && <tr className='workspace-pricing-details-row'><td colSpan={6}><ModelParametersDetails modelId={row.model_name} capability={cap} /></td></tr>}</tbody>;
    })}
  </PriceTable>;
}

function MediaProcessingTable({ entries, capabilities }) {
  return <PriceTable label='媒体处理价格' columns={['功能', '分辨率', '计费项目', '单价', '单位']} specs>
    {entries.map(entry => {
      const cap = entry.showModelId ? capabilities?.[entry.row.model_name] : null;
      const hasParams = Boolean(entry.showModelId && hasModelParameters(entry.row.model_name, cap));
      return <tbody key={entry.key}>{entry.items.map((item, index) => <tr key={index}>
        {index === 0 && <th scope='rowgroup' rowSpan={entry.items.length}>{entry.showModelId ? <ModelName row={entry.row} fallbackName={entry.featureName} /> : <div className='workspace-pricing-model'><strong>{entry.featureName}</strong></div>}</th>}
        <td>{item.spec}</td><td>{item.project}</td><td><Price value={item.value} /></td><td>{item.unit}</td>
        {index === 0 && <td className='workspace-pricing-comparison-cell' rowSpan={entry.items.length}><OfficialComparison row={entry.row} video /></td>}
      </tr>)}{hasParams && <tr className='workspace-pricing-details-row'><td colSpan={6}><ModelParametersDetails modelId={entry.row.model_name} capability={cap} /></td></tr>}</tbody>;
    })}
  </PriceTable>;
}

function WebToolsTable({ entries }) {
  return <PriceTable label='联网搜索价格' columns={['功能', '计费项目', '单价', '单位']}>
    <tbody>{entries.map(entry => <tr key={entry.key}>
      <th scope='row'><div className='workspace-pricing-model'><strong>{entry.featureName}</strong></div></th>
      <td>{entry.project}</td>
      <td><Price value={entry.value} /></td>
      <td>{entry.unit}</td>
      <td className='workspace-pricing-comparison-cell'><OfficialComparison row={entry.row} /></td>
    </tr>)}</tbody>
  </PriceTable>;
}

const TOKEN_PROJECTS = [
  ['input_cny', '输入'], ['output_cny', '输出'],
  ['cache_read_cny', '缓存读取'], ['cache_write_cny', '缓存写入'],
];

// Seedream's 1K/2K catalog keys are billing buckets, not its supported sizes.
// 5.5 and Pro price those buckets by actual pixel count; the other models use 2K.
const SEEDREAM_MODELS = {
  'dola-seedream-5-5-261028': { name: 'Seedream 5.5', pixelTierLimit: '260.11万像素', layers: true },
  'dola-seedream-5-0-pro-260628': { name: 'Seedream 5.0 Pro', pixelTierLimit: '261万像素', layers: true, freeFirstRef: true },
  'dola-seedream-5-0-flash-260915': { name: 'Seedream 5.0 Flash', sizes: '1K / 1.5K / 2K', layers: true },
  'seedream-5-0-260128': { name: 'Seedream 5.0 Lite', sizes: '2K / 3K / 4K' },
  'seedream-4-5-251128': { name: 'Seedream 4.5', sizes: '2K / 4K' },
  'seedream-4-0-250828': { name: 'Seedream 4.0', sizes: '1K / 2K / 4K' },
};

function formatSeedreamPixelTierLimit(pixels, fallback) {
  if (Number.isFinite(pixels) && pixels > 0) {
    return `${Number((pixels / 10000).toFixed(2))}万像素`;
  }
  return fallback;
}

function seedreamPriceItems(row) {
  const model = SEEDREAM_MODELS[row.model_name];
  if (!model) return null;
  const table = row.image_price_table;
  const pixelLimit = model.pixelTierLimit ? formatSeedreamPixelTierLimit(table?.low_tier_max_pixels, model.pixelTierLimit) : null;
  const tiers = pixelLimit
    ? [['1K', `≤${pixelLimit}`], ['2K', `超过${pixelLimit}`]]
    : [['2K', model.sizes]];
  const projects = [['standard', '图像生成'], ...(model.layers ? [['layers', '图层输出']] : [])];
  const items = projects.flatMap(([quality, project]) => tiers.map(([size, spec]) => ({
    spec, project, value: table?.output?.[quality]?.[size], unit: '张', tiered: true, freeLabel: true,
    defaultNote: model.pixelTierLimit && quality === 'standard' && size === '2K' ? '默认 2K' : null,
  })));
  if (isPrice(table?.reference)) {
    const freeRefs = Number(table?.free_reference_images ?? row.free_reference_images ?? (model.freeFirstRef ? 1 : 0));
    items.push({
      spec: freeRefs === 1 ? '首张免费，第2张起' : freeRefs > 1 ? `前${freeRefs}张免费，第${freeRefs + 1}张起` : '每张',
      project: '参考图', value: table.reference, unit: '张', freeLabel: true,
    });
  }
  return items;
}

function defaultImageTier(table) {
  if (!table?.output || !Object.keys(table.output).length) return null;
  const quality = table.default_quality;
  const effectiveQuality = quality === 'auto' ? table.auto_quality : quality;
  return {
    spec: `默认 ${quality} · ${table.default_size}`,
    value: table.output[effectiveQuality]?.[table.default_size],
  };
}

function ImageBillingDetails({ row }) {
  const table = row.image_price_table;
  const tier = defaultImageTier(table);
  const labels = { low: '低', medium: '中', high: '高', xhigh: '超高', max: '极致' };
  return <details className='workspace-pricing-details workspace-image-pricing-details'>
    <summary aria-label={`${row.model_name} 质量与尺寸价格`}>质量与尺寸价格</summary>
    <div>
      <table className='workspace-image-tier-table'>
        <caption>{tier.spec} · 每张输出图像</caption>
        <thead><tr><th scope='col'>质量</th>{['1K', '2K', '4K'].map(size => <th scope='col' key={size}>{size}</th>)}</tr></thead>
        <tbody>{['low', 'medium', 'high', 'xhigh', 'max'].filter(quality => table.output[quality]).map(quality => <tr key={quality}>
          <th scope='row'>{labels[quality] || quality} <small>{quality}</small></th>
          {['1K', '2K', '4K'].map(size => <td key={size}>{isPrice(table.output[quality]?.[size]) ? <Price value={table.output[quality][size]} /> : '未开放'}</td>)}
        </tr>)}</tbody>
      </table>
      {table.default_quality === 'auto' && table.auto_quality && <p>auto 按 {table.auto_quality} 计费。</p>}
      <p>按每张输出图像计费；参考图或蒙版另计。</p>
      {[row.pricing_note, row.official_comparison_note].filter(note => note && !isDemoNote(note)).map((note, index) => <p key={index}>{note}</p>)}
    </div>
  </details>;
}

function itemPrices(row, kind) {
  const seedreamItems = kind === 'image' && seedreamPriceItems(row);
  if (seedreamItems) return seedreamItems;
  // The catalog stores MJ's unrounded per-image price; each request returns four.
  if (kind === 'image' && row.model_name === 'midjourney-v8.2') {
    const standard = row.image_price_table?.output?.standard;
    if (standard && (isPrice(standard['1K']) || isPrice(standard['2K']))) {
      const mjItems = [];
      if (isPrice(standard['1K'])) {
        mjItems.push({ spec: '1K', project: '图像生成（4 张）', unit: '次', value: Number(standard['1K']) * 4 });
      }
      if (isPrice(standard['2K'])) {
        mjItems.push({ spec: '2K (--hd)', project: '图像生成（4 张）', unit: '次', value: Number(standard['2K']) * 4 });
      }
      return mjItems;
    }
    return [{ project: '图像生成（4 张）', unit: '次',
      value: isPrice(row.per_request_cny) ? Number(row.per_request_cny) * 4 : undefined }];
  }
  const tier = kind === 'image' && defaultImageTier(row.image_price_table);
  if (tier) {
    const items = [{ project: '图像生成', spec: tier.spec, value: tier.value, unit: '张', tiered: true,
      autoQuality: row.image_price_table.default_quality === 'auto' ? row.image_price_table.auto_quality : null }];
    if (isPrice(row.image_price_table.reference)) items.push({
      project: '参考图或蒙版', spec: '每张另计', value: row.image_price_table.reference, unit: '张',
    });
    return items;
  }
  if (row.mode !== 'per_request' && (TOKEN_PROJECTS.some(([key]) => key in row) || !('per_request_cny' in row))) {
    const positive = TOKEN_PROJECTS.filter(([key]) => isPositivePrice(row[key]));
    const selected = positive.length > 0
      ? positive
      : TOKEN_PROJECTS.filter(([key], index) => index < 2 || row[key] != null);
    return selected.map(([key, project]) => ({
      project, value: row[key], unit: TOKEN_UNIT,
    }));
  }
  const fallbackUnit = kind === 'image' ? '张' : /music/i.test(row.model_name) ? '首' : '次';
  const customProject = typeof row.feature_project === 'string' ? row.feature_project.trim() : '';
  const audioProject = AUDIO_MODEL_PROJECTS[String(row.model_name || '').trim().toLowerCase()];
  const defaultProject = kind === 'image'
    ? '图像生成'
    : row.unit === 'song' || /music/i.test(row.model_name)
      ? '音乐生成'
      : audioProject || (kind === 'audio' ? '音频处理' : '模型调用');
  return [{
    project: customProject || defaultProject,
    value: row.per_request_cny,
    unit: unitLabel(row.unit, fallbackUnit),
  }];
}

function ItemTable({ rows, kind, capabilities }) {
  const hasSpecs = rows.some(row => row.resolution || row.quality || (kind === 'image' && (SEEDREAM_MODELS[row.model_name] || defaultImageTier(row.image_price_table))));
  const columns = ['模型', ...(hasSpecs ? ['规格'] : []), '计费项目', '单价', '单位'];
  return <PriceTable label={`${GLOBAL_PRICING_COPY.sections[kind].title}价格`} columns={columns} specs={hasSpecs}>
    {rows.map(row => {
      const items = itemPrices(row, kind);
      const hasTiers = kind === 'image' && !SEEDREAM_MODELS[row.model_name] && row.model_name !== 'midjourney-v8.2' && Boolean(defaultImageTier(row.image_price_table));
      const cap = capabilities?.[row.model_name];
      const hasParams = hasModelParameters(row.model_name, cap);
      return <tbody key={row.model_name}>{items.map((item, index) => <tr key={index}>
        {index === 0 && <th scope='rowgroup' rowSpan={items.length}><ModelName row={row} /><ModelCapabilityTags capability={cap} />
        </th>}
        {hasSpecs && <td>{item.spec || [row.resolution, row.quality].filter(Boolean).join(' / ') || '—'}{item.autoQuality && <small className='workspace-image-auto-note'>按 {item.autoQuality} 计费</small>}{item.defaultNote && <small className='workspace-image-auto-note'>{item.defaultNote}</small>}</td>}
        <td>{item.project}</td><td>{item.tiered && !isPrice(item.value) ? '未开放' : item.freeLabel && isPrice(item.value) && Number(item.value) === 0 ? <span className='workspace-pricing-money'>免费</span> : <Price value={item.value} />}</td><td>{item.unit}</td>
        {index === 0 && <td className='workspace-pricing-comparison-cell' rowSpan={items.length}><OfficialComparison row={row} /></td>}
      </tr>)}{(hasTiers || hasParams) && <tr className='workspace-pricing-details-row'><td colSpan={columns.length + 1}>
        <div className='workspace-pricing-details-stack'>
          {hasTiers && <ImageBillingDetails row={row} />}
          {hasParams && <ModelParametersDetails modelId={row.model_name} capability={cap} />}
        </div>
      </td></tr>}</tbody>;
    })}
  </PriceTable>;
}

function TextTable({ groups }) {
  const rows = groups.flatMap(group => group.rows);
  const tokens = rows.filter(row => row.mode !== 'per_request');
  const requests = rows.filter(row => row.mode === 'per_request');
  return <>
    {tokens.length > 0 && <PriceTable label='文本模型价格' columns={['模型', '输入', '输出', '缓存读取', '缓存写入', '单位']} text>
      <tbody>{tokens.map(row => <tr key={row.model_name}>
        <th scope='row'><ModelName row={row} /></th>
        {TOKEN_PROJECTS.map(([key]) => <td key={key}><Price value={row[key]} /></td>)}
        <td>{TOKEN_UNIT}</td>
        <td className='workspace-pricing-comparison-cell'><OfficialComparison row={row} /></td>
      </tr>)}</tbody>
    </PriceTable>}
    {requests.length > 0 && <ItemTable rows={requests} kind='text' />}
  </>;
}

const PRICING_CAPABILITY_FILTERS = [
  { id: 'all', label: '全部', match: null },
  { id: 'image4k', label: '图像 4K', match: (summary) => summary.flags.image4k },
  { id: 'imageLayers', label: '图层拆解', match: (summary) => summary.flags.imageLayers },
  { id: 'imageTransparent', label: '透明底', match: (summary) => summary.flags.imageTransparent },
  { id: 'video1080pPlus', label: '视频 1080p+', match: (summary) => summary.flags.video1080pPlus },
  { id: 'videoRefVideo', label: '参考视频', match: (summary) => summary.flags.videoRefVideo },
];

export function GlobalPricingView({
  loading,
  error,
  rows = [],
  capabilities = {},
  initialFilter = 'all',
  onRetry,
}) {
  const [activeFilter, setActiveFilter] = useState(initialFilter);
  const visibleRows = useMemo(() => visibleSeedanceModels(rows), [rows]);
  const summaryByModel = useMemo(() => {
    const map = new Map();
    for (const row of visibleRows) {
      if (pricingKind(row) === 'mediaProcessing' || pricingKind(row) === 'webTools') continue;
      map.set(row.model_name, summarizeModelCapabilities(capabilities?.[row.model_name]));
    }
    return map;
  }, [visibleRows, capabilities]);

  const filterChips = useMemo(() => {
    const chips = [];
    for (const filter of PRICING_CAPABILITY_FILTERS) {
      if (!filter.match) continue;
      let count = 0;
      for (const row of visibleRows) {
        const summary = summaryByModel.get(row.model_name);
        if (summary && filter.match(summary)) count += 1;
      }
      if (count > 0) chips.push({ ...filter, count });
    }
    return chips.length > 0 ? [{ id: 'all', label: '全部', count: null }, ...chips] : [];
  }, [visibleRows, summaryByModel]);

  const effectiveFilter = filterChips.some((chip) => chip.id === activeFilter)
    ? activeFilter
    : 'all';

  const filteredRows = useMemo(() => {
    if (effectiveFilter === 'all') return visibleRows;
    const active = PRICING_CAPABILITY_FILTERS.find((item) => item.id === effectiveFilter);
    if (!active?.match) return visibleRows;
    return visibleRows.filter((row) => {
      const summary = summaryByModel.get(row.model_name);
      return Boolean(summary && active.match(summary));
    });
  }, [visibleRows, summaryByModel, effectiveFilter]);

  const sections = useMemo(() => splitPricingRows(filteredRows), [filteredRows]);
  const kinds = ['video', 'image', 'audio', 'text', 'upscale', 'mediaProcessing', 'webTools'];
  const availableKinds = kinds.filter(kind => sections[kind].length > 0);
  const hasDemoPrices = rows.some(row => isDemoNote(row.pricing_note));
  const docsSpecHref = `${beefTVDocsOrigin()}/docs/api/model-specs`;

  return (
    <main className='global-console-page workspace-pricing-page beeftv-workspace'>
      <div className='global-console-shell global-console-shell--compact'>
        <section className='global-workspace' aria-labelledby='pricing-title'>
          <header className='global-workspace-header'>
            <div className='global-workspace-title'><h1 id='pricing-title'>{GLOBAL_PRICING_COPY.title}</h1></div>
          </header>
          <div className='global-workspace-content'>
            <section className='global-data-surface' aria-live='polite'>
              {loading ? <FeedbackState kind='loading' title={GLOBAL_PRICING_COPY.loading} /> : error ? (
                <FeedbackState kind='error' title={GLOBAL_PRICING_COPY.error} onRetry={onRetry} retryLabel={GLOBAL_PRICING_COPY.retry} />
              ) : availableKinds.length === 0 ? (
                <FeedbackState title={isBeefTVSite() ? '暂时没有可展示的模型价格，请稍后再试。' : GLOBAL_PRICING_COPY.empty} />
              ) : <div className='workspace-pricing-sections'>
                {hasDemoPrices && <p className='workspace-pricing-preview-note'>虚拟演示价格</p>}
                {filterChips.length > 0 && (
                  <div className='workspace-pricing-toolbar'>
                    <div className='workspace-pricing-filters' role='toolbar' aria-label='按能力筛选模型'>
                      {filterChips.map((chip) => {
                        const isActive = effectiveFilter === chip.id;
                        return (
                          <button
                            key={chip.id}
                            type='button'
                            className={`workspace-pricing-filter-btn${isActive ? ' is-active' : ''}`}
                            aria-pressed={isActive}
                            onClick={() => setActiveFilter(chip.id)}
                          >
                            <span>{chip.label}</span>
                            {chip.count != null && (
                              <span className='workspace-pricing-filter-count'>{chip.count}</span>
                            )}
                          </button>
                        );
                      })}
                    </div>
                    <span className='workspace-pricing-api-note'>
                      能力标签与 <code>GET /v1/models</code> 实时同步 ·{' '}
                      <a href={docsSpecHref} target='_blank' rel='noopener noreferrer'>
                        完整参数规格
                      </a>
                    </span>
                  </div>
                )}
                {availableKinds.map(kind => <section key={kind} aria-labelledby={`pricing-${kind}-title`}>
                  <h2 id={`pricing-${kind}-title`} className='workspace-pricing-heading'>{GLOBAL_PRICING_COPY.sections[kind].title}</h2>
                  {kind === 'video' ? <VideoTable rows={sections.video} capabilities={capabilities} /> : kind === 'upscale' ? (
                    <UpscaleTable rows={sections.upscale} capabilities={capabilities} />
                  ) : kind === 'mediaProcessing' ? (
                    <MediaProcessingTable entries={sections.mediaProcessing} capabilities={capabilities} />
                  ) : kind === 'webTools' ? (
                    <WebToolsTable entries={sections.webTools} />
                  ) : kind === 'text' ? (
                    <TextTable groups={sections.text} />
                  ) : <ItemTable rows={sections[kind]} kind={kind} capabilities={capabilities} />}
                </section>)}
              </div>}
            </section>
          </div>
        </section>
      </div>
    </main>
  );
}

const GlobalPricing = () => {
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState(false);
  const [rows, setRows] = useState([]);
  const [capabilities, setCapabilities] = useState({});

  const load = () => {
    setLoading(true);
    setError(false);
    API.get('/api/enterprise/prices', { skipErrorHandler: true })
      .then((response) => {
        const models = response?.data?.models;
        if (!Array.isArray(models)) throw new Error('bad payload');
        setRows(models);
        const caps = response?.data?.capabilities;
        setCapabilities(caps && typeof caps === 'object' ? caps : {});
      })
      .catch(() => {
        setError(true);
        setRows([]);
        setCapabilities({});
      })
      .finally(() => setLoading(false));
  };

  useEffect(() => {
    document.title = `模型与价格 | ${siteBrand().title}`;
    document.documentElement.lang = 'zh-CN';
    load();
  }, []);

  return (
    <GlobalPricingView
      loading={loading}
      error={error}
      rows={rows}
      capabilities={capabilities}
      onRetry={load}
    />
  );
};

export default GlobalPricing;
