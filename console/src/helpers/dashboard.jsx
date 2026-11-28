/*
Copyright (C) 2025 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/

import React from 'react';
import { Progress, Divider, Empty } from '@douyinfe/semi-ui';
import {
  IllustrationConstruction,
  IllustrationConstructionDark,
} from '@douyinfe/semi-illustrations';
import {
  timestamp2string,
  timestamp2string1,
  isDataCrossYear,
  copy,
  showSuccess,
} from './utils';
import {
  STORAGE_KEYS,
  DEFAULT_TIME_INTERVALS,
  DEFAULTS,
  ILLUSTRATION_SIZE,
} from '../constants/dashboard.constants';

// ========== 时间相关工具函数 ==========
export const getDefaultTime = () => {
  return localStorage.getItem(STORAGE_KEYS.DATA_EXPORT_DEFAULT_TIME) || 'hour';
};

export const getTimeInterval = (timeType, isSeconds = false) => {
  const intervals =
    DEFAULT_TIME_INTERVALS[timeType] || DEFAULT_TIME_INTERVALS.hour;
  return isSeconds ? intervals.seconds : intervals.minutes;
};

export const getInitialTimestamp = () => {
  const defaultTime = getDefaultTime();
  const now = new Date().getTime() / 1000;

  switch (defaultTime) {
    case 'hour':
      return timestamp2string(now - 86400);
    case 'week':
      return timestamp2string(now - 86400 * 30);
    default:
      return timestamp2string(now - 86400 * 7);
  }
};

// ========== 数据处理工具函数 ==========
export const updateMapValue = (map, key, value) => {
  if (!map.has(key)) {
    map.set(key, 0);
  }
  map.set(key, map.get(key) + value);
};

export const initializeMaps = (key, ...maps) => {
  maps.forEach((map) => {
    if (!map.has(key)) {
      map.set(key, 0);
    }
  });
};

// ========== 图表相关工具函数 ==========
export const updateChartSpec = (
  setterFunc,
  newData,
  subtitle,
  newColors,
  dataId,
) => {
  setterFunc((prev) => ({
    ...prev,
    data: [{ id: dataId, values: newData }],
    title: {
      ...prev.title,
      subtext: subtitle,
    },
    color: {
      specified: newColors,
    },
  }));
};

export const getTrendSpec = (data, color) => ({
  type: 'line',
  data: [{ id: 'trend', values: data.map((val, idx) => ({ x: idx, y: val })) }],
  xField: 'x',
  yField: 'y',
  height: 40,
  width: 100,
  axes: [
    {
      orient: 'bottom',
      visible: false,
    },
    {
      orient: 'left',
      visible: false,
    },
  ],
  padding: 0,
  autoFit: false,
  legends: { visible: false },
  tooltip: { visible: false },
  crosshair: { visible: false },
  line: {
    style: {
      stroke: color,
      lineWidth: 2,
    },
  },
  point: {
    visible: false,
  },
  // VChart 在 dark 模式下若不显式给 transparent 字符串，canvas 会染上
  // 主题暗底（截图里的"小黑框"）。这里强制透明，让 sparkline 直接坐在
  // 卡片背景上。
  background: 'transparent',
});

// ========== UI 工具函数 ==========
export const createSectionTitle = (Icon, text) => (
  <div className='flex items-center gap-2'>
    <Icon size={16} />
    {text}
  </div>
);

export const createFormField = (Component, props, FORM_FIELD_PROPS) => (
  <Component {...FORM_FIELD_PROPS} {...props} />
);

// ========== 操作处理函数 ==========
export const handleCopyUrl = async (url, t) => {
  if (await copy(url)) {
    showSuccess(t('复制成功'));
  }
};

export const handleSpeedTest = (apiUrl) => {
  const encodedUrl = encodeURIComponent(apiUrl);
  const speedTestUrl = `https://www.tcptest.cn/http/${encodedUrl}`;
  window.open(speedTestUrl, '_blank', 'noopener,noreferrer');
};

// ========== 状态映射函数 ==========
export const getUptimeStatusColor = (status, uptimeStatusMap) =>
  uptimeStatusMap[status]?.color || '#8b9aa7';

export const getUptimeStatusText = (status, uptimeStatusMap, t) =>
  uptimeStatusMap[status]?.text || t('未知');

// ========== 监控列表渲染函数 ==========
export const renderMonitorList = (
  monitors,
  getUptimeStatusColor,
  getUptimeStatusText,
  t,
) => {
  if (!monitors || monitors.length === 0) {
    return (
      <div className='flex justify-center items-center py-4'>
        <Empty
          image={<IllustrationConstruction style={ILLUSTRATION_SIZE} />}
          darkModeImage={
            <IllustrationConstructionDark style={ILLUSTRATION_SIZE} />
          }
          title={t('暂无监控数据')}
        />
      </div>
    );
  }

  const grouped = {};
  monitors.forEach((m) => {
    const g = m.group || '';
    if (!grouped[g]) grouped[g] = [];
    grouped[g].push(m);
  });

  const renderItem = (monitor, idx) => (
    <div key={idx} className='p-2 hover:bg-white rounded-lg transition-colors'>
      <div className='flex items-center justify-between mb-1'>
        <div className='flex items-center gap-2'>
          <div
            className='w-2 h-2 rounded-full flex-shrink-0'
            style={{ backgroundColor: getUptimeStatusColor(monitor.status) }}
          />
          <span className='text-sm font-medium text-gray-900'>
            {monitor.name}
          </span>
        </div>
        <span className='text-xs text-gray-500'>
          {((monitor.uptime || 0) * 100).toFixed(2)}%
        </span>
      </div>
      <div className='flex items-center gap-2'>
        <span className='text-xs text-gray-500'>
          {getUptimeStatusText(monitor.status)}
        </span>
        <div className='flex-1'>
          <Progress
            percent={(monitor.uptime || 0) * 100}
            showInfo={false}
            aria-label={`${monitor.name} uptime`}
            stroke={getUptimeStatusColor(monitor.status)}
          />
        </div>
      </div>
    </div>
  );

  return Object.entries(grouped).map(([gname, list]) => (
    <div key={gname || 'default'} className='mb-2'>
      {gname && (
        <>
          <div className='text-md font-semibold text-gray-500 px-2 py-1'>
            {gname}
          </div>
          <Divider />
        </>
      )}
      {list.map(renderItem)}
    </div>
  ));
};

export const buildSyntheticUptimeGroups = (services = [], t) => {
  if (!services.length) return [];

  const statusMap = {
    operational: 1,
    degraded: 2,
    outage: 0,
    unknown: 3,
  };

  return [
    {
      categoryName: t('核心服务'),
      monitors: services.slice(0, 8).map((service) => ({
        name: service.name,
        group: service.category || t('服务族'),
        status: statusMap[service.status] ?? 3,
        uptime: service.success_rate ?? 0,
      })),
    },
  ];
};

export const createMockStatusCenterData = (t) => {
  const now = Math.floor(Date.now() / 1000);

  const services = [
    {
      key: 'claude',
      name: 'Claude',
      category: 'llm',
      status: 'operational',
      status_label: t('正常'),
      enabled_channels: 4,
      total_channels: 4,
      auto_disabled: 0,
      manual_disabled: 0,
      recent_success: 482,
      recent_errors: 1,
      recent_total: 483,
      success_rate: 0.9979,
      models: ['claude-3-7-sonnet', 'claude-3-5-haiku'],
      recent_error_samples: ['个别区域出现瞬时超时，系统已自动重试。'],
      last_checked_at: now - 90,
      avg_latency_ms: 148,
      sample_region: 'Tokyo',
    },
    {
      key: 'openai',
      name: 'OpenAI',
      category: 'llm',
      status: 'degraded',
      status_label: t('部分降级'),
      enabled_channels: 3,
      total_channels: 4,
      auto_disabled: 1,
      manual_disabled: 0,
      recent_success: 217,
      recent_errors: 14,
      recent_total: 231,
      success_rate: 0.9394,
      models: ['gpt-4.1', 'o4-mini'],
      recent_error_samples: ['上游 5xx 增多，部分流量已切换到备用渠道。'],
      last_checked_at: now - 62,
      avg_latency_ms: 312,
      sample_region: 'Singapore',
    },
    {
      key: 'codex',
      name: 'Codex',
      category: 'provider',
      status: 'operational',
      status_label: t('正常'),
      enabled_channels: 2,
      total_channels: 2,
      auto_disabled: 0,
      manual_disabled: 0,
      recent_success: 126,
      recent_errors: 0,
      recent_total: 126,
      success_rate: 1,
      models: ['codex-mini-latest'],
      recent_error_samples: [],
      last_checked_at: now - 55,
      avg_latency_ms: 129,
      sample_region: 'Frankfurt',
    },
    {
      key: 'gemini-image',
      name: 'gemini-3.1-flash-image-preview',
      category: 'generation',
      status: 'operational',
      status_label: t('正常'),
      enabled_channels: 1,
      total_channels: 1,
      auto_disabled: 0,
      manual_disabled: 0,
      recent_success: 37,
      recent_errors: 1,
      recent_total: 38,
      success_rate: 0.9737,
      models: ['gemini-3.1-flash-image-preview'],
      recent_error_samples: ['单次任务创建较慢，但最终生成成功。'],
      last_checked_at: now - 34,
      avg_latency_ms: 2180,
      sample_region: 'Los Angeles',
    },
    {
      key: 'embeddings',
      name: 'Embeddings',
      category: 'embedding',
      status: 'operational',
      status_label: t('正常'),
      enabled_channels: 2,
      total_channels: 2,
      auto_disabled: 0,
      manual_disabled: 0,
      recent_success: 924,
      recent_errors: 2,
      recent_total: 926,
      success_rate: 0.9978,
      models: ['text-embedding-3-large'],
      recent_error_samples: ['极少量批请求超时。'],
      last_checked_at: now - 28,
      avg_latency_ms: 82,
      sample_region: 'Hong Kong',
    },
  ];

  return {
    summary: {
      overall_status: 'degraded',
      overall_label: t('部分降级'),
      operational_count: 4,
      degraded_count: 1,
      outage_count: 0,
      unknown_count: 0,
      total_services: 5,
      last_updated_at: now - 28,
      incident_count_24h: 2,
      announcement_count: 4,
      has_partial_failures: true,
    },
    services,
    uptime: [
      {
        categoryName: t('核心模型'),
        monitors: services.map((service) => ({
          name: service.name,
          group: service.category,
          status:
            service.status === 'operational'
              ? 1
              : service.status === 'degraded'
                ? 2
                : 0,
          uptime: service.success_rate,
        })),
      },
    ],
    announcements: [
      {
        content: 'OpenAI 路由出现上游 5xx 抖动，已自动切换部分流量到备用渠道。',
        time: '2026-04-18 14:22',
        relative: '12 分钟前',
        type: 'warning',
        extra: '影响范围：`gpt-4.1`、`o4-mini`，当前成功率已恢复到 93%+。',
      },
      {
        content: 'Gemini 生图链路已完成兼容修复，图片任务返回稳定。',
        time: '2026-04-18 13:41',
        relative: '53 分钟前',
        type: 'success',
        extra: '验证模型：`gemini-3.1-flash-image-preview`。',
      },
      {
        content: 'Claude 区域探针出现 1 次超时，未造成整体可用性下降。',
        time: '2026-04-18 13:08',
        relative: '1 小时前',
        type: 'default',
        extra: '已记录样本并继续观察东京节点延迟。',
      },
    ],
    faq: [
      {
        question: '这些状态是怎么计算出来的？',
        answer:
          '当前页面同时汇总最近 15 分钟内部请求日志、渠道启用状态、自动禁用情况，以及外部探针结果。',
      },
      {
        question: '为什么显示正常，但偶尔还是会报错？',
        answer:
          '状态页反映的是整体健康度，不代表每一次单请求都会绝对成功。区域网络抖动和上游限流仍可能导致个别失败。',
      },
      {
        question: '100% 代表长期稳定吗？',
        answer:
          '不是。这里更准确的含义是最近窗口成功率。正式上线后建议再补充 24 小时与 7 天历史趋势。',
      },
    ],
    api_info: [
      {
        id: 'preview-chat',
        route: '对话 API',
        url: 'https://api.example.com/v1/chat/completions',
        description:
          '统一兼容 OpenAI 协议，对接 Claude / OpenAI / Gemini 等主流能力。',
        color: 'green',
        isInternal: false,
      },
      {
        id: 'preview-image',
        route: 'Image Generation',
        url: 'https://api.example.com/v1/images/generations',
        description:
          '当前重点展示 gemini-3.1-flash-image-preview 的稳定性与返回质量。',
        color: 'cyan',
        isInternal: false,
      },
      {
        id: 'preview-docs',
        route: '接入文档',
        url: 'https://docs.example.com',
        description: '提供鉴权说明、模型列表、错误码与快速接入示例。',
        color: 'blue',
        isInternal: false,
      },
    ],
  };
};

// ========== 数据处理函数 ==========
export const processRawData = (
  data,
  dataExportDefaultTime,
  initializeMaps,
  updateMapValue,
) => {
  const result = {
    totalQuota: 0,
    // Global-market rows are USD-denominated; keep their subtotal apart.
    totalUsdQuota: 0,
    totalEnterpriseQuota: 0,
    totalTimes: 0,
    totalTokens: 0,
    uniqueModels: new Set(),
    timePoints: [],
    timeQuotaMap: new Map(),
    timeTokensMap: new Map(),
    timeCountMap: new Map(),
  };

  // 检查数据是否跨年
  const showYear = isDataCrossYear(data.map((item) => item.created_at));

  data.forEach((item) => {
    result.uniqueModels.add(item.model_name);
    result.totalTokens += item.token_used;
    result.totalQuota += item.quota;
    if (item.market === 'global') result.totalUsdQuota += item.quota;
    if (item.market === 'enterprise') result.totalEnterpriseQuota += item.quota;
    result.totalTimes += item.count;

    const timeKey = timestamp2string1(
      item.created_at,
      dataExportDefaultTime,
      showYear,
    );
    if (!result.timePoints.includes(timeKey)) {
      result.timePoints.push(timeKey);
    }

    initializeMaps(
      timeKey,
      result.timeQuotaMap,
      result.timeTokensMap,
      result.timeCountMap,
    );
    updateMapValue(result.timeQuotaMap, timeKey, item.quota);
    updateMapValue(result.timeTokensMap, timeKey, item.token_used);
    updateMapValue(result.timeCountMap, timeKey, item.count);
  });

  result.timePoints.sort();
  return result;
};

export const calculateTrendData = (
  timePoints,
  timeQuotaMap,
  timeTokensMap,
  timeCountMap,
  dataExportDefaultTime,
) => {
  const quotaTrend = timePoints.map((time) => timeQuotaMap.get(time) || 0);
  const tokensTrend = timePoints.map((time) => timeTokensMap.get(time) || 0);
  const countTrend = timePoints.map((time) => timeCountMap.get(time) || 0);

  const rpmTrend = [];
  const tpmTrend = [];

  if (timePoints.length >= 2) {
    const interval = getTimeInterval(dataExportDefaultTime);

    for (let i = 0; i < timePoints.length; i++) {
      rpmTrend.push(timeCountMap.get(timePoints[i]) / interval);
      tpmTrend.push(timeTokensMap.get(timePoints[i]) / interval);
    }
  }

  return {
    balance: [],
    usedQuota: [],
    requestCount: [],
    times: countTrend,
    consumeQuota: quotaTrend,
    tokens: tokensTrend,
    rpm: rpmTrend,
    tpm: tpmTrend,
  };
};

export const aggregateDataByTimeAndModel = (data, dataExportDefaultTime) => {
  const aggregatedData = new Map();

  // 检查数据是否跨年
  const showYear = isDataCrossYear(data.map((item) => item.created_at));

  data.forEach((item) => {
    const timeKey = timestamp2string1(
      item.created_at,
      dataExportDefaultTime,
      showYear,
    );
    const modelKey = item.model_name;
    const key = `${timeKey}-${modelKey}`;

    if (!aggregatedData.has(key)) {
      aggregatedData.set(key, {
        time: timeKey,
        model: modelKey,
        quota: 0,
        count: 0,
      });
    }

    const existing = aggregatedData.get(key);
    existing.quota += item.quota;
    existing.count += item.count;
  });

  return aggregatedData;
};

export const generateChartTimePoints = (
  aggregatedData,
  data,
  dataExportDefaultTime,
) => {
  let chartTimePoints = Array.from(
    new Set([...aggregatedData.values()].map((d) => d.time)),
  );

  if (chartTimePoints.length < DEFAULTS.MAX_TREND_POINTS) {
    const lastTime = Math.max(...data.map((item) => item.created_at));
    const interval = getTimeInterval(dataExportDefaultTime, true);

    // 生成时间点数组，用于检查是否跨年
    const generatedTimestamps = Array.from(
      { length: DEFAULTS.MAX_TREND_POINTS },
      (_, i) => lastTime - (6 - i) * interval,
    );
    const showYear = isDataCrossYear(generatedTimestamps);

    chartTimePoints = generatedTimestamps.map((ts) =>
      timestamp2string1(ts, dataExportDefaultTime, showYear),
    );
  }

  return chartTimePoints;
};

// ========== 用户维度数据处理 ==========
export const processUserData = (data, dataExportDefaultTime, limit = 10) => {
  const userQuotaTotal = new Map();
  data.forEach((item) => {
    const prev = userQuotaTotal.get(item.username) || 0;
    userQuotaTotal.set(item.username, prev + item.quota);
  });

  const sorted = Array.from(userQuotaTotal.entries()).sort(
    (a, b) => b[1] - a[1],
  );
  const topUsers = sorted.slice(0, limit).map(([u]) => u);
  const topUserSet = new Set(topUsers);

  const rankingData = sorted.slice(0, limit).map(([username, quota]) => ({
    User: username,
    Quota: quota,
  }));

  const showYear = isDataCrossYear(data.map((item) => item.created_at));

  const timeUserMap = new Map();
  const allTimePoints = new Set();

  data.forEach((item) => {
    const timeKey = timestamp2string1(
      item.created_at,
      dataExportDefaultTime,
      showYear,
    );
    allTimePoints.add(timeKey);
    const user = topUserSet.has(item.username) ? item.username : null;
    if (!user) return;
    const key = `${timeKey}-${user}`;
    const prev = timeUserMap.get(key) || { quota: 0 };
    timeUserMap.set(key, { quota: prev.quota + item.quota });
  });

  const sortedTimePoints = Array.from(allTimePoints).sort();
  const trendData = [];
  sortedTimePoints.forEach((time) => {
    topUsers.forEach((user) => {
      const key = `${time}-${user}`;
      const val = timeUserMap.get(key);
      trendData.push({
        Time: time,
        User: user,
        Quota: val?.quota || 0,
      });
    });
  });

  return { rankingData, trendData, topUsers };
};
