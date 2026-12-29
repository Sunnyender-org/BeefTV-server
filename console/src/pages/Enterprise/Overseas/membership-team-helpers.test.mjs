import { describe, expect, test } from 'bun:test';
import {
  computeSubscribeCostFen,
  computeSubscribeCostMinor,
  estimateSeatExpansionFen,
  estimateSeatExpansionMinor,
  formatMinorCurrency,
} from './membership-team-helpers.mjs';

const studioPlan = {
  code: 'studio',
  scope: 'team',
  monthly_price_fen: 29900,
  yearly_price_fen: 299000,
  extra_seat_monthly_fen: 5900,
  extra_seat_yearly_fen: 59000,
  monthly_price_usd_cents: 5900,
  yearly_price_usd_cents: 59000,
  extra_seat_monthly_usd_cents: 1000,
  extra_seat_yearly_usd_cents: 10000,
};

describe('membership USD currency helpers', () => {
  test('formats USD cents and preserves CNY formatting', () => {
    expect(formatMinorCurrency(0, 'USD')).toBe('$0');
    expect(formatMinorCurrency(900, 'USD')).toBe('$9');
    expect(formatMinorCurrency(950, 'USD')).toBe('$9.50');
    expect(formatMinorCurrency(2900, 'CNY')).toBe('¥29');
  });

  test('computes USD subscription totals independently of CNY fields', () => {
    expect(computeSubscribeCostMinor(studioPlan, 'monthly', 0, 'USD')).toBe(5900);
    expect(computeSubscribeCostMinor(studioPlan, 'monthly', 2, 'USD')).toBe(7900);
    expect(computeSubscribeCostMinor(studioPlan, 'yearly', 1, 'USD')).toBe(69000);
    expect(computeSubscribeCostFen(studioPlan, 'monthly', 2)).toBe(29900 + 2 * 5900);
  });

  test('estimates USD seat expansion with yearly cap', () => {
    const now = 1700000000;
    expect(estimateSeatExpansionMinor(studioPlan, 'monthly', 3, now + 45 * 86400, now, 'USD')).toBe(6000);
    expect(estimateSeatExpansionMinor(studioPlan, 'yearly', 2, now + 365 * 86400, now, 'USD')).toBe(20000);
    expect(estimateSeatExpansionFen(studioPlan, 'monthly', 2, now + 45 * 86400, now)).toBe(2 * 5900 * 2);
  });
});
