/*
Copyright (C) 2025 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.
*/

export const QUOTA_PER_CNY = 500000;
export const TOP_MODEL_SERIES = 10;
export const TOP_USER_TREND_SERIES = 8;
export const TOP_RANKING_LIMIT = 15;
export const OTHER_SERIES_LABEL = '其他';

export const SERIES_PALETTE = [
  '#2563EB', // Cobalt blue
  '#EA580C', // Warm orange
  '#0D9488', // Deep teal
  '#7C3AED', // Vivid violet
  '#DB2777', // Rose magenta
  '#CA8A04', // Amber gold
  '#059669', // Emerald
  '#DC2626', // Crimson
  '#0284C7', // Sky blue
  '#65A30D', // Olive lime
];

export const OTHER_SERIES_COLOR = '#94A3B8';

export const TIME_PRESETS = [
  { key: 'today', label: '今天' },
  { key: '24h', label: '近 24 小时' },
  { key: '7d', label: '近 7 天' },
  { key: '30d', label: '近 30 天' },
];

export const CHART_TABS = [
  { key: 'cost_distribution', label: '消耗分布' },
  { key: 'cost_trend', label: '消耗趋势' },
  { key: 'calls_distribution', label: '调用次数分布' },
  { key: 'calls_ranking', label: '调用次数排行' },
  { key: 'user_cost_ranking', label: '用户消耗排行' },
  { key: 'user_cost_trend', label: '用户消耗趋势' },
];

export function quotaToCny(quota) {
  const numeric = Number(quota || 0);
  if (!Number.isFinite(numeric)) return 0;
  return numeric / QUOTA_PER_CNY;
}

export function roundCny(value) {
  return Math.round((Number(value || 0) + Number.EPSILON) * 100) / 100;
}

export function formatCny(value) {
  const num = Number(value || 0);
  if (!Number.isFinite(num)) return '¥0.00';
  const sign = num < 0 ? '-' : '';
  const abs = Math.abs(num);
  return `${sign}¥${abs.toLocaleString('zh-CN', {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  })}`;
}

export function formatUnitCny(value) {
  const num = Number(value || 0);
  if (!Number.isFinite(num) || num === 0) return '¥0.00';
  const abs = Math.abs(num);
  const digits = abs < 0.01 ? 4 : abs < 1 ? 3 : 2;
  const sign = num < 0 ? '-' : '';
  return `${sign}¥${abs.toLocaleString('zh-CN', {
    minimumFractionDigits: digits,
    maximumFractionDigits: digits,
  })}`;
}

export function formatCount(value) {
  return Math.round(Number(value || 0)).toLocaleString('zh-CN');
}

export function formatTokens(value) {
  const num = Number(value || 0);
  if (!Number.isFinite(num) || num <= 0) return '0';
  if (num >= 1_000_000_000) return `${(num / 1_000_000_000).toFixed(2)}B`;
  if (num >= 1_000_000) return `${(num / 1_000_000).toFixed(2)}M`;
  if (num >= 10_000) return `${(num / 1_000).toFixed(1)}K`;
  return Math.round(num).toLocaleString('zh-CN');
}

export function formatShare(ratio) {
  const pct = Math.max(0, Math.min(1, Number(ratio || 0))) * 100;
  return `${pct.toFixed(1)}%`;
}

function pad2(n) {
  return String(n).padStart(2, '0');
}

export function resolveTimeRange(preset, nowSec = Math.floor(Date.now() / 1000)) {
  const nowDate = new Date(nowSec * 1000);
  const end = nowSec;
  if (preset === 'today') {
    const startOfDay = new Date(
      nowDate.getFullYear(),
      nowDate.getMonth(),
      nowDate.getDate(),
      0,
      0,
      0,
    );
    return {
      start: Math.floor(startOfDay.getTime() / 1000),
      end,
      defaultGranularity: 'hour',
    };
  }
  if (preset === '24h') {
    return {
      start: nowSec - 24 * 3600,
      end,
      defaultGranularity: 'hour',
    };
  }
  if (preset === '30d') {
    return {
      start: nowSec - 30 * 86400,
      end,
      defaultGranularity: 'day',
    };
  }
  return {
    start: nowSec - 7 * 86400,
    end,
    defaultGranularity: 'day',
  };
}

export function formatBucketLabel(timestampSec, granularity = 'hour', includeYear = false) {
  const date = new Date(Number(timestampSec || 0) * 1000);
  if (Number.isNaN(date.getTime())) return '-';
  const y = date.getFullYear();
  const m = pad2(date.getMonth() + 1);
  const d = pad2(date.getDate());
  const h = pad2(date.getHours());
  const prefix = includeYear ? `${y}-${m}-${d}` : `${m}-${d}`;
  return granularity === 'day' ? prefix : `${prefix} ${h}:00`;
}

function bucketSortTimestamp(timestampSec, granularity = 'hour') {
  const date = new Date(Number(timestampSec || 0) * 1000);
  if (Number.isNaN(date.getTime())) return 0;
  if (granularity === 'day') {
    return Math.floor(
      new Date(date.getFullYear(), date.getMonth(), date.getDate(), 0, 0, 0).getTime() / 1000,
    );
  }
  return Math.floor(
    new Date(
      date.getFullYear(),
      date.getMonth(),
      date.getDate(),
      date.getHours(),
      0,
      0,
    ).getTime() / 1000,
  );
}

function sortRows(rows, sortState) {
  const field = sortState?.field || 'cny';
  const dir = sortState?.order === 'asc' ? 1 : -1;
  return [...rows].sort((a, b) => {
    const va = a[field];
    const vb = b[field];
    if (typeof va === 'string' && typeof vb === 'string') {
      return va.localeCompare(vb) * dir;
    }
    const diff = Number(va || 0) - Number(vb || 0);
    if (diff !== 0) return diff * dir;
    return Number(b.cny || 0) - Number(a.cny || 0);
  });
}

export function buildAdminDataModel({
  modelRows = [],
  userRows = [],
  granularity = 'hour',
  selectedModel = '',
  selectedUser = '',
  modelSort = { field: 'cny', order: 'desc' },
  userSort = { field: 'cny', order: 'desc' },
} = {}) {
  const safeModelRows = Array.isArray(modelRows) ? modelRows : [];
  const safeUserRows = Array.isArray(userRows) ? userRows : [];

  let minTs = Infinity;
  let maxTs = -Infinity;
  for (const row of safeModelRows) {
    const ts = Number(row?.created_at || 0);
    if (ts > 0) {
      if (ts < minTs) minTs = ts;
      if (ts > maxTs) maxTs = ts;
    }
  }
  for (const row of safeUserRows) {
    const ts = Number(row?.created_at || 0);
    if (ts > 0) {
      if (ts < minTs) minTs = ts;
      if (ts > maxTs) maxTs = ts;
    }
  }
  let includeYear = false;
  if (minTs < maxTs && Number.isFinite(minTs) && Number.isFinite(maxTs)) {
    const minY = new Date(minTs * 1000).getFullYear();
    const maxY = new Date(maxTs * 1000).getFullYear();
    includeYear = minY !== maxY;
  }

  // 1. Aggregate all model rows (unfiltered by selectedModel for full table)
  const modelTotals = new Map();
  let totalQuota = 0;
  let totalCalls = 0;
  let totalTokens = 0;

  for (const row of safeModelRows) {
    const name = String(row?.model_name || '未知模型').trim() || '未知模型';
    const quota = Number(row?.quota || 0);
    const calls = Number(row?.count || 0);
    const tokens = Number(row?.token_used || 0);
    totalQuota += quota;
    totalCalls += calls;
    totalTokens += tokens;
    const entry = modelTotals.get(name) || {
      modelName: name,
      quota: 0,
      calls: 0,
      tokens: 0,
    };
    entry.quota += quota;
    entry.calls += calls;
    entry.tokens += tokens;
    modelTotals.set(name, entry);
  }

  const positiveModelQuota = [...modelTotals.values()].reduce(
    (acc, item) => acc + Math.max(0, item.quota),
    0,
  );
  const modelEntries = [...modelTotals.values()].map((item) => {
    const cny = quotaToCny(item.quota);
    return {
      modelName: item.modelName,
      quota: item.quota,
      cny: roundCny(cny),
      rawCny: cny,
      share: positiveModelQuota > 0 ? Math.max(0, item.quota) / positiveModelQuota : 0,
      calls: item.calls,
      avgCny: item.calls > 0 ? cny / item.calls : 0,
      tokens: item.tokens,
    };
  });

  const modelsByCostDesc = [...modelEntries].sort((a, b) => b.rawCny - a.rawCny);
  const topModelNames = modelsByCostDesc.slice(0, TOP_MODEL_SERIES).map((m) => m.modelName);
  const topModelSet = new Set(topModelNames);
  const modelColorMap = {};
  topModelNames.forEach((name, index) => {
    modelColorMap[name] = SERIES_PALETTE[index % SERIES_PALETTE.length];
  });
  modelColorMap[OTHER_SERIES_LABEL] = OTHER_SERIES_COLOR;
  if (selectedModel && !modelColorMap[selectedModel]) {
    modelColorMap[selectedModel] = SERIES_PALETTE[0];
  }

  // 2. Build time buckets for model charts (applying selectedModel if active)
  const filteredModelRows = selectedModel
    ? safeModelRows.filter(
        (row) => (String(row?.model_name || '未知模型').trim() || '未知模型') === selectedModel,
      )
    : safeModelRows;

  const bucketLabels = new Map(); // sortTs -> label
  const costDistMap = new Map(); // `${sortTs}::${series}` -> { sortTs, time, model, quota, calls }
  const callsDistMap = new Map(); // `${sortTs}::${series}` -> { sortTs, time, model, calls }
  const costTrendMap = new Map(); // sortTs -> { sortTs, time, quota, calls }

  for (const row of filteredModelRows) {
    const rawTs = Number(row?.created_at || 0);
    if (!rawTs) continue;
    const sortTs = bucketSortTimestamp(rawTs, granularity);
    const label = formatBucketLabel(sortTs, granularity, includeYear);
    bucketLabels.set(sortTs, label);

    const modelName = String(row?.model_name || '未知模型').trim() || '未知模型';
    const seriesName = selectedModel
      ? modelName
      : topModelSet.has(modelName)
        ? modelName
        : OTHER_SERIES_LABEL;

    const quota = Number(row?.quota || 0);
    const calls = Number(row?.count || 0);

    const cKey = `${sortTs}::${seriesName}`;
    const cEntry = costDistMap.get(cKey) || {
      sortTs,
      time: label,
      model: seriesName,
      quota: 0,
      calls: 0,
    };
    cEntry.quota += quota;
    cEntry.calls += calls;
    costDistMap.set(cKey, cEntry);

    const callEntry = callsDistMap.get(cKey) || {
      sortTs,
      time: label,
      model: seriesName,
      calls: 0,
    };
    callEntry.calls += calls;
    callsDistMap.set(cKey, callEntry);

    const tEntry = costTrendMap.get(sortTs) || {
      sortTs,
      time: label,
      quota: 0,
      calls: 0,
    };
    tEntry.quota += quota;
    tEntry.calls += calls;
    costTrendMap.set(sortTs, tEntry);
  }

  const orderedBucketTs = [...bucketLabels.keys()].sort((a, b) => a - b);
  const seriesOrder = new Map(topModelNames.map((n, i) => [n, i]));
  seriesOrder.set(OTHER_SERIES_LABEL, TOP_MODEL_SERIES + 1);

  const costDistributionSeries = [...costDistMap.values()]
    .sort((a, b) => {
      if (a.sortTs !== b.sortTs) return a.sortTs - b.sortTs;
      return (seriesOrder.get(a.model) ?? 99) - (seriesOrder.get(b.model) ?? 99);
    })
    .map((item) => ({
      time: item.time,
      model: item.model,
      value: roundCny(quotaToCny(item.quota)),
      calls: item.calls,
    }));

  const callsDistributionSeries = [...callsDistMap.values()]
    .sort((a, b) => {
      if (a.sortTs !== b.sortTs) return a.sortTs - b.sortTs;
      return (seriesOrder.get(a.model) ?? 99) - (seriesOrder.get(b.model) ?? 99);
    })
    .map((item) => ({
      time: item.time,
      model: item.model,
      value: item.calls,
    }));

  const costTrendSeries = orderedBucketTs.map((ts) => {
    const item = costTrendMap.get(ts);
    return {
      time: item.time,
      value: roundCny(quotaToCny(item.quota)),
      calls: item.calls,
    };
  });

  const callsRankingSeries = [...modelEntries]
    .sort((a, b) => b.calls - a.calls)
    .slice(0, TOP_RANKING_LIMIT)
    .map((item) => ({
      model: item.modelName,
      value: item.calls,
      cny: item.cny,
    }));

  // 3. Aggregate user rows
  const userTotals = new Map();
  for (const row of safeUserRows) {
    const username = String(row?.username || '未知用户').trim() || '未知用户';
    const quota = Number(row?.quota || 0);
    const calls = Number(row?.count || 0);
    const tokens = Number(row?.token_used || 0);
    const entry = userTotals.get(username) || {
      username,
      quota: 0,
      calls: 0,
      tokens: 0,
    };
    entry.quota += quota;
    entry.calls += calls;
    entry.tokens += tokens;
    userTotals.set(username, entry);
  }

  const positiveUserQuota = [...userTotals.values()].reduce(
    (acc, item) => acc + Math.max(0, item.quota),
    0,
  );
  const userEntries = [...userTotals.values()].map((item) => {
    const cny = quotaToCny(item.quota);
    return {
      username: item.username,
      quota: item.quota,
      cny: roundCny(cny),
      rawCny: cny,
      share: positiveUserQuota > 0 ? Math.max(0, item.quota) / positiveUserQuota : 0,
      calls: item.calls,
      avgCny: item.calls > 0 ? cny / item.calls : 0,
      tokens: item.tokens,
    };
  });

  const usersByCostDesc = [...userEntries].sort((a, b) => b.rawCny - a.rawCny);
  const userCostRankingSeries = usersByCostDesc.slice(0, TOP_RANKING_LIMIT).map((u) => ({
    username: u.username,
    value: u.cny,
    calls: u.calls,
  }));

  const topTrendUsernames = selectedUser
    ? [selectedUser]
    : usersByCostDesc.slice(0, TOP_USER_TREND_SERIES).map((u) => u.username);
  const topTrendUserSet = new Set(topTrendUsernames);
  const userColorMap = {};
  topTrendUsernames.forEach((name, idx) => {
    userColorMap[name] = SERIES_PALETTE[idx % SERIES_PALETTE.length];
  });

  const userTrendBuckets = new Map(); // sortTs -> label
  const userTrendMap = new Map(); // `${sortTs}::${username}` -> { sortTs, time, username, quota, calls }
  for (const row of safeUserRows) {
    const username = String(row?.username || '未知用户').trim() || '未知用户';
    if (!topTrendUserSet.has(username)) continue;
    const rawTs = Number(row?.created_at || 0);
    if (!rawTs) continue;
    const sortTs = bucketSortTimestamp(rawTs, granularity);
    const label = formatBucketLabel(sortTs, granularity, includeYear);
    userTrendBuckets.set(sortTs, label);
    const key = `${sortTs}::${username}`;
    const entry = userTrendMap.get(key) || {
      sortTs,
      time: label,
      username,
      quota: 0,
      calls: 0,
    };
    entry.quota += Number(row?.quota || 0);
    entry.calls += Number(row?.count || 0);
    userTrendMap.set(key, entry);
  }

  const orderedUserTs = [...userTrendBuckets.keys()].sort((a, b) => a - b);
  const userCostTrendSeries = [];
  for (const ts of orderedUserTs) {
    const label = userTrendBuckets.get(ts);
    for (const username of topTrendUsernames) {
      const hit = userTrendMap.get(`${ts}::${username}`);
      userCostTrendSeries.push({
        time: label,
        username,
        value: hit ? roundCny(quotaToCny(hit.quota)) : 0,
        calls: hit ? hit.calls : 0,
      });
    }
  }

  const topModel = modelsByCostDesc[0] || null;
  const activeUsers = selectedUser ? (safeModelRows.length > 0 ? 1 : 0) : userEntries.length;

  return {
    summary: {
      totalCny: roundCny(quotaToCny(totalQuota)),
      totalCalls,
      totalTokens,
      activeUsers,
      modelCount: modelEntries.length,
      topModelName: topModel ? topModel.modelName : '-',
      topModelCny: topModel ? topModel.cny : 0,
      topModelShare: topModel ? topModel.share : 0,
    },
    modelTable: sortRows(modelEntries, modelSort),
    userTable: sortRows(userEntries, userSort),
    costDistributionSeries,
    costTrendSeries,
    callsDistributionSeries,
    callsRankingSeries,
    userCostRankingSeries,
    userCostTrendSeries,
    modelColorMap,
    userColorMap,
  };
}
