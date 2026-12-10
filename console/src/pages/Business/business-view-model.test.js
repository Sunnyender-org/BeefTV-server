import { describe, expect, test } from 'bun:test';
import {
  buildUpstreamMarginOverviewSummary,
  resolveActiveBusinessTabKey,
  resolveActivityGrantCostNote,
  resolveBusinessBrandName,
  resolveBusinessMarketScopes,
  resolveBusinessTabs,
  resolveSummaryFetchMarkets,
  resolveVisibleQuotaMarkets,
} from './business-view-model.js';

describe('Business Review dedicated BeefTV view-model helpers', () => {
  test('locks market scope and journey market to enterprise in dedicated BeefTV mode', () => {
    expect(
      resolveBusinessMarketScopes({
        dedicatedBeefTV: true,
        marketScope: 'consolidated',
        journeyMarket: 'global',
      }),
    ).toEqual({
      marketScope: 'enterprise',
      journeyMarket: 'enterprise',
    });

    expect(
      resolveBusinessMarketScopes({
        dedicatedBeefTV: false,
        marketScope: 'consolidated',
        journeyMarket: 'global',
      }),
    ).toEqual({
      marketScope: 'consolidated',
      journeyMarket: 'global',
    });
  });

  test('eliminates 4x summary fetch fan-out and 3-column quota charts in dedicated mode', () => {
    expect(
      resolveSummaryFetchMarkets({
        dedicatedBeefTV: true,
        marketScope: 'consolidated',
      }),
    ).toEqual(['enterprise']);
    expect(
      resolveVisibleQuotaMarkets({
        dedicatedBeefTV: true,
        activeMarket: 'consolidated',
      }),
    ).toEqual(['enterprise']);

    expect(
      resolveSummaryFetchMarkets({
        dedicatedBeefTV: false,
        marketScope: 'consolidated',
      }),
    ).toEqual(['consolidated', 'domestic', 'global', 'enterprise']);
    expect(
      resolveVisibleQuotaMarkets({
        dedicatedBeefTV: false,
        activeMarket: 'consolidated',
      }),
    ).toEqual(['domestic', 'global', 'enterprise']);
  });

  test('streamlines dedicated tabs to 5 while preserving GEO, activities, and user journey', () => {
    const dedicatedTabs = resolveBusinessTabs({ dedicatedBeefTV: true });
    expect(dedicatedTabs.map((tab) => tab.key)).toEqual([
      'overview',
      'upstream',
      'users',
      'acquisition',
      'journey',
    ]);
    expect(dedicatedTabs.map((tab) => tab.key)).not.toContain('renewals');
    expect(
      resolveActiveBusinessTabKey('activities', { dedicatedBeefTV: true }),
    ).toBe('acquisition');
    expect(
      resolveActiveBusinessTabKey('journey', { dedicatedBeefTV: true }),
    ).toBe('journey');

    const sharedTabs = resolveBusinessTabs({ dedicatedBeefTV: false });
    expect(sharedTabs.map((tab) => tab.key)).toEqual([
      'overview',
      'upstream',
      'users',
      'renewals',
      'acquisition',
      'activities',
      'journey',
    ]);
    expect(
      resolveActiveBusinessTabKey('activities', { dedicatedBeefTV: false }),
    ).toBe('activities');
  });

  test('normalizes brand name and activity grant-cost copy for BeefTV dedicated mode', () => {
    expect(
      resolveBusinessBrandName({
        dedicatedBeefTV: true,
        siteBrandName: 'BeefAPI',
      }),
    ).toBe('BeefTV');
    expect(
      resolveBusinessBrandName({
        dedicatedBeefTV: false,
        siteBrandName: 'BeefAPI',
      }),
    ).toBe('BeefAPI');

    const legacyNote =
      '赠送额度成本 = 已发放美元额度 × 1 元/美元额度；这里按平台充值口径 1 人民币 = 1 美元额度记账';
    const dedicatedNote = resolveActivityGrantCostNote(legacyNote, {
      dedicatedBeefTV: true,
    });
    expect(dedicatedNote).toContain('CNY');
    expect(dedicatedNote).not.toContain('美元额度');
    expect(
      resolveActivityGrantCostNote(legacyNote, { dedicatedBeefTV: false }),
    ).toBe(legacyNote);
  });

  test('builds actionable monthly upstream margin overview summary', () => {
    expect(buildUpstreamMarginOverviewSummary(null)).toBeNull();
    const summary = buildUpstreamMarginOverviewSummary({
      month: '2026-12',
      bill_status: { available: true, ready: true, ready_label: '两云已出账' },
      api_summary: {
        calls: 10440,
        net_cny: 22920,
        real_cost_cny: 21076.28,
        gross_profit_cny: 1843.72,
        gross_margin_rate: 1843.72 / 22920,
        anomaly_count: 3,
        discount_mismatch_count: 1,
        negative_margin_count: 2,
      },
      provider_statuses: [
        {
          provider: 'tencent',
          provider_name: '腾讯云',
          net_cny: 10400,
          real_cost_cny: 8490,
          bill_status: { available: true, ready_label: '已正式出账' },
        },
        {
          provider: 'byteplus',
          provider_name: 'BytePlus',
          net_cny: 12520,
          real_cost_cny: 12586.28,
          bill_status: { available: true, ready_label: '历史月账单' },
        },
      ],
    });
    expect(summary).toMatchObject({
      month: '2026-12',
      billAvailable: true,
      billReadyLabel: '两云已出账',
      calls: 10440,
      netCNY: 22920,
      realCostCNY: 21076.28,
      grossProfitCNY: 1843.72,
      anomalyCount: 3,
      discountMismatchCount: 1,
      negativeMarginCount: 2,
    });
    expect(summary.grossMarginRate).toBeCloseTo(1843.72 / 22920, 6);
    expect(summary.providers).toHaveLength(2);
    expect(summary.providers[0].name).toBe('腾讯云');
    expect(summary.providers[1].name).toBe('BytePlus');
  });
});
