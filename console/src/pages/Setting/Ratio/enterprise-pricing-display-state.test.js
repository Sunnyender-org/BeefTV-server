import { describe, expect, test } from 'bun:test';
import {
  buildEnterprisePricingDisplayValue,
  hasCustomDisplayOverride,
  parseEnterprisePricingDisplayValue,
  validateEnterprisePricingDisplayDraft,
} from './enterprise-pricing-display-state';

describe('enterprise-pricing-display-state', () => {
  test('parses, normalizes, validates, and serializes display overrides including sort_order 0', () => {
    const parsed = parseEnterprisePricingDisplayValue(
      JSON.stringify({
        ' MiniMax-H3-BeefTV ': {
          display_kind: 'video',
          sort_order: 0,
          display_name: 'MiniMax H3 自部署',
          feature_project: '视频生成',
        },
        'empty-model': {},
      }),
    );

    expect(parsed['minimax-h3-beeftv']).toEqual({
      display_kind: 'video',
      sort_order: 0,
      display_name: 'MiniMax H3 自部署',
      feature_project: '视频生成',
    });
    expect(hasCustomDisplayOverride(parsed['minimax-h3-beeftv'])).toBe(true);
    expect(hasCustomDisplayOverride(parsed['empty-model'])).toBe(false);
    expect(validateEnterprisePricingDisplayDraft(parsed)).toBe('');

    const serialized = JSON.parse(buildEnterprisePricingDisplayValue(parsed));
    expect(serialized).toEqual({
      'minimax-h3-beeftv': {
        display_kind: 'video',
        sort_order: 0,
        display_name: 'MiniMax H3 自部署',
        feature_project: '视频生成',
      },
    });
  });

  test('rejects invalid display_kind, non-integer sort_order, and control characters', () => {
    expect(
      validateEnterprisePricingDisplayDraft({
        'flashvsr-plus-beeftv': { display_kind: 'unknown' },
      }),
    ).toContain('展示分类无效');

    expect(
      validateEnterprisePricingDisplayDraft({
        'flashvsr-plus-beeftv': { sort_order: 1.5 },
      }),
    ).toContain('整数');

    expect(
      validateEnterprisePricingDisplayDraft({
        'flashvsr-plus-beeftv': { display_name: 'bad\nname' },
      }),
    ).toContain('控制字符');

    expect(
      validateEnterprisePricingDisplayDraft({
        'flashvsr-plus-beeftv': { sort_order: 10001 },
      }),
    ).toContain('超出范围');
  });
});
