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

export const BUSINESS_TIMEZONE = 'Asia/Shanghai';

export function formatBusinessDate(date = new Date()) {
  const parts = new Intl.DateTimeFormat('en-US', {
    timeZone: BUSINESS_TIMEZONE,
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
  }).formatToParts(date);
  const values = Object.fromEntries(
    parts.map((part) => [part.type, part.value]),
  );
  return `${values.year}-${values.month}-${values.day}`;
}

export function validateBusinessDateRange(startDate, endDate) {
  if (!startDate || !endDate) return '请选择完整的开始和结束日期';
  const start = new Date(`${startDate}T00:00:00Z`);
  const end = new Date(`${endDate}T00:00:00Z`);
  if (Number.isNaN(start.getTime()) || Number.isNaN(end.getTime())) {
    return '日期格式无效';
  }
  if (end < start) return '结束日期不能早于开始日期';
  const days = Math.round((end.getTime() - start.getTime()) / 86400000) + 1;
  if (days > 90) return '日期范围不能超过 90 天';
  return '';
}

export function shiftBusinessDate(dateStr, days) {
  const date = new Date(`${dateStr}T00:00:00Z`);
  date.setUTCDate(date.getUTCDate() + days);
  return date.toISOString().slice(0, 10);
}

export function renewalMatureEndDate(today) {
  return shiftBusinessDate(today, -8);
}

export function renewalPresetRange(mode, today) {
  const end = renewalMatureEndDate(today);
  if (mode === '30d') return { start: shiftBusinessDate(end, -29), end };
  if (mode === '180d') return { start: shiftBusinessDate(end, -179), end };
  if (mode === 'ytd') return { start: `${end.slice(0, 4)}-01-01`, end };
  return { start: shiftBusinessDate(end, -89), end };
}

export function previousBusinessDateRange(startDate, endDate) {
  const start = new Date(`${startDate}T00:00:00Z`);
  const end = new Date(`${endDate}T00:00:00Z`);
  const days = Math.round((end.getTime() - start.getTime()) / 86400000) + 1;
  const previousEnd = shiftBusinessDate(startDate, -1);
  return {
    start: shiftBusinessDate(previousEnd, -(days - 1)),
    end: previousEnd,
  };
}

export async function attachPreviousRenewalCohort(current, loadPrevious) {
  if (!current?.range?.start_date || !current?.range?.end_date) return current;
  const range = previousBusinessDateRange(
    current.range.start_date,
    current.range.end_date,
  );
  try {
    const previous = await loadPrevious(range);
    if (!previous?.range || !previous?.metrics) return current;
    return {
      ...current,
      comparison: { range: previous.range, metrics: previous.metrics },
    };
  } catch {
    return current;
  }
}

export function validateRenewalDateRange(startDate, endDate, matureEndDate) {
  if (!startDate || !endDate) return '请选择完整的开始和结束日期';
  const start = new Date(`${startDate}T00:00:00Z`);
  const end = new Date(`${endDate}T00:00:00Z`);
  if (Number.isNaN(start.getTime()) || Number.isNaN(end.getTime())) {
    return '日期格式无效';
  }
  if (end < start) return '结束日期不能早于开始日期';
  if (matureEndDate && endDate > matureEndDate) {
    return `结束日期不能晚于 ${matureEndDate}，之后的到期周期尚未观察满 D+7`;
  }
  return '';
}

export function splitAcquisitionSources(rows = []) {
  const acquisition = [];
  const unattributed = [];
  let excludedCount = 0;

  rows.forEach((item) => {
    if (
      item.source_category === 'system' ||
      item.source_category === 'internal'
    ) {
      excludedCount += 1;
      return;
    }
    if (item.source_category === 'unknown') {
      unattributed.push(item);
      return;
    }
    acquisition.push(item);
  });

  return { acquisition, unattributed, excludedCount };
}

export function summarizeAcquisitionSources(rows = []) {
  const totals = rows.reduce(
    (result, item) => {
      result.visits += Number(item.visits || 0);
      result.registrations += Number(item.registrations || 0);
      result.paidEvents +=
        Number(item.topups || 0) + Number(item.subscriptions || 0);
      result.paidUsers += Number(item.paid_users || 0);
      result.firstPaidUsers += Number(item.first_paid_users || 0);
      result.costCNY += Number(item.cost_cny || 0);
      result.revenueCNY += Number(item.revenue_cny_equivalent || 0);
      result.cohortRevenueCNY +=
        Number(item.cohort_ltv_to_date_cny || 0) *
        Number(item.first_paid_users || 0);
      result.hasEstimatedCost =
        result.hasEstimatedCost || Boolean(item.cost_estimated);
      return result;
    },
    {
      visits: 0,
      registrations: 0,
      paidEvents: 0,
      paidUsers: 0,
      firstPaidUsers: 0,
      costCNY: 0,
      revenueCNY: 0,
      cohortRevenueCNY: 0,
      hasEstimatedCost: false,
    },
  );

  return {
    ...totals,
    registrationRate:
      totals.visits > 0 ? totals.registrations / totals.visits : null,
    paidRate:
      totals.registrations > 0 ? totals.paidUsers / totals.registrations : null,
    cacCNY:
      totals.firstPaidUsers > 0 ? totals.costCNY / totals.firstPaidUsers : null,
    cohortLtvCNY:
      totals.firstPaidUsers > 0
        ? totals.cohortRevenueCNY / totals.firstPaidUsers
        : null,
    roas: totals.costCNY > 0 ? totals.revenueCNY / totals.costCNY : null,
  };
}

const GEO_FUNNEL_STAGES = [
  { key: 'page_view', label: '答案页访问' },
  { key: 'click', label: '点击体验/价格' },
  { key: 'register', label: '注册' },
  { key: 'first_successful_request', label: '首次模型成功' },
  { key: 'paid_user', label: '付费用户' },
];

const GEO_REFERRAL_PATTERNS = [
  'chatgpt',
  'openai',
  '豆包',
  'doubao',
  'perplexity',
  'claude',
  'gemini',
  'copilot',
  'grok',
  'poe',
  'you.com',
];

function ratio(numerator, denominator) {
  const total = Number(denominator || 0);
  return total > 0 ? Number(numerator || 0) / total : null;
}

function sumBy(rows, key) {
  return rows.reduce((sum, row) => sum + Number(row?.[key] || 0), 0);
}

function normalizeGEORateMetric(metric = {}) {
  const evaluated = Number(metric?.evaluated || 0);
  const positive = Number(metric?.positive || 0);
  const backendRate = metric?.rate;
  return {
    evaluated,
    positive,
    rate:
      backendRate === null || backendRate === undefined
        ? ratio(positive, evaluated)
        : Number(backendRate),
  };
}

function isGEOReferralSource(row) {
  const values = [row?.source, ...(row?.raw_sources || [])]
    .filter(Boolean)
    .map((value) => String(value).trim().toLowerCase());
  return values.some(
    (value) =>
      value.includes('geo 答案页') ||
      GEO_REFERRAL_PATTERNS.some((pattern) => value.includes(pattern)),
  );
}

export function selectGEOReferralSources(rows = []) {
  return rows
    .filter(isGEOReferralSource)
    .slice()
    .sort((a, b) => {
      const revenueDelta =
        Number(b.revenue_cny_equivalent || 0) -
        Number(a.revenue_cny_equivalent || 0);
      if (revenueDelta !== 0) return revenueDelta;
      const paidDelta = Number(b.paid_users || 0) - Number(a.paid_users || 0);
      if (paidDelta !== 0) return paidDelta;
      return Number(b.visits || 0) - Number(a.visits || 0);
    });
}

export function buildGEOReview(geo = {}, sourceRows = []) {
  const rawPages = Array.isArray(geo.pages) ? geo.pages : [];
  const rawFunnel = Array.isArray(geo.funnel) ? geo.funnel : [];
  const funnelByKey = new Map(rawFunnel.map((step) => [step.key, step]));
  const pageFallbacks = {
    page_view: sumBy(rawPages, 'views'),
    click: sumBy(rawPages, 'cta_clicks'),
    register: sumBy(rawPages, 'registrations'),
    first_successful_request: sumBy(rawPages, 'first_successful_requests'),
    paid_user: sumBy(rawPages, 'paid_users'),
  };

  const stages = GEO_FUNNEL_STAGES.map((definition, index) => {
    const backendStep = funnelByKey.get(definition.key);
    const count = Number(
      backendStep?.count ?? pageFallbacks[definition.key] ?? 0,
    );
    const previousCount =
      index > 0
        ? Number(
            funnelByKey.get(GEO_FUNNEL_STAGES[index - 1].key)?.count ??
              pageFallbacks[GEO_FUNNEL_STAGES[index - 1].key] ??
              0,
          )
        : null;
    return {
      ...definition,
      label: backendStep?.label || definition.label,
      count,
      conversionFromPrevious: index === 0 ? null : ratio(count, previousCount),
    };
  });

  const totals = {
    agentFetches: sumBy(rawPages, 'agent_fetches'),
    views: stages[0].count,
    ctaClicks: stages[1].count,
    registrations: stages[2].count,
    firstSuccessfulRequests: stages[3].count,
    paidUsers: stages[4].count,
    revenueCNY: sumBy(rawPages, 'revenue_cny_equivalent'),
    crawlerCount: Array.isArray(geo.crawlers) ? geo.crawlers.length : 0,
  };
  totals.visitPaidRate = ratio(totals.paidUsers, totals.views);
  totals.revenuePerVisitCNY = ratio(totals.revenueCNY, totals.views);

  const rawVisibility = geo?.visibility || {};
  const visibility = {
    baselineVersion: rawVisibility.baseline_version || '',
    samples: Number(rawVisibility.samples || 0),
    batchCount: Number(rawVisibility.batch_count || 0),
    promptCount: Number(rawVisibility.prompt_count || 0),
    surfaceCount: Number(rawVisibility.surface_count || 0),
    latestBatchID: rawVisibility.latest_batch_id || '',
    latestBatchSize: Number(rawVisibility.latest_batch_size || 0),
    lastCapturedAt: Number(rawVisibility.last_captured_at || 0),
    search: normalizeGEORateMetric(rawVisibility.search),
    citation: normalizeGEORateMetric(rawVisibility.citation),
    absorption: normalizeGEORateMetric(rawVisibility.absorption),
    brandMention: normalizeGEORateMetric(rawVisibility.brand_mention),
    recommendation: normalizeGEORateMetric(rawVisibility.recommendation),
    priceAccuracy: normalizeGEORateMetric(rawVisibility.price_accuracy),
    platforms: (Array.isArray(rawVisibility.platforms)
      ? rawVisibility.platforms
      : []
    ).map((row) => ({
      ...row,
      samples: Number(row?.samples || 0),
      search: normalizeGEORateMetric(row?.search),
      citation: normalizeGEORateMetric(row?.citation),
      absorption: normalizeGEORateMetric(row?.absorption),
      brandMention: normalizeGEORateMetric(row?.brand_mention),
      recommendation: normalizeGEORateMetric(row?.recommendation),
      priceAccuracy: normalizeGEORateMetric(row?.price_accuracy),
    })),
    recent: Array.isArray(rawVisibility.recent) ? rawVisibility.recent : [],
  };

  let status = 'empty';
  if (totals.revenueCNY > 0) status = 'revenue';
  else if (totals.paidUsers > 0) status = 'paid';
  else if (totals.firstSuccessfulRequests > 0) status = 'activated';
  else if (totals.registrations > 0) status = 'registered';
  else if (totals.ctaClicks > 0) status = 'clicked';
  else if (totals.views > 0) status = 'visited';
  else if (visibility.recommendation.positive > 0) status = 'recommended';
  else if (visibility.brandMention.positive > 0) status = 'mentioned';
  else if (visibility.citation.positive > 0) status = 'cited';
  else if (totals.agentFetches > 0) status = 'discovered';
  else if (visibility.samples > 0) status = 'sampled';

  const transitions = stages
    .slice(1)
    .filter((stage, index) => stages[index].count > 0)
    .map((stage) => ({
      key: stage.key,
      label: stage.label,
      rate: stage.conversionFromPrevious,
    }));
  const focus =
    totals.views === 0 && totals.agentFetches > 0
      ? { key: 'discovery_to_visit', rate: null }
      : transitions.reduce(
          (lowest, item) =>
            lowest === null || item.rate < lowest.rate ? item : lowest,
          null,
        );

  const pages = rawPages
    .map((page) => ({
      ...page,
      ctaRate: ratio(page.cta_clicks, page.views),
      registrationRate: ratio(page.registrations, page.views),
      activationRate: ratio(page.first_successful_requests, page.registrations),
      paidRate: ratio(page.paid_users, page.registrations),
      revenuePerVisitCNY: ratio(page.revenue_cny_equivalent, page.views),
      status:
        Number(page.revenue_cny_equivalent || 0) > 0
          ? 'revenue'
          : Number(page.paid_users || 0) > 0
            ? 'paid'
            : Number(page.first_successful_requests || 0) > 0
              ? 'activated'
              : Number(page.registrations || 0) > 0
                ? 'registered'
                : Number(page.cta_clicks || 0) > 0
                  ? 'clicked'
                  : Number(page.views || 0) > 0
                    ? 'visited'
                    : Number(page.agent_fetches || 0) > 0
                      ? 'discovered'
                      : 'empty',
    }))
    .sort((a, b) => {
      const fields = [
        'revenue_cny_equivalent',
        'paid_users',
        'first_successful_requests',
        'registrations',
        'views',
        'agent_fetches',
      ];
      for (const field of fields) {
        const delta = Number(b[field] || 0) - Number(a[field] || 0);
        if (delta !== 0) return delta;
      }
      return String(a.slug || '').localeCompare(String(b.slug || ''));
    });

  const crawlers = Array.isArray(geo.crawlers) ? geo.crawlers : [];
  const referralSources = selectGEOReferralSources(sourceRows);

  return {
    status,
    focus,
    totals,
    visibility,
    stages,
    pages,
    crawlers,
    referralSources,
    hasSignals:
      rawPages.length > 0 ||
      crawlers.length > 0 ||
      totals.agentFetches > 0 ||
      totals.views > 0 ||
      visibility.samples > 0,
  };
}

export function resolveBusinessMarketScopes({
  dedicatedBeefTV = false,
  marketScope = 'consolidated',
  journeyMarket = 'global',
} = {}) {
  if (dedicatedBeefTV) {
    return {
      marketScope: 'enterprise',
      journeyMarket: 'enterprise',
    };
  }
  return {
    marketScope,
    journeyMarket,
  };
}

export function resolveSummaryFetchMarkets({
  dedicatedBeefTV = false,
  marketScope = 'consolidated',
} = {}) {
  if (dedicatedBeefTV) {
    return ['enterprise'];
  }
  return marketScope === 'consolidated'
    ? ['consolidated', 'domestic', 'global', 'enterprise']
    : [marketScope];
}

export function resolveVisibleQuotaMarkets({
  dedicatedBeefTV = false,
  activeMarket = 'consolidated',
} = {}) {
  if (dedicatedBeefTV) {
    return ['enterprise'];
  }
  return activeMarket === 'consolidated'
    ? ['domestic', 'global', 'enterprise']
    : [activeMarket];
}

export function resolveBusinessTabs({ dedicatedBeefTV = false } = {}) {
  if (dedicatedBeefTV) {
    return [
      { key: 'overview', label: '经营总览' },
      { key: 'upstream', label: '上游毛利' },
      { key: 'users', label: '用户分析' },
      { key: 'acquisition', label: '增长与活动' },
      { key: 'journey', label: '用户旅程' },
    ];
  }
  return [
    { key: 'overview', label: '经营总览' },
    { key: 'upstream', label: '上游毛利' },
    { key: 'users', label: '用户分析' },
    { key: 'renewals', label: '会员续购' },
    { key: 'acquisition', label: '增长归因' },
    { key: 'activities', label: '活动复盘' },
    { key: 'journey', label: '用户旅程' },
  ];
}

export function resolveActiveBusinessTabKey(
  activeTab,
  { dedicatedBeefTV = false } = {},
) {
  if (dedicatedBeefTV && activeTab === 'activities') {
    return 'acquisition';
  }
  return activeTab;
}

export function resolveBusinessBrandName({
  dedicatedBeefTV = false,
  siteBrandName = '',
} = {}) {
  if (dedicatedBeefTV) {
    return 'BeefTV';
  }
  return String(siteBrandName || '').trim() || 'BeefAPI';
}

export function resolveActivityGrantCostNote(
  rawNote,
  { dedicatedBeefTV = false } = {},
) {
  if (!dedicatedBeefTV) {
    return rawNote || '';
  }
  const text = String(rawNote || '').trim();
  if (text && !text.includes('美元额度') && !text.includes('1 人民币')) {
    return text;
  }
  return '赠送额度成本按已发放的人民币额度（CNY）记账，不代表用户已经实际消耗的模型/API 上游成本。';
}

export function buildUpstreamMarginOverviewSummary(report) {
  if (!report || typeof report !== 'object') {
    return null;
  }
  const api = report.api_summary || {};
  const billStatus = report.bill_status || {};
  const providerStatuses = Array.isArray(report.provider_statuses)
    ? report.provider_statuses
    : [];
  const rawMarginRate = api.gross_margin_rate;
  const grossMarginRate =
    rawMarginRate === null ||
    rawMarginRate === undefined ||
    !Number.isFinite(Number(rawMarginRate))
      ? null
      : Number(rawMarginRate);
  return {
    month: report.month || '',
    billAvailable: Boolean(billStatus.available),
    billReady: Boolean(billStatus.ready),
    billReadyLabel: billStatus.ready_label || '',
    calls: Number(api.calls || 0),
    netCNY: Number(api.net_cny || 0),
    realCostCNY: Number(api.real_cost_cny || 0),
    grossProfitCNY: Number(api.gross_profit_cny || 0),
    grossMarginRate,
    anomalyCount: Number(api.anomaly_count || 0),
    discountMismatchCount: Number(api.discount_mismatch_count || 0),
    negativeMarginCount: Number(api.negative_margin_count || 0),
    providers: providerStatuses.map((item) => ({
      provider: item?.provider || '',
      name: item?.provider_name || item?.provider || '',
      netCNY: Number(item?.net_cny || 0),
      realCostCNY: Number(item?.real_cost_cny || 0),
      readyLabel: item?.bill_status?.ready_label || '',
      available: Boolean(item?.bill_status?.available),
    })),
  };
}
