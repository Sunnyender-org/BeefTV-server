export const ENTERPRISE_PRICEBOOK_URL = '/api/option/enterprise_pricebook';

function basePriceFields(entry) {
  if (entry.video_pricing) {
    const video = entry.video_pricing;
    return [
      ...Object.keys(video.rates || {})
        .sort()
        .flatMap((resolution) => [
          {
            path: ['video_pricing', 'rates', resolution, 'output'],
            label: '输出',
            resolution,
          },
          {
            path: ['video_pricing', 'rates', resolution, 'reference_video'],
            label: '参考视频',
            resolution,
          },
        ]),
      { path: ['video_pricing', 'reference_image'], label: '参考图片' },
      {
        path: ['video_pricing', 'min_reference_seconds'],
        label: '参考视频最低计费秒数',
        seconds: true,
      },
    ];
  }
  if ('fixed_cny' in entry) return [{ path: ['fixed_cny'], label: '每次调用' }];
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

export function enterprisePriceFields(entry) {
  const fields = basePriceFields(entry);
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
        ['tokens', 'seconds', 'combined_seconds'].includes(video.mode) &&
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
            onlyKeys(rate, ['output', 'reference_video']) &&
            number(rate.output, true) &&
            number(rate.reference_video),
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
