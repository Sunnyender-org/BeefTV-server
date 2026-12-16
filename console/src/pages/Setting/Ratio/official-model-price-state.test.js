import { describe, expect, test } from 'bun:test';
import {
  buildOfficialModelPricesOptionValue,
  formatPerSecondSummary,
  parseOfficialModelPricesValue,
  perRequestOfficialUnitSuffix,
  resolveOfficialPriceEntry,
} from './official-model-price-state';

describe('official-model-price-state', () => {
  test('parses and serializes token, per_request, per_second, and video_token_rates with 6-decimal precision', () => {
    const draft = parseOfficialModelPricesValue({
      'MiniMax-H3-BeefTV': {
        per_second: { '480P': 0.33907, '768p': 0.406884, '1080p': 0 },
        source: 'https://fal.ai/models/fal-ai/minimax/hailuo-02/standard/image-to-video',
      },
      'hy-image-v3': {
        per_request: 0.2,
        source: 'https://cloud.tencent.com/document/product/1729/105969',
      },
      'seedance-2.0': {
        video_token_rates: [{ resolution: '720p', output: 46, input: 28 }],
      },
      'empty-row': {
        input: 0,
        per_request: null,
        per_second: {},
      },
    });

    expect(formatPerSecondSummary(draft['minimax-h3-beeftv'].per_second)).toBe(
      '480p: ¥0.33907 · 768p: ¥0.406884',
    );

    const saved = JSON.parse(buildOfficialModelPricesOptionValue(draft));
    expect(Object.keys(saved)).toEqual([
      'hy-image-v3',
      'minimax-h3-beeftv',
      'seedance-2.0',
    ]);
    expect(saved['minimax-h3-beeftv'].per_second).toEqual({
      '480p': 0.33907,
      '768p': 0.406884,
    });
    expect(saved['hy-image-v3'].per_request).toBe(0.2);
    expect(saved['seedance-2.0'].video_token_rates).toHaveLength(1);
  });

  test('resolves custom override ahead of built-in default and falls back cleanly', () => {
    const builtin = parseOfficialModelPricesValue({
      'minimax-h3-beeftv': { per_second: { '480p': 0.33907 } },
      'kling-video-v3': { per_second: { '720p': 0.9 } },
    });
    const draft = parseOfficialModelPricesValue({
      'minimax-h3-beeftv': { per_second: { '480p': 0.35 } },
    });

    const custom = resolveOfficialPriceEntry('minimax-h3-beeftv', draft, builtin);
    expect(custom.status).toBe('custom');
    expect(custom.effective.per_second['480p']).toBe(0.35);

    const fallback = resolveOfficialPriceEntry('kling-video-v3', draft, builtin);
    expect(fallback.status).toBe('builtin');
    expect(fallback.effective.per_second['720p']).toBe(0.9);

    const missing = resolveOfficialPriceEntry('gpt-image-2.5', draft, builtin);
    expect(missing.status).toBe('empty');

    // Clearing a single-field built-in row keeps draft active instead of snapping back to built-in.
    const clearedDraft = {
      'hy-image-v3': { per_request: null, source: 'https://example.com' },
    };
    const clearedBuiltin = parseOfficialModelPricesValue({
      'hy-image-v3': { per_request: 0.2, source: 'https://cloud.tencent.com' },
    });
    const clearing = resolveOfficialPriceEntry('hy-image-v3', clearedDraft, clearedBuiltin);
    expect(clearing.hasDraft).toBe(true);
    expect(clearing.status).toBe('empty');
    expect(clearing.effective.per_request).toBeNull();
    expect(clearing.effective.source).toBe('https://example.com');
  });

  test('computes per-request unit suffixes matching backend comparison labels', () => {
    expect(perRequestOfficialUnitSuffix({ model_name: 'midjourney-v8.2', display_kind: 'image', unit: '' })).toBe('¥/张');
    expect(perRequestOfficialUnitSuffix({ model_name: 'hy-image-v3', display_kind: 'image', unit: '' })).toBe('¥/张');
    expect(perRequestOfficialUnitSuffix({ model_name: 'seedvr2-beeftv', display_kind: 'upscale', unit: 'image' })).toBe('¥/张');
    expect(perRequestOfficialUnitSuffix({ model_name: 'minimax-music-v3.0', display_kind: 'audio', unit: '' })).toBe('¥/首');
    expect(perRequestOfficialUnitSuffix({ model_name: 'seed-audio-1.5', display_kind: 'audio', unit: 'minute' })).toBe('¥/分');
    expect(perRequestOfficialUnitSuffix({ model_name: 'beeftv-web-search', display_kind: 'web_tools', unit: 'request' })).toBe('¥/次');
    expect(perRequestOfficialUnitSuffix({ model_name: 'hy-3d-3.6', display_kind: '3d', unit: 'credit' })).toBe('¥/积分');
  });
});
