export const ENTERPRISE_PRICEBOOK_URL = '/api/option/enterprise_pricebook';

const RESOLUTION_ORDER = ['480p', '720p', '768p', '1080p', '2k', '4k'];
const WAN3_MODEL_NAMES = new Set([
  'wan3.0-video',
  'wan3.0-video-prime',
  'happywan',
  'happywan-prime',
]);

export function sortVideoResolutions(keys = []) {
  return [...keys].sort((a, b) => {
    const ai = RESOLUTION_ORDER.indexOf(String(a).toLowerCase());
    const bi = RESOLUTION_ORDER.indexOf(String(b).toLowerCase());
    if (ai !== -1 && bi !== -1) return ai - bi;
    if (ai !== -1) return -1;
    if (bi !== -1) return 1;
    return String(a).localeCompare(String(b));
  });
}

export function enterpriseCategoryForEntry(name, entry, meta = null) {
  if (
    meta?.category === 'video' ||
    meta?.category === 'image' ||
    meta?.category === 'tokens'
  ) {
    return meta.category;
  }
  if (
    entry?.video_pricing ||
    meta?.resolution_multipliers ||
    WAN3_MODEL_NAMES.has(name)
  ) {
    return 'video';
  }
  if (entry && !entry.video_pricing && 'fixed_cny' in entry) {
    return 'image';
  }
  return 'tokens';
}

export function enterpriseUnitLabel(entry, meta = null, name = '') {
  if (entry?.video_pricing) {
    return entry.video_pricing.mode === 'tokens'
      ? '元 / 百万视频 Tokens'
      : '元 / 秒';
  }
  switch (meta?.unit) {
    case 'second':
      return '元 / 秒';
    case 'minute':
      return '元 / 分钟';
    case 'song':
      return '元 / 首';
    case 'image':
      return '元 / 张';
    case 'request':
      return '元 / 次';
    default:
      break;
  }
  if (WAN3_MODEL_NAMES.has(name)) return '元 / 秒';
  if (entry && 'fixed_cny' in entry) return '元 / 次';
  return '元 / 百万 Tokens';
}

export function formatEnterpriseOfficialDiscount(ratio) {
  const n = Number(ratio);
  if (!Number.isFinite(n) || n <= 0) return '';
  if (Math.abs(n - 1) <= 1e-6) return '官方原价';
  if (n < 1) {
    const displayed = Math.ceil(n * 100 - 1e-9) / 10;
    return displayed >= 10 ? '官方原价' : `官方 ${displayed} 折`;
  }
  const multiple = Math.round(n * 100) / 100;
  return multiple <= 1 ? '官方原价' : `官方 ${multiple}×`;
}

const roundPreviewPrice = (value) => Math.round(Number(value) * 1e6) / 1e6;

export function computeEnterpriseVideoPreview(entry, meta = null) {
  if (!entry || !meta) return null;
  if (
    meta.resolution_multipliers &&
    !entry.video_pricing &&
    'fixed_cny' in entry
  ) {
    const base = Number(entry.fixed_cny);
    if (!Number.isFinite(base) || base <= 0) return null;
    const officialPerSecond = meta.official_per_second || {};
    const tiers = sortVideoResolutions(
      Object.keys(meta.resolution_multipliers),
    ).map((resolution) => {
      const mul = Number(meta.resolution_multipliers[resolution]);
      const price = roundPreviewPrice(base * mul);
      const officialRaw = officialPerSecond[resolution.toLowerCase()];
      const official =
        Number.isFinite(Number(officialRaw)) && Number(officialRaw) > 0
          ? Number(officialRaw)
          : null;
      const ratio = official ? (base * mul) / official : null;
      return { resolution, price, official, ratio };
    });
    const ratios = tiers
      .map((item) => item.ratio)
      .filter((r) => Number.isFinite(r) && r > 0);
    const minRatio = ratios.length ? Math.min(...ratios) : null;
    return {
      kind: 'multiplier_seconds',
      tiers,
      hasOfficial: tiers.some((item) => item.official !== null),
      discountLabel:
        minRatio !== null ? formatEnterpriseOfficialDiscount(minRatio) : '',
    };
  }
  if (entry.video_pricing) {
    const video = entry.video_pricing;
    const resolutions = sortVideoResolutions(Object.keys(video.rates || {}));
    const ratios = [];
    const tiers = [];
    if (video.mode === 'tokens' && meta.official_video_tokens) {
      for (const resolution of resolutions) {
        const rate = video.rates[resolution];
        const off = meta.official_video_tokens[resolution.toLowerCase()];
        if (!rate || !off) continue;
        const outRatio =
          off.output > 0 && rate.output > 0 ? rate.output / off.output : null;
        const inRatio =
          off.input > 0 && rate.reference_video > 0
            ? rate.reference_video / off.input
            : null;
        if (outRatio) ratios.push(outRatio);
        if (inRatio) ratios.push(inRatio);
        if (outRatio || inRatio) {
          tiers.push({
            resolution,
            officialOutput: off.output || null,
            officialInput: off.input || null,
            ratio: outRatio ?? inRatio,
          });
        }
      }
    } else if (video.mode !== 'tokens' && meta.official_per_second) {
      for (const resolution of resolutions) {
        const rate = video.rates[resolution];
        const offSec = meta.official_per_second[resolution.toLowerCase()];
        if (!rate || !(offSec > 0) || !(rate.output > 0)) continue;
        const ratio = rate.output / offSec;
        ratios.push(ratio);
        tiers.push({ resolution, official: offSec, ratio });
      }
    }
    if (!ratios.length) return null;
    const minRatio = Math.min(...ratios);
    return {
      kind: 'video_official',
      mode: video.mode,
      tiers,
      discountLabel: formatEnterpriseOfficialDiscount(minRatio),
    };
  }
  return null;
}

const shouldShowOptionalNumericField = (
  supported,
  currentValue,
  savedValue,
) =>
  Boolean(supported) ||
  Number(savedValue) > 0 ||
  Number(currentValue) > 0 ||
  (currentValue !== undefined && currentValue !== 0);

function basePriceFields(entry, meta = null, name = '', savedEntry = null) {
  if (entry.video_pricing) {
    const video = entry.video_pricing;
    const savedVideo = savedEntry?.video_pricing || null;
    const resolutions = sortVideoResolutions(Object.keys(video.rates || {}));
    const fields = [];
    if (video.mode === 'tokens') {
      for (const resolution of resolutions) {
        fields.push(
          {
            path: ['video_pricing', 'rates', resolution, 'output'],
            label: '无参考视频',
            resolution,
          },
          {
            path: ['video_pricing', 'rates', resolution, 'reference_video'],
            label: '含参考视频',
            resolution,
          },
        );
      }
      if (
        shouldShowOptionalNumericField(
          false,
          video.reference_image,
          savedVideo?.reference_image,
        )
      ) {
        fields.push({
          path: ['video_pricing', 'reference_image'],
          label: '参考图片',
        });
      }
      if (
        shouldShowOptionalNumericField(
          false,
          video.min_reference_seconds,
          savedVideo?.min_reference_seconds,
        )
      ) {
        fields.push({
          path: ['video_pricing', 'min_reference_seconds'],
          label: '参考视频最低计费秒数',
          seconds: true,
        });
      }
      return fields;
    }
    if (video.mode === 'kling_v4_seconds') {
      const normalizedModel = String(name || '').trim().toLowerCase();
      const supportsHDR =
        normalizedModel !== 'kling-4.0-flash' &&
        normalizedModel !== 'kling-4.5-preview';
      for (const resolution of resolutions) {
        const rate = video.rates?.[resolution];
        const savedRate = savedVideo?.rates?.[resolution];
        fields.push({
          path: ['video_pricing', 'rates', resolution, 'output'],
          label: '输出',
          resolution,
        });
        if (
          normalizedModel !== 'kling-4.5-preview' &&
          (meta?.supports_reference_video !== false ||
            Number(rate?.reference_video) > 0 ||
            Number(savedRate?.reference_video) > 0)
        ) {
          fields.push({
            path: ['video_pricing', 'rates', resolution, 'reference_video'],
            label: '含视频输入',
            resolution,
          });
        }
        const resLower = String(resolution || '').toLowerCase();
        if (
          supportsHDR &&
          (resLower === '1080p' ||
            resLower === '4k' ||
            Number(rate?.hdr) > 0)
        ) {
          fields.push({
            path: ['video_pricing', 'rates', resolution, 'hdr'],
            label: 'HDR 附加费',
            resolution,
          });
        }
      }
      return fields;
    }
    if (video.mode === 'combined_seconds') {
      for (const resolution of resolutions) {
        fields.push(
          {
            path: ['video_pricing', 'rates', resolution, 'output'],
            label: '输出',
            resolution,
          },
          {
            path: ['video_pricing', 'rates', resolution, 'reference_video'],
            label: '含视频输入',
            resolution,
          },
        );
      }
      fields.push(
        { path: ['video_pricing', 'reference_image'], label: '参考图片' },
        {
          path: ['video_pricing', 'min_reference_seconds'],
          label: '参考视频最低计费秒数',
          seconds: true,
        },
      );
      return fields;
    }
    for (const resolution of resolutions) {
      const rate = video.rates?.[resolution];
      const savedRate = savedVideo?.rates?.[resolution];
      fields.push({
        path: ['video_pricing', 'rates', resolution, 'output'],
        label: '输出',
        resolution,
      });
      if (
        shouldShowOptionalNumericField(
          meta?.supports_reference_video,
          rate?.reference_video,
          savedRate?.reference_video,
        )
      ) {
        fields.push({
          path: ['video_pricing', 'rates', resolution, 'reference_video'],
          label: '参考视频',
          resolution,
        });
      }
    }
    if (
      shouldShowOptionalNumericField(
        meta?.supports_reference_image,
        video.reference_image,
        savedVideo?.reference_image,
      )
    ) {
      fields.push({
        path: ['video_pricing', 'reference_image'],
        label: '参考图片',
      });
    }
    if (
      shouldShowOptionalNumericField(
        false,
        video.min_reference_seconds,
        savedVideo?.min_reference_seconds,
      )
    ) {
      fields.push({
        path: ['video_pricing', 'min_reference_seconds'],
        label: '参考视频最低计费秒数',
        seconds: true,
      });
    }
    return fields;
  }
  if ('fixed_cny' in entry) {
    return [
      {
        path: ['fixed_cny'],
        label:
          meta?.field_label ||
          (WAN3_MODEL_NAMES.has(name) ? '480p 基准秒价' : '每次调用'),
      },
    ];
  }
  return [
    { path: ['input_cny'], label: '输入' },
    { path: ['output_cny'], label: '输出' },
    { path: ['cache_read_cny'], label: '缓存读取' },
    { path: ['cache_write_cny'], label: '缓存写入' },
  ];
}

export function enterpriseFieldValue(entry, path) {
  return path.reduce((value, key) => value?.[key], entry);
}

export function updateEnterpriseField(entry, path, value) {
  const [key, ...rest] = path;
  return {
    ...entry,
    [key]: rest.length
      ? updateEnterpriseField(entry[key] || {}, rest, value)
      : value,
  };
}

const object = (value) =>
  value !== null && typeof value === 'object' && !Array.isArray(value);
const number = (value, positive = false) =>
  typeof value === 'number' &&
  Number.isFinite(value) &&
  (positive ? value > 0 : value >= 0);
const onlyKeys = (value, keys) =>
  Object.keys(value).every((key) => keys.includes(key));
const validName = (name, max) =>
  name.length > 0 &&
  name.trim() === name &&
  new TextEncoder().encode(name).length <= max &&
  !['__proto__', 'constructor', 'prototype'].includes(name);

export function enterprisePriceFields(
  entry,
  meta = null,
  name = '',
  savedEntry = null,
) {
  const fields = basePriceFields(entry, meta, name, savedEntry);
  if (!entry.long_context_tier) return fields;
  return [
    ...fields,
    {
      path: ['long_context_tier', 'threshold_tokens'],
      label: '长上下文阈值',
      tokens: true,
    },
    {
      path: ['long_context_tier', 'input_ratio'],
      label: '长上下文输入倍率',
      ratio: true,
    },
    {
      path: ['long_context_tier', 'output_ratio'],
      label: '长上下文输出倍率',
      ratio: true,
    },
    {
      path: ['long_context_tier', 'cache_ratio'],
      label: '长上下文缓存倍率',
      ratio: true,
    },
  ];
}

export function validateEnterprisePrices(prices) {
  if (!object(prices) || Object.keys(prices).length > 512) return false;
  return Object.entries(prices).every(([name, entry]) => {
    if (!validName(name, 191) || !object(entry)) return false;
    const tier = entry.long_context_tier;
    if (
      tier !== undefined &&
      (!object(tier) ||
        !onlyKeys(tier, [
          'threshold_tokens',
          'input_ratio',
          'output_ratio',
          'cache_ratio',
        ]) ||
        !Number.isSafeInteger(tier.threshold_tokens) ||
        tier.threshold_tokens <= 0 ||
        !['input_ratio', 'output_ratio', 'cache_ratio'].every(
          (key) => number(tier[key], true) && tier[key] <= 100,
        ))
    )
      return false;
    if (entry.video_pricing) {
      if (
        !onlyKeys(entry, ['video_pricing', 'input_cny', 'output_cny']) ||
        (entry.input_cny !== undefined && entry.input_cny !== 0) ||
        (entry.output_cny !== undefined && entry.output_cny !== 0)
      )
        return false;
      const video = entry.video_pricing;
      return (
        object(video) &&
        onlyKeys(video, [
          'mode',
          'rates',
          'reference_image',
          'free_reference_images',
          'min_reference_seconds',
          'fal_reference',
        ]) &&
        ['tokens', 'seconds', 'combined_seconds', 'kling_v4_seconds'].includes(video.mode) &&
        object(video.rates) &&
        Object.keys(video.rates).length > 0 &&
        Object.keys(video.rates).length <= 16 &&
        number(video.reference_image) &&
        (video.free_reference_images === undefined ||
          (Number.isInteger(video.free_reference_images) &&
            video.free_reference_images >= 0 &&
            video.free_reference_images <= 12)) &&
        (video.fal_reference === undefined ||
          (object(video.fal_reference) &&
            onlyKeys(video.fal_reference, ['usd_cny', 'reserve_usd']) &&
            number(video.fal_reference.usd_cny, true) &&
            video.fal_reference.usd_cny >= 5 &&
            video.fal_reference.usd_cny <= 10 &&
            number(video.fal_reference.reserve_usd, true) &&
            video.fal_reference.reserve_usd <= 100)) &&
        Number.isInteger(video.min_reference_seconds) &&
        video.min_reference_seconds >= 0 &&
        video.min_reference_seconds <= 30 &&
        Object.entries(video.rates).every(
          ([resolution, rate]) =>
            validName(resolution, 32) &&
            object(rate) &&
            onlyKeys(rate, ['output', 'reference_video', 'hdr']) &&
            number(rate.output, true) &&
            number(rate.reference_video) &&
            (rate.hdr === undefined || number(rate.hdr)),
        )
      );
    }
    if ('fixed_cny' in entry)
      return (
        onlyKeys(entry, ['fixed_cny', 'input_cny', 'output_cny']) &&
        (entry.input_cny === undefined || entry.input_cny === 0) &&
        (entry.output_cny === undefined || entry.output_cny === 0) &&
        number(entry.fixed_cny, true)
      );
    return (
      onlyKeys(entry, [
        'input_cny',
        'output_cny',
        'cache_read_cny',
        'cache_write_cny',
        'long_context_tier',
      ]) &&
      number(entry.input_cny, true) &&
      ['output_cny', 'cache_read_cny', 'cache_write_cny'].every((key) =>
        number(entry[key]),
      )
    );
  });
}

// Parsing and staging are pure: importing never writes to the API or saved baseline.
export function parseEnterprisePriceImport(text) {
  const parsed = JSON.parse(text);
  let prices = parsed;
  if (Array.isArray(parsed)) {
    prices = Object.create(null);
    for (const row of parsed) {
      if (
        !object(row) ||
        typeof row.model !== 'string' ||
        Object.hasOwn(prices, row.model)
      )
        throw new Error('duplicate_or_invalid_model');
      prices[row.model] = row.price;
    }
  }
  if (!validateEnterprisePrices(prices) || !Object.keys(prices).length)
    throw new Error('invalid_price_import');
  return prices;
}

export function stageEnterprisePriceImport(current, imported) {
  for (const [name, entry] of Object.entries(imported)) {
    if (
      current[name]?.video_pricing &&
      current[name].video_pricing.mode !== entry.video_pricing?.mode
    )
      throw new Error('video_mode_change');
  }
  const next = { ...current, ...imported };
  if (!validateEnterprisePrices(next)) throw new Error('invalid_price_import');
  return next;
}

export function changedEnterpriseModels(saved, prices) {
  return Object.keys(prices).filter(
    (name) => JSON.stringify(prices[name]) !== JSON.stringify(saved[name]),
  );
}
