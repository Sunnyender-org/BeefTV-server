import {
  enterpriseRequest,
  enterpriseFetch,
  parseJsonResponse,
  verifyEnterpriseBackend,
} from '../enterprise-api';
import { refreshAPI } from '../../../helpers/api-instance';
import {
  clearLocalSessionUser,
  readCachedUser,
} from '../../../helpers/user-session';
import { createGetRequestCache } from '../../../helpers/get-request-cache';
import {
  EMAIL_BIND_CONFIRM_URL,
  EMAIL_BIND_RESEND_URL,
  EMAIL_BIND_START_URL,
} from '../../../helpers/email-bind-flow';
import { rateLimitMessage } from '../../../helpers/rate-limit-toast';
import { isBeefTVGlobalHost } from '../../../helpers/site-brand';
export { setUserData } from '../../../helpers/data';

const EMAIL_BIND_PATHS = new Set([
  EMAIL_BIND_START_URL,
  EMAIL_BIND_RESEND_URL,
  EMAIL_BIND_CONFIRM_URL,
]);
export const getQuotaPerUnit = () =>
  Number(sessionStorage.getItem('enterprise-quota-unit') || 500000);
export const renderQuota = (value, decimals = 2) => {
  const global = isBeefTVGlobalHost();
  return new Intl.NumberFormat(global ? 'en-US' : 'zh-CN', {
    style: 'currency',
    currency: global ? 'USD' : 'CNY',
    minimumFractionDigits: decimals,
    maximumFractionDigits: decimals,
  }).format(Number(value || 0) / getQuotaPerUnit());
};
export const formatCNY = (value) =>
  value == null
    ? '—'
    : `¥${Number(value).toLocaleString('zh-CN', { maximumFractionDigits: 6 })}`;
export const formatEnterpriseQuota = (value) => {
  const amount = Number(value || 0) / getQuotaPerUnit();
  return isBeefTVGlobalHost()
    ? `$${amount.toLocaleString('en-US', { maximumFractionDigits: 6 })}`
    : formatCNY(amount);
};

export const updateAPI = refreshAPI;
async function request(method, path, body) {
  const url = new URL(path, window.location.origin);
  url.pathname = url.pathname.replace(/\/$/, '');
  if (url.pathname === '/api/token' || url.pathname === '/api/option') url.pathname += '/';
  if (url.pathname === '/api/status')
    return { data: { success: true, data: await verifyEnterpriseBackend() } };
  if (url.pathname === '/api/usage/self') {
    const response = await enterpriseFetch(url.pathname + url.search);
    const data = await parseJsonResponse(response, {
      fallbackMessage: '无法读取用量，请稍后重试。',
    });
    if (!response.ok) {
      const error = new Error(data.error?.message || '无法读取用量');
      error.status = response.status;
      throw error;
    }
    const expectedCurrency = isBeefTVGlobalHost() ? 'USD' : 'CNY';
    if (data.currency && data.currency !== expectedCurrency) {
      throw new Error(isBeefTVGlobalHost() ? 'Billing currency mismatch' : '账单币种不匹配');
    }
    return { data };
  }
  if (url.pathname === '/api/enterprise/prices')
    return { data: await enterpriseRequest('/api/enterprise/catalog') };
  if (url.pathname === '/api/user/models') {
    const workspace = await enterpriseRequest('/api/enterprise/workspace');
    return {
      data: { success: true, data: workspace.models.map((m) => m.model_name) },
    };
  }
  if (EMAIL_BIND_PATHS.has(url.pathname)) {
    const response = await enterpriseFetch(url.pathname + url.search, {
      method,
      ...(body === undefined ? {} : { body: JSON.stringify(body) }),
    });
    const retryAfter = response.headers?.get?.('Retry-After');
    const payload = await parseJsonResponse(response, {
      fallbackMessage: '绑定请求失败，请稍后重试。',
    });
    if (!response.ok) {
      const message =
        payload.message ||
        (response.status === 429
          ? rateLimitMessage(retryAfter, false)
          : '请求暂时无法完成，请稍后重试。');
      const error = new Error(message);
      error.status = response.status;
      if (retryAfter) error.retryAfter = retryAfter;
      throw error;
    }
    return { data: payload };
  }

  const data = await enterpriseRequest(url.pathname + url.search, {
    method,
    ...(body === undefined ? {} : { body: JSON.stringify(body) }),
  });
  if (url.pathname === '/api/user/logout') {
    sessionStorage.removeItem('beefapi-enterprise-user-id');
    clearLocalSessionUser();
    updateAPI();
  }
  return { data: { success: true, data } };
}
const getRequests = createGetRequestCache({
  request: (path) => request('GET', path),
  getUserScope: () => readCachedUser()?.id,
});
export const API = {
  get: getRequests.get,
  post: (p, b) => request('POST', p, b),
  put: (p, b) => request('PUT', p, b),
  delete: (p, b) => request('DELETE', p, b),
};
export const invalidateAPIGetCache = getRequests.invalidate;
