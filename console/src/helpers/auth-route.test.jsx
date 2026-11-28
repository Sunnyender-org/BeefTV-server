import React, { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { test, expect, mock } from 'bun:test';
import { JSDOM } from 'jsdom';
import { UserContext } from '../context/User';

mock.module('./history', () => ({ history: { location: { pathname: '/' } } }));
const { PrivateRoute, AdminRoute, RootRoute, AuthRedirect } = await import('./auth');
const { resolvePostAuthDestination } = await import('./auth-return-to');

async function renderEntry(initialEntry, setup) {
  const dom = new JSDOM('<div id="root"></div>', {
    url: 'https://beeftv.app/login',
  });
  const keys = [
    'window',
    'document',
    'localStorage',
    'sessionStorage',
    'IS_REACT_ACT_ENVIRONMENT',
  ];
  const previous = Object.fromEntries(
    keys.map((key) => [key, globalThis[key]]),
  );
  Object.assign(globalThis, {
    window: dom.window,
    document: dom.window.document,
    localStorage: dom.window.localStorage,
    sessionStorage: dom.window.sessionStorage,
    IS_REACT_ACT_ENVIRONMENT: true,
  });
  const dispatched = [];
  setup?.(dom.window);
  const root = createRoot(dom.window.document.querySelector('#root'));
  try {
    await act(async () => {
      root.render(
        <UserContext.Provider value={[{ user: null }, (a) => dispatched.push(a)]}>
          <MemoryRouter initialEntries={[initialEntry]}>
            <Routes>
              <Route
                path='/login'
                element={
                  <AuthRedirect fallback='/console'>
                    <p>login-form</p>
                  </AuthRedirect>
                }
              />
              <Route
                path='/register'
                element={
                  <AuthRedirect fallback='/console'>
                    <p>register-form</p>
                  </AuthRedirect>
                }
              />
              <Route
                path='/console/topup'
                element={
                  <PrivateRoute>
                    <p>topup-page</p>
                  </PrivateRoute>
                }
              />
              <Route
                path='/console/channel'
                element={
                  <AdminRoute>
                    <p>channel-admin-page</p>
                  </AdminRoute>
                }
              />
              <Route
                path='/console/setting'
                element={
                  <RootRoute>
                    <p>root-setting-page</p>
                  </RootRoute>
                }
              />
              <Route path='/console' element={<p>console-overview</p>} />
              <Route path='/desktop-auth' element={<p>desktop-consent</p>} />
            </Routes>
          </MemoryRouter>
        </UserContext.Provider>,
      );
    });
    return {
      text: dom.window.document.body.textContent || '',
      savedReturnTo: dom.window.sessionStorage.getItem('post_login_redirect'),
      cachedUser: dom.window.localStorage.getItem('user'),
      dispatched,
    };
  } finally {
    await act(async () => root.unmount());
    Object.assign(globalThis, previous);
    dom.window.close();
  }
}

test('AuthRedirect and PrivateRoute keep signed-in users out of login and recover cookie-backed sessions', async () => {
  for (const raw of [null, '{}', 'null', '{']) {
    const res = await renderEntry('/login', (win) => {
      if (raw !== null) win.localStorage.setItem('user', raw);
    });
    expect(res.text).toContain('login-form');
  }

  const signedInConsole = await renderEntry('/login', (win) => {
    win.localStorage.setItem('user', JSON.stringify({ id: 7 }));
  });
  expect(signedInConsole.text).toContain('console-overview');

  const signedInRegister = await renderEntry('/register', (win) => {
    win.localStorage.setItem('user', JSON.stringify({ id: 7 }));
  });
  expect(signedInRegister.text).toContain('console-overview');

  // Signed-in users pressing Back onto /login?expired=true must return to /console,
  // while genuinely expired sessions (cached user cleared) render the login form.
  const signedInBackToExpired = await renderEntry('/login?expired=true', (win) => {
    win.localStorage.setItem('user', JSON.stringify({ id: 7 }));
  });
  expect(signedInBackToExpired.text).toContain('console-overview');

  const expiredLoggedOut = await renderEntry('/login?expired=true');
  expect(expiredLoggedOut.text).toContain('login-form');

  // Explicit desktop-auth navigation via location.state.from forwards to desktop-auth,
  // while stale stored desktop-auth codes do not hijack passive /login visits and are purged.
  const staleDesktopStored = await renderEntry('/login', (win) => {
    win.localStorage.setItem('user', JSON.stringify({ id: 7 }));
    win.sessionStorage.setItem('post_login_redirect', '/desktop-auth?code=USED');
  });
  expect(staleDesktopStored.text).toContain('console-overview');
  expect(staleDesktopStored.savedReturnTo).toBeNull();

  const explicitDesktopFrom = await renderEntry(
    {
      pathname: '/login',
      state: { from: { pathname: '/desktop-auth', search: '?code=TV01-CODE' } },
    },
    (win) => {
      win.localStorage.setItem('user', JSON.stringify({ id: 7 }));
      win.sessionStorage.setItem(
        'post_login_redirect',
        '/desktop-auth?code=TV01-CODE',
      );
    },
  );
  expect(explicitDesktopFrom.text).toContain('desktop-consent');
  expect(explicitDesktopFrom.savedReturnTo).toBeNull();

  // Stored non-one-time console route is restored and consumed once.
  const storedConsoleRoute = await renderEntry('/login', (win) => {
    win.localStorage.setItem('user', JSON.stringify({ id: 7 }));
    win.sessionStorage.setItem('post_login_redirect', '/console/topup');
  });
  expect(storedConsoleRoute.text).toContain('topup-page');
  expect(storedConsoleRoute.savedReturnTo).toBeNull();

  // Cookie-session recovery when localStorage.user is missing:
  const recoveredFromLogin = await renderEntry('/login', (win) => {
    win.fetch = async (url) => {
      expect(url).toBe('/api/user/session');
      return {
        ok: true,
        json: async () => ({
          success: true,
          data: { id: 42, username: 'cookie_user', role: 1, status: 1 },
        }),
      };
    };
  });
  expect(recoveredFromLogin.text).toContain('console-overview');
  expect(JSON.parse(recoveredFromLogin.cachedUser).id).toBe(42);
  expect(recoveredFromLogin.dispatched).toEqual([
    {
      type: 'login',
      payload: { id: 42, username: 'cookie_user', role: 1, status: 1 },
    },
  ]);

  const recoveredPrivateRoute = await renderEntry('/console/topup', (win) => {
    win.fetch = async () => ({
      ok: true,
      json: async () => ({
        success: true,
        data: { id: 42, username: 'cookie_user', role: 1, status: 1 },
      }),
    });
  });
  expect(recoveredPrivateRoute.text).toContain('topup-page');
  expect(recoveredPrivateRoute.savedReturnTo).toBeNull();

  // Unauthenticated PrivateRoute saves destination and navigates to /login (only 1 session probe).
  let anonProbes = 0;
  const unauthPrivate = await renderEntry('/console/topup', (win) => {
    win.fetch = async () => {
      anonProbes += 1;
      return {
        ok: true,
        status: 200,
        json: async () => ({ success: true, data: null }),
      };
    };
  });
  expect(unauthPrivate.text).toContain('login-form');
  expect(unauthPrivate.savedReturnTo).toBe('/console/topup');
  expect(anonProbes).toBe(1);

  // Rolling deploy 404/503 on /login falls back to LoginForm so password/OAuth(intent=login) stay usable,
  // while PrivateRoute on /console renders retry guard instead of falsely expiring the session.
  const loginProbe404 = await renderEntry('/login', (win) => {
    win.fetch = async () => ({
      ok: false,
      status: 404,
      json: async () => ({}),
    });
  });
  expect(loginProbe404.text).toContain('login-form');

  const privateProbe503 = await renderEntry('/console/topup', (win) => {
    win.fetch = async () => ({
      ok: false,
      status: 503,
      json: async () => ({}),
    });
  });
  expect(privateProbe503.text).toContain('无法确认当前登录状态');
  expect(privateProbe503.text).not.toContain('login-form');
  expect(privateProbe503.savedReturnTo).toBe('/console/topup');

  expect(
    resolvePostAuthDestination({
      location: { state: { from: { pathname: '/register' } } },
      storage: { getItem: () => '/login' },
      fallback: '/console',
    }),
  ).toBe('/console');

  // AdminRoute and RootRoute recover cookie-backed sessions and redirect
  // insufficient roles straight to /console, and anonymous users to /login.
  const adminAllowed = await renderEntry('/console/channel', (win) => {
    win.localStorage.setItem('user', JSON.stringify({ id: 1, role: 10 }));
  });
  expect(adminAllowed.text).toContain('channel-admin-page');

  const adminRecovered = await renderEntry('/console/channel', (win) => {
    win.fetch = async () => ({
      ok: true,
      json: async () => ({
        success: true,
        data: { id: 1, username: 'root', role: 100, status: 1 },
      }),
    });
  });
  expect(adminRecovered.text).toContain('channel-admin-page');

  const nonAdminRedirected = await renderEntry('/console/channel', (win) => {
    win.localStorage.setItem('user', JSON.stringify({ id: 7, role: 1 }));
  });
  expect(nonAdminRedirected.text).toContain('console-overview');

  const nonRootRedirected = await renderEntry('/console/setting', (win) => {
    win.localStorage.setItem('user', JSON.stringify({ id: 2, role: 10 }));
  });
  expect(nonRootRedirected.text).toContain('console-overview');

  const rootRecovered = await renderEntry('/console/setting', (win) => {
    win.fetch = async () => ({
      ok: true,
      json: async () => ({
        success: true,
        data: { id: 1, username: 'root', role: 100, status: 1 },
      }),
    });
  });
  expect(rootRecovered.text).toContain('root-setting-page');

  const unauthAdmin = await renderEntry('/console/channel', (win) => {
    win.fetch = async () => ({
      ok: true,
      status: 200,
      json: async () => ({ success: true, data: null }),
    });
  });
  expect(unauthAdmin.text).toContain('login-form');
  expect(unauthAdmin.savedReturnTo).toBe('/console/channel');
});
