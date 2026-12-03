import { describe, expect, test } from 'bun:test';
import {
  buildUpstreamMonthOptions,
  defaultContractProviderForUpstream,
  defaultUpstreamReviewMonth,
  deriveContractProviders,
  filterUpstreamContracts,
  filterUpstreamModels,
  formatCNY,
  formatDiscountFactor,
  formatMarginRate,
  formatUSD,
  isUpstreamAnomalyRow,
  providerDisplayLabel,
  shiftYearMonth,
  upstreamStatusMeta,
} from './business-upstream-margin';

describe('business-upstream-margin view model', () => {
  test('defaultUpstreamReviewMonth picks previous month on days 1-5 and current month afterwards', () => {
    // 2026-12-03 00:30 +08:00 -> day 3 -> 2026-11
    expect(defaultUpstreamReviewMonth(new Date('2026-12-02T16:30:00Z'))).toBe(
      '2026-11',
    );
    // 2026-01-02 09:00 +08:00 -> year rollover -> 2025-12
    expect(defaultUpstreamReviewMonth(new Date('2026-01-02T01:00:00Z'))).toBe(
      '2025-12',
    );
    // 2026-11-18 12:00 +08:00 -> day 18 -> 2026-11
    expect(defaultUpstreamReviewMonth(new Date('2026-11-18T04:00:00Z'))).toBe(
      '2026-11',
    );
  });

  test('shiftYearMonth and buildUpstreamMonthOptions cross year boundaries cleanly', () => {
    expect(shiftYearMonth('2026-01', -1)).toBe('2025-12');
    expect(shiftYearMonth('2026-12', 1)).toBe('2027-01');
    const opts = buildUpstreamMonthOptions(new Date('2026-02-10T04:00:00Z'), 3);
    expect(opts.map((o) => o.value)).toEqual(['2026-02', '2026-01', '2025-12']);
  });

  test('format helpers handle signs, nulls, and discount factors', () => {
    expect(formatCNY(1234.5)).toBe('¥1,234.50');
    expect(formatCNY(1234.5, { signed: true })).toBe('+¥1,234.50');
    expect(formatCNY(-42.1, { signed: true })).toBe('-¥42.10');
    expect(formatUSD(4880.34)).toBe('$4,880.34');
    expect(formatUSD(-12.5)).toBe('-$12.50');
    expect(formatUSD(12.5, { signed: true })).toBe('+$12.50');
    expect(formatUSD(-12.5, { signed: true })).toBe('-$12.50');
    expect(providerDisplayLabel('all')).toBe('全部两云');
    expect(providerDisplayLabel('tencent')).toBe('腾讯云');
    expect(providerDisplayLabel('byteplus')).toBe('BytePlus');
    expect(defaultContractProviderForUpstream('all')).toBe('all');
    expect(defaultContractProviderForUpstream('tencent')).toBe('腾讯云');
    expect(defaultContractProviderForUpstream('byteplus')).toBe('BytePlus');
    expect(
      defaultContractProviderForUpstream('byteplus', ['腾讯云', 'BytePlus（海外）']),
    ).toBe('BytePlus（海外）');
    expect(
      defaultContractProviderForUpstream('byteplus', ['腾讯云']),
    ).toBe('all');
    expect(formatMarginRate(0.2354)).toBe('+23.5%');
    expect(formatMarginRate(-0.087)).toBe('-8.7%');
    expect(formatMarginRate(null)).toBe('—');
    expect(formatDiscountFactor(1)).toBe('原价 (1.00x)');
    expect(formatDiscountFactor(0.5)).toBe('5 折 (0.50x)');
    expect(formatDiscountFactor(0.85)).toBe('8.5 折 (0.85x)');
    expect(formatDiscountFactor(null)).toBe('—');
  });

  test('filterUpstreamModels filters by scope, anomalies, and keyword', () => {
    const models = [
      {
        key: 'wan3.0-video',
        label: 'wan3.0-video',
        product_line: 'p_vod',
        product_line_name: '点播VOD',
        upstream_code: 'wan3',
        status: 'discount_mismatch',
        anomaly_reasons: ['疑漏挂折扣'],
        contract_note: '8折合同',
      },
      {
        key: 'kling-video-v3',
        label: 'kling-video-v3',
        product_line: 'p_maas',
        product_line_name: 'MaaS多模态',
        upstream_code: 'kling-video-v3',
        status: 'normal',
      },
      {
        key: 'video-subtitle-erase-mega',
        label: 'video-subtitle-erase-mega（至尊版）',
        product_line: 'p_vts',
        product_line_name: '媒体处理MPS',
        status: 'negative',
      },
      {
        key: 'seedance-2.0',
        label: 'seedance-2.0',
        product_line: 'p_vod',
        product_line_name: '点播VOD',
        status: 'low_margin',
      },
      {
        key: 'pending-model',
        label: 'pending-model',
        product_line: 'p_vod',
        product_line_name: '点播VOD',
        status: 'pending',
        anomaly_reasons: ['账单未返回原价/折扣，无法核对合同折扣'],
      },
    ];

    expect(isUpstreamAnomalyRow(models[0])).toBe(true);
    expect(isUpstreamAnomalyRow(models[1])).toBe(false);
    expect(isUpstreamAnomalyRow(models[2])).toBe(true);
    expect(isUpstreamAnomalyRow(models[3])).toBe(false);
    expect(isUpstreamAnomalyRow(models[4])).toBe(false);
    expect(upstreamStatusMeta('discount_mismatch').color).toBe('red');
    expect(upstreamStatusMeta('low_margin').isAnomaly).toBe(false);
    expect(filterUpstreamModels(models, { scope: 'anomalies' })).toHaveLength(2);
    expect(filterUpstreamModels(models, { scope: 'p_maas' })).toHaveLength(1);
    expect(
      filterUpstreamModels(models, { scope: 'all', search: '8折' }).map(
        (m) => m.key,
      ),
    ).toEqual(['wan3.0-video']);
    expect(
      filterUpstreamModels(
        [
          ...models,
          {
            key: 'byteplus:seedance-2.0-fast',
            provider: 'byteplus',
            provider_name: 'BytePlus',
            label: 'seedance-2.0-fast',
            product_line: 'bp_video',
            product_line_name: 'ModelArk 视频',
            status: 'normal',
          },
        ],
        { scope: 'all', search: 'BytePlus' },
      ).map((m) => m.key),
    ).toEqual(['byteplus:seedance-2.0-fast']);
  });

  test('contract helpers extract providers and filter rows', () => {
    const items = [
      {
        record_key: 'tencent-vod/wan3.0-video',
        provider: '腾讯云',
        model_or_feature: 'wan3.0-video',
        price_note: '8折',
      },
      {
        record_key: 'byteplus/seedance-2.0-mini',
        provider: 'BytePlus',
        model_or_feature: 'seedance-2.0-mini',
        price_note: '4折',
      },
    ];
    expect(deriveContractProviders(items)).toEqual(['腾讯云', 'BytePlus']);
    expect(
      filterUpstreamContracts(items, { provider: 'BytePlus', search: 'mini' }),
    ).toHaveLength(1);
  });
});
