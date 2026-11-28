import { describe, expect, test } from 'vitest';
import {
  recommendedMultiplier,
  discountLabel,
  multiplierPrice,
  prepareMultiplierRows,
  serializeMultiplierRows,
  changedPriceCount,
  refreshMultiplierRows,
  unitForModel,
  videoPricePreview,
  hasInvalidRows,
  extractGlobalImageTierGroups,
  updateGlobalTierDraft,
} from './global-multiplier-state';
const ref = {
  input_usd: 2.5,
  output_usd: 15,
  cache_read_usd: 0.25,
  cache_write_usd: 0,
};
describe('official multiplier editor', () => {
  test('presets match Lucas and avoid guessing unknown models', () => {
    expect(
      [
        'gpt-5.4',
        'claude-opus-5',
        'grok-4.6',
        'deepseek-v4-pro',
        'glm-5.2',
        'kimi-k3',
        'auto',
        'gpt-image-2',
      ].map(recommendedMultiplier),
    ).toEqual([0.3, 0.4, 0.3, 0.65, 0.65, 0.65, undefined, undefined]);
    expect(discountLabel(0.651)).toBe('6.6 折');
    expect(discountLabel(0.65)).toBe('6.5 折');
  });
  test('multiplies full USD reference, preserves free cache writes and price precision', () => {
    const p = multiplierPrice({}, ref, 0.3, 'v1', 'gpt-5.4');
    expect(p).toMatchObject({
      input_usd: 0.75,
      output_usd: 4.5,
      cache_read_usd: 0.075,
      cache_write_usd: 0,
      pricing_multiplier: 0.3,
      reference_version: 'v1',
    });
    expect(
      multiplierPrice({}, { ...ref, cache_read_usd: undefined }, 0.3, 'v1'),
    ).toBeNull();
    expect(multiplierPrice({}, ref, '', 'v1')).toBeNull();
    expect(multiplierPrice({ mode: 'per_request' }, ref, 0.3, 'v1')).toBeNull();
  });
  test('fixed-price models multiply the official per-unit reference', () => {
    const imageRef = { per_request_usd: 0.211, unit: 'image' };
    expect(
      multiplierPrice(undefined, imageRef, 0.7, 'v1', 'gpt-image-2', true),
    ).toEqual({
      mode: 'per_request',
      per_request_usd: 0.1477,
      pricing_mode: 'multiplier',
      pricing_multiplier: 0.7,
      reference_version: 'v1',
      reference_key: 'gpt-image-2',
    });
    expect(
      multiplierPrice({ mode: 'per_request' }, imageRef, 1, 'v1', 'x'),
    ).toMatchObject({ per_request_usd: 0.211 });
    expect(unitForModel('gpt-image-2', imageRef)).toBe('image');
    expect(unitForModel('grok-imagine-video-1.5', undefined)).toBe('second');
    expect(unitForModel('nano-banana-2', undefined)).toBe('image');
    const videoRef = {
      per_request_usd: 0.08,
      unit: 'second',
      video_shape: {
        resolution_multipliers: { '480p': 1, '720p': 1.75, '1080p': 3.125 },
        input_image_ratio: 0.125,
      },
    };
    expect(videoPricePreview(videoRef, 0.08)).toEqual({
      perSecond: { '480p': 0.08, '720p': 0.14, '1080p': 0.25 },
      inputImage: 0.01,
    });
    expect(videoPricePreview(imageRef, 0.2)).toBeNull();
  });
  test('a saved fixed price with no multiplier never blocks saving other rows', () => {
    const references = {
      'gpt-image-2': { per_request_usd: 0.211, unit: 'image' },
      'grok-imagine-video-1.5': { per_request_usd: 0.08, unit: 'second' },
      'gpt-5.4': ref,
    };
    const rows = prepareMultiplierRows(
      {
        'gpt-image-2': { mode: 'per_request', per_request_usd: 0.15 },
        'grok-imagine-video-1.5': {
          mode: 'per_request',
          per_request_usd: 0.08,
        },
        'gpt-5.4': { mode: 'token', input_usd: 1, output_usd: 2 },
      },
      ['gpt-image-2', 'grok-imagine-video-1.5', 'gpt-5.4'].map(
        (model_name) => ({
          model_name,
          quota_type: model_name === 'gpt-5.4' ? 0 : 1,
        }),
      ),
      references,
      'v1',
    );
    expect(rows['gpt-image-2'].multiplier).toBe('');
    expect(hasInvalidRows(rows, references)).toBe(false);

    // Hand-editing the video price to a positive number is a valid change.
    rows['grok-imagine-video-1.5'].manual = true;
    rows['grok-imagine-video-1.5'].proposed = {
      mode: 'per_request',
      pricing_mode: 'manual',
      per_request_usd: 0.04,
    };
    expect(hasInvalidRows(rows, references)).toBe(false);
    rows['grok-imagine-video-1.5'].proposed.per_request_usd = 0;
    expect(hasInvalidRows(rows, references)).toBe(true);

    // A token row that has a reference but lost its multiplier still blocks.
    rows['grok-imagine-video-1.5'].proposed = null;
    rows['gpt-5.4'].multiplier = '';
    rows['gpt-5.4'].proposed = null;
    expect(hasInvalidRows(rows, references)).toBe(true);
  });
  test('unpriced fixed-price models default to the official price, saved ones stay frozen', () => {
    const imageRef = { per_request_usd: 0.067, unit: 'image' };
    const rows = prepareMultiplierRows(
      { 'gpt-image-2': { mode: 'per_request', per_request_usd: 0.15 } },
      [
        { model_name: 'gpt-image-2', quota_type: 1 },
        { model_name: 'nano-banana-2', quota_type: 1 },
        { model_name: 'mystery-task', quota_type: 1 },
      ],
      { 'nano-banana-2': imageRef },
      'v1',
    );
    expect(rows['nano-banana-2']).toMatchObject({
      isRequest: true,
      unit: 'image',
      unpriced: true,
      multiplier: 1,
      proposed: { mode: 'per_request', per_request_usd: 0.067 },
    });
    expect(rows['gpt-image-2']).toMatchObject({
      unpriced: false,
      multiplier: '',
      proposed: null,
    });
    expect(rows['mystery-task']).toMatchObject({
      unpriced: true,
      multiplier: '',
      proposed: null,
    });
  });
  test('prefills unsaved previews, preserves unknown and fixed prices, freezes saved values on reload', () => {
    const saved = {
      'gpt-5.4': { mode: 'token', input_usd: 1, output_usd: 1 },
      auto: { mode: 'token', input_usd: 1, output_usd: 1 },
      'gpt-image-2': { mode: 'per_request', per_request_usd: 1 },
    };
    const rows = prepareMultiplierRows(
      saved,
      Object.keys(saved).map((model_name) => ({ model_name })),
      { 'gpt-5.4': ref },
      'v1',
    );
    expect(changedPriceCount(saved, rows)).toBe(1);
    const value = JSON.parse(serializeMultiplierRows(saved, rows));
    expect(value.auto).toEqual(saved.auto);
    expect(value['gpt-image-2']).toEqual(saved['gpt-image-2']);
    expect(value['gpt-5.4'].cache_read_usd).toBe(0.075);
    const reload = prepareMultiplierRows(
      value,
      Object.keys(value).map((model_name) => ({ model_name })),
      { 'gpt-5.4': { ...ref, input_usd: 99 } },
      'v2',
    );
    expect(changedPriceCount(value, reload)).toBe(0);
    expect(JSON.parse(serializeMultiplierRows(value, reload))).toEqual(value);
  });
});

test('manual prices remain manual on reload', () => {
  const saved = {
    'gpt-5.4': {
      mode: 'token',
      pricing_mode: 'manual',
      input_usd: 1,
      output_usd: 2,
    },
  };
  const rows = prepareMultiplierRows(
    saved,
    Object.keys(saved).map((model_name) => ({ model_name })),
    { 'gpt-5.4': ref },
    'v1',
  );
  expect(rows['gpt-5.4'].proposed).toBeNull();
  expect(rows['gpt-5.4'].manual).toBe(true);
  expect(JSON.parse(serializeMultiplierRows(saved, rows))).toEqual(saved);
});

test('uses only live global membership, includes unpriced additions, preserves edits and historical prices', () => {
  const saved = {
    retired: { mode: 'token', input_usd: 7, output_usd: 8 },
    'gpt-5.4': { mode: 'token', input_usd: 1, output_usd: 2 },
  };
  const inventory = [{ model_name: 'gpt-5.4' }, { model_name: 'gpt-5.4-mini' }];
  const references = { 'gpt-5.4': ref, 'gpt-5.4-mini': ref };
  const rows = prepareMultiplierRows(saved, inventory, references, 'v1');
  expect(Object.keys(rows)).toEqual(['gpt-5.4', 'gpt-5.4-mini']);
  rows['gpt-5.4'].multiplier = 0.7;
  rows['gpt-5.4'].proposed = multiplierPrice(
    saved['gpt-5.4'],
    ref,
    0.7,
    'v1',
    'gpt-5.4',
  );
  const refreshed = refreshMultiplierRows(
    saved,
    [{ model_name: 'gpt-5.4' }],
    references,
    'v1',
    rows,
  );
  expect(refreshed['gpt-5.4'].multiplier).toBe(0.7);
  expect(refreshed).not.toHaveProperty('gpt-5.4-mini');
  expect(JSON.parse(serializeMultiplierRows(saved, refreshed)).retired).toEqual(
    saved.retired,
  );
  expect(prepareMultiplierRows(saved, [], references, 'v1')).toEqual({});
});

test('recomputes multiplier previews from the new official reference, keeps manual edits', () => {
  const saved = { 'gpt-5.4': { mode: 'token', input_usd: 1, output_usd: 2 } };
  const inventory = [{ model_name: 'gpt-5.4' }, { model_name: 'gpt-5.4-mini' }];
  const rows = prepareMultiplierRows(
    saved,
    inventory,
    { 'gpt-5.4': ref, 'gpt-5.4-mini': ref },
    'v1',
  );
  rows['gpt-5.4'].multiplier = 0.5;
  rows['gpt-5.4'].proposed = multiplierPrice(
    saved['gpt-5.4'],
    ref,
    0.5,
    'v1',
    'gpt-5.4',
  );
  rows['gpt-5.4-mini'].manual = true;
  rows['gpt-5.4-mini'].proposed = {
    mode: 'token',
    pricing_mode: 'manual',
    input_usd: 9,
    output_usd: 9,
  };
  const newRef = { ...ref, input_usd: 5, output_usd: 30 };
  const refreshed = refreshMultiplierRows(
    saved,
    inventory,
    { 'gpt-5.4': newRef, 'gpt-5.4-mini': newRef },
    'v2',
    rows,
  );
  expect(refreshed['gpt-5.4'].multiplier).toBe(0.5);
  expect(refreshed['gpt-5.4'].proposed).toMatchObject({
    input_usd: 2.5,
    output_usd: 15,
    reference_version: 'v2',
  });
  expect(refreshed['gpt-5.4-mini'].proposed).toEqual(
    rows['gpt-5.4-mini'].proposed,
  );
});

describe('global USD tiered image price editing', () => {
  const tieredSaved = {
    'gpt-image-2': { mode: 'per_request', per_request_usd: 0.15 },
    'gpt-image-2/low/1K': {
      mode: 'per_request',
      pricing_mode: 'manual',
      per_request_usd: 0.15,
    },
    'gpt-image-2/low/2K': {
      mode: 'per_request',
      pricing_mode: 'manual',
      per_request_usd: 0.2,
    },
    'gpt-image-2/reference': {
      mode: 'per_request',
      pricing_mode: 'manual',
      per_request_usd: 0.02,
    },
    'dola-seedream-5-5-261028/standard/2K': {
      mode: 'per_request',
      pricing_mode: 'manual',
      per_request_usd: 0.05,
    },
  };

  test('extracts tier groups, marks tiered-only models priced, and serializes tier edits without dropping siblings', () => {
    const groups = extractGlobalImageTierGroups(tieredSaved);
    expect(groups.has('gpt-image-2')).toBe(true);
    expect(groups.get('gpt-image-2').baseKey).toBe('gpt-image-2');
    expect(groups.get('gpt-image-2').referenceKey).toBe(
      'gpt-image-2/reference',
    );
    expect(groups.has('dola-seedream-5-5-261028')).toBe(true);
    expect(groups.get('dola-seedream-5-5-261028').baseKey).toBeNull();

    const rows = prepareMultiplierRows(
      tieredSaved,
      [
        { model_name: 'gpt-image-2', quota_type: 1 },
        { model_name: 'dola-seedream-5-5-261028', quota_type: 1 },
      ],
      {},
      'v1',
    );
    expect(rows['gpt-image-2'].unpriced).toBe(false);
    expect(rows['gpt-image-2'].hasTierGroup).toBe(true);
    expect(rows['dola-seedream-5-5-261028'].unpriced).toBe(false);
    expect(rows['dola-seedream-5-5-261028'].hasTierGroup).toBe(true);
    expect(changedPriceCount(tieredSaved, rows, {})).toBe(0);

    const tierDrafts = {
      'gpt-image-2/low/2K': 0.25,
      'gpt-image-2/reference': 0.03,
    };
    expect(changedPriceCount(tieredSaved, rows, tierDrafts)).toBe(2);
    expect(hasInvalidRows(rows, {}, tierDrafts)).toBe(false);
    expect(hasInvalidRows(rows, {}, { 'gpt-image-2/low/2K': 0 })).toBe(true);
    expect(hasInvalidRows(rows, {}, { 'gpt-image-2/low/2K': '' })).toBe(true);

    const serialized = JSON.parse(
      serializeMultiplierRows(tieredSaved, rows, tierDrafts),
    );
    expect(serialized['gpt-image-2/low/2K']).toEqual({
      mode: 'per_request',
      pricing_mode: 'manual',
      per_request_usd: 0.25,
    });
    expect(serialized['gpt-image-2/reference'].per_request_usd).toBe(0.03);
    expect(serialized['gpt-image-2/low/1K']).toEqual(
      tieredSaved['gpt-image-2/low/1K'],
    );
    expect(serialized['gpt-image-2']).toEqual(tieredSaved['gpt-image-2']);
  });

  test('manages create-on-input, cancel-on-clear, revert-to-saved, and invalid-on-clear via updateGlobalTierDraft', () => {
    // Creating a previously absent tier key adds it to drafts and makes extractGlobalImageTierGroups include it.
    let drafts = updateGlobalTierDraft(
      tieredSaved,
      {},
      'gpt-image-2/medium/1K',
      0.22,
    );
    expect(drafts).toEqual({ 'gpt-image-2/medium/1K': 0.22 });
    const groupsWithDraft = extractGlobalImageTierGroups(tieredSaved, drafts);
    expect(groupsWithDraft.get('gpt-image-2').tierKeys.medium?.['1K']).toBe(
      'gpt-image-2/medium/1K',
    );

    // Clearing an unsaved newly-created tier key removes it cleanly from drafts (not invalid).
    drafts = updateGlobalTierDraft(
      tieredSaved,
      drafts,
      'gpt-image-2/medium/1K',
      '',
    );
    expect(drafts).toEqual({});
    expect(hasInvalidRows({}, {}, drafts)).toBe(false);

    // Editing a saved key to its saved value drops the draft entry.
    drafts = updateGlobalTierDraft(tieredSaved, {}, 'gpt-image-2/low/2K', 0.3);
    expect(drafts).toEqual({ 'gpt-image-2/low/2K': 0.3 });
    drafts = updateGlobalTierDraft(
      tieredSaved,
      drafts,
      'gpt-image-2/low/2K',
      0.2,
    );
    expect(drafts).toEqual({});

    // Clearing a saved key keeps it in drafts so validation blocks saving an empty saved price.
    drafts = updateGlobalTierDraft(tieredSaved, {}, 'gpt-image-2/low/2K', '');
    expect(drafts).toEqual({ 'gpt-image-2/low/2K': '' });
    expect(hasInvalidRows({}, {}, drafts)).toBe(true);
  });

  test('bootstraps an empty tier group for a base-only known image model so operators can create the first tier', () => {
    const baseOnly = {
      'gpt-image-2.5': {
        mode: 'per_request',
        pricing_mode: 'manual',
        per_request_usd: 0.15,
      },
    };
    const groups = extractGlobalImageTierGroups(baseOnly);
    expect(groups.has('gpt-image-2.5')).toBe(true);
    expect(groups.get('gpt-image-2.5').baseKey).toBe('gpt-image-2.5');
    expect(groups.get('gpt-image-2.5').tierKeyList).toEqual([]);
  });

  test('preserves explicit token-mode base entries alongside tiered sub-keys without coercing to per_request', () => {
    const hybridSaved = {
      'gpt-image-2.5': {
        mode: 'token',
        pricing_mode: 'manual',
        input_usd: 2,
        output_usd: 8,
        cache_read_usd: 0.2,
        cache_write_usd: 0,
      },
      'gpt-image-2.5/low/1K': {
        mode: 'per_request',
        pricing_mode: 'manual',
        per_request_usd: 0.15,
      },
    };
    const groups = extractGlobalImageTierGroups(hybridSaved);
    expect(groups.get('gpt-image-2.5').baseKey).toBeNull();
    const rows = prepareMultiplierRows(
      hybridSaved,
      [{ model_name: 'gpt-image-2.5', quota_type: 0 }],
      { 'gpt-image-2.5': ref },
      'v1',
    );
    expect(rows['gpt-image-2.5'].hasTierGroup).toBe(true);
    expect(rows['gpt-image-2.5'].isRequest).toBe(false);
    expect(rows['gpt-image-2.5'].manual).toBe(true);

    // Editing a tier sub-key preserves the token-mode base entry verbatim.
    const serialized = JSON.parse(
      serializeMultiplierRows(hybridSaved, rows, {
        'gpt-image-2.5/low/1K': 0.18,
      }),
    );
    expect(serialized['gpt-image-2.5']).toEqual(hybridSaved['gpt-image-2.5']);
    expect(serialized['gpt-image-2.5/low/1K'].per_request_usd).toBe(0.18);
  });
});
