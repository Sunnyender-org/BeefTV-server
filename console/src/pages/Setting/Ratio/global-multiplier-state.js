import { buildGlobalUSDPricebookValue } from './global-usd-pricebook-state';
import { groupImageTierKeys } from './image-tier-pricing';

export const extractGlobalImageTierGroups = (saved, tierDrafts = {}) => {
  const keys = [...Object.keys(saved || {}), ...Object.keys(tierDrafts || {})];
  return groupImageTierKeys(keys, {
    canGroupKey: (key) =>
      Object.hasOwn(tierDrafts || {}, key) ||
      saved?.[key]?.mode === 'per_request',
    includeEmptyKnownBases: true,
  }).groups;
};

export const updateGlobalTierDraft = (saved, tierDrafts, key, value) => {
  const isBlank = value === '' || value === null || value === undefined;
  const hasSaved = Object.hasOwn(saved || {}, key);
  const savedPrice = hasSaved ? saved[key]?.per_request_usd : undefined;
  if (
    (!hasSaved && isBlank) ||
    (hasSaved && typeof value === 'number' && value === savedPrice)
  ) {
    if (!Object.hasOwn(tierDrafts || {}, key)) return tierDrafts || {};
    const next = { ...tierDrafts };
    delete next[key];
    return next;
  }
  return { ...(tierDrafts || {}), [key]: value };
};

export const providerForModel = (name) => {
  if (name.startsWith('gpt-') && !name.startsWith('gpt-image-'))
    return 'OpenAI';
  if (name.startsWith('claude-')) return 'Anthropic';
  if (name.startsWith('grok-')) return 'xAI';
  if (name.startsWith('deepseek-')) return 'DeepSeek';
  if (name.startsWith('glm-')) return 'GLM';
  if (name === 'kimi-k3') return 'Kimi K3';
  return 'Other';
};
export const recommendedMultiplier = (name) =>
  ({
    OpenAI: 0.3,
    Anthropic: 0.4,
    xAI: 0.3,
    DeepSeek: 0.65,
    GLM: 0.65,
    'Kimi K3': 0.65,
  })[providerForModel(name)];
export const priceFields = [
  'input_usd',
  'output_usd',
  'cache_read_usd',
  'cache_write_usd',
];
export const discountLabel = (value) => {
  const n = Number(value);
  if (!Number.isFinite(n) || n <= 0) return '—';
  const displayed = Math.ceil((n < 1 ? n * 10 : n) * 10 - 1e-9) / 10;
  return n < 1 ? `${displayed} 折` : `${displayed}×`;
};
export const formatUSDPrice = (value) =>
  value == null
    ? '—'
    : `$${Number(value)
        .toFixed(6)
        .replace(/\.?0+$/, '')}`;
// Fixed-price models: "image" bills per generated image, "second" bills the
// saved price per 480p second and scales other resolutions by the reference's
// video_shape. Anything else is a plain per-request price.
export const unitForModel = (name, reference) => {
  if (reference?.unit) return reference.unit;
  if (/imagine-video|video/.test(name)) return 'second';
  return 'image';
};
export const hasPerRequestReference = (reference) =>
  Number(reference?.per_request_usd) > 0;
export const videoPricePreview = (reference, basePerSecond) => {
  const shape = reference?.video_shape;
  const base = Number(basePerSecond);
  if (!shape || !(base > 0)) return null;
  return {
    perSecond: Object.fromEntries(
      Object.entries(shape.resolution_multipliers || {}).map(([res, m]) => [
        res,
        Math.round(base * Number(m) * 1e6) / 1e6,
      ]),
    ),
    inputImage:
      Math.round(base * Number(shape.input_image_ratio || 0) * 1e6) / 1e6,
  };
};

export const multiplierPrice = (
  original,
  reference,
  multiplier,
  version,
  referenceKey,
  isRequest = original?.mode === 'per_request',
) => {
  const n = Number(multiplier);
  if (!reference || !Number.isFinite(n) || n <= 0) return null;
  if (isRequest) {
    if (!hasPerRequestReference(reference)) return null;
    return {
      mode: 'per_request',
      per_request_usd:
        Math.round(Number(reference.per_request_usd) * n * 1e6) / 1e6,
      pricing_mode: 'multiplier',
      pricing_multiplier: n,
      reference_version: version,
      reference_key: referenceKey,
    };
  }
  if (!(Number(reference.input_usd) > 0)) return null;
  if (
    priceFields.some(
      (field) =>
        reference[field] == null ||
        !Number.isFinite(Number(reference[field])) ||
        Number(reference[field]) < 0,
    )
  )
    return null;
  const result = {
    ...original,
    mode: 'token',
    pricing_mode: 'multiplier',
    pricing_multiplier: n,
    reference_version: version,
    reference_key: referenceKey,
  };
  for (const field of priceFields)
    result[field] = Math.round(Number(reference[field]) * n * 1e6) / 1e6;
  if (result.input_usd <= 0) return null;
  delete result.per_request_usd;
  return result;
};
export const prepareMultiplierRows = (
  saved,
  pricingModels,
  references,
  version,
) => {
  const tierGroups = extractGlobalImageTierGroups(saved);
  const names = [...new Set(pricingModels.map((p) => p.model_name))]
    .filter(Boolean)
    .sort();
  return Object.fromEntries(
    names.map((name) => {
      const original = saved[name];
      const hasTierGroup = tierGroups.has(name);
      const isRequest = original
        ? original.mode === 'per_request'
        : hasTierGroup ||
          pricingModels.find((p) => p.model_name === name)?.quota_type === 1;
      const referenceKey = original?.reference_key || name;
      const reference = references[referenceKey];
      // Fixed-price models default to the official price itself; a saved
      // fixed price is never re-proposed until the operator touches it.
      let multiplier = original?.pricing_multiplier;
      if (multiplier == null && isRequest)
        multiplier =
          !original && !hasTierGroup && hasPerRequestReference(reference)
            ? 1
            : '';
      if (multiplier == null) multiplier = recommendedMultiplier(name) ?? '';
      // Persisted prices remain frozen until the operator edits or reapplies a preset.
      const shouldPropose = original
        ? isRequest
          ? false
          : original.pricing_mode !== 'manual' &&
            original.pricing_multiplier == null
        : !hasTierGroup;
      const proposed = shouldPropose
        ? multiplierPrice(
            original,
            reference,
            multiplier,
            version,
            referenceKey,
            isRequest,
          )
        : null;
      return [
        name,
        {
          name,
          multiplier,
          referenceKey,
          isRequest,
          hasTierGroup,
          unit: isRequest ? unitForModel(name, reference) : 'token',
          unpriced: !original && !hasTierGroup,
          proposed,
          manual: original ? original.pricing_mode === 'manual' : hasTierGroup,
        },
      ];
    }),
  );
};
export const rowHasReference = (row, references) => {
  const reference = references[row.referenceKey];
  return row.isRequest
    ? hasPerRequestReference(reference)
    : priceFields.every((f) => reference?.[f] != null);
};

// Save is blocked when a proposed price is unusable, or when a token row that
// has an official reference lost its multiplier. Fixed-price rows may sit
// with an empty multiplier: that is the normal state of a hand-entered price.
export const hasInvalidRows = (rows, references, tierDrafts = {}) =>
  Object.values(tierDrafts || {}).some(
    (value) =>
      !(typeof value === 'number' && Number.isFinite(value) && value > 0),
  ) ||
  Object.values(rows).some((row) => {
    if (row.proposed) {
      if (row.isRequest) return !(Number(row.proposed.per_request_usd) > 0);
      const output = row.proposed.output_usd;
      return (
        !(Number(row.proposed.input_usd) > 0) ||
        output == null ||
        output === '' ||
        !Number.isFinite(Number(output)) ||
        Number(output) < 0
      );
    }
    return (
      !row.manual &&
      !row.isRequest &&
      rowHasReference(row, references) &&
      (!(Number(row.multiplier) > 0) ||
        !Number.isFinite(Number(row.multiplier)))
    );
  });

export const changedPriceCount = (saved, rows, tierDrafts = {}) => {
  const drafts = tierDrafts || {};
  const rowChanges = Object.values(rows).filter(
    (r) =>
      r.proposed &&
      !Object.hasOwn(drafts, r.name) &&
      JSON.stringify(r.proposed) !== JSON.stringify(saved[r.name]),
  ).length;
  const tierChanges = Object.entries(drafts).filter(
    ([key, value]) => value !== saved[key]?.per_request_usd,
  ).length;
  return rowChanges + tierChanges;
};
export const serializeMultiplierRows = (saved, rows, tierDrafts = {}) => {
  const next = { ...saved };
  for (const row of Object.values(rows))
    if (row.proposed) next[row.name] = row.proposed;
  for (const [key, value] of Object.entries(tierDrafts || {})) {
    next[key] = {
      mode: 'per_request',
      pricing_mode: 'manual',
      per_request_usd: Number(value),
    };
  }
  return buildGlobalUSDPricebookValue(next);
};

// Refresh membership without replacing edits on models that remain available.
export const refreshMultiplierRows = (
  saved,
  inventory,
  references,
  version,
  previous,
) => {
  const next = prepareMultiplierRows(saved, inventory, references, version);
  return Object.fromEntries(
    Object.entries(next).map(([name, row]) => {
      const prior = previous[name];
      if (!prior) return [name, row];
      // A newer official reference invalidates multiplier previews computed from the old snapshot.
      if (
        prior.proposed?.pricing_mode === 'multiplier' &&
        prior.proposed.reference_version !== version
      )
        return [
          name,
          {
            ...prior,
            proposed: multiplierPrice(
              saved[name],
              references[prior.referenceKey],
              prior.multiplier,
              version,
              prior.referenceKey,
              prior.isRequest,
            ),
          },
        ];
      return [name, prior];
    }),
  );
};
