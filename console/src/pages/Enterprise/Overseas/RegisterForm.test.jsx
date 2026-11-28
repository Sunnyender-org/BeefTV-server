import { describe, expect, test } from 'bun:test';
import {
  extractRegisterErrorMessage,
  requestRegisterVerificationCode,
} from './register-error.mjs';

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
