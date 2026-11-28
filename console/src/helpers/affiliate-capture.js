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

export const AFF_STORAGE_KEY = 'aff';

function storageOrDefault(storage) {
  if (storage) {
    return storage;
  }
  try {
    return globalThis.localStorage;
  } catch {
    return null;
  }
}

export function normalizeAffCode(value) {
  if (typeof value !== 'string') {
    return '';
  }
  return value.trim();
}

export function readStoredAffCode(storage) {
  try {
    return normalizeAffCode(
      storageOrDefault(storage)?.getItem(AFF_STORAGE_KEY) || '',
    );
  } catch {
    return '';
  }
}

export function writeStoredAffCode(value, storage) {
  const code = normalizeAffCode(value);
  const store = storageOrDefault(storage);
  try {
    if (!code) {
      store?.removeItem(AFF_STORAGE_KEY);
      return '';
    }
    store?.setItem(AFF_STORAGE_KEY, code);
    return code;
  } catch {
    return code;
  }
}

export function clearStoredAffCode(storage) {
  writeStoredAffCode('', storage);
}

export function affCodeFromSearch(search) {
  if (typeof search !== 'string' || search === '') {
    return '';
  }
  try {
    if (/^https?:\/\//i.test(search)) {
      return normalizeAffCode(new URL(search).searchParams.get('aff') || '');
    }
    const queryIndex = search.indexOf('?');
    const query =
      queryIndex >= 0
        ? search.slice(queryIndex + 1)
        : search.startsWith('/')
          ? ''
          : search;
    return normalizeAffCode(new URLSearchParams(query).get('aff') || '');
  } catch {
    return '';
  }
}

// Same-origin login/register capture. URL aff is the current explicit
// selection for this page; otherwise keep the stored code so invitation
// -> other page -> back, reload, and login/register switch still work.
export function captureAffCodeFromSearch(search, storage) {
  const urlCode = affCodeFromSearch(search);
  if (urlCode) {
    return writeStoredAffCode(urlCode, storage);
  }
  return readStoredAffCode(storage);
}

export function selectAffCode(manualCode, storage) {
  if (manualCode === undefined) {
    return readStoredAffCode(storage);
  }
  return writeStoredAffCode(manualCode, storage);
}

export function registrationAffPayload(manualCode, storage) {
  return { aff_code: selectAffCode(manualCode, storage) };
}

export function buildOAuthStatePath(affCode, intent = '') {
  const parts = [];
  const code = normalizeAffCode(affCode);
  if (code) {
    parts.push(`aff=${encodeURIComponent(code)}`);
  }
  if (intent === 'login' || intent === 'bind') {
    parts.push(`intent=${intent}`);
  }
  return parts.length > 0
    ? `/api/oauth/state?${parts.join('&')}`
    : '/api/oauth/state';
}

export function oauthOptionsWithAff(affCode, options = {}) {
  return {
    ...options,
    affCode: normalizeAffCode(affCode),
  };
}

export function weChatAuthRequest(code, affCode) {
  const params = { code: code == null ? '' : String(code) };
  const aff = normalizeAffCode(affCode);
  if (aff) {
    params.aff = aff;
  }
  return {
    url: '/api/oauth/wechat',
    params,
  };
}
