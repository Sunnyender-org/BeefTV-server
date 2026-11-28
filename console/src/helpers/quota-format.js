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

export function renderNumber(num) {
  if (num >= 1000000000) {
    return (num / 1000000000).toFixed(1) + 'B';
  } else if (num >= 1000000) {
    return (num / 1000000).toFixed(1) + 'M';
  } else if (num >= 10000) {
    return (num / 1000).toFixed(1) + 'k';
  }
  return num;
}

export function renderQuotaNumberWithDigit(num, digits = 2) {
  if (typeof num !== 'number' || isNaN(num)) {
    return 0;
  }
  const quotaDisplayType = localStorage.getItem('quota_display_type') || 'USD';
  const sign = num < 0 ? '-' : '';
  num = Math.abs(num).toFixed(digits);
  if (quotaDisplayType === 'CNY') {
    return sign + '¥' + num;
  } else if (quotaDisplayType === 'USD') {
    return sign + '$' + num;
  } else if (quotaDisplayType === 'CUSTOM') {
    const statusStr = localStorage.getItem('status');
    let symbol = '¤';
    try {
      if (statusStr) {
        const status = JSON.parse(statusStr);
        symbol = status?.custom_currency_symbol || symbol;
      }
    } catch (error) {}
    return sign + symbol + num;
  }
  return sign + num;
}

const DEFAULT_QUOTA_PER_UNIT = 500000;

export function getQuotaPerUnit() {
  try {
    const raw = parseFloat(localStorage.getItem('quota_per_unit'));
    if (Number.isFinite(raw) && raw > 0) return raw;
  } catch {
    // Ignore storage errors.
  }
  try {
    const sessionRaw = parseFloat(
      sessionStorage.getItem('enterprise-quota-unit'),
    );
    if (Number.isFinite(sessionRaw) && sessionRaw > 0) return sessionRaw;
  } catch {
    // Ignore storage errors.
  }
  return DEFAULT_QUOTA_PER_UNIT;
}

export function renderUnitWithQuota(quota) {
  const quotaPerUnit = getQuotaPerUnit();
  quota = parseFloat(quota);
  return quotaPerUnit * quota;
}

export function getQuotaWithUnit(quota, digits = 6) {
  const quotaPerUnit = getQuotaPerUnit();
  return (quota / quotaPerUnit).toFixed(digits);
}

/**
 * 获取当前货币配置信息
 * @returns {Object} - { symbol, rate, type }
 */
export function getCurrencyConfig() {
  const quotaDisplayType = localStorage.getItem('quota_display_type') || 'USD';
  const statusStr = localStorage.getItem('status');

  let symbol = '$';
  let rate = 1;

  if (quotaDisplayType === 'CNY') {
    symbol = '¥';
    try {
      if (statusStr) {
        const status = JSON.parse(statusStr);
        rate = status?.usd_exchange_rate || 7;
      }
    } catch (error) {}
  } else if (quotaDisplayType === 'CUSTOM') {
    try {
      if (statusStr) {
        const status = JSON.parse(statusStr);
        symbol = status?.custom_currency_symbol || '¤';
        rate = status?.custom_currency_exchange_rate || 1;
      }
    } catch (error) {}
  }

  return { symbol, rate, type: quotaDisplayType };
}

/**
 * 将美元金额转换为当前选择的货币
 * @param {number} usdAmount - 美元金额
 * @param {number} digits - 小数位数
 * @returns {string} - 格式化后的货币字符串
 */
export function convertUSDToCurrency(usdAmount, digits = 2) {
  const { symbol, rate } = getCurrencyConfig();
  const convertedAmount = usdAmount * rate;
  return symbol + convertedAmount.toFixed(digits);
}

export function renderQuota(quota, digits = 2) {
  const quotaPerUnit = getQuotaPerUnit();
  const quotaDisplayType = localStorage.getItem('quota_display_type') || 'USD';
  if (quotaDisplayType === 'TOKENS') {
    return renderNumber(quota);
  }
  const resultUSD = quota / quotaPerUnit;
  let symbol = '$';
  let value = resultUSD;
  if (quotaDisplayType === 'CNY') {
    const statusStr = localStorage.getItem('status');
    let usdRate = 1;
    try {
      if (statusStr) {
        const status = JSON.parse(statusStr);
        usdRate = status?.usd_exchange_rate || 1;
      }
    } catch (error) {}
    value = resultUSD * usdRate;
    symbol = '¥';
  } else if (quotaDisplayType === 'CUSTOM') {
    const statusStr = localStorage.getItem('status');
    let symbolCustom = '¤';
    let rate = 1;
    try {
      if (statusStr) {
        const status = JSON.parse(statusStr);
        symbolCustom = status?.custom_currency_symbol || symbolCustom;
        rate = status?.custom_currency_exchange_rate || rate;
      }
    } catch (error) {}
    value = resultUSD * rate;
    symbol = symbolCustom;
  }
  return formatSignedAmount(value, symbol, digits, quota);
}

function formatSignedAmount(value, symbol, digits, quota) {
  const sign = value < 0 ? '-' : '';
  const absoluteValue = Math.abs(value);
  const fixedResult = absoluteValue.toFixed(digits);
  if (parseFloat(fixedResult) === 0 && quota !== 0 && value !== 0) {
    const minValue = Math.pow(10, -digits);
    return sign + symbol + minValue.toFixed(digits);
  }
  return sign + symbol + fixedResult;
}

// Quota held by accounts in this group is USD-denominated (the global USD
// pricebook), regardless of the site-wide display currency.
export const USD_QUOTA_GROUP = 'global';

export function renderQuotaForGroup(quota, group, digits = 2) {
  if (group === 'enterprise')
    return formatSignedAmount(
      quota / getQuotaPerUnit(),
      '¥',
      digits,
      quota,
    );
  if (group !== USD_QUOTA_GROUP) return renderQuota(quota, digits);
  const quotaPerUnit = getQuotaPerUnit();
  return formatSignedAmount(quota / quotaPerUnit, '$', digits, quota);
}

// Mixed totals: domestic quota follows the site currency, global-market quota
// is USD. Accepts { total, usd } or a bare number for callers without a split.
export function renderMixedQuota(totals, digits = 2) {
  const enterprise = Number(totals?.enterprise ?? 0);
  if (enterprise !== 0) {
    const other = Number(totals?.total || 0) - enterprise;
    const prefix =
      other !== 0
        ? `${renderMixedQuota({ total: other, usd: totals?.usd }, digits)} · `
        : '';
    return `${prefix}企业 ${renderQuotaForGroup(enterprise, 'enterprise', digits)}`;
  }
  const total = Number(totals?.total ?? totals ?? 0);
  const usd = Number(totals?.usd ?? 0);
  if (usd === 0) return renderQuota(total, digits);
  const parts = [];
  if (total - usd !== 0) parts.push(renderQuota(total - usd, digits));
  parts.push(renderQuotaForGroup(usd, USD_QUOTA_GROUP, digits));
  return parts.join(' · ');
}

// A channel keeps two consumption counters in two currencies: domestic
// (site currency) and global (USD pricebook). Show each in its own currency
// instead of adding them, and hide whichever side is zero.
export function renderChannelUsedQuota(
  domesticQuota,
  globalQuota,
  digits = 2,
  enterpriseQuota = 0,
) {
  if (Number(enterpriseQuota) > 0)
    return `${renderChannelUsedQuota(domesticQuota, globalQuota, digits)} · 企业¥${(Number(enterpriseQuota) / Number(getQuotaPerUnit() || 1)).toFixed(digits)}`;
  const domestic = Number(domesticQuota) || 0;
  const global = Number(globalQuota) || 0;
  if (global <= 0) return renderQuota(domestic, digits);
  const globalText = renderQuotaForGroup(global, USD_QUOTA_GROUP, digits);
  if (domestic <= 0) return globalText;
  return `${renderQuota(domestic, digits)} · ${globalText}`;
}
