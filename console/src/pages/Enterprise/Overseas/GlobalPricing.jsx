import FeedbackState from '../../../components/workspace/FeedbackState';
import { formatCNY } from './runtime';
import { beefTVDocsOrigin, isBeefTVGlobalHost, isBeefTVSite, siteBrand } from '../../../helpers/site-brand';
import GlobalUSDPricingView from './GlobalUSDPricingView';
import {
  seedanceDisplayName,
  visibleSeedanceModels,
} from '../../../helpers/seedance-presentation';
export { formatCNY } from './runtime';
import React, {
  Suspense,
  lazy,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import {
  ArrowDown,
  ArrowUp,
  Check,
  Copy,
  GripVertical,
  Pencil,
  RefreshCw,
} from 'lucide-react';
import { UserContext } from '../../../context/User';
import { ENTERPRISE_PRICEBOOK_URL } from '../../Setting/Ratio/enterprise-cny-pricebook-state';
import {
  ENTERPRISE_DISPLAY_KIND_OPTIONS,
  ENTERPRISE_PRICING_DISPLAY_OPTION_KEY,
  ENTERPRISE_PRICING_SECTION_ORDER_OPTION_KEY,
  buildEnterprisePricingDisplayValue,
  buildEnterprisePricingSectionOrderValue,
  resolveOrderedDisplayKinds,
} from '../../Setting/Ratio/enterprise-pricing-display-state';
import {
  DISPLAY_KIND_TO_SECTION_KEY,
  SECTION_KEY_TO_DISPLAY_KIND,
  applyLayoutOverridesToRows,
  collectHiddenAdminModels,
  extractAdminPricingOptions,
  groupEnterprisePricebookItems,
  hasLayoutDraftChanges,
  moveModelGroupToSection,
  moveSectionByStep,
  reorderModelsInSection,
  reorderSectionList,
} from './pricing-admin-state';
import {
  buildOfficialModelPricesOptionValue,
  OFFICIAL_MODEL_PRICES_OPTION_KEY,
} from '../../Setting/Ratio/official-model-price-state';
import { API, invalidateAPIGetCache } from './runtime';

const PricingModelEditorDrawer = lazy(() =>
  import('./PricingModelEditorDrawer'),
);
import '../../GlobalConsole/global-console.css';
import './enterprise-video-pricing.css';
import { formatOfficialDiscountRange } from '../../../helpers/official-price-comparison';
import { videoTokenSecondCNY } from '../../../helpers/video-token-pricing';
import {
  formatImageSizeSummary,
  formatUpscaleFactorLabel,
  parseVideoResolution,
  sortImageTierKeys,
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
    '3d': { title: '3D 模型' },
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
  const rank = resolution => parseVideoResolution(resolution)?.rank ?? Infinity;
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
  'video-depth-anything-small-beeftv': {
    order: 10,
    featureName: 'Video Depth Anything Small',
    project: '视频深度动作捕捉',
    showModelId: true,
  },
  'scene-3d-beeftv': {
    order: 11,
    featureName: '单图 3D 场景重建',
    project: '3D 导演片场重建',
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
    const overridden = DISPLAY_KIND_TO_SECTION_KEY[row.display_kind];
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
  if (DISPLAY_KIND_TO_SECTION_KEY[row?.display_kind]) {
    return DISPLAY_KIND_TO_SECTION_KEY[row.display_kind];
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

const VIDEO_MODEL_PRIORITY = {
  'minimax-h3-beeftv': 0,
  happywan: 10,
  'happywan-prime': 11,
  'happywan-lite': 12,
  'wan3.0-video': 20,
  'wan3.0-video-prime': 21,
  'kling-4.5-preview': 30,
  'seedance-2.5': 40,
  'seedance-2.5-flash': 41,
  'seedance-2.0-fast': 42,
  'seedance-2.0-mini': 43,
  'seedance-2.0': 44,
  'seedance-2.0-portrait': 45,
  'seedance-2.5-portrait': 46,
};

export function videoModelRank(modelName = '') {
  const name = String(modelName).trim().toLowerCase();
  if (Object.prototype.hasOwnProperty.call(VIDEO_MODEL_PRIORITY, name)) {
    return VIDEO_MODEL_PRIORITY[name];
  }
  if (name.startsWith('happywan')) return 19;
  if (name.startsWith('wan3')) return 29;
  if (name.startsWith('kling')) return 39;
  if (name.startsWith('seedance')) return 49;
  if (name.startsWith('minimax-h3') || name.startsWith('minimax')) return 50;
  return 60;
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
      item.row?.display_name?.trim() || item.row?.feature_project?.trim(),
    );
    const sortBucket = customSortRank(item.row) ?? 'default';
    if (item.spec.mergeGroup && !hasCustomPresentation) {
      const sig = `${item.spec.mergeGroup}::${sortBucket}::${mediaProcessingRateKey(item.row)}`;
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
      modelOptions: items.map((entry) => ({
        modelName: entry.row.model_name,
        label: merged
          ? `${featureName} · ${entry.spec.variantLabel || entry.spec.featureName}`
          : entry.spec.featureName,
        row: entry.row,
      })),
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
    '3d': rows.filter((row) => pricingKind(row) === '3d').sort(byAudioOrder),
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
  request: '次', image: '张', song: '首', second: '秒', minute: '分钟', credit: '积分',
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
  const rank = (res) => parseVideoResolution(res)?.rank ?? Infinity;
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

function isPrevisModel(modelName = '') {
  return /^wand-vega-previs-/i.test(String(modelName || '').trim());
}

function previsPriceItems(row) {
  if (!isPrevisModel(row?.model_name) || row?.mode !== 'tokens') return null;
  if (!TOKEN_PROJECTS.some(([key]) => isPositivePrice(row[key]))) return null;
  const items = [];
  for (const [key, project] of TOKEN_PROJECTS) {
    if (isPositivePrice(row[key])) {
      items.push({ spec: '720p', project, value: row[key], unit: TOKEN_UNIT });
    }
  }
  items.push({ spec: '云端渲染', project: '3D 预演渲染', value: 0.21, unit: '分钟' });
  return items;
}

function ModelSortControls({
  label,
  index,
  total,
  disabled = false,
  dragDisabled = false,
  onMoveUp,
  onMoveDown,
}) {
  const sortHint = dragDisabled ? '清除筛选后可调整排序' : undefined;
  return (
    <div className='workspace-pricing-sort-controls' aria-label={`${label} 排序`}>
      <span
        className={`workspace-pricing-drag-handle${dragDisabled || disabled ? ' is-disabled' : ''}`}
        title={sortHint || '拖拽调整顺序或跨分类移动'}
        aria-hidden='true'
      >
        <GripVertical size={13} strokeWidth={1.75} />
      </span>
      <button
        type='button'
        className='workspace-pricing-move-btn'
        disabled={disabled || dragDisabled || index <= 0}
        onClick={onMoveUp}
        aria-label={`上移 ${label}`}
        title={sortHint || '上移'}
      >
        <ArrowUp size={12} strokeWidth={1.75} aria-hidden='true' />
      </button>
      <button
        type='button'
        className='workspace-pricing-move-btn'
        disabled={disabled || dragDisabled || index >= total - 1}
        onClick={onMoveDown}
        aria-label={`下移 ${label}`}
        title={sortHint || '下移'}
      >
        <ArrowDown size={12} strokeWidth={1.75} aria-hidden='true' />
      </button>
    </div>
  );
}

function ComparisonCellContent({
  row,
  video = false,
  editMode = false,
  editDisabled = false,
  dragDisabled = false,
  staged = false,
  currentDisplayKind = '',
  onChangeKind,
  onEdit,
  editLabel = '',
}) {
  if (!editMode || !onEdit) {
    return <OfficialComparison row={row} video={video} />;
  }
  const kindTitle = dragDisabled ? '清除筛选后可调整分类' : undefined;
  return (
    <div className='workspace-pricing-comparison-edit'>
      <div className='workspace-pricing-comparison-edit-top'>
        <OfficialComparison row={row} video={video} />
        <span className='workspace-pricing-comparison-edit-actions'>
          {staged ? <span className='workspace-pricing-staged-badge'>已改</span> : null}
          <button
            type='button'
            className='workspace-pricing-edit-btn'
            disabled={editDisabled}
            onClick={onEdit}
            aria-label={`编辑 ${editLabel || row?.model_name || '价格'}`}
          >
            <Pencil size={12} strokeWidth={1.75} aria-hidden='true' />
            <span>编辑</span>
          </button>
        </span>
      </div>
      {onChangeKind && currentDisplayKind ? (
        <select
          className='workspace-pricing-kind-select'
          value={currentDisplayKind}
          disabled={editDisabled || dragDisabled}
          title={kindTitle}
          aria-label={`调整 ${editLabel || row?.model_name || '模型'} 分类`}
          onChange={(event) => {
            const nextKind = event.target.value;
            if (nextKind && nextKind !== currentDisplayKind) {
              onChangeKind(nextKind);
            }
          }}
        >
          {ENTERPRISE_DISPLAY_KIND_OPTIONS.map((option) => (
            <option key={option.value} value={option.value}>
              {option.label}
            </option>
          ))}
        </select>
      ) : null}
    </div>
  );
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
  const hasUnitPrice = columns[1] === '单价';
  return (
    <div className='workspace-pricing-table-block'>
      <p className='workspace-pricing-scroll-hint'>横滑查看其余列 <span aria-hidden='true'>→</span></p>
      <div className='workspace-pricing-scroll' role='region' aria-label={label} tabIndex={0}>
        <table className={`workspace-pricing-table${text ? ' workspace-pricing-table--text' : ''}${specs ? ' workspace-pricing-table--specs' : ''}${hasUnitPrice ? ' workspace-pricing-table--unit-price' : ''}`}
          style={{ '--pricing-middle-count': middleCount, '--pricing-detail-count': middleCount - 2 }}>
          <colgroup>{allColumns.map((column, index) => (
            <col key={column} className={index === 0 ? 'workspace-pricing-col-model'
              : index === allColumns.length - 1 ? 'workspace-pricing-col-comparison'
                : hasUnitPrice && index === 1 ? 'workspace-pricing-col-price'
                  : hasUnitPrice && index === 2 ? 'workspace-pricing-col-unit' : 'workspace-pricing-col-middle'} />
          ))}</colgroup>
          <thead><tr>{allColumns.map(column => <th scope='col' key={column}>{column}</th>)}</tr></thead>
          {children}
        </table>
      </div>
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
      if (isPositivePrice(row.hdr_per_second_cny?.[resolution])) items.push({
        spec: resolution,
        project: 'HDR 附加费',
        value: row.hdr_per_second_cny[resolution],
        unit: '秒',
        title: '开启 HDR 时按生成视频实际输出秒数另计，参考视频不额外加价',
      });
    }
  }
  if (items.length === 0) {
    const previsItems = previsPriceItems(row);
    if (previsItems) {
      items.push(...previsItems);
    } else if (row.mode === 'tokens' && TOKEN_PROJECTS.some(([key]) => isPositivePrice(row[key]))) {
      for (const [key, project] of TOKEN_PROJECTS) {
        if (isPositivePrice(row[key])) {
          items.push({ spec: '—', project, value: row[key], unit: TOKEN_UNIT });
        }
      }
    } else {
      const customProject = typeof row.feature_project === 'string' ? row.feature_project.trim() : '';
      items.push({ spec: '—', project: customProject || '视频生成', value: row.per_request_cny, unit: unitLabel(row.unit, row.mode === 'per_request' ? '次' : '—') });
    }
  }
  if (isPositivePrice(row.reference_image_cny)) items.push({ spec: '—', project: '参考图片', value: row.reference_image_cny, unit: '张' });
  return items;
}

export function upscalePriceItems(row, capability) {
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
  const factorLabel = formatUpscaleFactorLabel(capability?.media_capabilities?.upscale?.controls?.upscale_factor);
  return [{
    spec: factorLabel || '—',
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

function SectionPricingNotes({ items = [] }) {
  const seen = new Set();
  const visible = items
    .map((item) => ({
      key: item.key,
      label: item.label,
      note: String(item.note || '').trim(),
    }))
    .filter((item) => {
      if (!item.note || isDemoNote(item.note)) return false;
      const dedupeKey = `${item.label}::${item.note}`;
      if (seen.has(dedupeKey)) return false;
      seen.add(dedupeKey);
      return true;
    });
  return visible.map((item) => (
    <p key={item.key} className='workspace-pricing-section-note'>
      {item.label}：{item.note}
    </p>
  ));
}

function modelRowClassName({ editMode, isDragging, dropPosition }) {
  const classes = [];
  if (editMode) classes.push('workspace-pricing-group--editable');
  if (isDragging) classes.push('is-dragging');
  if (dropPosition === 'before') classes.push('is-drop-before');
  if (dropPosition === 'after') classes.push('is-drop-after');
  return classes.length > 0 ? classes.join(' ') : undefined;
}

function modelTrClassName({ editMode, isDragging, dropPosition }) {
  const classes = [];
  if (editMode) classes.push('workspace-pricing-row--editable');
  if (isDragging) classes.push('is-dragging');
  if (dropPosition === 'before') classes.push('is-drop-before');
  if (dropPosition === 'after') classes.push('is-drop-after');
  return classes.length > 0 ? classes.join(' ') : undefined;
}

function dragRowProps({
  editMode,
  dragDisabled,
  editDisabled,
  sectionKey,
  modelNames,
  groupIndex,
  dragHandlers,
}) {
  if (!editMode || !dragHandlers) return {};
  const isDragging =
    dragHandlers.dragging?.type === 'model' &&
    dragHandlers.dragging?.sectionKey === sectionKey &&
    dragHandlers.dragging?.groupIndex === groupIndex;
  const isOver =
    dragHandlers.dropTarget?.type === 'model' &&
    dragHandlers.dropTarget?.sectionKey === sectionKey &&
    dragHandlers.dropTarget?.groupIndex === groupIndex;
  const dropPosition = isOver ? dragHandlers.dropTarget.position : null;
  const canDrag = !dragDisabled && !editDisabled;
  return {
    isDragging,
    dropPosition,
    handlers: {
      draggable: canDrag,
      onDragStart: canDrag
        ? (event) => dragHandlers.onModelDragStart(event, { sectionKey, modelNames, groupIndex })
        : undefined,
      onDragOver: canDrag
        ? (event) => dragHandlers.onModelDragOver(event, { sectionKey, groupIndex })
        : undefined,
      onDrop: canDrag
        ? (event) => dragHandlers.onModelDrop(event, { sectionKey, groupIndex })
        : undefined,
      onDragEnd: dragHandlers.onDragEnd,
    },
  };
}

function isModelGroupStaged(stagedModelNames, modelNames = []) {
  if (!stagedModelNames || stagedModelNames.size === 0) return false;
  return modelNames.some((name) => stagedModelNames.has(name));
}

function stableJSONString(value) {
  if (value === null || typeof value !== 'object') return JSON.stringify(value);
  if (Array.isArray(value)) return `[${value.map(stableJSONString).join(',')}]`;
  const keys = Object.keys(value).sort();
  return `{${keys.map((k) => `${JSON.stringify(k)}:${stableJSONString(value[k])}`).join(',')}}`;
}

function VideoTable({
  rows,
  capabilities,
  editMode = false,
  editDisabled = false,
  stagedModelNames = null,
  dragDisabled = false,
  dragHandlers = null,
  onMoveModel,
  onChangeModelKind,
  onEditModel,
}) {
  const hasTokenVideoRef = rows.some(row =>
    (row.video_token_rates || []).some(rate => isPositivePrice(rate?.input_cny)),
  );
  const noteItems = rows.map((row) => ({
    key: row.model_name,
    label: row.display_name?.trim() || seedanceDisplayName(row.model_name) || row.model_name,
    note: row.pricing_note,
  }));
  return <>
    <PriceTable label='视频模型价格' columns={['模型', '单价', '单位', '分辨率', '计费项目']} specs>
      {rows.map((row, rowIndex) => {
        const items = videoPriceItems(row);
        const cap = capabilities?.[row.model_name];
        const label = row.display_name?.trim() || seedanceDisplayName(row.model_name) || row.model_name;
        const modelNames = [row.model_name];
        const drag = dragRowProps({
          editMode,
          dragDisabled,
          editDisabled,
          sectionKey: 'video',
          modelNames,
          groupIndex: rowIndex,
          dragHandlers,
        });
        return <tbody
          key={row.model_name}
          className={modelRowClassName({ editMode, isDragging: drag.isDragging, dropPosition: drag.dropPosition })}
          {...drag.handlers}
        >{items.map((item, index) => <tr key={index}>
          {index === 0 && <th scope='rowgroup' rowSpan={items.length}>
            <ModelName row={row} video />
            <ModelCapabilityTags capability={cap} />
            {editMode && (
              <ModelSortControls
                label={label}
                index={rowIndex}
                total={rows.length}
                disabled={editDisabled}
                dragDisabled={dragDisabled}
                onMoveUp={() => onMoveModel?.('video', rowIndex, -1)}
                onMoveDown={() => onMoveModel?.('video', rowIndex, 1)}
              />
            )}
          </th>}
          <td><Price value={item.value} title={item.title} /></td><td>{item.unit}</td><td>{item.spec}</td><td>{item.project}</td>
          {index === 0 && <td className='workspace-pricing-comparison-cell' rowSpan={items.length}>
            <ComparisonCellContent
              row={row}
              video
              editMode={editMode}
              editDisabled={editDisabled}
              dragDisabled={dragDisabled}
              staged={isModelGroupStaged(stagedModelNames, modelNames)}
              currentDisplayKind='video'
              onChangeKind={(nextKind) => onChangeModelKind?.('video', modelNames, nextKind)}
              editLabel={label}
              onEdit={() => onEditModel?.([{ modelName: row.model_name, label, row }])}
            />
          </td>}
        </tr>)}</tbody>;
      })}
    </PriceTable>
    {hasTokenVideoRef && <p className='workspace-pricing-section-note'>{VIDEO_TOKEN_REFERENCE_NOTE}</p>}
    <SectionPricingNotes items={noteItems.filter((item) => item.note !== VIDEO_TOKEN_REFERENCE_NOTE)} />
  </>;
}

function UpscaleTable({
  rows,
  capabilities,
  editMode = false,
  editDisabled = false,
  stagedModelNames = null,
  dragDisabled = false,
  dragHandlers = null,
  onMoveModel,
  onChangeModelKind,
  onEditModel,
}) {
  const preparedRows = rows.map((row) => {
    const key = String(row.model_name || '').trim().toLowerCase();
    const fallbackName = UPSCALE_MODELS[key]?.name || '';
    const label = row.display_name?.trim() || fallbackName || row.model_name;
    const cap = capabilities?.[row.model_name];
    return { row, fallbackName, label, cap, items: upscalePriceItems(row, cap) };
  });
  return <>
    <PriceTable label='超分模型价格' columns={['模型', '单价', '单位', '规格', '计费项目']} specs>
      {preparedRows.map(({ row, fallbackName, label, cap, items }, rowIndex) => {
        const modelNames = [row.model_name];
        const drag = dragRowProps({
          editMode,
          dragDisabled,
          editDisabled,
          sectionKey: 'upscale',
          modelNames,
          groupIndex: rowIndex,
          dragHandlers,
        });
        return (
          <tbody
            key={row.model_name}
            className={modelRowClassName({ editMode, isDragging: drag.isDragging, dropPosition: drag.dropPosition })}
            {...drag.handlers}
          >{items.map((item, index) => <tr key={index}>
            {index === 0 && <th scope='rowgroup' rowSpan={items.length}>
              <ModelName row={row} fallbackName={fallbackName} />
              <ModelCapabilityTags capability={cap} />
              {editMode && (
                <ModelSortControls
                  label={label}
                  index={rowIndex}
                  total={preparedRows.length}
                  disabled={editDisabled}
                  dragDisabled={dragDisabled}
                  onMoveUp={() => onMoveModel?.('upscale', rowIndex, -1)}
                  onMoveDown={() => onMoveModel?.('upscale', rowIndex, 1)}
                />
              )}
            </th>}
            <td>{item.invoiceBilling ? <span className='workspace-pricing-money' title={item.title}>按实账结算</span> : <Price value={item.value} title={item.title} />}</td>
            <td>{item.unit}</td>
            <td>{item.spec}</td>
            <td>{item.project}</td>
            {index === 0 && <td className='workspace-pricing-comparison-cell' rowSpan={items.length}>
              <ComparisonCellContent
                row={row}
                video
                editMode={editMode}
                editDisabled={editDisabled}
                dragDisabled={dragDisabled}
                staged={isModelGroupStaged(stagedModelNames, modelNames)}
                currentDisplayKind='upscale'
                onChangeKind={(nextKind) => onChangeModelKind?.('upscale', modelNames, nextKind)}
                editLabel={label}
                onEdit={() => onEditModel?.([{ modelName: row.model_name, label, row }])}
              />
            </td>}
          </tr>)}</tbody>
        );
      })}
    </PriceTable>
    <SectionPricingNotes items={preparedRows.map(({ row, label }) => ({ key: row.model_name, label, note: row.pricing_note }))} />
  </>;
}

function MediaProcessingTable({
  entries,
  capabilities = {},
  editMode = false,
  editDisabled = false,
  stagedModelNames = null,
  dragDisabled = false,
  dragHandlers = null,
  onMoveModel,
  onChangeModelKind,
  onEditModel,
}) {
  return <>
    <PriceTable label='媒体处理价格' columns={['功能', '单价', '单位', '分辨率', '计费项目']} specs>
      {entries.map((entry, entryIndex) => {
        const modelNames = entry.modelOptions?.length
          ? entry.modelOptions.map((o) => o.modelName)
          : [entry.row.model_name];
        const drag = dragRowProps({
          editMode,
          dragDisabled,
          editDisabled,
          sectionKey: 'mediaProcessing',
          modelNames,
          groupIndex: entryIndex,
          dragHandlers,
        });
        return <tbody
          key={entry.key}
          className={modelRowClassName({ editMode, isDragging: drag.isDragging, dropPosition: drag.dropPosition })}
          {...drag.handlers}
        >{entry.items.map((item, index) => <tr key={index}>
          {index === 0 && <th scope='rowgroup' rowSpan={entry.items.length}>
            {entry.showModelId ? <><ModelName row={entry.row} fallbackName={entry.featureName} /><ModelCapabilityTags capability={capabilities?.[entry.row.model_name]} /></> : <div className='workspace-pricing-model'><strong>{entry.featureName}</strong></div>}
            {editMode && (
              <ModelSortControls
                label={entry.featureName}
                index={entryIndex}
                total={entries.length}
                disabled={editDisabled}
                dragDisabled={dragDisabled}
                onMoveUp={() => onMoveModel?.('mediaProcessing', entryIndex, -1)}
                onMoveDown={() => onMoveModel?.('mediaProcessing', entryIndex, 1)}
              />
            )}
          </th>}
          <td><Price value={item.value} /></td><td>{item.unit}</td><td>{item.spec}</td><td>{item.project}</td>
          {index === 0 && <td className='workspace-pricing-comparison-cell' rowSpan={entry.items.length}>
            <ComparisonCellContent
              row={entry.row}
              video
              editMode={editMode}
              editDisabled={editDisabled}
              dragDisabled={dragDisabled}
              staged={isModelGroupStaged(stagedModelNames, modelNames)}
              currentDisplayKind='media_processing'
              onChangeKind={(nextKind) => onChangeModelKind?.('mediaProcessing', modelNames, nextKind)}
              editLabel={entry.featureName}
              onEdit={() =>
                onEditModel?.(
                  entry.modelOptions?.length
                    ? entry.modelOptions
                    : [{ modelName: entry.row.model_name, label: entry.featureName, row: entry.row }],
                )
              }
            />
          </td>}
        </tr>)}</tbody>;
      })}
    </PriceTable>
    <SectionPricingNotes items={entries.map((entry) => ({ key: entry.key, label: entry.featureName, note: entry.row?.pricing_note }))} />
  </>;
}

function WebToolsTable({
  entries,
  editMode = false,
  editDisabled = false,
  stagedModelNames = null,
  dragDisabled = false,
  dragHandlers = null,
  onMoveModel,
  onChangeModelKind,
  onEditModel,
}) {
  return <>
    <PriceTable label='联网搜索价格' columns={['功能', '单价', '单位', '计费项目']}>
      <tbody>{entries.map((entry, entryIndex) => {
        const modelNames = [entry.row.model_name];
        const drag = dragRowProps({
          editMode,
          dragDisabled,
          editDisabled,
          sectionKey: 'webTools',
          modelNames,
          groupIndex: entryIndex,
          dragHandlers,
        });
        return <tr
          key={entry.key}
          className={modelTrClassName({ editMode, isDragging: drag.isDragging, dropPosition: drag.dropPosition })}
          {...drag.handlers}
        >
          <th scope='row'>
            <div className='workspace-pricing-model'><strong>{entry.featureName}</strong></div>
            {editMode && (
              <ModelSortControls
                label={entry.featureName}
                index={entryIndex}
                total={entries.length}
                disabled={editDisabled}
                dragDisabled={dragDisabled}
                onMoveUp={() => onMoveModel?.('webTools', entryIndex, -1)}
                onMoveDown={() => onMoveModel?.('webTools', entryIndex, 1)}
              />
            )}
          </th>
          <td><Price value={entry.value} /></td>
          <td>{entry.unit}</td>
          <td>{entry.project}</td>
          <td className='workspace-pricing-comparison-cell'>
            <ComparisonCellContent
              row={entry.row}
              editMode={editMode}
              editDisabled={editDisabled}
              dragDisabled={dragDisabled}
              staged={isModelGroupStaged(stagedModelNames, modelNames)}
              currentDisplayKind='web_tools'
              onChangeKind={(nextKind) => onChangeModelKind?.('webTools', modelNames, nextKind)}
              editLabel={entry.featureName}
              onEdit={() => onEditModel?.([{ modelName: entry.row.model_name, label: entry.featureName, row: entry.row }])}
            />
          </td>
        </tr>;
      })}</tbody>
    </PriceTable>
    <SectionPricingNotes items={entries.map((entry) => ({ key: entry.key, label: entry.featureName, note: entry.row?.pricing_note }))} />
  </>;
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

function singleStandardImageItems(row) {
  const table = row?.image_price_table;
  const output = table?.output;
  if (!output || typeof output !== 'object') return null;
  const qualities = Object.keys(output).filter((q) => output[q] && typeof output[q] === 'object');
  if (qualities.length !== 1 || qualities[0] !== 'standard') return null;
  if (table.default_quality && table.default_quality !== 'standard') return null;
  const standard = output.standard;
  const sizes = sortImageTierKeys(Object.keys(standard).filter((size) => isPrice(standard[size])));
  if (sizes.length === 0) return null;
  const items = sizes.map((size) => ({
    spec: size,
    project: '图像生成',
    unit: '张',
    value: Number(standard[size]),
  }));
  if (isPrice(table.reference)) {
    const freeRefs = Number(table.free_reference_images ?? row.free_reference_images ?? 0);
    const refSpec = freeRefs === 1
      ? '首张免费，第2张起'
      : freeRefs > 1
        ? `前${freeRefs}张免费，第${freeRefs + 1}张起`
        : '每张';
    items.push({
      spec: refSpec,
      project: row.model_name === 'kling-image-4.0' ? '参考图 / 主体' : '参考图',
      unit: '张',
      value: Number(table.reference),
      freeLabel: true,
    });
  }
  return items;
}

function ImageBillingDetails({ row }) {
  const table = row.image_price_table;
  const tier = defaultImageTier(table);
  const labels = { low: '低', medium: '中', high: '高', xhigh: '超高', max: '极致', standard: '标准' };
  const preferredQualities = ['low', 'medium', 'high', 'xhigh', 'max', 'standard'];
  const qualityKeys = [
    ...preferredQualities.filter((quality) => table.output[quality]),
    ...Object.keys(table.output).filter((quality) => !preferredQualities.includes(quality) && table.output[quality]),
  ];
  const outputSizes = qualityKeys.flatMap((quality) => Object.keys(table.output[quality] || {}));
  const tierSizes = sortImageTierKeys(['1K', '2K', '4K', ...outputSizes, table.default_size]);
  return <details className='workspace-pricing-details workspace-image-pricing-details'>
    <summary aria-label={`${row.model_name} 质量与尺寸价格`}>质量与尺寸价格</summary>
    <div>
      <table className='workspace-image-tier-table'>
        <caption>{tier.spec} · 每张输出图像</caption>
        <thead><tr><th scope='col'>质量</th>{tierSizes.map(size => <th scope='col' key={size}>{size}</th>)}</tr></thead>
        <tbody>{qualityKeys.map(quality => <tr key={quality}>
          <th scope='row'>{labels[quality] || quality} <small>{quality}</small></th>
          {tierSizes.map(size => <td key={size}>{isPrice(table.output[quality]?.[size]) ? <Price value={table.output[quality][size]} /> : '未开放'}</td>)}
        </tr>)}</tbody>
      </table>
      {table.default_quality === 'auto' && table.auto_quality && <p>auto 按 {table.auto_quality} 计费。</p>}
      <p>按每张输出图像计费；参考图或蒙版另计。</p>
      {[row.pricing_note, row.official_comparison_note].filter(note => note && !isDemoNote(note)).map((note, index) => <p key={index}>{note}</p>)}
    </div>
  </details>;
}

function itemPrices(row, kind, capability = null) {
  const previsItems = previsPriceItems(row);
  if (previsItems) return previsItems;
  const seedreamItems = kind === 'image' && seedreamPriceItems(row);
  if (seedreamItems) return seedreamItems;
  if (kind === 'image' && row.model_name === 'kling-long-image-4.0') {
    const table = row.image_price_table;
    const output = table?.output || {};
    const modes = [
      ['webpage', '网页设计'],
      ['ecommerce_short', '电商详情页·短'],
      ['ecommerce_medium', '电商详情页·中'],
      ['ecommerce_long', '电商详情页·长'],
    ];
    const longItems = [];
    for (const [quality, label] of modes) {
      for (const size of ['1K', '2K']) {
        if (isPrice(output[quality]?.[size])) {
          longItems.push({
            spec: `${label} ${size}`,
            project: '长图生成',
            unit: '张',
            value: Number(output[quality][size]),
          });
        }
      }
    }
    if (isPrice(table?.reference)) {
      longItems.push({
        spec: '每张',
        project: '参考图',
        unit: '张',
        value: Number(table.reference),
        freeLabel: true,
      });
    }
    if (longItems.length > 0) return longItems;
  }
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
  const standardItems = kind === 'image' && singleStandardImageItems(row);
  if (standardItems) return standardItems;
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
  const fallbackUnit = kind === 'image' ? '张' : kind === '3d' ? '积分' : /music/i.test(row.model_name) ? '首' : '次';
  const customProject = typeof row.feature_project === 'string' ? row.feature_project.trim() : '';
  const audioProject = AUDIO_MODEL_PROJECTS[String(row.model_name || '').trim().toLowerCase()];
  const defaultProject = kind === 'image'
    ? '图像生成'
    : kind === '3d'
      ? '3D 模型生成'
      : row.unit === 'song' || /music/i.test(row.model_name)
        ? '音乐生成'
        : audioProject || (kind === 'audio' ? '音频处理' : '模型调用');
  const sizeSpec = kind === 'image' ? formatImageSizeSummary(capability?.image_capabilities?.size) : '';
  return [{
    spec: sizeSpec || undefined,
    project: customProject || defaultProject,
    value: row.per_request_cny,
    unit: unitLabel(row.unit, fallbackUnit),
  }];
}

function ItemTable({
  rows,
  kind,
  capabilities,
  editMode = false,
  editDisabled = false,
  stagedModelNames = null,
  dragDisabled = false,
  dragHandlers = null,
  indexOffset = 0,
  totalCount = null,
  onMoveModel,
  onChangeModelKind,
  onEditModel,
}) {
  const isInlineStandardImage = (row) =>
    kind === 'image' && Boolean(singleStandardImageItems(row));
  const rowHasTierDetails = (row) =>
    kind === 'image' &&
    !SEEDREAM_MODELS[row.model_name] &&
    row.model_name !== 'midjourney-v8.2' &&
    row.model_name !== 'kling-long-image-4.0' &&
    !isInlineStandardImage(row) &&
    Boolean(defaultImageTier(row.image_price_table));
  const hasSpecs = rows.some(row =>
    row.resolution ||
    row.quality ||
    isPrevisModel(row.model_name) ||
    (kind === 'image' && (
      SEEDREAM_MODELS[row.model_name] ||
      isInlineStandardImage(row) ||
      defaultImageTier(row.image_price_table) ||
      Boolean(formatImageSizeSummary(capabilities?.[row.model_name]?.image_capabilities?.size))
    )),
  );
  const columns = ['模型', '单价', '单位', ...(hasSpecs ? ['规格'] : []), '计费项目'];
  const noteItems = rows
    .filter((row) => !rowHasTierDetails(row))
    .map((row) => ({
      key: row.model_name,
      label: row.display_name?.trim() || SEEDREAM_MODELS[row.model_name]?.name || row.model_name,
      note: row.pricing_note,
    }));
  const displayKind = SECTION_KEY_TO_DISPLAY_KIND[kind] || kind;
  const total = totalCount ?? rows.length;
  return <><PriceTable label={`${GLOBAL_PRICING_COPY.sections[kind].title}价格`} columns={columns} specs={hasSpecs}>
    {rows.map((row, rowIndex) => {
      const groupIndex = indexOffset + rowIndex;
      const cap = capabilities?.[row.model_name];
      const items = itemPrices(row, kind, cap);
      const hasTiers = rowHasTierDetails(row);
      const label = row.display_name?.trim() || SEEDREAM_MODELS[row.model_name]?.name || row.model_name;
      const modelNames = [row.model_name];
      const drag = dragRowProps({
        editMode,
        dragDisabled,
        editDisabled,
        sectionKey: kind,
        modelNames,
        groupIndex,
        dragHandlers,
      });
      return <tbody
        key={row.model_name}
        className={modelRowClassName({ editMode, isDragging: drag.isDragging, dropPosition: drag.dropPosition })}
        {...drag.handlers}
      >{items.map((item, index) => <tr key={index}>
        {index === 0 && <th scope='rowgroup' rowSpan={items.length}>
          <ModelName row={row} />
          <ModelCapabilityTags capability={cap} />
          {editMode && (
            <ModelSortControls
              label={label}
              index={rowIndex}
              total={total}
              disabled={editDisabled}
              dragDisabled={dragDisabled}
              onMoveUp={() => onMoveModel?.(kind, groupIndex, -1)}
              onMoveDown={() => onMoveModel?.(kind, groupIndex, 1)}
            />
          )}
        </th>}
        <td>{item.tiered && !isPrice(item.value) ? '未开放' : item.freeLabel && isPrice(item.value) && Number(item.value) === 0 ? <span className='workspace-pricing-money'>免费</span> : <Price value={item.value} />}</td><td>{item.unit}</td>
        {hasSpecs && <td>{item.spec || [row.resolution, row.quality].filter(Boolean).join(' / ') || '—'}{item.autoQuality && <small className='workspace-image-auto-note'>按 {item.autoQuality} 计费</small>}{item.defaultNote && <small className='workspace-image-auto-note'>{item.defaultNote}</small>}</td>}
        <td>{item.project}</td>
        {index === 0 && <td className='workspace-pricing-comparison-cell' rowSpan={items.length}>
          <ComparisonCellContent
            row={row}
            editMode={editMode}
            editDisabled={editDisabled}
            dragDisabled={dragDisabled}
            staged={isModelGroupStaged(stagedModelNames, modelNames)}
            currentDisplayKind={displayKind}
            onChangeKind={(nextKind) => onChangeModelKind?.(kind, modelNames, nextKind)}
            editLabel={label}
            onEdit={() => onEditModel?.([{ modelName: row.model_name, label, row }])}
          />
        </td>}
      </tr>)}{hasTiers && <tr className='workspace-pricing-details-row'><td colSpan={columns.length + 1}>
        <ImageBillingDetails row={row} />
      </td></tr>}</tbody>;
    })}
  </PriceTable>
  <SectionPricingNotes items={noteItems} />
  </>;
}

function TextTable({
  groups,
  editMode = false,
  editDisabled = false,
  stagedModelNames = null,
  dragDisabled = false,
  dragHandlers = null,
  onMoveModel,
  onChangeModelKind,
  onEditModel,
}) {
  const rows = groups.flatMap(group => group.rows);
  const tokens = rows.filter(row => row.mode !== 'per_request');
  const requests = rows.filter(row => row.mode === 'per_request');
  const tokensTotal = tokens.length;
  return <>
    {tokens.length > 0 && <>
      <PriceTable label='文本模型价格' columns={['模型', '输入', '输出', '缓存读取', '缓存写入', '单位']} text>
        <tbody>{tokens.map((row, rowIndex) => {
          const label = row.display_name?.trim() || row.model_name;
          const modelNames = [row.model_name];
          const drag = dragRowProps({
            editMode,
            dragDisabled,
            editDisabled,
            sectionKey: 'text',
            modelNames,
            groupIndex: rowIndex,
            dragHandlers,
          });
          return <tr
            key={row.model_name}
            className={modelTrClassName({ editMode, isDragging: drag.isDragging, dropPosition: drag.dropPosition })}
            {...drag.handlers}
          >
            <th scope='row'>
              <ModelName row={row} />
              {editMode && (
                <ModelSortControls
                  label={label}
                  index={rowIndex}
                  total={tokensTotal}
                  disabled={editDisabled}
                  dragDisabled={dragDisabled}
                  onMoveUp={() => onMoveModel?.('text', rowIndex, -1)}
                  onMoveDown={() => onMoveModel?.('text', rowIndex, 1)}
                />
              )}
            </th>
            {TOKEN_PROJECTS.map(([key]) => <td key={key}><Price value={row[key]} /></td>)}
            <td>{TOKEN_UNIT}</td>
            <td className='workspace-pricing-comparison-cell'>
              <ComparisonCellContent
                row={row}
                editMode={editMode}
                editDisabled={editDisabled}
                dragDisabled={dragDisabled}
                staged={isModelGroupStaged(stagedModelNames, modelNames)}
                currentDisplayKind='text'
                onChangeKind={(nextKind) => onChangeModelKind?.('text', modelNames, nextKind)}
                editLabel={label}
                onEdit={() => onEditModel?.([{ modelName: row.model_name, label, row }])}
              />
            </td>
          </tr>;
        })}</tbody>
      </PriceTable>
      <SectionPricingNotes items={tokens.map((row) => ({ key: row.model_name, label: row.display_name?.trim() || row.model_name, note: row.pricing_note }))} />
    </>}
    {requests.length > 0 && (
      <ItemTable
        rows={requests}
        kind='text'
        editMode={editMode}
        editDisabled={editDisabled}
        stagedModelNames={stagedModelNames}
        dragDisabled={dragDisabled}
        dragHandlers={dragHandlers}
        indexOffset={tokens.length}
        totalCount={requests.length}
        onMoveModel={onMoveModel}
        onChangeModelKind={onChangeModelKind}
        onEditModel={onEditModel}
      />
    )}
  </>;
}

const PRICING_FILTERS = [
  { id: 'image', label: '图像模型', kind: 'image' },
  { id: 'video', label: '视频模型', kind: 'video' },
  { id: '3d', label: '3D 模型', kind: '3d' },
  { id: 'audio', label: '音频模型', kind: 'audio' },
  { id: 'text', label: '文本模型', kind: 'text' },
  { id: 'image4k', label: '4K 图像', kind: 'image', flag: 'image4k' },
  { id: 'video1080pPlus', label: '1080P+ 视频', kind: 'video', flag: 'video1080pPlus' },
  { id: 'upscale', label: '超分模型', kind: 'upscale' },
  { id: 'mediaProcessing', label: '媒体处理模型', kind: 'mediaProcessing' },
];

function sectionGroupModelNames(sections, sectionKey) {
  if (sectionKey === 'mediaProcessing') {
    return (sections.mediaProcessing || []).map((entry) =>
      entry.modelOptions?.length
        ? entry.modelOptions.map((o) => o.modelName)
        : [entry.row.model_name],
    );
  }
  if (sectionKey === 'webTools') {
    return (sections.webTools || []).map((entry) => [entry.row.model_name]);
  }
  if (sectionKey === 'text') {
    const rows = (sections.text || []).flatMap((group) => group.rows);
    const tokens = rows.filter((row) => row.mode !== 'per_request');
    const requests = rows.filter((row) => row.mode === 'per_request');
    return [...tokens, ...requests].map((row) => [row.model_name]);
  }
  return (sections[sectionKey] || []).map((row) => [row.model_name]);
}

export function GlobalPricingView({
  loading,
  error,
  rows = [],
  capabilities = {},
  sectionOrder = [],
  initialFilter = 'all',
  onRetry,
  canEdit = false,
  editMode = false,
  adminLoading = false,
  adminError = '',
  hiddenModels = null,
  hasAnyDraftChanges = false,
  stagedModelNames = null,
  savingLayout = false,
  layoutError = '',
  onSaveLayout,
  onDiscardLayout,
  onMoveSection,
  onReorderSections,
  onMoveModelInSection,
  onReorderModelsInSection,
  onChangeModelKind,
  onMoveModelToSection,
  onToggleEditMode,
  onReloadAdmin,
  onEditModel,
}) {
  const [activeFilter, setActiveFilter] = useState(initialFilter);
  const [showHiddenPanel, setShowHiddenPanel] = useState(false);
  const [hiddenSearch, setHiddenSearch] = useState('');
  const dragRef = useRef(null);
  const [dragging, setDragging] = useState(null);
  const [dropTarget, setDropTarget] = useState(null);

  const visibleRows = useMemo(() => visibleSeedanceModels(rows), [rows]);
  const filterChips = useMemo(() => PRICING_FILTERS.map(filter => {
    const matches = visibleRows.filter(row =>
      pricingKind(row) === filter.kind &&
      (!filter.flag || summarizeModelCapabilities(capabilities?.[row.model_name]).flags[filter.flag]),
    );
    return { ...filter, matches };
  }), [visibleRows, capabilities]);

  const activeChip = filterChips.find(chip => chip.id === activeFilter && chip.matches.length > 0);
  const filteredRows = activeChip?.matches ?? visibleRows;

  const allSections = useMemo(() => splitPricingRows(visibleRows), [visibleRows]);
  const sections = useMemo(
    () => (activeChip ? splitPricingRows(filteredRows) : allSections),
    [activeChip, filteredRows, allSections],
  );
  const orderedDisplayKinds = useMemo(
    () => resolveOrderedDisplayKinds(sectionOrder),
    [sectionOrder],
  );
  const kinds = useMemo(
    () =>
      orderedDisplayKinds
        .map((dk) => DISPLAY_KIND_TO_SECTION_KEY[dk])
        .filter((key) => Boolean(key && GLOBAL_PRICING_COPY.sections[key])),
    [orderedDisplayKinds],
  );
  const availableKinds = kinds.filter(kind => sections[kind].length > 0);
  const hasDemoPrices = rows.some(row => isDemoNote(row.pricing_note));
  const docsSpecHref = `${beefTVDocsOrigin()}/docs/api/model-specs`;
  const effectiveEditMode = Boolean(canEdit && editMode);
  const editDisabled = adminLoading || Boolean(adminError) || savingLayout;
  const sortDisabled = Boolean(activeChip) || editDisabled;
  const hiddenTotal = hiddenModels?.total || 0;

  const clearDragState = useCallback(() => {
    dragRef.current = null;
    setDragging(null);
    setDropTarget(null);
  }, []);

  const dragHandlers = useMemo(() => {
    if (!effectiveEditMode) return null;
    return {
      dragging,
      dropTarget,
      onDragEnd: clearDragState,
      onModelDragStart: (event, payload) => {
        if (sortDisabled) {
          event.preventDefault();
          return;
        }
        event.stopPropagation();
        const next = { type: 'model', ...payload };
        dragRef.current = next;
        setDragging(next);
        if (event.dataTransfer) {
          event.dataTransfer.effectAllowed = 'move';
          try {
            event.dataTransfer.setData('text/plain', payload.modelNames.join(','));
          } catch {
            // Ignore restricted dataTransfer environments.
          }
        }
      },
      onModelDragOver: (event, { sectionKey, groupIndex }) => {
        const current = dragRef.current;
        if (!current || current.type !== 'model' || sortDisabled) return;
        event.preventDefault();
        event.stopPropagation();
        if (event.dataTransfer) event.dataTransfer.dropEffect = 'move';
        const rect = event.currentTarget.getBoundingClientRect();
        const position = event.clientY < rect.top + rect.height / 2 ? 'before' : 'after';
        if (
          dropTarget?.type !== 'model' ||
          dropTarget?.sectionKey !== sectionKey ||
          dropTarget?.groupIndex !== groupIndex ||
          dropTarget?.position !== position
        ) {
          setDropTarget({ type: 'model', sectionKey, groupIndex, position });
        }
      },
      onModelDrop: (event, { sectionKey, groupIndex }) => {
        const current = dragRef.current;
        if (!current || current.type !== 'model' || sortDisabled) {
          clearDragState();
          return;
        }
        event.preventDefault();
        event.stopPropagation();
        const rect = event.currentTarget.getBoundingClientRect();
        const position = event.clientY < rect.top + rect.height / 2 ? 'before' : 'after';
        const targetGroups = sectionGroupModelNames(sections, sectionKey);
        if (current.sectionKey === sectionKey) {
          let toIndex = position === 'before' ? groupIndex : groupIndex + 1;
          if (current.groupIndex < toIndex) toIndex -= 1;
          toIndex = Math.max(0, Math.min(targetGroups.length - 1, toIndex));
          if (toIndex !== current.groupIndex) {
            onReorderModelsInSection?.(sectionKey, current.groupIndex, toIndex, targetGroups);
          }
        } else {
          const insertIndex = position === 'before' ? groupIndex : groupIndex + 1;
          const targetDisplayKind = SECTION_KEY_TO_DISPLAY_KIND[sectionKey];
          onMoveModelToSection?.(current.modelNames, targetDisplayKind, targetGroups, insertIndex);
        }
        clearDragState();
      },
      onSectionDragStart: (event, sectionKey) => {
        if (sortDisabled) {
          event.preventDefault();
          return;
        }
        const displayKind = SECTION_KEY_TO_DISPLAY_KIND[sectionKey];
        const next = { type: 'section', sectionKey, displayKind };
        dragRef.current = next;
        setDragging(next);
        if (event.dataTransfer) {
          event.dataTransfer.effectAllowed = 'move';
          try {
            event.dataTransfer.setData('text/plain', displayKind);
          } catch {
            // Ignore restricted dataTransfer environments.
          }
        }
      },
      onSectionDragOver: (event, sectionKey) => {
        const current = dragRef.current;
        if (!current || sortDisabled) return;
        event.preventDefault();
        if (event.dataTransfer) event.dataTransfer.dropEffect = 'move';
        if (current.type === 'section') {
          if (current.sectionKey === sectionKey) return;
          const rect = event.currentTarget.getBoundingClientRect();
          const position = event.clientY < rect.top + rect.height / 2 ? 'before' : 'after';
          if (
            dropTarget?.type !== 'section' ||
            dropTarget?.sectionKey !== sectionKey ||
            dropTarget?.position !== position
          ) {
            setDropTarget({ type: 'section', sectionKey, position });
          }
        } else if (current.type === 'model' && current.sectionKey !== sectionKey) {
          if (
            dropTarget?.type !== 'section-model' ||
            dropTarget?.sectionKey !== sectionKey
          ) {
            setDropTarget({ type: 'section-model', sectionKey });
          }
        }
      },
      onSectionDrop: (event, sectionKey) => {
        const current = dragRef.current;
        if (!current || sortDisabled) {
          clearDragState();
          return;
        }
        event.preventDefault();
        if (current.type === 'section' && current.sectionKey !== sectionKey) {
          const rect = event.currentTarget.getBoundingClientRect();
          const position = event.clientY < rect.top + rect.height / 2 ? 'before' : 'after';
          const toDisplayKind = SECTION_KEY_TO_DISPLAY_KIND[sectionKey];
          onReorderSections?.(current.displayKind, toDisplayKind, position);
        } else if (current.type === 'model' && current.sectionKey !== sectionKey) {
          const targetDisplayKind = SECTION_KEY_TO_DISPLAY_KIND[sectionKey];
          const targetGroups = sectionGroupModelNames(allSections, sectionKey);
          onMoveModelToSection?.(current.modelNames, targetDisplayKind, targetGroups, null);
        }
        clearDragState();
      },
    };
  }, [
    effectiveEditMode,
    dragging,
    dropTarget,
    sortDisabled,
    sections,
    allSections,
    clearDragState,
    onReorderModelsInSection,
    onMoveModelToSection,
    onReorderSections,
  ]);

  const handleMoveModel = useCallback(
    (sectionKey, groupIndex, delta) => {
      const targetGroups = sectionGroupModelNames(sections, sectionKey);
      onMoveModelInSection?.(sectionKey, groupIndex, delta, targetGroups);
    },
    [sections, onMoveModelInSection],
  );

  const handleChangeModelKind = useCallback(
    (fromSectionKey, modelNames, nextDisplayKind) => {
      const targetSectionKey = DISPLAY_KIND_TO_SECTION_KEY[nextDisplayKind];
      const targetGroups = targetSectionKey ? sectionGroupModelNames(allSections, targetSectionKey) : [];
      onChangeModelKind?.(fromSectionKey, modelNames, nextDisplayKind, targetGroups);
    },
    [allSections, onChangeModelKind],
  );
  const hiddenNeedle = hiddenSearch.trim().toLowerCase();
  const filteredUnpriced = useMemo(
    () =>
      (hiddenModels?.unpricedItems || []).filter(
        (item) =>
          !hiddenNeedle ||
          item.model_name.toLowerCase().includes(hiddenNeedle) ||
          (item.price_key || '').toLowerCase().includes(hiddenNeedle),
      ),
    [hiddenModels?.unpricedItems, hiddenNeedle],
  );
  const filteredHiddenPriced = useMemo(
    () =>
      (hiddenModels?.hiddenPriced || []).filter(
        (item) =>
          !hiddenNeedle || item.model_name.toLowerCase().includes(hiddenNeedle),
      ),
    [hiddenModels?.hiddenPriced, hiddenNeedle],
  );

  const renderAdminBar = () => {
    if (!effectiveEditMode) return null;
    return (
      <div className='workspace-pricing-admin-wrap'>
        <div className='workspace-pricing-admin-bar' role='region' aria-label='价格编辑模式'>
          <div className='workspace-pricing-admin-status'>
            {adminLoading ? (
              <span>正在加载管理员价目表…</span>
            ) : adminError ? (
              <span className='workspace-pricing-admin-error'>
                加载管理员价目失败：{adminError}
              </span>
            ) : (
              <div className='workspace-pricing-admin-status-stack'>
                <span>
                  {hasAnyDraftChanges
                    ? '有未保存的改动（价格 / 排序 / 分类）· 点击右侧「保存改动」统一生效'
                    : '编辑模式 · 可直接拖拽或上下排序、切换分类、点「编辑」改价，完成后统一点击顶部「保存改动」'}
                </span>
                {layoutError ? (
                  <span className='workspace-pricing-admin-error' role='alert'>
                    保存失败：{layoutError}
                  </span>
                ) : null}
              </div>
            )}
          </div>
          <div className='workspace-pricing-admin-actions'>
            {hasAnyDraftChanges && !adminLoading && !adminError ? (
              <>
                <button
                  type='button'
                  className='workspace-pricing-filter-btn'
                  disabled={savingLayout}
                  onClick={onDiscardLayout}
                >
                  放弃改动
                </button>
                <button
                  type='button'
                  className='workspace-pricing-save-layout-btn'
                  disabled={savingLayout}
                  onClick={onSaveLayout}
                >
                  {savingLayout ? '正在保存…' : '保存改动'}
                </button>
              </>
            ) : null}
            {hiddenTotal > 0 && !adminLoading && !adminError ? (
              <button
                type='button'
                className={`workspace-pricing-filter-btn${showHiddenPanel ? ' is-active' : ''}`}
                aria-pressed={showHiddenPanel}
                onClick={() => setShowHiddenPanel((prev) => !prev)}
              >
                <span>未展示 / 待定价</span>
                <span className='workspace-pricing-filter-count'>{hiddenTotal}</span>
              </button>
            ) : null}
            <button
              type='button'
              className='workspace-pricing-filter-btn'
              disabled={adminLoading}
              onClick={onReloadAdmin}
            >
              <RefreshCw size={12} strokeWidth={1.75} aria-hidden='true' />
              <span>{adminError ? '重试' : '刷新'}</span>
            </button>
            <a className='workspace-pricing-admin-link' href='/console/setting?tab=ratio'>
              高级设置
            </a>
          </div>
        </div>
        {showHiddenPanel && hiddenTotal > 0 && !adminLoading && !adminError ? (
          <div className='workspace-pricing-hidden-panel'>
            <div className='workspace-pricing-hidden-head'>
              <strong>未在上方表格展示的企业模型（{hiddenTotal}）</strong>
              {hiddenTotal > 6 ? (
                <input
                  type='search'
                  className='workspace-pricing-hidden-search'
                  placeholder='搜索模型 ID'
                  aria-label='搜索未展示模型'
                  value={hiddenSearch}
                  onChange={(e) => setHiddenSearch(e.target.value)}
                />
              ) : null}
            </div>
            {filteredUnpriced.length > 0 ? (
              <div className='workspace-pricing-hidden-group'>
                <p className='workspace-pricing-hidden-subhead'>
                  待定价模型（{filteredUnpriced.length}）
                </p>
                <div className='workspace-pricing-hidden-list'>
                  {filteredUnpriced.map((item) => (
                    <div key={item.model_name} className='workspace-pricing-hidden-item'>
                      <div className='workspace-pricing-hidden-meta'>
                        <code>{item.model_name}</code>
                        <span>
                          {item.billing === 'tokens'
                            ? '按 Token'
                            : item.billing === 'video'
                              ? '按视频（需高级设置）'
                              : '按次 / 固定'}
                        </span>
                      </div>
                      {item.billing === 'video' ? (
                        <a
                          className='workspace-pricing-edit-btn'
                          href='/console/setting?tab=ratio'
                        >
                          去高级设置
                        </a>
                      ) : (
                        <button
                          type='button'
                          className='workspace-pricing-edit-btn'
                          onClick={() =>
                            onEditModel?.([
                              { modelName: item.model_name, label: item.model_name, row: null },
                            ])
                          }
                        >
                          去定价
                        </button>
                      )}
                    </div>
                  ))}
                </div>
              </div>
            ) : null}
            {filteredHiddenPriced.length > 0 ? (
              <div className='workspace-pricing-hidden-group'>
                <p className='workspace-pricing-hidden-subhead'>
                  仅在企业价目表中（{filteredHiddenPriced.length}）
                </p>
                <div className='workspace-pricing-hidden-list'>
                  {filteredHiddenPriced.map((item) => (
                    <div key={item.model_name} className='workspace-pricing-hidden-item'>
                      <div className='workspace-pricing-hidden-meta'>
                        <code>{item.model_name}</code>
                        {item.kind === 'image-matrix' ? (
                          <span>{item.keyCount} 个档位</span>
                        ) : null}
                      </div>
                      <button
                        type='button'
                        className='workspace-pricing-edit-btn'
                        onClick={() =>
                          onEditModel?.([
                            { modelName: item.model_name, label: item.model_name, row: null },
                          ])
                        }
                      >
                        <Pencil size={12} strokeWidth={1.75} aria-hidden='true' />
                        <span>编辑</span>
                      </button>
                    </div>
                  ))}
                </div>
              </div>
            ) : null}
            {filteredUnpriced.length === 0 && filteredHiddenPriced.length === 0 ? (
              <p className='workspace-pricing-hidden-empty'>没有匹配的模型</p>
            ) : null}
          </div>
        ) : null}
      </div>
    );
  };

  return (
    <main className='global-console-page workspace-pricing-page beeftv-workspace'>
      <div className='global-console-shell global-console-shell--compact'>
        <section className='global-workspace' aria-labelledby='pricing-title'>
          <header className='global-workspace-header'>
            <div className='global-workspace-title'><h1 id='pricing-title'>{GLOBAL_PRICING_COPY.title}</h1></div>
            {canEdit && (
              <div className='global-workspace-actions'>
                <button
                  type='button'
                  className={
                    effectiveEditMode
                      ? 'workspace-pricing-mode-btn is-editing'
                      : 'global-button workspace-pricing-mode-btn'
                  }
                  aria-pressed={effectiveEditMode}
                  disabled={savingLayout}
                  onClick={onToggleEditMode}
                >
                  <Pencil size={15} strokeWidth={1.75} aria-hidden='true' />
                  <span>{effectiveEditMode ? '退出编辑' : '编辑价目表'}</span>
                </button>
              </div>
            )}
          </header>
          <div className='global-workspace-content'>
            <section className='global-data-surface' aria-live='polite'>
              {loading ? <FeedbackState kind='loading' title={GLOBAL_PRICING_COPY.loading} /> : error ? (
                <FeedbackState kind='error' title={GLOBAL_PRICING_COPY.error} onRetry={onRetry} retryLabel={GLOBAL_PRICING_COPY.retry} />
              ) : availableKinds.length === 0 ? (
                <div className='workspace-pricing-sections'>
                  {renderAdminBar()}
                  <FeedbackState title={isBeefTVSite() ? '暂时没有可展示的模型价格，请稍后再试。' : GLOBAL_PRICING_COPY.empty} />
                </div>
              ) : <div className='workspace-pricing-sections'>
                {hasDemoPrices && <p className='workspace-pricing-preview-note'>虚拟演示价格</p>}
                {renderAdminBar()}
                <div className='workspace-pricing-toolbar'>
                  <div className='workspace-pricing-filters' role='group' aria-label='筛选模型'>
                    {filterChips.map((chip) => {
                      const isActive = activeChip?.id === chip.id;
                      return (
                        <button
                          key={chip.id}
                          type='button'
                          className={`workspace-pricing-filter-btn${isActive ? ' is-active' : ''}`}
                          aria-pressed={isActive}
                          disabled={chip.matches.length === 0}
                          onClick={() => setActiveFilter(isActive ? 'all' : chip.id)}
                        >
                          <span>{chip.label}</span>
                          <span className='workspace-pricing-filter-count'>{chip.matches.length}</span>
                        </button>
                      );
                    })}
                    {activeChip && (
                      <button type='button' className='workspace-pricing-filter-btn' onClick={() => setActiveFilter('all')}>
                        清除筛选
                      </button>
                    )}
                  </div>
                  <span className='workspace-pricing-api-note'>
                    <a href={docsSpecHref} target='_blank' rel='noopener noreferrer'>
                      完整参数规格
                    </a>
                  </span>
                </div>
                {availableKinds.map((kind, sectionIndex) => {
                  const sectionDisplayKind = SECTION_KEY_TO_DISPLAY_KIND[kind] || kind;
                  const sectionIsDragging =
                    dragHandlers?.dragging?.type === 'section' &&
                    dragHandlers?.dragging?.sectionKey === kind;
                  const sectionDropBefore =
                    dragHandlers?.dropTarget?.type === 'section' &&
                    dragHandlers?.dropTarget?.sectionKey === kind &&
                    dragHandlers?.dropTarget?.position === 'before';
                  const sectionDropAfter =
                    dragHandlers?.dropTarget?.type === 'section' &&
                    dragHandlers?.dropTarget?.sectionKey === kind &&
                    dragHandlers?.dropTarget?.position === 'after';
                  const sectionModelDrop =
                    dragHandlers?.dropTarget?.type === 'section-model' &&
                    dragHandlers?.dropTarget?.sectionKey === kind;
                  const sectionClasses = [
                    'workspace-pricing-section',
                    sectionIsDragging ? 'is-dragging' : '',
                    sectionDropBefore ? 'is-drop-before' : '',
                    sectionDropAfter ? 'is-drop-after' : '',
                    sectionModelDrop ? 'is-section-drop-target' : '',
                  ]
                    .filter(Boolean)
                    .join(' ');
                  const tableSharedProps = {
                    editMode: effectiveEditMode,
                    editDisabled,
                    stagedModelNames,
                    dragDisabled: sortDisabled,
                    dragHandlers,
                    onMoveModel: handleMoveModel,
                    onChangeModelKind: handleChangeModelKind,
                    onEditModel,
                  };
                  return (
                    <section
                      key={kind}
                      className={sectionClasses}
                      aria-labelledby={`pricing-${kind}-title`}
                      onDragOver={effectiveEditMode ? (event) => dragHandlers?.onSectionDragOver(event, kind) : undefined}
                      onDrop={effectiveEditMode ? (event) => dragHandlers?.onSectionDrop(event, kind) : undefined}
                    >
                      <div className='workspace-pricing-section-head'>
                        <h2 id={`pricing-${kind}-title`} className='workspace-pricing-heading'>
                          {GLOBAL_PRICING_COPY.sections[kind].title}
                        </h2>
                        {effectiveEditMode && (
                          <div className='workspace-pricing-section-controls' aria-label={`${GLOBAL_PRICING_COPY.sections[kind].title} 分类排序`}>
                            <span
                              className={`workspace-pricing-drag-handle${sortDisabled ? ' is-disabled' : ''}`}
                              draggable={!sortDisabled}
                              onDragStart={!sortDisabled ? (event) => dragHandlers?.onSectionDragStart(event, kind) : undefined}
                              onDragEnd={dragHandlers?.onDragEnd}
                              title={sortDisabled ? '清除筛选后可调整分类顺序' : '拖拽调整分类顺序'}
                              aria-hidden='true'
                            >
                              <GripVertical size={13} strokeWidth={1.75} />
                            </span>
                            <button
                              type='button'
                              className='workspace-pricing-move-btn'
                              disabled={sortDisabled || sectionIndex <= 0}
                              onClick={() => onMoveSection?.(sectionDisplayKind, -1, availableKinds.map((k) => SECTION_KEY_TO_DISPLAY_KIND[k] || k))}
                              aria-label={`上移分类 ${GLOBAL_PRICING_COPY.sections[kind].title}`}
                              title={sortDisabled ? '清除筛选后可调整分类顺序' : '上移分类'}
                            >
                              <ArrowUp size={12} strokeWidth={1.75} aria-hidden='true' />
                            </button>
                            <button
                              type='button'
                              className='workspace-pricing-move-btn'
                              disabled={sortDisabled || sectionIndex >= availableKinds.length - 1}
                              onClick={() => onMoveSection?.(sectionDisplayKind, 1, availableKinds.map((k) => SECTION_KEY_TO_DISPLAY_KIND[k] || k))}
                              aria-label={`下移分类 ${GLOBAL_PRICING_COPY.sections[kind].title}`}
                              title={sortDisabled ? '清除筛选后可调整分类顺序' : '下移分类'}
                            >
                              <ArrowDown size={12} strokeWidth={1.75} aria-hidden='true' />
                            </button>
                          </div>
                        )}
                      </div>
                      {kind === 'video' ? (
                        <VideoTable rows={sections.video} capabilities={capabilities} {...tableSharedProps} />
                      ) : kind === 'upscale' ? (
                        <UpscaleTable rows={sections.upscale} capabilities={capabilities} {...tableSharedProps} />
                      ) : kind === 'mediaProcessing' ? (
                        <MediaProcessingTable entries={sections.mediaProcessing} capabilities={capabilities} {...tableSharedProps} />
                      ) : kind === 'webTools' ? (
                        <WebToolsTable entries={sections.webTools} {...tableSharedProps} />
                      ) : kind === 'text' ? (
                        <TextTable groups={sections.text} {...tableSharedProps} />
                      ) : (
                        <ItemTable rows={sections[kind]} kind={kind} capabilities={capabilities} {...tableSharedProps} />
                      )}
                    </section>
                  );
                })}
              </div>}
            </section>
          </div>
        </section>
      </div>
    </main>
  );
}

const EMPTY_ADMIN_STATE = {
  loaded: false,
  loading: false,
  error: '',
  prices: {},
  modelMeta: {},
  grouped: null,
  unpriced: [],
  version: null,
  displayOverrides: {},
  sectionOrder: [],
  officialDraft: {},
  officialBuiltin: {},
  reloadNonce: 0,
};

const GlobalPricing = ({ allowAdminEdit = false } = {}) => {
  const userContext = useContext(UserContext);
  const sessionRole = userContext?.[0]?.user?.role;
  const canEdit = Boolean(
    allowAdminEdit && typeof sessionRole === 'number' && sessionRole >= 100,
  );

  const [loading, setLoading] = useState(true);
  const [error, setError] = useState(false);
  const [rows, setRows] = useState([]);
  const [capabilities, setCapabilities] = useState({});
  const [sectionOrder, setSectionOrder] = useState([]);
  const [editMode, setEditMode] = useState(false);
  const [adminState, setAdminState] = useState(EMPTY_ADMIN_STATE);
  const [draftPrices, setDraftPrices] = useState({});
  const [draftOfficialDraft, setDraftOfficialDraft] = useState({});
  const [draftDisplayOverrides, setDraftDisplayOverrides] = useState({});
  const [draftSectionOrder, setDraftSectionOrder] = useState([]);
  const [stagedModelNames, setStagedModelNames] = useState(() => new Set());
  const [savingLayout, setSavingLayout] = useState(false);
  const [layoutError, setLayoutError] = useState('');
  const [editingTarget, setEditingTarget] = useState(null);

  const load = useCallback(({ silent = false, force = false } = {}) => {
    if (!silent) {
      setLoading(true);
      setError(false);
    }
    if (force) {
      invalidateAPIGetCache('/api/enterprise/prices');
    }
    return API.get('/api/enterprise/prices', {
      skipErrorHandler: true,
      forceRefresh: force,
    })
      .then((response) => {
        const models = response?.data?.models;
        if (!Array.isArray(models)) throw new Error('bad payload');
        if (isBeefTVGlobalHost() && response?.data?.currency && response.data.currency !== 'USD') {
          throw new Error('Billing currency mismatch');
        }
        setRows(models);
        const caps = response?.data?.capabilities;
        setCapabilities(caps && typeof caps === 'object' ? caps : {});
        setSectionOrder(resolveOrderedDisplayKinds(response?.data?.section_order));
        setError(false);
      })
      .catch(() => {
        if (!silent) {
          setError(true);
          setRows([]);
          setCapabilities({});
          setSectionOrder([]);
        }
      })
      .finally(() => {
        if (!silent) setLoading(false);
      });
  }, []);

  const loadAdminData = useCallback(async ({ incrementNonce = false } = {}) => {
    setAdminState((prev) => ({ ...prev, loading: true, error: '' }));
    try {
      const { API: AdminAPI } = await import('../../../helpers/api');
      const [pricebookRes, optionsRes] = await Promise.all([
        AdminAPI.get(ENTERPRISE_PRICEBOOK_URL, {
          skipErrorHandler: true,
          forceRefresh: true,
        }),
        AdminAPI.get('/api/option/', {
          skipErrorHandler: true,
          forceRefresh: true,
        }),
      ]);
      const pb = pricebookRes?.data;
      if (
        !pb?.success ||
        !pb?.data?.prices ||
        typeof pb.data.version !== 'string' ||
        pb.data.currency !== 'CNY'
      ) {
        throw new Error(pb?.message || '无法加载企业价目表');
      }
      const optPayload = optionsRes?.data;
      if (!optPayload?.success) {
        throw new Error(optPayload?.message || '无法加载展示与官方价配置');
      }
      const extracted = extractAdminPricingOptions(optPayload.data);
      const nextPrices = pb.data.prices;
      setAdminState((prev) => ({
        loaded: true,
        loading: false,
        error: '',
        prices: nextPrices,
        modelMeta:
          pb.data.model_meta && typeof pb.data.model_meta === 'object'
            ? pb.data.model_meta
            : {},
        grouped: groupEnterprisePricebookItems(nextPrices),
        unpriced: Array.isArray(pb.data.unpriced_models)
          ? pb.data.unpriced_models
          : [],
        version: pb.data.version,
        displayOverrides: extracted.displayOverrides,
        sectionOrder: extracted.sectionOrder,
        officialDraft: extracted.officialDraft,
        officialBuiltin: extracted.officialBuiltin,
        reloadNonce: incrementNonce ? prev.reloadNonce + 1 : prev.reloadNonce,
      }));
      setDraftPrices(nextPrices);
      setDraftOfficialDraft(extracted.officialDraft);
      setDraftDisplayOverrides(extracted.displayOverrides);
      setDraftSectionOrder(resolveOrderedDisplayKinds(extracted.sectionOrder));
      setStagedModelNames(new Set());
      setLayoutError('');
      return true;
    } catch (err) {
      setAdminState((prev) => ({
        ...prev,
        loading: false,
        error:
          err?.response?.data?.message ||
          err?.message ||
          '无法加载管理员价目配置',
      }));
      return false;
    }
  }, []);

  useEffect(() => {
    const isEn = isBeefTVGlobalHost();
    document.title = `${isEn ? 'Models & Pricing' : '模型与价格'} | ${siteBrand().title}`;
    document.documentElement.lang = isEn ? 'en' : 'zh-CN';
    load();
  }, [load]);

  useEffect(() => {
    if (!canEdit) {
      setEditMode(false);
      setEditingTarget(null);
      setLayoutError('');
    }
  }, [canEdit]);

  const priceDirty = useMemo(() => {
    if (!canEdit || !editMode || !adminState.loaded) return false;
    return stableJSONString(adminState.prices) !== stableJSONString(draftPrices);
  }, [canEdit, editMode, adminState.loaded, adminState.prices, draftPrices]);

  const officialDirty = useMemo(() => {
    if (!canEdit || !editMode || !adminState.loaded) return false;
    return (
      buildOfficialModelPricesOptionValue(adminState.officialDraft) !==
      buildOfficialModelPricesOptionValue(draftOfficialDraft)
    );
  }, [canEdit, editMode, adminState.loaded, adminState.officialDraft, draftOfficialDraft]);

  const layoutDirty = useMemo(() => {
    if (!canEdit || !editMode || !adminState.loaded) return false;
    return hasLayoutDraftChanges(
      adminState.displayOverrides,
      draftDisplayOverrides,
      adminState.sectionOrder,
      draftSectionOrder,
    );
  }, [
    canEdit,
    editMode,
    adminState.loaded,
    adminState.displayOverrides,
    adminState.sectionOrder,
    draftDisplayOverrides,
    draftSectionOrder,
  ]);

  const hasAnyDraftChanges = priceDirty || officialDirty || layoutDirty;

  const resetAllDrafts = useCallback(() => {
    setDraftPrices(adminState.prices);
    setDraftOfficialDraft(adminState.officialDraft);
    setDraftDisplayOverrides(adminState.displayOverrides);
    setDraftSectionOrder(resolveOrderedDisplayKinds(adminState.sectionOrder));
    setStagedModelNames(new Set());
    setLayoutError('');
  }, [
    adminState.prices,
    adminState.officialDraft,
    adminState.displayOverrides,
    adminState.sectionOrder,
  ]);

  const handleToggleEditMode = () => {
    if (!canEdit) return;
    const next = !editMode;
    setEditMode(next);
    if (next) {
      if (!adminState.loaded && !adminState.loading) {
        loadAdminData();
      } else if (adminState.loaded) {
        resetAllDrafts();
      }
    } else {
      setEditingTarget(null);
      resetAllDrafts();
    }
  };

  const handleStageDraft = useCallback(({ modelName, prices: nextPrices, officialDraft: nextOfficialDraft, displayOverrides: nextDisplayOverrides }) => {
    setLayoutError('');
    if (nextPrices) {
      setDraftPrices(nextPrices);
    }
    if (nextOfficialDraft) {
      setDraftOfficialDraft(nextOfficialDraft);
    }
    if (nextDisplayOverrides) {
      setDraftDisplayOverrides(nextDisplayOverrides);
    }
    if (modelName && (nextPrices || nextOfficialDraft || nextDisplayOverrides)) {
      setStagedModelNames((prev) => {
        const next = new Set(prev);
        next.add(modelName);
        return next;
      });
    }
  }, []);

  const draftAdminState = useMemo(() => {
    if (!adminState.loaded) return adminState;
    return {
      ...adminState,
      prices: draftPrices,
      grouped: groupEnterprisePricebookItems(draftPrices),
      officialDraft: draftOfficialDraft,
      displayOverrides: draftDisplayOverrides,
      sectionOrder: draftSectionOrder,
    };
  }, [
    adminState,
    draftPrices,
    draftOfficialDraft,
    draftDisplayOverrides,
    draftSectionOrder,
  ]);

  const handlePricebookSynced = useCallback((pbData) => {
    if (!pbData?.prices || typeof pbData.version !== 'string') return;
    setAdminState((prev) => ({
      ...prev,
      prices: pbData.prices,
      modelMeta:
        pbData.model_meta && typeof pbData.model_meta === 'object'
          ? pbData.model_meta
          : prev.modelMeta,
      grouped: groupEnterprisePricebookItems(pbData.prices),
      unpriced: Array.isArray(pbData.unpriced_models)
        ? pbData.unpriced_models
        : prev.unpriced,
      version: pbData.version,
    }));
  }, []);

  const handleOptionsSynced = useCallback((patch) => {
    if (!patch || typeof patch !== 'object') return;
    setAdminState((prev) => ({
      ...prev,
      ...patch,
    }));
    if (patch.displayOverrides) {
      setDraftDisplayOverrides(patch.displayOverrides);
    }
    if (patch.sectionOrder) {
      setDraftSectionOrder(resolveOrderedDisplayKinds(patch.sectionOrder));
    }
  }, []);

  const handleRefreshPublicPrices = useCallback(async () => {
    await load({ silent: true, force: true });
  }, [load]);

  const handleAfterSave = useCallback(async () => {
    await Promise.all([load({ silent: true, force: true }), loadAdminData()]);
  }, [load, loadAdminData]);

  const handleMoveSection = useCallback((displayKind, delta, availableDisplayKinds = []) => {
    setLayoutError('');
    setDraftSectionOrder((prev) => {
      const fullOrder = resolveOrderedDisplayKinds(prev);
      const visible = availableDisplayKinds.length > 0 ? availableDisplayKinds : fullOrder;
      const pos = visible.indexOf(displayKind);
      const neighbor = visible[pos + delta];
      if (pos < 0 || !neighbor) return moveSectionByStep(fullOrder, displayKind, delta);
      return reorderSectionList(fullOrder, displayKind, neighbor);
    });
  }, []);

  const handleReorderSections = useCallback((fromDisplayKind, toDisplayKind, position = null) => {
    if (!fromDisplayKind || !toDisplayKind || fromDisplayKind === toDisplayKind) return;
    setLayoutError('');
    setDraftSectionOrder((prev) =>
      reorderSectionList(resolveOrderedDisplayKinds(prev), fromDisplayKind, toDisplayKind, position),
    );
  }, []);

  const handleMoveModelInSection = useCallback((sectionKey, groupIndex, delta, sectionGroups) => {
    const nextIdx = groupIndex + delta;
    if (nextIdx < 0 || nextIdx >= sectionGroups.length) return;
    setLayoutError('');
    const sectionDisplayKind = SECTION_KEY_TO_DISPLAY_KIND[sectionKey] || '';
    setDraftDisplayOverrides((prev) =>
      reorderModelsInSection(prev, sectionGroups, groupIndex, nextIdx, sectionDisplayKind),
    );
  }, []);

  const handleReorderModelsInSection = useCallback((sectionKey, fromIndex, toIndex, sectionGroups) => {
    if (fromIndex === toIndex) return;
    setLayoutError('');
    const sectionDisplayKind = SECTION_KEY_TO_DISPLAY_KIND[sectionKey] || '';
    setDraftDisplayOverrides((prev) =>
      reorderModelsInSection(prev, sectionGroups, fromIndex, toIndex, sectionDisplayKind),
    );
  }, []);

  const handleChangeModelKind = useCallback((_fromSectionKey, modelNames, nextDisplayKind, targetGroups) => {
    if (!nextDisplayKind || !modelNames?.length) return;
    setLayoutError('');
    setDraftDisplayOverrides((prev) =>
      moveModelGroupToSection(prev, modelNames, nextDisplayKind, targetGroups, null),
    );
  }, []);

  const handleMoveModelToSection = useCallback((modelNames, targetDisplayKind, targetGroups, insertIndex) => {
    if (!targetDisplayKind || !modelNames?.length) return;
    setLayoutError('');
    setDraftDisplayOverrides((prev) =>
      moveModelGroupToSection(prev, modelNames, targetDisplayKind, targetGroups, insertIndex),
    );
  }, []);

  const handleDiscardLayout = resetAllDrafts;

  const handleSaveLayout = useCallback(async () => {
    if (!canEdit || !adminState.loaded || savingLayout) return;
    const savedDisplayVal = buildEnterprisePricingDisplayValue(adminState.displayOverrides);
    const nextDisplayVal = buildEnterprisePricingDisplayValue(draftDisplayOverrides);
    const savedOrderVal = buildEnterprisePricingSectionOrderValue(
      resolveOrderedDisplayKinds(adminState.sectionOrder),
    );
    const nextOrderVal = buildEnterprisePricingSectionOrderValue(
      resolveOrderedDisplayKinds(draftSectionOrder),
    );
    const pricesChanged = stableJSONString(adminState.prices) !== stableJSONString(draftPrices);
    const officialChanged =
      buildOfficialModelPricesOptionValue(adminState.officialDraft) !==
      buildOfficialModelPricesOptionValue(draftOfficialDraft);
    const displayChanged = savedDisplayVal !== nextDisplayVal;
    const orderChanged = savedOrderVal !== nextOrderVal;
    if (!pricesChanged && !officialChanged && !displayChanged && !orderChanged) return;

    setSavingLayout(true);
    setLayoutError('');
    let savedAny = false;
    try {
      const [{ API: AdminAPI }, { showSuccess }] = await Promise.all([
        import('../../../helpers/api'),
        import('../../../helpers'),
      ]);
      if (pricesChanged) {
        const res = await AdminAPI.put(
          ENTERPRISE_PRICEBOOK_URL,
          {
            prices: draftPrices,
            expected_version: adminState.version,
          },
          { skipErrorHandler: true },
        );
        if (!res?.data?.success || !res?.data?.data?.prices) {
          throw new Error(res?.data?.message || '保存企业售价失败');
        }
        savedAny = true;
        handlePricebookSynced(res.data.data);
      }
      if (officialChanged) {
        const res = await AdminAPI.put(
          '/api/option/',
          {
            key: OFFICIAL_MODEL_PRICES_OPTION_KEY,
            value: buildOfficialModelPricesOptionValue(draftOfficialDraft),
          },
          { skipErrorHandler: true },
        );
        if (!res?.data?.success) {
          throw new Error(res?.data?.message || '保存官方参考价失败');
        }
        savedAny = true;
        setAdminState((prev) => ({
          ...prev,
          officialDraft: draftOfficialDraft,
        }));
      }
      if (displayChanged) {
        const res = await AdminAPI.put(
          '/api/option/',
          {
            key: ENTERPRISE_PRICING_DISPLAY_OPTION_KEY,
            value: nextDisplayVal,
          },
          { skipErrorHandler: true },
        );
        if (!res?.data?.success) {
          throw new Error(res?.data?.message || '保存模型排序与分类失败');
        }
        savedAny = true;
        setAdminState((prev) => ({
          ...prev,
          displayOverrides: draftDisplayOverrides,
        }));
      }
      if (orderChanged) {
        const res = await AdminAPI.put(
          '/api/option/',
          {
            key: ENTERPRISE_PRICING_SECTION_ORDER_OPTION_KEY,
            value: nextOrderVal,
          },
          { skipErrorHandler: true },
        );
        if (!res?.data?.success) {
          throw new Error(res?.data?.message || '保存分类顺序失败');
        }
        savedAny = true;
        setAdminState((prev) => ({
          ...prev,
          sectionOrder: resolveOrderedDisplayKinds(draftSectionOrder),
        }));
      }
      showSuccess?.('已保存全部改动');
      await Promise.all([load({ silent: true, force: true }), loadAdminData()]);
    } catch (err) {
      if (savedAny) {
        await load({ silent: true, force: true });
      }
      if (err?.response?.status === 409) {
        setLayoutError('企业价目表已被其他管理员更新，请刷新后重试');
      } else {
        setLayoutError(
          err?.response?.data?.message ||
            err?.message ||
            '保存改动失败，请稍后重试',
        );
      }
    } finally {
      setSavingLayout(false);
    }
  }, [
    canEdit,
    adminState.loaded,
    adminState.prices,
    adminState.version,
    adminState.officialDraft,
    adminState.displayOverrides,
    adminState.sectionOrder,
    draftPrices,
    draftOfficialDraft,
    draftDisplayOverrides,
    draftSectionOrder,
    savingLayout,
    handlePricebookSynced,
    load,
    loadAdminData,
  ]);

  const effectiveRows = useMemo(() => {
    if (canEdit && editMode && adminState.loaded && layoutDirty) {
      return applyLayoutOverridesToRows(rows, draftDisplayOverrides);
    }
    return rows;
  }, [canEdit, editMode, adminState.loaded, layoutDirty, rows, draftDisplayOverrides]);

  const effectiveSectionOrder =
    canEdit && editMode && adminState.loaded ? draftSectionOrder : sectionOrder;

  const hiddenModels = useMemo(() => {
    if (!canEdit || !editMode || !adminState.loaded) return null;
    return collectHiddenAdminModels({
      visibleRows: visibleSeedanceModels(rows),
      prices: adminState.prices,
      grouped: adminState.grouped,
      unpriced: adminState.unpriced,
    });
  }, [canEdit, editMode, adminState.loaded, adminState.prices, adminState.grouped, adminState.unpriced, rows]);

  if (isBeefTVGlobalHost()) {
    return (
      <GlobalUSDPricingView
        loading={loading}
        error={error}
        rows={rows}
        onRetry={() => load({ force: true })}
      />
    );
  }

  return (
    <>
      <GlobalPricingView
        loading={loading}
        error={error}
        rows={effectiveRows}
        capabilities={capabilities}
        sectionOrder={effectiveSectionOrder}
        onRetry={() => load()}
        canEdit={canEdit}
        editMode={editMode}
        adminLoading={adminState.loading || (editMode && !adminState.loaded && !adminState.error)}
        adminError={adminState.error}
        hiddenModels={hiddenModels}
        hasAnyDraftChanges={hasAnyDraftChanges}
        stagedModelNames={stagedModelNames}
        savingLayout={savingLayout}
        layoutError={layoutError}
        onSaveLayout={handleSaveLayout}
        onDiscardLayout={handleDiscardLayout}
        onMoveSection={handleMoveSection}
        onReorderSections={handleReorderSections}
        onMoveModelInSection={handleMoveModelInSection}
        onReorderModelsInSection={handleReorderModelsInSection}
        onChangeModelKind={handleChangeModelKind}
        onMoveModelToSection={handleMoveModelToSection}
        onToggleEditMode={handleToggleEditMode}
        onReloadAdmin={() => loadAdminData({ incrementNonce: true })}
        onEditModel={(modelOptions) => {
          if (!adminState.loaded || !Array.isArray(modelOptions) || modelOptions.length === 0) return;
          setEditingTarget({
            modelOptions,
            initialModelName: modelOptions[0].modelName,
          });
        }}
      />
      {canEdit && editMode && editingTarget ? (
        <Suspense fallback={null}>
          <PricingModelEditorDrawer
            visible={Boolean(editingTarget)}
            modelOptions={editingTarget.modelOptions}
            initialModelName={editingTarget.initialModelName}
            adminState={draftAdminState}
            onClose={() => setEditingTarget(null)}
            onReloadAdmin={() => loadAdminData({ incrementNonce: true })}
            onAfterSave={handleAfterSave}
            onRefreshPublicPrices={handleRefreshPublicPrices}
            onPricebookSynced={handlePricebookSynced}
            onOptionsSynced={handleOptionsSynced}
            onStageDraft={handleStageDraft}
          />
        </Suspense>
      ) : null}
    </>
  );
};

export default GlobalPricing;
