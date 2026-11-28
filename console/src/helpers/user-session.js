import { preserveDesktopAuthReturnTo } from './auth-return-to';
import { refreshAPI } from './api-instance';

const ANONYMOUS_PROBE_TTL_MS = 5000;
const DEFAULT_PROBE_TIMEOUT_MS = 4000;

const inflightProbeByWindow = new WeakMap();
const anonymousUntilByWindow = new WeakMap();
const recoveredUserByWindow = new WeakMap();
const probeEpochByWindow = new WeakMap();

function normalizeSessionUser(candidate) {
  return candidate && Number.isInteger(candidate.id) && candidate.id > 0
    ? candidate
    : null;
}

function getProbeEpoch(win) {
  return (win && typeof win === 'object' && probeEpochByWindow.get(win)) || 0;
}

function advanceProbeEpoch(win) {
  if (!win || typeof win !== 'object') return 0;
  const next = getProbeEpoch(win) + 1;
  probeEpochByWindow.set(win, next);
  const entry = inflightProbeByWindow.get(win);
  if (entry) {
    entry.controller?.abort();
    inflightProbeByWindow.delete(win);
  }
  return next;
}

// The cached user restores the UI; server cookies and API authorization remain authoritative.
export function readCachedUser(
  storage = globalThis.localStorage,
  win = globalThis.window,
) {
  try {
    const parsed = normalizeSessionUser(JSON.parse(storage?.getItem('user')));
    if (parsed) return parsed;
  } catch {
    // Fall through to in-memory recovered session if storage is blocked/corrupt.
  }
  if (
    storage === globalThis.localStorage &&
    win &&
    typeof win === 'object' &&
    recoveredUserByWindow.has(win)
  ) {
    return recoveredUserByWindow.get(win) || null;
  }
  return null;
}

export function canProbeServerSession(win = globalThis.window) {
  if (!win || typeof win.fetch !== 'function') return false;
  const until = anonymousUntilByWindow.get(win) || 0;
  return Date.now() >= until;
}

export function markServerSessionAnonymous(
  win = globalThis.window,
  ttlMs = ANONYMOUS_PROBE_TTL_MS,
) {
  if (win && typeof win === 'object') {
    advanceProbeEpoch(win);
    recoveredUserByWindow.delete(win);
    anonymousUntilByWindow.set(win, Date.now() + ttlMs);
  }
}

export function clearServerSessionProbe(win = globalThis.window) {
  if (win && typeof win === 'object') {
    advanceProbeEpoch(win);
    anonymousUntilByWindow.delete(win);
  }
}

export function clearLocalSessionUser({
  storage = globalThis.localStorage,
  win = globalThis.window,
  markAnonymous = true,
} = {}) {
  try {
    storage?.removeItem('user');
  } catch {
    // Ignore storage errors.
  }
  if (win && typeof win === 'object') {
    recoveredUserByWindow.delete(win);
    if (markAnonymous) {
      markServerSessionAnonymous(win);
    } else {
      advanceProbeEpoch(win);
    }
  }
}

export async function probeServerUserSession({
  win = globalThis.window,
  storage = globalThis.localStorage,
  timeoutMs = DEFAULT_PROBE_TIMEOUT_MS,
  force = false,
} = {}) {
  const cached = readCachedUser(storage, win);
  if (cached) {
    return { status: 'authenticated', user: cached };
  }
  if (!win || typeof win.fetch !== 'function') {
    return { status: 'anonymous', user: null };
  }
  if (!force && !canProbeServerSession(win)) {
    return { status: 'anonymous', user: null };
  }
  if (force) {
    anonymousUntilByWindow.delete(win);
  }

  const existing = inflightProbeByWindow.get(win);
  if (existing) return existing.promise;

  const startEpoch = getProbeEpoch(win);
  const controller =
    typeof AbortController === 'function' ? new AbortController() : null;
  const timer =
    controller && timeoutMs > 0
      ? setTimeout(() => controller.abort(), timeoutMs)
      : null;

  const promise = win
    .fetch('/api/user/session', {
      method: 'GET',
      credentials: 'same-origin',
      headers: { Accept: 'application/json' },
      ...(controller ? { signal: controller.signal } : {}),
    })
    .then(async (response) => {
      if (getProbeEpoch(win) !== startEpoch) {
        return { status: 'anonymous', user: null };
      }
      if (response.status === 401) {
        anonymousUntilByWindow.set(win, Date.now() + ANONYMOUS_PROBE_TTL_MS);
        return { status: 'anonymous', user: null };
      }
      if (!response.ok) {
        return { status: 'error', user: null };
      }
      const payload = await response.json().catch(() => null);
      if (getProbeEpoch(win) !== startEpoch) {
        return { status: 'anonymous', user: null };
      }
      if (!payload || payload.success !== true) {
        return { status: 'error', user: null };
      }
      if (payload.data === null) {
        anonymousUntilByWindow.set(win, Date.now() + ANONYMOUS_PROBE_TTL_MS);
        return { status: 'anonymous', user: null };
      }
      const user = normalizeSessionUser(payload.data);
      if (!user) {
        return { status: 'error', user: null };
      }
      recoveredUserByWindow.set(win, user);
      try {
        storage?.setItem('user', JSON.stringify(user));
      } catch {
        // Retain recoveredUserByWindow when browser storage writes are denied.
      }
      anonymousUntilByWindow.delete(win);
      refreshAPI();
      return { status: 'authenticated', user };
    })
    .catch(() => {
      if (getProbeEpoch(win) !== startEpoch) {
        return { status: 'anonymous', user: null };
      }
      return { status: 'error', user: null };
    })
    .finally(() => {
      if (timer) clearTimeout(timer);
      if (inflightProbeByWindow.get(win)?.promise === promise) {
        inflightProbeByWindow.delete(win);
      }
    });

  inflightProbeByWindow.set(win, { promise, controller });
  return promise;
}

export async function performServerLogout({
  requestLogout,
  storage = globalThis.localStorage,
  win = globalThis.window,
  onLoggedOut,
  onError,
  fallbackMessage = '退出登录失败，请重试',
} = {}) {
  try {
    const res = await requestLogout();
    if (res?.data?.success !== true) {
      onError?.(res?.data?.message || fallbackMessage);
      return false;
    }
    clearLocalSessionUser({ storage, win, markAnonymous: true });
    onLoggedOut?.();
    return true;
  } catch (error) {
    onError?.(error?.message || fallbackMessage);
    return false;
  }
}

export function expireUserSession({
  storage = localStorage,
  session = typeof window !== 'undefined' ? window.sessionStorage : undefined,
  location = typeof window !== 'undefined' ? window.location : undefined,
  win = typeof window !== 'undefined' ? window : undefined,
  redirect = (path) => window.location.assign(path),
  skipRedirect = false,
} = {}) {
  preserveDesktopAuthReturnTo(session, location);
  clearLocalSessionUser({ storage, win, markAnonymous: false });
  if (!skipRedirect) redirect('/login?expired=true');
}
