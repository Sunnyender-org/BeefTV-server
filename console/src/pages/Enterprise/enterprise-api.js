import { readCachedUser, expireUserSession } from '../../helpers/user-session';
import { isBeefTVSite } from '../../helpers/site-brand';
let siteCheck;
export function resetEnterpriseSiteCheck() {
  siteCheck = null;
}
export async function verifyEnterpriseBackend() {
  if (!siteCheck)
    siteCheck = fetch('/api/status', { credentials: 'same-origin' })
      .then(async (response) => {
        const payload = await response.json();
        if (
          !response.ok ||
          !payload.success ||
          payload.data?.site_context?.market !== 'enterprise' ||
          (isBeefTVSite() &&
            payload.data?.site_context?.site_variant !== 'beeftv')
        )
          throw new Error(
            payload.message ||
              (isBeefTVSite()
                ? 'BeefTV 服务尚未就绪，请稍后重试。'
                : '企业服务尚未就绪，请稍后重试。'),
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
  const payload = await response.json().catch(() => ({
    success: false,
    message:
      response.status === 429
        ? '请求过于频繁，请稍后重试。'
        : '服务暂时不可用，请稍后重试。',
  }));
  if (!response.ok || !payload.success) {
    const error = new Error(payload.message || '请求未完成，请重试');
    error.status = response.status;
    error.data = payload.data;
    throw error;
  }
  return payload.data;
}
