import { describe, expect, test } from 'bun:test';
import { fileURLToPath } from 'node:url';
import {
  USER_MARKETS,
  defaultUserActionMarket,
  defaultWalletAdjustMarket,
  resolveEffectiveUserMarket,
  visibleAffRateMarkets,
  visibleEditWalletMarkets,
  visibleUserWalletMarkets,
} from './user-market.js';

describe('User management single-market dedicated BeefTV mode', () => {
  test('locks user market, wallet adjustment, grants, and affiliate rates to enterprise in dedicated mode', () => {
    expect(resolveEffectiveUserMarket('all', true)).toBe(
      USER_MARKETS.enterprise,
    );
    expect(resolveEffectiveUserMarket('domestic', true)).toBe(
      USER_MARKETS.enterprise,
    );
    expect(resolveEffectiveUserMarket('global', true)).toBe(
      USER_MARKETS.enterprise,
    );
    expect(defaultWalletAdjustMarket(true)).toBe(USER_MARKETS.enterprise);
    expect(
      defaultUserActionMarket({ signup_market: USER_MARKETS.domestic }, true),
    ).toBe(USER_MARKETS.enterprise);
    expect(
      defaultUserActionMarket({ signup_market: USER_MARKETS.global }, true),
    ).toBe(USER_MARKETS.enterprise);
    expect(visibleUserWalletMarkets(USER_MARKETS.all, true)).toEqual([
      USER_MARKETS.enterprise,
    ]);
    expect(visibleEditWalletMarkets(true)).toEqual([USER_MARKETS.enterprise]);
    expect(visibleAffRateMarkets(true)).toEqual([USER_MARKETS.enterprise]);
  });

  test('preserves all 3 markets and existing defaults in shared multi-tenant mode', () => {
    expect(resolveEffectiveUserMarket('all', false)).toBe(USER_MARKETS.all);
    expect(resolveEffectiveUserMarket('global', false)).toBe(
      USER_MARKETS.global,
    );
    expect(defaultWalletAdjustMarket(false)).toBe(USER_MARKETS.domestic);
    expect(defaultUserActionMarket({}, false)).toBe(USER_MARKETS.domestic);
    expect(
      defaultUserActionMarket({ signup_market: USER_MARKETS.global }, false),
    ).toBe(USER_MARKETS.global);
    expect(visibleUserWalletMarkets(USER_MARKETS.all, false)).toEqual([
      USER_MARKETS.domestic,
      USER_MARKETS.enterprise,
      USER_MARKETS.global,
    ]);
    expect(visibleEditWalletMarkets(false)).toEqual([
      USER_MARKETS.domestic,
      USER_MARKETS.enterprise,
      USER_MARKETS.global,
    ]);
    expect(visibleAffRateMarkets(false)).toEqual([
      USER_MARKETS.domestic,
      USER_MARKETS.global,
      USER_MARKETS.enterprise,
    ]);
  });

  test('renders single-market BeefTV columns and omits overseas trial menu in isolated fixture', () => {
    const result = Bun.spawnSync(
      [
        process.execPath,
        'test',
        '--timeout',
        '20000',
        './test-fixtures/users-dedicated-beeftv.test.jsx',
      ],
      {
        cwd: fileURLToPath(new URL('../../../../', import.meta.url)),
        stdout: 'pipe',
        stderr: 'pipe',
        timeout: 25000,
      },
    );
    const stdout = new TextDecoder().decode(result.stdout);
    const stderr = new TextDecoder().decode(result.stderr);
    const combined = `${stdout}\n${stderr}`;
    if (result.exitCode !== 0) {
      throw new Error(
        `Child bun test failed (exitCode=${result.exitCode}, signal=${result.signalCode}):\n${combined}`,
      );
    }
    expect(combined).toMatch(/\b[1-9]\d* pass\b/);
    expect(combined).toContain('0 fail');
    expect(result.exitCode).toBe(0);
  }, 30000);
});
