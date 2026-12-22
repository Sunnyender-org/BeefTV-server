import {
  computeEnterpriseVideoPreview,
  formatEnterpriseOfficialDiscount,
  sortVideoResolutions,
  validateEnterprisePrices,
} from '../../Setting/Ratio/enterprise-cny-pricebook-state';
import { videoTokenSecondCNY } from '../../../helpers/video-token-pricing';
import { groupImageTierKeys } from '../../Setting/Ratio/image-tier-pricing';
import {
  ENTERPRISE_PRICING_DISPLAY_OPTION_KEY,
  ENTERPRISE_PRICING_SECTION_ORDER_OPTION_KEY,
  buildEnterprisePricingDisplayValue,
  buildEnterprisePricingSectionOrderValue,
  hasCustomDisplayOverride,
  normalizeDisplayModelKey,
  normalizeDisplayOverrideRow,
  parseEnterprisePricingDisplayValue,
  parseEnterprisePricingSectionOrder,
  resolveOrderedDisplayKinds,
} from '../../Setting/Ratio/enterprise-pricing-display-state';
import {
  OFFICIAL_MODEL_PRICES_BUILTIN_KEY,
  OFFICIAL_MODEL_PRICES_OPTION_KEY,
  hasOfficialPriceValues,
  normalizeOfficialModelName,
  normalizePerSecondMap,
  parseOfficialModelPricesValue,
  positiveOfficialPriceOrNull,
  resolveOfficialPriceEntry,
} from '../../Setting/Ratio/official-model-price-state';

const SELF_HOSTED_READONLY_MODELS = new Set([
  'video-depth-anything-small-beeftv',
]);

const SELF_HOSTED_UPSCALE_DEFAULTS = {
  'flashvsr-plus-beeftv': {
    kind: 'video_seconds',
    reason: '当前沿用自部署默认秒价，可在企业价目表中覆盖 1080p / 2K / 4K 秒价。',
  },
  'seedvr2-beeftv': {
    kind: 'fixed_image',
    reason: '当前沿用自部署默认单张价，可在企业价目表中覆盖单价。',
  },
};

export const isFixedCNYPricebookEntry = (entry) =>
  Boolean(entry && !entry.video_pricing && 'fixed_cny' in entry);

export function extractAdminPricingOptions(rawOptions) {
  const optionMap = {};
  if (Array.isArray(rawOptions)) {
    for (const item of rawOptions) {
      if (item && typeof item.key === 'string') {
        optionMap[item.key] = item.value;
      }
    }
  } else if (rawOptions && typeof rawOptions === 'object') {
    Object.assign(optionMap, rawOptions);
  }
  return {
    displayOverrides: parseEnterprisePricingDisplayValue(
      optionMap[ENTERPRISE_PRICING_DISPLAY_OPTION_KEY],
    ),
    sectionOrder: parseEnterprisePricingSectionOrder(
      optionMap[ENTERPRISE_PRICING_SECTION_ORDER_OPTION_KEY],
    ),
    officialDraft: parseOfficialModelPricesValue(
      optionMap[OFFICIAL_MODEL_PRICES_OPTION_KEY],
    ),
    officialBuiltin: parseOfficialModelPricesValue(
      optionMap[OFFICIAL_MODEL_PRICES_BUILTIN_KEY],
    ),
  };
}

export function groupEnterprisePricebookItems(prices = {}) {
  return groupImageTierKeys(Object.keys(prices || {}), {
    canGroupKey: (key) => isFixedCNYPricebookEntry(prices?.[key]),
    includeEmptyKnownBases: true,
  });
}

function buildSelfHostedDefaultEntry(modelName, row) {
  if (modelName === 'flashvsr-plus-beeftv') {
    const perSecond = row?.per_second_cny || {};
    const rateFor = (res, fallback) => {
      const n = Number(perSecond[res]);
      return Number.isFinite(n) && n > 0 ? n : fallback;
    };
    return {
      video_pricing: {
        mode: 'seconds',
        rates: {
          '1080p': { output: rateFor('1080p', 0.05), reference_video: 0 },
          '2k': { output: rateFor('2k', 0.08), reference_video: 0 },
          '4k': { output: rateFor('4k', 0.15), reference_video: 0 },
        },
        reference_image: 0,
        min_reference_seconds: 0,
      },
      input_cny: 0,
      output_cny: 0,
    };
  }
  if (modelName === 'seedvr2-beeftv') {
    const n = Number(row?.per_request_cny);
    return {
      fixed_cny: Number.isFinite(n) && n > 0 ? n : 0.08,
      input_cny: 0,
      output_cny: 0,
    };
  }
  return null;
}

export function buildUnpricedDefaultEntry(item) {
  if (!item || item.billing === 'video') return null;
  if (item.billing === 'tokens') {
    return {
      input_cny: 1,
      output_cny: 1,
      cache_read_cny: 0,
      cache_write_cny: 0,
    };
  }
  return {
    fixed_cny: 0.1,
    input_cny: 0,
    output_cny: 0,
  };
}

export function resolveEditableModelPrice({
  modelName,
  prices = {},
  grouped = null,
  unpriced = [],
  row = null,
}) {
  const id = String(modelName || '').trim();
  if (!id) {
    return { kind: 'readonly', reason: '未指定模型。' };
  }
  const effectiveGrouped = grouped || groupEnterprisePricebookItems(prices);

  if (id === 'midjourney-v8.2') {
    const key1k = `${id}/standard/1K`;
    const key2k = `${id}/standard/2K`;
    const has1k = Object.prototype.hasOwnProperty.call(prices, key1k);
    const has2k = Object.prototype.hasOwnProperty.call(prices, key2k);
    const hasBase = Object.prototype.hasOwnProperty.call(prices, id);
    if (has1k || has2k || hasBase) {
      return {
        kind: 'midjourney',
        baseName: id,
        key1k,
        key2k,
        baseKey: hasBase ? id : null,
        keys: [
          ...(has1k ? [key1k] : []),
          ...(has2k ? [key2k] : []),
          ...(hasBase ? [id] : []),
        ],
      };
    }
  }

  const matrixItem = effectiveGrouped.items.find(
    (item) => item.kind === 'image-matrix' && item.group.baseName === id,
  );
  if (matrixItem) {
    return {
      kind: 'image-matrix',
      group: matrixItem.group,
      keys: [...matrixItem.group.allKeys],
    };
  }

  if (Object.prototype.hasOwnProperty.call(prices, id)) {
    return {
      kind: 'entry',
      key: id,
      entry: prices[id],
      keys: [id],
    };
  }

  if (SELF_HOSTED_READONLY_MODELS.has(id.toLowerCase())) {
    return {
      kind: 'readonly',
      reason:
        '自部署视频深度捕捉按服务固定秒价结算，不写入企业价目表；下方仍可调整官方参考价与展示设置。',
    };
  }

  const selfHostedDefault = SELF_HOSTED_UPSCALE_DEFAULTS[id.toLowerCase()];
  if (selfHostedDefault) {
    return {
      kind: 'code-default',
      key: id,
      defaultEntry: buildSelfHostedDefaultEntry(id.toLowerCase(), row),
      reason: selfHostedDefault.reason,
    };
  }

  const unpricedItem = (unpriced || []).find((item) => item?.model_name === id);
  if (unpricedItem) {
    if (unpricedItem.billing === 'video') {
      return {
        kind: 'readonly',
        reason:
          '未定价视频模型需要按分辨率与视频计费结构初始化，请前往「高级设置 → 企业站价格」导入或通过服务端配置；下方仍可调整官方参考价与展示设置。',
      };
    }
    const priceKey = unpricedItem.price_key || unpricedItem.model_name;
    return {
      kind: 'unpriced',
      key: priceKey,
      item: unpricedItem,
      defaultEntry: buildUnpricedDefaultEntry(unpricedItem),
    };
  }

  return {
    kind: 'readonly',
    reason:
      '该条目当前由服务默认配置提供价格，未写入企业价目表；下方仍可调整官方参考价与展示设置。',
  };
}

export function collectHiddenAdminModels({
  visibleRows = [],
  prices = {},
  grouped = null,
  unpriced = [],
}) {
  const effectiveGrouped = grouped || groupEnterprisePricebookItems(prices);
  const visibleSet = new Set(
    (visibleRows || [])
      .map((row) => String(row?.model_name || '').trim())
      .filter(Boolean),
  );
  const hiddenPriced = [];
  for (const item of effectiveGrouped.items) {
    const modelName =
      item.kind === 'image-matrix' ? item.group.baseName : item.key;
    if (!modelName || visibleSet.has(modelName)) continue;
    hiddenPriced.push({
      model_name: modelName,
      kind: item.kind,
      keyCount: item.kind === 'image-matrix' ? item.group.allKeys.length : 1,
    });
  }
  const unpricedItems = (unpriced || []).filter((item) => item?.model_name);
  return {
    hiddenPriced,
    unpricedItems,
    total: hiddenPriced.length + unpricedItems.length,
  };
}

export function cloneValue(value) {
  if (value === null || value === undefined || typeof value !== 'object') {
    return value;
  }
  if (Array.isArray(value)) return value.map(cloneValue);
  const copy = {};
  for (const [k, v] of Object.entries(value)) {
    copy[k] = cloneValue(v);
  }
  return copy;
}

export function createModelPriceDraft(target, prices = {}) {
  if (!target) return {};
  if (target.kind === 'image-matrix') {
    const subset = {};
    for (const key of target.group.allKeys) {
      if (Object.prototype.hasOwnProperty.call(prices, key)) {
        subset[key] = cloneValue(prices[key]);
      }
    }
    return subset;
  }
  if (target.kind === 'midjourney') {
    const subset = {};
    for (const key of target.keys) {
      if (Object.prototype.hasOwnProperty.call(prices, key)) {
        subset[key] = cloneValue(prices[key]);
      }
    }
    return subset;
  }
  if (target.kind === 'entry') {
    return { [target.key]: cloneValue(target.entry) };
  }
  return {};
}

export function mergeModelPriceDraftIntoPricebook(
  savedPrices = {},
  modelDraft = {},
  trackedKeys = [],
) {
  const next = { ...savedPrices };
  for (const key of trackedKeys) {
    if (!Object.prototype.hasOwnProperty.call(modelDraft, key)) {
      delete next[key];
    }
  }
  for (const [key, entry] of Object.entries(modelDraft)) {
    if (entry === undefined || entry === null) {
      delete next[key];
    } else {
      next[key] = entry;
    }
  }
  return next;
}

export function hasModelPriceDraftChanges(
  savedPrices = {},
  modelDraft = {},
  trackedKeys = [],
) {
  const keys = new Set([...trackedKeys, ...Object.keys(modelDraft || {})]);
  for (const key of keys) {
    const hasBefore = Object.prototype.hasOwnProperty.call(savedPrices, key);
    const hasAfter = Object.prototype.hasOwnProperty.call(modelDraft, key);
    if (hasBefore !== hasAfter) return true;
    if (
      hasBefore &&
      JSON.stringify(savedPrices[key]) !== JSON.stringify(modelDraft[key])
    ) {
      return true;
    }
  }
  return false;
}

export function validateModelPriceDraft(modelDraft = {}) {
  const keys = Object.keys(modelDraft || {});
  if (keys.length === 0) return true;
  return validateEnterprisePrices(modelDraft);
}

export function createModelOfficialDraft(
  modelName,
  officialDraftMap = {},
  officialBuiltinMap = {},
) {
  const resolved = resolveOfficialPriceEntry(
    modelName,
    officialDraftMap,
    officialBuiltinMap,
  );
  return {
    status: resolved.status,
    hasCustom: resolved.hasDraft,
    hasBuiltin: Boolean(resolved.builtin),
    builtin: resolved.builtin ? cloneValue(resolved.builtin) : null,
    entry: cloneValue(resolved.effective || {}),
  };
}

function canonicalOfficialEntry(entry) {
  if (!entry || typeof entry !== 'object') return null;
  const input = positiveOfficialPriceOrNull(entry.input);
  const output = positiveOfficialPriceOrNull(entry.output);
  const perRequest = positiveOfficialPriceOrNull(entry.per_request);
  const perSecond = normalizePerSecondMap(entry.per_second);
  const videoTokenRates = Array.isArray(entry.video_token_rates)
    ? entry.video_token_rates
    : [];
  if (
    !input &&
    !output &&
    !perRequest &&
    Object.keys(perSecond).length === 0 &&
    videoTokenRates.length === 0
  ) {
    return null;
  }
  const normalized = {};
  if (input) normalized.input = input;
  if (output) normalized.output = output;
  if (perRequest) normalized.per_request = perRequest;
  if (Object.keys(perSecond).length > 0) normalized.per_second = perSecond;
  if (videoTokenRates.length > 0) normalized.video_token_rates = videoTokenRates;
  if (typeof entry.source === 'string' && entry.source.trim()) {
    normalized.source = entry.source.trim();
  }
  if (typeof entry.updated_at === 'string' && entry.updated_at.trim()) {
    normalized.updated_at = entry.updated_at.trim();
  }
  return normalized;
}

export function hasModelOfficialChanges({
  modelName,
  savedOfficialDraftMap = {},
  officialBuiltinMap = {},
  localEntry = {},
  resetToDefault = false,
}) {
  const key = normalizeOfficialModelName(modelName);
  const hadCustom = Object.prototype.hasOwnProperty.call(
    savedOfficialDraftMap || {},
    key,
  );
  if (resetToDefault) {
    return hadCustom;
  }
  const nextCanonical = canonicalOfficialEntry(localEntry);
  if (hadCustom) {
    const prevCanonical = canonicalOfficialEntry(savedOfficialDraftMap[key]);
    return JSON.stringify(prevCanonical) !== JSON.stringify(nextCanonical);
  }
  if (!nextCanonical) {
    return false;
  }
  const builtinCanonical = canonicalOfficialEntry(officialBuiltinMap?.[key]);
  return JSON.stringify(builtinCanonical) !== JSON.stringify(nextCanonical);
}

export function applyModelOfficialEdit({
  modelName,
  savedOfficialDraftMap = {},
  localEntry = {},
  resetToDefault = false,
}) {
  const key = normalizeOfficialModelName(modelName);
  const next = { ...savedOfficialDraftMap };
  if (resetToDefault) {
    delete next[key];
    return next;
  }
  const canonical = canonicalOfficialEntry(localEntry);
  if (!canonical) {
    delete next[key];
  } else {
    next[key] = canonical;
  }
  return next;
}

export function createModelDisplayDraft(modelName, displayOverrides = {}) {
  const key = normalizeDisplayModelKey(modelName);
  return normalizeDisplayOverrideRow(displayOverrides?.[key]);
}

function canonicalDisplayEntry(entry) {
  const normalized = normalizeDisplayOverrideRow(entry);
  if (!hasCustomDisplayOverride(normalized)) return null;
  return {
    display_kind: normalized.display_kind,
    sort_order: normalized.sort_order,
    display_name: normalized.display_name.trim(),
    feature_project: normalized.feature_project.trim(),
  };
}

export function hasModelDisplayChanges(
  modelName,
  savedDisplayOverrides = {},
  localDisplayEntry = {},
) {
  const key = normalizeDisplayModelKey(modelName);
  const prev = canonicalDisplayEntry(savedDisplayOverrides?.[key]);
  const next = canonicalDisplayEntry(localDisplayEntry);
  return JSON.stringify(prev) !== JSON.stringify(next);
}

export function applyModelDisplayEdit(
  modelName,
  savedDisplayOverrides = {},
  localDisplayEntry = {},
) {
  const key = normalizeDisplayModelKey(modelName);
  const next = { ...savedDisplayOverrides };
  const normalized = normalizeDisplayOverrideRow(localDisplayEntry);
  if (!hasCustomDisplayOverride(normalized)) {
    delete next[key];
  } else {
    next[key] = normalized;
  }
  return next;
}

export function officialEditorKind({
  modelName,
  priceTargetKind,
  entry,
  meta,
  row,
  officialEntry,
}) {
  if (
    meta?.resolution_multipliers ||
    entry?.video_pricing ||
    (row?.per_second_cny && Object.keys(row.per_second_cny).length > 0) ||
    (row?.video_token_rates && row.video_token_rates.length > 0) ||
    (officialEntry?.per_second &&
      Object.keys(normalizePerSecondMap(officialEntry.per_second)).length > 0)
  ) {
    return 'video';
  }
  if (
    priceTargetKind === 'image-matrix' ||
    priceTargetKind === 'midjourney' ||
    (entry && 'fixed_cny' in entry) ||
    row?.mode === 'per_request'
  ) {
    return 'per_request';
  }
  if (entry && ('input_cny' in entry || 'output_cny' in entry)) {
    return 'tokens';
  }
  const lower = String(modelName || '').toLowerCase();
  if (lower.includes('image') || lower.includes('music')) {
    return 'per_request';
  }
  return 'tokens';
}

export function officialPerSecondResolutionsForModel({
  entry,
  meta,
  row,
  officialEntry,
}) {
  const keys = new Set();
  for (const source of [
    meta?.resolution_multipliers,
    entry?.video_pricing?.rates,
    row?.per_second_cny,
    officialEntry?.per_second,
    meta?.official_per_second,
  ]) {
    if (source && typeof source === 'object') {
      for (const k of Object.keys(source)) {
        if (k) keys.add(String(k).toLowerCase());
      }
    }
  }
  if (keys.size === 0) {
    return ['480p', '720p', '1080p'];
  }
  return sortVideoResolutions([...keys]);
}

export function computeLiveOfficialPreview({
  modelName,
  targetKind,
  entry,
  modelDraft = {},
  meta = null,
  officialEntry = null,
  row = null,
}) {
  const effectiveOfficial = hasOfficialPriceValues(officialEntry)
    ? officialEntry
    : null;
  const effectivePerSecond = normalizePerSecondMap(
    effectiveOfficial?.per_second,
  );

  if (entry && (meta?.resolution_multipliers || entry.video_pricing)) {
    if (
      entry.video_pricing?.mode === 'tokens' &&
      Object.keys(effectivePerSecond).length > 0
    ) {
      const resolutions = sortVideoResolutions(
        Object.keys(entry.video_pricing.rates || {}),
      );
      const ratios = [];
      const tiers = [];
      for (const resolution of resolutions) {
        const rate = entry.video_pricing.rates[resolution];
        if (!rate) continue;
        const normRes = resolution.toLowerCase();
        const offSec = effectivePerSecond[normRes];
        if (offSec > 0 && rate.output > 0) {
          const sellSec = videoTokenSecondCNY(rate.output, resolution);
          if (sellSec && sellSec > 0) {
            const ratio = sellSec / offSec;
            ratios.push(ratio);
            tiers.push({ resolution, official: offSec, ratio });
          }
          continue;
        }
        const offToken = meta?.official_video_tokens?.[normRes];
        if (offToken) {
          const outRatio =
            offToken.output > 0 && rate.output > 0
              ? rate.output / offToken.output
              : null;
          const inRatio =
            offToken.input > 0 && rate.reference_video > 0
              ? rate.reference_video / offToken.input
              : null;
          if (outRatio) ratios.push(outRatio);
          if (inRatio) ratios.push(inRatio);
          if (outRatio || inRatio) {
            tiers.push({
              resolution,
              officialOutput: offToken.output || null,
              officialInput: offToken.input || null,
              ratio: outRatio ?? inRatio,
            });
          }
        }
      }
      if (ratios.length > 0) {
        return {
          kind: 'video_official',
          mode: 'mixed',
          tiers,
          discountLabel: formatEnterpriseOfficialDiscount(Math.min(...ratios)),
        };
      }
    }
    const mergedMeta = {
      ...(meta || {}),
      ...(Object.keys(effectivePerSecond).length > 0
        ? { official_per_second: effectivePerSecond }
        : effectiveOfficial === null
          ? { official_per_second: undefined, official_video_tokens: undefined }
          : {}),
    };
    const preview = computeEnterpriseVideoPreview(entry, mergedMeta);
    if (preview) return preview;
  }

  if (targetKind === 'midjourney') {
    const p1k = Number(modelDraft?.[`${modelName}/standard/1K`]?.fixed_cny);
    const p2k = Number(modelDraft?.[`${modelName}/standard/2K`]?.fixed_cny);
    const pBase = Number(modelDraft?.[modelName]?.fixed_cny);
    const eff1k = Number.isFinite(p1k) && p1k > 0 ? p1k : Number.isFinite(pBase) && pBase > 0 ? pBase : null;
    const eff2k = Number.isFinite(p2k) && p2k > 0 ? p2k : null;
    const officialPerImage = positiveOfficialPriceOrNull(
      effectiveOfficial?.per_request,
    );
    const ratio =
      eff1k && officialPerImage ? eff1k / officialPerImage : null;
    return {
      kind: 'midjourney',
      call1k: eff1k ? Math.round(eff1k * 4 * 1e6) / 1e6 : null,
      call2k: eff2k ? Math.round(eff2k * 4 * 1e6) / 1e6 : null,
      discountLabel: ratio ? formatEnterpriseOfficialDiscount(ratio) : '',
    };
  }

  if (
    entry &&
    !entry.video_pricing &&
    'fixed_cny' in entry &&
    meta?.field_label !== '启用占位值' &&
    meta?.field_label !== '预扣上限'
  ) {
    const sell = Number(entry.fixed_cny);
    const official = positiveOfficialPriceOrNull(effectiveOfficial?.per_request);
    if (sell > 0 && official > 0) {
      return {
        kind: 'fixed_official',
        official,
        discountLabel: formatEnterpriseOfficialDiscount(sell / official),
      };
    }
    return null;
  }

  if (entry && !entry.video_pricing && !('fixed_cny' in entry)) {
    const ratios = [];
    const offIn = positiveOfficialPriceOrNull(effectiveOfficial?.input);
    const offOut = positiveOfficialPriceOrNull(effectiveOfficial?.output);
    if (offIn && Number(entry.input_cny) > 0) {
      ratios.push(Number(entry.input_cny) / offIn);
    }
    if (offOut && Number(entry.output_cny) > 0) {
      ratios.push(Number(entry.output_cny) / offOut);
    }
    if (ratios.length > 0) {
      return {
        kind: 'token_official',
        discountLabel: formatEnterpriseOfficialDiscount(Math.min(...ratios)),
      };
    }
    return null;
  }

  if (targetKind === 'image-matrix') {
    const official = positiveOfficialPriceOrNull(effectiveOfficial?.per_request);
    if (!official) return null;
    const table = row?.image_price_table;
    const defaultQuality =
      table?.default_quality === 'auto'
        ? table?.auto_quality
        : table?.default_quality || 'standard';
    const defaultSize = table?.default_size || '2K';
    const defaultKey = `${modelName}/${defaultQuality}/${defaultSize}`;
    const sell = Number(modelDraft?.[defaultKey]?.fixed_cny);
    if (sell > 0) {
      return {
        kind: 'fixed_official',
        official,
        discountLabel: formatEnterpriseOfficialDiscount(sell / official),
      };
    }
  }

  return null;
}

export const SECTION_KEY_TO_DISPLAY_KIND = {
  video: 'video',
  image: 'image',
  '3d': '3d',
  audio: 'audio',
  text: 'text',
  upscale: 'upscale',
  mediaProcessing: 'media_processing',
  webTools: 'web_tools',
};

export const DISPLAY_KIND_TO_SECTION_KEY = Object.fromEntries(
  Object.entries(SECTION_KEY_TO_DISPLAY_KIND).map(([k, v]) => [v, k]),
);

function cloneDisplayOverridesMap(overrides = {}) {
  const next = {};
  for (const [key, value] of Object.entries(overrides || {})) {
    const normalized = normalizeDisplayModelKey(key);
    if (!normalized) continue;
    next[normalized] = normalizeDisplayOverrideRow(value);
  }
  return next;
}

export function applyLayoutOverridesToRows(rows = [], displayOverrides = {}) {
  if (!Array.isArray(rows) || rows.length === 0) return [];
  const overrides = displayOverrides || {};
  return rows.map((row) => {
    const key = normalizeDisplayModelKey(row?.model_name);
    if (!key) return row;
    const ov = overrides[key];
    if (!ov) return row;
    const normalized = normalizeDisplayOverrideRow(ov);
    const next = { ...row };
    if (normalized.display_kind) {
      next.display_kind = normalized.display_kind;
      next.display_kind_override = true;
    }
    if (normalized.sort_order !== '' && normalized.sort_order !== null && normalized.sort_order !== undefined) {
      next.sort_order = normalized.sort_order;
    } else if ('sort_order' in next) {
      delete next.sort_order;
    }
    if (normalized.display_name && normalized.display_name.trim()) {
      next.display_name = normalized.display_name.trim();
    }
    if (normalized.feature_project && normalized.feature_project.trim()) {
      next.feature_project = normalized.feature_project.trim();
    }
    return next;
  });
}

export function reorderSectionList(kinds = [], fromKind, toKind, position = null) {
  const list = [...kinds];
  const fromIdx = list.indexOf(fromKind);
  const toIdx = list.indexOf(toKind);
  if (fromIdx < 0 || toIdx < 0 || fromIdx === toIdx) return list;
  const [moved] = list.splice(fromIdx, 1);
  if (position === 'before' || position === 'after') {
    const anchorIdx = list.indexOf(toKind);
    const insertIdx = position === 'after' ? anchorIdx + 1 : anchorIdx;
    list.splice(insertIdx, 0, moved);
  } else {
    list.splice(toIdx, 0, moved);
  }
  return list;
}

export function moveSectionByStep(kinds = [], kind, delta) {
  const list = [...kinds];
  const idx = list.indexOf(kind);
  const nextIdx = idx + delta;
  if (idx < 0 || nextIdx < 0 || nextIdx >= list.length || nextIdx === idx) {
    return list;
  }
  const [moved] = list.splice(idx, 1);
  list.splice(nextIdx, 0, moved);
  return list;
}

function writeDisplayEntry(map, modelName, patch) {
  const key = normalizeDisplayModelKey(modelName);
  if (!key) return;
  const current = normalizeDisplayOverrideRow(map[key]);
  const updated = normalizeDisplayOverrideRow({ ...current, ...patch });
  if (hasCustomDisplayOverride(updated)) {
    map[key] = updated;
  } else {
    delete map[key];
  }
}

export function reorderModelsInSection(
  displayOverrides = {},
  sectionModelGroups = [],
  fromGroupIdx,
  toGroupIdx,
  sectionDisplayKind = '',
) {
  const groups = (sectionModelGroups || []).map((g) =>
    Array.isArray(g) ? g.filter(Boolean) : g?.modelNames ? [...g.modelNames].filter(Boolean) : [g].filter(Boolean),
  );
  if (
    fromGroupIdx < 0 ||
    toGroupIdx < 0 ||
    fromGroupIdx >= groups.length ||
    toGroupIdx >= groups.length ||
    fromGroupIdx === toGroupIdx
  ) {
    return cloneDisplayOverridesMap(displayOverrides);
  }
  const [moved] = groups.splice(fromGroupIdx, 1);
  groups.splice(toGroupIdx, 0, moved);

  const next = cloneDisplayOverridesMap(displayOverrides);
  groups.forEach((modelNames, idx) => {
    const sortOrder = (idx + 1) * 10;
    for (const modelName of modelNames) {
      const patch = { sort_order: sortOrder };
      if (sectionDisplayKind) {
        const currentKind = normalizeDisplayOverrideRow(next[normalizeDisplayModelKey(modelName)]).display_kind;
        if (currentKind) {
          patch.display_kind = currentKind;
        }
      }
      writeDisplayEntry(next, modelName, patch);
    }
  });
  return next;
}

export function moveModelGroupToSection(
  displayOverrides = {},
  modelNames = [],
  targetDisplayKind,
  targetSectionGroups = [],
  insertIndex = null,
) {
  const moving = (Array.isArray(modelNames) ? modelNames : [modelNames])
    .map((m) => String(m || '').trim())
    .filter(Boolean);
  if (moving.length === 0 || !targetDisplayKind) {
    return cloneDisplayOverridesMap(displayOverrides);
  }
  const movingSet = new Set(moving.map(normalizeDisplayModelKey));
  const groups = (targetSectionGroups || [])
    .map((g) =>
      Array.isArray(g)
        ? g.filter(Boolean)
        : g?.modelNames
          ? [...g.modelNames].filter(Boolean)
          : [g].filter(Boolean),
    )
    .filter((names) => names.length > 0 && !names.every((n) => movingSet.has(normalizeDisplayModelKey(n))));

  const boundedIdx =
    insertIndex === null || insertIndex === undefined || !Number.isInteger(insertIndex)
      ? groups.length
      : Math.max(0, Math.min(groups.length, insertIndex));
  groups.splice(boundedIdx, 0, moving);

  const next = cloneDisplayOverridesMap(displayOverrides);
  groups.forEach((names, idx) => {
    const sortOrder = (idx + 1) * 10;
    for (const name of names) {
      const isMoved = movingSet.has(normalizeDisplayModelKey(name));
      writeDisplayEntry(next, name, {
        ...(isMoved ? { display_kind: targetDisplayKind } : {}),
        sort_order: sortOrder,
      });
    }
  });
  return next;
}

export function hasLayoutDraftChanges(
  savedDisplayOverrides = {},
  draftDisplayOverrides = {},
  savedSectionOrder = [],
  draftSectionOrder = [],
) {
  const displayChanged =
    buildEnterprisePricingDisplayValue(savedDisplayOverrides) !==
    buildEnterprisePricingDisplayValue(draftDisplayOverrides);
  const savedOrderVal = buildEnterprisePricingSectionOrderValue(
    resolveOrderedDisplayKinds(savedSectionOrder),
  );
  const draftOrderVal = buildEnterprisePricingSectionOrderValue(
    resolveOrderedDisplayKinds(draftSectionOrder),
  );
  return displayChanged || savedOrderVal !== draftOrderVal;
}
