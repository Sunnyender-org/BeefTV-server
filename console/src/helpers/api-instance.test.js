import { describe, expect, test } from 'bun:test';
import { configureAPIInstance } from './api-instance';

describe('configureAPIInstance locale header', () => {
  test('attaches X-BeefTV-Locale dynamically and preserves caller override', () => {
    const interceptors = [];
    const instance = {
      get: async () => ({ data: { success: true } }),
      interceptors: {
        request: { use: (fn) => interceptors.push(fn) },
        response: { use: () => {} },
      },
    };
    let activeLocale = 'en';
    configureAPIInstance(instance, {
      getUserScope: () => '1',
      onResponseError: () => {},
      getIdentityHeader: () => '1',
      getLocaleHeader: () => activeLocale,
    });

    const req1 = interceptors[0]({ headers: {} });
    expect(req1.headers['X-BeefTV-Locale']).toBe('en');

    activeLocale = 'zh-CN';
    const req2 = interceptors[0]({ headers: {} });
    expect(req2.headers['X-BeefTV-Locale']).toBe('zh-CN');

    const reqOverride = interceptors[0]({ headers: { 'X-BeefTV-Locale': 'en' } });
    expect(reqOverride.headers['X-BeefTV-Locale']).toBe('en');
  });
});
