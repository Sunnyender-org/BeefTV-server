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

import { describe, expect, test } from 'bun:test';

import {
  authReturnToFromLocation,
  clearAuthReturnTo,
  consumeAuthReturnTo,
  consumePostAuthDestination,
  isDesktopAuthReturnTo,
  isWebAuthReturnTo,
  preserveDesktopAuthReturnTo,
  readAuthReturnTo,
  resolvePostAuthDestination,
  sanitizeAuthReturnTo,
  saveAuthReturnTo,
} from './auth-return-to';

function createMemoryStorage() {
  const values = new Map();
  return {
    getItem(key) {
      return values.has(key) ? values.get(key) : null;
    },
    setItem(key, value) {
      values.set(key, String(value));
    },
    removeItem(key) {
      values.delete(key);
    },
  };
}

describe('auth return-to contract', () => {
  test('accepts same-origin app paths and preserves search and hash', () => {
    expect(sanitizeAuthReturnTo('/chat?mode=image#latest')).toBe(
      '/chat?mode=image#latest',
    );
    expect(
      authReturnToFromLocation({
        pathname: '/chat',
        search: '?mode=image',
        hash: '#latest',
      }),
    ).toBe('/chat?mode=image#latest');
  });

  test('rejects external, protocol-relative, backslash, and control paths', () => {
    for (const value of [
      'https://evil.example/chat',
      '//evil.example/chat',
      '/\\evil.example/chat',
      '\\evil.example/chat',
      '/chat\nnext',
      'chat',
      '',
    ]) {
      expect(sanitizeAuthReturnTo(value)).toBe('');
    }
  });

  test('persists only safe paths and consumes a redirect once', () => {
    const storage = createMemoryStorage();
    expect(saveAuthReturnTo(storage, '/chat')).toBe(true);
    expect(readAuthReturnTo(storage)).toBe('/chat');
    expect(consumeAuthReturnTo(storage, '/console/token')).toBe('/chat');
    expect(consumeAuthReturnTo(storage, '/console/token')).toBe(
      '/console/token',
    );

    expect(saveAuthReturnTo(storage, 'https://evil.example')).toBe(false);
    expect(readAuthReturnTo(storage)).toBe('');
  });

  test('clears a stored target explicitly', () => {
    const storage = createMemoryStorage();
    saveAuthReturnTo(storage, '/desktop-auth?code=1');
    clearAuthReturnTo(storage);
    expect(readAuthReturnTo(storage)).toBe('');
  });

  test('preserves the desktop-auth return path across login and registration', () => {
    const storage = createMemoryStorage();
    expect(saveAuthReturnTo(storage, '/desktop-auth?code=TV01-CODE')).toBe(
      true,
    );
    expect(readAuthReturnTo(storage)).toBe('/desktop-auth?code=TV01-CODE');
    expect(consumeAuthReturnTo(storage, '/console/token')).toBe(
      '/desktop-auth?code=TV01-CODE',
    );
    expect(consumeAuthReturnTo(storage, '/console/token')).toBe(
      '/console/token',
    );
  });

  test('preserves only a sanitized desktop-auth location as return-to', () => {
    expect(isDesktopAuthReturnTo('/desktop-auth?code=TV01-CODE')).toBe(true);
    expect(isDesktopAuthReturnTo('/desktop-auth')).toBe(true);
    expect(isDesktopAuthReturnTo('/desktop-auth-other')).toBe(false);
    expect(isDesktopAuthReturnTo('/console')).toBe(false);
    expect(isDesktopAuthReturnTo('https://evil.example/desktop-auth')).toBe(
      false,
    );

    const storage = createMemoryStorage();
    expect(
      preserveDesktopAuthReturnTo(storage, {
        pathname: '/desktop-auth',
        search: '?code=TV01-CODE',
        hash: '',
      }),
    ).toBe(true);
    expect(readAuthReturnTo(storage)).toBe('/desktop-auth?code=TV01-CODE');
    expect(isWebAuthReturnTo('/oauth/web/authorize?client_id=beeftv-web')).toBe(true);
    expect(isWebAuthReturnTo('/console')).toBe(false);
    expect(
      preserveDesktopAuthReturnTo(storage, {
        pathname: '/oauth/web/authorize',
        search: '?client_id=beeftv-web&state=s1',
        hash: '',
      }),
    ).toBe(true);
    expect(readAuthReturnTo(storage)).toBe('/oauth/web/authorize?client_id=beeftv-web&state=s1');
    expect(
      preserveDesktopAuthReturnTo(storage, {
        pathname: '/console',
        search: '',
        hash: '',
      }),
    ).toBe(false);
  });

  test('unifies post-auth destination resolution without prematurely clearing unconsumed targets', () => {
    const storage = createMemoryStorage();
    saveAuthReturnTo(storage, '/desktop-auth?code=KEEP-PENDING');

    // When location.state.from points to a different page, stored desktop-auth is not wiped.
    expect(
      consumePostAuthDestination({
        location: { state: { from: { pathname: '/console/topup', search: '' } } },
        storage,
        fallback: '/console',
      }),
    ).toBe('/console/topup');
    expect(readAuthReturnTo(storage)).toBe('/desktop-auth?code=KEEP-PENDING');

    // Passive AuthRedirect on /login skips AND clears stale stored one-time desktop-auth codes.
    expect(
      resolvePostAuthDestination({
        location: { state: null },
        storage,
        fallback: '/console',
        allowStoredDesktopAuth: false,
      }),
    ).toBe('/console');
    expect(readAuthReturnTo(storage)).toBe('/desktop-auth?code=KEEP-PENDING');
    expect(
      consumePostAuthDestination({
        location: { state: null },
        storage,
        fallback: '/console',
        allowStoredDesktopAuth: false,
      }),
    ).toBe('/console');
    expect(readAuthReturnTo(storage)).toBe('');

    saveAuthReturnTo(storage, '/desktop-auth/?code=KEEP-PENDING');
    expect(isDesktopAuthReturnTo('/desktop-auth/?code=KEEP-PENDING')).toBe(true);
    expect(
      consumePostAuthDestination({
        location: {
          state: {
            from: { pathname: '/desktop-auth/', search: '?code=KEEP-PENDING' },
          },
        },
        storage,
        fallback: '/console',
        allowStoredDesktopAuth: false,
      }),
    ).toBe('/desktop-auth/?code=KEEP-PENDING');
    expect(readAuthReturnTo(storage)).toBe('');

    // Self-referential /login and /login/ and /register/ never loop and are cleared on consume.
    saveAuthReturnTo(storage, '/login/');
    expect(
      consumePostAuthDestination({
        location: { state: { from: { pathname: '/register/' } } },
        storage,
        fallback: '/console',
      }),
    ).toBe('/console');
    expect(readAuthReturnTo(storage)).toBe('');
  });
});
