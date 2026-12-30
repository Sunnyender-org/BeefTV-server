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

test('enterpriseRequest surfaces Retry-After countdown and metadata on HTTP 429', async () => {
  const previous = {
    fetch: globalThis.fetch,
    localStorage: globalThis.localStorage,
    sessionStorage: globalThis.sessionStorage,
    window: globalThis.window,
  };
  globalThis.localStorage = { getItem: () => null, removeItem: () => {} };
  const session = new Map();
  globalThis.sessionStorage = {
    getItem: (key) => session.get(key) || null,
    setItem: (key, value) => session.set(key, String(value)),
    removeItem: (key) => session.delete(key),
  };
  globalThis.window = {
    location: {
      assign: () => {},
      pathname: '/login',
      search: '',
      hash: '',
    },
    sessionStorage: globalThis.sessionStorage,
  };
  globalThis.fetch = async (path) => {
    if (path === '/api/status') {
      return new Response(
        JSON.stringify({
          success: true,
          data: {
            site_context: { market: 'enterprise', site_variant: 'beeftv' },
            quota_per_unit: 500000,
          },
        }),
      );
    }
    if (path === '/rate-limited-min') {
      return new Response('', {
        status: 429,
        headers: { 'Retry-After': '540' },
      });
    }
    if (path === '/rate-limited-sec') {
      return new Response('', {
        status: 429,
        headers: { 'Retry-After': '45' },
      });
    }
    if (path === '/rate-limited-no-header') {
      return new Response('', { status: 429 });
    }
    return new Response(JSON.stringify({ success: true, data: {} }));
  };
  try {
    const { enterpriseRequest, resetEnterpriseSiteCheck } = await import(
      './enterprise-api.js'
    );
    resetEnterpriseSiteCheck();

    let err = null;
    try {
      await enterpriseRequest('/rate-limited-min', { method: 'POST' });
    } catch (caught) {
      err = caught;
    }
    expect(err?.status).toBe(429);
    expect(err?.retryAfter).toBe('540');
    expect(err?.message).toBe('操作过于频繁，请在 9 分钟后重试。');

    err = null;
    try {
      await enterpriseRequest('/rate-limited-sec', { method: 'POST' });
    } catch (caught) {
      err = caught;
    }
    expect(err?.status).toBe(429);
    expect(err?.retryAfter).toBe('45');
    expect(err?.message).toBe('操作过于频繁，请在 45 秒后重试。');

    err = null;
    try {
      await enterpriseRequest('/rate-limited-no-header', { method: 'POST' });
    } catch (caught) {
      err = caught;
    }
    expect(err?.status).toBe(429);
    expect(err?.retryAfter).toBeUndefined();
    expect(err?.message).toBe('操作过于频繁，请稍后再试。');
  } finally {
    Object.assign(globalThis, previous);
  }
});

test('verifyEnterpriseBackend and enterpriseRequest guard HTML 502/504/200 responses without poisoning retry', async () => {
  const previous = {
    fetch: globalThis.fetch,
    localStorage: globalThis.localStorage,
    sessionStorage: globalThis.sessionStorage,
    window: globalThis.window,
  };
  globalThis.localStorage = { getItem: () => '{"id":9}', removeItem: () => {} };
  const session = new Map();
  globalThis.sessionStorage = {
    getItem: (key) => session.get(key) || null,
    setItem: (key, value) => session.set(key, String(value)),
    removeItem: (key) => session.delete(key),
  };
  globalThis.window = {
    location: {
      origin: 'https://beeftv.app',
      hostname: 'beeftv.app',
      assign: () => {},
      pathname: '/console/topup',
      search: '',
      hash: '',
    },
    sessionStorage: globalThis.sessionStorage,
  };

  let statusMode = 'html502';
  let statusCalls = 0;
  let infoMode = 'html502';
  let usageMode = 'html502';

  globalThis.fetch = async (path) => {
    if (path === '/api/status') {
      statusCalls += 1;
      if (statusMode === 'html502') {
        return new Response(
          '<!doctype html><html><head><title>502 Bad Gateway</title></head><body><h1>502 Bad Gateway</h1></body></html>',
          { status: 502, headers: { 'Content-Type': 'text/html; charset=utf-8' } },
        );
      }
      if (statusMode === 'html200') {
        return new Response(
          '<!doctype html><html><body><div id="root"></div></body></html>',
          { status: 200, headers: { 'Content-Type': 'text/html; charset=utf-8' } },
        );
      }
      return Response.json({
        success: true,
        data: {
          site_context: { market: 'enterprise', site_variant: 'beeftv' },
          quota_per_unit: 500000,
        },
      });
    }
    if (path === '/api/user/topup/info') {
      if (infoMode === 'html502') {
        return new Response('<html><body>502 Bad Gateway</body></html>', {
          status: 502,
          headers: { 'Content-Type': 'text/html' },
        });
      }
      if (infoMode === 'html504') {
        return new Response('<html><body>504 Gateway Time-out</body></html>', {
          status: 504,
          headers: { 'Content-Type': 'text/html' },
        });
      }
      if (infoMode === 'html200') {
        return new Response('<!doctype html><html><body>fallback</body></html>', {
          status: 200,
          headers: { 'Content-Type': 'text/html; charset=utf-8' },
        });
      }
      if (infoMode === 'nullJson') {
        return new Response('null', {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        });
      }
      return Response.json({
        success: true,
        data: { enable_online_topup: true, pay_methods: [{ type: 'wxpay', name: '微信支付' }] },
      });
    }
    if (path.startsWith('/api/usage/self')) {
      if (usageMode === 'html502') {
        return new Response('<html>502 Bad Gateway</html>', {
          status: 502,
          headers: { 'Content-Type': 'text/html' },
        });
      }
      return Response.json({ currency: 'CNY', items: [] });
    }
    return Response.json({ success: true, data: {} });
  };

  try {
    const {
      enterpriseRequest,
      parseJsonResponse,
      resetEnterpriseSiteCheck,
      verifyEnterpriseBackend,
    } = await import('./enterprise-api.js');
    const { API } = await import('./Overseas/runtime.js');
    resetEnterpriseSiteCheck();

    // 1. /api/status returns 502 HTML -> friendly error with HTTP 502, zero Unexpected token '<'
    let caught = null;
    try {
      await verifyEnterpriseBackend();
    } catch (err) {
      caught = err;
    }
    expect(caught?.status).toBe(502);
    expect(caught?.message).toBe('服务暂时不可用（HTTP 502），请稍后重试。');
    expect(caught?.message).not.toContain('Unexpected token');
    expect(caught?.message).not.toContain('<');

    // 2. /api/status returns 200 text/html (SPA fallback) -> friendly error with status 200, still not poisoned
    statusMode = 'html200';
    caught = null;
    try {
      await enterpriseRequest('/api/user/topup/info');
    } catch (err) {
      caught = err;
    }
    expect(statusCalls).toBe(2);
    expect(caught?.status).toBe(200);
    expect(caught?.message).toBe('服务响应异常，请稍后重试。');
    expect(caught?.message).not.toContain('Unexpected token');
    expect(caught?.message).not.toContain('<');

    // 3. /api/status recovers on retry -> subsequent requests succeed against /api/status
    statusMode = 'ok';
    caught = null;
    try {
      await enterpriseRequest('/api/user/topup/info');
    } catch (err) {
      caught = err;
    }
    expect(statusCalls).toBe(3);
    expect(caught?.status).toBe(502);
    expect(caught?.message).toBe('服务暂时不可用（HTTP 502），请稍后重试。');

    // 4. Wallet info 504 HTML
    infoMode = 'html504';
    caught = null;
    try {
      await enterpriseRequest('/api/user/topup/info');
    } catch (err) {
      caught = err;
    }
    expect(caught?.status).toBe(504);
    expect(caught?.message).toBe('服务暂时不可用（HTTP 504），请稍后重试。');

    // 5. Wallet info 200 text/html
    infoMode = 'html200';
    caught = null;
    try {
      await enterpriseRequest('/api/user/topup/info');
    } catch (err) {
      caught = err;
    }
    expect(caught?.status).toBe(200);
    expect(caught?.message).toBe('服务响应异常，请稍后重试。');

    // 6. Wallet info JSON null -> rejected cleanly instead of TypeError
    infoMode = 'nullJson';
    caught = null;
    try {
      await enterpriseRequest('/api/user/topup/info');
    } catch (err) {
      caught = err;
    }
    expect(caught?.status).toBe(200);
    expect(caught?.message).toBe('服务响应异常，请稍后重试。');

    // 7. Wallet info recovers cleanly
    infoMode = 'ok';
    const info = await enterpriseRequest('/api/user/topup/info');
    expect(info.enable_online_topup).toBe(true);
    expect(statusCalls).toBe(3);

    // 8. runtime.js /api/usage/self HTML 502 -> friendly error without Unexpected token '<'
    caught = null;
    try {
      await API.get('/api/usage/self?p=1', { forceRefresh: true });
    } catch (err) {
      caught = err;
    }
    expect(caught?.status).toBe(502);
    expect(caught?.message).toBe('服务暂时不可用（HTTP 502），请稍后重试。');
    expect(caught?.message).not.toContain('Unexpected token');

    // 9. parseJsonResponse guards text/plain proxy 503 messages directly
    caught = null;
    try {
      await parseJsonResponse(
        new Response('服务暂时无法连接，请稍后重试。', {
          status: 503,
          headers: { 'Content-Type': 'text/plain; charset=utf-8' },
        }),
      );
    } catch (err) {
      caught = err;
    }
    expect(caught?.status).toBe(503);
    expect(caught?.message).toBe('服务暂时不可用（HTTP 503），请稍后重试。');
  } finally {
    const { resetEnterpriseSiteCheck } = await import('./enterprise-api.js');
    resetEnterpriseSiteCheck();
    Object.assign(globalThis, previous);
  }
});

test('verifyEnterpriseBackend accepts global BeefTV site_context on beeftv.ai hosts', async () => {
  const previous = {
    fetch: globalThis.fetch,
    sessionStorage: globalThis.sessionStorage,
    window: globalThis.window,
  };
  const session = new Map();
  globalThis.sessionStorage = {
    getItem: (key) => session.get(key) || null,
    setItem: (key, value) => session.set(key, String(value)),
    removeItem: (key) => session.delete(key),
  };
  globalThis.window = {
    location: { hostname: 'beeftv.ai', pathname: '/register', search: '', hash: '' },
    sessionStorage: globalThis.sessionStorage,
  };
  globalThis.fetch = async () =>
    new Response(
      JSON.stringify({
        success: true,
        data: {
          site_context: { brand: 'beeftv', market: 'global', site_variant: 'global' },
          quota_per_unit: 500000,
        },
      }),
      { status: 200, headers: { 'Content-Type': 'application/json' } },
    );
  try {
    const { resetEnterpriseSiteCheck, verifyEnterpriseBackend } =
      await import('./enterprise-api.js');
    resetEnterpriseSiteCheck();
    const data = await verifyEnterpriseBackend();
    expect(data.site_context.market).toBe('global');
    expect(data.site_context.brand).toBe('beeftv');
  } finally {
    const { resetEnterpriseSiteCheck } = await import('./enterprise-api.js');
    resetEnterpriseSiteCheck();
    Object.assign(globalThis, previous);
  }
});
