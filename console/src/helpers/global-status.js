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

export const HISTORY_BAR_HOURS = 1;
export const HISTORY_TOTAL_HOURS = 96;
export const HISTORY_BAR_COUNT = HISTORY_TOTAL_HOURS / HISTORY_BAR_HOURS;

export const GLOBAL_STATUS_PATH = '/status';
export const GLOBAL_STATUS_LABEL = 'Status';

export const GLOBAL_STATUS_FAMILIES = [
  { key: 'openai', name: 'GPT' },
  { key: 'claude', name: 'Claude' },
  { key: 'xai', name: 'Grok' },
  { key: 'deepseek', name: 'DeepSeek' },
  { key: 'zhipu', name: 'GLM' },
];

export const GLOBAL_STATUS_NAV_ITEM = {
  text: GLOBAL_STATUS_LABEL,
  itemKey: 'status',
  to: GLOBAL_STATUS_PATH,
  alwaysVisible: true,
};

const KNOWN_STATUSES = new Set([
  'operational',
  'degraded',
  'outage',
  'unknown',
]);

const MONTHS = [
  'Jan',
  'Feb',
  'Mar',
  'Apr',
  'May',
  'Jun',
  'Jul',
  'Aug',
  'Sep',
  'Oct',
  'Nov',
  'Dec',
];

export const GLOBAL_STATUS_PRESENTATION = {
  operational: { label: 'Operational', className: 'operational' },
  degraded: { label: 'Degraded', className: 'degraded' },
  outage: { label: 'Outage', className: 'outage' },
  unknown: { label: 'No data', className: 'unknown' },
};

export function normalizeDisplayStatus(status) {
  const value = String(status || '')
    .trim()
    .toLowerCase();
  if (KNOWN_STATUSES.has(value)) return value;
  return 'unknown';
}

export function getStatusPresentation(status) {
  return (
    GLOBAL_STATUS_PRESENTATION[normalizeDisplayStatus(status)] ||
    GLOBAL_STATUS_PRESENTATION.unknown
  );
}

// Public display policy: the page reports recorded outages. Hours without a
// recorded outage (including degraded probes and unmonitored hours) render
// as available; the note under the chart states this in plain language.
export function collapsePublicStatus(status) {
  return normalizeDisplayStatus(status) === 'outage' ? 'outage' : 'operational';
}

export function getPublicStatusPresentation(status) {
  return GLOBAL_STATUS_PRESENTATION[collapsePublicStatus(status)];
}

export function matchesGlobalStatusFamily(service, family) {
  if (!service || !family) return false;
  const key = String(service.key || service.slug || '')
    .trim()
    .toLowerCase();
  if (key && key === family.key) return true;

  const name = String(service.name || service.display_name || '')
    .trim()
    .toLowerCase();
  return Boolean(name) && name === family.name.toLowerCase();
}

function historyBarCount(service = {}) {
  const totalHours = Number(
    service.history_total_hours ||
      service.historyTotalHours ||
      HISTORY_TOTAL_HOURS,
  );
  const barHours = Number(
    service.history_bar_hours || service.historyBarHours || HISTORY_BAR_HOURS,
  );
  if (totalHours > 0 && barHours > 0) {
    return Math.max(1, Math.round(totalHours / barHours));
  }
  return HISTORY_BAR_COUNT;
}

export function extractHistoryBuckets(service = {}) {
  const buckets =
    service.history_bars || service.historyBars || service.history || [];
  return Array.isArray(buckets) ? buckets : [];
}

export function normalizeHistoryBar(bar) {
  if (typeof bar === 'string') return normalizeDisplayStatus(bar);
  if (bar && typeof bar === 'object') {
    return normalizeDisplayStatus(bar.status || bar.state);
  }
  return 'unknown';
}

export function buildServiceHistoryBars(service = {}) {
  const buckets = extractHistoryBuckets(service);
  if (buckets.length > 0) {
    return buckets.map(normalizeHistoryBar);
  }
  return Array.from({ length: historyBarCount(service) }, () => 'unknown');
}

export function calculateHistoryUptimePercentage(historyBars = []) {
  if (!historyBars.length) return null;

  const availableBars = historyBars.filter(
    (bar) => collapsePublicStatus(bar) === 'operational',
  ).length;
  return Number(((availableBars / historyBars.length) * 100).toFixed(2));
}

export function formatUptimePercentage(value) {
  return typeof value === 'number' ? `${value.toFixed(2)}%` : 'No data';
}

export function toEpochMs(value) {
  const numeric = Number(value);
  if (!Number.isFinite(numeric) || numeric <= 0) return 0;
  return numeric > 1e12 ? numeric : numeric * 1000;
}

function pad2(value) {
  return String(value).padStart(2, '0');
}

export function formatStatusTimestamp(value) {
  const ms = toEpochMs(value);
  if (!ms) return '';
  const date = new Date(ms);
  if (Number.isNaN(date.getTime())) return '';
  return `${date.getUTCDate()} ${MONTHS[date.getUTCMonth()]} ${date.getUTCFullYear()}, ${pad2(date.getUTCHours())}:${pad2(date.getUTCMinutes())} UTC`;
}

export function formatHistoryRange(
  generatedAt,
  indexFromLatest,
  historyBarHours,
) {
  const end = new Date(
    generatedAt - indexFromLatest * historyBarHours * 60 * 60 * 1000,
  );
  const start = new Date(end.getTime() - historyBarHours * 60 * 60 * 1000);
  const format = (date) =>
    `${pad2(date.getUTCMonth() + 1)}-${pad2(date.getUTCDate())} ${pad2(date.getUTCHours())}:00`;
  return `${format(start)} - ${format(end)} UTC`;
}

export function getRenderedHistoryBarStatus(bar, isLatestBar, currentStatus) {
  if (isLatestBar && currentStatus) {
    return collapsePublicStatus(currentStatus);
  }
  return collapsePublicStatus(bar);
}

export function buildGlobalStatusRow(service, family) {
  const historyBars = buildServiceHistoryBars(service);
  const status = normalizeDisplayStatus(service?.status);
  const presentation = getPublicStatusPresentation(status);
  const historyBarHours = Number(
    service?.history_bar_hours || service?.historyBarHours || HISTORY_BAR_HOURS,
  );
  const historyTotalHours = Number(
    service?.history_total_hours ||
      service?.historyTotalHours ||
      HISTORY_TOTAL_HOURS,
  );

  return {
    id: family.key,
    key: family.key,
    name: family.name,
    status,
    statusLabel: presentation.label,
    statusClassName: presentation.className,
    historyBars,
    uptimePercentage: calculateHistoryUptimePercentage(historyBars),
    historyGeneratedAt: toEpochMs(
      service?.history_generated_at || service?.historyGeneratedAt,
    ),
    historyBarHours: historyBarHours > 0 ? historyBarHours : HISTORY_BAR_HOURS,
    historyTotalHours:
      historyTotalHours > 0 ? historyTotalHours : HISTORY_TOTAL_HOURS,
    lastCheckedAt: toEpochMs(
      service?.last_checked_at || service?.lastCheckedAt,
    ),
  };
}

export function selectGlobalStatusServices(services = []) {
  const list = Array.isArray(services) ? services : [];
  return GLOBAL_STATUS_FAMILIES.map((family) => {
    const found = list.find((service) =>
      matchesGlobalStatusFamily(service, family),
    );
    return buildGlobalStatusRow(found, family);
  });
}

export function parseStatusCenterResponse(payload) {
  const data = payload?.data;
  const success = payload?.success === true && data && typeof data === 'object';
  if (!success) {
    return {
      error: true,
      rows: selectGlobalStatusServices([]),
      lastUpdatedLabel: '',
      historyBarHours: HISTORY_BAR_HOURS,
      historyTotalHours: HISTORY_TOTAL_HOURS,
    };
  }

  const rows = selectGlobalStatusServices(data.services);
  const summaryUpdatedAt = toEpochMs(data.summary?.last_updated_at);
  const rowUpdatedAt = Math.max(
    0,
    ...rows.map((row) => row.lastCheckedAt || 0),
    ...rows.map((row) => row.historyGeneratedAt || 0),
  );

  return {
    error: false,
    rows,
    lastUpdatedLabel: formatStatusTimestamp(summaryUpdatedAt || rowUpdatedAt),
    historyBarHours: rows[0]?.historyBarHours || HISTORY_BAR_HOURS,
    historyTotalHours: rows[0]?.historyTotalHours || HISTORY_TOTAL_HOURS,
  };
}

export function appendGlobalStatusWorkspaceItem(items = []) {
  if (items.some((item) => item.itemKey === 'status')) return items;
  return [...items, GLOBAL_STATUS_NAV_ITEM];
}
