import { describe, expect, test } from 'bun:test';
import {
  fetchAvailableVerificationMethods,
  selectSecureVerificationMethod,
} from './secureVerificationMethodSelection';

describe('fetchAvailableVerificationMethods', () => {
  test('skips /api/user/passkey when passkeyEnabled is false', async () => {
    const calls = [];
    const result = await fetchAvailableVerificationMethods({
      passkeyEnabled: false,
      apiGet: async (url, config) => {
        calls.push({ url, config });
        return { data: { success: true, data: { enabled: true } } };
      },
      checkPasskeySupported: async () => true,
    });

    expect(result).toEqual({
      has2FA: true,
      hasPasskey: false,
      passkeySupported: false,
    });
    expect(calls).toEqual([
      { url: '/api/user/2fa/status', config: { skipErrorHandler: true } },
    ]);
  });

  test('defaults closed when passkeyEnabled is unknown and status cache is empty', async () => {
    const calls = [];
    const emptyStorage = { getItem: () => null };
    const result = await fetchAvailableVerificationMethods({
      storage: emptyStorage,
      apiGet: async (url, config) => {
        calls.push({ url, config });
        return { data: { success: true, data: { enabled: true } } };
      },
      checkPasskeySupported: async () => true,
    });

    expect(result).toEqual({
      has2FA: true,
      hasPasskey: false,
      passkeySupported: false,
    });
    expect(calls).toEqual([
      { url: '/api/user/2fa/status', config: { skipErrorHandler: true } },
    ]);
  });

  test('skips /api/user/passkey when cached status disables passkey_login', async () => {
    const calls = [];
    const fakeStorage = {
      getItem: (k) =>
        k === 'status' ? JSON.stringify({ passkey_login: false }) : null,
    };
    const result = await fetchAvailableVerificationMethods({
      storage: fakeStorage,
      apiGet: async (url, config) => {
        calls.push({ url, config });
        return { data: { success: true, data: { enabled: true } } };
      },
      checkPasskeySupported: async () => true,
    });

    expect(result).toEqual({
      has2FA: true,
      hasPasskey: false,
      passkeySupported: false,
    });
    expect(calls).toEqual([
      { url: '/api/user/2fa/status', config: { skipErrorHandler: true } },
    ]);
  });

  test('isolates /api/user/passkey 404 error without wiping out has2FA', async () => {
    const calls = [];
    const result = await fetchAvailableVerificationMethods({
      passkeyEnabled: true,
      apiGet: async (url, config) => {
        calls.push({ url, config });
        if (url === '/api/user/2fa/status') {
          return { data: { success: true, data: { enabled: true } } };
        }
        throw new Error('Request failed with status code 404');
      },
      checkPasskeySupported: async () => true,
    });

    expect(result).toEqual({
      has2FA: true,
      hasPasskey: false,
      passkeySupported: true,
    });
    expect(calls).toEqual([
      { url: '/api/user/2fa/status', config: { skipErrorHandler: true } },
      { url: '/api/user/passkey', config: { skipErrorHandler: true } },
    ]);
    expect(selectSecureVerificationMethod(result)).toBe('2fa');
  });

  test('returns passkey as preferred method when enabled and supported', async () => {
    const result = await fetchAvailableVerificationMethods({
      passkeyEnabled: true,
      apiGet: async (url) => {
        if (url === '/api/user/2fa/status') {
          return { data: { success: true, data: { enabled: false } } };
        }
        return { data: { success: true, data: { enabled: true } } };
      },
      checkPasskeySupported: async () => true,
    });

    expect(result).toEqual({
      has2FA: false,
      hasPasskey: true,
      passkeySupported: true,
    });
    expect(selectSecureVerificationMethod(result)).toBe('passkey');
  });
});
