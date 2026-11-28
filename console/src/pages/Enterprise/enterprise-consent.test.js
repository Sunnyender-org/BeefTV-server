import { describe, expect, it } from 'bun:test';

import { authReturnToFromLocation } from '../../helpers/auth-return-to';
import {
  desktopAuthReturnLocation,
  resolveDesktopAuthLoad,
  resolveEnterpriseConsent,
  sessionStatusToView,
} from './enterprise-consent';

const beefTVPayload = {
  status: 'pending',
  hostname: 'MacBook',
  client_id: 'beeftv-enterprise-v1',
  market: 'enterprise',
  account: {
    id: 12,
    username: 'ada',
    display_name: 'Ada',
    email: 'ada@example.com',
  },
};

describe('resolveEnterpriseConsent', () => {
  it('confirms only BeefTV enterprise pending sessions', () => {
    const view = resolveEnterpriseConsent(beefTVPayload, true);
    expect(view.status).toBe('confirm');
    expect(view.hostname).toBe('MacBook');
    expect(view.account.display_name).toBe('Ada');
  });

  it('rejects a non-BeefTV desktop client before approve is shown', () => {
    const view = resolveEnterpriseConsent(
      { ...beefTVPayload, client_id: 'other-desktop-client' },
      true,
    );
    expect(view.status).toBe('error');
    expect(view.hostname).toBe('');
    expect(view.account).toBeNull();
  });

  it('rejects a non-enterprise market before approve is shown', () => {
    const view = resolveEnterpriseConsent(
      { ...beefTVPayload, market: 'domestic' },
      true,
    );
    expect(view.status).toBe('error');
  });

  it('maps expired and distinct terminal states', () => {
    expect(resolveEnterpriseConsent({}, false, 'expired_token').status).toBe(
      'expired',
    );
    expect(sessionStatusToView('denied')).toBe('denied');
    expect(sessionStatusToView('consumed')).toBe('success');
    expect(sessionStatusToView('pending')).toBe('confirm');
  });
});

describe('resolveDesktopAuthLoad', () => {
  it('keeps the sanitized desktop-auth code as the login and register return path', () => {
    expect(desktopAuthReturnLocation('TV01-CODE')).toEqual({
      pathname: '/desktop-auth',
      search: '?code=TV01-CODE',
      hash: '',
    });
    expect(
      authReturnToFromLocation(desktopAuthReturnLocation('TV01-CODE')),
    ).toBe('/desktop-auth?code=TV01-CODE');
  });

  it('asks unauthenticated visitors to log in or register instead of fetching the session', () => {
    expect(
      resolveDesktopAuthLoad({
        userCode: 'TV01-CODE',
        cachedUser: null,
      }).status,
    ).toBe('auth');
  });

  it('treats an expired cached session as login guidance and keeps device expiry distinct', () => {
    expect(
      resolveDesktopAuthLoad({
        userCode: 'TV01-CODE',
        cachedUser: { id: 12 },
        httpStatus: 401,
      }).status,
    ).toBe('auth');
    expect(
      resolveDesktopAuthLoad({
        userCode: 'TV01-CODE',
        cachedUser: { id: 12 },
        httpStatus: 400,
        responseOk: false,
        errorCode: 'expired_token',
        payload: { error: 'expired_token' },
      }).status,
    ).toBe('expired');
    expect(
      resolveDesktopAuthLoad({
        userCode: 'TV01-CODE',
        cachedUser: { id: 12 },
        httpStatus: 500,
        responseOk: false,
        errorCode: 'internal',
        payload: { error: 'internal' },
      }).status,
    ).toBe('error');
  });
});
