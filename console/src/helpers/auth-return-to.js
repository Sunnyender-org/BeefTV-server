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

export const AUTH_RETURN_TO_KEY = 'post_login_redirect';

export const sanitizeAuthReturnTo = (value) => {
  if (typeof value !== 'string' || value.length === 0) return '';
  if (!value.startsWith('/') || value.startsWith('//')) return '';
  if (/\\|[\u0000-\u001f\u007f]/.test(value)) return '';
  return value;
};

export const authReturnToFromLocation = (location) => {
  if (!location?.pathname) return '';
  return sanitizeAuthReturnTo(
    `${location.pathname}${location.search || ''}${location.hash || ''}`,
  );
};

export const clearAuthReturnTo = (storage) => {
  try {
    storage?.removeItem(AUTH_RETURN_TO_KEY);
  } catch {
    // Storage denial must never block authentication.
  }
};

export const saveAuthReturnTo = (storage, value) => {
  const target = sanitizeAuthReturnTo(value);
  if (!target) {
    clearAuthReturnTo(storage);
    return false;
  }
  try {
    storage?.setItem(AUTH_RETURN_TO_KEY, target);
    return true;
  } catch {
    return false;
  }
};

export const readAuthReturnTo = (storage) => {
  try {
    return sanitizeAuthReturnTo(storage?.getItem(AUTH_RETURN_TO_KEY) || '');
  } catch {
    return '';
  }
};

export const consumeAuthReturnTo = (storage, fallback = '') => {
  const target = readAuthReturnTo(storage);
  clearAuthReturnTo(storage);
  return target || sanitizeAuthReturnTo(fallback);
};

const normalizeAuthPath = (value) => {
  const target = sanitizeAuthReturnTo(value);
  if (!target) return '';
  const rawPath = target.split(/[?#]/, 1)[0];
  return rawPath.length > 1 ? rawPath.replace(/\/+$/, '') : rawPath;
};

export const isDesktopAuthReturnTo = (value) =>
  normalizeAuthPath(value) === '/desktop-auth';

export const isWebAuthReturnTo = (value) =>
  normalizeAuthPath(value) === '/oauth/web/authorize';

export const isConsentReturnTo = (value) =>
  isDesktopAuthReturnTo(value) || isWebAuthReturnTo(value);

export const isAuthEntryPath = (value) => {
  const path = normalizeAuthPath(value);
  return path === '/login' || path === '/register';
};

export const resolvePostAuthDestination = ({
  location,
  storage,
  fallback = '/console/token',
  consume = false,
  allowStoredDesktopAuth = true,
} = {}) => {
  const fromTarget = authReturnToFromLocation(location?.state?.from);
  const savedTarget = readAuthReturnTo(storage);
  const savedIsDisposable =
    Boolean(savedTarget) &&
    (isAuthEntryPath(savedTarget) ||
      (!allowStoredDesktopAuth && isConsentReturnTo(savedTarget)));

  if (fromTarget && !isAuthEntryPath(fromTarget)) {
    if (consume && (savedTarget === fromTarget || savedIsDisposable)) {
      clearAuthReturnTo(storage);
    }
    return fromTarget;
  }

  if (savedTarget && !savedIsDisposable) {
    if (consume) {
      clearAuthReturnTo(storage);
    }
    return savedTarget;
  }

  if (consume && savedIsDisposable) {
    clearAuthReturnTo(storage);
  }

  const sanitizedFallback = sanitizeAuthReturnTo(fallback);
  if (sanitizedFallback && !isAuthEntryPath(sanitizedFallback)) {
    return sanitizedFallback;
  }
  return '/console';
};

export const consumePostAuthDestination = (options = {}) =>
  resolvePostAuthDestination({ ...options, consume: true });

export const preserveDesktopAuthReturnTo = (storage, location) => {
  const target = authReturnToFromLocation(location);
  if (!isConsentReturnTo(target)) {
    return false;
  }
  return saveAuthReturnTo(storage, target);
};
