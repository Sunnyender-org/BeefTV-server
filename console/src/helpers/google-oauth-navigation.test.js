import { describe, expect, test } from 'bun:test';
import { resolveGoogleOAuthNavigation } from './google-oauth-redirect';

describe('resolveGoogleOAuthNavigation', () => {
  test('authorizes directly when server google_redirect_uri matches current origin', () => {
    expect(
      resolveGoogleOAuthNavigation('https://beeftv.cn/oauth/google', {
        origin: 'https://beeftv.cn',
        pathname: '/login',
        search: '',
        hash: '',
      }),
    ).toEqual({
      action: 'authorize',
      redirectUri: 'https://beeftv.cn/oauth/google',
    });

    expect(
      resolveGoogleOAuthNavigation('https://beeftv.app/oauth/google', {
        origin: 'https://beeftv.app',
        pathname: '/login',
        search: '?redirect=%2Fconsole',
        hash: '',
      }),
    ).toEqual({
      action: 'authorize',
      redirectUri: 'https://beeftv.app/oauth/google',
    });
  });

  test('hops to canonical apex HTTPS origin only for strict www-to-apex or HTTP-to-HTTPS upgrade', () => {
    expect(
      resolveGoogleOAuthNavigation('https://beeftv.cn/oauth/google', {
        origin: 'https://www.beeftv.cn',
        pathname: '/login',
        search: '?redirect=%2Fconsole',
        hash: '',
      }),
    ).toEqual({
      action: 'switch_origin',
      targetUrl: 'https://beeftv.cn/login?redirect=%2Fconsole',
    });

    expect(
      resolveGoogleOAuthNavigation('https://beeftv.cn/oauth/google', {
        origin: 'http://beeftv.cn',
        pathname: '/login',
        search: '',
        hash: '',
      }),
    ).toEqual({
      action: 'switch_origin',
      targetUrl: 'https://beeftv.cn/login',
    });
  });

  test('never switches origin for arbitrary cross-site domains, localhost dev, or disabled origin switch', () => {
    expect(
      resolveGoogleOAuthNavigation('https://evil.example/oauth/google', {
        origin: 'https://beeftv.cn',
        pathname: '/login',
        search: '?token=secret',
        hash: '#frag',
      }),
    ).toEqual({
      action: 'authorize',
      redirectUri: 'https://beeftv.cn/oauth/google',
    });

    expect(
      resolveGoogleOAuthNavigation('https://beefapi.com/oauth/google', {
        origin: 'http://localhost:5173',
        pathname: '/login',
        search: '',
        hash: '',
      }),
    ).toEqual({
      action: 'authorize',
      redirectUri: 'http://localhost:5173/oauth/google',
    });

    expect(
      resolveGoogleOAuthNavigation('https://beeftv.cn/oauth/google', {
        origin: 'https://beeftv.cn:8443',
        pathname: '/login',
        search: '',
        hash: '',
      }),
    ).toEqual({
      action: 'authorize',
      redirectUri: 'https://beeftv.cn:8443/oauth/google',
    });

    expect(
      resolveGoogleOAuthNavigation(
        'https://beeftv.cn/oauth/google',
        {
          origin: 'https://www.beeftv.cn',
          pathname: '/console/personal',
          search: '',
          hash: '',
        },
        { allowOriginSwitch: false },
      ),
    ).toEqual({
      action: 'authorize',
      redirectUri: 'https://www.beeftv.cn/oauth/google',
    });
  });

  test('falls back to current origin when redirectUri is absent, malformed, or has unexpected path/query', () => {
    for (const bad of [
      '',
      'not-a-url',
      'https://beeftv.cn/oauth/other',
      'https://beeftv.cn/oauth/google?x=1',
      'https://beeftv.cn/oauth/google#h',
    ]) {
      expect(
        resolveGoogleOAuthNavigation(bad, {
          origin: 'https://beeftv.cn',
          pathname: '/login',
          search: '',
          hash: '',
        }),
      ).toEqual({
        action: 'authorize',
        redirectUri: 'https://beeftv.cn/oauth/google',
      });
    }
  });
});
