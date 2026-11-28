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

import { afterEach, describe, expect, it } from 'bun:test';
import {
  TURNSTILE_DEGRADE_TIMEOUT_MS,
  TURNSTILE_SUBMIT_WAIT_MS,
  appendCaptchaQuery,
  createTurnstileTokenWaiter,
  executeWithCaptchaFallback,
  isTencentCaptchaEnabled,
  obtainCaptchaParams,
  resetTencentCaptchaSdkForTests,
  resolveEffectiveStatus,
  shouldResetTurnstileOnFailure,
} from './tencent-captcha';

describe('tencent-captcha helper (CF-first + Tencent fallback)', () => {
  const originalWindow = globalThis.window;
  const originalLocalStorage = globalThis.localStorage;

  afterEach(() => {
    globalThis.window = originalWindow;
    globalThis.localStorage = originalLocalStorage;
    resetTencentCaptchaSdkForTests();
  });

  it('uses free Cloudflare Turnstile first when Turnstile token is ready, without calling Tencent SDK', async () => {
    let tencentCalled = false;
    globalThis.window = {
      TencentCaptcha: function MockTencentCaptcha() {
        tencentCalled = true;
      },
    };

    const status = {
      turnstile_check: true,
      turnstile_site_key: 'cf_site_123',
      tencent_captcha_check: true,
      tencent_captcha_app_id: '191730611',
    };

    const res = await obtainCaptchaParams({
      status,
      turnstileEnabled: true,
      turnstileToken: 'cf_valid_tok',
      turnstileDegraded: false,
      lang: 'zh-CN',
    });
    expect(tencentCalled).toBe(false);
    expect(res).toEqual({
      ok: true,
      provider: 'turnstile',
      query: 'turnstile=cf_valid_tok',
    });
  });

  it('falls back to Tencent Captcha automatically when Turnstile has no token yet (not degraded) or is degraded', async () => {
    let capturedAppId = '';
    let destroyed = false;
    globalThis.window = {
      TencentCaptcha: function MockTencentCaptcha(appId, cb) {
        capturedAppId = appId;
        this.destroy = () => {
          destroyed = true;
        };
        this.show = () => cb({ ret: 0, ticket: 'tk_123', randstr: '@r99' });
      },
    };

    const status = {
      turnstile_check: true,
      turnstile_site_key: 'cf_site_123',
      tencent_captcha_check: true,
      tencent_captcha_app_id: '191730611',
    };
    expect(isTencentCaptchaEnabled(status)).toBe(true);

    const noTokenYetRes = await obtainCaptchaParams({
      status,
      turnstileEnabled: true,
      turnstileToken: '',
      turnstileDegraded: false,
      lang: 'zh-CN',
    });
    expect(capturedAppId).toBe('191730611');
    expect(destroyed).toBe(true);
    expect(noTokenYetRes).toEqual({
      ok: true,
      provider: 'tencent',
      query: 'captcha_ticket=tk_123&captcha_randstr=%40r99',
    });

    const degradedWithStaleTokenRes = await obtainCaptchaParams({
      status,
      turnstileEnabled: true,
      turnstileToken: 'stale_cf_tok',
      turnstileDegraded: true,
      lang: 'zh-CN',
    });
    expect(degradedWithStaleTokenRes.provider).toBe('tencent');
    expect(appendCaptchaQuery('/api/user/login', noTokenYetRes.query)).toBe(
      '/api/user/login?captcha_ticket=tk_123&captcha_randstr=%40r99',
    );
  });

  it('degrades Turnstile and retries once via Tencent when server siteverify returns turnstile_failed', async () => {
    globalThis.window = {
      TencentCaptcha: function MockTencentCaptcha(_appId, cb) {
        this.show = () =>
          cb({ ret: 0, ticket: 'tk_retry_ok', randstr: '@retry' });
      },
    };

    const status = {
      turnstile_check: true,
      turnstile_site_key: 'cf_site_123',
      tencent_captcha_check: true,
      tencent_captcha_app_id: '191730611',
    };

    let degradedCount = 0;
    const queries = [];
    const outcome = await executeWithCaptchaFallback({
      status,
      captchaState: {
        turnstileEnabled: true,
        turnstileToken: 'cf_bad_or_expired',
        turnstileDegraded: false,
        degradeTurnstile: () => {
          degradedCount += 1;
        },
      },
      lang: 'zh-CN',
      sendRequest: async (query) => {
        queries.push(query);
        if (query.startsWith('turnstile=')) {
          return {
            data: {
              success: false,
              code: 'turnstile_failed',
              message: 'Turnstile 校验失败，请刷新重试！',
            },
          };
        }
        return { data: { success: true, data: { id: 1 } } };
      },
    });

    expect(outcome.captchaFailed).toBe(false);
    expect(outcome.provider).toBe('tencent');
    expect(outcome.res.data.success).toBe(true);
    expect(degradedCount).toBe(1);
    expect(queries).toEqual([
      'turnstile=cf_bad_or_expired',
      'captcha_ticket=tk_retry_ok&captcha_randstr=%40retry',
    ]);
  });

  it('recovers status from localStorage and /api/status when initial context status is empty {}', async () => {
    const store = new Map();
    globalThis.localStorage = {
      getItem: (k) => (store.has(k) ? store.get(k) : null),
      setItem: (k, v) => store.set(k, String(v)),
    };
    globalThis.window = {
      TencentCaptcha: function MockTencentCaptcha(_appId, cb) {
        this.show = () => cb({ ret: 0, ticket: 'tk_fresh', randstr: '@s1' });
      },
    };

    expect(resolveEffectiveStatus({})).toEqual({});

    let fetchCalls = 0;
    const res = await obtainCaptchaParams({
      status: {},
      turnstileEnabled: false,
      turnstileToken: '',
      fetchImpl: async () => {
        fetchCalls += 1;
        return {
          ok: true,
          json: async () => ({
            success: true,
            data: {
              tencent_captcha_check: true,
              tencent_captcha_app_id: '191730611',
            },
          }),
        };
      },
    });
    expect(fetchCalls).toBe(1);
    expect(res).toEqual({
      ok: true,
      provider: 'tencent',
      query: 'captcha_ticket=tk_fresh&captcha_randstr=%40s1',
    });
    expect(resolveEffectiveStatus({}).tencent_captcha_app_id).toBe('191730611');
  });

  it('marks user dismissal as cancelled without error message', async () => {
    globalThis.window = {
      TencentCaptcha: function MockTencentCaptcha(_appId, cb) {
        this.show = () => cb({ ret: 2 });
      },
    };

    const res = await obtainCaptchaParams({
      status: {
        tencent_captcha_check: true,
        tencent_captcha_app_id: '191730611',
      },
      turnstileEnabled: false,
      turnstileToken: '',
      lang: 'en',
    });
    expect(res).toEqual({ ok: false, cancelled: true });
  });

  it('rejects trerror fallback tickets and times out hung SDK callbacks', async () => {
    globalThis.window = {
      TencentCaptcha: function MockTrerrorCaptcha(_appId, cb) {
        this.show = () =>
          cb({
            ret: 0,
            ticket: 'trerror_1001_bad',
            randstr: '@err',
            errorCode: 1001,
          });
      },
    };

    const trerrorRes = await obtainCaptchaParams({
      status: {
        tencent_captcha_check: true,
        tencent_captcha_app_id: '191730611',
      },
    });
    expect(trerrorRes.ok).toBe(false);
    expect(trerrorRes.message).toContain('暂不可用');

    let destroyedOnTimeout = false;
    globalThis.window = {
      TencentCaptcha: function MockHungCaptcha() {
        this.destroy = () => {
          destroyedOnTimeout = true;
        };
        this.show = () => {};
      },
    };
    const timeoutRes = await obtainCaptchaParams({
      status: {
        tencent_captcha_check: true,
        tencent_captcha_app_id: '191730611',
      },
      timeoutMs: 20,
    });
    expect(timeoutRes.ok).toBe(false);
    expect(timeoutRes.message).toContain('超时');
    expect(destroyedOnTimeout).toBe(true);
  });

  it('preserves Turnstile-only waiting message on global site when Tencent captcha is off', async () => {
    const waiting = await obtainCaptchaParams({
      status: { turnstile_check: true, tencent_captcha_check: false },
      turnstileEnabled: true,
      turnstileToken: '',
    });
    expect(waiting.ok).toBe(false);
    expect(waiting.info).toBe(true);
    expect(
      shouldResetTurnstileOnFailure('captcha_required', '请完成人机验证后重试'),
    ).toBe(true);
    expect(shouldResetTurnstileOnFailure('turnstile_failed', '校验失败')).toBe(
      true,
    );
    expect(shouldResetTurnstileOnFailure('', '用户名或密码错误')).toBe(false);
  });

  it('waits for Turnstile token on submit before falling back to Tencent, and falls back if wait times out', async () => {
    let tencentCalls = 0;
    globalThis.window = {
      TencentCaptcha: function MockTencentCaptcha(_appId, cb) {
        tencentCalls += 1;
        this.show = () => cb({ ret: 0, ticket: 'tk_after_wait', randstr: '@w1' });
      },
    };

    const status = {
      turnstile_check: true,
      turnstile_site_key: 'cf_site_123',
      tencent_captcha_check: true,
      tencent_captcha_app_id: '191730611',
    };

    expect(TURNSTILE_DEGRADE_TIMEOUT_MS).toBeGreaterThanOrEqual(10000);
    expect(TURNSTILE_SUBMIT_WAIT_MS).toBeGreaterThanOrEqual(5000);

    let degradedCount = 0;
    const queries = [];
    const waitedOutcome = await executeWithCaptchaFallback({
      status,
      captchaState: {
        turnstileEnabled: true,
        turnstileToken: '',
        turnstileDegraded: false,
        degradeTurnstile: () => {
          degradedCount += 1;
        },
        waitForTurnstileToken: async () => {
          await new Promise((r) => setTimeout(r, 15));
          return 'cf_arrived_during_submit';
        },
      },
      sendRequest: async (query) => {
        queries.push(query);
        return { data: { success: true } };
      },
    });
    expect(waitedOutcome.captchaFailed).toBe(false);
    expect(waitedOutcome.provider).toBe('turnstile');
    expect(tencentCalls).toBe(0);
    expect(degradedCount).toBe(0);
    expect(queries).toEqual(['turnstile=cf_arrived_during_submit']);

    const fallbackOutcome = await executeWithCaptchaFallback({
      status,
      captchaState: {
        turnstileEnabled: true,
        turnstileToken: '',
        turnstileDegraded: false,
        degradeTurnstile: () => {
          degradedCount += 1;
        },
        waitForTurnstileToken: async () => '',
      },
      sendRequest: async (query) => {
        queries.push(query);
        return { data: { success: true } };
      },
    });
    expect(fallbackOutcome.captchaFailed).toBe(false);
    expect(fallbackOutcome.provider).toBe('tencent');
    expect(tencentCalls).toBe(1);
    expect(degradedCount).toBe(1);
    expect(queries[1]).toBe('captcha_ticket=tk_after_wait&captcha_randstr=%40w1');
  });

  it('cancels silently on unmount without popping Tencent Captcha or sending request, and resolves waiters cleanly', async () => {
    let tencentCalls = 0;
    let sendCalls = 0;
    let degradedCount = 0;
    globalThis.window = {
      TencentCaptcha: function MockTencentCaptcha(_appId, cb) {
        tencentCalls += 1;
        this.show = () => cb({ ret: 0, ticket: 'tk_should_not_fire', randstr: '@x' });
      },
    };

    const status = {
      turnstile_check: true,
      turnstile_site_key: 'cf_site_123',
      tencent_captcha_check: true,
      tencent_captcha_app_id: '191730611',
    };

    const waiter = createTurnstileTokenWaiter();
    let unmounted = false;
    const waitFn = (ms) => waiter.wait(ms, () => (unmounted ? null : undefined));

    // Unmount during pending submit wait cancels cleanly without triggering Tencent or sendRequest.
    const pendingOutcome = executeWithCaptchaFallback({
      status,
      captchaState: {
        turnstileEnabled: true,
        turnstileToken: '',
        turnstileDegraded: false,
        degradeTurnstile: () => {
          degradedCount += 1;
        },
        waitForTurnstileToken: waitFn,
      },
      turnstileWaitMs: 500,
      sendRequest: async () => {
        sendCalls += 1;
        return { data: { success: true } };
      },
    });
    unmounted = true;
    waiter.settleAll(null);
    const cancelledOutcome = await pendingOutcome;
    expect(cancelledOutcome).toEqual({
      captchaFailed: true,
      captcha: { ok: false, cancelled: true },
    });
    expect(tencentCalls).toBe(0);
    expect(sendCalls).toBe(0);
    expect(degradedCount).toBe(0);

    // Verify waiter wakes immediately on token, wakes with '' on degrade, and resolves '' on timeout.
    const q = createTurnstileTokenWaiter();
    const pToken = q.wait(500, () => undefined);
    q.settleAll('cf_fast_tok');
    expect(await pToken).toBe('cf_fast_tok');

    const pDegrade = q.wait(500, () => undefined);
    q.settleAll('');
    expect(await pDegrade).toBe('');

    const pTimeout = q.wait(15, () => undefined);
    expect(await pTimeout).toBe('');
  });
});
