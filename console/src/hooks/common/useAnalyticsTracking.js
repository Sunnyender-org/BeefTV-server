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

import { useEffect, useContext } from 'react';
import { UserContext } from '../../context/User';
import {
  nextAnalyticsSession,
  analyticsUserId,
  analyticsSafePath,
} from '../../helpers/analytics-session';
import { useLocation } from 'react-router-dom';
import { API } from '../../helpers/api';
import {
  ANALYTICS_COOKIE_NAMES,
  isInternalAnalyticsHost,
  readAnalyticsCookie,
  readAnalyticsCookies,
  resolveAnalyticsAttribution,
  resolveAnalyticsVisitorId,
} from '../../helpers/analytics-attribution';
import { analyticsActionFailure } from '../../helpers/analytics-actions';
import { createAnalyticsBatcher } from '../../helpers/analytics-batcher';
import { buildAnalyticsEventId } from '../../helpers/analytics-event-id';
import { isOnlineWorkspacePath } from '../../pages/OnlineExperience/workspace-paths';

const VISITOR_KEY = ANALYTICS_COOKIE_NAMES.visitor;
const SOURCE_KEY = ANALYTICS_COOKIE_NAMES.source;
const MEDIUM_KEY = ANALYTICS_COOKIE_NAMES.medium;
const CAMPAIGN_KEY = ANALYTICS_COOKIE_NAMES.campaign;
const AD_ID_KEY = ANALYTICS_COOKIE_NAMES.adId;
const ENTRY_VIEW_MARK_PREFIX = 'beefapi_entry_viewed';
const ANALYTICS_BATCH_PATH = '/api/analytics/events/batch';

const analyticsBatcher = createAnalyticsBatcher({
  send: (events) =>
    API.post(ANALYTICS_BATCH_PATH, { events }, { skipErrorHandler: true }),
});

function analyticsBatchUrl() {
  const baseURL = String(API.defaults?.baseURL || '').replace(/\/$/, '');
  return `${baseURL}${ANALYTICS_BATCH_PATH}`;
}

function sendAnalyticsBatchOnPageHide(events) {
  const body = JSON.stringify({ events });
  const url = analyticsBatchUrl();
  try {
    if (
      window.navigator?.sendBeacon?.(
        url,
        // Keep this CORS-safelisted so a separate API origin does not need a
        // teardown-time preflight. The backend JSON decoder is content-type agnostic.
        new Blob([body], { type: 'text/plain;charset=UTF-8' }),
      )
    ) {
      return;
    }
  } catch {
    // Fall through to keepalive fetch when Beacon is unavailable or rejected.
  }
  try {
    window
      .fetch(url, {
        method: 'POST',
        headers: { 'Content-Type': 'text/plain;charset=UTF-8' },
        body,
        credentials: 'include',
        keepalive: true,
      })
      .catch(() => {});
  } catch {
    // Page teardown analytics are best-effort and must never retry-loop.
  }
}

function randomId(prefix) {
  const part =
    typeof crypto !== 'undefined' && crypto.randomUUID
      ? crypto.randomUUID()
      : `${Date.now()}-${Math.random().toString(16).slice(2)}`;
  return `${prefix}-${part}`;
}

function setCookie(name, value, maxAgeSeconds = 60 * 60 * 24 * 365) {
  if (!value) return;
  // The server-rendered pages set these cookies with Secure on https. The SPA
  // shares the same cookies, so it must not rewrite one with the attribute
  // removed.
  const secure =
    typeof window !== 'undefined' && window.location.protocol === 'https:'
      ? '; Secure'
      : '';
  document.cookie = `${name}=${encodeURIComponent(value)}; path=/; max-age=${maxAgeSeconds}; SameSite=Lax${secure}`;
}

// sourceFromReferrer uses the same internal-host boundary as the server, so a
// jump from docs.global.beefapi.com to global.beefapi.com is navigation rather
// than a new acquisition source on either side.
function sourceFromReferrer() {
  if (!document.referrer) return '';
  try {
    const url = new URL(document.referrer);
    if (isInternalAnalyticsHost(url.hostname)) return '';
    if (url.hostname === window.location.hostname) return '';
    return url.hostname;
  } catch {
    return '';
  }
}

function currentPathFromLocation(location) {
  if (location) return location.pathname;
  if (typeof window === 'undefined') return '';
  return window.location.pathname;
}

// readAttribution resolves the current visit's acquisition fields. The
// server-rendered cookie is consulted before the SPA's own storage, because the
// server computed it for this navigation, while the stored value may belong to
// an earlier campaign.
function readAttribution(location) {
  const search =
    location?.search ||
    (typeof window !== 'undefined' ? window.location.search : '');
  const params = new URLSearchParams(search);
  const attribution = resolveAnalyticsAttribution({
    params,
    storage: localStorage,
    cookies: readAnalyticsCookies(),
    referrerSource: sourceFromReferrer(),
  });
  const { source, medium, campaign, ad_id: adId } = attribution;
  localStorage.setItem(SOURCE_KEY, source);
  if (medium) localStorage.setItem(MEDIUM_KEY, medium);
  if (campaign) localStorage.setItem(CAMPAIGN_KEY, campaign);
  if (adId) localStorage.setItem(AD_ID_KEY, adId);
  setCookie(SOURCE_KEY, source);
  setCookie(MEDIUM_KEY, medium);
  setCookie(CAMPAIGN_KEY, campaign);
  setCookie(AD_ID_KEY, adId);
  return attribution;
}

function analyticsIds(active = true) {
  if (typeof window === 'undefined') return null;
  // Adopt the visitor the server-rendered page already recorded instead of
  // minting a second one; only a genuinely fresh browser gets a new id.
  const visitorId = resolveAnalyticsVisitorId({
    storageValue: localStorage.getItem(VISITOR_KEY),
    cookieValue: readAnalyticsCookie(VISITOR_KEY),
    createId: () => randomId('v'),
  });
  localStorage.setItem(VISITOR_KEY, visitorId);
  const session = nextAnalyticsSession({
    storage: sessionStorage,
    userId: analyticsUserId(localStorage),
    randomId,
    active,
  });
  setCookie(VISITOR_KEY, visitorId);
  setCookie('beefapi_session_id', session.sessionId, 60 * 60 * 8);
  return { visitorId, ...session };
}

export function trackAnalyticsEvent(eventType, options = {}) {
  try {
    const active =
      document.visibilityState !== 'hidden' &&
      !['entry_view', 'experience_view'].includes(eventType);
    // Never memoize session IDs: inactivity or account changes can happen while
    // a mounted page keeps the same click handler.
    const ids = analyticsIds(active);
    if (!ids || !eventType) return Promise.resolve();
    const attribution = readAttribution();
    const path = analyticsSafePath(options.path || currentPathFromLocation());
    const eventKey = options.eventKey || options.entryKey || '';
    const eventLabel = options.eventLabel || options.entryLabel || '';
    analyticsBatcher.enqueue({
      event_id: buildAnalyticsEventId({
        explicitId: options.eventId,
        sessionId: ids.sessionId,
        eventType,
        eventKey,
        dedupeKey: options.dedupeKey,
      }),
      event_type: eventType,
      event_key: eventKey,
      event_label: eventLabel,
      visitor_id: ids.visitorId,
      session_id: ids.sessionId,
      occurred_at_ms: ids.occurredAtMS,
      sequence: ids.sequence,
      observed_user_id: ids.observedUserId,
      path,
      referrer: analyticsSafePath(document.referrer),
      metadata: options.metadata,
      ...attribution,
    });
  } catch {
    // Privacy mode/blocked storage and telemetry errors cannot break product UI.
  }
  return Promise.resolve();
}

export function trackAnalyticsActionFailure(eventKey) {
  const options = analyticsActionFailure(eventKey);
  if (options) return trackAnalyticsEvent('action_failure', options);
  return Promise.resolve();
}

function entryFromElement(target) {
  const element = target?.closest?.('[data-analytics-entry]');
  if (!element) return null;
  const key = element.getAttribute('data-analytics-entry') || '';
  if (!key) return null;
  const label = element.getAttribute('data-analytics-label') || key;
  return { element, key, label };
}

function trackVisibleEntries(path) {
  if (typeof document === 'undefined') return;
  document.querySelectorAll('[data-analytics-entry]').forEach((element) => {
    const entry = entryFromElement(element);
    if (!entry) return;
    const marker = `${ENTRY_VIEW_MARK_PREFIX}:${sessionStorage.getItem('beefapi_session_id')}:${path}:${entry.key}`;
    if (sessionStorage.getItem(marker)) return;
    sessionStorage.setItem(marker, '1');
    trackAnalyticsEvent('entry_view', {
      eventKey: entry.key,
      eventLabel: entry.label,
      path,
    });
  });
}

function isOnlineExperiencePath(path) {
  const pathname = String(path ?? '').split('?')[0];
  return isOnlineWorkspacePath(pathname);
}

export function useAnalyticsTracking() {
  const location = useLocation();
  const userContext = useContext(UserContext);
  const userId = Array.isArray(userContext) ? userContext[0]?.user?.id : 0;

  useEffect(() => {
    const path = currentPathFromLocation(location);
    trackAnalyticsEvent('page_view', {
      path,
    });
    if (isOnlineExperiencePath(path)) {
      trackAnalyticsEvent('experience_view', {
        eventKey: 'online_experience',
        eventLabel: '在线体验',
        path,
        dedupeKey: path,
      });
    }
    const timer = window.setTimeout(() => trackVisibleEntries(path), 0);
    return () => window.clearTimeout(timer);
  }, [userId, location.pathname, location.search]);

  useEffect(() => {
    const onPageHide = () => {
      analyticsBatcher.drain(sendAnalyticsBatchOnPageHide);
    };
    window.addEventListener('pagehide', onPageHide);
    return () => window.removeEventListener('pagehide', onPageHide);
  }, []);

  useEffect(() => {
    const onClick = (event) => {
      const target = event.target?.closest?.('a,button,[role="button"]');
      if (!target) return;
      const path = currentPathFromLocation(location);
      const entry = entryFromElement(target);
      if (!entry) {
        trackAnalyticsEvent('click', {
          path,
          eventLabel: target.tagName === 'A' ? '点击链接' : '点击按钮',
        });
      }
      if (entry) {
        trackAnalyticsEvent('entry_click', {
          eventKey: entry.key,
          eventLabel: entry.label,
          path,
          metadata: {
            href: analyticsSafePath(entry.element.getAttribute('href') || ''),
            label: entry.label,
          },
        });
      }
    };
    document.addEventListener('click', onClick, true);
    return () => document.removeEventListener('click', onClick, true);
  }, [location]);
}
