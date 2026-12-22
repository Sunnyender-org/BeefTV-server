import { describe, expect, test } from 'bun:test';
import {
  applyLayoutOverridesToRows,
  applyModelDisplayEdit,
  applyModelOfficialEdit,
  collectHiddenAdminModels,
  computeLiveOfficialPreview,
  createModelPriceDraft,
  extractAdminPricingOptions,
  groupEnterprisePricebookItems,
  hasLayoutDraftChanges,
  hasModelDisplayChanges,
  hasModelOfficialChanges,
  hasModelPriceDraftChanges,
  mergeModelPriceDraftIntoPricebook,
  moveModelGroupToSection,
  moveSectionByStep,
  officialEditorKind,
  officialPerSecondResolutionsForModel,
  reorderModelsInSection,
  reorderSectionList,
  resolveEditableModelPrice,
  validateModelPriceDraft,
} from './pricing-admin-state';

describe('pricing-admin-state', () => {
  test('extracts display overrides and official prices from option rows array', () => {
    const extracted = extractAdminPricingOptions([
      {
        key: 'EnterprisePricingDisplay',
        value: JSON.stringify({
          'Wan3.0-Video': { display_kind: 'video', sort_order: 10 },
        }),
      },
      {
        key: 'OfficialModelPrices',
        value: JSON.stringify({
          'wan3.0-video': { per_second: { '480p': 0.3, '720p': 0.6 } },
        }),
      },
      {
        key: 'OfficialModelPricesBuiltin',
        value: JSON.stringify({
          'wan3.0-video-prime': { per_second: { '480p': 0.45, '720p': 0.9 } },
        }),
      },
    ]);

    expect(extracted.displayOverrides['wan3.0-video']).toEqual({
      display_kind: 'video',
      sort_order: 10,
      display_name: '',
      feature_project: '',
    });
    expect(extracted.officialDraft['wan3.0-video'].per_second).toEqual({
      '480p': 0.3,
      '720p': 0.6,
    });
    expect(extracted.officialBuiltin['wan3.0-video-prime'].per_second).toEqual({
      '480p': 0.45,
      '720p': 0.9,
    });
  });

  test('resolves tiered image, midjourney, direct entry, self-hosted default, readonly, and unpriced models', () => {
    const prices = {
      'wan3.0-video': { fixed_cny: 0.18, input_cny: 0, output_cny: 0 },
      'gpt-image-2.5/low/1K': { fixed_cny: 0.4, input_cny: 0, output_cny: 0 },
      'gpt-image-2.5/high/2K': { fixed_cny: 1.0, input_cny: 0, output_cny: 0 },
      'gpt-image-2.5/reference': { fixed_cny: 0.15, input_cny: 0, output_cny: 0 },
      'midjourney-v8.2/standard/1K': { fixed_cny: 0.405, input_cny: 0, output_cny: 0 },
      'midjourney-v8.2/standard/2K': { fixed_cny: 0.81, input_cny: 0, output_cny: 0 },
    };
    const grouped = groupEnterprisePricebookItems(prices);
    const unpriced = [
      { model_name: 'new-llm', price_key: 'new-llm', billing: 'tokens' },
    ];

    expect(
      resolveEditableModelPrice({ modelName: 'wan3.0-video', prices, grouped }).kind,
    ).toBe('entry');

    const imgTarget = resolveEditableModelPrice({
      modelName: 'gpt-image-2.5',
      prices,
      grouped,
    });
    expect(imgTarget.kind).toBe('image-matrix');
    expect(imgTarget.keys).toEqual([
      'gpt-image-2.5/low/1K',
      'gpt-image-2.5/high/2K',
      'gpt-image-2.5/reference',
    ]);

    const mjTarget = resolveEditableModelPrice({
      modelName: 'midjourney-v8.2',
      prices,
      grouped,
    });
    expect(mjTarget.kind).toBe('midjourney');
    expect(mjTarget.keys).toEqual([
      'midjourney-v8.2/standard/1K',
      'midjourney-v8.2/standard/2K',
    ]);

    const flashvsr = resolveEditableModelPrice({
      modelName: 'flashvsr-plus-beeftv',
      prices,
      grouped,
      row: { per_second_cny: { '1080p': 0.05, '2k': 0.08, '4k': 0.14 } },
    });
    expect(flashvsr.kind).toBe('code-default');
    expect(flashvsr.defaultEntry.video_pricing.rates['4k'].output).toBe(0.14);
    expect(
      validateModelPriceDraft({ [flashvsr.key]: flashvsr.defaultEntry }),
    ).toBe(true);

    const flashvsrFallback = resolveEditableModelPrice({
      modelName: 'flashvsr-plus-beeftv',
      prices,
      grouped,
    });
    expect(
      flashvsrFallback.defaultEntry.video_pricing.rates['4k'].output,
    ).toBe(0.15);
    expect(
      validateModelPriceDraft({
        [flashvsrFallback.key]: flashvsrFallback.defaultEntry,
      }),
    ).toBe(true);

    const seedvr2Fallback = resolveEditableModelPrice({
      modelName: 'seedvr2-beeftv',
      prices,
      grouped,
    });
    expect(seedvr2Fallback.kind).toBe('code-default');
    expect(seedvr2Fallback.defaultEntry.fixed_cny).toBe(0.08);
    expect(
      validateModelPriceDraft({
        [seedvr2Fallback.key]: seedvr2Fallback.defaultEntry,
      }),
    ).toBe(true);

    const depth = resolveEditableModelPrice({
      modelName: 'video-depth-anything-small-beeftv',
      prices,
      grouped,
    });
    expect(depth.kind).toBe('readonly');

    const missing = resolveEditableModelPrice({
      modelName: 'new-llm',
      prices,
      grouped,
      unpriced,
    });
    expect(missing.kind).toBe('unpriced');
    expect(missing.defaultEntry).toEqual({
      input_cny: 1,
      output_cny: 1,
      cache_read_cny: 0,
      cache_write_cny: 0,
    });

    const missingVideo = resolveEditableModelPrice({
      modelName: 'new-kling-video',
      prices,
      grouped,
      unpriced: [
        { model_name: 'new-kling-video', price_key: 'new-kling-video', billing: 'video' },
      ],
    });
    expect(missingVideo.kind).toBe('readonly');
  });

  test('collects hidden priced models and unpriced models not shown in public rows', () => {
    const prices = {
      'wan3.0-video': { fixed_cny: 0.18, input_cny: 0, output_cny: 0 },
      'hidden-text-model': { input_cny: 1, output_cny: 2, cache_read_cny: 0, cache_write_cny: 0 },
      'gpt-image-2.5/low/1K': { fixed_cny: 0.4, input_cny: 0, output_cny: 0 },
    };
    const res = collectHiddenAdminModels({
      visibleRows: [{ model_name: 'wan3.0-video' }, { model_name: 'gpt-image-2.5' }],
      prices,
      unpriced: [{ model_name: 'brand-new', price_key: 'brand-new', billing: 'fixed' }],
    });
    expect(res.hiddenPriced).toEqual([
      { model_name: 'hidden-text-model', kind: 'single', keyCount: 1 },
    ]);
    expect(res.unpricedItems).toHaveLength(1);
    expect(res.total).toBe(2);
  });

  test('patches only edited model keys into saved pricebook and tracks changes', () => {
    const saved = {
      'wan3.0-video': { fixed_cny: 0.18, input_cny: 0, output_cny: 0 },
      'wan3.0-video-prime': { fixed_cny: 0.36, input_cny: 0, output_cny: 0 },
    };
    const target = resolveEditableModelPrice({
      modelName: 'wan3.0-video-prime',
      prices: saved,
    });
    const draft = createModelPriceDraft(target, saved);
    expect(hasModelPriceDraftChanges(saved, draft, target.keys)).toBe(false);

    draft['wan3.0-video-prime'].fixed_cny = 0.315;
    expect(hasModelPriceDraftChanges(saved, draft, target.keys)).toBe(true);
    expect(validateModelPriceDraft(draft)).toBe(true);

    const merged = mergeModelPriceDraftIntoPricebook(saved, draft, target.keys);
    expect(merged['wan3.0-video'].fixed_cny).toBe(0.18);
    expect(merged['wan3.0-video-prime'].fixed_cny).toBe(0.315);
  });

  test('computes live official discount preview when either enterprise or official price changes', () => {
    const wanPreview = computeLiveOfficialPreview({
      modelName: 'wan3.0-video-prime',
      targetKind: 'entry',
      entry: { fixed_cny: 0.315, input_cny: 0, output_cny: 0 },
      meta: {
        resolution_multipliers: { '480p': 1, '720p': 2, '1080p': 4 },
        official_per_second: { '480p': 0.45, '720p': 0.9, '1080p': 1.8 },
      },
      officialEntry: {
        per_second: { '480p': 0.45, '720p': 0.9, '1080p': 1.8 },
      },
    });
    expect(wanPreview.discountLabel).toBe('官方 7 折');
    expect(wanPreview.tiers.map((t) => `${t.resolution}:${t.price}`)).toEqual([
      '480p:0.315',
      '720p:0.63',
      '1080p:1.26',
    ]);

    // Updating official reference price live updates discount immediately
    const updatedOfficialPreview = computeLiveOfficialPreview({
      modelName: 'wan3.0-video-prime',
      targetKind: 'entry',
      entry: { fixed_cny: 0.315, input_cny: 0, output_cny: 0 },
      meta: {
        resolution_multipliers: { '480p': 1, '720p': 2, '1080p': 4 },
        official_per_second: { '480p': 0.45, '720p': 0.9, '1080p': 1.8 },
      },
      officialEntry: {
        per_second: { '480p': 0.63, '720p': 1.26, '1080p': 2.52 },
      },
    });
    expect(updatedOfficialPreview.discountLabel).toBe('官方 5 折');

    const mjPreview = computeLiveOfficialPreview({
      modelName: 'midjourney-v8.2',
      targetKind: 'midjourney',
      modelDraft: {
        'midjourney-v8.2/standard/1K': { fixed_cny: 0.405 },
        'midjourney-v8.2/standard/2K': { fixed_cny: 0.81 },
      },
    });
    expect(mjPreview.call1k).toBe(1.62);
    expect(mjPreview.call2k).toBe(3.24);

    // MPS placeholder should not compute a bogus official discount from fixed_cny
    const mpsPreview = computeLiveOfficialPreview({
      modelName: 'video-subtitle-erase',
      targetKind: 'entry',
      entry: { fixed_cny: 0.01 },
      meta: { field_label: '启用占位值' },
      officialEntry: { per_request: 1.0 },
    });
    expect(mpsPreview).toBeNull();
  });

  test('detects official and display changes accurately and supports reset to default', () => {
    const builtin = {
      'wan3.0-video': { per_second: { '480p': 0.3, '720p': 0.6 } },
    };
    expect(
      hasModelOfficialChanges({
        modelName: 'wan3.0-video',
        savedOfficialDraftMap: {},
        officialBuiltinMap: builtin,
        localEntry: { per_second: { '480p': 0.3, '720p': 0.6 } },
      }),
    ).toBe(false);
    expect(
      hasModelOfficialChanges({
        modelName: 'wan3.0-video',
        savedOfficialDraftMap: {},
        officialBuiltinMap: builtin,
        localEntry: { per_second: { '480p': '', '720p': '' } },
      }),
    ).toBe(false);
    expect(
      hasModelOfficialChanges({
        modelName: 'wan3.0-video',
        savedOfficialDraftMap: {},
        officialBuiltinMap: builtin,
        localEntry: { per_second: { '480p': 0.35, '720p': 0.7 } },
      }),
    ).toBe(true);

    const savedCustom = {
      'wan3.0-video': { per_second: { '480p': 0.35 } },
      'other-model': { per_request: 0.5 },
    };
    const afterReset = applyModelOfficialEdit({
      modelName: 'wan3.0-video',
      savedOfficialDraftMap: savedCustom,
      resetToDefault: true,
    });
    expect(afterReset).toEqual({ 'other-model': { per_request: 0.5 } });

    const savedDisplay = {};
    expect(
      hasModelDisplayChanges('wan3.0-video', savedDisplay, {
        display_kind: '',
        sort_order: '',
        display_name: '',
        feature_project: '',
      }),
    ).toBe(false);
    expect(
      hasModelDisplayChanges('wan3.0-video', savedDisplay, {
        display_kind: 'video',
        sort_order: 1,
        display_name: '',
        feature_project: '',
      }),
    ).toBe(true);
    const nextDisplay = applyModelDisplayEdit('wan3.0-video', savedDisplay, {
      display_kind: 'video',
      sort_order: 1,
      display_name: 'Wan 3.0',
      feature_project: '',
    });
    expect(nextDisplay['wan3.0-video'].display_name).toBe('Wan 3.0');
  });

  test('picks correct official editor kind and sorted resolutions', () => {
    expect(
      officialEditorKind({
        modelName: 'wan3.0-video',
        priceTargetKind: 'entry',
        entry: { fixed_cny: 0.18 },
        meta: { resolution_multipliers: { '480p': 1, '1080p': 4, '720p': 2 } },
      }),
    ).toBe('video');
    expect(
      officialPerSecondResolutionsForModel({
        meta: { resolution_multipliers: { '1080p': 4, '480p': 1, '720p': 2 } },
      }),
    ).toEqual(['480p', '720p', '1080p']);
    expect(
      officialEditorKind({
        modelName: 'tencent-video-enhance-real',
        priceTargetKind: 'entry',
        entry: { fixed_cny: 1.399 },
        officialEntry: { per_second: { '720p': 0.02 } },
      }),
    ).toBe('video');

    const mixedTokenPreview = computeLiveOfficialPreview({
      modelName: 'seedance-2.0',
      targetKind: 'entry',
      entry: {
        video_pricing: {
          mode: 'tokens',
          rates: {
            '480p': { output: 46, reference_video: 28 },
            '720p': { output: 23, reference_video: 14 },
          },
          reference_image: 0,
          min_reference_seconds: 0,
        },
      },
      meta: {
        official_video_tokens: {
          '480p': { output: 46, input: 28 },
          '720p': { output: 46, input: 28 },
        },
      },
      officialEntry: {
        per_second: { '480p': 0.5 },
      },
    });
    expect(mixedTokenPreview.discountLabel).toBe('官方 5 折');
    expect(mixedTokenPreview.tiers).toHaveLength(2);
  });

  test('extracts section order and supports inline layout reordering and category switching', () => {
    const extracted = extractAdminPricingOptions([
      {
        key: 'EnterprisePricingSectionOrder',
        value: JSON.stringify(['3d', 'video', 'image']),
      },
    ]);
    expect(extracted.sectionOrder).toEqual(['3d', 'video', 'image']);

    expect(reorderSectionList(['video', 'image', '3d'], '3d', 'video')).toEqual([
      '3d',
      'video',
      'image',
    ]);
    expect(reorderSectionList(['video', 'image', '3d'], 'video', 'image', 'before')).toEqual([
      'video',
      'image',
      '3d',
    ]);
    expect(reorderSectionList(['video', 'image', '3d'], 'video', 'image', 'after')).toEqual([
      'image',
      'video',
      '3d',
    ]);
    expect(reorderSectionList(['video', 'image', '3d'], '3d', 'image', 'before')).toEqual([
      'video',
      '3d',
      'image',
    ]);
    expect(reorderSectionList(['video', 'image', '3d'], '3d', 'image', 'after')).toEqual([
      'video',
      'image',
      '3d',
    ]);
    expect(moveSectionByStep(['video', 'image', '3d'], 'image', -1)).toEqual([
      'image',
      'video',
      '3d',
    ]);
    expect(moveSectionByStep(['video', 'image', '3d'], 'video', -1)).toEqual([
      'video',
      'image',
      '3d',
    ]);

    const initialOverrides = {
      'model-a': { display_kind: '', sort_order: '', display_name: 'Model A', feature_project: '' },
    };
    const reordered = reorderModelsInSection(
      initialOverrides,
      [['model-a'], ['model-b', 'model-b2'], ['model-c']],
      2,
      0,
      'media_processing',
    );
    expect(reordered['model-c'].sort_order).toBe(10);
    expect(reordered['model-a'].sort_order).toBe(20);
    expect(reordered['model-a'].display_name).toBe('Model A');
    expect(reordered['model-b'].sort_order).toBe(30);
    expect(reordered['model-b2'].sort_order).toBe(30);

    const moved = moveModelGroupToSection(
      reordered,
      ['model-c'],
      '3d',
      [['hy-3d-3.6']],
      0,
    );
    expect(moved['model-c'].display_kind).toBe('3d');
    expect(moved['model-c'].sort_order).toBe(10);
    expect(moved['hy-3d-3.6'].sort_order).toBe(20);

    const previewed = applyLayoutOverridesToRows(
      [{ model_name: 'model-c', display_kind: 'video' }],
      moved,
    );
    expect(previewed[0].display_kind).toBe('3d');
    expect(previewed[0].display_kind_override).toBe(true);
    expect(previewed[0].sort_order).toBe(10);

    expect(hasLayoutDraftChanges(initialOverrides, moved, [], [])).toBe(true);
    expect(hasLayoutDraftChanges(initialOverrides, initialOverrides, [], ['video', 'image', '3d'])).toBe(false);
    expect(hasLayoutDraftChanges(initialOverrides, initialOverrides, [], ['3d', 'video', 'image'])).toBe(true);
  });
});
