import { test, expect } from 'bun:test';
test('enterprise transport shares status validation, reads current cached identity and fails closed', async () => {
  const previous = {
    fetch: globalThis.fetch,
    localStorage: globalThis.localStorage,
    sessionStorage: globalThis.sessionStorage,
    window: globalThis.window,
  };
  const cached = new Map([['user', '{"id":7}']]);
  globalThis.localStorage = {
    getItem: (key) => cached.get(key) || null,
    removeItem: (key) => cached.delete(key),
  };
  const session = new Map();
  globalThis.sessionStorage = {
    getItem: (key) => session.get(key) || null,
    setItem: (key, value) => session.set(key, String(value)),
    removeItem: (key) => session.delete(key),
  };
  const redirects = [];
  globalThis.window = {
    location: {
      assign: (path) => redirects.push(path),
      pathname: '/console',
      search: '',
      hash: '',
    },
    sessionStorage: globalThis.sessionStorage,
  };
  let market = 'domestic';
  let variant = 'enterprise';
  const calls = [];
  globalThis.fetch = async (path, options) => {
    calls.push({ path, options });
    if (path === '/api/user/amount')
      return new Response(JSON.stringify({ message: 'success', data: '5.00' }));
    if (path === '/expired')
      return new Response(
        JSON.stringify({ success: false, message: 'expired' }),
        { status: 401 },
      );
    return new Response(
      JSON.stringify({
        success: true,
        data:
          path === '/api/status'
            ? { site_context: { market, site_variant: variant }, quota_per_unit: 500000 }
            : { ok: true },
      }),
    );
  };
  try {
    const { enterpriseRequest, enterpriseFetch, verifyEnterpriseBackend } =
      await import('./enterprise-api.js');
    await expect(enterpriseRequest('/api/token/')).rejects.toThrow(
      'BeefTV 服务尚未就绪',
    );
    expect(calls.map((x) => x.path)).toEqual(['/api/status']);
    market = 'enterprise';
    await expect(enterpriseRequest('/api/user/self')).rejects.toThrow('BeefTV 服务尚未就绪');
    variant = 'beeftv';
    calls.length = 0;
    await Promise.all([
      verifyEnterpriseBackend(),
      enterpriseRequest('/api/token/'),
      enterpriseRequest('/api/user/self'),
    ]);
    expect(calls.filter((x) => x.path === '/api/status')).toHaveLength(1);
    expect(
      calls.find((x) => x.path === '/api/token/').options.headers[
        'New-Api-User'
      ],
    ).toBe(7);
    cached.set('user', '{"id":8}');
    await enterpriseRequest('/api/user/self');
    expect(calls.at(-1).options.headers['New-Api-User']).toBe(8);
    expect(calls.at(-1).options.credentials).toBe('same-origin');
    const quote = await enterpriseFetch('/api/user/amount', {
      method: 'POST',
      body: JSON.stringify({ amount: 5 }),
    });
    expect(await quote.json()).toEqual({ message: 'success', data: '5.00' });
    expect(calls.at(-1).options.headers['New-Api-User']).toBe(8);
    expect(calls.at(-1).options.body).toBe('{"amount":5}');
    expect(calls.filter((x) => x.path === '/api/status')).toHaveLength(1);
    await expect(enterpriseRequest('/expired')).rejects.toThrow('expired');
    expect(cached.has('user')).toBe(false);
    expect(redirects).toEqual(['/login?expired=true']);
    cached.set('user', '{"id":8}');
    expect((await enterpriseFetch('/expired')).status).toBe(401);
    expect(cached.has('user')).toBe(false);
    expect(redirects).toEqual(['/login?expired=true', '/login?expired=true']);
    expect(session.get('post_login_redirect')).toBeUndefined();
    cached.set('user', '{"id":8}');
    globalThis.window.location.pathname = '/desktop-auth';
    globalThis.window.location.search = '?code=TV01-CODE';
    expect((await enterpriseFetch('/expired')).status).toBe(401);
    expect(session.get('post_login_redirect')).toBe(
      '/desktop-auth?code=TV01-CODE',
    );
    cached.clear();
    await enterpriseRequest('/api/user/self');
    expect(calls.at(-1).options.headers['New-Api-User']).toBeUndefined();
    cached.set('user', '{"id":8}');
    const kept = await enterpriseFetch('/expired', {
      expireOnUnauthorized: false,
    });
    expect(kept.status).toBe(401);
    expect(cached.get('user')).toBe('{"id":8}');
    expect(redirects.at(-1)).toBe('/login?expired=true');
  } finally {
    Object.assign(globalThis, previous);
  }
});
