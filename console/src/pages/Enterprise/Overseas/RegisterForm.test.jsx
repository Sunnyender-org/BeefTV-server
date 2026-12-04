import { describe, expect, test } from 'bun:test';
import {
  extractRegisterErrorMessage,
  requestRegisterVerificationCode,
} from './register-error.mjs';
import { extractAuthErrorMessage } from '../../../helpers/auth-error.js';
import { rateLimitMessage } from '../../../helpers/rate-limit-toast.js';

describe('extractRegisterErrorMessage', () => {
  test('surfaces Chinese backend domain restriction messages thrown by enterpriseRequest or axios responses', () => {
    const domainError = new Error(
      '为防范恶意注册，暂不支持该邮箱后缀，请改用 QQ 邮箱、Gmail、Outlook 等常见邮箱重试。',
    );
    expect(extractRegisterErrorMessage(domainError, '发送验证码失败，请重试')).toBe(
      '为防范恶意注册，暂不支持该邮箱后缀，请改用 QQ 邮箱、Gmail、Outlook 等常见邮箱重试。',
    );

    const axiosShaped = {
      message: 'Request failed with status code 400',
      response: {
        data: {
          message: '为防范恶意注册，暂不支持使用该邮箱后缀注册，请改用 QQ 邮箱、Gmail、Outlook 等常见邮箱重试。',
        },
      },
    };
    expect(extractRegisterErrorMessage(axiosShaped, '发送验证码失败，请重试')).toBe(
      '为防范恶意注册，暂不支持使用该邮箱后缀注册，请改用 QQ 邮箱、Gmail、Outlook 等常见邮箱重试。',
    );
  });

  test('filters out raw English network, timeout, and JS runtime errors in favor of Chinese retry guidance', () => {
    for (const err of [
      new Error('Request failed with status code 502'),
      new Error('Network Error'),
      new Error('timeout of 10000ms exceeded'),
      new TypeError('Failed to fetch'),
      new TypeError("Cannot read properties of undefined (reading 'data')"),
      new Error('TypeError: something broke'),
      new Error('请求未完成，请重试'),
    ]) {
      expect(extractRegisterErrorMessage(err, '发送验证码失败，请重试')).toBe(
        '发送验证码失败，请重试',
      );
    }
  });

  test('requestRegisterVerificationCode executes captcha fallback and forwards disableDuplicate to API.get', async () => {
    const apiCalls = [];
    const captchaCalls = [];
    const fakeStatus = { turnstile_check: true };
    const fakeCaptchaState = { showTurnstile: true };
    const outcome = await requestRegisterVerificationCode({
      email: 'user+1@qq.com',
      status: fakeStatus,
      captchaState: fakeCaptchaState,
      lang: 'zh-CN',
      apiGet: async (url, options) => {
        apiCalls.push({ url, options });
        return { data: { success: true, message: '' } };
      },
      executeCaptcha: async (params) => {
        captchaCalls.push({
          status: params.status,
          captchaState: params.captchaState,
          lang: params.lang,
        });
        const res = await params.sendRequest('turnstile=tok_123');
        return { captchaFailed: false, res };
      },
    });
    expect(outcome.captchaFailed).toBe(false);
    expect(captchaCalls).toEqual([
      { status: fakeStatus, captchaState: fakeCaptchaState, lang: 'zh-CN' },
    ]);
    expect(apiCalls).toEqual([
      {
        url: '/api/verification?email=user%2B1%40qq.com&turnstile=tok_123',
        options: { disableDuplicate: true },
      },
    ]);
  });
});

describe('extractAuthErrorMessage', () => {
  test('surfaces rate-limit guidance instead of wrong-password copy on HTTP 429', () => {
    const enterprise429 = Object.assign(
      new Error('操作过于频繁，请在 9 分钟后重试。'),
      { status: 429, retryAfter: '540' },
    );
    expect(
      extractAuthErrorMessage(enterprise429, {
        fallback: '登录失败，请稍后重试。',
        credentialFallback: '登录失败，请核对账号和密码。',
      }),
    ).toBe('操作过于频繁，请在 9 分钟后重试。');

    const axios429WithSeconds = {
      message: 'Request failed with status code 429',
      response: {
        status: 429,
        headers: { 'retry-after': '45' },
        data: '',
      },
    };
    expect(
      extractAuthErrorMessage(axios429WithSeconds, {
        fallback: '登录失败，请稍后重试。',
        credentialFallback: '登录失败，请核对账号和密码。',
      }),
    ).toBe('操作过于频繁，请在 45 秒后重试。');

    const axios429NoHeader = {
      message: 'Request failed with status code 429',
      response: { status: 429, headers: {} },
    };
    expect(
      extractAuthErrorMessage(axios429NoHeader, {
        fallback: '登录失败，请稍后重试。',
        credentialFallback: '登录失败，请核对账号和密码。',
      }),
    ).toBe('操作过于频繁，请稍后再试。');
  });

  test('preserves backend Chinese messages and maps HTTP 200 English auth/ban failures', () => {
    const wrongPasswordZh = Object.assign(
      new Error('用户名或密码错误'),
      { status: 200 },
    );
    expect(
      extractAuthErrorMessage(wrongPasswordZh, {
        fallback: '登录失败，请稍后重试。',
        credentialFallback: '登录失败，请核对账号和密码。',
        bannedFallback: '用户已被封禁',
      }),
    ).toBe('用户名或密码错误');

    const bannedZh = Object.assign(
      new Error('用户已被封禁'),
      { status: 200 },
    );
    expect(
      extractAuthErrorMessage(bannedZh, {
        fallback: '登录失败，请稍后重试。',
        credentialFallback: '登录失败，请核对账号和密码。',
        bannedFallback: '用户已被封禁',
      }),
    ).toBe('用户已被封禁');

    const turnstileZh = Object.assign(
      new Error('Turnstile 校验失败，请刷新重试！'),
      { status: 200 },
    );
    expect(
      extractAuthErrorMessage(turnstileZh, {
        fallback: '登录失败，请稍后重试。',
        credentialFallback: '登录失败，请核对账号和密码。',
        bannedFallback: '用户已被封禁',
      }),
    ).toBe('Turnstile 校验失败，请刷新重试！');

    const wrongPasswordEn = Object.assign(
      new Error('Username or password is incorrect'),
      { status: 200 },
    );
    expect(
      extractAuthErrorMessage(wrongPasswordEn, {
        fallback: '登录失败，请稍后重试。',
        credentialFallback: '登录失败，请核对账号和密码。',
        bannedFallback: '用户已被封禁',
      }),
    ).toBe('登录失败，请核对账号和密码。');

    const legacyWrongPasswordEn = Object.assign(
      new Error('Username or password is incorrect, or user has been banned'),
      { status: 200 },
    );
    expect(
      extractAuthErrorMessage(legacyWrongPasswordEn, {
        fallback: '登录失败，请稍后重试。',
        credentialFallback: '登录失败，请核对账号和密码。',
        bannedFallback: '用户已被封禁',
      }),
    ).toBe('登录失败，请核对账号和密码。');

    const bannedEn = Object.assign(
      new Error('User has been banned'),
      { status: 200 },
    );
    expect(
      extractAuthErrorMessage(bannedEn, {
        fallback: '登录失败，请稍后重试。',
        credentialFallback: '登录失败，请核对账号和密码。',
        bannedFallback: '用户已被封禁',
      }),
    ).toBe('用户已被封禁');

    for (const nonCredentialEn of [
      Object.assign(new Error('Database error'), { status: 200 }),
      Object.assign(new Error('Password login is disabled'), { status: 200 }),
      Object.assign(new Error('Failed to save session'), { status: 200 }),
    ]) {
      expect(
        extractAuthErrorMessage(nonCredentialEn, {
          fallback: '登录失败，请稍后重试。',
          credentialFallback: '登录失败，请核对账号和密码。',
        }),
      ).toBe('登录失败，请稍后重试。');
    }

    const unavailable502 = Object.assign(
      new Error('服务暂时不可用，请稍后重试。'),
      { status: 502 },
    );
    expect(
      extractAuthErrorMessage(unavailable502, {
        fallback: '登录失败，请稍后重试。',
        credentialFallback: '登录失败，请核对账号和密码。',
      }),
    ).toBe('服务暂时不可用，请稍后重试。');

    expect(
      extractAuthErrorMessage(new TypeError('Failed to fetch'), {
        fallback: '登录失败，请稍后重试。',
        credentialFallback: '登录失败，请核对账号和密码。',
      }),
    ).toBe('登录失败，请稍后重试。');
  });

  test('rateLimitMessage formats seconds, minutes, and empty values across zh and en', () => {
    expect(rateLimitMessage(null, false)).toBe('操作过于频繁，请稍后再试。');
    expect(rateLimitMessage('0', false)).toBe('操作过于频繁，请稍后再试。');
    expect(rateLimitMessage('1', false)).toBe('操作过于频繁，请在 1 秒后重试。');
    expect(rateLimitMessage('59', false)).toBe('操作过于频繁，请在 59 秒后重试。');
    expect(rateLimitMessage('60', false)).toBe('操作过于频繁，请在 1 分钟后重试。');
    expect(rateLimitMessage('61', false)).toBe('操作过于频繁，请在 2 分钟后重试。');
    expect(rateLimitMessage('540', false)).toBe('操作过于频繁，请在 9 分钟后重试。');
    expect(rateLimitMessage('60', true)).toBe(
      'Too many requests. Try again in 1 minute.',
    );
    expect(rateLimitMessage('120', true)).toBe(
      'Too many requests. Try again in 2 minutes.',
    );
    expect(rateLimitMessage('1', true)).toBe(
      'Too many requests. Try again in 1 second.',
    );
  });
});
