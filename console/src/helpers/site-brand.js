// Brand is presentation only. The backend independently validates wallet market.
export function isBeefTVSite(hostname = globalThis.window?.location?.hostname) {
  // This bundle belongs exclusively to BeefTV, including local previews.
  // Server-side site_context remains authoritative for account and wallet access.
  return true;
}

export function isDedicatedBeefTVMode(status) {
  if (status && typeof status === 'object' && 'dedicated_beeftv' in status) {
    return status.dedicated_beeftv === true;
  }
  try {
    const persistedFlag = globalThis.localStorage?.getItem('dedicated_beeftv');
    if (persistedFlag === 'true') return true;
    if (persistedFlag === 'false') return false;
    const rawStatus = globalThis.localStorage?.getItem('status');
    if (rawStatus) {
      const parsed = JSON.parse(rawStatus);
      if (parsed && typeof parsed === 'object' && 'dedicated_beeftv' in parsed) {
        return parsed.dedicated_beeftv === true;
      }
    }
  } catch {
    // Ignore storage errors in restricted browser contexts or test environments.
  }
  return false;
}

export function isBeefTVCNHost(hostname = globalThis.window?.location?.hostname) {
  const normalized = String(hostname || '').trim().toLowerCase().replace(/\.$/, '');
  return normalized === 'beeftv.cn' || normalized === 'www.beeftv.cn';
}

export function isBeefTVGlobalHost(hostname = globalThis.window?.location?.hostname) {
  const normalized = String(hostname || '').trim().toLowerCase().replace(/\.$/, '');
  return (
    normalized === 'beeftv.ai' ||
    normalized === 'www.beeftv.ai' ||
    normalized === 'api.beeftv.ai' ||
    normalized === 'app.beeftv.ai'
  );
}

export function beefTVDocsOrigin(hostname = globalThis.window?.location?.hostname) {
  return isBeefTVCNHost(hostname)
    ? 'https://docs.beeftv.cn'
    : 'https://docs.beeftv.app';
}

export function beefTVDocsUrl(hostname = globalThis.window?.location?.hostname) {
  if (isBeefTVGlobalHost(hostname)) {
    return 'https://github.com/glanderness/BeefTV#readme';
  }
  return `${beefTVDocsOrigin(hostname)}/docs/overview/user-guide`;
}

export function beefTVWebOrigin(hostname = globalThis.window?.location?.hostname) {
  return isBeefTVGlobalHost(hostname)
    ? 'https://app.beeftv.ai'
    : 'https://web.beeftv.cn';
}

export function beefTVSiteOrigin(hostname = globalThis.window?.location?.hostname) {
  if (isBeefTVGlobalHost(hostname)) return 'https://beeftv.ai';
  return isBeefTVCNHost(hostname)
    ? 'https://beeftv.cn'
    : 'https://beeftv.app';
}

export function siteBrand(hostname) {
  return isBeefTVSite(hostname)
    ? {
        name: 'BeefTV',
        title: 'BeefTV',
        logo: '/account-ui/beeftv/favicon.svg',
        help: '/help',
      }
    : { name: 'BeefTV', title: 'BeefTV', logo: '/logo.png' };
}

export function accountLabel(user, hostname = globalThis.window?.location?.hostname) {
  return (
    user?.email?.trim() ||
    user?.display_name?.trim() ||
    user?.username?.trim() ||
    (isBeefTVGlobalHost(hostname) ? 'Account' : '账号')
  );
}

export function beefTVRouteRedirect(pathname, hostname) {
  if (!isBeefTVSite(hostname)) return null;
  if (/^\/token\/?$/.test(pathname)) return '/console/token';
  if (/^\/(?:console\/)?status(?:\/|$)/.test(pathname))
    return '/console';
  if (/^\/(?:console\/)?docs(?:\/|$)/.test(pathname)) return '/help';
  return null;
}

export function visibleBrandNavigation(items, hostname) {
  return isBeefTVSite(hostname)
    ? items.filter((item) => item.itemKey !== 'status')
    : items;
}
