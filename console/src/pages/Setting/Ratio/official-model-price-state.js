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

export const OFFICIAL_MODEL_PRICES_OPTION_KEY = 'OfficialModelPrices';
export const OFFICIAL_MODEL_PRICES_BUILTIN_KEY = 'OfficialModelPricesBuiltin';

export const OFFICIAL_PER_SECOND_RESOLUTIONS = [
  '480p',
  '720p',
  '768p',
  '1080p',
  '2k',
  '4k',
];

export const normalizeOfficialModelName = (modelName) =>
  String(modelName || '')
    .trim()
    .toLowerCase();

export const positiveOfficialPriceOrNull = (value) => {
  if (value === '' || value === null || value === undefined) return null;
  const n = Number(value);
  return Number.isFinite(n) && n > 0 ? Math.round(n * 1e6) / 1e6 : null;
};

export const normalizePerSecondMap = (rawMap) => {
  if (!rawMap || typeof rawMap !== 'object' || Array.isArray(rawMap)) return {};
  const result = {};
  Object.entries(rawMap).forEach(([resolution, rawVal]) => {
    const key = String(resolution || '')
      .trim()
      .toLowerCase();
    const price = positiveOfficialPriceOrNull(rawVal);
    if (key && price) {
      result[key] = price;
    }
  });
  return result;
};

export const parseOfficialModelPricesValue = (raw) => {
  if (!raw) return {};
  let parsed = raw;
  if (typeof raw === 'string') {
    const trimmed = raw.trim();
    if (!trimmed) return {};
    try {
      parsed = JSON.parse(trimmed);
    } catch {
      return {};
    }
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) return {};
  const result = {};
  Object.entries(parsed).forEach(([modelName, item]) => {
    const normalized = normalizeOfficialModelName(modelName);
    if (!normalized || !item || typeof item !== 'object') return;
    result[normalized] = {
      ...(item.input !== undefined ? { input: item.input } : {}),
      ...(item.output !== undefined ? { output: item.output } : {}),
      ...(item.per_request !== undefined ? { per_request: item.per_request } : {}),
      ...(item.per_second && typeof item.per_second === 'object'
        ? { per_second: normalizePerSecondMap(item.per_second) }
        : {}),
      ...(Array.isArray(item.video_token_rates)
        ? { video_token_rates: item.video_token_rates }
        : {}),
      ...(typeof item.source === 'string' ? { source: item.source } : {}),
      ...(typeof item.updated_at === 'string'
        ? { updated_at: item.updated_at }
        : {}),
    };
  });
  return result;
};

export const hasOfficialPriceValues = (item) => {
  if (!item || typeof item !== 'object') return false;
  if (positiveOfficialPriceOrNull(item.input)) return true;
  if (positiveOfficialPriceOrNull(item.output)) return true;
  if (positiveOfficialPriceOrNull(item.per_request)) return true;
  if (Object.keys(normalizePerSecondMap(item.per_second)).length > 0) {
    return true;
  }
  if (Array.isArray(item.video_token_rates) && item.video_token_rates.length > 0) {
    return true;
  }
  return false;
};

export const formatPerSecondSummary = (perSecond) => {
  const normalized = normalizePerSecondMap(perSecond);
  const keys = Object.keys(normalized);
  if (keys.length === 0) return '';
  const rank = (res) => {
    const idx = OFFICIAL_PER_SECOND_RESOLUTIONS.indexOf(res);
    return idx < 0 ? OFFICIAL_PER_SECOND_RESOLUTIONS.length : idx;
  };
  return keys
    .sort((a, b) => rank(a) - rank(b) || a.localeCompare(b))
    .map((res) => `${res}: ¥${normalized[res]}`)
    .join(' · ');
};

export const buildOfficialModelPricesOptionValue = (draft = {}) => {
  const output = {};
  Object.keys(draft || {})
    .map(normalizeOfficialModelName)
    .filter(Boolean)
    .sort()
    .forEach((normalized) => {
      const item = draft[normalized];
      if (!item || typeof item !== 'object') return;
      const input = positiveOfficialPriceOrNull(item.input);
      const outputPrice = positiveOfficialPriceOrNull(item.output);
      const perRequest = positiveOfficialPriceOrNull(item.per_request);
      const perSecond = normalizePerSecondMap(item.per_second);
      const videoTokenRates = Array.isArray(item.video_token_rates)
        ? item.video_token_rates
        : [];
      if (
        !input &&
        !outputPrice &&
        !perRequest &&
        Object.keys(perSecond).length === 0 &&
        videoTokenRates.length === 0
      ) {
        return;
      }

      output[normalized] = {
        ...(input ? { input } : {}),
        ...(outputPrice ? { output: outputPrice } : {}),
        ...(perRequest ? { per_request: perRequest } : {}),
        ...(Object.keys(perSecond).length > 0 ? { per_second: perSecond } : {}),
        ...(videoTokenRates.length > 0
          ? { video_token_rates: videoTokenRates }
          : {}),
        ...(item.source?.trim() ? { source: item.source.trim() } : {}),
        ...(item.updated_at?.trim()
          ? { updated_at: item.updated_at.trim() }
          : {}),
      };
    });
  return JSON.stringify(output, null, 2);
};

export const resolveOfficialPriceEntry = (modelName, draftMap = {}, builtinMap = {}) => {
  const key = normalizeOfficialModelName(modelName);
  const hasDraft = Boolean(
    draftMap && Object.prototype.hasOwnProperty.call(draftMap, key),
  );
  const draftEntry = hasDraft ? draftMap[key] || {} : null;
  const builtinEntry = builtinMap?.[key] || null;
  const isCustom = hasOfficialPriceValues(draftEntry);
  const isBuiltin = !hasDraft && hasOfficialPriceValues(builtinEntry);
  return {
    status: isCustom ? 'custom' : isBuiltin ? 'builtin' : 'empty',
    hasDraft,
    effective: hasDraft ? draftEntry : isBuiltin ? builtinEntry : {},
    draft: draftEntry,
    builtin: builtinEntry,
  };
};

export const perRequestOfficialUnitSuffix = (meta = {}) => {
  const unit = String(meta?.unit || '')
    .trim()
    .toLowerCase();
  const kind = String(meta?.display_kind || '')
    .trim()
    .toLowerCase();
  const name = normalizeOfficialModelName(meta?.model_name);
  if (unit === 'credit') return '¥/积分';
  if (unit === 'minute') return '¥/分';
  if (unit === 'song' || name.includes('music')) return '¥/首';
  if (unit === 'image' || kind === 'image') return '¥/张';
  return '¥/次';
};
