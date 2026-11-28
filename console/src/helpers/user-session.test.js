import { test, expect } from 'bun:test';
import { readAuthReturnTo } from './auth-return-to';
import {
  clearLocalSessionUser,
  clearServerSessionProbe,
  expireUserSession,
  performServerLogout,
  probeServerUserSession,
  readCachedUser,
} from './user-session';
test('cached user survives tabs and rejects absent or malformed identities', () => {
  const storage = (raw) => ({ getItem: () => raw });
  for (const raw of [
    null,
    'undefined',
    '{',
    '{}',
    'null',
    '{"id":0}',
    '{"id":-1}',
  ]) {
    expect(readCachedUser(storage(raw))).toBeNull();
  }
  expect(readCachedUser(storage('{"id":7,"username":"test"}'))).toEqual({
    id: 7,
    username: 'test',
  });
});

test('expired sessions clear cached identity before redirecting through the shared login entry', () => {
  const events = [];
  expireUserSession({
    storage: { removeItem: (key) => events.push(key) },
    session: {
      getItem: () => null,
      setItem: () => {},
      removeItem: () => {},
    },
    location: { pathname: '/console', search: '', hash: '' },
    redirect: (path) => events.push(path),
  });
  expect(events).toEqual(['user', '/login?expired=true']);
});

test('expired desktop-auth sessions keep the sanitized code return path', () => {
  const session = new Map();
  const storage = {
    getItem: (key) => session.get(key) || null,
    setItem: (key, value) => session.set(key, String(value)),
    removeItem: (key) => session.delete(key),
  };
  const events = [];
  expireUserSession({
    storage: { removeItem: (key) => events.push(key) },
    session: storage,
    location: {
      pathname: '/desktop-auth',
      search: '?code=TV01-CODE',
      hash: '',
    },
    redirect: (path) => events.push(path),
  });
  expect(events).toEqual(['user', '/login?expired=true']);
  expect(readAuthReturnTo(storage)).toBe('/desktop-auth?code=TV01-CODE');
});

test('expired cached sessions can clear identity without hiding the return path behind a redirect', () => {
  const session = new Map();
  const storage = {
    getItem: (key) => session.get(key) || null,
    setItem: (key, value) => session.set(key, String(value)),
    removeItem: (key) => session.delete(key),
  };
  const events = [];
  expireUserSession({
    storage: { removeItem: (key) => events.push(key) },
    session: storage,
    location: {
      pathname: '/desktop-auth',
      search: '?code=TV01-CODE',
      hash: '',
    },
    redirect: (path) => events.push(path),
    skipRedirect: true,
  });
  expect(events).toEqual(['user']);
  expect(readAuthReturnTo(storage)).toBe('/desktop-auth?code=TV01-CODE');
});

test('expired console sessions do not rewrite a stored desktop-auth return', () => {
  const session = new Map([['post_login_redirect', '/desktop-auth?code=KEEP']]);
  const storage = {
    getItem: (key) => session.get(key) || null,
    setItem: (key, value) => session.set(key, String(value)),
    removeItem: (key) => session.delete(key),
  };
  expireUserSession({
    storage: { removeItem: () => {} },
    session: storage,
    location: { pathname: '/console', search: '', hash: '' },
    redirect: () => {},
  });
  expect(readAuthReturnTo(storage)).toBe('/desktop-auth?code=KEEP');
});

test('probeServerUserSession deduplicates concurrent probes, fences in-flight logouts, and distinguishes errors from anonymous', async () => {
  const store = new Map();
  const storage = {
    getItem: (key) => (store.has(key) ? store.get(key) : null),
    setItem: (key, val) => store.set(key, String(val)),
    removeItem: (key) => store.delete(key),
  };
  let calls = 0;
  const win = {
    fetch: async () => {
      calls += 1;
      await new Promise((r) => setTimeout(r, 10));
      return {
        ok: true,
        status: 200,
        json: async () => ({
          success: true,
          data: { id: 88, username: 'cookie_user', role: 1, status: 1 },
        }),
      };
    },
  };

  const [first, second] = await Promise.all([
    probeServerUserSession({ win, storage }),
    probeServerUserSession({ win, storage }),
  ]);
  expect(calls).toBe(1);
  expect(first).toEqual({
    status: 'authenticated',
    user: { id: 88, username: 'cookie_user', role: 1, status: 1 },
  });
  expect(second).toEqual(first);
  expect(readCachedUser(storage, win)?.id).toBe(88);

  // Anonymous probe caches briefly; transient 500/429 and timeout return status='error' without marking anonymous.
  clearLocalSessionUser({ storage, win, markAnonymous: false });
  let errCalls = 0;
  const flakyWin = {
    fetch: async () => {
      errCalls += 1;
      if (errCalls === 1) {
        return { ok: false, status: 503, json: async () => ({}) };
      }
      return {
        ok: true,
        status: 200,
        json: async () => ({ success: true, data: null }),
      };
    },
  };
  expect(await probeServerUserSession({ win: flakyWin, storage })).toEqual({
    status: 'error',
    user: null,
  });
  // Next call retries immediately because 503 was not marked anonymous:
  expect(await probeServerUserSession({ win: flakyWin, storage })).toEqual({
    status: 'anonymous',
    user: null,
  });
  expect(await probeServerUserSession({ win: flakyWin, storage })).toEqual({
    status: 'anonymous',
    user: null,
  });
  expect(errCalls).toBe(2);
  clearServerSessionProbe(flakyWin);
  expect(await probeServerUserSession({ win: flakyWin, storage })).toEqual({
    status: 'anonymous',
    user: null,
  });
  expect(errCalls).toBe(3);

  // Bounded timeout aborts hung requests cleanly:
  const hungWin = {
    fetch: (_url, init) =>
      new Promise((_resolve, reject) => {
        init?.signal?.addEventListener('abort', () =>
          reject(new Error('Aborted')),
        );
      }),
  };
  expect(
    await probeServerUserSession({ win: hungWin, storage, timeoutMs: 25 }),
  ).toEqual({
    status: 'error',
    user: null,
  });

  // In-flight logout fences late responses so user is never written back after logout:
  let resolveInflight;
  const raceWin = {
    fetch: () =>
      new Promise((resolve) => {
        resolveInflight = resolve;
      }),
  };
  const pending = probeServerUserSession({ win: raceWin, storage });
  clearLocalSessionUser({ storage, win: raceWin, markAnonymous: true });
  resolveInflight({
    ok: true,
    status: 200,
    json: async () => ({
      success: true,
      data: { id: 99, username: 'stale_user', role: 1, status: 1 },
    }),
  });
  expect(await pending).toEqual({ status: 'anonymous', user: null });
  expect(store.get('user')).toBeUndefined();

  // Malformed 200 (non-null non-user data) returns status='error' without marking anonymous:
  let malformedCalls = 0;
  const malformedWin = {
    fetch: async () => {
      malformedCalls += 1;
      return {
        ok: true,
        status: 200,
        json: async () => ({ success: true, data: { items: [] } }),
      };
    },
  };
  expect(await probeServerUserSession({ win: malformedWin, storage })).toEqual({
    status: 'error',
    user: null,
  });
  expect(await probeServerUserSession({ win: malformedWin, storage })).toEqual({
    status: 'error',
    user: null,
  });
  expect(malformedCalls).toBe(2);
});

test('performServerLogout clears local identity only on explicit success===true', async () => {
  const store = new Map([['user', '{"id":7,"username":"ada"}']]);
  const storage = {
    getItem: (key) => (store.has(key) ? store.get(key) : null),
    setItem: (key, val) => store.set(key, String(val)),
    removeItem: (key) => store.delete(key),
  };
  const win = {};
  const errors = [];
  let loggedOut = 0;

  for (const requestLogout of [
    async () => ({ data: { success: false, message: 'busy' } }),
    async () => ({ data: {} }),
    async () => {
      throw new Error('network down');
    },
  ]) {
    const ok = await performServerLogout({
      requestLogout,
      storage,
      win,
      onLoggedOut: () => {
        loggedOut += 1;
      },
      onError: (msg) => errors.push(msg),
    });
    expect(ok).toBe(false);
    expect(loggedOut).toBe(0);
    expect(readCachedUser(storage, win)?.id).toBe(7);
  }
  expect(errors).toEqual(['busy', '退出登录失败，请重试', 'network down']);

  const ok = await performServerLogout({
    requestLogout: async () => ({ data: { success: true } }),
    storage,
    win,
    onLoggedOut: () => {
      loggedOut += 1;
    },
    onError: (msg) => errors.push(msg),
  });
  expect(ok).toBe(true);
  expect(loggedOut).toBe(1);
  expect(readCachedUser(storage, win)).toBeNull();
});
