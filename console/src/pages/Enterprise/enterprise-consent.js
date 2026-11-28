export const BEEFTV_ENTERPRISE_CLIENT_ID = 'beeftv-enterprise-v1';
export const BEEFTV_ENTERPRISE_MARKET = 'enterprise';

export function sessionStatusToView(status) {
  if (status === 'approved' || status === 'consumed') return 'success';
  if (status === 'denied' || status === 'cancelled') return 'denied';
  if (status === 'pending') return 'confirm';
  return 'error';
}

export function isBeefTVEnterpriseSession(payload) {
  return (
    payload?.client_id === BEEFTV_ENTERPRISE_CLIENT_ID &&
    payload?.market === BEEFTV_ENTERPRISE_MARKET
  );
}

export function resolveEnterpriseConsent(payload, responseOk, errorCode) {
  if (!responseOk) {
    return {
      status: errorCode === 'expired_token' ? 'expired' : 'error',
      hostname: '',
      account: null,
    };
  }
  if (!isBeefTVEnterpriseSession(payload)) {
    return { status: 'error', hostname: '', account: null };
  }
  return {
    status: sessionStatusToView(payload.status),
    hostname: payload.hostname || '',
    account: payload.account || null,
  };
}

export function desktopAuthReturnLocation(userCode) {
  const code = (userCode || '').trim();
  return {
    pathname: '/desktop-auth',
    search: code ? `?code=${encodeURIComponent(code)}` : '',
    hash: '',
  };
}

export function resolveDesktopAuthLoad({
  userCode,
  cachedUser,
  httpStatus,
  responseOk,
  errorCode,
  payload,
}) {
  if (!userCode) {
    return { status: 'error', hostname: '', account: null };
  }
  if (!cachedUser || httpStatus === 401) {
    return { status: 'auth', hostname: '', account: null };
  }
  if (httpStatus == null) {
    return { status: 'progress', hostname: '', account: null };
  }
  return resolveEnterpriseConsent(payload, responseOk, errorCode);
}
