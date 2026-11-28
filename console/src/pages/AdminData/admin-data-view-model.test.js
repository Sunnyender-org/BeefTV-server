import { describe, expect, test } from 'bun:test';
import {
  OTHER_SERIES_LABEL,
  QUOTA_PER_CNY,
  TOP_MODEL_SERIES,
  buildAdminDataModel,
  formatCny,
  formatTokens,
  resolveTimeRange,
} from './admin-data-view-model.js';

describe('admin-data view model', () => {
  test('aggregates model and user metrics, folds beyond Top 10 into 其他, and preserves exact total', () => {
    const baseTs = Math.floor(new Date('2026-11-28T10:00:00+08:00').getTime() / 1000);
    const modelRows = [];
    // 12 distinct models so Top 10 stay named and last 2 fold into 其他
    for (let i = 1; i <= 12; i += 1) {
      modelRows.push({
        model_name: `model-${String(i).padStart(2, '0')}`,
        created_at: baseTs,
        count: i * 2,
        quota: (13 - i) * QUOTA_PER_CNY, // 12, 11, ..., 1 CNY -> sum = 78 CNY
        token_used: i * 1000,
      });
    }
    // Second hour bucket for model-01
    modelRows.push({
      model_name: 'model-01',
      created_at: baseTs + 3600,
      count: 5,
      quota: 8 * QUOTA_PER_CNY,
      token_used: 5000,
    });

    const userRows = [
      { username: 'alice', created_at: baseTs, count: 10, quota: 50 * QUOTA_PER_CNY, token_used: 40000 },
      { username: 'bob', created_at: baseTs + 3600, count: 20, quota: 36 * QUOTA_PER_CNY, token_used: 15000 },
    ];

    const vm = buildAdminDataModel({ modelRows, userRows, granularity: 'hour' });
    expect(vm.summary.totalCny).toBe(86);
    expect(vm.summary.totalCalls).toBe(161);
    expect(vm.summary.activeUsers).toBe(2);
    expect(vm.summary.topModelName).toBe('model-01');
    expect(vm.summary.topModelCny).toBe(20);
    expect(vm.modelTable).toHaveLength(12);
    expect(vm.modelTable[0].modelName).toBe('model-01');

    // Cost distribution folds models 11 (2 CNY) and 12 (1 CNY) into 其他 (3 CNY)
    const otherBucket = vm.costDistributionSeries.find((r) => r.model === OTHER_SERIES_LABEL);
    expect(otherBucket).toBeDefined();
    expect(otherBucket.value).toBe(3);

    const distinctSeries = new Set(vm.costDistributionSeries.map((r) => r.model));
    expect(distinctSeries.size).toBe(TOP_MODEL_SERIES + 1);

    const sumFromSeries = vm.costDistributionSeries.reduce((acc, r) => acc + r.value, 0);
    expect(Math.round(sumFromSeries * 100) / 100).toBe(86);

    // User ranking & trend
    expect(vm.userCostRankingSeries.map((u) => u.username)).toEqual(['alice', 'bob']);
    expect(vm.userCostTrendSeries).toHaveLength(4); // 2 time buckets * 2 users
  });

  test('supports daily aggregation, model filtering, and custom sorting', () => {
    const day1 = Math.floor(new Date('2026-11-27T09:00:00+08:00').getTime() / 1000);
    const day1b = Math.floor(new Date('2026-11-27T18:00:00+08:00').getTime() / 1000);
    const day2 = Math.floor(new Date('2026-11-28T11:00:00+08:00').getTime() / 1000);

    const modelRows = [
      { model_name: 'seedance-2.5', created_at: day1, count: 2, quota: 100 * QUOTA_PER_CNY, token_used: 0 },
      { model_name: 'seedance-2.5', created_at: day1b, count: 3, quota: 50 * QUOTA_PER_CNY, token_used: 0 },
      { model_name: 'deepseek-v4.1-flash', created_at: day2, count: 500, quota: 5 * QUOTA_PER_CNY, token_used: 2_500_000 },
    ];

    const vm = buildAdminDataModel({
      modelRows,
      userRows: [],
      granularity: 'day',
      selectedModel: 'seedance-2.5',
      modelSort: { field: 'calls', order: 'desc' },
    });

    expect(vm.costTrendSeries).toHaveLength(1);
    expect(vm.costTrendSeries[0].value).toBe(150);
    expect(vm.costTrendSeries[0].calls).toBe(5);
    expect(vm.modelTable[0].modelName).toBe('deepseek-v4.1-flash');
    expect(vm.modelTable[0].calls).toBe(500);
  });

  test('resolves presets and formats currency & tokens cleanly', () => {
    const now = Math.floor(new Date('2026-11-28T15:30:00+08:00').getTime() / 1000);
    expect(resolveTimeRange('today', now).defaultGranularity).toBe('hour');
    expect(resolveTimeRange('24h', now).defaultGranularity).toBe('hour');
    expect(resolveTimeRange('7d', now).defaultGranularity).toBe('day');
    expect(resolveTimeRange('30d', now).defaultGranularity).toBe('day');
    expect(formatCny(1630.85)).toBe('¥1,630.85');
    expect(formatCny(-12.5)).toBe('-¥12.50');
    expect(formatTokens(2_450_000)).toBe('2.45M');
  });
});
