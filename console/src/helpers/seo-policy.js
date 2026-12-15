const PUBLIC_ORIGIN = 'https://beeftv.app';

const PRIVATE_SKILL_SEGMENTS = new Set([
  'new',
  'mine',
  'authorize',
  'admin',
  'submissions',
]);

const PUBLIC_SPA_CANONICALS = new Set([
  '/pricing',
  '/user-agreement',
  '/privacy-policy',
  '/skills',
]);

const PUBLIC_SPA_TITLES = new Map([
  ['/user-agreement', '用户协议 · BeefTV'],
  ['/privacy-policy', '隐私政策 · BeefTV'],
]);

function safeDecodeSegment(segment) {
  try {
    return decodeURIComponent(segment);
  } catch {
    return segment;
  }
}

export function seoPolicyForPath(pathname) {
  const normalized = pathname.length > 1 ? pathname.replace(/\/+$/, '') : pathname;

  if (PUBLIC_SPA_CANONICALS.has(normalized)) {
    const title = PUBLIC_SPA_TITLES.get(normalized);
    return title
      ? { canonical: `${PUBLIC_ORIGIN}${normalized}`, title }
      : { canonical: `${PUBLIC_ORIGIN}${normalized}` };
  }

  const skillDetail = /^\/skills\/([^/]+)$/.exec(normalized);
  if (skillDetail) {
    const decoded = safeDecodeSegment(skillDetail[1]);
    if (!decoded.includes('/') && !PRIVATE_SKILL_SEGMENTS.has(decoded)) {
      return { canonical: `${PUBLIC_ORIGIN}/skills/${encodeURIComponent(decoded)}` };
    }
    return { robots: 'noindex, nofollow' };
  }

  if (
    normalized === '/console' ||
    normalized.startsWith('/console/') ||
    normalized === '/token' ||
    normalized.startsWith('/token/') ||
    normalized === '/channel' ||
    normalized === '/user' ||
    normalized === '/models' ||
    normalized === '/deployment' ||
    normalized === '/redemption' ||
    normalized === '/business' ||
    normalized.startsWith('/business/') ||
    normalized === '/risk' ||
    normalized.startsWith('/risk/') ||
    normalized === '/subscription' ||
    normalized === '/membership' ||
    normalized === '/cloud-space' ||
    normalized === '/team' ||
    normalized === '/setting' ||
    normalized === '/task' ||
    normalized === '/compute' ||
    normalized === '/invitation' ||
    normalized === '/login' ||
    normalized === '/register' ||
    normalized === '/reset' ||
    normalized === '/user/reset' ||
    normalized === '/oauth/google' ||
    normalized === '/oauth/web/authorize' ||
    normalized === '/desktop-auth' ||
    normalized === '/status' ||
    normalized === '/docs' ||
    normalized.startsWith('/docs/') ||
    normalized.startsWith('/skills/') ||
    normalized === '/account-ui' ||
    normalized.startsWith('/account-ui/')
  ) {
    return { robots: 'noindex, nofollow' };
  }

  return {};
}
