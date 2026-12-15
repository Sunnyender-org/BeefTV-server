import { describe, expect, test } from 'bun:test';
import {
  computeEnterpriseVideoPreview,
  enterpriseCategoryForEntry,
  enterprisePriceFields,
  enterpriseUnitLabel,
  formatEnterpriseOfficialDiscount,
  sortVideoResolutions,
  validateEnterprisePrices,
} from './enterprise-cny-pricebook-state';

describe('enterprise-cny-pricebook-state', () => {
  test('classifies wan3 fixed_cny entries as video with per-second unit and 480p base label', () => {
    const entry = { fixed_cny: 0.315, input_cny: 0, output_cny: 0 };
    const meta = {
      category: 'video',
      unit: 'second',
      field_label: '480p 基准秒价',
      resolution_multipliers: { '480p': 1, '720p': 2, '1080p': 4 },
      official_per_second: { '480p': 0.45, '720p': 0.9, '1080p': 1.8 },
    };

    expect(enterpriseCategoryForEntry('wan3.0-video-prime', entry, meta)).toBe(
      'video',
    );
    expect(enterpriseCategoryForEntry('wan3.0-video', entry, null)).toBe(
      'video',
    );
    expect(enterpriseUnitLabel(entry, meta, 'wan3.0-video-prime')).toBe(
      '元 / 秒',
    );
    expect(enterpriseUnitLabel(entry, null, 'wan3.0-video')).toBe('元 / 秒');
    expect(enterprisePriceFields(entry, meta, 'wan3.0-video-prime')).toEqual([
      { path: ['fixed_cny'], label: '480p 基准秒价' },
    ]);
    expect(enterprisePriceFields(entry, null, 'wan3.0-video')).toEqual([
      { path: ['fixed_cny'], label: '480p 基准秒价' },
    ]);

    const preview = computeEnterpriseVideoPreview(entry, meta);
    expect(preview).toEqual({
      kind: 'multiplier_seconds',
      tiers: [
        { resolution: '480p', price: 0.315, official: 0.45, ratio: 0.7 },
        { resolution: '720p', price: 0.63, official: 0.9, ratio: 0.7 },
        { resolution: '1080p', price: 1.26, official: 1.8, ratio: 0.7 },
      ],
      hasOfficial: true,
      discountLabel: '官方 7 折',
    });

    const happyEntry = { fixed_cny: 0.3, input_cny: 0, output_cny: 0 };
    expect(enterpriseCategoryForEntry('happywan', happyEntry, null)).toBe(
      'video',
    );
    expect(enterpriseCategoryForEntry('happywan-prime', happyEntry, null)).toBe(
      'video',
    );
    expect(enterpriseUnitLabel(happyEntry, null, 'happywan')).toBe('元 / 秒');
    expect(enterprisePriceFields(happyEntry, null, 'happywan-prime')).toEqual([
      { path: ['fixed_cny'], label: '480p 基准秒价' },
    ]);
  });

  test('sorts video resolutions canonically and omits unused zero fields', () => {
    expect(
      sortVideoResolutions(['4k', '1080p', '480p', '2k', '768p', '720p']),
    ).toEqual(['480p', '720p', '768p', '1080p', '2k', '4k']);

    const tokenEntry = {
      video_pricing: {
        mode: 'tokens',
        rates: {
          '1080p': { output: 51, reference_video: 31 },
          '480p': { output: 46, reference_video: 28 },
          '4k': { output: 26, reference_video: 16 },
          '720p': { output: 46, reference_video: 28 },
        },
        reference_image: 0,
        min_reference_seconds: 0,
      },
    };
    const tokenFields = enterprisePriceFields(tokenEntry, {
      category: 'video',
    });
    expect(tokenFields.map((f) => `${f.resolution}:${f.label}`)).toEqual([
      '480p:无参考视频',
      '480p:含参考视频',
      '720p:无参考视频',
      '720p:含参考视频',
      '1080p:无参考视频',
      '1080p:含参考视频',
      '4k:无参考视频',
      '4k:含参考视频',
    ]);

    const flashEntry = {
      video_pricing: {
        mode: 'seconds',
        rates: {
          '4k': { output: 0.15, reference_video: 0 },
          '1080p': { output: 0.05, reference_video: 0 },
          '2k': { output: 0.08, reference_video: 0 },
        },
        reference_image: 0,
        min_reference_seconds: 0,
      },
    };
    expect(
      enterprisePriceFields(flashEntry, {
        category: 'video',
        supports_reference_video: false,
        supports_reference_image: false,
      }).map((f) => `${f.resolution}:${f.label}`),
    ).toEqual(['1080p:输出', '2k:输出', '4k:输出']);

    const grokEntry = {
      video_pricing: {
        mode: 'seconds',
        rates: {
          '1080p': { output: 1.5, reference_video: 0.5 },
          '480p': { output: 0.48, reference_video: 0.5 },
        },
        reference_image: 0.06,
        min_reference_seconds: 0,
      },
    };
    expect(
      enterprisePriceFields(grokEntry, { category: 'video' }).map(
        (f) => `${f.resolution || ''}:${f.label}`,
      ),
    ).toEqual([
      '480p:输出',
      '480p:参考视频',
      '1080p:输出',
      '1080p:参考视频',
      ':参考图片',
    ]);
  });

  test('keeps optional video fields mounted when cleared or edited to 0 during draft editing', () => {
    const saved = {
      video_pricing: {
        mode: 'seconds',
        rates: {
          '480p': { output: 0.48, reference_video: 0.5 },
          '720p': { output: 0.84, reference_video: 0.5 },
        },
        reference_image: 0.06,
        min_reference_seconds: 0,
      },
    };
    const clearedDraft = {
      video_pricing: {
        mode: 'seconds',
        rates: {
          '480p': { output: 0.48, reference_video: '' },
          '720p': { output: 0.84, reference_video: 0 },
        },
        reference_image: '',
        min_reference_seconds: 0,
      },
    };
    expect(
      enterprisePriceFields(
        clearedDraft,
        { category: 'video', supports_reference_video: false },
        'grok-imagine-video-1.5',
        saved,
      ).map((f) => `${f.resolution || ''}:${f.label}`),
    ).toEqual([
      '480p:输出',
      '480p:参考视频',
      '720p:输出',
      '720p:参考视频',
      ':参考图片',
    ]);
  });

  test('does not divide token-mode video prices by per-second official references', () => {
    const tokenEntry = {
      video_pricing: {
        mode: 'tokens',
        rates: { '480p': { output: 46, reference_video: 28 } },
        reference_image: 0,
        min_reference_seconds: 0,
      },
    };
    expect(
      computeEnterpriseVideoPreview(tokenEntry, {
        category: 'video',
        official_per_second: { '480p': 0.46 },
      }),
    ).toBeNull();
  });

  test('formats admin official discount without customer-only 1x quirk', () => {
    expect(formatEnterpriseOfficialDiscount(0.6)).toBe('官方 6 折');
    expect(formatEnterpriseOfficialDiscount(0.7)).toBe('官方 7 折');
    expect(formatEnterpriseOfficialDiscount(1)).toBe('官方原价');
    expect(formatEnterpriseOfficialDiscount(1.004)).toBe('官方原价');
    expect(formatEnterpriseOfficialDiscount(1.25)).toBe('官方 1.25×');
  });

  test('renders unit labels from backend metadata for audio, music, and image fixed entries', () => {
    const fixed = { fixed_cny: 1, input_cny: 0, output_cny: 0 };
    expect(enterpriseUnitLabel(fixed, { unit: 'minute' })).toBe('元 / 分钟');
    expect(enterpriseUnitLabel(fixed, { unit: 'song' })).toBe('元 / 首');
    expect(enterpriseUnitLabel(fixed, { unit: 'image' })).toBe('元 / 张');
    expect(enterpriseUnitLabel(fixed, { unit: 'request' })).toBe('元 / 次');
  });

  test('supports kling_v4_seconds video pricing with optional HDR add-on', () => {
    const klingEntry = {
      video_pricing: {
        mode: 'kling_v4_seconds',
        rates: {
          '720p': { output: 1.0, reference_video: 0.6 },
          '1080p': { output: 1.5, reference_video: 0.9, hdr: 0.3 },
          '4k': { output: 3.5, reference_video: 2.1, hdr: 0.5 },
        },
        reference_image: 0,
        min_reference_seconds: 0,
      },
    };
    expect(
      enterprisePriceFields(klingEntry, { category: 'video' }, 'kling-4.0').map(
        (f) => `${f.resolution}:${f.label}`,
      ),
    ).toEqual([
      '720p:输出',
      '720p:含视频输入',
      '1080p:输出',
      '1080p:含视频输入',
      '1080p:HDR 附加费',
      '4k:输出',
      '4k:含视频输入',
      '4k:HDR 附加费',
    ]);
    expect(
      validateEnterprisePrices({ 'kling-4.0': klingEntry }),
    ).toBe(true);

    const kling45Entry = {
      video_pricing: {
        mode: 'kling_v4_seconds',
        rates: {
          '480p': { output: 0.27, reference_video: 0 },
          '1080p': { output: 1.08, reference_video: 0 },
        },
        reference_image: 0,
        min_reference_seconds: 0,
      },
    };
    expect(
      enterprisePriceFields(
        kling45Entry,
        { category: 'video', supports_reference_video: false },
        'kling-4.5-preview',
      ).map((f) => `${f.resolution}:${f.label}`),
    ).toEqual(['480p:输出', '1080p:输出']);
    expect(
      validateEnterprisePrices({ 'kling-4.5-preview': kling45Entry }),
    ).toBe(true);
  });
});
