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

export const RATE_LIMIT_TOAST_ID = 'global-api-rate-limit';

export function parseRetryAfterMs(value, nowMs = Date.now()) {
  const normalized = String(value ?? '').trim();
  if (!normalized) return null;

  const seconds = Number(normalized);
  if (Number.isFinite(seconds) && seconds >= 0) {
    return seconds * 1000;
  }

  const deadline = Date.parse(normalized);
  if (!Number.isFinite(deadline)) return null;
  return Math.max(0, deadline - nowMs);
}

export function createRateLimitToastGate({
  now = () => Date.now(),
  fallbackMs = 3000,
} = {}) {
  let toastUntil = 0;

  return {
    shouldShow(retryAfter) {
      const current = now();
      if (current < toastUntil) return false;
      const retryAfterMs = parseRetryAfterMs(retryAfter, current);
      toastUntil = current + Math.max(retryAfterMs ?? fallbackMs, fallbackMs);
      return true;
    },
  };
}

// Weak references retain no credentials and allow the same Error to travel
// through the API interceptor and component catches without duplicate toasts.
export function createErrorNotificationGate() {
  const reported = new WeakSet();
  return (error) => {
    if (!error || typeof error !== 'object') return true;
    if (reported.has(error)) return false;
    reported.add(error);
    return true;
  };
}

export function rateLimitMessage(retryAfter, globalSite, nowMs = Date.now()) {
  const delay = parseRetryAfterMs(retryAfter, nowMs);
  if (delay === null || delay <= 0) {
    return globalSite
      ? 'Too many requests. Please try again shortly.'
      : '操作过于频繁，请稍后再试。';
  }
  const seconds = Math.max(1, Math.ceil(delay / 1000));
  if (seconds >= 60) {
    const minutes = Math.ceil(seconds / 60);
    return globalSite
      ? `Too many requests. Try again in ${minutes} ${minutes === 1 ? 'minute' : 'minutes'}.`
      : `操作过于频繁，请在 ${minutes} 分钟后重试。`;
  }
  return globalSite
    ? `Too many requests. Try again in ${seconds} ${seconds === 1 ? 'second' : 'seconds'}.`
    : `操作过于频繁，请在 ${seconds} 秒后重试。`;
}
