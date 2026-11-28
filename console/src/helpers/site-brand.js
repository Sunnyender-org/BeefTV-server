// Brand is presentation only. The backend independently validates wallet market.
export function isBeefTVSite(hostname = globalThis.window?.location?.hostname) {
  // This bundle belongs exclusively to BeefTV, including local previews.
  // Server-side site_context remains authoritative for account and wallet access.
  return true;
}

export function isBeefTVCNHost(hostname = globalThis.window?.location?.hostname) {
  const normalized = String(hostname || '').trim().toLowerCase().replace(/\.$/, '');
  return normalized === 'beeftv.cn' || normalized === 'www.beeftv.cn';
}

export function beefTVDocsOrigin(hostname = globalThis.window?.location?.hostname) {
  return isBeefTVCNHost(hostname)
    ? 'https://docs.beeftv.cn'
    : 'https://docs.beeftv.app';
}

export function beefTVSiteOrigin(hostname = globalThis.window?.location?.hostname) {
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
    : { name: 'BeefAPI', title: 'BeefAPI 企业版', logo: '/logo.png' };
}

export function accountLabel(user) {
  return (
    user?.email?.trim() ||
    user?.display_name?.trim() ||
    user?.username?.trim() ||
    '账号'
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
    ? items.filter(
        (item) => !['token', 'status'].includes(item.itemKey),
      )
    : items;
}
