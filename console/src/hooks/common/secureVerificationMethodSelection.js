export const readStoredPasskeyLoginEnabled = (
  storage = globalThis.localStorage,
) => {
  try {
    const raw = storage?.getItem?.('status');
    if (!raw) return undefined;
    const parsed = JSON.parse(raw);
    if (typeof parsed?.passkey_login === 'boolean') {
      return parsed.passkey_login;
    }
  } catch {
    // ignore malformed status cache
  }
  return undefined;
};

export const fetchAvailableVerificationMethods = async ({
  passkeyEnabled,
  apiGet,
  checkPasskeySupported,
  storage = globalThis.localStorage,
} = {}) => {
  try {
    const shouldCheckPasskey =
      typeof passkeyEnabled === 'boolean'
        ? passkeyEnabled
        : readStoredPasskeyLoginEnabled(storage) === true;

    const [twoFAResult, passkeyResult, passkeySupportedResult] =
      await Promise.allSettled([
        apiGet('/api/user/2fa/status', { skipErrorHandler: true }),
        shouldCheckPasskey
          ? apiGet('/api/user/passkey', { skipErrorHandler: true })
          : Promise.resolve({ data: { success: false } }),
        shouldCheckPasskey ? checkPasskeySupported() : Promise.resolve(false),
      ]);

    const twoFAResponse =
      twoFAResult.status === 'fulfilled' ? twoFAResult.value : null;
    const passkeyResponse =
      passkeyResult.status === 'fulfilled' ? passkeyResult.value : null;
    const passkeySupported =
      passkeySupportedResult.status === 'fulfilled'
        ? Boolean(passkeySupportedResult.value)
        : false;

    return {
      has2FA:
        twoFAResponse?.data?.success === true &&
        twoFAResponse?.data?.data?.enabled === true,
      hasPasskey:
        shouldCheckPasskey &&
        passkeyResponse?.data?.success === true &&
        passkeyResponse?.data?.data?.enabled === true,
      passkeySupported,
    };
  } catch {
    return {
      has2FA: false,
      hasPasskey: false,
      passkeySupported: false,
    };
  }
};

export const getUsableVerificationMethods = (methods = {}) => {
  const usableMethods = [];

  if (methods.has2FA) {
    usableMethods.push('2fa');
  }
  if (methods.hasPasskey && methods.passkeySupported) {
    usableMethods.push('passkey');
  }

  return usableMethods;
};

export const selectSecureVerificationMethod = (
  methods = {},
  preferredMethod = null,
) => {
  const usableMethods = getUsableVerificationMethods(methods);

  if (preferredMethod && usableMethods.includes(preferredMethod)) {
    return preferredMethod;
  }
  if (usableMethods.includes('passkey')) {
    return 'passkey';
  }
  if (usableMethods.includes('2fa')) {
    return '2fa';
  }

  return null;
};
