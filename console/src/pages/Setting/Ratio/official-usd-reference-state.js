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

export const OFFICIAL_USD_REFERENCE_OPTION_KEY = 'OfficialUSDPriceReferences';

export const OFFICIAL_USD_REFERENCE_UNITS = ['image', 'second'];

export const EMPTY_REFERENCE_ROW = {
  input_usd: '',
  output_usd: '',
  cache_read_usd: '',
  cache_write_usd: '',
  per_request_usd: '',
  unit: '',
  source: '',
  note: '',
};

export const parseOfficialUSDReferenceValue = (raw) => {
  if (!raw) return {};
  if (typeof raw === 'object') return raw;
  try {
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === 'object' && !Array.isArray(parsed)
      ? parsed
      : {};
  } catch {
    return {};
  }
};

const numberField = (value) => {
  if (value === '' || value === null || value === undefined) return '';
  const number = Number(value);
  return Number.isFinite(number) ? number : '';
};

// Row shape used by the editor: blank strings for untouched fields so an
// administrator can clear a price without it silently becoming zero.
export const referenceRowFromEffective = (reference = {}) => ({
  input_usd: numberField(reference.input_usd),
  output_usd: numberField(reference.output_usd),
  cache_read_usd: numberField(reference.cache_read_usd),
  cache_write_usd: numberField(reference.cache_write_usd),
  per_request_usd: numberField(reference.per_request_usd),
  unit: reference.unit || '',
  source: reference.source || '',
  note: reference.note || '',
});

export const referenceDraftFromValue = (raw) => {
  const parsed = parseOfficialUSDReferenceValue(raw);
  const draft = {};
  Object.entries(parsed).forEach(([name, reference]) => {
    const trimmed = String(name || '').trim();
    if (!trimmed) return;
    draft[trimmed] = referenceRowFromEffective(reference);
  });
  return draft;
};

const positive = (value) => {
  const number = Number(value);
  return Number.isFinite(number) && number > 0;
};

const nonNegative = (value) => {
  if (value === '' || value === null || value === undefined) return true;
  const number = Number(value);
  return Number.isFinite(number) && number >= 0;
};

export const referenceRowError = (row = {}) => {
  if (!nonNegative(row.input_usd) || !nonNegative(row.output_usd))
    return '输入价与输出价必须是不小于 0 的数字';
  if (
    !nonNegative(row.cache_read_usd) ||
    !nonNegative(row.cache_write_usd) ||
    !nonNegative(row.per_request_usd)
  )
    return '缓存价与固定价必须是不小于 0 的数字';
  if (!positive(row.input_usd) && !positive(row.per_request_usd))
    return '至少要填输入价或固定价';
  if (row.unit && !OFFICIAL_USD_REFERENCE_UNITS.includes(row.unit))
    return '计价单位只能是 image 或 second';
  if (positive(row.per_request_usd) && !row.unit)
    return '填了固定价就必须选择计价单位';
  if (!String(row.source || '').trim()) return '必须填写官方价格来源链接';
  return '';
};

export const referenceDraftError = (draft = {}) => {
  const names = Object.keys(draft);
  if (!names.length) return '';
  for (const name of names) {
    if (name !== name.trim()) return `模型名不能含首尾空格：${name}`;
    const message = referenceRowError(draft[name]);
    if (message) return `${name}：${message}`;
  }
  return '';
};

const dropBlank = (row) => {
  const result = {};
  ['input_usd', 'output_usd', 'cache_read_usd', 'cache_write_usd', 'per_request_usd'].forEach(
    (field) => {
      if (row[field] !== '' && row[field] !== null && row[field] !== undefined)
        result[field] = Number(row[field]);
    },
  );
  if (row.unit) result.unit = row.unit;
  result.source = String(row.source || '').trim();
  if (String(row.note || '').trim()) result.note = String(row.note).trim();
  return result;
};

export const buildOfficialUSDReferenceValue = (draft = {}) => {
  const result = {};
  Object.keys(draft)
    .sort()
    .forEach((name) => {
      const trimmed = String(name || '').trim();
      if (!trimmed) return;
      result[trimmed] = dropBlank(draft[trimmed] || {});
    });
  return JSON.stringify(result, null, 2);
};

export const referenceDraftNames = (draft = {}) => Object.keys(draft).sort();
