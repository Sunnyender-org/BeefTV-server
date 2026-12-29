import { describe, expect, test } from 'bun:test';
import { buildGlobalUSDPricebookValue } from './global-usd-pricebook-state';

describe('buildGlobalUSDPricebookValue', () => {
  test('preserves mode:"video" entries verbatim when saving unrelated prices', () => {
    const draft = {
      'deepseek-v4-pro': {
        mode: 'token',
        input_usd: 0.86,
        output_usd: 2.57,
        cache_read_usd: 0.0286,
        cache_write_usd: 0,
      },
      'kling-4.5-preview': {
        mode: 'video',
        pricing_mode: 'manual',
        video_pricing: {
          mode: 'kling_v4_seconds',
          rates: {
            '480p': { output: 0.065, reference_video: 0 },
            '1080p': { output: 0.22, reference_video: 0 },
          },
          reference_image: 0,
          min_reference_seconds: 0,
        },
      },
      'nano-banana-3': {
        mode: 'per_request',
        per_request_usd: 0.1,
      },
    };

    const parsed = JSON.parse(buildGlobalUSDPricebookValue(draft));
    expect(parsed['deepseek-v4-pro'].input_usd).toBe(0.86);
    expect(parsed['nano-banana-3'].per_request_usd).toBe(0.1);
    expect(parsed['kling-4.5-preview']).toEqual(draft['kling-4.5-preview']);
  });
});
