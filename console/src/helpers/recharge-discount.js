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

export const RECHARGE_DISCOUNT_SELF_PATH = '/api/user/recharge-discount';
export const RECHARGE_DISCOUNT_SEEN_PATH = '/api/user/recharge-discount/seen';
export const RECHARGE_DISCOUNT_ADMIN_LIST_PATH = '/api/user/recharge-discounts';
export const RECHARGE_DISCOUNT_ADMIN_GRANT_PATH =
  '/api/user/recharge-discounts/grant';

export const DEFAULT_DISCOUNT_PAY_RATE = 0.8;
export const FULL_PAY_RATE = 1;
export const MIN_CREDIT_USD = 5;
export const MAX_CREDIT_USD = 10000;
export const CREDIT_PRESETS_USD = [5, 10, 20, 50, 100];
export const FLEXIBLE_DEFAULT_CREDIT_USD = 5;
export const DISCOUNT_DEFAULT_CREDIT_USD = 100;
export const FLEXIBLE_DEFAULT_PAY_USD = 80;
export const MAX_RECHARGE_DISCOUNT_GRANT_BATCH = 200;

export const DISABLED_RECHARGE_DISCOUNT = {
  enabled: false,
  pay_rate: FULL_PAY_RATE,
  permanent: false,
  unlimited: false,
  notice_pending: false,
  granted_at: 0,
};

export function toUsdCents(usd) {
  const amount = Number(usd);
  if (!Number.isFinite(amount)) return 0;
  return Math.round(amount * 100);
}

export function fromUsdCents(cents) {
  return Number(cents || 0) / 100;
}

export function normalizePayRate(value, { enabled = false } = {}) {
  const rate = Number(value);
  if (Number.isFinite(rate) && rate > 0) return rate;
  return enabled ? DEFAULT_DISCOUNT_PAY_RATE : FULL_PAY_RATE;
}

export function normalizeRechargeDiscountStatus(data) {
  if (!data || typeof data !== 'object') {
    return { ...DISABLED_RECHARGE_DISCOUNT };
  }
  const enabled = data.enabled === true;
  const status = {
    enabled,
    pay_rate: normalizePayRate(data.pay_rate, { enabled }),
    permanent: data.permanent === true || enabled,
    unlimited: data.unlimited === true || enabled,
    notice_pending: enabled && data.notice_pending === true,
    granted_at: Number.isFinite(Number(data.granted_at))
      ? Number(data.granted_at)
      : 0,
  };
  if (data.user_id != null && Number.isFinite(Number(data.user_id))) {
    status.user_id = Number(data.user_id);
  }
  return status;
}

export function shouldShowRechargeDiscountNotice(status) {
  return Boolean(status?.enabled && status?.notice_pending);
}

export function isRechargeDiscountEnabled(status) {
  return status?.enabled === true;
}

export function creditUsdFromPay(payUsd, payRate = DEFAULT_DISCOUNT_PAY_RATE) {
  const rate = normalizePayRate(payRate, { enabled: true });
  const payCents = toUsdCents(payUsd);
  if (payCents <= 0) return 0;
  if (rate === FULL_PAY_RATE) return fromUsdCents(payCents);
  return fromUsdCents(Math.round(payCents / rate));
}

export function payUsdFromCredit(creditUsd, payRate = FULL_PAY_RATE) {
  const creditCents = toUsdCents(creditUsd);
  if (creditCents <= 0) return 0;
  const rate = normalizePayRate(payRate, { enabled: true });
  if (rate === FULL_PAY_RATE) return fromUsdCents(creditCents);
  const bps = Math.round(rate * 10000);
  if (bps <= 0) return fromUsdCents(creditCents);
  return fromUsdCents(Math.ceil((creditCents * bps) / 10000));
}

export function isValidCreditUsd(
  usd,
  { min = MIN_CREDIT_USD, max = MAX_CREDIT_USD } = {},
) {
  const amount = Number(usd);
  return Number.isFinite(amount) && amount >= min && amount <= max;
}

export function globalCheckoutBody({ paymentMethod, creditUsd }) {
  return {
    provider: 'anyway',
    product_id: 'global-credit',
    payment_method: paymentMethod,
    credit_amount: Number(Number(creditUsd).toFixed(2)),
  };
}

export function formatUsdAmount(usd) {
  return `$${fromUsdCents(toUsdCents(usd)).toLocaleString('en-US', {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  })}`;
}

export function orderPaidUsd(order) {
  const money = Number(order?.money);
  if (Number.isFinite(money) && money > 0) return money;
  const payMinor = Number(order?.product_pay_amount);
  if (Number.isFinite(payMinor) && payMinor > 0) return payMinor / 100;
  return 0;
}

export function orderCreditUsd(order, quotaPerUnit) {
  const explicit = Number(
    order?.credit_usd ?? order?.credited_usd ?? order?.quota_usd,
  );
  if (Number.isFinite(explicit) && explicit > 0) return explicit;
  const amount = Number(order?.amount);
  const unit = Number(quotaPerUnit);
  if (
    Number.isFinite(amount) &&
    amount > 0 &&
    Number.isFinite(unit) &&
    unit > 0
  ) {
    return amount / unit;
  }
  return orderPaidUsd(order);
}

export function formatOrderPaidCreditLine(order, quotaPerUnit) {
  const paid = orderPaidUsd(order);
  const credit = orderCreditUsd(order, quotaPerUnit);
  if (paid <= 0 && credit <= 0) return '';
  if (paid <= 0) return `${formatUsdAmount(credit)} credit`;
  if (credit <= 0) return `${formatUsdAmount(paid)} paid`;
  return `${formatUsdAmount(paid)} paid · ${formatUsdAmount(credit)} credit`;
}

export function uniquePositiveUserIds(
  ids,
  { max = MAX_RECHARGE_DISCOUNT_GRANT_BATCH } = {},
) {
  const seen = new Set();
  const result = [];
  for (const value of Array.isArray(ids) ? ids : []) {
    const id = Number(value);
    if (!Number.isInteger(id) || id <= 0 || seen.has(id)) continue;
    seen.add(id);
    result.push(id);
    if (result.length >= max) break;
  }
  return result;
}

export function adminRechargeDiscountListPath(userIds) {
  const ids = uniquePositiveUserIds(userIds);
  return `${RECHARGE_DISCOUNT_ADMIN_LIST_PATH}?user_ids=${ids.join(',')}`;
}

export function parseAdminRechargeDiscountList(payload) {
  const rows = Array.isArray(payload)
    ? payload
    : Array.isArray(payload?.data)
      ? payload.data
      : [];
  return rows.map((row) => normalizeRechargeDiscountStatus(row));
}

export async function fetchSelfRechargeDiscount(api) {
  const res = await api.get(RECHARGE_DISCOUNT_SELF_PATH, {
    skipErrorHandler: true,
  });
  if (res?.data?.success === true) {
    return normalizeRechargeDiscountStatus(res.data.data);
  }
  throw new Error(res?.data?.message || 'Unable to load recharge discount');
}

export async function acknowledgeRechargeDiscountNotice(api) {
  const res = await api.post(
    RECHARGE_DISCOUNT_SEEN_PATH,
    {},
    { skipErrorHandler: true },
  );
  if (res?.data?.success === true) {
    return {
      ok: true,
      status: normalizeRechargeDiscountStatus(res.data.data),
    };
  }
  return {
    ok: false,
    status: null,
    message: res?.data?.message || '',
  };
}

export async function fetchAdminRechargeDiscounts(api, userIds) {
  const ids = uniquePositiveUserIds(userIds);
  if (!ids.length) return [];
  const res = await api.get(adminRechargeDiscountListPath(ids), {
    skipErrorHandler: true,
  });
  if (res?.data?.success !== true) {
    const error = new Error(
      res?.data?.message || 'Unable to load discount status',
    );
    error.payload = res?.data;
    throw error;
  }
  return parseAdminRechargeDiscountList(res.data.data);
}

export async function grantRechargeDiscounts(api, userIds) {
  const ids = uniquePositiveUserIds(userIds, {
    max: Number.MAX_SAFE_INTEGER,
  });
  if (!ids.length) {
    return { ok: false, message: 'empty', statuses: [] };
  }
  if (ids.length > MAX_RECHARGE_DISCOUNT_GRANT_BATCH) {
    return { ok: false, message: 'batch', statuses: [] };
  }
  const res = await api.post(
    RECHARGE_DISCOUNT_ADMIN_GRANT_PATH,
    { user_ids: ids },
    { skipErrorHandler: true },
  );
  if (res?.data?.success === true) {
    return {
      ok: true,
      statuses: parseAdminRechargeDiscountList(res.data.data),
    };
  }
  return {
    ok: false,
    message: res?.data?.message || '',
    statuses: [],
  };
}
