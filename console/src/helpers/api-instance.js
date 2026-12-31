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

import { createGetRequestCache } from './get-request-cache';

let refreshAPIImpl = () => {};

export function bindAPIRefresh(fn) {
  const previous = refreshAPIImpl;
  refreshAPIImpl = typeof fn === 'function' ? fn : () => {};
  return () => {
    refreshAPIImpl = previous;
  };
}

export function refreshAPI() {
  refreshAPIImpl();
}

function applyIdentityHeader(config, userId) {
  const headers = config.headers || {};
  if (typeof headers.set === 'function') {
    headers.set('New-API-User', userId);
  } else {
    headers['New-API-User'] = userId;
  }
  config.headers = headers;
  return config;
}

function applyLocaleHeader(config, locale) {
  if (!locale) return config;
  const headers = config.headers || {};
  const hasExplicit =
    typeof headers.has === 'function'
      ? headers.has('X-BeefTV-Locale')
      : Boolean(headers['X-BeefTV-Locale'] || headers['x-beeftv-locale']);
  if (!hasExplicit) {
    if (typeof headers.set === 'function') {
      headers.set('X-BeefTV-Locale', locale);
    } else {
      headers['X-BeefTV-Locale'] = locale;
    }
  }
  config.headers = headers;
  return config;
}

export function configureAPIInstance(
  instance,
  { getUserScope, onResponseError, getIdentityHeader, getLocaleHeader },
) {
  if (
    (typeof getIdentityHeader === 'function' ||
      typeof getLocaleHeader === 'function') &&
    instance.interceptors?.request?.use
  ) {
    instance.interceptors.request.use((config) => {
      if (typeof getIdentityHeader === 'function') {
        applyIdentityHeader(config, getIdentityHeader());
      }
      if (typeof getLocaleHeader === 'function') {
        applyLocaleHeader(config, getLocaleHeader());
      }
      return config;
    });
  }
  const requestCache = createGetRequestCache({
    request: instance.get.bind(instance),
    getUserScope,
  });
  instance.get = requestCache.get;
  instance.interceptors.response.use(
    (response) => response,
    (error) => {
      if (!error?.config?.skipErrorHandler) onResponseError(error);
      return Promise.reject(error);
    },
  );
  return { invalidate: requestCache.invalidate };
}
