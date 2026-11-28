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

const normalizeModelName = (modelName) =>
  String(modelName || '')
    .trim()
    .toLowerCase();

const safePositiveNumber = (value) => {
  const n = Number(value);
  return Number.isFinite(n) && n > 0 ? n : null;
};

export const getOfficialPriceReference = (modelName, officialPrices = {}) => {
  const key = normalizeModelName(modelName);
  return (
    officialPrices?.[key] ||
    officialPrices?.[key.replace(/-openai-compact$/, '')] ||
    null
  );
};

// C-end group price: model_ratio * 2 * group_ratio, already CNY / million tokens.
// Divide that by the official CNY table. Do not treat the group price as USD.
export const saleGroupCNYPerMillion = (record, usedGroupRatio) => {
  const modelRatio = safePositiveNumber(record?.model_ratio);
  const groupRatio = safePositiveNumber(usedGroupRatio) || 1;
  if (!modelRatio) return null;
  return modelRatio * 2 * groupRatio;
};

export const calculateOfficialPriceComparison = ({
  record,
  usedGroupRatio,
  officialPrices,
} = {}) => {
  // Astra's official list also rises above 272K, and the menu already prints
  // both sale tiers. Those tiers keep the same ratio to official, so the
  // ordinary input/output range is enough.
  const reference = getOfficialPriceReference(
    record?.model_name,
    officialPrices,
  );
  if (!record || Number(record.quota_type) !== 0 || !reference) return null;

  const completionRatio = safePositiveNumber(record.completion_ratio);
  const officialInput = safePositiveNumber(reference.input);
  const officialOutput = safePositiveNumber(reference.output);
  const actualInput = saleGroupCNYPerMillion(record, usedGroupRatio);
  if (!actualInput || !officialInput) return null;
  const multiples = [actualInput / officialInput];

  if (completionRatio && officialOutput) {
    const actualOutput = actualInput * completionRatio;
    if (actualOutput) {
      multiples.push(actualOutput / officialOutput);
    }
  }

  const average =
    multiples.reduce((sum, item) => sum + item, 0) /
    Math.max(multiples.length, 1);

  return {
    multiple: average,
    inputMultiple: multiples[0],
    outputMultiple: multiples[1] || null,
  };
};

export const formatOfficialPriceMultiple = (multiple) => {
  const n = Number(multiple);
  if (!Number.isFinite(n) || n <= 0) return null;
  if (n >= 10) return `${n.toFixed(1)}x`;
  if (n >= 1) return `${n.toFixed(2).replace(/\.00$/, '')}x`;
  return `${n.toFixed(2).replace(/^0+/, '0')}x`;
};

const positiveMultiples = (values) =>
  (Array.isArray(values) ? values : [values])
    .map((value) => Number(value))
    .filter((value) => Number.isFinite(value) && value > 0);

export const formatOfficialZheNumber = (multiple) => {
  const n = Number(multiple);
  if (!Number.isFinite(n) || n <= 0 || n >= 1) return null;
  // Ratio crumbs like 0.240007 must not ceil to 2.5 折.
  const snapped = Math.round(n * 10000) / 10000;
  const zhe = Math.ceil(snapped * 100 - 1e-8) / 10;
  // 9.91 折以上就是标价，不能写成 10 折。
  if (!Number.isFinite(zhe) || zhe >= 10) return null;
  return Number.isInteger(zhe) ? String(zhe) : zhe.toFixed(1);
};

const fillDiscountCopy = (template, vars) =>
  template.replace(/\{\{(\w+)\}\}/g, (_, key) => vars[key] ?? '');

const discountCopy = (t, key, vars) =>
  typeof t === 'function' ? t(key, vars) : fillDiscountCopy(key, vars);

export const formatOfficialDiscountLabel = (multiple, t) => {
  const n = Number(multiple);
  if (!Number.isFinite(n) || n <= 0) return null;
  if (n >= 1 || !formatOfficialZheNumber(n)) {
    const formatted = formatOfficialPriceMultiple(n >= 1 ? n : 1);
    return formatted
      ? discountCopy(t, '约官方价 {{multiple}}', { multiple: formatted })
      : null;
  }
  const zhe = formatOfficialZheNumber(n);
  return zhe ? discountCopy(t, '官方 {{zhe}} 折', { zhe }) : null;
};

export const formatOfficialDiscountRange = (multiples, t) => {
  const values = positiveMultiples(multiples);
  if (values.length === 0) return null;
  const low = Math.min(...values);
  const high = Math.max(...values);
  if (high >= 1 || !formatOfficialZheNumber(high)) {
    const asList = (value) =>
      formatOfficialPriceMultiple(
        !formatOfficialZheNumber(value) && value < 1 ? 1 : value,
      );
    const start = asList(low);
    const end = asList(high);
    if (!start || !end) return null;
    return start === end
      ? discountCopy(t, '约官方价 {{multiple}}', { multiple: start })
      : discountCopy(t, '约官方价 {{start}}–{{end}}', { start, end });
  }
  const start = formatOfficialZheNumber(low);
  const end = formatOfficialZheNumber(high);
  if (!start || !end) return null;
  return start === end
    ? discountCopy(t, '官方 {{zhe}} 折', { zhe: start })
    : discountCopy(t, '官方 {{start}}–{{end}} 折', { start, end });
};

export const formatApproxSecondCNY = (cny) => {
  const n = Number(cny);
  if (!Number.isFinite(n) || n <= 0) return null;
  return `¥${n >= 10 ? n.toFixed(1) : n.toFixed(2)}`;
};

export const formatVideoOfficialFact = ({ ratio, perSecondCNY, t } = {}) => {
  const parts = [];
  const discount = formatOfficialDiscountLabel(ratio, t);
  if (discount) parts.push(discount);
  const second = formatApproxSecondCNY(perSecondCNY);
  if (second) parts.push(discountCopy(t, '约 {{price}} / 秒', { price: second }));
  return parts.length ? parts.join(' · ') : null;
};
