import { readCachedUser, expireUserSession } from '../../helpers/user-session';
import { isBeefTVGlobalHost, isBeefTVSite } from '../../helpers/site-brand';
import { rateLimitMessage } from '../../helpers/rate-limit-toast';
const HTML_CONTENT_TYPE_RE = /\b(?:text\/html|application\/xhtml\+xml)\b/i;
let siteCheck;
export function resetEnterpriseSiteCheck() {
  siteCheck = null;
}
function readHeader(response, name) {
  if (!response?.headers) return null;
  if (typeof response.headers.get === 'function') {
    return response.headers.get(name);
  }
  const lower = name.toLowerCase();
  for (const [key, value] of Object.entries(response.headers)) {
    if (key.toLowerCase() === lower) return value;
  }
  return null;
}
function createResponseError(response, message, { retryAfter, data } = {}) {
  const error = new Error(message);
  if (typeof response?.status === 'number') error.status = response.status;
  if (data !== undefined) error.data = data;
  if (retryAfter) error.retryAfter = retryAfter;
  return error;
}
function buildNonJsonResponseError(response, fallbackMessage) {
  const status = typeof response?.status === 'number' ? response.status : 0;
  const retryAfter = readHeader(response, 'Retry-After');
  const isEn = isBeefTVGlobalHost();
  let message;
  if (status === 429) {
    message = rateLimitMessage(retryAfter, isEn);
  } else if (status >= 500) {
    message = isEn
      ? `Service temporarily unavailable (HTTP ${status}). Please try again later.`
      : `服务暂时不可用（HTTP ${status}），请稍后重试。`;
  } else if (status >= 400) {
    message = isEn
      ? `Request could not be completed (HTTP ${status}). Please try again.`
      : `请求暂时无法完成（HTTP ${status}），请稍后重试。`;
  } else {
    message = fallbackMessage || (isEn ? 'Unexpected server response. Please try again later.' : '服务响应异常，请稍后重试。');
  }
  return createResponseError(response, message, { retryAfter });
}
export async function parseJsonResponse(response, options = {}) {
  const { fallbackMessage } = options;
  const contentType = readHeader(response, 'Content-Type');
  if (HTML_CONTENT_TYPE_RE.test(String(contentType || ''))) {
    throw buildNonJsonResponseError(response, fallbackMessage);
  }
  let payload;
  try {
    if (typeof response?.text === 'function') {
      const raw = await response.text();
      if (!raw || !raw.trim()) {
        throw new SyntaxError('Empty JSON response');
      }
      payload = JSON.parse(raw);
    } else if (typeof response?.json === 'function') {
      payload = await response.json();
    } else {
      throw new SyntaxError('Missing JSON reader');
    }
  } catch {
    throw buildNonJsonResponseError(response, fallbackMessage);
  }
  if (!payload || typeof payload !== 'object' || Array.isArray(payload)) {
    throw buildNonJsonResponseError(response, fallbackMessage);
  }
  return payload;
}
export async function verifyEnterpriseBackend() {
  if (!siteCheck)
    siteCheck = fetch('/api/status', {
      credentials: 'same-origin',
      headers: { Accept: 'application/json' },
    })
      .then(async (response) => {
        const payload = await parseJsonResponse(response);
        const ctx = payload.data?.site_context;
        const isGlobal = isBeefTVGlobalHost();
        const validEnterprise =
          ctx?.market === 'enterprise' &&
          (!isBeefTVSite() || ctx?.site_variant === 'beeftv');
        const validGlobal =
          isGlobal &&
          ctx?.market === 'global' &&
          ctx?.site_variant === 'global' &&
          ctx?.brand === 'beeftv';
        if (
          !response.ok ||
          !payload.success ||
          !(validEnterprise || validGlobal)
        )
          throw createResponseError(
            response,
            payload.message ||
              (isGlobal
                ? 'BeefTV service is not ready yet. Please try again later.'
                : isBeefTVSite()
                  ? 'BeefTV 服务尚未就绪，请稍后重试。'
                  : '企业服务尚未就绪，请稍后重试。'),
            {
              retryAfter: readHeader(response, 'Retry-After'),
              data: payload.data,
            },
          );
        if (payload.data.quota_per_unit)
          sessionStorage.setItem(
            'enterprise-quota-unit',
            String(payload.data.quota_per_unit),
          );
        return payload.data;
      })
      .catch((error) => {
        siteCheck = null;
        throw error;
      });
  return siteCheck;
}
export async function enterpriseFetch(path, options = {}) {
  const { expireOnUnauthorized = true, ...fetchOptions } = options;
  await verifyEnterpriseBackend();
  const id = readCachedUser()?.id;
  const response = await fetch(path, {
    credentials: 'same-origin',
    ...fetchOptions,
    headers: {
      Accept: 'application/json',
      'Content-Type': 'application/json',
      ...(id ? { 'New-Api-User': id } : {}),
      ...fetchOptions.headers,
    },
  });
  if (response.status === 401 && expireOnUnauthorized) expireUserSession();
  return response;
}
export async function enterpriseRequest(path, options = {}) {
  const response = await enterpriseFetch(path, options);
  const retryAfter = readHeader(response, 'Retry-After');
  const payload = await parseJsonResponse(response);
  const isEn = isBeefTVGlobalHost();
  if (!response.ok || !payload.success) {
    const message =
      payload.message ||
      (response.status === 429
        ? rateLimitMessage(retryAfter, isEn)
        : isEn
          ? 'Request failed. Please try again.'
          : '请求未完成，请重试');
    throw createResponseError(response, message, {
      retryAfter,
      data: payload.data,
    });
  }
  return payload.data;
}
