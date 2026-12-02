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
export { setUserData } from '../../../helpers/data';
export const getQuotaPerUnit = () =>
  Number(sessionStorage.getItem('enterprise-quota-unit') || 500000);
export const renderQuota = (value, decimals = 2) =>
  new Intl.NumberFormat('zh-CN', {
    style: 'currency',
    currency: 'CNY',
    minimumFractionDigits: decimals,
    maximumFractionDigits: decimals,
  }).format(Number(value || 0) / getQuotaPerUnit());
export const formatCNY = (value) =>
  value == null
    ? '—'
    : `¥${Number(value).toLocaleString('zh-CN', { maximumFractionDigits: 6 })}`;
export const formatEnterpriseQuota = (value) =>
  formatCNY(Number(value || 0) / getQuotaPerUnit());

export const updateAPI = refreshAPI;
async function request(method, path, body) {
  const url = new URL(path, window.location.origin);
  url.pathname = url.pathname.replace(/\/$/, '');
  if (url.pathname === '/api/token') url.pathname += '/';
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
    if (data.currency !== 'CNY') throw new Error('账单币种不匹配');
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
