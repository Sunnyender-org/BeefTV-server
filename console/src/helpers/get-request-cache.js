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

function stableValue(value) {
  if (Array.isArray(value)) return value.map(stableValue);
  if (value && typeof value === 'object') {
    return Object.keys(value)
      .sort()
      .reduce((result, key) => {
        result[key] = stableValue(value[key]);
        return result;
      }, {});
  }
  return value;
}

function requestKey(userScope, url, config) {
  const baseURL = config?.baseURL || '';
  const params = JSON.stringify(stableValue(config?.params || {}));
  return `${userScope}|${baseURL}|${url}|${params}`;
}

function invalidationKey(userScope, url) {
  return `${userScope}|${url}`;
}

export function createGetRequestCache({
  request,
  getUserScope = () => '',
  now = () => Date.now(),
}) {
  const inFlight = new Map();
  const cachedResponses = new Map();
  const invalidationVersions = new Map();

  const get = (url, config = {}) => {
    if (config.disableDuplicate) return request(url, config);

    const userScope = String(getUserScope(config) ?? '');
    const key = requestKey(userScope, url, config);
    const forceRefresh = config.forceRefresh === true;
    const versionKey = invalidationKey(userScope, url);
    if (forceRefresh) {
      invalidationVersions.set(
        versionKey,
        (invalidationVersions.get(versionKey) || 0) + 1,
      );
    }
    const requestVersion = invalidationVersions.get(versionKey) || 0;
    const cached = forceRefresh ? null : cachedResponses.get(key);
    if (forceRefresh) {
      cachedResponses.delete(key);
    } else if (cached && cached.expiresAt > now()) {
      return Promise.resolve(cached.response);
    }
    if (cached) cachedResponses.delete(key);
    if (!forceRefresh && inFlight.has(key)) return inFlight.get(key);

    const pending = Promise.resolve(request(url, config))
      .then((response) => {
        const ttlMs = Number(config.cacheTtlMs) || 0;
        if (
          ttlMs > 0 &&
          response?.data?.success !== false &&
          (invalidationVersions.get(versionKey) || 0) === requestVersion
        ) {
          cachedResponses.set(key, {
            response,
            expiresAt: now() + ttlMs,
            url,
            userScope,
          });
        }
        return response;
      })
      .finally(() => {
        if (inFlight.get(key) === pending) inFlight.delete(key);
      });
    inFlight.set(key, pending);
    return pending;
  };

  const invalidate = (url, userScope = getUserScope()) => {
    const normalizedScope = String(userScope ?? '');
    const versionKey = invalidationKey(normalizedScope, url);
    invalidationVersions.set(
      versionKey,
      (invalidationVersions.get(versionKey) || 0) + 1,
    );
    for (const [key, cached] of cachedResponses) {
      if (cached.url === url && cached.userScope === normalizedScope) {
        cachedResponses.delete(key);
      }
    }
  };

  return { get, invalidate };
}
