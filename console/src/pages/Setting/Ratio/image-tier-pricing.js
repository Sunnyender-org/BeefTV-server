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

export const IMAGE_TIER_FAMILIES = {
  quality: {
    qualities: ['low', 'medium', 'high', 'xhigh', 'max'],
    resolutions: ['1K', '2K', '4K'],
    headerLabel: '质量',
    labels: {
      low: '低',
      medium: '中',
      high: '高',
      xhigh: '超高',
      max: '极致',
    },
  },
  seedream: {
    qualities: ['standard', 'layers'],
    resolutions: ['1K', '2K'],
    headerLabel: '模式',
    labels: {
      standard: '标准',
      layers: '分层',
    },
  },
  kling: {
    qualities: ['standard'],
    resolutions: ['2K', '4K', '8K'],
    headerLabel: '模式',
    labels: {
      standard: '标准',
    },
  },
  nano_banana_3: {
    qualities: ['standard'],
    resolutions: ['1K', '2K', '4K', '8K'],
    headerLabel: '模式',
    labels: {
      standard: '标准',
    },
  },
  kling_long: {
    qualities: ['webpage', 'ecommerce_short', 'ecommerce_medium', 'ecommerce_long'],
    resolutions: ['1K', '2K'],
    headerLabel: '技能/长度',
    labels: {
      webpage: '网页设计',
      ecommerce_short: '电商·短',
      ecommerce_medium: '电商·中',
      ecommerce_long: '电商·长',
    },
  },
};

const THREE_QUALITY_MODELS = new Set(['gpt-image-2', 'tencent-og-image2']);

const FAMILY_BY_QUALITY = {};
for (const [family, spec] of Object.entries(IMAGE_TIER_FAMILIES)) {
  for (const quality of spec.qualities) {
    if (!FAMILY_BY_QUALITY[quality]) {
      FAMILY_BY_QUALITY[quality] = family;
    }
  }
}

export function parseImageTierKey(key) {
  if (typeof key !== 'string' || !key.includes('/')) return null;
  if (key.endsWith('/reference')) {
    const base = key.slice(0, -'/reference'.length);
    return base ? { base, kind: 'reference' } : null;
  }
  const lastSlash = key.lastIndexOf('/');
  const prevSlash = key.lastIndexOf('/', lastSlash - 1);
  if (prevSlash <= 0) return null;
  const base = key.slice(0, prevSlash);
  const quality = key.slice(prevSlash + 1, lastSlash);
  const resolution = key.slice(lastSlash + 1);
  const inferred = inferImageTierFamily(base);
  const family =
    inferred && IMAGE_TIER_FAMILIES[inferred]?.qualities.includes(quality)
      ? inferred
      : FAMILY_BY_QUALITY[quality];
  if (!family) return null;
  if (!IMAGE_TIER_FAMILIES[family].resolutions.includes(resolution)) {
    return null;
  }
  return { base, kind: 'tier', family, quality, resolution };
}

export function inferImageTierFamily(modelName) {
  const id = String(modelName || '').trim();
  if (!id || id.includes('/')) return null;
  const lower = id.toLowerCase();
  if (
    lower === 'gpt-image-2' ||
    lower.startsWith('gpt-image-2.') ||
    lower.startsWith('tencent-og-image2')
  ) {
    return 'quality';
  }
  if (lower.startsWith('dola-seedream-') || lower.startsWith('seedream-')) {
    return 'seedream';
  }
  if (lower === 'kling-image-4.0') {
    return 'kling';
  }
  if (lower === 'nano-banana-3') {
    return 'nano_banana_3';
  }
  if (lower === 'kling-long-image-4.0') {
    return 'kling_long';
  }
  return null;
}

export function resolveImageTierGrid(group) {
  if (!group) return { qualities: [], resolutions: [] };
  const spec = IMAGE_TIER_FAMILIES[group.family] || IMAGE_TIER_FAMILIES.quality;
  if (group.family === 'quality' && THREE_QUALITY_MODELS.has(group.baseName)) {
    const allowed = new Set(['low', 'medium', 'high', ...group.qualities]);
    return {
      qualities: spec.qualities.filter((q) => allowed.has(q)),
      resolutions: [...spec.resolutions],
    };
  }
  return {
    qualities: [...spec.qualities],
    resolutions: [...spec.resolutions],
  };
}

export function groupImageTierKeys(
  keys,
  {
    canGroupKey = () => true,
    canAttachBase = canGroupKey,
    includeEmptyKnownBases = false,
  } = {},
) {
  const uniqueKeys = [...new Set((keys || []).filter(Boolean))];
  const keySet = new Set(uniqueKeys);
  const buckets = new Map();

  for (const key of uniqueKeys) {
    if (!canGroupKey(key)) continue;
    const parsed = parseImageTierKey(key);
    if (!parsed || parsed.kind !== 'tier') continue;
    let bucket = buckets.get(parsed.base);
    if (!bucket) {
      bucket = {
        baseName: parsed.base,
        family: parsed.family,
        tiers: [],
      };
      buckets.set(parsed.base, bucket);
    }
    if (bucket.family !== parsed.family) continue;
    bucket.tiers.push({ ...parsed, key });
  }

  if (includeEmptyKnownBases) {
    for (const key of uniqueKeys) {
      if (buckets.has(key)) continue;
      const family = inferImageTierFamily(key);
      if (!family) continue;
      if (!canAttachBase(key)) continue;
      buckets.set(key, {
        baseName: key,
        family,
        tiers: [],
      });
    }
  }

  const groups = new Map();
  const consumedKeys = new Set();

  for (const [baseName, bucket] of buckets.entries()) {
    const spec = IMAGE_TIER_FAMILIES[bucket.family];
    const tierKeys = {};
    for (const tier of bucket.tiers) {
      if (!tierKeys[tier.quality]) tierKeys[tier.quality] = {};
      tierKeys[tier.quality][tier.resolution] = tier.key;
      consumedKeys.add(tier.key);
    }
    const qualities = spec.qualities.filter((q) => tierKeys[q]);
    const resolutions = spec.resolutions.filter((r) =>
      qualities.some((q) => tierKeys[q]?.[r]),
    );
    const tierKeyList = [];
    for (const q of qualities) {
      for (const r of resolutions) {
        if (tierKeys[q]?.[r]) tierKeyList.push(tierKeys[q][r]);
      }
    }

    const refCandidate = `${baseName}/reference`;
    const referenceKey =
      keySet.has(refCandidate) && canGroupKey(refCandidate)
        ? refCandidate
        : null;
    if (referenceKey) consumedKeys.add(referenceKey);

    const baseKey =
      keySet.has(baseName) && canAttachBase(baseName) ? baseName : null;
    if (baseKey) consumedKeys.add(baseKey);

    const allKeys = [
      ...(baseKey ? [baseKey] : []),
      ...tierKeyList,
      ...(referenceKey ? [referenceKey] : []),
    ];

    groups.set(baseName, {
      baseName,
      family: bucket.family,
      qualities,
      resolutions,
      tierKeys,
      tierKeyList,
      referenceKey,
      baseKey,
      allKeys,
    });
  }

  const items = [];
  for (const group of groups.values()) {
    items.push({
      kind: 'image-matrix',
      id: `matrix:${group.baseName}`,
      modelName: group.baseName,
      group,
    });
  }
  for (const key of uniqueKeys) {
    if (consumedKeys.has(key)) continue;
    items.push({
      kind: 'single',
      id: groups.has(key) ? `single:${key}` : key,
      modelName: key,
      key,
    });
  }
  items.sort((a, b) => {
    const cmp = a.modelName.localeCompare(b.modelName);
    if (cmp !== 0) return cmp;
    return a.id.localeCompare(b.id);
  });

  return { groups, consumedKeys, items };
}

export function matchesImageTierGroup(group, query) {
  const needle = String(query || '')
    .trim()
    .toLowerCase();
  if (!needle) return true;
  if (group.baseName.toLowerCase().includes(needle)) return true;
  return group.allKeys.some((key) => key.toLowerCase().includes(needle));
}

export function shouldAutoExpandImageTierGroup(group, query) {
  const needle = String(query || '')
    .trim()
    .toLowerCase();
  if (!needle) return false;
  if (needle.includes('/')) {
    return group.allKeys.some((key) => key.toLowerCase().includes(needle));
  }
  if (group.baseName.toLowerCase().includes(needle)) return false;
  return group.allKeys.some((key) => key.toLowerCase().includes(needle));
}

export function formatCompactPrice(value, prefix = '') {
  const num = Number(value);
  if (value === '' || value === null || value === undefined) return '—';
  if (!Number.isFinite(num)) return '—';
  const text = Number(num.toFixed(6)).toString();
  return `${prefix}${text}`;
}

export function summarizeImageTierGroup(group, getPrice) {
  const tierValues = group.tierKeyList
    .map((key) => Number(getPrice(key)))
    .filter((value) => Number.isFinite(value) && value >= 0);
  const minPrice = tierValues.length ? Math.min(...tierValues) : null;
  const maxPrice = tierValues.length ? Math.max(...tierValues) : null;

  let referencePrice = null;
  if (group.referenceKey) {
    const raw = getPrice(group.referenceKey);
    const num = Number(raw);
    if (
      raw !== '' &&
      raw !== null &&
      raw !== undefined &&
      Number.isFinite(num)
    ) {
      referencePrice = num;
    }
  }

  let basePrice = null;
  if (group.baseKey) {
    const raw = getPrice(group.baseKey);
    const num = Number(raw);
    if (
      raw !== '' &&
      raw !== null &&
      raw !== undefined &&
      Number.isFinite(num)
    ) {
      basePrice = num;
    }
  }

  return {
    tierCount: group.tierKeyList.length,
    minPrice,
    maxPrice,
    referencePrice,
    basePrice,
  };
}
