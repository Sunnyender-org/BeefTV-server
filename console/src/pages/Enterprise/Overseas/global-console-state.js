export const normalizePageItems = (payload) => {
  if (Array.isArray(payload)) return payload;
  return Array.isArray(payload?.items) ? payload.items : [];
};

export const buildGlobalOnboardingState = ({ user, tokens, globalOrders }) => {
  const hasCredit = Number(user?.quota || 0) > 0;
  const hasKey = tokens.length > 0;
  const hasFirstRequest = Number(user?.request_count || 0) > 0;
  const hasPayment = globalOrders.some(
    (order) => order.status === 'success' || order.status === 'paid',
  );

  return {
    hasCredit,
    hasKey,
    hasFirstRequest,
    hasPayment,
    completed: [hasCredit || hasPayment, hasKey, hasFirstRequest].filter(
      Boolean,
    ).length,
  };
};

// Use server totals and ledger aggregation; a preview page is not a time-range total.
export const buildEnterpriseDashboardSnapshot = (page, stat) => ({
  requestCount: Number(page.total),
  spentQuota: Number(stat.quota),
  recent: normalizePageItems(page).slice(0, 5),
});

export async function loadEnterpriseDashboardSnapshot(
  api,
  end = Math.floor(Date.now() / 1000),
) {
  const range = `start_timestamp=${end - 7 * 24 * 60 * 60}&end_timestamp=${end}`;
  const [logs, stat] = await Promise.all([
    api.get(`/api/log/self/?p=1&page_size=5&type=0&view=requests&${range}`),
    api.get(`/api/log/self/stat?type=0&${range}`),
  ]);
  if (
    !logs.data?.success ||
    !stat.data?.success ||
    !Number.isFinite(logs.data?.data?.total) ||
    !Number.isFinite(stat.data?.data?.quota)
  ) {
    throw new Error('暂时读不到请求记录');
  }
  return buildEnterpriseDashboardSnapshot(logs.data.data, stat.data.data);
}

export const FIRST_REQUEST_MODEL = 'gpt-5.6-sol';
export const FIRST_REQUEST_KEY_PLACEHOLDER = '$BEEFAPI_KEY';

export const formatRevealedApiKey = (raw) => {
  const key = String(raw || '').trim();
  if (!key) return '';
  return key.startsWith('sk-') ? key : `sk-${key}`;
};

export const selectUsableApiKeys = (tokens = []) =>
  (Array.isArray(tokens) ? tokens : []).filter(
    (token) =>
      token?.id &&
      !token.managed &&
      (token.status == null || token.status === 1),
  );

export const buildFirstCallCurl = (apiKey, model = FIRST_REQUEST_MODEL) =>
  `curl ${window.location.origin}/v1/chat/completions \\
  -H "Authorization: Bearer ${apiKey}" \\
  -H "Content-Type: application/json" \\
  -d '{"model":"${model}","messages":[{"role":"user","content":"Hello from BeefAPI"}]}'`;

export const isGlobalCreditOrder = (order) =>
  order?.product_type === 'enterprise_credit' ||
  String(order?.trade_no || '').startsWith('enterprise_');

export const getGlobalPaymentReturnReference = (search = '') => {
  const params = new URLSearchParams(search);
  if (params.get('payment') !== 'success') return '';
  return params.get('merchant_reference')?.trim() || '';
};

export const shouldPollGlobalPaymentReturn = ({
  reference,
  orders,
  attempt,
  maxAttempts,
}) => {
  if (!reference || attempt >= maxAttempts - 1) return false;
  const returnedOrder = orders.find((order) => order?.trade_no === reference);
  return !returnedOrder || returnedOrder.status === 'pending';
};
