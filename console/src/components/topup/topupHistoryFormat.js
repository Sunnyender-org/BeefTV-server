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

const trimTrailingZeroes = (value) =>
  value.replace(/(\.\d*?[1-9])0+$|\.0+$/u, '$1');

const isEnterpriseCardTopup = (record) =>
  record?.product_type === 'enterprise_credit' &&
  record?.product_key === 'enterprise-card-credit' &&
  record?.payment_method === 'anyway';

export const formatTopupCreditAmount = (amount, record, quotaPerUnit) => {
  if (
    record?.credit_currency === 'CNY' &&
    record?.credit_amount !== undefined &&
    record?.credit_amount !== null &&
    record?.credit_amount !== '' &&
    Number.isFinite(Number(record.credit_amount))
  ) {
    return String(record.credit_amount);
  }

  const enterpriseCard = isEnterpriseCardTopup(record);
  if (record?.product_type !== 'global_credit' && !enterpriseCard) {
    return amount;
  }

  const quota = Number(amount);
  const unit = Number(quotaPerUnit);
  if (!Number.isFinite(quota) || !Number.isFinite(unit) || unit <= 0) {
    return enterpriseCard ? '—' : amount;
  }

  return trimTrailingZeroes((quota / unit).toFixed(6));
};

// Preserve the legacy domestic display policy. Anyway history records the
// actual USD payment separately from the credit frozen at checkout.
const LEGACY_USD_PAYMENT_METHODS = new Set([
  'infini',
  'stripe',
  'waffo',
  'paypal',
]);

export const formatTopupPaymentAmount = (
  money,
  record,
  usdExchangeRate = 1,
) => {
  const rawMoney = Number(money || 0);
  if (!Number.isFinite(rawMoney)) return '—';
  const currency =
    record?.payment_currency ||
    (record?.payment_method === 'anyway' ? 'USD' : '');
  if (currency) {
    const prefix = currency === 'CNY' ? '¥' : `${currency} `;
    return `${prefix}${rawMoney.toFixed(2)}`;
  }
  const value = LEGACY_USD_PAYMENT_METHODS.has(record?.payment_method)
    ? rawMoney * usdExchangeRate
    : rawMoney;
  return `¥${value.toFixed(2)}`;
};
