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

const RECONCILIABLE_EPAY_METHODS = new Set(['alipay', 'wxpay']);

export const extractReconciliableEpayTradeNo = (paymentMethod, data) => {
  if (!RECONCILIABLE_EPAY_METHODS.has(paymentMethod)) return '';
  return typeof data?.out_trade_no === 'string' ? data.out_trade_no.trim() : '';
};

export const resolveTopupReconcileResponse = (payload) => {
  if (!payload?.success) {
    return {
      kind: 'error',
      message: payload?.message || '',
      retryAfter: 20,
    };
  }
  if (payload?.data?.status === 'success') {
    return {
      kind: 'success',
      credited: payload.data.credited === true,
      retryAfter: 0,
    };
  }
  if (
    payload?.data?.status === 'expired' ||
    payload?.data?.status === 'failed'
  ) {
    return {
      kind: 'terminal',
      status: payload.data.status,
      credited: false,
      retryAfter: 0,
    };
  }
  return {
    kind: 'pending',
    retryAfter: Math.max(1, Number(payload?.data?.retry_after) || 20),
  };
};

export const getTopupAutoReconcileDelayMs = (
  outcome,
  completedAttempts,
  maxAttempts = 3,
) => {
  if (
    outcome?.kind === 'success' ||
    outcome?.kind === 'terminal' ||
    completedAttempts >= maxAttempts
  ) {
    return null;
  }
  const retryAfter = Math.max(1, Number(outcome?.retryAfter) || 20);
  // Add one second so the server-side rate-limit window has fully elapsed.
  return (retryAfter + 1) * 1000;
};
