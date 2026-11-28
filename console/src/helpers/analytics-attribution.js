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

// The server-rendered public pages (for example the /guides answer pages) record
// a visit and set these cookies before the SPA boots. This module is the single
// place that decides how the SPA reads them, so a visitor who lands on a
// server-rendered page and then clicks through to /console keeps the same
// visitor and the same acquisition source.
//
// Precedence per field, highest first:
//   1. explicit parameters on the URL the SPA is currently on
//   2. the server-rendered cookie, computed for this navigation
//   3. the value already stored by the SPA (established browser identity)
//   4. the document referrer host, then "direct"
//
// The visitor id follows the same order and for the same reason: a cookie
// present on this navigation is what the server just attributed the page view
// to, so adopting storage first would split one visit across two visitors.
//
// The answer slug is deliberately read-only here: the SPA never rewrites it, so
// the server keeps owning which answer page a registration is attributed to.
// The session id is also not adopted from the cookie: session rotation on idle
// and account switching stays owned by nextAnalyticsSession.

export const ANALYTICS_COOKIE_NAMES = {
  visitor: 'beefapi_visitor_id',
  session: 'beefapi_session_id',
  source: 'beefapi_source',
  medium: 'beefapi_medium',
  campaign: 'beefapi_campaign',
  adId: 'beefapi_ad_id',
  answerSlug: 'beefapi_answer_slug',
};

function firstNonEmpty(...values) {
  for (const value of values) {
    const trimmed = typeof value === 'string' ? value.trim() : '';
    if (trimmed) return trimmed;
  }
  return '';
}

export function readAnalyticsCookie(name, cookieString) {
  const source =
    cookieString ?? (typeof document === 'undefined' ? '' : document.cookie);
  if (!name || !source) return '';
  for (const part of source.split(';')) {
    const separator = part.indexOf('=');
    if (separator < 0) continue;
    if (part.slice(0, separator).trim() !== name) continue;
    const raw = part.slice(separator + 1).trim();
    try {
      return decodeURIComponent(raw);
    } catch {
      return raw;
    }
  }
  return '';
}

export function readAnalyticsCookies(cookieString) {
  const cookies = {};
  for (const [key, name] of Object.entries(ANALYTICS_COOKIE_NAMES)) {
    cookies[key] = readAnalyticsCookie(name, cookieString);
  }
  return cookies;
}

// A cookie value can be seeded from the server, so it is only trusted after the
// same basic shape check the server-generated identifiers use.
export function isAnalyticsIdentifier(value) {
  return typeof value === 'string' && /^[A-Za-z0-9._:-]{1,128}$/.test(value);
}

// resolveAnalyticsVisitorId prefers the server-set cookie. The server has
// already recorded this navigation against that id, so keeping an older stored
// id would attribute the page view and the later registration to two visitors.
export function resolveAnalyticsVisitorId({
  storageValue,
  cookieValue,
  createId,
}) {
  const cookie = firstNonEmpty(cookieValue);
  if (isAnalyticsIdentifier(cookie)) return cookie;
  const stored = firstNonEmpty(storageValue);
  if (isAnalyticsIdentifier(stored)) return stored;
  return createId();
}

// isInternalAnalyticsHost mirrors publicAnalyticsInternalHost in
// controller/analytics_privacy.go. Keep the two lists and their boundary cases
// in step: navigating between BeefAPI's own hosts is not a new acquisition
// source, while a lookalike domain such as beefapi.com.evil.example is not
// internal. The paired tests on both sides fail if the two drift apart.
const INTERNAL_ANALYTICS_HOSTS = new Set([
  'beefapi.com',
  'localhost',
  '127.0.0.1',
  '::1',
]);

export function isInternalAnalyticsHost(hostname) {
  const host = String(hostname || '')
    .trim()
    .toLowerCase()
    .replace(/\.$/, '')
    .replace(/^\[|\]$/g, '');
  if (!host) return false;
  if (INTERNAL_ANALYTICS_HOSTS.has(host)) return true;
  return host.endsWith('.beefapi.com') || host.endsWith('.localhost');
}

export function resolveAnalyticsAttribution({
  params,
  storage = {},
  cookies = {},
  referrerSource = '',
}) {
  const read = (key) => {
    try {
      return storage?.getItem?.(key) || '';
    } catch {
      return '';
    }
  };
  const param = (key) => params?.get?.(key) || '';
  const source =
    firstNonEmpty(
      param('utm_source'),
      cookies.source,
      read(ANALYTICS_COOKIE_NAMES.source),
      referrerSource,
    ) || 'direct';
  const medium = firstNonEmpty(
    param('utm_medium'),
    cookies.medium,
    read(ANALYTICS_COOKIE_NAMES.medium),
  );
  const campaign = firstNonEmpty(
    param('utm_campaign'),
    cookies.campaign,
    read(ANALYTICS_COOKIE_NAMES.campaign),
  );
  const adId = firstNonEmpty(
    param('ad_id'),
    param('utm_content'),
    cookies.adId,
    read(ANALYTICS_COOKIE_NAMES.adId),
  );
  return { source, medium, campaign, ad_id: adId };
}
