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

import React, {
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import {
  Button,
  Card,
  Empty,
  Input,
  InputNumber,
  Modal,
  Radio,
  RadioGroup,
  Select,
  Space,
  Spin,
  Table,
  TabPane,
  Tabs,
  Tag,
  TextArea,
  Typography,
} from '@douyinfe/semi-ui';
import { VChart } from '@visactor/react-vchart';
import {
  Activity,
  ArrowRight,
  BarChart3,
  Bot,
  CloudDownload,
  Coins,
  DollarSign,
  ExternalLink,
  Gift,
  Pencil,
  Plus,
  RefreshCw,
  ScanSearch,
  ShoppingCart,
  Trash2,
  Users,
} from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useLocation, useNavigate } from 'react-router-dom';
import { API, getQuotaPerUnit, showError, showSuccess } from '../../helpers';
import { getCurrencyConfig } from '../../helpers/quota-format';
import { isDedicatedBeefTVMode, siteBrand } from '../../helpers/site-brand';
import { StatusContext } from '../../context/Status';
import { useActualTheme } from '../../context/Theme';
import BusinessUserAnalytics from './BusinessUserAnalytics';
import BusinessRenewalAnalytics from './BusinessRenewalAnalytics';
import BusinessJourneyAnalytics from './BusinessJourneyAnalytics';
import BusinessUpstreamMargin from './BusinessUpstreamMargin';
import BusinessUpstreamMarginSummaryCard from './BusinessUpstreamMarginSummaryCard';
import GEOObservationModal from './GEOObservationModal';
import { defaultUpstreamReviewMonth } from './business-upstream-margin';
import {
  BUSINESS_TIMEZONE,
  buildGEOReview,
  formatBusinessDate,
  resolveActiveBusinessTabKey,
  resolveActivityGrantCostNote,
  resolveBusinessBrandName,
  resolveBusinessMarketScopes,
  resolveBusinessTabs,
  resolveSummaryFetchMarkets,
  resolveVisibleQuotaMarkets,
  splitAcquisitionSources,
  summarizeAcquisitionSources,
  validateBusinessDateRange,
} from './business-view-model';

const { Text, Title } = Typography;

const CHART_CONFIG = {
  mode: 'desktop-browser',
  autoFit: true,
};

const BUSINESS_CACHE_TTL_MS = 5 * 60 * 1000;

const BUSINESS_PAGE_PATHS = {
  overview: '/console/business',
  upstream: '/console/business/upstream',
  users: '/console/business/users',
  acquisition: '/console/business/acquisition',
  activities: '/console/business/activities',
  renewals: '/console/business/renewals',
  journey: '/console/business/journey',
};

function businessPageFromPath(pathname) {
  if (pathname.endsWith('/upstream')) return 'upstream';
  if (pathname.endsWith('/users')) return 'users';
  if (pathname.endsWith('/acquisition')) return 'acquisition';
  if (pathname.endsWith('/activities')) return 'activities';
  if (pathname.endsWith('/renewals')) return 'renewals';
  if (pathname.endsWith('/journey')) return 'journey';
  return 'overview';
}

const defaultCostForm = {
  id: null,
  date: new Date().toISOString().slice(0, 10),
  category: '',
  source: '',
  amount_cny: 0,
  direction: 'expense',
  currency: 'CNY',
  status: 'pending',
  remark: '',
  external_link: '',
};

function formatMoney(value, currency = '¥') {
  const n = Number(value || 0);
  const sign = n < 0 ? '-' : '';
  return `${sign}${currency}${Math.abs(n).toLocaleString('zh-CN', {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  })}`;
}

function formatNumber(value) {
  return Number(value || 0).toLocaleString('zh-CN');
}

function formatCompactNumber(value) {
  const n = Number(value || 0);
  if (Math.abs(n) >= 100000000) return `${(n / 100000000).toFixed(2)}亿`;
  if (Math.abs(n) >= 10000) return `${(n / 10000).toFixed(2)}万`;
  return formatNumber(n);
}

function formatPercent(value) {
  if (!Number.isFinite(value)) return '0.00%';
  return `${(value * 100).toFixed(2)}%`;
}

function formatOptionalPercent(value) {
  return value === null || value === undefined ? '-' : formatPercent(value);
}

function sourceCategoryLabel(category, t) {
  switch (category) {
    case 'social':
      return t('社媒');
    case 'search':
      return t('搜索');
    case 'system':
      return t('系统链路');
    case 'internal':
      return t('内部');
    case 'unknown':
      return t('直接/未知');
    default:
      return t('获客');
  }
}

function sourceCategoryColor(category) {
  switch (category) {
    case 'social':
      return 'light-blue';
    case 'search':
      return 'cyan';
    case 'system':
      return 'grey';
    case 'internal':
      return 'violet';
    case 'unknown':
      return 'amber';
    default:
      return 'green';
  }
}

function shiftDateStr(dateStr, days) {
  const date = new Date(`${dateStr}T00:00:00Z`);
  if (Number.isNaN(date.getTime())) return dateStr;
  date.setUTCDate(date.getUTCDate() + days);
  return date.toISOString().slice(0, 10);
}

function diffDaysInclusive(startDate, endDate) {
  const start = new Date(`${startDate}T00:00:00Z`);
  const end = new Date(`${endDate}T00:00:00Z`);
  if (Number.isNaN(start.getTime()) || Number.isNaN(end.getTime())) return 0;
  return Math.round((end.getTime() - start.getTime()) / 86400000) + 1;
}

function calcDelta(current, previous) {
  const cur = Number(current || 0);
  const prev = Number(previous || 0);
  if (prev === 0) {
    if (cur === 0) return null;
    return { pct: null, up: cur > 0 };
  }
  const pct = (cur - prev) / Math.abs(prev);
  return { pct, up: pct >= 0 };
}

const DeltaBadge = ({
  current,
  previous,
  invert = false,
  available = true,
}) => {
  const { t } = useTranslation();
  if (!available) return null;
  const delta = calcDelta(current, previous);
  if (!delta) return null;
  const good = invert ? !delta.up : delta.up;
  const label =
    delta.pct === null
      ? t('新增')
      : `${delta.up ? '↑' : '↓'} ${Math.abs(delta.pct * 100).toFixed(1)}%`;
  return (
    <Tag color={good ? 'green' : 'red'} size='small'>
      {label}
    </Tag>
  );
};

const ShareBar = ({ value, total, color, trackColor }) => {
  const pct =
    Number(total) > 0 ? (Number(value || 0) / Number(total)) * 100 : 0;
  return (
    <div className='flex items-center justify-end gap-2'>
      <div
        className='h-1.5 w-12 overflow-hidden rounded-full'
        style={{ background: trackColor }}
      >
        <div
          className='h-full rounded-full'
          style={{ width: `${Math.min(pct, 100)}%`, background: color }}
        />
      </div>
      <span className='w-11 text-right text-xs tabular-nums'>
        {pct.toFixed(1)}%
      </span>
    </div>
  );
};

function formatDateTime(value) {
  if (!value) return '暂无';
  const date = new Date(Number(value) * 1000);
  if (Number.isNaN(date.getTime())) return '暂无';
  return date.toLocaleString('zh-CN', {
    hour12: false,
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  });
}

function roundMoney(value) {
  return Number(Number(value || 0).toFixed(2));
}

function normalizeQuotaPerUnit(value) {
  const n = Number(value);
  return Number.isFinite(n) && n > 0 ? n : 1;
}

function quotaToUSD(quota, quotaPerUnit) {
  return Number(quota || 0) / normalizeQuotaPerUnit(quotaPerUnit);
}

function formatQuotaUSD(quota, quotaPerUnit) {
  return formatMoney(quotaToUSD(quota, quotaPerUnit), '$');
}

function quotaDisplayConfig(market, quotaPerUnit) {
  if (market === 'enterprise')
    return {
      market,
      label: 'CNY',
      symbol: '¥',
      convert: (q) => quotaToUSD(q, quotaPerUnit),
      format: (q) => formatMoney(quotaToUSD(q, quotaPerUnit)),
    };
  if (market === 'global') {
    return {
      market,
      label: 'USD Credit',
      symbol: '$',
      convert: (quota) => quotaToUSD(quota, quotaPerUnit),
      format: (quota) => formatQuotaUSD(quota, quotaPerUnit),
    };
  }
  const currency = getCurrencyConfig();
  if (currency.type === 'TOKENS') {
    return {
      market: 'domestic',
      label: 'Quota',
      symbol: '',
      convert: (quota) => Number(quota || 0),
      format: (quota) => formatCompactNumber(quota),
    };
  }
  return {
    market: 'domestic',
    label: `${currency.symbol}${'额度'}`,
    symbol: currency.symbol,
    convert: (quota) =>
      quotaToUSD(quota, quotaPerUnit) * Number(currency.rate || 1),
    format: (quota) =>
      formatMoney(
        quotaToUSD(quota, quotaPerUnit) * Number(currency.rate || 1),
        currency.symbol,
      ),
  };
}

function getRangeParams(rangeMode, startDate, endDate) {
  const params = { range: rangeMode, tz: BUSINESS_TIMEZONE };
  if (rangeMode === 'custom') {
    params.start = startDate;
    params.end = endDate;
  }
  return params;
}

function getChartTheme(actualTheme) {
  const dark = actualTheme === 'dark';
  return {
    background: 'transparent',
    axisText: dark ? '#a8adb7' : '#697386',
    titleText: dark ? '#d9dde6' : '#2f3542',
    grid: dark ? 'rgba(255,255,255,0.10)' : 'rgba(31,41,55,0.10)',
    axisLine: dark ? 'rgba(255,255,255,0.18)' : 'rgba(31,41,55,0.16)',
    colors: ['#2f6df6', '#14b8c8', '#f59e0b', '#8b5cf6'],
  };
}

function withChartTheme(spec, chartTheme) {
  return {
    ...spec,
    background: chartTheme.background,
    axes: (spec.axes || []).map((axis) => ({
      ...axis,
      label: {
        ...(axis.label || {}),
        style: {
          fill: chartTheme.axisText,
          ...(axis.label?.style || {}),
        },
      },
      title: axis.title
        ? {
            ...axis.title,
            style: {
              fill: chartTheme.titleText,
              ...(axis.title?.style || {}),
            },
          }
        : axis.title,
      domainLine: {
        ...(axis.domainLine || {}),
        style: {
          stroke: chartTheme.axisLine,
          ...(axis.domainLine?.style || {}),
        },
      },
      grid: {
        visible: axis.orient !== 'bottom',
        ...(axis.grid || {}),
        style: {
          stroke: chartTheme.grid,
          lineDash: [4, 4],
          ...(axis.grid?.style || {}),
        },
      },
    })),
    legends: spec.legends
      ? {
          ...spec.legends,
          item: {
            ...(spec.legends.item || {}),
            label: {
              ...(spec.legends.item?.label || {}),
              style: {
                fill: chartTheme.axisText,
                ...(spec.legends.item?.label?.style || {}),
              },
            },
          },
        }
      : spec.legends,
  };
}

function buildTrendSpec(
  series = [],
  t = (value) => value,
  chartTheme,
  market = 'consolidated',
  costsAllocated = false,
) {
  const values = [];
  series.forEach((item) => {
    if (market === 'global') {
      values.push({
        date: item.date,
        metric: t('海外实收（USD）'),
        value: roundMoney(
          Number(item.topup_money_usd || 0) +
            Number(item.subscription_money_usd || 0),
        ),
      });
      return;
    }
    values.push({
      date: item.date,
      metric: t('销售额（CNY）'),
      value: roundMoney(item.revenue_cny_equivalent),
    });
    if (market === 'consolidated' || costsAllocated) {
      values.push({
        date: item.date,
        metric: t('成本（CNY）'),
        value: roundMoney(item.cost_cny),
      });
      values.push({
        date: item.date,
        metric: t('毛利（CNY）'),
        value: roundMoney(item.gross_profit_cny),
      });
    }
  });
  return withChartTheme(
    {
      type: 'line',
      data: [{ id: 'trend', values }],
      xField: 'date',
      yField: 'value',
      seriesField: 'metric',
      color: chartTheme.colors,
      point: { visible: true },
      legends: { visible: true, orient: 'bottom' },
      axes: [{ orient: 'bottom' }, { orient: 'left' }],
      tooltip: { visible: true },
    },
    chartTheme,
  );
}

function buildRequestSpec(series = [], chartTheme) {
  return withChartTheme(
    {
      type: 'bar',
      data: [
        {
          id: 'requests',
          values: series.map((item) => ({
            date: item.date,
            value: Number(
              item.customer_request_count ?? item.request_count ?? 0,
            ),
          })),
        },
      ],
      xField: 'date',
      yField: 'value',
      color: [chartTheme.colors[0]],
      axes: [{ orient: 'bottom' }, { orient: 'left' }],
      tooltip: { visible: true },
    },
    chartTheme,
  );
}

function buildActiveUserSpec(series = [], chartTheme) {
  return withChartTheme(
    {
      type: 'line',
      data: [
        {
          id: 'activeUsers',
          values: series.map((item) => ({
            date: item.date,
            value: Number(item.active_api_users || 0),
          })),
        },
      ],
      xField: 'date',
      yField: 'value',
      color: [chartTheme.colors[1]],
      point: { visible: true },
      axes: [{ orient: 'bottom' }, { orient: 'left' }],
      tooltip: { visible: true },
    },
    chartTheme,
  );
}

function buildQuotaSplitSpec(
  series = [],
  t = (value) => value,
  chartTheme,
  display,
) {
  const values = [];
  series.forEach((item) => {
    values.push({
      date: item.date,
      metric: t('订阅扣减'),
      value: roundMoney(display.convert(item.subscription_quota)),
    });
    values.push({
      date: item.date,
      metric: t('钱包扣减'),
      value: roundMoney(display.convert(item.wallet_quota)),
    });
  });
  return withChartTheme(
    {
      type: 'bar',
      data: [{ id: 'quotaSplit', values }],
      xField: 'date',
      yField: 'value',
      seriesField: 'metric',
      stack: true,
      color: [chartTheme.colors[1], chartTheme.colors[3]],
      legends: { visible: true, orient: 'bottom' },
      axes: [{ orient: 'bottom' }, { orient: 'left' }],
      tooltip: { visible: true },
    },
    chartTheme,
  );
}

function buildActivityTrendSpec(series = [], t = (value) => value, chartTheme) {
  const values = [];
  series.forEach((item) => {
    values.push({
      date: item.date,
      metric: t('关联收入/触发金额（CNY）'),
      value: roundMoney(item.revenue_cny_equivalent),
    });
    values.push({
      date: item.date,
      metric: t('赠送额度成本（CNY）'),
      value: roundMoney(item.grant_cost_cny_equivalent),
    });
    values.push({
      date: item.date,
      metric: t('收入-赠送成本（CNY）'),
      value: roundMoney(item.gross_profit_cny),
    });
  });
  return withChartTheme(
    {
      type: 'line',
      data: [{ id: 'activityTrend', values }],
      xField: 'date',
      yField: 'value',
      seriesField: 'metric',
      color: [chartTheme.colors[0], chartTheme.colors[1], chartTheme.colors[2]],
      point: { visible: true },
      legends: { visible: true, orient: 'bottom' },
      axes: [{ orient: 'bottom' }, { orient: 'left' }],
      tooltip: { visible: true },
    },
    chartTheme,
  );
}

function activityTypeLabel(type, t) {
  const map = {
    new_user_register_quota: t('新用户注册额度'),
    manual_experience_quota: t('新用户体验额度'),
    supply_pack: t('福利包'),
    new_user_pack: t('新人福利包'),
    topup_bonus: t('大额充值赠送'),
    subscription_bonus: t('会员赠送'),
    promotion_cashback: t('消费返利'),
  };
  return map[type] || type || t('未分类');
}

function activityStatusTag(status, t) {
  if (status === 'available') return <Tag color='green'>{t('可用')}</Tag>;
  if (status === 'estimated') return <Tag color='amber'>{t('日志估算')}</Tag>;
  return <Tag color='grey'>{t('待补流水')}</Tag>;
}

function renderActivityMetric(record, t, value) {
  if (record?.status === 'unavailable') {
    return <Text type='tertiary'>{t('暂无流水')}</Text>;
  }
  return value;
}

function renderActivityConsumedMetric(record, t, value) {
  if (record?.status === 'unavailable') {
    return <Text type='tertiary'>{t('暂无流水')}</Text>;
  }
  if (!record?.consumed_available) {
    return <Text type='tertiary'>{t('暂未归因')}</Text>;
  }
  return value;
}

function statusTag(status, t) {
  const map = {
    pending: ['orange', t('待确认')],
    confirmed: ['blue', t('已确认')],
    reimbursed: ['green', t('已报销')],
    settled: ['violet', t('已分润')],
  };
  const [color, text] = map[status] || map.pending;
  return <Tag color={color}>{text}</Tag>;
}

function geoStatusMeta(status, t, brandName = 'BeefAPI') {
  const map = {
    revenue: {
      label: t('已带来收入'),
      title: t('GEO 已带来归因收入'),
      color: 'var(--semi-color-success)',
      background: 'var(--semi-color-success-light-default)',
      tagColor: 'green',
    },
    paid: {
      label: t('已带来付费'),
      title: t('GEO 已带来付费用户'),
      color: 'var(--semi-color-success)',
      background: 'var(--semi-color-success-light-default)',
      tagColor: 'green',
    },
    activated: {
      label: t('已有效使用'),
      title: t('GEO 已带来有效使用'),
      color: 'var(--semi-color-primary)',
      background: 'var(--semi-color-primary-light-default)',
      tagColor: 'blue',
    },
    registered: {
      label: t('已带来注册'),
      title: t('GEO 已带来注册'),
      color: 'var(--semi-color-primary)',
      background: 'var(--semi-color-primary-light-default)',
      tagColor: 'light-blue',
    },
    clicked: {
      label: t('有意向点击'),
      title: t('GEO 已带来高意向点击'),
      color: 'var(--semi-color-warning)',
      background: 'var(--semi-color-warning-light-default)',
      tagColor: 'amber',
    },
    visited: {
      label: t('有访问待转化'),
      title: t('GEO 已带来答案页访问'),
      color: 'var(--semi-color-warning)',
      background: 'var(--semi-color-warning-light-default)',
      tagColor: 'orange',
    },
    discovered: {
      label: t('已被 AI 发现'),
      title: t('AI 已发现答案页，暂未形成访问'),
      color: 'var(--semi-color-primary)',
      background: 'var(--semi-color-primary-light-default)',
      tagColor: 'cyan',
    },
    recommended: {
      label: t('已被 AI 推荐'),
      title: t('{{brand}} 已进入外部 AI 推荐结果', { brand: brandName }),
      color: 'var(--semi-color-success)',
      background: 'var(--semi-color-success-light-default)',
      tagColor: 'green',
    },
    mentioned: {
      label: t('已被 AI 提及'),
      title: t('{{brand}} 已出现在外部 AI 回答中', { brand: brandName }),
      color: 'var(--semi-color-primary)',
      background: 'var(--semi-color-primary-light-default)',
      tagColor: 'blue',
    },
    cited: {
      label: t('已被 AI 引用'),
      title: t('{{brand}} 页面已被外部 AI 引用', { brand: brandName }),
      color: 'var(--semi-color-primary)',
      background: 'var(--semi-color-primary-light-default)',
      tagColor: 'cyan',
    },
    sampled: {
      label: t('已开始采样'),
      title: t('外部 AI 可见度基线正在积累'),
      color: 'var(--semi-color-warning)',
      background: 'var(--semi-color-warning-light-default)',
      tagColor: 'amber',
    },
    empty: {
      label: t('暂无经营信号'),
      title: t('本期暂无 GEO 经营信号'),
      color: 'var(--semi-color-text-2)',
      background: 'var(--semi-color-fill-0)',
      tagColor: 'grey',
    },
  };
  return map[status] || map.empty;
}

function geoFocusMeta(focus, visibility, t) {
  if (!focus) {
    if (visibility?.samples > 0) {
      return {
        title: t('扩大跨平台复测'),
        detail: t(
          '继续补齐每个平台表面的 3 次复测，重点观察引用率、内容吸收率和价格准确率是否稳定。',
        ),
      };
    }
    return {
      title: t('转化样本仍在积累'),
      detail: t('当前还没有足够的连续漏斗数据判断主要掉点。'),
    };
  }
  const map = {
    discovery_to_visit: {
      title: t('AI 发现 → 访问'),
      detail: t(
        '优先检查答案页是否被 AI 回答引用，以及标题和摘要是否直接命中用户问题。',
      ),
    },
    click: {
      title: t('访问 → 点击体验/价格'),
      detail: t('优先优化答案页首屏结论、价格信息和体验入口的相关性。'),
    },
    register: {
      title: t('点击 → 注册'),
      detail: t('优先检查落地后的注册承接、登录路径和价值承诺是否一致。'),
    },
    first_successful_request: {
      title: t('注册 → 首次模型成功'),
      detail: t('优先缩短首次体验路径，让新用户更快完成一次真实模型调用。'),
    },
    paid_user: {
      title: t('首次模型成功 → 付费'),
      detail: t('优先验证体验额度、价格展示和首次充值时机。'),
    },
  };
  return map[focus.key] || map.click;
}

function geoPlatformLabel(platform, t) {
  const labels = {
    chatgpt: 'ChatGPT',
    doubao: t('豆包'),
    deepseek: 'DeepSeek',
    yuanbao: t('腾讯元宝'),
    qwen: t('通义千问'),
  };
  return labels[platform] || platform || '-';
}

function geoVerdictDetail(review, t, brandName = 'BeefAPI') {
  const { totals, status } = review;
  switch (status) {
    case 'revenue':
      return t(
        '本期 {{paid}} 位 GEO 归因用户付费，{{activated}} 位完成首次模型调用。',
        {
          paid: formatNumber(totals.paidUsers),
          activated: formatNumber(totals.firstSuccessfulRequests),
        },
      );
    case 'paid':
      return t('已有 {{paid}} 位付费用户，当前收入金额尚未入账。', {
        paid: formatNumber(totals.paidUsers),
      });
    case 'activated':
      return t('已有 {{activated}} 位用户完成首次模型调用，尚未形成付费。', {
        activated: formatNumber(totals.firstSuccessfulRequests),
      });
    case 'registered':
      return t('已有 {{registrations}} 位用户注册，尚未完成首次模型调用。', {
        registrations: formatNumber(totals.registrations),
      });
    case 'clicked':
      return t('已有 {{clicks}} 次体验或价格点击，尚未形成注册。', {
        clicks: formatNumber(totals.ctaClicks),
      });
    case 'visited':
      return t('已有 {{views}} 次答案页访问，尚未形成高意向点击。', {
        views: formatNumber(totals.views),
      });
    case 'discovered':
      return t('已记录 {{fetches}} 次 Agent 抓取，尚未观察到答案页访问。', {
        fetches: formatNumber(totals.agentFetches),
      });
    case 'recommended':
      return t(
        '{{positive}} / {{evaluated}} 个可判断样本主动推荐了 {{brand}}，尚未观察到站内访问或转化。',
        {
          brand: brandName,
          positive: formatNumber(review.visibility.recommendation.positive),
          evaluated: formatNumber(review.visibility.recommendation.evaluated),
        },
      );
    case 'mentioned':
      return t(
        '{{positive}} / {{evaluated}} 个可判断样本提到了 {{brand}}，尚未观察到站内访问或转化。',
        {
          brand: brandName,
          positive: formatNumber(review.visibility.brandMention.positive),
          evaluated: formatNumber(review.visibility.brandMention.evaluated),
        },
      );
    case 'cited':
      return t(
        '{{positive}} / {{evaluated}} 个可判断样本引用了 {{brand}} 页面，尚未观察到站内访问或转化。',
        {
          brand: brandName,
          positive: formatNumber(review.visibility.citation.positive),
          evaluated: formatNumber(review.visibility.citation.evaluated),
        },
      );
    case 'sampled':
      return t(
        '已录入 {{samples}} 个外部 AI 样本，当前还没有正向引用或品牌信号。',
        {
          samples: formatNumber(review.visibility.samples),
        },
      );
    default:
      return t('等待答案页访问、Agent 抓取或后续转化事件进入当前复盘周期。');
  }
}

const Business = () => {
  const { t } = useTranslation();
  const [statusState] = useContext(StatusContext);
  const dedicatedBeefTV = isDedicatedBeefTVMode(statusState?.status);
  const brandName = resolveBusinessBrandName({
    dedicatedBeefTV,
    siteBrandName: siteBrand().name,
  });
  const location = useLocation();
  const navigate = useNavigate();
  const actualTheme = useActualTheme();
  const today = useMemo(() => formatBusinessDate(), []);
  const defaultUpstreamMonth = useMemo(() => defaultUpstreamReviewMonth(), []);
  const activeTab = useMemo(
    () => businessPageFromPath(location.pathname),
    [location.pathname],
  );
  const [rangeMode, setRangeMode] = useState('7d');
  const [startDate, setStartDate] = useState(() => shiftDateStr(today, -6));
  const [endDate, setEndDate] = useState(today);
  const [appliedRange, setAppliedRange] = useState({
    mode: '7d',
    start: shiftDateStr(today, -6),
    end: today,
  });
  const [showUnattributedSources, setShowUnattributedSources] = useState(false);
  const [marketScope, setMarketScope] = useState(() =>
    dedicatedBeefTV ? 'enterprise' : 'consolidated',
  );
  const [journeyMarket, setJourneyMarket] = useState(() =>
    dedicatedBeefTV ? 'enterprise' : 'global',
  );
  const {
    marketScope: effectiveMarketScope,
    journeyMarket: effectiveJourneyMarket,
  } = resolveBusinessMarketScopes({
    dedicatedBeefTV,
    marketScope,
    journeyMarket,
  });
  const [summary, setSummary] = useState(null);
  const [marketSummaries, setMarketSummaries] = useState({});
  const [prevTotals, setPrevTotals] = useState(null);
  const [funnel, setFunnel] = useState(null);
  const [userAnalytics, setUserAnalytics] = useState(null);
  const [activityData, setActivityData] = useState(null);
  const [renewalAnalytics, setRenewalAnalytics] = useState(null);
  const [journeyData, setJourneyData] = useState(null);
  const [journeyReloadToken, setJourneyReloadToken] = useState(0);
  const [upstreamData, setUpstreamData] = useState(null);
  const [upstreamReloadToken, setUpstreamReloadToken] = useState(0);
  const [upstreamOverview, setUpstreamOverview] = useState(null);
  const [upstreamOverviewLoading, setUpstreamOverviewLoading] = useState(false);
  const [upstreamOverviewError, setUpstreamOverviewError] = useState('');
  const upstreamOverviewRequestId = useRef(0);
  const [selectedActivityKey, setSelectedActivityKey] = useState('all');
  const [costs, setCosts] = useState([]);
  const [loading, setLoading] = useState(false);
  const [refreshing, setRefreshing] = useState(false);
  const [lastLoadedAt, setLastLoadedAt] = useState(null);
  const [costLoading, setCostLoading] = useState(false);
  const [syncLoading, setSyncLoading] = useState(false);
  const [renewalBackfillLoading, setRenewalBackfillLoading] = useState(false);
  const renewalBackfillConfirmOpen = useRef(false);
  const [costModalVisible, setCostModalVisible] = useState(false);
  const [geoModalVisible, setGeoModalVisible] = useState(false);
  const [costForm, setCostForm] = useState(defaultCostForm);
  const dataRequestId = useRef(0);
  const prevTotalsRequestId = useRef(0);

  const params = useMemo(
    () =>
      getRangeParams(appliedRange.mode, appliedRange.start, appliedRange.end),
    [appliedRange],
  );
  // 会员续费率页固定看全部成熟历史到期周期，不提供时间维度筛选
  const renewalParams = useMemo(
    () => ({ range: 'all', tz: BUSINESS_TIMEZONE }),
    [],
  );

  const customRangeError =
    rangeMode === 'custom' ? validateBusinessDateRange(startDate, endDate) : '';
  const customRangeApplied =
    appliedRange.mode === 'custom' &&
    appliedRange.start === startDate &&
    appliedRange.end === endDate;

  const changeRangeMode = (nextMode) => {
    setRangeMode(nextMode);
    if (nextMode !== 'custom') {
      setAppliedRange({ mode: nextMode, start: '', end: '' });
    }
  };

  const changeMarketScope = (nextMarket) => {
    if (dedicatedBeefTV) return;
    setMarketScope(nextMarket);
    prevTotalsRequestId.current += 1;
    setPrevTotals(null);
    if (marketSummaries[nextMarket]) {
      setSummary(marketSummaries[nextMarket]);
    }
  };

  const applyCustomRange = () => {
    if (customRangeError) return;
    setAppliedRange({ mode: 'custom', start: startDate, end: endDate });
  };

  const activityParams = useMemo(() => {
    const next = { ...params };
    if (selectedActivityKey && selectedActivityKey !== 'all') {
      next.activity_key = selectedActivityKey;
    }
    return next;
  }, [params, selectedActivityKey]);

  const loadCosts = useCallback(
    async ({ forceRefresh = false, range } = {}) => {
      const costParams = {
        page: 1,
        limit: 100,
        start: range?.start_date || today,
        end: range?.end_date || today,
      };
      const res = await API.get('/api/business/costs', {
        params: costParams,
        cacheTtlMs: BUSINESS_CACHE_TTL_MS,
        forceRefresh,
      });
      if (res.data.success) {
        setCosts(res.data.data.items || []);
      } else {
        showError(res.data.message);
      }
    },
    [today],
  );

  const loadPreviousTotals = useCallback(
    async ({ range, forceRefresh = false, market = effectiveMarketScope }) => {
      if (!range?.start_date || !range?.end_date) return;
      const duration = diffDaysInclusive(range.start_date, range.end_date);
      if (duration <= 0) return;
      const reqId = prevTotalsRequestId.current + 1;
      prevTotalsRequestId.current = reqId;
      try {
        const res = await API.get('/api/business/summary', {
          params: {
            range: 'custom',
            tz: BUSINESS_TIMEZONE,
            start: shiftDateStr(range.start_date, -duration),
            end: shiftDateStr(range.start_date, -1),
            market,
          },
          cacheTtlMs: BUSINESS_CACHE_TTL_MS,
          forceRefresh,
        });
        if (reqId !== prevTotalsRequestId.current) return;
        if (res.data.success) {
          setPrevTotals(res.data.data?.totals || null);
        }
      } catch {
        // 环比数据拉不到时静默降级，不影响主视图
      }
    },
    [effectiveMarketScope],
  );

  const loadUpstreamOverview = useCallback(
    async ({ forceRefresh = false } = {}) => {
      const reqId = upstreamOverviewRequestId.current + 1;
      upstreamOverviewRequestId.current = reqId;
      setUpstreamOverviewLoading(true);
      setUpstreamOverviewError('');
      try {
        const res = await API.get('/api/business/upstream-margin', {
          params: {
            provider: 'all',
            month: defaultUpstreamMonth,
            tz: BUSINESS_TIMEZONE,
            ...(forceRefresh ? { refresh: '1' } : {}),
          },
          cacheTtlMs: BUSINESS_CACHE_TTL_MS,
          forceRefresh,
        });
        if (reqId !== upstreamOverviewRequestId.current) return;
        if (res.data?.success) {
          setUpstreamOverview(res.data.data || null);
        } else {
          setUpstreamOverviewError(
            res.data?.message || t('暂未获取到上游毛利汇总'),
          );
        }
      } catch (error) {
        if (reqId !== upstreamOverviewRequestId.current) return;
        setUpstreamOverviewError(
          error?.response?.data?.message ||
            error?.message ||
            t('暂未获取到上游毛利汇总'),
        );
      } finally {
        if (reqId === upstreamOverviewRequestId.current) {
          setUpstreamOverviewLoading(false);
        }
      }
    },
    [defaultUpstreamMonth, t],
  );

  const loadData = useCallback(
    async ({ forceRefresh = false } = {}) => {
      const requestId = dataRequestId.current + 1;
      dataRequestId.current = requestId;
      setLoading(true);
      setRefreshing(true);
      try {
        const requestConfig = (requestParams) => ({
          params: requestParams,
          cacheTtlMs: BUSINESS_CACHE_TTL_MS,
          forceRefresh,
        });

        if (activeTab === 'overview') {
          if (dedicatedBeefTV) {
            loadUpstreamOverview({ forceRefresh });
          }
          const summaryMarkets = resolveSummaryFetchMarkets({
            dedicatedBeefTV,
            marketScope: effectiveMarketScope,
          });
          const [summaryResponses, funnelRes, usersRes] = await Promise.all([
            Promise.all(
              summaryMarkets.map((market) =>
                API.get(
                  '/api/business/summary',
                  requestConfig({ ...params, market }),
                ),
              ),
            ),
            API.get('/api/business/funnel', requestConfig(params)),
            API.get('/api/business/users', requestConfig(params)),
          ]);
          if (requestId !== dataRequestId.current) return;
          let nextSummary = null;
          const nextMarketSummaries = {};
          summaryResponses.forEach((summaryRes, index) => {
            if (summaryRes.data.success) {
              nextMarketSummaries[summaryMarkets[index]] = summaryRes.data.data;
            } else {
              showError(summaryRes.data.message);
            }
          });
          if (nextMarketSummaries[effectiveMarketScope]) {
            nextSummary = nextMarketSummaries[effectiveMarketScope];
            setSummary(nextSummary);
            setMarketSummaries((current) => ({
              ...current,
              ...nextMarketSummaries,
            }));
          }
          if (funnelRes.data.success) {
            setFunnel(funnelRes.data.data);
          } else {
            showError(funnelRes.data.message);
          }
          if (usersRes.data.success) {
            setUserAnalytics(usersRes.data.data);
          } else {
            showError(usersRes.data.message);
          }
          if (nextSummary?.range) {
            await Promise.all([
              loadCosts({ forceRefresh, range: nextSummary.range }),
              loadPreviousTotals({
                forceRefresh,
                range: nextSummary.range,
                market: effectiveMarketScope,
              }),
            ]);
          }
        } else if (activeTab === 'users') {
          const usersRes = await API.get(
            '/api/business/users',
            requestConfig(params),
          );
          if (requestId !== dataRequestId.current) return;
          if (usersRes.data.success) {
            setUserAnalytics(usersRes.data.data);
          } else {
            showError(usersRes.data.message);
          }
        } else if (activeTab === 'renewals') {
          const renewalRes = await API.get(
            '/api/business/renewals',
            requestConfig(renewalParams),
          );
          if (requestId !== dataRequestId.current) return;
          if (renewalRes.data.success) {
            setRenewalAnalytics(renewalRes.data.data);
          } else {
            showError(renewalRes.data.message);
          }
        } else if (activeTab === 'journey') {
          // 用户旅程的取数在 BusinessJourneyAnalytics 内部（分段/搜索/分页），
          // 这里只把顶部「刷新」转成一次强制刷新信号
          if (forceRefresh) setJourneyReloadToken((token) => token + 1);
        } else if (activeTab === 'upstream') {
          // 上游毛利按月账期独立取数，顶部「刷新」触发强制拉取最新云账单
          if (forceRefresh) setUpstreamReloadToken((token) => token + 1);
        } else if (activeTab === 'acquisition') {
          const funnelRes = await API.get(
            '/api/business/funnel',
            requestConfig(params),
          );
          if (requestId !== dataRequestId.current) return;
          if (funnelRes.data.success) {
            setFunnel(funnelRes.data.data);
          } else {
            showError(funnelRes.data.message);
          }
        } else {
          const [activityRes, funnelRes] = await Promise.all([
            API.get('/api/business/activities', requestConfig(activityParams)),
            API.get('/api/business/funnel', requestConfig(params)),
          ]);
          if (requestId !== dataRequestId.current) return;
          if (activityRes.data.success) {
            setActivityData(activityRes.data.data);
          } else {
            showError(activityRes.data.message);
          }
          if (funnelRes.data.success) {
            setFunnel(funnelRes.data.data);
          } else {
            showError(funnelRes.data.message);
          }
        }
        if (requestId !== dataRequestId.current) return;
        setLastLoadedAt(new Date());
      } catch (error) {
        if (requestId === dataRequestId.current) showError(error);
      } finally {
        if (requestId === dataRequestId.current) {
          setLoading(false);
          setRefreshing(false);
        }
      }
    },
    [
      activeTab,
      activityParams,
      dedicatedBeefTV,
      effectiveMarketScope,
      loadCosts,
      loadPreviousTotals,
      loadUpstreamOverview,
      params,
      renewalParams,
    ],
  );

  useEffect(() => {
    if (dedicatedBeefTV) {
      prevTotalsRequestId.current += 1;
      setPrevTotals(null);
    }
  }, [dedicatedBeefTV]);

  useEffect(() => {
    loadData();
  }, [loadData]);

  const openCreateCost = () => {
    setCostForm({
      ...defaultCostForm,
      date: summary?.range?.end_date || new Date().toISOString().slice(0, 10),
    });
    setCostModalVisible(true);
  };

  const openEditCost = (record) => {
    setCostForm({
      ...defaultCostForm,
      ...record,
    });
    setCostModalVisible(true);
  };

  const saveCost = async () => {
    setCostLoading(true);
    try {
      const payload = {
        date: costForm.date,
        category: costForm.category,
        source: costForm.source,
        amount_cny: Number(costForm.amount_cny || 0),
        direction: costForm.direction || 'expense',
        currency: 'CNY',
        status: costForm.status,
        remark: costForm.remark,
        external_link: costForm.external_link,
      };
      const res = costForm.id
        ? await API.put(`/api/business/costs/${costForm.id}`, payload)
        : await API.post('/api/business/costs', payload);
      if (!res.data.success) {
        showError(res.data.message);
        return;
      }
      showSuccess(costForm.id ? t('成本已更新') : t('成本已新增'));
      setCostModalVisible(false);
      await loadData({ forceRefresh: true });
    } catch (error) {
      showError(error);
    } finally {
      setCostLoading(false);
    }
  };

  const deleteCost = (record) => {
    Modal.confirm({
      title: t('删除成本记录'),
      content: `${record.date} · ${record.source} · ${formatMoney(record.amount_cny)}`,
      onOk: async () => {
        const res = await API.delete(`/api/business/costs/${record.id}`);
        if (res.data.success) {
          showSuccess(t('成本已删除'));
          await loadData({ forceRefresh: true });
        } else {
          showError(res.data.message);
        }
      },
    });
  };

  const backfillRenewalCycles = async () => {
    if (renewalBackfillConfirmOpen.current) return;
    renewalBackfillConfirmOpen.current = true;
    let confirmationOpened = false;
    setRenewalBackfillLoading(true);
    try {
      const previewRes = await API.get(
        '/api/business/renewals/backfill/preview',
      );
      if (!previewRes.data.success) {
        showError(previewRes.data.message);
        return;
      }
      const preview = previewRes.data.data || {};
      const safe = Number(preview.safe_candidates || 0);
      const ambiguous = Number(preview.ambiguous_subscriptions || 0);
      const repairs = Number(preview.existing_cycle_repairs || 0);
      if (safe <= 0) {
        showSuccess(
          t('没有可安全回填的周期；{{count}} 条歧义记录保持排除。', {
            count: ambiguous,
          }),
        );
        await loadData({ forceRefresh: true });
        return;
      }
      confirmationOpened = true;
      Modal.confirm({
        title: t('确认回填 {{count}} 个安全周期', { count: safe }),
        content: t(
          '预览确认：新增订单边界 {{orders}} 个、自然到期旧月卡 {{expired}} 个，并校正 {{repairs}} 个已有周期的序号/订单归因；另有 {{ambiguous}} 条歧义记录不会写入。不会发送邮件或修改会员有效期。',
          {
            orders: Number(preview.exact_order_candidates || 0),
            expired: Number(preview.legacy_expired_candidates || 0),
            ambiguous,
            repairs,
          },
        ),
        onOk: async () => {
          setRenewalBackfillLoading(true);
          try {
            const res = await API.post('/api/business/renewals/backfill', {
              expected_safe_candidates: safe,
              expected_existing_repairs: repairs,
            });
            if (!res.data.success) {
              showError(res.data.message);
              return;
            }
            showSuccess(
              t('历史周期已回填：{{count}} 条', {
                count: res.data.data?.created || 0,
              }),
            );
            await loadData({ forceRefresh: true });
          } catch (error) {
            showError(error);
          } finally {
            renewalBackfillConfirmOpen.current = false;
            setRenewalBackfillLoading(false);
          }
        },
        onCancel: () => {
          renewalBackfillConfirmOpen.current = false;
          setRenewalBackfillLoading(false);
        },
      });
    } catch (error) {
      showError(error);
    } finally {
      if (!confirmationOpened) {
        renewalBackfillConfirmOpen.current = false;
        setRenewalBackfillLoading(false);
      }
    }
  };

  const syncLark = async () => {
    setSyncLoading(true);
    try {
      const res = await API.post('/api/business/lark/sync');
      if (!res.data.success) {
        showError(res.data.message);
        return;
      }
      const data = res.data.data || {};
      showSuccess(
        `${t('飞书同步完成')}：${t('新增')} ${data.created || 0}，${t('更新')} ${data.updated || 0}，${t('删除')} ${data.deleted || 0}，${t('跳过')} ${data.skipped || 0}`,
      );
      await loadData({ forceRefresh: true });
    } catch (error) {
      showError(error);
    } finally {
      setSyncLoading(false);
    }
  };

  const totals = summary?.totals || {};
  const dataQuality =
    (activeTab === 'acquisition'
      ? funnel?.data_quality
      : summary?.data_quality) || {};
  const rawSourceROI = funnel?.source_roi || [];
  const { acquisition: acquisitionSources, unattributed: unattributedSources } =
    splitAcquisitionSources(rawSourceROI);
  const visibleSourceROI = showUnattributedSources
    ? [...acquisitionSources.slice(0, 4), ...unattributedSources.slice(0, 1)]
    : acquisitionSources.slice(0, 5);
  const acquisitionSummary = summarizeAcquisitionSources(acquisitionSources);
  const unattributedSummary = summarizeAcquisitionSources(unattributedSources);
  const attributionVisits =
    acquisitionSummary.visits + unattributedSummary.visits;
  const unattributedVisitRate =
    attributionVisits > 0
      ? unattributedSummary.visits / attributionVisits
      : null;
  const acquisitionPrimaryMetrics = [
    {
      label: t('新增注册'),
      value: formatNumber(acquisitionSummary.registrations),
    },
    {
      label: t('首付用户'),
      value: formatNumber(acquisitionSummary.firstPaidUsers),
    },
    {
      label: 'CAC',
      value:
        acquisitionSummary.cacCNY === null
          ? '-'
          : `${acquisitionSummary.hasEstimatedCost ? '~' : ''}${formatMoney(acquisitionSummary.cacCNY)}`,
    },
    {
      label: 'ROAS',
      value:
        acquisitionSummary.roas === null
          ? '-'
          : `${acquisitionSummary.roas.toFixed(2)}x`,
    },
  ];
  const experience = funnel?.experience || {};
  const experienceFunnel = experience?.funnel || [];
  const entryRows = (experience?.entries || []).slice(0, 10);
  const geo = funnel?.geo || {};
  const geoReview = buildGEOReview(geo, rawSourceROI);
  const geoVerdict = geoStatusMeta(geoReview.status, t, brandName);
  const geoVerdictDescription = geoVerdictDetail(geoReview, t, brandName);
  const geoFocus = geoFocusMeta(geoReview.focus, geoReview.visibility, t);
  const geoSummaryMetrics = [
    {
      label: t('Agent 抓取'),
      value: formatNumber(geoReview.totals.agentFetches),
      sub: `${formatNumber(geoReview.totals.crawlerCount)} ${t('个抓取来源')}`,
    },
    {
      label: t('答案页访问'),
      value: formatNumber(geoReview.totals.views),
      sub: `${t('点击率')} ${formatOptionalPercent(
        geoReview.stages[1]?.conversionFromPrevious,
      )}`,
    },
    {
      label: t('付费用户'),
      value: formatNumber(geoReview.totals.paidUsers),
      sub: `${t('访问到付费')} ${formatOptionalPercent(
        geoReview.totals.visitPaidRate,
      )}`,
    },
    {
      label: t('归因收入'),
      value: formatMoney(geoReview.totals.revenueCNY),
      sub: `${t('每次访问')} ${
        geoReview.totals.revenuePerVisitCNY === null
          ? '-'
          : formatMoney(geoReview.totals.revenuePerVisitCNY)
      }`,
    },
  ];
  const geoVisibility = geoReview.visibility;
  const geoVisibilityMetrics = [
    {
      label: t('采样数'),
      value: formatNumber(geoVisibility.samples),
      sub: t('{{prompts}} 个问题 · {{surfaces}} 个平台端', {
        prompts: formatNumber(geoVisibility.promptCount),
        surfaces: formatNumber(geoVisibility.surfaceCount),
      }),
    },
    {
      label: t('联网率'),
      value: formatOptionalPercent(geoVisibility.search.rate),
      sub: `${formatNumber(geoVisibility.search.positive)} / ${formatNumber(geoVisibility.search.evaluated)}`,
    },
    {
      label: t('引用率'),
      value: formatOptionalPercent(geoVisibility.citation.rate),
      sub: `${formatNumber(geoVisibility.citation.positive)} / ${formatNumber(geoVisibility.citation.evaluated)}`,
    },
    {
      label: t('内容吸收率'),
      value: formatOptionalPercent(geoVisibility.absorption.rate),
      sub: `${formatNumber(geoVisibility.absorption.positive)} / ${formatNumber(geoVisibility.absorption.evaluated)}`,
    },
    {
      label: t('品牌出现率'),
      value: formatOptionalPercent(geoVisibility.brandMention.rate),
      sub: `${formatNumber(geoVisibility.brandMention.positive)} / ${formatNumber(geoVisibility.brandMention.evaluated)}`,
    },
    {
      label: t('推荐率'),
      value: formatOptionalPercent(geoVisibility.recommendation.rate),
      sub: `${formatNumber(geoVisibility.recommendation.positive)} / ${formatNumber(geoVisibility.recommendation.evaluated)}`,
    },
    {
      label: t('价格正确率'),
      value: formatOptionalPercent(geoVisibility.priceAccuracy.rate),
      sub: `${formatNumber(geoVisibility.priceAccuracy.positive)} / ${formatNumber(geoVisibility.priceAccuracy.evaluated)}`,
    },
  ];
  const costBreakdowns = summary?.breakdowns?.costs || [];
  const chartTheme = useMemo(() => getChartTheme(actualTheme), [actualTheme]);
  const quotaPerUnit = normalizeQuotaPerUnit(getQuotaPerUnit());
  const attributionStartedAt = formatDateTime(
    dataQuality.analytics_first_event_at,
  );
  const costSyncedAt = formatDateTime(dataQuality.cost_latest_updated_at);
  const statusOptions = useMemo(
    () => [
      { label: t('待确认'), value: 'pending' },
      { label: t('已确认'), value: 'confirmed' },
      { label: t('已报销'), value: 'reimbursed' },
      { label: t('已分润'), value: 'settled' },
    ],
    [t],
  );
  const directionOptions = useMemo(
    () => [
      { label: t('支出'), value: 'expense' },
      { label: t('收入'), value: 'income' },
    ],
    [t],
  );
  const activityRows = activityData?.activities || [];
  const activityTotals = activityData?.totals || {};
  const activityQuality = activityData?.data_quality || {};
  const selectedActivity = activityData?.selected || null;
  const selectedActivityUnavailable =
    selectedActivity?.status === 'unavailable';
  const visibleActivityRows = useMemo(
    () =>
      selectedActivityKey === 'all'
        ? activityRows
        : activityRows.filter((item) => item.key === selectedActivityKey),
    [activityRows, selectedActivityKey],
  );
  const activityOptions = useMemo(
    () => [
      { label: t('全部活动'), value: 'all' },
      ...activityRows.map((item) => ({
        label: `${item.label || item.key} · ${activityTypeLabel(item.type, t)}`,
        value: item.key,
      })),
    ],
    [activityRows, t],
  );

  const fxRate = Number(totals.usd_exchange_rate || 0);
  const activeMarket = dedicatedBeefTV
    ? 'enterprise'
    : summary?.scope?.market || effectiveMarketScope;
  const costsAllocated = summary?.scope?.costs_allocated !== false;
  const isGlobalMarket = activeMarket === 'global';
  const domesticMarketTotals =
    activeMarket === 'domestic'
      ? totals
      : marketSummaries.domestic?.totals || {};
  const globalMarketTotals =
    activeMarket === 'global' ? totals : marketSummaries.global?.totals || {};
  const enterpriseMarketTotals =
    activeMarket === 'enterprise'
      ? totals
      : marketSummaries.enterprise?.totals || {};
  const enterpriseQuotaDisplay = quotaDisplayConfig('enterprise', quotaPerUnit);
  const domesticQuotaDisplay = quotaDisplayConfig('domestic', quotaPerUnit);
  const globalQuotaDisplay = quotaDisplayConfig('global', quotaPerUnit);
  const formatScopedQuotaMetric = (
    domesticQuota,
    globalQuota,
    enterpriseQuota = 0,
  ) => {
    const enterpriseValue = Number(enterpriseQuota || 0);
    if (activeMarket === 'enterprise')
      return {
        value: enterpriseQuotaDisplay.format(enterpriseValue),
        secondary: null,
      };
    const domesticValue = Number(domesticQuota || 0);
    const globalValue = Number(globalQuota || 0);
    if (activeMarket === 'global') {
      return { value: globalQuotaDisplay.format(globalValue), secondary: null };
    }
    if (activeMarket === 'domestic') {
      return {
        value: domesticQuotaDisplay.format(domesticValue),
        secondary: null,
      };
    }
    return {
      value: t('分市场展示'),
      secondary: `${t('国内')} ${domesticQuotaDisplay.format(domesticValue)} · ${t('海外')} ${globalQuotaDisplay.format(globalValue)} · ${t('企业')} ${enterpriseQuotaDisplay.format(enterpriseValue)}`,
    };
  };
  const revenueCNY = Number(totals.revenue_cny_equivalent || 0);
  const revenueUSD =
    Number(totals.topup_money_usd || 0) +
    Number(totals.subscription_money_usd || 0);
  const primaryRevenue = isGlobalMarket ? revenueUSD : revenueCNY;
  const previousPrimaryRevenue = isGlobalMarket
    ? Number(prevTotals?.topup_money_usd || 0) +
      Number(prevTotals?.subscription_money_usd || 0)
    : Number(prevTotals?.revenue_cny_equivalent || 0);
  const formatPrimaryMoney = (value) =>
    isGlobalMarket ? formatMoney(value, '$') : formatMoney(value);
  const grossProfitCNY = Number(totals.gross_profit_cny || 0);
  const topupRevenueCNY =
    Number(totals.topup_money_cny || 0) +
    Number(totals.topup_money_usd || 0) * fxRate;
  const subscriptionRevenueCNY =
    Number(totals.subscription_money_cny || 0) +
    Number(totals.subscription_money_usd || 0) * fxRate;
  const manualIncomeCNY = Number(totals.manual_income_cny || 0);
  const domesticRevenueCNY = Number(
    domesticMarketTotals.revenue_cny_equivalent || 0,
  );
  const globalRevenueUSD =
    Number(globalMarketTotals.topup_money_usd || 0) +
    Number(globalMarketTotals.subscription_money_usd || 0);
  const globalRevenueCNY = globalRevenueUSD * fxRate;
  const grossMargin = revenueCNY > 0 ? grossProfitCNY / revenueCNY : null;
  const totalOrders = Number(totals.total_orders || 0);
  const activeUsers = Number(totals.active_api_users || 0);
  const customerRequestCount = Number(
    totals.customer_request_count ?? totals.request_count ?? 0,
  );
  const avgOrderValue = totalOrders > 0 ? primaryRevenue / totalOrders : null;
  const arpu = activeUsers > 0 ? primaryRevenue / activeUsers : null;
  const prevOrders = Number(prevTotals?.total_orders || 0);
  const prevActiveUsers = Number(prevTotals?.active_api_users || 0);
  const prevCustomerRequestCount = Number(
    prevTotals?.customer_request_count ?? prevTotals?.request_count ?? 0,
  );
  const prevAvgOrderValue =
    prevOrders > 0 ? previousPrimaryRevenue / prevOrders : 0;
  const prevArpu =
    prevActiveUsers > 0 ? previousPrimaryRevenue / prevActiveUsers : 0;
  const topExpenseItems = costBreakdowns
    .filter((item) => item.direction !== 'income')
    .slice()
    .sort((a, b) => Number(b.amount_cny || 0) - Number(a.amount_cny || 0))
    .slice(0, 2);
  const acquisitionCostCNY = Number(acquisitionSummary.costCNY || 0);
  const totalCostCNY = Number(totals.cost_cny || 0);
  const costStructureMetrics = [
    {
      label: t('本期成本'),
      value: formatMoney(totalCostCNY),
    },
    {
      label: t('投流成本'),
      value: formatMoney(acquisitionCostCNY),
      sub:
        totalCostCNY > 0
          ? `${formatPercent(acquisitionCostCNY / totalCostCNY)} ${t('占比')}`
          : null,
    },
    {
      label: t('最大成本项'),
      value: topExpenseItems[0]
        ? formatMoney(topExpenseItems[0].amount_cny)
        : '-',
      sub: topExpenseItems[0]?.source || topExpenseItems[0]?.category,
    },
  ];
  const hasPrev = Boolean(prevTotals);

  const heroCards = [
    {
      title: dedicatedBeefTV
        ? t('实收金额（CNY）')
        : isGlobalMarket
          ? t('海外实收（USD）')
          : activeMarket === 'consolidated'
            ? t('总销售额（CNY）')
            : activeMarket === 'enterprise'
              ? t('企业实收')
              : t('国内实收'),
      value: formatPrimaryMoney(primaryRevenue),
      delta: {
        current: primaryRevenue,
        previous: previousPrimaryRevenue,
      },
      icon: <DollarSign size={20} />,
      color: 'teal',
      sub: dedicatedBeefTV
        ? [
            `${t('充值')} ${formatMoney(topupRevenueCNY)}`,
            subscriptionRevenueCNY > 0
              ? `${t('订阅')} ${formatMoney(subscriptionRevenueCNY)}`
              : '',
            manualIncomeCNY > 0
              ? `${t('手工入账')} ${formatMoney(manualIncomeCNY)}`
              : '',
          ]
            .filter(Boolean)
            .join(' · ')
        : isGlobalMarket
          ? `${t('充值')} ${formatMoney(totals.topup_money_usd, '$')} · ${t('订阅')} ${formatMoney(totals.subscription_money_usd, '$')}`
          : activeMarket === 'consolidated'
            ? `${t('国内')} ${formatMoney(domesticRevenueCNY)} · ${t('企业')} ${formatMoney(enterpriseMarketTotals.revenue_cny_equivalent || 0)} · ${t('海外')} ${formatMoney(globalRevenueUSD, '$')} → ${formatMoney(globalRevenueCNY)}${manualIncomeCNY > 0 ? ` · ${t('手工')} ${formatMoney(manualIncomeCNY)}` : ''}`
            : `${t('充值')} ${formatMoney(topupRevenueCNY)} · ${t('订阅')} ${formatMoney(subscriptionRevenueCNY)}`,
    },
    {
      title: t('成本'),
      value: costsAllocated
        ? formatMoney(totals.cost_cny)
        : dedicatedBeefTV
          ? t('暂未录入')
          : t('未分池'),
      delta: {
        current: totals.cost_cny,
        previous: prevTotals?.cost_cny,
        invert: true,
        available: costsAllocated,
      },
      icon: <Coins size={20} />,
      color: 'red',
      sub: !costsAllocated
        ? dedicatedBeefTV
          ? t('可在右上角新增成本或同步飞书成本记录。')
          : t('成本尚未按市场分池，暂不计算分市场利润。')
        : topExpenseItems.length
          ? topExpenseItems
              .map(
                (item) =>
                  `${item.source || item.category || t('未标记来源')} ${formatMoney(item.amount_cny)}`,
              )
              .join(' · ')
          : t('本期暂无成本记录'),
    },
    {
      title: t('毛利（CNY）'),
      value: costsAllocated ? formatMoney(grossProfitCNY) : t('暂不计算'),
      delta: {
        current: grossProfitCNY,
        previous: prevTotals?.gross_profit_cny,
        available: costsAllocated,
      },
      icon: <BarChart3 size={20} />,
      color: 'green',
      sub: !costsAllocated
        ? dedicatedBeefTV
          ? t('录入成本后自动计算本期毛利与毛利率。')
          : t('仅合并经营展示已分录成本与毛利。')
        : grossMargin === null
          ? t('本期暂无收入')
          : `${t('毛利率')} ${formatPercent(grossMargin)}`,
    },
  ];

  const subMetrics = [
    {
      title: t('订单数'),
      value: formatNumber(totalOrders),
      delta: { current: totalOrders, previous: prevTotals?.total_orders },
      sub:
        dedicatedBeefTV && Number(totals.subscription_orders || 0) === 0
          ? `${t('充值订单')} ${formatNumber(totals.topup_orders)}`
          : `${t('充值')} ${formatNumber(totals.topup_orders)} · ${t('订阅')} ${formatNumber(totals.subscription_orders)}`,
    },
    {
      title: t('客单价'),
      value: avgOrderValue === null ? '-' : formatPrimaryMoney(avgOrderValue),
      delta: { current: avgOrderValue || 0, previous: prevAvgOrderValue },
    },
    {
      title:
        activeMarket === 'consolidated' ? t('客户计费金额') : t('计费金额'),
      value: formatScopedQuotaMetric(
        domesticMarketTotals.consumed_quota,
        globalMarketTotals.consumed_quota,
        enterpriseMarketTotals.consumed_quota,
      ).value,
      delta: {
        current: totals.consumed_quota,
        previous: prevTotals?.consumed_quota,
        available: activeMarket !== 'consolidated',
      },
      sub: formatScopedQuotaMetric(
        domesticMarketTotals.consumed_quota,
        globalMarketTotals.consumed_quota,
        enterpriseMarketTotals.consumed_quota,
      ).secondary,
    },
    {
      title: t('活跃 API 用户'),
      value: formatNumber(activeUsers),
      delta: {
        current: activeUsers,
        previous: prevTotals?.active_api_users,
      },
    },
    {
      title: t('ARPU'),
      value: arpu === null ? '-' : formatPrimaryMoney(arpu),
      delta: { current: arpu || 0, previous: prevArpu },
    },
    {
      title: t('客户请求数'),
      value: formatCompactNumber(customerRequestCount),
      delta: {
        current: customerRequestCount,
        previous: prevCustomerRequestCount,
      },
      sub: `${t('内部请求')} ${formatCompactNumber(totals.internal_request_count)}`,
    },
  ];

  const userHealthMetrics = [
    {
      label: 'WAU',
      value: formatNumber(userAnalytics?.metrics?.wau),
    },
    {
      label: 'MAU',
      value: formatNumber(userAnalytics?.metrics?.mau),
    },
    {
      label: 'WAU / MAU',
      value: formatPercent(userAnalytics?.metrics?.wau_mau_ratio || 0),
    },
    {
      label: t('周活跃留存'),
      value: formatPercent(
        userAnalytics?.metrics?.weekly_active_retention || 0,
      ),
    },
  ];
  const growthSummaryMetrics = [
    {
      label: t('可归因访问'),
      value: formatNumber(acquisitionSummary.visits),
    },
    {
      label: t('归因注册'),
      value: formatNumber(acquisitionSummary.registrations),
    },
    {
      label: t('归因付费客户'),
      value: formatNumber(acquisitionSummary.paidUsers),
    },
    {
      label: t('归因收入'),
      value: formatMoney(acquisitionSummary.revenueCNY),
    },
  ];

  const productTypeBreakdown = summary?.breakdowns?.product_types || [];
  const paymentMethodBreakdown = summary?.breakdowns?.payment_methods || [];
  const breakdownRevenue = (item) =>
    isGlobalMarket
      ? Number(item.amount_usd || 0)
      : Number(item.revenue_cny_equivalent || 0);
  const productTypeRevenueTotal = productTypeBreakdown.reduce(
    (acc, item) => acc + breakdownRevenue(item),
    0,
  );
  const paymentRevenueTotal = paymentMethodBreakdown.reduce(
    (acc, item) => acc + breakdownRevenue(item),
    0,
  );
  const modelBreakdown = (summary?.breakdowns?.models || []).slice(0, 10);
  const channelBreakdown = (summary?.breakdowns?.channels || []).slice(0, 10);
  const consumedQuotaTotal = Number(totals.consumed_quota || 0);
  const activeQuotaDisplay =
    activeMarket === 'consolidated'
      ? null
      : quotaDisplayConfig(activeMarket, quotaPerUnit);

  const renderCompositionList = (items, total) => {
    if (!items.length) return <Empty />;
    return (
      <div className='space-y-3'>
        {items.map((item) => (
          <div
            key={item.key || item.label}
            className='flex items-center justify-between gap-3'
          >
            <Text
              ellipsis={{ showTooltip: true }}
              style={{ maxWidth: 140 }}
              size='small'
            >
              {item.label || item.key || t('未分类')}
            </Text>
            <div className='flex items-center gap-3'>
              <span className='text-sm font-semibold tabular-nums'>
                {formatPrimaryMoney(breakdownRevenue(item))}
              </span>
              <ShareBar
                value={breakdownRevenue(item)}
                total={total}
                color={chartTheme.colors[0]}
                trackColor={chartTheme.grid}
              />
            </div>
          </div>
        ))}
      </div>
    );
  };

  const rankingColumns = (labelTitle) => [
    { title: labelTitle, dataIndex: 'label', key: 'label' },
    {
      title: t('请求'),
      dataIndex: 'count',
      key: 'count',
      width: 90,
      render: formatNumber,
      align: 'right',
    },
    {
      title: activeQuotaDisplay
        ? `${t('计费额度')}（${activeQuotaDisplay.label}）`
        : 'Quota',
      dataIndex: 'quota',
      key: 'quota_amount',
      width: 110,
      render: (value) =>
        activeQuotaDisplay
          ? activeQuotaDisplay.format(value)
          : formatCompactNumber(value),
      align: 'right',
    },
    {
      title: t('占比'),
      dataIndex: 'quota',
      key: 'quota_share',
      width: 130,
      align: 'right',
      render: (value) => (
        <ShareBar
          value={value}
          total={consumedQuotaTotal}
          color={chartTheme.colors[1]}
          trackColor={chartTheme.grid}
        />
      ),
    },
  ];
  const shortfallRows = summary?.breakdowns?.shortfalls || [];
  const negativeWalletRows = summary?.breakdowns?.negative_wallets || [];
  const shortfallQuota = Number(totals.shortfall_quota || 0);
  const negativeWalletDomestic = Number(
    domesticMarketTotals.negative_wallet_quota_domestic || 0,
  );
  const negativeWalletGlobal = Number(
    globalMarketTotals.negative_wallet_quota_global || 0,
  );
  const internalQuota = Number(totals.internal_quota || 0);
  const negativeWalletMetric = formatScopedQuotaMetric(
    -negativeWalletDomestic,
    -negativeWalletGlobal,
    -Number(enterpriseMarketTotals.negative_wallet_quota_enterprise || 0),
  );
  const shortfallMetric = formatScopedQuotaMetric(
    domesticMarketTotals.shortfall_quota,
    globalMarketTotals.shortfall_quota,
    enterpriseMarketTotals.shortfall_quota,
  );
  const unclassifiedMetric = formatScopedQuotaMetric(
    domesticMarketTotals.unclassified_quota,
    globalMarketTotals.unclassified_quota,
    enterpriseMarketTotals.unclassified_quota,
  );
  const internalMetric = formatScopedQuotaMetric(
    domesticMarketTotals.internal_quota,
    globalMarketTotals.internal_quota,
    enterpriseMarketTotals.internal_quota,
  );
  const customerConsumedQuota = Math.max(
    Number(totals.consumed_quota || 0) - internalQuota,
    0,
  );
  const shortfallRate =
    customerConsumedQuota > 0 ? shortfallQuota / customerConsumedQuota : 0;
  const shortfallColumns = [
    ...(!dedicatedBeefTV
      ? [
          {
            title: t('市场'),
            dataIndex: 'market',
            width: 90,
            render: (value) => (
              <Tag color={value === 'global' ? 'blue' : 'orange'}>
                {value === 'global'
                  ? t('海外')
                  : value === 'enterprise'
                    ? t('企业')
                    : t('国内')}
              </Tag>
            ),
          },
        ]
      : []),
    {
      title: t('用户'),
      dataIndex: 'username',
      render: (value, record) => value || `#${record.user_id}`,
    },
    { title: t('模型'), dataIndex: 'model_name' },
    {
      title: t('请求'),
      dataIndex: 'request_count',
      width: 80,
      align: 'right',
      render: formatNumber,
    },
    {
      title: t('未回收金额'),
      dataIndex: 'quota',
      width: 150,
      align: 'right',
      render: (value, record) =>
        quotaDisplayConfig(record.market, quotaPerUnit).format(value),
    },
  ];
  const negativeWalletColumns = [
    ...(!dedicatedBeefTV
      ? [
          {
            title: t('市场'),
            dataIndex: 'market',
            width: 90,
            render: (value) => (
              <Tag color={value === 'global' ? 'blue' : 'orange'}>
                {value === 'global'
                  ? t('海外')
                  : value === 'enterprise'
                    ? t('企业')
                    : t('国内')}
              </Tag>
            ),
          },
        ]
      : []),
    {
      title: t('用户'),
      dataIndex: 'username',
      render: (value, record) => value || `#${record.user_id}`,
    },
    {
      title: t('当前负余额'),
      dataIndex: 'quota',
      width: 150,
      align: 'right',
      render: (value, record) =>
        quotaDisplayConfig(record.market, quotaPerUnit).format(value),
    },
  ];

  const activityQuotaCurrencySymbol = dedicatedBeefTV ? '¥' : '$';
  const activityQuotaUnitLabel = dedicatedBeefTV ? 'CNY' : 'USD';
  const activityGrantCostNote = resolveActivityGrantCostNote(
    activityQuality.grant_cost_note,
    { dedicatedBeefTV },
  );

  const activityKpis = [
    {
      title: selectedActivity ? t('当前活动') : t('活动数'),
      value: selectedActivity
        ? selectedActivity.label
        : formatNumber(activityTotals.activity_count),
      icon: <Gift size={18} />,
      color: 'violet',
    },
    {
      title: t('参与用户'),
      value: selectedActivityUnavailable
        ? t('暂无流水')
        : formatNumber(activityTotals.participant_users),
      icon: <Users size={18} />,
      color: 'blue',
    },
    {
      title: t('支付用户'),
      value: selectedActivityUnavailable
        ? t('暂无流水')
        : formatNumber(activityTotals.paid_users),
      icon: <ShoppingCart size={18} />,
      color: 'teal',
    },
    {
      title: t('关联收入'),
      value: selectedActivityUnavailable
        ? t('暂无流水')
        : formatMoney(activityTotals.revenue_cny_equivalent),
      icon: <DollarSign size={18} />,
      color: 'green',
    },
    {
      title: `${t('赠送额度')}（${activityQuotaUnitLabel}）`,
      value: selectedActivityUnavailable
        ? t('暂无流水')
        : formatMoney(
            activityTotals.granted_usd_equivalent,
            activityQuotaCurrencySymbol,
          ),
      icon: <Coins size={18} />,
      color: 'amber',
    },
    {
      title: t('收入-赠送成本'),
      value: selectedActivityUnavailable
        ? t('暂无流水')
        : formatMoney(activityTotals.gross_profit_cny),
      icon: <BarChart3 size={18} />,
      color: 'red',
    },
    {
      title: `${t('领取后消耗')}（${activityQuotaUnitLabel}）`,
      value:
        selectedActivityUnavailable || !activityTotals.consumed_available
          ? t('暂未归因')
          : formatMoney(
              activityTotals.consumed_usd_equivalent,
              activityQuotaCurrencySymbol,
            ),
      icon: <Activity size={18} />,
      color: 'amber',
    },
  ];

  const activityColumns = [
    {
      title: t('活动'),
      dataIndex: 'label',
      render: (value, record) => (
        <div className='min-w-0'>
          <div className='flex flex-wrap items-center gap-2'>
            <Text ellipsis={{ showTooltip: true }} style={{ maxWidth: 260 }}>
              {value || record.key}
            </Text>
            {activityStatusTag(record.status, t)}
          </div>
          <Text type='secondary' size='small'>
            {record.note}
          </Text>
        </div>
      ),
    },
    {
      title: t('类型'),
      dataIndex: 'type',
      width: 120,
      render: (value) => <Tag>{activityTypeLabel(value, t)}</Tag>,
    },
    {
      title: t('参与用户'),
      dataIndex: 'participant_users',
      width: 100,
      render: (value, record) =>
        renderActivityMetric(record, t, formatNumber(value)),
      align: 'right',
    },
    {
      title: t('支付用户'),
      dataIndex: 'paid_users',
      width: 100,
      render: (value, record) =>
        renderActivityMetric(record, t, formatNumber(value)),
      align: 'right',
    },
    {
      title: t('订单'),
      dataIndex: 'orders',
      width: 88,
      render: (value, record) =>
        renderActivityMetric(record, t, formatNumber(value)),
      align: 'right',
    },
    {
      title: t('关联收入/触发金额（CNY）'),
      dataIndex: 'revenue_cny_equivalent',
      width: 170,
      render: (value, record) =>
        renderActivityMetric(record, t, formatMoney(value)),
      align: 'right',
    },
    {
      title: `${t('赠送额度')}（${activityQuotaUnitLabel}）`,
      dataIndex: 'granted_usd_equivalent',
      width: 140,
      render: (value, record) =>
        renderActivityMetric(
          record,
          t,
          formatMoney(value, activityQuotaCurrencySymbol),
        ),
      align: 'right',
    },
    {
      title: t('赠送额度成本（CNY）'),
      dataIndex: 'grant_cost_cny_equivalent',
      width: 180,
      render: (value, record) =>
        renderActivityMetric(record, t, formatMoney(value)),
      align: 'right',
    },
    {
      title: `${t('领取后消耗')}（${activityQuotaUnitLabel}）`,
      dataIndex: 'consumed_usd_equivalent',
      key: 'consumed_usd_equivalent',
      width: 150,
      render: (value, record) =>
        renderActivityConsumedMetric(
          record,
          t,
          formatMoney(value, activityQuotaCurrencySymbol),
        ),
      align: 'right',
    },
    {
      title: t('领取后消耗率'),
      dataIndex: 'consumed_usd_equivalent',
      key: 'consumed_rate',
      width: 130,
      render: (value, record) => {
        const granted = Number(record.granted_usd_equivalent || 0);
        const consumed = Number(value || 0);
        const rate =
          granted > 0 ? `${((consumed / granted) * 100).toFixed(1)}%` : '-';
        return renderActivityConsumedMetric(record, t, rate);
      },
      align: 'right',
    },
    {
      title: t('收入-赠送成本（CNY）'),
      dataIndex: 'gross_profit_cny',
      width: 150,
      render: (value, record) =>
        renderActivityMetric(record, t, formatMoney(value)),
      align: 'right',
    },
  ];

  const sourceColumns = [
    {
      title: t('来源'),
      dataIndex: 'source',
      width: 200,
      render: (value, record) => (
        <div className='min-w-[160px]'>
          <div className='flex items-center gap-2'>
            <Text ellipsis={{ showTooltip: true }} style={{ maxWidth: 150 }}>
              {value || 'direct'}
              {Array.isArray(record.raw_sources) &&
              record.raw_sources.length > 1
                ? ` (${record.raw_sources.length})`
                : ''}
            </Text>
            <Tag
              size='small'
              color={sourceCategoryColor(record.source_category)}
            >
              {sourceCategoryLabel(record.source_category, t)}
            </Tag>
          </div>
          {(record.campaign || record.ad_id) && (
            <Text type='tertiary' size='small' ellipsis={{ showTooltip: true }}>
              {[record.campaign, record.ad_id].filter(Boolean).join(' / ')}
            </Text>
          )}
        </div>
      ),
    },
    {
      title: t('访问'),
      dataIndex: 'visits',
      width: 80,
      render: formatNumber,
      align: 'right',
    },
    {
      title: t('新增注册'),
      dataIndex: 'registrations',
      width: 100,
      render: (value, record) => (
        <div className='text-right tabular-nums'>
          <div>{formatNumber(value)}</div>
          <Text type='tertiary' size='small'>
            {formatPercent(record.visit_registration_rate)}
          </Text>
        </div>
      ),
      align: 'right',
    },
    {
      title: t('首付用户'),
      dataIndex: 'first_paid_users',
      width: 100,
      render: (_, record) => (
        <div className='text-right tabular-nums'>
          <div>{formatNumber(record.first_paid_users)}</div>
          <Text type='tertiary' size='small'>
            {t('付费')} {formatNumber(record.paid_users)}
          </Text>
        </div>
      ),
      align: 'right',
    },
    {
      title: t('首次模型成功'),
      dataIndex: 'first_successful_requests',
      width: 120,
      render: formatNumber,
      align: 'right',
    },
    {
      title: 'CAC',
      dataIndex: 'cac_cny',
      width: 100,
      render: (value, record) =>
        Number(record.first_paid_users || 0) > 0 ? formatMoney(value) : '-',
      align: 'right',
    },
    {
      title: 'ROAS',
      key: 'roas',
      width: 90,
      render: (_, record) => {
        const cost = Number(record.cost_cny || 0);
        return cost > 0
          ? `${(Number(record.revenue_cny_equivalent || 0) / cost).toFixed(2)}x`
          : '-';
      },
      align: 'right',
    },
  ];

  const geoPageColumns = [
    {
      title: t('答案页'),
      dataIndex: 'title',
      width: 300,
      render: (value, record) => {
        const status = geoStatusMeta(record.status, t, brandName);
        return (
          <div className='min-w-[260px] py-1'>
            <div className='flex min-w-0 items-center gap-1.5'>
              <a
                className='min-w-0 text-semi-color-text-0 hover:text-semi-color-primary'
                href={`/answers/${encodeURIComponent(record.slug)}`}
                target='_blank'
                rel='noreferrer'
              >
                <span className='flex items-center gap-1.5'>
                  <Text
                    ellipsis={{ showTooltip: true }}
                    style={{ maxWidth: 210 }}
                  >
                    {value || record.slug}
                  </Text>
                  <ExternalLink size={12} strokeWidth={1.8} />
                </span>
              </a>
              <Tag size='small' color={status.tagColor}>
                {status.label}
              </Tag>
            </div>
            <Text type='tertiary' size='small'>
              /answers/{record.slug}
            </Text>
          </div>
        );
      },
    },
    {
      title: t('发现 / 访问'),
      key: 'discovery',
      width: 130,
      render: (_, record) => (
        <div className='space-y-1 text-right tabular-nums'>
          <div>
            <Text type='tertiary' size='small'>
              Agent
            </Text>{' '}
            <span className='font-medium'>
              {formatNumber(record.agent_fetches)}
            </span>
          </div>
          <div>
            <Text type='tertiary' size='small'>
              {t('访问')}
            </Text>{' '}
            <span className='font-medium'>{formatNumber(record.views)}</span>
          </div>
        </div>
      ),
      align: 'right',
    },
    {
      title: t('访问转化'),
      key: 'visit_conversion',
      width: 145,
      render: (_, record) => (
        <div className='space-y-1 text-right tabular-nums'>
          <div>
            <Text type='tertiary' size='small'>
              CTA
            </Text>{' '}
            <span className='font-medium'>
              {formatOptionalPercent(record.ctaRate)}
            </span>
          </div>
          <div>
            <Text type='tertiary' size='small'>
              {t('注册')}
            </Text>{' '}
            <span className='font-medium'>
              {formatOptionalPercent(record.registrationRate)}
            </span>
          </div>
        </div>
      ),
      align: 'right',
    },
    {
      title: t('激活 / 付费'),
      key: 'business_conversion',
      width: 160,
      render: (_, record) => (
        <div className='space-y-1 text-right tabular-nums'>
          <div>
            <Text type='tertiary' size='small'>
              {t('首次成功')}
            </Text>{' '}
            <span className='font-medium'>
              {formatNumber(record.first_successful_requests)}
            </span>{' '}
            <Text type='tertiary' size='small'>
              {formatOptionalPercent(record.activationRate)}
            </Text>
          </div>
          <div>
            <Text type='tertiary' size='small'>
              {t('付费')}
            </Text>{' '}
            <span className='font-medium'>
              {formatNumber(record.paid_users)}
            </span>{' '}
            <Text type='tertiary' size='small'>
              {formatOptionalPercent(record.paidRate)}
            </Text>
          </div>
        </div>
      ),
      align: 'right',
    },
    {
      title: t('归因收入'),
      dataIndex: 'revenue_cny_equivalent',
      width: 135,
      render: (value, record) => (
        <div className='text-right tabular-nums'>
          <div className='font-semibold'>{formatMoney(value)}</div>
          <Text type='tertiary' size='small'>
            {t('每次访问')}{' '}
            {record.revenuePerVisitCNY === null
              ? '-'
              : formatMoney(record.revenuePerVisitCNY)}
          </Text>
        </div>
      ),
      align: 'right',
    },
  ];

  const entryColumns = [
    {
      title: t('入口'),
      dataIndex: 'label',
      width: 130,
      render: (value, record) => (
        <Text ellipsis={{ showTooltip: true }} style={{ maxWidth: 130 }}>
          {value || record.key || t('未分类')}
        </Text>
      ),
    },
    {
      title: t('曝光'),
      dataIndex: 'impressions',
      width: 80,
      render: formatNumber,
      align: 'right',
    },
    {
      title: t('点击'),
      dataIndex: 'clicks',
      width: 80,
      render: formatNumber,
      align: 'right',
    },
    {
      title: 'CTR',
      dataIndex: 'click_through_rate',
      width: 80,
      render: formatPercent,
      align: 'right',
    },
    {
      title: t('开始'),
      dataIndex: 'starts',
      width: 80,
      render: formatNumber,
      align: 'right',
    },
    {
      title: t('成功'),
      dataIndex: 'successes',
      width: 80,
      render: formatNumber,
      align: 'right',
    },
    {
      title: t('付费'),
      key: 'paid',
      width: 80,
      render: (_, record) =>
        formatNumber(
          Number(record.topups || 0) + Number(record.subscriptions || 0),
        ),
      align: 'right',
    },
    {
      title: t('收入（CNY）'),
      dataIndex: 'revenue_cny_equivalent',
      width: 120,
      render: (value) => formatMoney(value),
      align: 'right',
    },
  ];

  const costBreakdownColumns = [
    { title: t('类别'), dataIndex: 'category', width: 110 },
    {
      title: t('成本项'),
      dataIndex: 'source',
      render: (value) => (
        <Text ellipsis={{ showTooltip: true }} style={{ maxWidth: 260 }}>
          {value || t('未标记来源')}
        </Text>
      ),
    },
    {
      title: t('方向'),
      dataIndex: 'direction',
      width: 86,
      render: (value) => (
        <Tag color={value === 'income' ? 'green' : 'red'}>
          {value === 'income' ? t('收入') : t('支出')}
        </Tag>
      ),
    },
    {
      title: t('笔数'),
      dataIndex: 'count',
      width: 80,
      render: formatNumber,
      align: 'right',
    },
    {
      title: t('金额（CNY）'),
      dataIndex: 'amount_cny',
      width: 120,
      render: (value) => formatMoney(value),
      align: 'right',
    },
  ];

  const costColumns = [
    { title: t('日期'), dataIndex: 'date', width: 110 },
    { title: t('类别'), dataIndex: 'category', width: 120 },
    {
      title: t('来源'),
      dataIndex: 'source',
      width: 160,
      render: (value) => (
        <Text ellipsis={{ showTooltip: true }} style={{ maxWidth: 160 }}>
          {value || t('未标记来源')}
        </Text>
      ),
    },
    {
      title: t('方向'),
      dataIndex: 'direction',
      width: 90,
      render: (value) => (
        <Tag color={value === 'income' ? 'green' : 'red'}>
          {value === 'income' ? t('收入') : t('支出')}
        </Tag>
      ),
    },
    {
      title: t('金额（CNY）'),
      dataIndex: 'amount_cny',
      width: 120,
      render: (value) => formatMoney(value),
      align: 'right',
    },
    {
      title: t('状态'),
      dataIndex: 'status',
      width: 100,
      render: (value) => statusTag(value, t),
    },
    { title: t('备注'), dataIndex: 'remark' },
    {
      title: t('操作'),
      width: 120,
      render: (_, record) => (
        <Space>
          <Button
            icon={<Pencil size={14} />}
            type='tertiary'
            size='small'
            onClick={() => openEditCost(record)}
          />
          <Button
            icon={<Trash2 size={14} />}
            type='danger'
            theme='borderless'
            size='small'
            onClick={() => deleteCost(record)}
          />
        </Space>
      ),
    },
  ];

  const pageHasData =
    (activeTab === 'overview' && Boolean(summary && userAnalytics)) ||
    (activeTab === 'upstream' && Boolean(upstreamData)) ||
    (activeTab === 'users' && Boolean(userAnalytics)) ||
    (activeTab === 'renewals' && Boolean(renewalAnalytics)) ||
    (activeTab === 'acquisition' && Boolean(funnel)) ||
    (activeTab === 'activities' && Boolean(activityData)) ||
    (activeTab === 'journey' && Boolean(journeyData));
  const visibleRange =
    activeTab === 'renewals' || activeTab === 'upstream'
      ? null
      : (activeTab === 'journey' ? journeyData?.range : null) ||
        summary?.range ||
        funnel?.range ||
        userAnalytics?.range ||
        activityData?.range;
  const loadedAtLabel = lastLoadedAt
    ? lastLoadedAt.toLocaleTimeString('zh-CN', {
        hour12: false,
        hour: '2-digit',
        minute: '2-digit',
      })
    : '';
  const changeBusinessPage = (page) => {
    const path = BUSINESS_PAGE_PATHS[page];
    if (path && path !== location.pathname) navigate(path);
  };

  return (
    <div className='mt-[60px] px-3 pb-8 lg:px-4'>
      <div className='mb-4 flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between'>
        <div>
          <Title heading={3} style={{ margin: 0 }}>
            {t('经营复盘')}
          </Title>
          <Text type='secondary' className='tabular-nums'>
            {activeTab === 'renewals'
              ? t('全部成熟到期周期 · 北京时间')
              : activeTab === 'upstream'
                ? `${upstreamData?.month || t('按月账期')} · ${t('北京时间')}`
                : `${visibleRange?.start_date || startDate} ${t('至')} ${visibleRange?.end_date || endDate} · ${t('北京时间')}`}
            {loadedAtLabel ? ` · ${t('载入于')} ${loadedAtLabel}` : ''}
            {activeTab !== 'journey' &&
              activeTab !== 'upstream' &&
              ` · ${t('5 分钟内返回页面复用缓存')}`}
          </Text>
        </div>
        <Space wrap align='start'>
          {!dedicatedBeefTV &&
            (activeTab === 'overview' || activeTab === 'journey') && (
              <div className='max-w-full overflow-x-auto rounded-lg bg-semi-color-fill-0 p-1'>
                <RadioGroup
                  aria-label={t('经营市场')}
                  type='button'
                  value={
                    activeTab === 'journey'
                      ? effectiveJourneyMarket
                      : effectiveMarketScope
                  }
                  onChange={(event) =>
                    activeTab === 'journey'
                      ? setJourneyMarket(event.target.value)
                      : changeMarketScope(event.target.value)
                  }
                >
                  <Radio value='consolidated'>{t('合并经营')}</Radio>
                  <Radio value='domestic'>{t('国内业务')}</Radio>
                  <Radio value='global'>{t('海外业务')}</Radio>
                  <Radio value='enterprise'>{t('企业业务')}</Radio>
                </RadioGroup>
              </div>
            )}
          {activeTab !== 'renewals' && activeTab !== 'upstream' && (
            <div className='rounded-lg bg-semi-color-fill-0 p-1'>
              <RadioGroup
                type='button'
                value={rangeMode}
                onChange={(event) => changeRangeMode(event.target.value)}
              >
                <Radio value='7d'>{t('7 天')}</Radio>
                <Radio value='30d'>{t('30 天')}</Radio>
                <Radio value='custom'>{t('自定义')}</Radio>
              </RadioGroup>
            </div>
          )}
          {activeTab !== 'renewals' &&
            activeTab !== 'upstream' &&
            rangeMode === 'custom' && (
            <div>
              <div className='flex flex-wrap items-center gap-2'>
                <Input
                  aria-label={t('开始日期')}
                  type='date'
                  value={startDate}
                  max={endDate || today}
                  onChange={setStartDate}
                  style={{ width: 150 }}
                />
                <Text type='tertiary'>{t('至')}</Text>
                <Input
                  aria-label={t('结束日期')}
                  type='date'
                  value={endDate}
                  min={startDate}
                  max={today}
                  onChange={setEndDate}
                  style={{ width: 150 }}
                />
                <Button
                  type='primary'
                  disabled={Boolean(customRangeError) || customRangeApplied}
                  onClick={applyCustomRange}
                >
                  {t('应用')}
                </Button>
              </div>
              {customRangeError && (
                <Text type='danger' size='small' className='mt-1 block'>
                  {t(customRangeError)}
                </Text>
              )}
            </div>
          )}
          <Button
            icon={<RefreshCw size={15} />}
            loading={refreshing}
            onClick={() => loadData({ forceRefresh: true })}
          >
            {t('刷新')}
          </Button>
          {activeTab === 'overview' && (
            <>
              <Button
                icon={<CloudDownload size={15} />}
                loading={syncLoading}
                onClick={syncLark}
              >
                {t('同步飞书')}
              </Button>
              <Button
                type='primary'
                icon={<Plus size={15} />}
                onClick={openCreateCost}
              >
                {t('新增成本')}
              </Button>
            </>
          )}
        </Space>
      </div>

      <Tabs
        type='line'
        activeKey={resolveActiveBusinessTabKey(activeTab, { dedicatedBeefTV })}
        onChange={changeBusinessPage}
        style={{ marginBottom: 16 }}
      >
        {resolveBusinessTabs({ dedicatedBeefTV }).map((tab) => (
          <TabPane key={tab.key} tab={t(tab.label)} itemKey={tab.key} />
        ))}
      </Tabs>

      {dedicatedBeefTV &&
        (activeTab === 'acquisition' || activeTab === 'activities') && (
          <div className='mb-4'>
            <RadioGroup
              aria-label={t('增长与活动子视图')}
              type='button'
              value={activeTab}
              onChange={(event) => changeBusinessPage(event.target.value)}
            >
              <Radio value='acquisition'>{t('增长归因与 GEO')}</Radio>
              <Radio value='activities'>{t('活动复盘')}</Radio>
            </RadioGroup>
          </div>
        )}

      <Spin spinning={loading && !pageHasData}>
        {activeTab === 'activities' ? (
          <>
            <div className='mb-4 flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between'>
              <div>
                <Title heading={5} style={{ margin: 0 }}>
                  {t('活动复盘')}
                </Title>
                <Text type='secondary'>
                  {dedicatedBeefTV
                    ? t(
                        '赠送额度按人民币（CNY）记账；日志估算项用于查看发放与领取后消耗，不代表精确订单流水。',
                      )
                    : t(
                        '赠送额度成本按 1 元人民币 = 1 美元额度记账；日志估算项可看发放和领取后消耗，但不代表精确订单流水。',
                      )}
                </Text>
              </div>
              <Select
                value={selectedActivityKey}
                optionList={activityOptions}
                onChange={setSelectedActivityKey}
                style={{ width: 320, maxWidth: '100%' }}
              />
            </div>

            <div className='mb-4 grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4 2xl:grid-cols-7'>
              {activityKpis.map((item) => (
                <div className='min-w-0' key={item.title}>
                  <Card bodyStyle={{ padding: 16 }} style={{ height: '100%' }}>
                    <div className='flex items-center justify-between gap-3'>
                      <div className='min-w-0'>
                        <Text type='secondary'>{item.title}</Text>
                        <div className='mt-2 truncate text-xl font-semibold'>
                          {item.value}
                        </div>
                      </div>
                      <Tag color={item.color} shape='circle'>
                        {item.icon}
                      </Tag>
                    </div>
                  </Card>
                </div>
              ))}
            </div>

            <div className='mb-4 grid grid-cols-1 gap-4 xl:grid-cols-[minmax(0,5fr)_minmax(0,7fr)]'>
              <div className='min-w-0'>
                <Card
                  title={t('在线体验漏斗')}
                  bodyStyle={{ height: 320, overflowY: 'auto' }}
                  headerExtraContent={
                    <Text type='secondary' size='small'>
                      {t('步间转化率')}
                    </Text>
                  }
                >
                  {experienceFunnel.length ? (
                    <div className='flex h-full flex-col justify-center gap-4'>
                      {experienceFunnel.map((step, index) => {
                        const maxCount = Number(
                          experienceFunnel[0]?.count || 0,
                        );
                        const width =
                          maxCount > 0
                            ? Math.max(
                                (Number(step.count || 0) / maxCount) * 100,
                                3,
                              )
                            : 3;
                        return (
                          <div key={step.key}>
                            <div className='mb-1 flex items-center justify-between gap-2'>
                              <Text type='secondary' size='small'>
                                {step.label}
                              </Text>
                              <div className='flex items-center gap-2'>
                                <span className='font-semibold tabular-nums'>
                                  {formatNumber(step.count)}
                                </span>
                                {index > 0 && (
                                  <Tag size='small' color='light-blue'>
                                    {formatPercent(
                                      step.conversion_from_previous,
                                    )}
                                  </Tag>
                                )}
                              </div>
                            </div>
                            <div
                              className='h-2.5 overflow-hidden rounded-full'
                              style={{ background: chartTheme.grid }}
                            >
                              <div
                                className='h-full rounded-full'
                                style={{
                                  width: `${width}%`,
                                  background: `linear-gradient(90deg, ${chartTheme.colors[2]}, ${chartTheme.colors[3]})`,
                                  opacity: Math.max(1 - index * 0.14, 0.4),
                                }}
                              />
                            </div>
                          </div>
                        );
                      })}
                    </div>
                  ) : (
                    <Empty />
                  )}
                </Card>
              </div>
              <div className='min-w-0'>
                <Card title={t('入口价值排行')}>
                  <Table
                    size='small'
                    rowKey='key'
                    columns={entryColumns}
                    dataSource={entryRows}
                    pagination={false}
                    scroll={{ x: 'max-content' }}
                    empty={<Empty />}
                  />
                </Card>
              </div>
            </div>

            <div className='mb-4 grid grid-cols-1 gap-4 xl:grid-cols-[minmax(0,7fr)_minmax(0,5fr)]'>
              <div className='min-w-0'>
                <Card
                  title={t('关联收入、赠送成本、收入差额趋势')}
                  bodyStyle={{ height: 360 }}
                >
                  {!selectedActivityUnavailable &&
                  activityData?.series?.length ? (
                    <VChart
                      spec={buildActivityTrendSpec(
                        activityData.series,
                        t,
                        chartTheme,
                      )}
                      option={CHART_CONFIG}
                    />
                  ) : (
                    <Empty />
                  )}
                </Card>
              </div>
              <div className='min-w-0'>
                <Card title={t('指标定义')} style={{ height: '100%' }}>
                  <div className='space-y-3'>
                    <div className='rounded-md border border-semi-color-border px-3 py-2'>
                      <div className='font-medium'>
                        {t('赠送额度成本怎么算')}
                      </div>
                      <Text type='secondary' size='small'>
                        {activityGrantCostNote}
                      </Text>
                    </div>
                    <div className='rounded-md border border-semi-color-border px-3 py-2'>
                      <div className='font-medium'>
                        {t('消耗能追踪到活动吗？')}
                      </div>
                      <Text type='secondary' size='small'>
                        {activityQuality.consumption_attribution_note}
                      </Text>
                    </div>
                    <div className='rounded-md border border-semi-color-border px-3 py-2'>
                      <div className='font-medium'>
                        {t('收入-赠送成本说明')}
                      </div>
                      <Text type='secondary' size='small'>
                        {t(
                          '负值通常表示赠送成本高于当前关联收入；当前未计入后续复购、留存价值或上游模型/API 调用成本。',
                        )}
                      </Text>
                    </div>
                    <div className='grid grid-cols-1 gap-3 sm:grid-cols-2'>
                      <div className='rounded-md border border-semi-color-border px-3 py-2'>
                        <div className='mb-1 font-medium'>
                          {t('新用户注册额度')}
                        </div>
                        {activityStatusTag(
                          activityQuality.new_user_register_available
                            ? 'available'
                            : 'unavailable',
                          t,
                        )}
                        <div className='mt-2'>
                          <Text type='secondary' size='small'>
                            {activityQuality.new_user_register_note}
                          </Text>
                        </div>
                      </div>
                      <div className='rounded-md border border-semi-color-border px-3 py-2'>
                        <div className='mb-1 font-medium'>
                          {t('新用户体验额度')}
                        </div>
                        {activityStatusTag(
                          activityQuality.manual_experience_available
                            ? 'available'
                            : 'unavailable',
                          t,
                        )}
                        <div className='mt-2'>
                          <Text type='secondary' size='small'>
                            {activityQuality.manual_experience_note}
                          </Text>
                        </div>
                      </div>
                    </div>
                  </div>
                </Card>
              </div>
            </div>

            <div className='min-w-0'>
              <Card
                title={t('活动明细')}
                headerExtraContent={
                  <Text type='secondary' size='small'>
                    {selectedActivity
                      ? `${t('当前选择')}：${selectedActivity.label}`
                      : t('全部活动')}
                  </Text>
                }
              >
                <Table
                  size='small'
                  rowKey='key'
                  columns={activityColumns}
                  dataSource={visibleActivityRows}
                  pagination={false}
                  scroll={{ x: 'max-content' }}
                  empty={<Empty />}
                />
              </Card>
            </div>
          </>
        ) : activeTab === 'upstream' ? (
          <BusinessUpstreamMargin
            reloadToken={upstreamReloadToken}
            onDataChange={setUpstreamData}
          />
        ) : activeTab === 'renewals' ? (
          <BusinessRenewalAnalytics
            data={renewalAnalytics}
            onBackfill={backfillRenewalCycles}
            backfillLoading={renewalBackfillLoading}
          />
        ) : activeTab === 'users' ? (
          <BusinessUserAnalytics data={userAnalytics} chartTheme={chartTheme} />
        ) : activeTab === 'journey' ? (
          <BusinessJourneyAnalytics
            params={params}
            market={effectiveJourneyMarket}
            dedicatedBeefTV={dedicatedBeefTV}
            reloadToken={journeyReloadToken}
            chartTheme={chartTheme}
            onDataChange={setJourneyData}
          />
        ) : (
          <>
            {activeTab === 'acquisition' && (
              <div className='mb-4'>
                <Title heading={5} style={{ margin: 0 }}>
                  {t('增长与流量归因')}
                </Title>
                <Text type='secondary'>
                  {t(
                    '把获客来源、转化漏斗与 GEO 结果放在同一层，回答流量从哪里来、在哪一步流失、最终是否形成收入。',
                  )}
                </Text>
              </div>
            )}

            {activeTab === 'overview' && (
              <>
                {!dedicatedBeefTV && (
                  <div className='mb-4 flex flex-col gap-2 rounded-lg border border-semi-color-border bg-semi-color-fill-0 px-4 py-3 sm:flex-row sm:items-center sm:justify-between'>
                    <div>
                      <Text strong>
                        {activeMarket === 'global'
                          ? t('海外业务仅使用 global 支付与 global 使用日志')
                          : activeMarket === 'domestic'
                            ? t('国内业务仅统计国内支付与用量')
                            : activeMarket === 'enterprise'
                              ? t('企业业务仅统计企业支付与用量')
                              : t('合并总销售额包括国内、企业实收及海外实收折算')}
                      </Text>
                      <div>
                        <Text type='secondary' size='small'>
                          {activeMarket === 'consolidated'
                            ? t(
                                '海外收入按当前汇率折算为 CNY；额度与用量仍按国内、海外分别展示。',
                              )
                            : t('成本尚未按 market 记录，因此市场页不计算毛利。')}
                        </Text>
                      </div>
                    </div>
                    <Tag
                      color={
                        activeMarket === 'global'
                          ? 'blue'
                          : activeMarket === 'domestic'
                            ? 'orange'
                            : 'teal'
                      }
                    >
                      {summary?.scope?.label || t('合并经营')}
                    </Tag>
                  </div>
                )}
                <div className='mb-4 min-w-0'>
                  <Card bodyStyle={{ padding: 0 }}>
                    <div className='grid grid-cols-1 lg:grid-cols-3'>
                      {heroCards.map((item, index) => (
                        <div
                          className={`min-w-0 px-5 py-4 ${
                            index > 0
                              ? 'border-t border-semi-color-border lg:border-l lg:border-t-0'
                              : ''
                          }`}
                          key={item.title}
                        >
                          <div className='flex items-start justify-between gap-3'>
                            <div className='min-w-0'>
                              <div className='flex items-center gap-2'>
                                <Text type='secondary'>{item.title}</Text>
                                <DeltaBadge
                                  current={item.delta.current}
                                  previous={item.delta.previous}
                                  invert={item.delta.invert}
                                  available={
                                    hasPrev && item.delta.available !== false
                                  }
                                />
                              </div>
                              <div className='mt-2 truncate text-2xl font-semibold tabular-nums'>
                                {item.value}
                              </div>
                              <div className='mt-2'>
                                <Text type='tertiary' size='small'>
                                  {item.sub}
                                </Text>
                              </div>
                            </div>
                            <Tag color={item.color} shape='circle'>
                              {item.icon}
                            </Tag>
                          </div>
                        </div>
                      ))}
                    </div>
                  </Card>
                </div>

                <div className='mb-4 min-w-0'>
                  <Card bodyStyle={{ padding: 0 }}>
                    <div className='grid grid-cols-2 sm:grid-cols-3 xl:grid-cols-6'>
                      {subMetrics.map((item, index) => (
                        <div
                          className={`min-w-0 px-4 py-3 ${
                            index > 0
                              ? 'xl:border-l xl:border-semi-color-border'
                              : ''
                          }`}
                          key={item.title}
                        >
                          <Text type='secondary' size='small'>
                            {item.title}
                          </Text>
                          <div className='mt-1 flex flex-wrap items-center gap-2'>
                            <span className='truncate text-lg font-semibold tabular-nums'>
                              {item.value}
                            </span>
                            <DeltaBadge
                              current={item.delta.current}
                              previous={item.delta.previous}
                              invert={item.delta.invert}
                              available={
                                hasPrev && item.delta.available !== false
                              }
                            />
                          </div>
                          {item.sub && (
                            <div className='mt-1 truncate'>
                              <Text type='tertiary' size='small'>
                                {item.sub}
                              </Text>
                            </div>
                          )}
                        </div>
                      ))}
                    </div>
                  </Card>
                </div>

                {dedicatedBeefTV && (
                  <BusinessUpstreamMarginSummaryCard
                    data={upstreamOverview}
                    loading={upstreamOverviewLoading}
                    error={upstreamOverviewError}
                    month={defaultUpstreamMonth}
                    onOpenDetail={() => changeBusinessPage('upstream')}
                  />
                )}

                <div className='mb-4 grid grid-cols-1 gap-4 xl:grid-cols-2'>
                  <Card
                    title={t('用户健康')}
                    headerExtraContent={
                      <Button
                        size='small'
                        theme='borderless'
                        icon={<ArrowRight size={14} />}
                        iconPosition='right'
                        onClick={() => changeBusinessPage('users')}
                      >
                        {t('查看用户分析')}
                      </Button>
                    }
                  >
                    <div className='grid grid-cols-2 border-y border-semi-color-border sm:grid-cols-4 xl:grid-cols-2 2xl:grid-cols-4'>
                      {userHealthMetrics.map((metric, index) => (
                        <div
                          key={metric.label}
                          className={`min-w-0 px-3 py-3 ${
                            index % 2 ? 'border-l border-semi-color-border' : ''
                          } ${
                            index > 1
                              ? 'border-t border-semi-color-border sm:border-t-0 xl:border-t 2xl:border-t-0'
                              : ''
                          } ${
                            index > 0
                              ? 'sm:border-l sm:border-semi-color-border'
                              : ''
                          }`}
                        >
                          <Text type='secondary' size='small'>
                            {metric.label}
                          </Text>
                          <div className='mt-1 text-lg font-semibold tabular-nums'>
                            {metric.value}
                          </div>
                        </div>
                      ))}
                    </div>
                    <Text type='tertiary' size='small' className='mt-3 block'>
                      {t('客户活跃口径已排除管理员与内部账号。')}
                    </Text>
                  </Card>

                  <Card
                    title={t('增长归因摘要')}
                    headerExtraContent={
                      <Button
                        size='small'
                        theme='borderless'
                        icon={<ArrowRight size={14} />}
                        iconPosition='right'
                        onClick={() => changeBusinessPage('acquisition')}
                      >
                        {t('查看增长归因')}
                      </Button>
                    }
                  >
                    <div className='grid grid-cols-2 border-y border-semi-color-border sm:grid-cols-4 xl:grid-cols-2 2xl:grid-cols-4'>
                      {growthSummaryMetrics.map((metric, index) => (
                        <div
                          key={metric.label}
                          className={`min-w-0 px-3 py-3 ${
                            index % 2 ? 'border-l border-semi-color-border' : ''
                          } ${
                            index > 1
                              ? 'border-t border-semi-color-border sm:border-t-0 xl:border-t 2xl:border-t-0'
                              : ''
                          } ${
                            index > 0
                              ? 'sm:border-l sm:border-semi-color-border'
                              : ''
                          }`}
                        >
                          <Text type='secondary' size='small'>
                            {metric.label}
                          </Text>
                          <div className='mt-1 truncate text-lg font-semibold tabular-nums'>
                            {metric.value}
                          </div>
                        </div>
                      ))}
                    </div>
                    <Text type='tertiary' size='small' className='mt-3 block'>
                      {t('完整 GEO、渠道、direct 与转化明细已移到独立页面。')}
                    </Text>
                  </Card>
                </div>

                <div className='mb-4 grid grid-cols-1 gap-4 xl:grid-cols-2'>
                  <div className='min-w-0'>
                    <Card
                      title={
                        dedicatedBeefTV
                          ? costsAllocated
                            ? t('收入、成本、毛利趋势')
                            : t('收入趋势（CNY）')
                          : activeMarket === 'global'
                            ? t('海外实收趋势')
                            : activeMarket === 'domestic'
                              ? t('国内收入趋势')
                              : activeMarket === 'enterprise'
                                ? t('企业收入趋势')
                                : t('收入、成本、毛利趋势')
                      }
                      bodyStyle={{ height: 360 }}
                    >
                      {summary?.series?.length ? (
                        <VChart
                          spec={buildTrendSpec(
                            summary.series,
                            t,
                            chartTheme,
                            activeMarket,
                            costsAllocated,
                          )}
                          option={CHART_CONFIG}
                        />
                      ) : (
                        <Empty />
                      )}
                    </Card>
                  </div>
                  <div className='min-w-0'>
                    <Card
                      title={t('请求量与活跃用户')}
                      bodyStyle={{ height: 360 }}
                    >
                      {summary?.series?.length ? (
                        <div className='grid h-full grid-rows-2 gap-3'>
                          <div className='min-h-0'>
                            <div className='mb-1 flex items-center justify-between'>
                              <Text type='secondary'>{t('客户请求数')}</Text>
                              <span className='text-sm font-semibold'>
                                {formatCompactNumber(customerRequestCount)}
                              </span>
                            </div>
                            <div className='h-[128px]'>
                              <VChart
                                spec={buildRequestSpec(
                                  summary.series,
                                  chartTheme,
                                )}
                                option={CHART_CONFIG}
                              />
                            </div>
                          </div>
                          <div className='min-h-0'>
                            <div className='mb-1 flex items-center justify-between'>
                              <Text type='secondary'>{t('活跃 API 用户')}</Text>
                              <span className='text-sm font-semibold'>
                                {formatNumber(totals.active_api_users)}
                              </span>
                            </div>
                            <div className='h-[128px]'>
                              <VChart
                                spec={buildActiveUserSpec(
                                  summary.series,
                                  chartTheme,
                                )}
                                option={CHART_CONFIG}
                              />
                            </div>
                          </div>
                        </div>
                      ) : (
                        <Empty />
                      )}
                    </Card>
                  </div>
                </div>
              </>
            )}

            <div className='mb-4 grid grid-cols-1 gap-4'>
              {activeTab === 'overview' && (
                <>
                  <div
                    className={`grid min-w-0 grid-cols-1 gap-4 ${!dedicatedBeefTV && activeMarket === 'consolidated' ? 'xl:grid-cols-3' : ''}`}
                  >
                    {resolveVisibleQuotaMarkets({
                      dedicatedBeefTV,
                      activeMarket,
                    }).map((market) => {
                      const marketSummary =
                        !dedicatedBeefTV && activeMarket === 'consolidated'
                          ? marketSummaries[market]
                          : summary;
                      const display = quotaDisplayConfig(market, quotaPerUnit);
                      return (
                        <Card
                          key={market}
                          title={
                            dedicatedBeefTV
                              ? t('计费额度来源（CNY）')
                              : market === 'global'
                                ? t('海外 USD Credit 来源')
                                : market === 'enterprise'
                                  ? t('企业计费额度来源')
                                  : t('国内计费额度来源')
                          }
                          headerExtraContent={
                            <Tag
                              color={
                                market === 'global'
                                  ? 'blue'
                                  : market === 'enterprise'
                                    ? 'violet'
                                    : 'orange'
                              }
                            >
                              {display.label}
                            </Tag>
                          }
                          bodyStyle={{ height: 340 }}
                        >
                          {marketSummary?.series?.length ? (
                            <VChart
                              spec={buildQuotaSplitSpec(
                                marketSummary.series,
                                t,
                                chartTheme,
                                display,
                              )}
                              option={CHART_CONFIG}
                            />
                          ) : (
                            <Empty />
                          )}
                        </Card>
                      );
                    })}
                  </div>

                  <Card
                    title={t('异常损耗与内部用量')}
                    headerExtraContent={
                      <Text type='secondary' size='small'>
                        {t(
                          '用户负余额是当前实时快照；未回收金额表示本期平台损失。',
                        )}
                      </Text>
                    }
                  >
                    <div className='mb-4 grid grid-cols-1 divide-y divide-semi-color-border rounded-lg border border-semi-color-border sm:grid-cols-4 sm:divide-x sm:divide-y-0'>
                      <div className='px-4 py-3'>
                        <Text type='secondary' size='small'>
                          {t('当前用户负余额')}
                        </Text>
                        <div className='mt-1 text-xl font-semibold tabular-nums text-semi-color-danger'>
                          {negativeWalletMetric.value}
                        </div>
                        <Text type='tertiary' size='small'>
                          {negativeWalletMetric.secondary ||
                            `${formatNumber(negativeWalletRows.length)} ${t('个用户')}`}
                        </Text>
                      </div>
                      <div className='px-4 py-3'>
                        <Text type='secondary' size='small'>
                          {t('未回收金额')}
                        </Text>
                        <div className='mt-1 text-xl font-semibold tabular-nums text-semi-color-danger'>
                          {shortfallMetric.value}
                        </div>
                        <Text type='tertiary' size='small'>
                          {shortfallMetric.secondary ||
                            `${t('占客户用量')} ${formatPercent(shortfallRate)}`}
                        </Text>
                      </div>
                      <div className='px-4 py-3'>
                        <Text type='secondary' size='small'>
                          {t('未识别金额')}
                        </Text>
                        <div className='mt-1 text-xl font-semibold tabular-nums'>
                          {unclassifiedMetric.value}
                        </div>
                        <Text type='tertiary' size='small'>
                          {unclassifiedMetric.secondary ||
                            t('缺少可靠计费来源，不计入钱包或订阅。')}
                        </Text>
                      </div>
                      <div className='px-4 py-3'>
                        <Text type='secondary' size='small'>
                          {t('内部用量金额')}
                        </Text>
                        <div className='mt-1 text-xl font-semibold tabular-nums'>
                          {internalMetric.value}
                        </div>
                        <Text type='tertiary' size='small'>
                          {internalMetric.secondary ||
                            t('管理员与内部账号用量，独立于客户收入。')}
                        </Text>
                      </div>
                    </div>
                    <div className='mb-2 mt-5'>
                      <Text strong>{t('当前负余额用户')}</Text>
                    </div>
                    <Table
                      size='small'
                      rowKey={(record) => `${record.market}:${record.user_id}`}
                      columns={negativeWalletColumns}
                      dataSource={negativeWalletRows}
                      pagination={false}
                      scroll={{ x: 'max-content' }}
                      empty={<Empty description={t('当前没有负余额用户')} />}
                    />
                    <div className='mb-2 mt-6'>
                      <Text strong>{t('历史未回收金额')}</Text>
                    </div>
                    <Table
                      size='small'
                      rowKey={(record) =>
                        `${record.market}:${record.user_id}:${record.model_name}`
                      }
                      columns={shortfallColumns}
                      dataSource={shortfallRows}
                      pagination={false}
                      scroll={{ x: 'max-content' }}
                      empty={<Empty description={t('本期没有未回收金额')} />}
                    />
                  </Card>
                </>
              )}
              {activeTab === 'acquisition' && (
                <div className='min-w-0'>
                  <Card
                    title={t('转化漏斗')}
                    bodyStyle={{ height: 340, overflowY: 'auto' }}
                    headerExtraContent={
                      <Text type='secondary' size='small'>
                        {t('步间转化率')}
                      </Text>
                    }
                  >
                    {funnel?.steps?.length ? (
                      <div className='flex h-full flex-col justify-center gap-4'>
                        {funnel.steps.map((step, index) => {
                          const maxCount = Number(funnel.steps[0]?.count || 0);
                          const width =
                            maxCount > 0
                              ? Math.max(
                                  (Number(step.count || 0) / maxCount) * 100,
                                  3,
                                )
                              : 3;
                          return (
                            <div key={step.key}>
                              <div className='mb-1 flex items-center justify-between gap-2'>
                                <Text type='secondary' size='small'>
                                  {step.label}
                                </Text>
                                <div className='flex items-center gap-2'>
                                  <span className='font-semibold tabular-nums'>
                                    {formatNumber(step.count)}
                                  </span>
                                  {index > 0 && (
                                    <Tag size='small' color='light-blue'>
                                      {formatPercent(
                                        step.conversion_from_previous,
                                      )}
                                    </Tag>
                                  )}
                                </div>
                              </div>
                              <div
                                className='h-2.5 overflow-hidden rounded-full'
                                style={{ background: chartTheme.grid }}
                              >
                                <div
                                  className='h-full rounded-full'
                                  style={{
                                    width: `${width}%`,
                                    background: `linear-gradient(90deg, ${chartTheme.colors[0]}, ${chartTheme.colors[1]})`,
                                    opacity: Math.max(1 - index * 0.14, 0.4),
                                  }}
                                />
                              </div>
                            </div>
                          );
                        })}
                      </div>
                    ) : (
                      <Empty />
                    )}
                  </Card>
                </div>
              )}
            </div>

            {activeTab === 'acquisition' && (
              <div className='mb-4' data-testid='business-geo-funnel'>
                <Card
                  title={t('GEO 生意归因')}
                  headerExtraContent={
                    <div className='flex items-center gap-2'>
                      <Text
                        type='secondary'
                        size='small'
                        className='hidden lg:inline'
                      >
                        {t('外部回答采样 · 站内触点归因')}
                      </Text>
                      <Button
                        size='small'
                        icon={<ScanSearch size={14} />}
                        onClick={() => setGeoModalVisible(true)}
                      >
                        {t('录入采样')}
                      </Button>
                    </div>
                  }
                >
                  {geoReview.hasSignals ? (
                    <>
                      <div className='grid grid-cols-1 gap-5 border-b border-semi-color-border pb-5 lg:grid-cols-[minmax(0,7fr)_minmax(360px,5fr)] lg:gap-8'>
                        <section
                          aria-label={t('GEO 经营结论')}
                          className='min-w-0 border-l-[3px] pl-4'
                          style={{ borderColor: geoVerdict.color }}
                        >
                          <div className='flex items-start gap-3'>
                            <div
                              className='flex h-9 w-9 shrink-0 items-center justify-center rounded-md'
                              style={{
                                background: geoVerdict.background,
                                color: geoVerdict.color,
                              }}
                            >
                              <Bot size={18} strokeWidth={1.8} />
                            </div>
                            <div className='min-w-0'>
                              <Text type='tertiary' size='small'>
                                {t('本期经营结论')}
                              </Text>
                              <div className='mt-0.5 text-lg font-semibold text-semi-color-text-0'>
                                {geoVerdict.title}
                              </div>
                              <Text type='secondary'>
                                {geoVerdictDescription}
                              </Text>
                            </div>
                          </div>
                          <div className='mt-4 flex items-start gap-2 border-t border-semi-color-border pt-3'>
                            <ScanSearch
                              size={15}
                              strokeWidth={1.8}
                              className='mt-0.5 shrink-0 text-semi-color-text-2'
                            />
                            <div className='min-w-0'>
                              <div className='flex flex-wrap items-center gap-x-2 gap-y-1'>
                                <Text type='tertiary' size='small'>
                                  {!geoReview.focus
                                    ? t('下一步')
                                    : geoReview.focus.key ===
                                        'discovery_to_visit'
                                      ? t('当前卡点')
                                      : t('最低步间转化')}
                                </Text>
                                <span className='text-sm font-medium'>
                                  {geoFocus.title}
                                </span>
                                {geoReview.focus?.rate !== null &&
                                  geoReview.focus?.rate !== undefined && (
                                    <Tag size='small' color='amber'>
                                      {formatPercent(geoReview.focus.rate)}
                                    </Tag>
                                  )}
                              </div>
                              <Text type='secondary' size='small'>
                                {geoFocus.detail}
                              </Text>
                            </div>
                          </div>
                        </section>
                        <dl className='grid grid-cols-2 border-y border-semi-color-border sm:grid-cols-4 lg:grid-cols-2'>
                          {geoSummaryMetrics.map((metric, index) => (
                            <div
                              key={metric.label}
                              className={`min-w-0 px-3 py-3 ${
                                index % 2 === 1
                                  ? 'border-l border-semi-color-border'
                                  : ''
                              } ${
                                index > 1
                                  ? 'border-t border-semi-color-border'
                                  : ''
                              } ${
                                index > 0 && index < 2
                                  ? 'sm:border-l sm:border-semi-color-border lg:border-l'
                                  : ''
                              } ${
                                index === 2
                                  ? 'sm:border-l sm:border-semi-color-border lg:border-l-0'
                                  : ''
                              } ${
                                index > 1
                                  ? 'sm:border-t-0 lg:border-t lg:border-semi-color-border'
                                  : ''
                              }`}
                            >
                              <dt className='text-xs text-semi-color-text-2'>
                                {metric.label}
                              </dt>
                              <dd className='mt-1 truncate text-lg font-semibold tabular-nums text-semi-color-text-0'>
                                {metric.value}
                              </dd>
                              <div className='truncate text-xs text-semi-color-text-2'>
                                {metric.sub}
                              </div>
                            </div>
                          ))}
                        </dl>
                      </div>

                      <section
                        aria-label={t('外部 AI 可见度')}
                        className='border-b border-semi-color-border py-4'
                      >
                        <div className='mb-3 flex flex-wrap items-end justify-between gap-2'>
                          <div>
                            <div className='text-sm font-semibold'>
                              {t('外部 AI 可见度')}
                            </div>
                            <Text type='secondary' size='small'>
                              {t('人工或脚本复测样本，不代表全量真实流量')}
                            </Text>
                          </div>
                          {geoVisibility.samples > 0 && (
                            <Text type='tertiary' size='small'>
                              {geoVisibility.latestBatchID || t('未命名批次')}
                              {' · '}
                              {formatDateTime(geoVisibility.lastCapturedAt)}
                            </Text>
                          )}
                        </div>
                        {geoVisibility.samples > 0 ? (
                          <>
                            <dl className='grid grid-cols-2 border-y border-semi-color-border sm:grid-cols-4 xl:grid-cols-7'>
                              {geoVisibilityMetrics.map((metric, index) => (
                                <div
                                  key={metric.label}
                                  className={`min-w-0 px-3 py-3 ${
                                    index % 2 === 1
                                      ? 'border-l border-semi-color-border'
                                      : ''
                                  } ${
                                    index >= 2
                                      ? 'border-t border-semi-color-border sm:border-t-0'
                                      : ''
                                  } ${
                                    index > 0
                                      ? 'sm:border-l sm:border-semi-color-border'
                                      : ''
                                  } ${
                                    index >= 4
                                      ? 'sm:border-t sm:border-semi-color-border xl:border-t-0'
                                      : ''
                                  }`}
                                >
                                  <dt className='text-xs text-semi-color-text-2'>
                                    {metric.label}
                                  </dt>
                                  <dd className='mt-1 text-lg font-semibold tabular-nums text-semi-color-text-0'>
                                    {metric.value}
                                  </dd>
                                  <div className='truncate text-xs text-semi-color-text-2'>
                                    {metric.sub}
                                  </div>
                                </div>
                              ))}
                            </dl>

                            <div className='mt-4 overflow-x-auto'>
                              <table className='w-full min-w-[860px] table-fixed text-left text-sm'>
                                <thead className='border-b border-semi-color-border text-xs text-semi-color-text-2'>
                                  <tr>
                                    <th className='w-[180px] px-2 py-2 font-normal'>
                                      {t('平台端')}
                                    </th>
                                    <th className='px-2 py-2 font-normal'>
                                      {t('样本')}
                                    </th>
                                    <th className='px-2 py-2 font-normal'>
                                      {t('联网')}
                                    </th>
                                    <th className='px-2 py-2 font-normal'>
                                      {t('引用')}
                                    </th>
                                    <th className='px-2 py-2 font-normal'>
                                      {t('内容吸收')}
                                    </th>
                                    <th className='px-2 py-2 font-normal'>
                                      {t('品牌出现')}
                                    </th>
                                    <th className='px-2 py-2 font-normal'>
                                      {t('推荐')}
                                    </th>
                                    <th className='px-2 py-2 font-normal'>
                                      {t('价格正确')}
                                    </th>
                                  </tr>
                                </thead>
                                <tbody className='divide-y divide-semi-color-border'>
                                  {geoVisibility.platforms.map((row) => (
                                    <tr key={`${row.platform}:${row.surface}`}>
                                      <td className='px-2 py-2.5 font-medium'>
                                        {geoPlatformLabel(row.platform, t)}
                                        <Tag
                                          className='ml-2'
                                          size='small'
                                          color='grey'
                                        >
                                          {row.surface === 'app'
                                            ? 'App'
                                            : 'Web'}
                                        </Tag>
                                      </td>
                                      <td className='px-2 py-2.5 tabular-nums'>
                                        {formatNumber(row.samples)}
                                      </td>
                                      <td className='px-2 py-2.5 tabular-nums'>
                                        {formatOptionalPercent(row.search.rate)}
                                      </td>
                                      <td className='px-2 py-2.5 tabular-nums'>
                                        {formatOptionalPercent(
                                          row.citation.rate,
                                        )}
                                      </td>
                                      <td className='px-2 py-2.5 tabular-nums'>
                                        {formatOptionalPercent(
                                          row.absorption.rate,
                                        )}
                                      </td>
                                      <td className='px-2 py-2.5 tabular-nums'>
                                        {formatOptionalPercent(
                                          row.brandMention.rate,
                                        )}
                                      </td>
                                      <td className='px-2 py-2.5 tabular-nums'>
                                        {formatOptionalPercent(
                                          row.recommendation.rate,
                                        )}
                                      </td>
                                      <td className='px-2 py-2.5 tabular-nums'>
                                        {formatOptionalPercent(
                                          row.priceAccuracy.rate,
                                        )}
                                      </td>
                                    </tr>
                                  ))}
                                </tbody>
                              </table>
                            </div>
                          </>
                        ) : (
                          <div className='flex min-h-20 items-center justify-between gap-3 border-y border-semi-color-border px-3 py-3'>
                            <Text type='tertiary' size='small'>
                              {t('当前周期还没有外部 AI 回答采样')}
                            </Text>
                            <Button
                              size='small'
                              icon={<Plus size={14} />}
                              onClick={() => setGeoModalVisible(true)}
                            >
                              {t('新增样本')}
                            </Button>
                          </div>
                        )}
                      </section>

                      <section
                        aria-label={t('GEO 转化漏斗')}
                        className='border-b border-semi-color-border py-4'
                      >
                        <div className='mb-3 flex items-center justify-between gap-3'>
                          <div className='text-sm font-semibold'>
                            {t('从被访问到形成收入')}
                          </div>
                          <Text type='tertiary' size='small'>
                            {t('所选期间 · 步间转化')}
                          </Text>
                        </div>
                        <div className='overflow-x-auto'>
                          <div className='grid min-w-[720px] grid-cols-5 border-y border-semi-color-border'>
                            {geoReview.stages.map((step, index) => (
                              <div
                                key={step.key}
                                className={`relative min-h-[94px] px-3 py-3 ${
                                  index > 0
                                    ? 'border-l border-semi-color-border'
                                    : ''
                                }`}
                              >
                                <div className='mb-2 flex h-5 items-center gap-1 text-xs text-semi-color-text-2'>
                                  {index === 0 ? (
                                    t('流量起点')
                                  ) : (
                                    <>
                                      <ArrowRight size={12} strokeWidth={1.8} />
                                      {formatOptionalPercent(
                                        step.conversionFromPrevious,
                                      )}
                                    </>
                                  )}
                                </div>
                                <div className='text-xl font-semibold tabular-nums text-semi-color-text-0'>
                                  {formatNumber(step.count)}
                                </div>
                                <Text type='secondary' size='small'>
                                  {step.label}
                                </Text>
                              </div>
                            ))}
                          </div>
                        </div>
                      </section>

                      <div className='pt-4'>
                        <section
                          aria-label={t('答案页经营排行')}
                          className='min-w-0'
                        >
                          <div className='mb-3 flex items-center justify-between gap-3'>
                            <div className='text-sm font-semibold'>
                              {t('答案页经营排行')}
                            </div>
                            <Text type='tertiary' size='small'>
                              {t('按归因收入与付费结果排序')}
                            </Text>
                          </div>
                          <div className='hidden overflow-x-auto lg:block'>
                            <Table
                              size='small'
                              style={{ minWidth: 870 }}
                              rowKey='slug'
                              columns={geoPageColumns}
                              dataSource={geoReview.pages}
                              pagination={false}
                            />
                          </div>
                          <div className='divide-y divide-semi-color-border border-y border-semi-color-border lg:hidden'>
                            {geoReview.pages.map((page) => {
                              const pageStatus = geoStatusMeta(
                                page.status,
                                t,
                                brandName,
                              );
                              return (
                                <article key={page.slug} className='py-3'>
                                  <div className='flex min-w-0 items-center gap-2'>
                                    <a
                                      className='min-w-0 flex-1 text-semi-color-text-0 hover:text-semi-color-primary'
                                      href={`/answers/${encodeURIComponent(
                                        page.slug,
                                      )}`}
                                      target='_blank'
                                      rel='noreferrer'
                                    >
                                      <span className='flex items-center gap-1.5'>
                                        <Text
                                          ellipsis={{ showTooltip: true }}
                                          style={{ maxWidth: '100%' }}
                                        >
                                          {page.title || page.slug}
                                        </Text>
                                        <ExternalLink
                                          className='shrink-0'
                                          size={12}
                                          strokeWidth={1.8}
                                        />
                                      </span>
                                    </a>
                                    <Tag
                                      className='shrink-0'
                                      size='small'
                                      color={pageStatus.tagColor}
                                    >
                                      {pageStatus.label}
                                    </Tag>
                                  </div>
                                  <Text type='tertiary' size='small'>
                                    /answers/{page.slug}
                                  </Text>
                                  <dl className='mt-3 grid grid-cols-2 border-y border-semi-color-border'>
                                    <div className='min-w-0 py-2 pr-3'>
                                      <dt className='text-xs text-semi-color-text-2'>
                                        {t('发现 / 访问')}
                                      </dt>
                                      <dd className='mt-0.5 text-sm font-medium tabular-nums'>
                                        {formatNumber(page.agent_fetches)} /{' '}
                                        {formatNumber(page.views)}
                                      </dd>
                                    </div>
                                    <div className='min-w-0 border-l border-semi-color-border py-2 pl-3'>
                                      <dt className='text-xs text-semi-color-text-2'>
                                        {t('点击')} / {t('注册')}
                                      </dt>
                                      <dd className='mt-0.5 text-sm font-medium tabular-nums'>
                                        {formatOptionalPercent(page.ctaRate)} /{' '}
                                        {formatOptionalPercent(
                                          page.registrationRate,
                                        )}
                                      </dd>
                                    </div>
                                    <div className='min-w-0 border-t border-semi-color-border py-2 pr-3'>
                                      <dt className='text-xs text-semi-color-text-2'>
                                        {t('首次成功 / 付费')}
                                      </dt>
                                      <dd className='mt-0.5 text-sm font-medium tabular-nums'>
                                        {formatNumber(
                                          page.first_successful_requests,
                                        )}{' '}
                                        / {formatNumber(page.paid_users)}
                                      </dd>
                                    </div>
                                    <div className='min-w-0 border-l border-t border-semi-color-border py-2 pl-3'>
                                      <dt className='text-xs text-semi-color-text-2'>
                                        {t('归因收入')}
                                      </dt>
                                      <dd className='mt-0.5 text-sm font-semibold tabular-nums'>
                                        {formatMoney(
                                          page.revenue_cny_equivalent,
                                        )}
                                      </dd>
                                    </div>
                                  </dl>
                                </article>
                              );
                            })}
                          </div>
                        </section>

                        <div className='mt-4 grid grid-cols-1 border-t border-semi-color-border pt-4 lg:grid-cols-2 lg:gap-0'>
                          <section
                            aria-label={t('AI 引荐来源')}
                            className='min-w-0 lg:pr-5'
                          >
                            <div className='mb-2 flex items-center justify-between gap-3'>
                              <div className='text-sm font-semibold'>
                                {t('AI / 答案页引荐')}
                              </div>
                              <Text type='tertiary' size='small'>
                                {t('来源归因')}
                              </Text>
                            </div>
                            {geoReview.referralSources.length ? (
                              <div className='divide-y divide-semi-color-border'>
                                {geoReview.referralSources
                                  .slice(0, 5)
                                  .map((source) => (
                                    <div
                                      key={[
                                        source.source,
                                        source.campaign,
                                        source.ad_id,
                                      ]
                                        .filter(Boolean)
                                        .join(':')}
                                      className='flex min-h-12 items-center justify-between gap-3 py-2'
                                    >
                                      <div className='min-w-0'>
                                        <Text
                                          ellipsis={{ showTooltip: true }}
                                          style={{ maxWidth: 170 }}
                                        >
                                          {source.source}
                                        </Text>
                                        <div className='text-xs text-semi-color-text-2'>
                                          {t('访问')}{' '}
                                          {formatNumber(source.visits)}
                                          {' · '}
                                          {t('注册')}{' '}
                                          {formatNumber(source.registrations)}
                                        </div>
                                      </div>
                                      <div className='shrink-0 text-right'>
                                        <div className='font-medium tabular-nums'>
                                          {formatMoney(
                                            source.revenue_cny_equivalent,
                                          )}
                                        </div>
                                        <Text type='tertiary' size='small'>
                                          {t('付费')}{' '}
                                          {formatNumber(source.paid_users)}
                                        </Text>
                                      </div>
                                    </div>
                                  ))}
                              </div>
                            ) : (
                              <Text type='tertiary' size='small'>
                                {t('本期暂无可识别的 AI 引荐来源')}
                              </Text>
                            )}
                          </section>

                          <section
                            aria-label={t('Agent 抓取来源')}
                            className='mt-4 border-t border-semi-color-border pt-4 lg:mt-0 lg:border-l lg:border-t-0 lg:pl-5 lg:pt-0'
                          >
                            <div className='mb-2 flex items-center justify-between gap-3'>
                              <div className='text-sm font-semibold'>
                                {t('Agent 抓取来源')}
                              </div>
                              <Text type='tertiary' size='small'>
                                Top 5
                              </Text>
                            </div>
                            {geoReview.crawlers.length ? (
                              <div className='divide-y divide-semi-color-border'>
                                {geoReview.crawlers
                                  .slice(0, 5)
                                  .map((crawler) => (
                                    <div
                                      key={crawler.name}
                                      className='flex min-h-12 items-center justify-between gap-3 py-2'
                                    >
                                      <Text
                                        ellipsis={{ showTooltip: true }}
                                        style={{ maxWidth: 170 }}
                                      >
                                        {crawler.name}
                                      </Text>
                                      <div className='shrink-0 text-right'>
                                        <div className='font-medium tabular-nums'>
                                          {formatNumber(crawler.requests)}
                                        </div>
                                        <Text type='tertiary' size='small'>
                                          {formatDateTime(crawler.last_seen_at)}
                                        </Text>
                                      </div>
                                    </div>
                                  ))}
                              </div>
                            ) : (
                              <Text type='tertiary' size='small'>
                                {t('本期暂无可识别的 Agent 抓取来源')}
                              </Text>
                            )}
                          </section>
                        </div>
                      </div>

                      <div className='mt-4 border-t border-semi-color-border pt-3'>
                        <Text type='tertiary' size='small'>
                          {t(
                            '答案页收入使用注册归因中保留的答案页触点；步间比例按所选期间事件计算，跨期转化可能超过 100%。',
                          )}
                        </Text>
                      </div>
                    </>
                  ) : (
                    <div className='flex min-h-[180px] flex-col items-center justify-center px-4 text-center'>
                      <div className='mb-3 flex h-10 w-10 items-center justify-center rounded-md bg-semi-color-fill-0 text-semi-color-text-2'>
                        <Bot size={19} strokeWidth={1.8} />
                      </div>
                      <div className='font-medium'>
                        {t('当前日期范围内暂无 GEO 经营信号')}
                      </div>
                      <Text type='secondary' size='small'>
                        {t(
                          '录入外部 AI 回答采样，或等待答案页访问、Agent 抓取与用户转化后形成经营判断。',
                        )}
                      </Text>
                    </div>
                  )}
                </Card>
              </div>
            )}

            <div
              className='mb-4 grid grid-cols-1 gap-4'
              data-testid='business-acquisition-cost-grid'
            >
              {activeTab === 'acquisition' && (
                <div className='min-w-0'>
                  <Card
                    title={t('获客与投流效果')}
                    style={{ height: '100%' }}
                    headerExtraContent={
                      <Text type='secondary' size='small'>
                        Top 5
                      </Text>
                    }
                  >
                    <div className='mb-3 grid grid-cols-2 border-y border-semi-color-border sm:grid-cols-4'>
                      {acquisitionPrimaryMetrics.map((metric, index) => (
                        <div
                          key={metric.label}
                          className={`min-w-0 px-3 py-3 ${
                            index % 2 !== 0
                              ? 'border-l border-semi-color-border'
                              : ''
                          } ${
                            index > 1
                              ? 'border-t border-semi-color-border sm:border-t-0'
                              : ''
                          } ${
                            index > 0
                              ? 'sm:border-l sm:border-semi-color-border'
                              : ''
                          }`}
                        >
                          <Text type='secondary' size='small'>
                            {metric.label}
                          </Text>
                          <div className='mt-1 text-xl font-semibold tabular-nums'>
                            {metric.value}
                          </div>
                        </div>
                      ))}
                    </div>
                    <div className='overflow-x-auto'>
                      <Table
                        size='small'
                        style={{ minWidth: 670 }}
                        rowKey={(record) =>
                          [record.source, record.campaign, record.ad_id]
                            .filter(Boolean)
                            .join(':')
                        }
                        columns={sourceColumns}
                        dataSource={visibleSourceROI}
                        pagination={false}
                        empty={
                          <Empty
                            title={t('当前日期范围内暂无可识别获客渠道')}
                            description={t('direct 与系统链路已从主表隐藏')}
                          />
                        }
                      />
                    </div>
                    {unattributedSources.length > 0 && (
                      <div className='mt-3 flex items-center justify-between gap-3 border-t border-semi-color-border pt-3'>
                        <Text type='tertiary' size='small'>
                          {t('未识别来源')}：
                          {formatNumber(unattributedSummary.visits)}{' '}
                          {t('次访问')}
                          {unattributedVisitRate !== null
                            ? ` (${formatPercent(unattributedVisitRate)})`
                            : ''}
                        </Text>
                        <Button
                          size='small'
                          theme='borderless'
                          onClick={() =>
                            setShowUnattributedSources((visible) => !visible)
                          }
                        >
                          {showUnattributedSources
                            ? t('隐藏 direct')
                            : t('查看 direct')}
                        </Button>
                      </div>
                    )}
                  </Card>
                </div>
              )}
              {activeTab === 'overview' && (
                <div className='min-w-0'>
                  <Card
                    title={
                      costsAllocated
                        ? t('成本与现金结构')
                        : dedicatedBeefTV
                          ? t('成本记录')
                          : t('成本尚未按市场分池')
                    }
                    style={{ height: '100%' }}
                    headerExtraContent={
                      <Text type='secondary' size='small'>
                        {t('飞书最近同步')}：{costSyncedAt}
                      </Text>
                    }
                  >
                    {costsAllocated ? (
                      <>
                        <div className='mb-3 grid grid-cols-3 border-y border-semi-color-border'>
                          {costStructureMetrics.map((metric, index) => (
                            <div
                              key={metric.label}
                              className={`min-w-0 px-3 py-3 ${
                                index > 0
                                  ? 'border-l border-semi-color-border'
                                  : ''
                              }`}
                            >
                              <Text type='secondary' size='small'>
                                {metric.label}
                              </Text>
                              <div className='mt-1 truncate text-base font-semibold tabular-nums sm:text-xl'>
                                {metric.value}
                              </div>
                              {metric.sub && (
                                <div className='mt-1 truncate'>
                                  <Text type='tertiary' size='small'>
                                    {metric.sub}
                                  </Text>
                                </div>
                              )}
                            </div>
                          ))}
                        </div>
                        <div className='overflow-x-auto'>
                          <Table
                            size='middle'
                            style={{ minWidth: 700 }}
                            rowKey='key'
                            columns={costBreakdownColumns}
                            dataSource={costBreakdowns}
                            pagination={false}
                            empty={<Empty />}
                          />
                        </div>
                      </>
                    ) : (
                      <div className='rounded-lg border border-semi-color-border bg-semi-color-fill-0 px-4 py-4'>
                        <Text>
                          {dedicatedBeefTV
                            ? t(
                                '当前暂无已归集的成本记录，可在右上角新增成本或同步飞书成本记录。',
                              )
                            : t(
                                '当前成本分录没有 market 字段，本页不会把合并成本伪分配给国内或海外。请在合并经营查看成本和毛利。',
                              )}
                        </Text>
                      </div>
                    )}
                  </Card>
                </div>
              )}
            </div>

            {activeTab === 'overview' && (
              <div className='mb-4 grid grid-cols-1 gap-4 xl:grid-cols-2 2xl:grid-cols-[minmax(0,6fr)_minmax(0,3fr)_minmax(0,3fr)]'>
                <div className='min-w-0'>
                  <Card title={t('收入构成')} style={{ height: '100%' }}>
                    <div className='space-y-4'>
                      <div>
                        <div className='mb-2'>
                          <Text type='secondary' size='small'>
                            {t('按产品类型')}
                          </Text>
                        </div>
                        {renderCompositionList(
                          productTypeBreakdown,
                          productTypeRevenueTotal,
                        )}
                      </div>
                      <div>
                        <div className='mb-2'>
                          <Text type='secondary' size='small'>
                            {t('按支付方式')}
                          </Text>
                        </div>
                        {renderCompositionList(
                          paymentMethodBreakdown,
                          paymentRevenueTotal,
                        )}
                      </div>
                    </div>
                  </Card>
                </div>
                <div className='min-w-0'>
                  <Card
                    title={t('模型消耗排行')}
                    style={{ height: '100%' }}
                    headerExtraContent={
                      <Text type='secondary' size='small'>
                        Top 10
                      </Text>
                    }
                  >
                    <Table
                      size='small'
                      rowKey='key'
                      pagination={false}
                      columns={rankingColumns(t('模型'))}
                      dataSource={modelBreakdown}
                      scroll={{ x: 'max-content' }}
                      empty={<Empty />}
                    />
                  </Card>
                </div>
                <div className='min-w-0'>
                  <Card
                    title={t('渠道消耗排行')}
                    style={{ height: '100%' }}
                    headerExtraContent={
                      <Text type='secondary' size='small'>
                        Top 10
                      </Text>
                    }
                  >
                    <Table
                      size='small'
                      rowKey='key'
                      pagination={false}
                      columns={rankingColumns(t('渠道'))}
                      dataSource={channelBreakdown}
                      scroll={{ x: 'max-content' }}
                      empty={<Empty />}
                    />
                  </Card>
                </div>
              </div>
            )}

            <div className='grid grid-cols-1 gap-4 xl:grid-cols-2'>
              {activeTab === 'overview' && (
                <div className='min-w-0'>
                  <Card
                    title={t('成本与现金事件快照')}
                    headerExtraContent={
                      <Text type='secondary' size='small'>
                        {t('飞书最近同步')}：{costSyncedAt}
                      </Text>
                    }
                  >
                    <Table
                      size='small'
                      rowKey='id'
                      columns={costColumns}
                      dataSource={costs}
                      loading={costLoading}
                      pagination={false}
                      scroll={{ x: 'max-content' }}
                      empty={<Empty />}
                    />
                  </Card>
                </div>
              )}
              {activeTab === 'acquisition' && (
                <div className='min-w-0'>
                  <Card title={t('数据可用性')}>
                    <div className='space-y-3'>
                      <div className='rounded-md border border-semi-color-border px-3 py-2'>
                        <div className='font-medium'>{t('采集窗口')}</div>
                        <div className='mt-2 grid grid-cols-1 gap-2 sm:grid-cols-2'>
                          <div>
                            <Text type='secondary' size='small'>
                              {t('首条归因事件')}
                            </Text>
                            <div className='font-semibold'>
                              {attributionStartedAt}
                            </div>
                          </div>
                          <div>
                            <Text type='secondary' size='small'>
                              {t('飞书最近同步')}
                            </Text>
                            <div className='font-semibold'>{costSyncedAt}</div>
                          </div>
                        </div>
                      </div>
                      {[
                        [
                          t('流量'),
                          dataQuality.traffic_available,
                          dataQuality.traffic_note,
                        ],
                        [
                          t('注册'),
                          dataQuality.register_available,
                          dataQuality.register_note,
                        ],
                        [
                          t('归因'),
                          dataQuality.attribution_available,
                          dataQuality.attribution_note,
                        ],
                        [
                          t('成本'),
                          dataQuality.cost_available,
                          dataQuality.cost_note,
                        ],
                      ].map(([label, ok, note]) => (
                        <div
                          key={label}
                          className='flex items-start justify-between gap-3 rounded-md border border-semi-color-border px-3 py-2'
                        >
                          <div>
                            <div className='font-medium'>{label}</div>
                            <Text type='secondary' size='small'>
                              {note}
                            </Text>
                          </div>
                          <Tag color={ok ? 'green' : 'grey'}>
                            {ok ? t('可用') : t('暂无')}
                          </Tag>
                        </div>
                      ))}
                    </div>
                  </Card>
                </div>
              )}
            </div>
          </>
        )}
      </Spin>

      <Modal
        title={costForm.id ? t('编辑成本') : t('新增成本')}
        visible={costModalVisible}
        onCancel={() => setCostModalVisible(false)}
        onOk={saveCost}
        confirmLoading={costLoading}
      >
        <div className='space-y-3'>
          <div className='space-y-1'>
            <Text type='secondary'>{t('日期')}</Text>
            <Input
              type='date'
              value={costForm.date}
              onChange={(date) => setCostForm((prev) => ({ ...prev, date }))}
            />
          </div>
          <div className='space-y-1'>
            <Text type='secondary'>{t('类别')}</Text>
            <Input
              value={costForm.category}
              onChange={(category) =>
                setCostForm((prev) => ({ ...prev, category }))
              }
              placeholder={t('类别，如 广告 / 投放 / 渠道费用')}
            />
          </div>
          <div className='space-y-1'>
            <Text type='secondary'>{t('来源')}</Text>
            <Input
              value={costForm.source}
              onChange={(source) =>
                setCostForm((prev) => ({ ...prev, source }))
              }
              placeholder={t('来源，如 飞书成本中心 / 手工现金 / 广告渠道A')}
            />
          </div>
          <div className='space-y-1'>
            <Text type='secondary'>{t('金额（CNY）')}</Text>
            <InputNumber
              value={costForm.amount_cny}
              min={0}
              precision={2}
              onChange={(amount) =>
                setCostForm((prev) => ({ ...prev, amount_cny: amount }))
              }
              prefix='¥'
              style={{ width: '100%' }}
            />
          </div>
          <div className='space-y-1'>
            <Text type='secondary'>{t('方向')}</Text>
            <Select
              value={costForm.direction || 'expense'}
              optionList={directionOptions}
              onChange={(direction) =>
                setCostForm((prev) => ({ ...prev, direction }))
              }
              style={{ width: '100%' }}
            />
          </div>
          <div className='space-y-1'>
            <Text type='secondary'>{t('状态')}</Text>
            <Select
              value={costForm.status}
              optionList={statusOptions}
              onChange={(status) =>
                setCostForm((prev) => ({ ...prev, status }))
              }
              style={{ width: '100%' }}
            />
          </div>
          <div className='space-y-1'>
            <Text type='secondary'>{t('外部链接')}</Text>
            <Input
              value={costForm.external_link}
              onChange={(external_link) =>
                setCostForm((prev) => ({ ...prev, external_link }))
              }
              placeholder={t('飞书或外部凭证链接')}
            />
          </div>
          <div className='space-y-1'>
            <Text type='secondary'>{t('备注')}</Text>
            <TextArea
              value={costForm.remark}
              onChange={(remark) =>
                setCostForm((prev) => ({ ...prev, remark }))
              }
              placeholder={t('备注')}
              autosize
            />
          </div>
        </div>
      </Modal>
      <GEOObservationModal
        visible={geoModalVisible}
        brandName={brandName}
        onCancel={() => setGeoModalVisible(false)}
        onSaved={() => loadData({ forceRefresh: true })}
      />
    </div>
  );
};

export default Business;
