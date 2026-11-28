import { describe, expect, test } from 'bun:test';
import {
  formatTopupCreditAmount,
  formatTopupPaymentAmount,
} from './topupHistoryFormat';

const enterpriseCard = {
  product_type: 'enterprise_credit',
  product_key: 'enterprise-card-credit',
  payment_method: 'anyway',
  payment_currency: 'USD',
  credit_currency: 'CNY',
  credit_amount: '67.814',
};

describe('formatTopupCreditAmount', () => {
  test('converts global internal quota to the readable credit amount', () => {
    expect(
      formatTopupCreditAmount(
        5_000_000,
        { product_type: 'global_credit' },
        500_000,
      ),
    ).toBe('10');
  });

  test('keeps fractional global credit without noisy trailing zeroes', () => {
    expect(
      formatTopupCreditAmount(
        625_000,
        { product_type: 'global_credit' },
        500_000,
      ),
    ).toBe('1.25');
  });

  test('preserves domestic top-up amounts', () => {
    expect(formatTopupCreditAmount(20, {}, 500_000)).toBe(20);
  });

  test('uses the frozen enterprise CNY credit instead of exposing internal quota', () => {
    expect(formatTopupCreditAmount(33_907_000, enterpriseCard, 1_000_000)).toBe(
      '67.814',
    );
  });

  test('converts enterprise card quota if a history response lacks credit decoration', () => {
    const record = { ...enterpriseCard, credit_amount: undefined };
    expect(formatTopupCreditAmount(33_907_000, record, 500_000)).toBe('67.814');
    expect(formatTopupCreditAmount(33_907_000, record, 0)).toBe('—');
  });

  test('preserves legacy enterprise Epay amounts already stored as CNY', () => {
    expect(
      formatTopupCreditAmount(
        50,
        { product_type: 'enterprise_credit', payment_method: 'alipay' },
        500_000,
      ),
    ).toBe(50);
  });

  test('fails closed to the stored amount when quota settings are unavailable', () => {
    expect(
      formatTopupCreditAmount(5_000_000, { product_type: 'global_credit' }, 0),
    ).toBe(5_000_000);
  });
});

describe('formatTopupPaymentAmount', () => {
  test('shows enterprise card USD paid independently of the current exchange rate', () => {
    expect(formatTopupPaymentAmount(10, enterpriseCard, 7.2)).toBe('USD 10.00');
    expect(formatTopupPaymentAmount(10, enterpriseCard, 6)).toBe('USD 10.00');
  });

  test('keeps global Anyway payments in their stored USD currency', () => {
    expect(
      formatTopupPaymentAmount(
        10,
        { product_type: 'global_credit', payment_method: 'anyway' },
        7.2,
      ),
    ).toBe('USD 10.00');
  });

  test('preserves domestic and enterprise Epay display and legacy conversion', () => {
    expect(
      formatTopupPaymentAmount(50, { payment_method: 'alipay' }, 7.2),
    ).toBe('¥50.00');
    expect(
      formatTopupPaymentAmount(10, { payment_method: 'stripe' }, 7.2),
    ).toBe('¥72.00');
  });

  test('respects an explicit payment currency before any legacy conversion', () => {
    expect(
      formatTopupPaymentAmount(
        50,
        { payment_method: 'stripe', payment_currency: 'CNY' },
        7.2,
      ),
    ).toBe('¥50.00');
  });
});
