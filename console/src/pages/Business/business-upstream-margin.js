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

function getShanghaiYearMonthDay(now = new Date()) {
  const parts = new Intl.DateTimeFormat('en-CA', {
    timeZone: BUSINESS_TIMEZONE,
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
  }).formatToParts(now);
  const map = {};
  parts.forEach((p) => {
    if (p.type !== 'literal') map[p.type] = Number(p.value);
  });
  return {
    year: map.year,
    month: map.month,
    day: map.day,
  };
}

export function formatYearMonth(year, month) {
  return `${year}-${String(month).padStart(2, '0')}`;
}

export function shiftYearMonth(ym, deltaMonths) {
  const match = /^(\d{4})-(\d{2})$/.exec(String(ym || '').trim());
  if (!match) return ym;
  const total = Number(match[1]) * 12 + (Number(match[2]) - 1) + deltaMonths;
  const nextYear = Math.floor(total / 12);
  const nextMonth = ((total % 12) + 12) % 12 + 1;
  return formatYearMonth(nextYear, nextMonth);
}

/**
 * Mirrors backend DefaultUpstreamReviewMonth:
 * during days 1-5 of a month (monthly close window), default to last month;
 * otherwise default to current month in Asia/Shanghai.
 */
export function defaultUpstreamReviewMonth(now = new Date()) {
  const { year, month, day } = getShanghaiYearMonthDay(now);
  const current = formatYearMonth(year, month);
  return day <= 5 ? shiftYearMonth(current, -1) : current;
}

export function currentUpstreamMonth(now = new Date()) {
  const { year, month } = getShanghaiYearMonthDay(now);
  return formatYearMonth(year, month);
}

export function previousUpstreamMonth(now = new Date()) {
  return shiftYearMonth(currentUpstreamMonth(now), -1);
}

export function buildUpstreamMonthOptions(now = new Date(), count = 6) {
  const current = currentUpstreamMonth(now);
  const options = [];
  for (let i = 0; i < count; i += 1) {
    const value = shiftYearMonth(current, -i);
    options.push({ value, label: value });
  }
  return options;
}

export function formatCNY(value, { signed = false } = {}) {
  const n = Number(value || 0);
  if (!Number.isFinite(n)) return '¥0.00';
  const sign = n < 0 ? '-' : signed && n > 0 ? '+' : '';
  return `${sign}¥${Math.abs(n).toLocaleString('zh-CN', {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  })}`;
}

export function formatUSD(value, { signed = false } = {}) {
  const n = Number(value || 0);
  if (!Number.isFinite(n)) return '$0.00';
  const sign = n < 0 ? '-' : signed && n > 0 ? '+' : '';
  return `${sign}$${Math.abs(n).toLocaleString('en-US', {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  })}`;
}

export function providerDisplayLabel(provider) {
  switch (String(provider || '').toLowerCase()) {
    case 'tencent':
      return '腾讯云';
    case 'byteplus':
      return 'BytePlus';
    case 'all':
      return '全部两云';
    default:
      return provider || '—';
  }
}

export function defaultContractProviderForUpstream(provider, availableProviders = null) {
  const key = String(provider || '').toLowerCase();
  const preferred =
    key === 'tencent' ? '腾讯云' : key === 'byteplus' ? 'BytePlus' : 'all';
  if (preferred === 'all' || !Array.isArray(availableProviders) || availableProviders.length === 0) {
    return preferred;
  }
  const exact = availableProviders.find((p) => p === preferred);
  if (exact) return exact;
  const sub = availableProviders.find((p) =>
    key === 'tencent'
      ? String(p).includes('腾讯')
      : String(p).toLowerCase().includes('byteplus'),
  );
  return sub || 'all';
}

export function formatMarginRate(rate) {
  if (rate === null || rate === undefined) return '—';
  const n = Number(rate);
  if (!Number.isFinite(n)) return '—';
  const sign = n > 0 ? '+' : '';
  return `${sign}${(n * 100).toFixed(1)}%`;
}

export function formatDiscountFactor(factor) {
  if (factor === null || factor === undefined) return '—';
  const n = Number(factor);
  if (!Number.isFinite(n) || n <= 0) return '—';
  if (Math.abs(n - 1) < 0.001) return '原价 (1.00x)';
  const zhe = Number((n * 10).toFixed(2));
  return `${zhe} 折 (${n.toFixed(2)}x)`;
}

export function upstreamStatusMeta(status) {
  switch (status) {
    case 'discount_mismatch':
      return { color: 'red', label: '折扣偏差', isAnomaly: true };
    case 'negative':
      return { color: 'red', label: '负毛利', isAnomaly: true };
    case 'low_margin':
      return { color: 'amber', label: '低毛利', isAnomaly: false };
    case 'pending':
      return { color: 'grey', label: '待核对', isAnomaly: false };
    default:
      return { color: 'green', label: '正常', isAnomaly: false };
  }
}

export function isUpstreamAnomalyRow(row) {
  if (!row) return false;
  return upstreamStatusMeta(row.status).isAnomaly;
}

export function filterUpstreamModels(
  models = [],
  { scope = 'all', search = '' } = {},
) {
  const keyword = String(search || '').trim().toLowerCase();
  return (models || []).filter((row) => {
    if (scope === 'anomalies') {
      if (!isUpstreamAnomalyRow(row)) return false;
    } else if (scope !== 'all' && row.product_line !== scope) {
      return false;
    }
    if (!keyword) return true;
    const haystack = [
      row.key,
      row.label,
      row.provider,
      row.provider_name,
      row.upstream_code,
      row.product_line_name,
      row.contract_note,
      ...(row.raw_models || []),
      ...(row.anomaly_reasons || []),
    ]
      .filter(Boolean)
      .join(' ')
      .toLowerCase();
    return haystack.includes(keyword);
  });
}

export function deriveContractProviders(items = []) {
  const set = new Set();
  (items || []).forEach((item) => {
    const p = String(item?.provider || '').trim();
    if (p) set.add(p);
  });
  return Array.from(set);
}

export function filterUpstreamContracts(
  items = [],
  { provider = 'all', search = '' } = {},
) {
  const keyword = String(search || '').trim().toLowerCase();
  return (items || []).filter((item) => {
    if (provider !== 'all' && item.provider !== provider) return false;
    if (!keyword) return true;
    const haystack = [
      item.record_key,
      item.provider,
      item.product_line,
      item.model_or_feature,
      item.upstream_code,
      item.price_note,
      item.audit_status,
      item.concurrency_limit,
      item.contact,
      item.remark,
    ]
      .filter(Boolean)
      .join(' ')
      .toLowerCase();
    return haystack.includes(keyword);
  });
}
