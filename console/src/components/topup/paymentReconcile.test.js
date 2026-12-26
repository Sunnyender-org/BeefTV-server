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

import { describe, expect, test } from 'bun:test';
import {
  extractReconciliableEpayTradeNo,
  getTopupAutoReconcileDelayMs,
  resolveTopupReconcileResponse,
} from './paymentReconcile';

describe('payment reconcile modal state', () => {
  test('keeps Epay alipay and wxpay orders in the modal', () => {
    const data = { out_trade_no: '  USR1NOabc  ' };
    expect(extractReconciliableEpayTradeNo('alipay', data)).toBe('USR1NOabc');
    expect(extractReconciliableEpayTradeNo('wxpay', data)).toBe('USR1NOabc');
  });

  test('does not offer Epay reconciliation for unrelated providers', () => {
    expect(
      extractReconciliableEpayTradeNo('stripe', {
        out_trade_no: 'USR1NOabc',
      }),
    ).toBe('');
  });

  test('normalizes successful, pending, and failed query responses', () => {
    expect(
      resolveTopupReconcileResponse({
        success: true,
        data: { status: 'success', credited: true },
      }),
    ).toEqual({ kind: 'success', credited: true, retryAfter: 0 });
    expect(
      resolveTopupReconcileResponse({
        success: true,
        data: { status: 'pending', retry_after: 12 },
      }),
    ).toEqual({ kind: 'pending', retryAfter: 12 });
    expect(
      resolveTopupReconcileResponse({
        success: false,
        message: 'query failed',
      }),
    ).toEqual({
      kind: 'error',
      message: 'query failed',
      retryAfter: 20,
    });
    expect(
      resolveTopupReconcileResponse({
        success: true,
        data: { status: 'expired', credited: false },
      }),
    ).toEqual({
      kind: 'terminal',
      status: 'expired',
      credited: false,
      retryAfter: 0,
    });
    expect(
      resolveTopupReconcileResponse({
        success: true,
        data: { status: 'failed', credited: false },
      }),
    ).toEqual({
      kind: 'terminal',
      status: 'failed',
      credited: false,
      retryAfter: 0,
    });
  });

  test('retries automatic reconciliation with bounded backoff', () => {
    expect(
      getTopupAutoReconcileDelayMs({ kind: 'pending', retryAfter: 20 }, 1),
    ).toBe(21000);
    expect(
      getTopupAutoReconcileDelayMs({ kind: 'error', retryAfter: 5 }, 2),
    ).toBe(6000);
    expect(
      getTopupAutoReconcileDelayMs({ kind: 'success', retryAfter: 0 }, 1),
    ).toBeNull();
    expect(
      getTopupAutoReconcileDelayMs({ kind: 'terminal', status: 'expired', credited: false }, 1),
    ).toBeNull();
    expect(
      getTopupAutoReconcileDelayMs({ kind: 'pending', retryAfter: 20 }, 3),
    ).toBeNull();
    expect(
      getTopupAutoReconcileDelayMs({ kind: 'pending', retryAfter: 20 }, 3, 45),
    ).toBe(21000);
    expect(
      getTopupAutoReconcileDelayMs({ kind: 'pending', retryAfter: 20 }, 45, 45),
    ).toBeNull();
  });
});
