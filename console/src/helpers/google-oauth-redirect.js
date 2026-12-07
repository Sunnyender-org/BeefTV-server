export function resolveGoogleOAuthNavigation(redirectUri, currentLocation, options = {}) {
  const currentOrigin = currentLocation?.origin || '';
  const fallback = `${currentOrigin}/oauth/google`;
  const trimmed = typeof redirectUri === 'string' ? redirectUri.trim() : '';
  if (!trimmed) {
    return { action: 'authorize', redirectUri: fallback };
  }
  try {
    const parsed = new URL(trimmed);
    const current = new URL(currentOrigin);
    if (parsed.pathname !== '/oauth/google' || parsed.search || parsed.hash) {
      return { action: 'authorize', redirectUri: fallback };
    }
    if (parsed.origin === current.origin) {
      return { action: 'authorize', redirectUri: parsed.toString() };
    }
    // Only allow cross-origin canonicalization for strict same-site aliases
    // (same hostname HTTP -> HTTPS upgrade, or www.<apex> -> <apex>) and never
    // when the caller disables switching (e.g. authenticated account binding
    // where host-only session cookies do not carry across subdomains).
    const sameHostUpgrade =
      current.protocol === 'http:' &&
      parsed.hostname === current.hostname &&
      (!current.port || current.port === '80') &&
      !parsed.port;
    const wwwToApex = current.hostname === `www.${parsed.hostname}`;
    if (
      options?.allowOriginSwitch !== false &&
      parsed.protocol === 'https:' &&
      (sameHostUpgrade || wwwToApex)
    ) {
      const nextPath = `${currentLocation?.pathname || '/login'}${currentLocation?.search || ''}${currentLocation?.hash || ''}`;
      return { action: 'switch_origin', targetUrl: `${parsed.origin}${nextPath}` };
    }
  } catch {
    return { action: 'authorize', redirectUri: fallback };
  }
  return { action: 'authorize', redirectUri: fallback };
}
