import { test, expect } from 'bun:test';
import {
  renderTopupPaymentMoney,
  getPaymentQuotaTooltip,
} from './usage-logs-actions-format';

test('renderTopupPaymentMoney formats CNY, USD, combined, and zero states', () => {
  expect(renderTopupPaymentMoney({ topup_money_cny: 1200, topup_money_usd: 50 })).toBe(
    '¥1200.00 · $50.00',
  );
  expect(renderTopupPaymentMoney({ topup_money_cny: 300, topup_money_usd: 0 })).toBe(
    '¥300.00',
  );
  expect(renderTopupPaymentMoney({ topup_money_cny: 0, topup_money_usd: 12.5 })).toBe(
    '$12.50',
  );
  expect(renderTopupPaymentMoney({})).toBe('¥0.00');
  expect(renderTopupPaymentMoney({ topup_error: true, topup_money_cny: 100 })).toBe('—');
});

test('getPaymentQuotaTooltip distinguishes user-scoped, platform-wide, and error states', () => {
  expect(getPaymentQuotaTooltip('')).toContain('全平台成功支付金额');
  expect(getPaymentQuotaTooltip('  studio_lin  ')).toBe(
    'studio_lin 在当前时间范围与市场内的成功支付金额（不含兑换码）',
  );
  expect(getPaymentQuotaTooltip('studio_lin', (s) => s, true)).toContain('支付统计暂时不可用');
});
