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

const RECOVERY_QUERY = '__beefapi_reload';
const RECOVERY_STORAGE_PREFIX = 'beefapi:chunk-recovery:';
const RECOVERY_WINDOW_MS = 60000;
const recoveryInFlight = new WeakSet();

function isRecentRecovery(value, currentTime) {
  const timestamp = Number(value);
  return (
    Number.isFinite(timestamp) &&
    timestamp > 0 &&
    currentTime >= timestamp &&
    currentTime - timestamp < RECOVERY_WINDOW_MS
  );
}

function errorText(error) {
  if (typeof error === 'string') return error;
  if (!error) return '';
  return [error.name, error.message].filter(Boolean).join(': ');
}

export function isChunkLoadError(error) {
  const message = errorText(error);
  return [
    /ChunkLoadError/i,
    /Loading (?:CSS )?chunk [^ ]+ failed/i,
    /Failed to fetch dynamically imported module/i,
    /Importing a module script failed/i,
    /error loading dynamically imported module/i,
    /Unable to preload CSS/i,
  ].some((pattern) => pattern.test(message));
}

export function recoverFromChunkLoadError(
  error,
  runtime = typeof window === 'undefined' ? null : window,
  now = Date.now,
) {
  if (!runtime || !isChunkLoadError(error) || recoveryInFlight.has(runtime)) {
    return false;
  }

  let currentURL;
  try {
    currentURL = new URL(runtime.location.href);
  } catch {
    return false;
  }
  const currentTime = Number(now());
  if (!Number.isFinite(currentTime)) return false;
  if (
    isRecentRecovery(
      currentURL.searchParams.get(RECOVERY_QUERY),
      currentTime,
    )
  ) {
    return false;
  }

  const storageKey = `${RECOVERY_STORAGE_PREFIX}${currentURL.pathname}`;
  try {
    if (
      isRecentRecovery(runtime.sessionStorage?.getItem(storageKey), currentTime)
    ) {
      return false;
    }
    runtime.sessionStorage?.setItem(storageKey, String(currentTime));
  } catch {
    // Some mobile/privacy modes disable sessionStorage. The query marker still
    // prevents a reload loop after navigation completes.
  }

  recoveryInFlight.add(runtime);
  currentURL.searchParams.set(RECOVERY_QUERY, String(currentTime));
  runtime.location.replace(currentURL.toString());
  return true;
}

function removeRecoveryQuery(runtime, now) {
  if (!runtime?.history?.replaceState) return;
  try {
    const currentURL = new URL(runtime.location.href);
    const marker = currentURL.searchParams.get(RECOVERY_QUERY);
    if (!marker) return;

    const currentTime = Number(now());
    if (!Number.isFinite(currentTime)) return;
    if (isRecentRecovery(marker, currentTime)) {
      const storageKey = `${RECOVERY_STORAGE_PREFIX}${currentURL.pathname}`;
      const storedMarker = runtime.sessionStorage?.getItem(storageKey);
      if (storedMarker !== marker) return;
    }

    currentURL.searchParams.delete(RECOVERY_QUERY);
    runtime.history.replaceState(
      runtime.history.state,
      '',
      currentURL.toString(),
    );
  } catch {
    // URL cleanup is cosmetic; sessionStorage still prevents a reload loop.
  }
}

export function installChunkLoadRecovery(
  runtime = typeof window === 'undefined' ? null : window,
  now = Date.now,
) {
  if (!runtime?.addEventListener) return () => {};

  const handleError = (event) => {
    recoverFromChunkLoadError(event?.error || event?.message, runtime, now);
  };
  const handleRejection = (event) => {
    recoverFromChunkLoadError(event?.reason, runtime, now);
  };
  const handleVitePreloadError = (event) => {
    if (recoverFromChunkLoadError(event?.payload, runtime, now)) {
      event.preventDefault?.();
    }
  };
  runtime.addEventListener('error', handleError);
  runtime.addEventListener('unhandledrejection', handleRejection);
  runtime.addEventListener('vite:preloadError', handleVitePreloadError);
  removeRecoveryQuery(runtime, now);

  return () => {
    runtime.removeEventListener('error', handleError);
    runtime.removeEventListener('unhandledrejection', handleRejection);
    runtime.removeEventListener('vite:preloadError', handleVitePreloadError);
  };
}
