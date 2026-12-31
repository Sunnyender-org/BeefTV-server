import UsageTrendChart from '../../../components/workspace/UsageTrendChart';
import FeedbackState from '../../../components/workspace/FeedbackState';
import RecordPagination from '../../../components/workspace/RecordPagination';
import RecordSummaryStrip from '../../../components/workspace/RecordSummaryStrip';
import DisclosureIcon from '../../../components/workspace/DisclosureIcon';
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

import React, { useEffect, useState, useRef } from 'react';
import { useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { globalDocsOrigin } from './site-context';
import { RefreshCw } from 'lucide-react';
import { API } from './runtime';
import { isBeefTVGlobalHost, isBeefTVSite } from '../../../helpers/site-brand';
import { formatEnterpriseQuota, getQuotaPerUnit, renderQuota } from './runtime';
import { copy, showError, showSuccess } from '../../../helpers/utils.jsx';
import { loadAllApiKeys } from './api-key-list.mjs';
import { videoSecondBillingLabel } from '../../../helpers/task-log-billing';
import { getLogOther } from '../../../helpers/log.js';
import {
  formatEstimatedChargeLabel,
  formatObservedTokenSummary,
} from '../../../helpers/usage-quality.js';
import {
  RATE_PER_MILLION_TOKENS,
  RATE_PER_REQUEST,
  RATE_PER_THOUSAND_CALLS,
  RECEIPT_KIND_ESTIMATED,
  RECEIPT_KIND_UNAVAILABLE,
  buildUsageReceipt,
} from '../../../helpers/usage-receipt-lines.js';
import { normalizePageItems } from './global-console-state.js';
import '../../GlobalConsole/global-console.css';
import './enterprise-interactions.css';

const IS_GLOBAL_EN = isBeefTVGlobalHost();

const COPY = IS_GLOBAL_EN ? {
  refunded: 'Refunded to wallet',
  refundAmount: 'Refunded amount',
  copyRequest: 'Copy request ID',
  copy: 'Copy',
  pagination: 'Usage pagination',
  previous: 'Previous',
  next: 'Next',
  pageLabel: (total, page, pages) =>
    `${total} total · Page ${page} / ${pages}`,
  failedCharge: 'Request failed · Charge unconfirmed',
  failedChargeHint: 'An API error does not mean you were charged or refunded.',
  apiExample: 'Example request',
  spendError: 'Failed to load spend. Please refresh and try again.',
  taskReserved: 'Held',
  taskId: 'Task ID:',
  previousMonth: 'Previous month',
  nextMonth: 'Next month',
  clear: 'Clear',
  today: 'Today',
  refresh: 'Refresh usage',
  apply: 'Apply',
  reset: 'Reset',
  summaryAria: 'Filtered spend summary',
  summaryTotalSpend: 'Total spend',
  summaryRecordCount: 'Records',
  summaryScope: 'Range',
  summaryError: 'Summary unavailable',
  defaultRangeLabel: 'Last 30 days',
  title: 'Usage',
  time: 'Time',
  request: 'Request',
  model: 'Model',
  tokenLabel: 'Tokens',
  cost: 'Cost',
  emptyTitle: 'No usage records yet',
  loading: 'Loading usage…',
  empty: 'No usage records in the last 30 days. Usage appears here after your first request.',
  tokens: 'tokens',
  estimated: 'Estimated usage',
  unknownToken: '—',
  quickstartCta: 'View docs',
  chartTitle: 'Daily spend',
  chartSubtitle: 'Last 14 days',
  requests: (count) => {
    const value = Number(count || 0);
    return `${value} ${value === 1 ? 'request' : 'requests'}`;
  },
  breakdownShow: 'Show breakdown',
  breakdownHide: 'Hide breakdown',
  breakdownTitle: 'Cost breakdown',
  breakdownTotal: 'Actual charge',
  breakdownEstimated: 'Settled from estimated usage; line items unavailable.',
  breakdownUnavailable: 'No line-item breakdown for this request. Amount shown is the actual charge.',
  turnMultiCall: 'Includes all model calls in this turn.',
  turnAbandoned: 'Turn interrupted; settled from estimated hold.',
  estimatedDetail: {
    estimated: 'Estimated usage',
    output: 'Output tokens',
    completedSearches: 'Completed searches',
    searchRequests: 'Search requests',
  },
  lineLabels: {
    input: 'Input',
    cache_read: 'Cache read',
    cache_write: 'Cache write',
    cache_write_5m: 'Cache write (5m)',
    cache_write_1h: 'Cache write (1h)',
    image_input: 'Image input',
    audio_input: 'Audio input',
    output: 'Output',
    per_request: 'Per request',
    web_search: 'Web search',
    file_search: 'File search',
    image_generation: 'Image generation',
    adjustment: 'Adjustment',
  },
  rateUnits: {
    [RATE_PER_MILLION_TOKENS]: '/ 1M tokens',
    [RATE_PER_REQUEST]: '/ request',
    [RATE_PER_THOUSAND_CALLS]: '/ 1K calls',
  },
  quantityUnits: {
    tokens: (n) => (n === 1 ? 'token' : 'tokens'),
    requests: (n) => (n === 1 ? 'request' : 'requests'),
    calls: (n) => (n === 1 ? 'call' : 'calls'),
  },
  surcharge: (surcharge) =>
    `Long-context pricing: ${formatCount(surcharge.contextTokens)} tokens (over ${formatCount(surcharge.thresholdTokens)} threshold). Multipliers: input ${surcharge.inputRatio}, cache ${surcharge.cacheRatio}, output ${surcharge.outputRatio}.`,
} : {
  refunded: '费用已退回钱包',
  refundAmount: '退回金额',
  copyRequest: '复制请求编号',
  copy: '复制',
  pagination: '用量分页',
  previous: '上一页',
  next: '下一页',
  pageLabel: (total, page, pages) =>
    `共 ${total} 条 · 第 ${page} / ${pages} 页`,
  failedCharge: '请求失败，费用尚未确认',
  failedChargeHint: '调用报错不代表已扣费或已退款。',
  apiExample: '请求示例',
  spendError: '读取消耗失败，请刷新重试。',
  taskReserved: '已预扣',
  taskId: '任务编号：',
  previousMonth: '上个月',
  nextMonth: '下个月',
  clear: '清除',
  today: '今天',
  refresh: '刷新用量',
  apply: '应用',
  reset: '重置',
  summaryAria: '当前筛选消耗汇总',
  summaryTotalSpend: '消耗总额',
  summaryRecordCount: '记录条数',
  summaryScope: '统计范围',
  summaryError: '汇总暂不可用',
  defaultRangeLabel: '近 30 天',
  title: '用量记录',
  time: '时间',
  request: '请求',
  model: '模型',
  tokenLabel: 'Tokens',
  cost: '费用',
  emptyTitle: '暂无调用记录',
  loading: '正在读取用量…',
  empty: '近 30 天暂无调用记录。首次调用后，可在这里查看用量。',
  tokens: 'tokens',
  estimated: '按估算用量结算',
  unknownToken: '—',
  quickstartCta: '查看接入文档',
  chartTitle: '每日消耗',
  chartSubtitle: '最近 14 天',
  requests: (count) => {
    const value = Number(count || 0);
    return `${value} 次调用`;
  },
  breakdownShow: '查看费用明细',
  breakdownHide: '收起费用明细',
  breakdownTitle: '费用明细',
  breakdownTotal: '实际扣费',
  breakdownEstimated: '本次按估算用量结算，不展示单项价格。',
  breakdownUnavailable: '此请求暂无逐项明细，显示金额为实际扣费。',
  turnMultiCall: '本次费用包含该回合的全部模型调用。',
  turnAbandoned: '该回合未完成，按预扣估算结算。',
  estimatedDetail: {
    estimated: '估算用量',
    output: '输出 Tokens',
    completedSearches: '已完成搜索',
    searchRequests: '搜索请求',
  },
  lineLabels: {
    input: '输入',
    cache_read: '缓存读取',
    cache_write: '缓存写入',
    cache_write_5m: '缓存写入（5 分钟）',
    cache_write_1h: '缓存写入（1 小时）',
    image_input: '图像输入',
    audio_input: '音频输入',
    output: '输出',
    per_request: '按次',
    web_search: '网页搜索',
    file_search: '文件搜索',
    image_generation: '图像生成',
    adjustment: '调整',
  },
  rateUnits: {
    [RATE_PER_MILLION_TOKENS]: '每百万 Tokens',
    [RATE_PER_REQUEST]: '每次',
    [RATE_PER_THOUSAND_CALLS]: '每千次',
  },
  quantityUnits: {
    tokens: (n) => (n === 1 ? 'token' : 'tokens'),
    requests: (n) => '次请求',
    calls: (n) => '次调用',
  },
  surcharge: (surcharge) =>
    `长上下文计价：上下文 ${formatCount(surcharge.contextTokens)} Tokens，超过 ${formatCount(surcharge.thresholdTokens)} 阈值。输入、缓存和输出倍率分别为 ${surcharge.inputRatio}、${surcharge.cacheRatio}、${surcharge.outputRatio}。`,
};

const formatCount = (value) => Number(value || 0).toLocaleString(IS_GLOBAL_EN ? 'en-US' : 'zh-CN');

export const formatUsdAmount = (usd) => {
  const value = Number(usd || 0);
  const sign = value < 0 ? '-' : '';
  return `${sign}${IS_GLOBAL_EN ? '$' : '¥'}${Math.abs(value).toFixed(6)}`;
};

// Unit prices keep at least two decimals and drop noise beyond what the
// pricebook actually set: $3.00, $0.28, $0.028, $0.000198.
export const formatUsdRate = (usd) => {
  const value = Number(usd || 0);
  const fixed = Math.abs(value).toFixed(6);
  const trimmed = fixed.replace(/(\.\d{2}\d*?)0+$/, '$1');
  return `${value < 0 ? '-' : ''}${IS_GLOBAL_EN ? '$' : '¥'}${trimmed}`;
};

const MONTHS = IS_GLOBAL_EN
  ? ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec']
  : ['1月', '2月', '3月', '4月', '5月', '6月', '7月', '8月', '9月', '10月', '11月', '12月'];

export const DAILY_USAGE_DAYS = 14;
const DAY_MS = 24 * 60 * 60 * 1000;

export const formatGlobalUsageCost = (quota) => formatEnterpriseQuota(quota);

export const formatGlobalUsageSpend = (quota) =>
  renderQuota(Number(quota || 0), 2);

const utcDayStartMs = (ms) => {
  const date = new Date(ms);
  return Date.UTC(date.getUTCFullYear(), date.getUTCMonth(), date.getUTCDate());
};

const formatUtcDayLabel = (ms) => {
  const date = new Date(ms);
  return `${date.getUTCDate()} ${MONTHS[date.getUTCMonth()]}`;
};

const asQuotaRows = (payload) => (Array.isArray(payload) ? payload : []);

export const buildDailyUsageBars = (
  rows,
  nowMs = Date.now(),
  dayCount = DAILY_USAGE_DAYS,
) => {
  const todayStart = utcDayStartMs(nowMs);
  const startMs = todayStart - (dayCount - 1) * DAY_MS;
  const days = Array.from({ length: dayCount }, (_, index) => {
    const dayMs = startMs + index * DAY_MS;
    return {
      key: new Date(dayMs).toISOString().slice(0, 10),
      label: formatUtcDayLabel(dayMs),
      axisLabel: String(new Date(dayMs).getUTCDate()),
      quota: 0,
      count: 0,
    };
  });
  const byKey = new Map(days.map((day) => [day.key, day]));

  for (const row of asQuotaRows(rows)) {
    const createdMs = Number(row?.created_at || 0) * 1000;
    if (createdMs < startMs || createdMs >= todayStart + DAY_MS) continue;
    const dayKey = new Date(utcDayStartMs(createdMs))
      .toISOString()
      .slice(0, 10);
    const bucket = byKey.get(dayKey);
    if (!bucket) continue;
    bucket.quota += Number(row.quota || 0);
    bucket.count += Number(row.count || 0);
  }

  const maxQuota = Math.max(0, ...days.map((day) => day.quota));
  const maxCount = Math.max(0, ...days.map((day) => day.count));
  const scaleByCount = maxQuota <= 0 && maxCount > 0;
  const scaleMax = scaleByCount ? maxCount : maxQuota;

  const markedDays = days.map((day) => {
    const value = scaleByCount ? day.count : day.quota;
    const isEmpty = day.quota <= 0 && day.count <= 0;
    return {
      ...day,
      isEmpty,
      barPercent: !isEmpty && scaleMax > 0 ? (value / scaleMax) * 100 : 0,
    };
  });

  const totalQuota = markedDays.reduce((sum, day) => sum + day.quota, 0);
  const totalCount = markedDays.reduce((sum, day) => sum + day.count, 0);

  return {
    days: markedDays,
    totalQuota,
    totalCount,
    hasData: markedDays.some((day) => !day.isEmpty),
  };
};

export const describeDailyUsageChart = (series, countLabel = COPY.requests) => {
  if (
    !series?.hasData ||
    !Array.isArray(series.days) ||
    series.days.length === 0
  ) {
    return '';
  }
  const first = series.days[0].label;
  const last = series.days[series.days.length - 1].label;
  return IS_GLOBAL_EN
    ? `From ${first} to ${last}, total spend ${formatGlobalUsageSpend(series.totalQuota)}, ${countLabel(series.totalCount)}.`
    : `从 ${first} 到 ${last}，总消耗 ${formatGlobalUsageSpend(series.totalQuota)}，${countLabel(series.totalCount)}。`;
};

export function GlobalDailyUsageChart({ series, recordCounts = false }) {
  const countLabel = recordCounts
    ? (n) => `${n} usage ${n === 1 ? 'record' : 'records'}`
    : COPY.requests;
  if (!series?.hasData) return null;
  return <UsageTrendChart series={series} quotaPerUnit={getQuotaPerUnit()}
    formatSpend={formatGlobalUsageSpend} countLabel={countLabel}
    description={describeDailyUsageChart(series, countLabel)}
    title={recordCounts ? (IS_GLOBAL_EN ? 'Settled spend' : '已结算费用') : COPY.chartTitle} />;
}

const describeLineQuantity = (line) => {
  const unit = COPY.quantityUnits[line.quantityUnit]?.(line.quantity) || '';
  return `${formatCount(line.quantity)} ${unit}`.trim();
};

const describeLineRate = (line) =>
  `${formatUsdRate(line.rateUsd)} ${COPY.rateUnits[line.rateUnit] || ''}`.trim();

export function GlobalUsageReceipt({ log, receipt, id }) {
  const total = formatGlobalUsageCost(log.type === 6 ? -log.quota : log.quota);
  const task = getLogOther(log.other);
  const pending =
    task?.task_usage_state === 'pending' ||
    task?.usage_receipt_state === 'provisional';
  const secondBilling = videoSecondBillingLabel(
    task?.video_second_billing,
    undefined,
    {
      chargedQuota: log.quota,
      quotaPerUnit: getQuotaPerUnit(),
      usageState: pending ? 'pending' : task?.task_usage_state,
    },
  );
  if (log.type === 5) {
    return (
      <section
        className='global-usage-receipt'
        id={id}
        aria-label={IS_GLOBAL_EN ? `Failed request ${log.request_id || log.id}` : `失败请求 ${log.request_id || log.id}`}
      >
        <p className='global-usage-receipt-note'>{COPY.failedCharge}</p>
        <p className='global-usage-receipt-note'>{COPY.failedChargeHint}</p>
      </section>
    );
  }
  if (log.type === 6)
    return (
      <section className='global-usage-receipt' id={id}>
        <p>{COPY.refunded}</p>
        <p className='global-usage-receipt-total'>
          <span>{COPY.refundAmount}</span>
          <b>{formatGlobalUsageCost(log.quota)}</b>
        </p>
      </section>
    );
  let body;
  if (task?.task_usage_state) {
    const delta = Number(task.task_adjustment_quota || 0);
    body = (
      <>
        <p className='global-usage-receipt-note'>
          {pending
            ? (IS_GLOBAL_EN ? 'Generating · Pending settlement' : '生成中 · 等待结算')
            : task.task_usage_state === 'failed'
              ? (IS_GLOBAL_EN ? 'Failed · Hold refunded' : '失败 · 预扣已退回')
              : task.task_delivery_state === 'failed'
                ? (IS_GLOBAL_EN ? 'Generated · File save failed' : '生成完成 · 文件保存失败')
                : (IS_GLOBAL_EN ? 'Settled' : '已结算')}
        </p>
        {secondBilling && (
          <p className='global-usage-receipt-note'>{secondBilling}</p>
        )}
        <ul className='global-usage-receipt-lines'>
          <li className='global-usage-receipt-line'>
            <span>{COPY.taskReserved}</span>
            <span />
            <b>{formatGlobalUsageCost(task.task_reserved_quota)}</b>
          </li>
          {!pending && delta !== 0 && (
            <li className='global-usage-receipt-line'>
              <span>{delta > 0 ? (IS_GLOBAL_EN ? 'Additional charge' : '补扣') : (IS_GLOBAL_EN ? 'Refund' : '退回')}</span>
              <span />
              <b>{formatGlobalUsageCost(Math.abs(delta))}</b>
            </li>
          )}
        </ul>
        <p className='global-usage-receipt-note'>
          {COPY.taskId} {task.task_id}
        </p>
      </>
    );
  } else if (receipt.kind === RECEIPT_KIND_ESTIMATED) {
    const facts = receipt.estimatedParts.filter(
      (part) => part !== COPY.estimatedDetail.estimated,
    );
    body = (
      <>
        <p className='global-usage-receipt-note'>{COPY.breakdownEstimated}</p>
        {facts.length > 0 ? (
          <p className='global-usage-receipt-facts'>{facts.join(' · ')}</p>
        ) : null}
      </>
    );
  } else if (receipt.kind === RECEIPT_KIND_UNAVAILABLE) {
    body = (
      <p className='global-usage-receipt-note'>{COPY.breakdownUnavailable}</p>
    );
  } else {
    const lines = receipt.lines.slice();
    if (receipt.adjustmentUsd !== 0) {
      lines.push({
        key: 'adjustment',
        amountUsd: receipt.adjustmentUsd,
      });
    }
    body = (
      <>
        <ul className='global-usage-receipt-lines'>
          {lines.map((line) => (
            <li className='global-usage-receipt-line' key={line.key}>
              <span className='global-usage-receipt-label'>
                {COPY.lineLabels[line.key] || line.key}
              </span>
              <span className='global-usage-receipt-calc'>
                {line.rateUnit
                  ? `${describeLineQuantity(line)} × ${describeLineRate(line)}`
                  : ''}
              </span>
              <span className='global-usage-receipt-amount'>
                {formatUsdAmount(line.amountUsd)}
              </span>
            </li>
          ))}
        </ul>
        {receipt.surcharge ? (
          <p className='global-usage-receipt-note'>
            {COPY.surcharge(receipt.surcharge)}
          </p>
        ) : null}
      </>
    );
  }

  return (
    <section
      className='global-usage-receipt'
      id={id}
      aria-label={IS_GLOBAL_EN ? `${COPY.breakdownTitle}, request ${log.request_id || log.id}` : `${COPY.breakdownTitle}，请求 ${log.request_id || log.id}`}
    >
      {receipt.turnNote ? (
        <p className='global-usage-receipt-note'>{receipt.turnNote}</p>
      ) : null}
      {body}
      <p className='global-usage-receipt-total'>
        <span>{pending ? COPY.taskReserved : COPY.breakdownTotal}</span>
        <b>{total}</b>
      </p>
    </section>
  );
}



// The whole row toggles its receipt, like the domestic log table. Skip clicks
// that land on the button itself (it toggles on its own) and clicks that end a
// text selection, so copying a request ID does not flip the panel.
const shouldToggleFromRowClick = (event) => {
  if (event.target.closest?.('button, a')) return false;
  const selection =
    typeof window !== 'undefined' ? window.getSelection?.() : null;
  return !(selection && selection.toString());
};

const MONTH_NAMES = [
  'January',
  'February',
  'March',
  'April',
  'May',
  'June',
  'July',
  'August',
  'September',
  'October',
  'November',
  'December',
];
const WEEKDAY_NAMES = ['Su', 'Mo', 'Tu', 'We', 'Th', 'Fr', 'Sa'];

const parseDateValue = (value) => {
  if (!value) return new Date();
  const [year, month, day] = value.split('-').map(Number);
  return new Date(year, month - 1, day);
};

const toDateValue = (date) => {
  const year = date.getFullYear();
  const month = String(date.getMonth() + 1).padStart(2, '0');
  const day = String(date.getDate()).padStart(2, '0');
  return `${year}-${month}-${day}`;
};

function EnglishDateField({
  value,
  onChange,
  placeholder,
  ariaLabel,
  open,
  onOpenChange,
}) {
  const [viewDate, setViewDate] = useState(() => parseDateValue(value));
  const selected = value ? parseDateValue(value) : null;
  const firstDay = new Date(
    viewDate.getFullYear(),
    viewDate.getMonth(),
    1,
  ).getDay();
  const daysInMonth = new Date(
    viewDate.getFullYear(),
    viewDate.getMonth() + 1,
    0,
  ).getDate();
  const cells = Array.from(
    { length: Math.ceil((firstDay + daysInMonth) / 7) * 7 },
    (_, index) => {
      const day = index - firstDay + 1;
      return day > 0 && day <= daysInMonth
        ? new Date(viewDate.getFullYear(), viewDate.getMonth(), day)
        : null;
    },
  );

  const choose = (date) => {
    onChange(toDateValue(date));
    onOpenChange(false);
  };

  return (
    <div className='global-date-field'>
      <button
        className={`global-date-trigger${value ? ' global-date-trigger--filled' : ''}`}
        type='button'
        aria-label={ariaLabel}
        aria-expanded={open}
        onClick={() => {
          setViewDate(parseDateValue(value));
          onOpenChange(!open);
        }}
      >
        <span>
          {value
            ? `${MONTH_NAMES[selected.getMonth()].slice(0, 3)} ${selected.getDate()}, ${selected.getFullYear()}`
            : placeholder}
        </span>
        <span className='global-date-trigger-icon' aria-hidden='true'>
          ▾
        </span>
      </button>
      {open && (
        <div
          className='global-date-popover'
          role='dialog'
          aria-label={`${ariaLabel} calendar`}
        >
          <div className='global-date-popover-head'>
            <button
              type='button'
              aria-label={COPY.previousMonth}
              onClick={() =>
                setViewDate(
                  new Date(viewDate.getFullYear(), viewDate.getMonth() - 1, 1),
                )
              }
            >
              ‹
            </button>
            <strong>
              {MONTH_NAMES[viewDate.getMonth()]} {viewDate.getFullYear()}
            </strong>
            <button
              type='button'
              aria-label={COPY.nextMonth}
              onClick={() =>
                setViewDate(
                  new Date(viewDate.getFullYear(), viewDate.getMonth() + 1, 1),
                )
              }
            >
              ›
            </button>
          </div>
          <div className='global-date-weekdays'>
            {WEEKDAY_NAMES.map((day) => (
              <span key={day}>{day}</span>
            ))}
          </div>
          <div className='global-date-grid'>
            {cells.map((date, index) => (
              <span key={`${viewDate.getMonth()}-${index}`}>
                {date && (
                  <button
                    type='button'
                    className={
                      selected && toDateValue(selected) === toDateValue(date)
                        ? 'is-selected'
                        : ''
                    }
                    onClick={() => choose(date)}
                  >
                    {date.getDate()}
                  </button>
                )}
              </span>
            ))}
          </div>
          <div className='global-date-popover-foot'>
            <button
              type='button'
              onClick={() => {
                onChange('');
                onOpenChange(false);
              }}
            >
              {COPY.clear}
            </button>
            <button type='button' onClick={() => choose(new Date())}>
              {COPY.today}
            </button>
          </div>
        </div>
      )}
    </div>
  );
}

const formatUsageScope = (appliedFilters = {}) => {
  const start = String(appliedFilters?.start || '').trim();
  const end = String(appliedFilters?.end || '').trim();
  const rangeLabel =
    start && end
      ? IS_GLOBAL_EN ? `${start} to ${end}` : `${start} 至 ${end}`
      : start
        ? IS_GLOBAL_EN ? `From ${start}` : `${start} 起`
        : end
          ? IS_GLOBAL_EN ? `Up to ${end} (prior 30d)` : `截至 ${end}（前 30 天）`
          : COPY.defaultRangeLabel;
  const parts = [];
  const model = String(appliedFilters?.model || '').trim();
  const requestId = String(appliedFilters?.requestId || '').trim();
  if (model) parts.push(IS_GLOBAL_EN ? `Model ${model}` : `模型 ${model}`);
  if (requestId) parts.push(IS_GLOBAL_EN ? `Request ${requestId}` : `请求 ${requestId}`);
  return {
    rangeLabel,
    detail: parts.join(' · '),
  };
};

export function GlobalUsageView({
  loading,
  logs,
  series,
  summary,
  summaryLoading,
  summaryError = false,
  appliedFilters = {},
  tokenId = '',
  keys = [],
  keysLoading = false,
  keysError = false,
  onSelectKey = () => {},
  chartError = false,
  recordsError = false,
  onRefresh = () => {},
  onApplyFilters = () => {},
  onResetFilters = () => {},
  page = 1,
  total = logs.length,
  pageSize = 30,
  onPageChange = () => {},
}) {
  const { t } = useTranslation();
  const [expanded, setExpanded] = useState(() => new Set());
  useEffect(() => setExpanded(new Set()), [logs]);
  const [filters, setFilters] = useState({
    model: '',
    start: '',
    end: '',
    requestId: '',
  });
  const [openDateField, setOpenDateField] = useState(null);
  const models = [
    ...new Set(logs.map((log) => log.model_name).filter(Boolean)),
  ].sort();
  const showSummary =
    !recordsError && (summary !== undefined || summaryError);
  const isSummaryLoading = summaryLoading ?? loading;
  const scopeInfo = formatUsageScope(appliedFilters);
  const totalPages = Math.max(1, Math.ceil(Number(total || 0) / pageSize));
  const summaryItems = showSummary
    ? [
        {
          key: 'spend',
          label: COPY.summaryTotalSpend,
          value:
            isSummaryLoading || summaryError || summary == null
              ? '—'
              : formatGlobalUsageCost(summary.quota),
          detail: !isSummaryLoading && summaryError ? COPY.summaryError : '',
          primary: true,
          error: !isSummaryLoading && summaryError,
        },
        {
          key: 'count',
          label: COPY.summaryRecordCount,
          value: loading ? '—' : IS_GLOBAL_EN ? `${formatCount(total)}` : `${formatCount(total)} 条`,
          detail:
            !loading && Number(total || 0) > pageSize
              ? IS_GLOBAL_EN ? `${formatCount(totalPages)} pages` : `共 ${formatCount(totalPages)} 页`
              : '',
        },
        {
          key: 'scope',
          label: COPY.summaryScope,
          value: scopeInfo.rangeLabel,
          detail: scopeInfo.detail,
        },
      ]
    : [];
  const toggle = (id) =>
    setExpanded((current) => {
      const next = new Set(current);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });

  return (
    <main className='global-console-page global-usage-page'>
      <div className='global-console-shell global-console-shell--compact'>
        <section className='global-workspace' aria-labelledby='usage-title'>
          <header className='global-workspace-header'>
            <div className='global-workspace-title'>
              <h1 id='usage-title'>{COPY.title}</h1>
            </div>
            <div className='global-workspace-actions'>

              <button
                className='global-button global-refresh-button'
                type='button'
                aria-label={COPY.refresh}
                title={COPY.refresh}
                onClick={onRefresh}
                disabled={loading}
              >
                <RefreshCw
                  aria-hidden='true'
                  className={loading ? 'global-refresh-icon--spinning' : ''}
                />
                <span>{loading ? (IS_GLOBAL_EN ? 'Refreshing…' : '正在刷新…') : (IS_GLOBAL_EN ? 'Refresh' : '刷新')}</span>
              </button>
            </div>
          </header>

          <div className='global-workspace-content'>
            {recordsError ? null : loading ? (
              <FeedbackState kind='loading' title={COPY.loading} />
            ) : chartError ? (
              <FeedbackState kind='error' title={COPY.spendError} onRetry={onRefresh} inline />
            ) : (
              <GlobalDailyUsageChart
                series={series}
                recordCounts={Boolean(tokenId)}
              />
            )}
            <section className='global-data-surface' aria-live='polite'>
              <form
                className='global-usage-filters'
                onSubmit={(event) => {
                  event.preventDefault();
                  onApplyFilters(filters);
                }}
              >
                {!isBeefTVSite() && (
                  <label>
                    <select
                      aria-label='API 密钥'
                      value={tokenId}
                      disabled={keysLoading || keysError}
                      onChange={(event) => onSelectKey(event.target.value)}
                    >
                      <option value=''>
                        {keysLoading
                          ? '正在读取密钥…'
                          : keysError
                            ? '密钥不可用'
                            : '全部密钥'}
                      </option>
                      {tokenId &&
                        !keys.some((key) => String(key.id) === tokenId) && (
                          <option value={tokenId}>
                            {keysLoading ? '正在读取密钥…' : '密钥不可用'}
                          </option>
                        )}
                      {keys.map((key) => (
                        <option key={key.id} value={String(key.id)}>
                          {key.name}
                          {key.key ? ` · ${key.key.slice(-4)}` : ''}
                        </option>
                      ))}
                    </select>
                  </label>
                )}
                <label>
                  <input
                    value={filters.model}
                    onChange={(event) =>
                      setFilters({ ...filters, model: event.target.value })
                    }
                    aria-label={COPY.model}
                    placeholder={COPY.model}
                    list='global-usage-models'
                  />
                  <datalist id='global-usage-models'>
                    {models.map((model) => (
                      <option key={model} value={model} />
                    ))}
                  </datalist>
                </label>
                <label>
                  <div className='global-usage-date-range'>
                    <EnglishDateField
                      value={filters.start}
                      onChange={(value) =>
                        setFilters({ ...filters, start: value })
                      }
                      placeholder={IS_GLOBAL_EN ? 'Start date' : '开始日期'}
                      ariaLabel={IS_GLOBAL_EN ? 'Start date' : '开始日期'}
                      open={openDateField === 'start'}
                      onOpenChange={(nextOpen) =>
                        setOpenDateField(nextOpen ? 'start' : null)
                      }
                    />
                    <span>—</span>
                    <EnglishDateField
                      value={filters.end}
                      onChange={(value) =>
                        setFilters({ ...filters, end: value })
                      }
                      placeholder={IS_GLOBAL_EN ? 'End date' : '结束日期'}
                      ariaLabel={IS_GLOBAL_EN ? 'End date' : '结束日期'}
                      open={openDateField === 'end'}
                      onOpenChange={(nextOpen) =>
                        setOpenDateField(nextOpen ? 'end' : null)
                      }
                    />
                  </div>
                </label>
                <label>
                  <input
                    value={filters.requestId}
                    onChange={(event) =>
                      setFilters({ ...filters, requestId: event.target.value })
                    }
                    placeholder={IS_GLOBAL_EN ? 'Request ID' : '请求编号'}
                  />
                </label>
                <div className='global-usage-filter-actions'>
                  <button
                    className='global-button'
                    type='submit'
                    disabled={loading}
                  >
                    {COPY.apply}
                  </button>
                  <button
                    className='global-button secondary'
                    type='button'
                    disabled={loading}
                    onClick={() => {
                      setOpenDateField(null);
                      const cleared = {
                        model: '',
                        start: '',
                        end: '',
                        requestId: '',
                      };
                      setFilters(cleared);
                      onResetFilters(cleared);
                    }}
                  >
                    {COPY.reset}
                  </button>
                </div>
              </form>
              {showSummary ? (
                <RecordSummaryStrip
                  ariaLabel={COPY.summaryAria}
                  items={summaryItems}
                />
              ) : null}
              <div className='global-usage-head' aria-hidden='true'>
                <span>{COPY.time}</span>
                <span>{COPY.request}</span>
                <span>{COPY.model}</span>
                <span>{COPY.tokenLabel}</span>
                <span>{COPY.cost}</span>
                <span />
              </div>
              {loading ? (
                <FeedbackState kind='loading' title={COPY.loading} />
              ) : recordsError ? (
                <FeedbackState kind='error' title={typeof recordsError === 'string' ? recordsError : (IS_GLOBAL_EN ? 'Failed to load usage records. Please try again.' : '读取用量记录失败，请重试。')} onRetry={onRefresh} />
              ) : logs.length === 0 ? (
                <FeedbackState title={COPY.emptyTitle}>
                  <span>{COPY.empty}</span>
                  <a
                    className='global-button secondary'
                    href={
                      isBeefTVSite()
                        ? '/help'
                        : `${globalDocsOrigin()}/docs/quickstart`
                    }
                    target={isBeefTVSite() ? undefined : '_blank'}
                    rel='noopener noreferrer'
                  >
                    {isBeefTVSite() ? t('使用帮助') : COPY.quickstartCta}
                  </a>
                </FeedbackState>
              ) : (
                <div className='global-usage-list'>
                  {logs.map((log) => {
                    const other = getLogOther(log.other);
                    const failed = log.type === 5;
                    const reserved =
                      other?.task_usage_state === 'pending' ||
                      other?.usage_receipt_state === 'provisional';
                    const estimatedLabel = formatEstimatedChargeLabel(other, {
                      estimated: COPY.estimated,
                      abandoned: COPY.turnAbandoned,
                    });
                    const tokenSummary = formatObservedTokenSummary(
                      log,
                      other,
                      {
                        tokensLabel: COPY.tokens,
                        unknown: COPY.unknownToken,
                      },
                    );
                    const isOpen = expanded.has(log.id);
                    const receiptId = `usage-receipt-${log.id}`;
                    return (
                      <div className='global-usage-item' key={log.id}>
                        <article
                          className='global-usage-row'
                          data-expanded={isOpen ? 'true' : 'false'}
                          onClick={(event) => {
                            if (shouldToggleFromRowClick(event)) toggle(log.id);
                          }}
                        >
                          <span data-label={COPY.time}>
                            {new Date(
                              Number(log.created_at || 0) * 1000,
                            ).toLocaleString(IS_GLOBAL_EN ? 'en-US' : 'zh-CN')}
                          </span>
                          <span
                            data-label={COPY.request}
                            className='enterprise-request-id'
                          >
                            <code>{log.request_id || (IS_GLOBAL_EN ? 'No request ID' : '无请求编号')}</code>
                            {log.request_id && (
                              <button
                                type='button'
                                className='global-row-action'
                                aria-label={COPY.copyRequest}
                                onClick={async (event) => {
                                  event.stopPropagation();
                                  if (await copy(log.request_id))
                                    showSuccess(IS_GLOBAL_EN ? 'Request ID copied' : '请求编号已复制');
                                }}
                              >
                                {COPY.copy}
                              </button>
                            )}
                          </span>
                          <strong data-label={COPY.model}>
                            {log.model_name || (IS_GLOBAL_EN ? 'Model request' : '模型请求')}
                          </strong>
                          <span
                            data-label='Tokens'
                            tabIndex={
                              tokenSummary.includes(COPY.unknownToken)
                                ? 0
                                : undefined
                            }
                            aria-label={
                              tokenSummary.includes(COPY.unknownToken)
                                ? (IS_GLOBAL_EN ? `Input usage unknown, ${tokenSummary}` : `输入用量未知，${tokenSummary}`)
                                : tokenSummary
                            }
                          >
                            {tokenSummary}
                          </span>
                          <b
                            data-label={COPY.cost}
                            tabIndex={estimatedLabel ? 0 : undefined}
                            aria-label={
                              failed
                                ? (IS_GLOBAL_EN ? 'Charge unconfirmed' : '费用尚未确认')
                                : reserved
                                  ? `${COPY.taskReserved} ${formatGlobalUsageCost(log.quota)}`
                                  : estimatedLabel
                                    ? (IS_GLOBAL_EN ? `${formatGlobalUsageCost(log.quota)}. Settled from estimated usage` : `${formatGlobalUsageCost(log.quota)}. 实际扣费，按估算用量结算`)
                                    : formatGlobalUsageCost(log.quota)
                            }
                            title={estimatedLabel || undefined}
                          >
                            {failed
                              ? (IS_GLOBAL_EN ? 'Failed · ' : '失败 · ')
                              : reserved
                                ? `${COPY.taskReserved} `
                                : other?.task_usage_state === 'failed'
                                  ? (IS_GLOBAL_EN ? 'Failed · ' : '失败 · ')
                                  : ''}
                            {failed
                              ? (IS_GLOBAL_EN ? 'Unconfirmed' : '尚未确认')
                              : log.type === 6
                                ? (IS_GLOBAL_EN ? `Refund ${formatGlobalUsageCost(log.quota)}` : `退回 ${formatGlobalUsageCost(log.quota)}`)
                                : formatGlobalUsageCost(log.quota)}
                            {!failed && !reserved && estimatedLabel
                              ? ` ${estimatedLabel}`
                              : ''}
                          </b>
                          <button
                            type='button'
                            className='global-usage-toggle'
                            aria-expanded={isOpen}
                            aria-controls={receiptId}
                            onClick={() => toggle(log.id)}
                          >
                            <DisclosureIcon />
                            <span className='global-usage-toggle-text'>
                              {isOpen ? COPY.breakdownHide : COPY.breakdownShow}
                            </span>
                          </button>
                        </article>
                        {isOpen ? (
                          <GlobalUsageReceipt
                            id={receiptId}
                            log={log}
                            receipt={buildUsageReceipt(log, other, {
                              quotaPerUnit: getQuotaPerUnit(),
                              copy: COPY.estimatedDetail,
                              turnCopy: {
                                multiCall: COPY.turnMultiCall,
                                abandoned: COPY.turnAbandoned,
                              },
                            })}
                          />
                        ) : null}
                      </div>
                    );
                  })}
                </div>
              )}
              <RecordPagination total={total} page={page} pageSize={pageSize}
                loading={loading} onPageChange={onPageChange} copy={COPY} />
            </section>
          </div>
        </section>
      </div>
    </main>
  );
}

const GlobalUsage = () => {
  const [searchParams, setSearchParams] = useSearchParams();
  const beefTV = isBeefTVSite();
  const tokenId = beefTV ? '' : searchParams.get('token_id') || '';
  const [keys, setKeys] = useState([]);
  const [keysLoading, setKeysLoading] = useState(!beefTV);
  const [keysError, setKeysError] = useState(false);
  const [chartError, setChartError] = useState(false);
  const [loadedScope, setLoadedScope] = useState(null);
  const loadVersion = useRef(0);
  const summaryVersion = useRef(0);
  const [logs, setLogs] = useState([]);
  const [page, setPage] = useState(1);
  const [total, setTotal] = useState(0);
  const [recordsError, setRecordsError] = useState(false);
  const [summary, setSummary] = useState(null);
  const [summaryLoading, setSummaryLoading] = useState(true);
  const [summaryError, setSummaryError] = useState(false);
  const [series, setSeries] = useState(() => buildDailyUsageBars([]));
  const [appliedFilters, setAppliedFilters] = useState({});
  const [loading, setLoading] = useState(true);

  const loadSummary = (normalized, start, endTimestamp) => {
    const version = ++summaryVersion.current;
    setSummaryLoading(true);
    setSummaryError(false);
    const statParams = new URLSearchParams({
      type: '0',
      token_name: '',
      model_name: normalized.model,
      start_timestamp: String(start),
      end_timestamp: String(endTimestamp),
      group: '',
      request_id: normalized.requestId,
    });
    if (tokenId) statParams.set('token_id', tokenId);
    API.get(`/api/log/self/stat?${statParams.toString()}`)
      .then((statResponse) => {
        if (version !== summaryVersion.current) return;
        const statQuota = Number(statResponse?.data?.data?.quota);
        if (statResponse?.data?.success && Number.isFinite(statQuota)) {
          setSummary({ quota: statQuota });
          setSummaryError(false);
        } else {
          setSummary(null);
          setSummaryError(true);
        }
      })
      .catch(() => {
        if (version !== summaryVersion.current) return;
        setSummary(null);
        setSummaryError(true);
      })
      .finally(() => {
        if (version === summaryVersion.current) {
          setSummaryLoading(false);
        }
      });
  };

  const load = async (filters = {}, nextPage = 1, { refreshSummary = true } = {}) => {
    const normalized = {
      model: String(filters?.model || '').trim(),
      start: String(filters?.start || '').trim(),
      end: String(filters?.end || '').trim(),
      requestId: String(filters?.requestId || '').trim(),
    };
    if (normalized.start && normalized.end && normalized.start > normalized.end) {
      showError(IS_GLOBAL_EN ? 'Start date cannot be later than end date.' : '开始日期不能晚于结束日期');
      return;
    }
    const version = ++loadVersion.current;
    setRecordsError(false);
    setAppliedFilters(normalized);
    setLoading(true);
    const nowMs = Date.now();
    const end = Math.floor(nowMs / 1000);
    const endTimestamp = normalized.end
      ? Math.floor(new Date(`${normalized.end}T23:59:59Z`).getTime() / 1000)
      : end;
    const start = normalized.start
      ? Math.floor(new Date(`${normalized.start}T00:00:00Z`).getTime() / 1000)
      : endTimestamp - 30 * 24 * 60 * 60;
    const params = new URLSearchParams({
      p: String(nextPage),
      page_size: '30',
      type: '0',
      token_name: '',
      model_name: normalized.model,
      start_timestamp: String(start),
      end_timestamp: String(endTimestamp),
      group: '',
      request_id: normalized.requestId,
      view: 'requests',
    });
    if (tokenId) params.set('token_id', tokenId);
    if (refreshSummary) {
      loadSummary(normalized, start, endTimestamp);
    }
    const chartStart =
      Math.floor(utcDayStartMs(nowMs) / 1000) -
      (DAILY_USAGE_DAYS - 1) * 24 * 60 * 60;
    const dataUrl = `/api/usage/self?${tokenId ? `token_id=${encodeURIComponent(tokenId)}` : 'scope=account'}&start_time=${chartStart}&end_time=${end + 1}`;
    const dataPromise = API.get(dataUrl).catch(() => null);
    try {
      const response = await API.get(`/api/log/self/?${params.toString()}`);
      if (!response.data?.success)
        throw new Error(response.data?.message || (IS_GLOBAL_EN ? 'Unable to load usage' : '无法读取用量'));
      const dataResponse = await dataPromise;
      if (version !== loadVersion.current) return;
      setLogs(normalizePageItems(response.data.data));
      setPage(nextPage);
      setTotal(Number(response.data.data?.total || 0));
      setChartError(!dataResponse?.data?.daily);
      setSeries(
        buildDailyUsageBars(
          (dataResponse?.data?.daily || []).map((day) => ({
            created_at: Date.parse(`${day.date}T00:00:00Z`) / 1000,
            quota: Number(day.settled_amount) * getQuotaPerUnit(),
            count: day.records,
          })),
          nowMs,
        ),
      );
    } catch (error) {
      if (version !== loadVersion.current) return;
      summaryVersion.current++;
      setLogs([]);
      setTotal(0);
      setSummary(null);
      setSummaryLoading(false);
      setSummaryError(false);
      setRecordsError(error?.message || (IS_GLOBAL_EN ? 'Failed to load usage records. Please try again.' : '读取用量记录失败，请重试。'));
      setChartError(true);

    } finally {
      if (version === loadVersion.current) {
        setLoadedScope(tokenId);
        setLoading(false);
      }
    }
  };

  useEffect(() => {
    if (beefTV) return;
    let active = true;
    const loadKeys = async () => {
      try {
        const collected = await loadAllApiKeys(
          (path) => API.get(path),
          () => active,
        );
        if (collected) setKeys(collected);
      } catch (error) {
        if (active) {
          setKeysError(true);
          showError(IS_GLOBAL_EN ? 'Failed to load API keys. Please refresh and try again.' : '读取密钥失败，请刷新重试。');
        }
      } finally {
        if (active) setKeysLoading(false);
      }
    };
    loadKeys();
    return () => {
      active = false;
    };
  }, [beefTV]);

  useEffect(() => {
    load(appliedFilters, 1, { refreshSummary: true });
    return () => {
      loadVersion.current++;
      summaryVersion.current++;
    };
  }, [tokenId]);

  return (
    <GlobalUsageView
      tokenId={tokenId}
      keys={keys}
      keysLoading={keysLoading}
      keysError={keysError}
      chartError={chartError}
      recordsError={recordsError}
      onSelectKey={(id) =>
        setSearchParams((current) => {
          const next = new URLSearchParams(current);
          if (id) next.set('token_id', id);
          else next.delete('token_id');
          return next;
        })
      }
      loading={loading || loadedScope !== tokenId}
      logs={logs}
      series={series}
      summary={summary}
      summaryLoading={summaryLoading || loadedScope !== tokenId}
      summaryError={summaryError}
      appliedFilters={appliedFilters}
      page={page}
      total={total}
      onPageChange={(next) => load(appliedFilters, next, { refreshSummary: false })}
      onRefresh={() => load(appliedFilters, page, { refreshSummary: true })}
      onApplyFilters={(nextFilters) => load(nextFilters, 1, { refreshSummary: true })}
      onResetFilters={() => {
        setAppliedFilters({});
        if (tokenId) setSearchParams({});
        else load({}, 1, { refreshSummary: true });
      }}
    />
  );
};

export default GlobalUsage;
