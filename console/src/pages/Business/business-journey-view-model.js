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

import { BUSINESS_TIMEZONE } from './business-view-model';

/** 与经营复盘其它页保持一致：5 分钟内复用缓存 */
export const JOURNEY_CACHE_TTL_MS = 5 * 60 * 1000;
export const JOURNEY_PAGE_SIZE_OPTIONS = [20, 50, 100];

export const JOURNEY_MARKET_LABELS = {
  consolidated: '合并经营',
  domestic: '国内业务',
  global: '海外业务',
  enterprise: '企业业务',
};

export const JOURNEY_SEGMENT_OPTIONS = [
  { value: 'all', label: '全部' },
  { value: 'anonymous', label: '匿名访客' },
  { value: 'registered', label: '已注册' },
  { value: 'registered_no_success', label: '已注册未调用' },
  { value: 'success_unpaid', label: '已调用未付费' },
  { value: 'failed', label: '遇到失败' },
  { value: 'stalled', label: '观察期后未继续' },
  { value: 'paid', label: '已付费' },
];

const JOURNEY_STAGE_TAG_COLORS = {
  visit: 'blue',
  interest: 'cyan',
  register: 'violet',
  first_call: 'teal',
  paid: 'green',
};

export function stageColor(key) {
  return JOURNEY_STAGE_TAG_COLORS[key] || 'grey';
}

/** 后端 stages 是标签的唯一来源，缺失时才回退到 key */
export function buildStageLabels(...collections) {
  const labels = {};
  collections.forEach((collection) => {
    (collection || []).forEach((stage) => {
      if (stage?.key && !labels[stage.key]) {
        labels[stage.key] = stage.label || stage.key;
      }
    });
  });
  return labels;
}

export function formatNumber(value) {
  return Number(value || 0).toLocaleString('zh-CN');
}

export function formatPercent(value) {
  if (value === null || value === undefined || value === '') return '-';
  const n = Number(value);
  if (!Number.isFinite(n)) return '-';
  return `${(n * 100).toFixed(1)}%`;
}

export function toDate(value) {
  const seconds = Number(value);
  if (!seconds) return null;
  const date = new Date(seconds * 1000);
  return Number.isNaN(date.getTime()) ? null : date;
}

/** 时间戳按经营复盘口径（北京时间）渲染 */
export function formatDateTime(value, fallback, timeZone = BUSINESS_TIMEZONE) {
  const date = toDate(value);
  if (!date) return fallback;
  return date.toLocaleString('zh-CN', {
    timeZone,
    hour12: false,
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  });
}

export function formatClock(value, timeZone = BUSINESS_TIMEZONE) {
  const date = toDate(value);
  if (!date) return '--:--:--';
  return date.toLocaleTimeString('zh-CN', {
    timeZone,
    hour12: false,
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  });
}

export function formatAmount(value, symbol) {
  return `${symbol}${Number(value || 0).toLocaleString('zh-CN', {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  })}`;
}

/** Mixed-market rows retain both currencies. A zero balance never changes currency. */
export function paidAmountLabel(record, period = false) {
  const prefix = period ? 'period_paid_amount_' : 'paid_amount_';
  const usd = Number(record?.[`${prefix}usd`] || 0);
  const cny = Number(record?.[`${prefix}cny`] || 0);
  if (record?.market === 'global') return formatAmount(usd, '$');
  if (['domestic', 'enterprise'].includes(record?.market))
    return formatAmount(cny, '¥');
  if (usd && cny)
    return `${formatAmount(usd, '$')} / ${formatAmount(cny, '¥')}`;
  return cny ? formatAmount(cny, '¥') : formatAmount(usd, '$');
}

export function refundAmountLabel(record) {
  return paidAmountLabel({
    ...record,
    paid_amount_usd: record?.refunded_amount_usd,
    paid_amount_cny: record?.refunded_amount_cny,
  });
}

export const JOURNEY_FUNNELS = [
  { value: 'registration', label: '首次访问 → 注册' },
  { value: 'activation', label: '注册 → 首次成功调用' },
  { value: 'payment', label: '注册 → 首次付款' },
  { value: 'checkout', label: '打开 Billing → 支付成功' },
];

export const JOURNEY_RESULTS = {
  success: ['成功', 'green'],
  failure: ['失败', 'red'],
  failed: ['失败', 'red'],
  error: ['失败', 'red'],
  pending: ['处理中', 'orange'],
  click: ['点击', 'grey'],
  attempt: ['尝试', 'grey'],
};

export function eventTime(event) {
  return Number(event.occurred_at_ms || Number(event.created_at || 0) * 1000);
}

export function mergeTimelinePage(previous, next) {
  const seen = new Set();
  const events = [...(previous?.events || []), ...(next?.events || [])].filter(
    (event) => {
      const key = event.event_id || event.id;
      if (!key) return true;
      if (seen.has(key)) return false;
      seen.add(key);
      return true;
    },
  );
  return { ...previous, ...next, events };
}

export function groupTimelineSessions(events) {
  const groups = new Map();
  for (const event of sortTimelineEvents(events)) {
    const key = event.session_id || 'unknown';
    if (!groups.has(key))
      groups.set(key, { key, events: [], startedAt: eventTime(event) / 1000 });
    groups.get(key).events.push(event);
  }
  return [...groups.values()];
}

export function retentionCellState(cell, size) {
  if (!Number(size)) return 'empty';
  if (!cell || !Number(cell.eligible)) return 'pending';
  if (cell.rate === null || cell.rate === undefined) return 'missing';
  return 'ready';
}

export function truncateId(value) {
  const text = String(value || '');
  if (text.length <= 14) return text;
  return `${text.slice(0, 8)}…${text.slice(-4)}`;
}

/** 时间线始终按事件发生顺序展示，不依赖接口顺序 */
export function sortTimelineEvents(events) {
  return (events || []).slice().sort((a, b) => {
    const time = eventTime(a) - eventTime(b);
    if (time) return time;
    const sa = String(a.session_id || ''),
      sb = String(b.session_id || '');
    if (sa !== sb) return sa < sb ? -1 : 1;
    const sequence = Number(a.sequence || 0) - Number(b.sequence || 0);
    if (sequence) return sequence;
    if (a.id && b.id) return Number(a.id) - Number(b.id);
    return String(a.event_id || '').localeCompare(String(b.event_id || ''));
  });
}

/** Server action labels may include a path, amount or button name. Translate the stable prefix. */
export function translateJourneyLabel(value, t) {
  const label = String(value || '');
  for (const [prefix, key] of [
    ['操作未完成（页面反馈）：', '操作未完成（页面反馈）：{{target}}'],
    ['看到入口 ', '看到入口 {{target}}'],
    ['点击入口 ', '点击入口 {{target}}'],
    ['点击 ', '点击 {{target}}'],
    ['访问 ', '访问 {{target}}'],
    ['充值 ', '充值 {{target}}'],
    ['订阅 ', '订阅 {{target}}'],
  ]) {
    if (label.startsWith(prefix))
      return t(key, { target: t(label.slice(prefix.length)) });
  }
  return t(label);
}
