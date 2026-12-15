import React, { act } from 'react';
import { describe, expect, it, mock } from 'bun:test';
import { createRoot } from 'react-dom/client';
import { renderToStaticMarkup } from 'react-dom/server';
import { MemoryRouter } from 'react-router-dom';
import { JSDOM } from 'jsdom';
import { UserContext } from '../../context/User';

mock.module('react-i18next', () => ({
  useTranslation: () => ({ t: (value) => value }),
}));

const storage = new Map();
globalThis.localStorage = {
  getItem: (key) => (storage.has(key) ? storage.get(key) : null),
  setItem: (key, value) => storage.set(key, String(value)),
  removeItem: (key) => storage.delete(key),
};

const { resetEnterpriseSiteCheck } = await import('./enterprise-api.js');
const {
  EnterpriseWebConsentBody,
  buildWebOAuthCallbackURL,
  default: EnterpriseWebAuth,
} = await import('./EnterpriseWebAuth.jsx');

const t = (value) => value;
const validChallenge = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopq';
const validQuery = `?client_id=beeftv-web&redirect_uri=${encodeURIComponent('http://127.0.0.1:15175/api/web-auth/callback')}&code_challenge=${validChallenge}&code_challenge_method=S256&state=st-123`;

describe('EnterpriseWebAuth', () => {
  it('renders login/register guidance for unauthenticated web oauth requests', () => {
    storage.clear();
    const html = renderToStaticMarkup(
      <MemoryRouter initialEntries={[`/oauth/web/authorize${validQuery}`]}>
        <EnterpriseWebAuth />
      </MemoryRouter>,
    );
    expect(html).toContain('先登录 BeefTV');
    expect(html).toContain('href="/login"');
    expect(html).toContain('href="/register"');
    expect(html).toContain('BeefTV 网页工作台。');
    expect(html).not.toContain('连接桌面端，开始图片与视频创作');
    expect(html).not.toContain('授权登录 BeefTV 网页版');
  });

  it('rejects invalid PKCE or client params immediately', () => {
    storage.clear();
    const html = renderToStaticMarkup(
      <MemoryRouter initialEntries={['/oauth/web/authorize?client_id=other&redirect_uri=https://evil.example/cb']}>
        <EnterpriseWebAuth />
      </MemoryRouter>,
    );
    expect(html).toContain('授权请求无效');
    expect(html).toContain('无效的应用标识');
    expect(html).not.toContain('授权登录 BeefTV 网页版');
  });

  it('renders upgrade CTA and confirm body correctly', () => {
    const confirmHtml = renderToStaticMarkup(
      <EnterpriseWebConsentBody
        status='confirm'
        redirectHost='web.beeftv.cn'
        account={{ display_name: 'Ada', email: 'ada@example.com' }}
        t={t}
      />,
    );
    expect(confirmHtml).toContain('授权登录 BeefTV 网页版');
    expect(confirmHtml).toContain('ada@example.com');
    expect(confirmHtml).toContain('BeefTV 网页版 · web.beeftv.cn');

    const upgradeHtml = renderToStaticMarkup(
      <MemoryRouter>
        <EnterpriseWebConsentBody
          status='upgrade'
          account={{ display_name: 'FreeUser', email: 'free@example.com' }}
          eligiblePlans={[
            { code: 'pro', name: 'Pro 个人版', monthly_price_fen: 2900, storage_limit_bytes: 50 * 1024 ** 3, monthly_cloud_export_minutes: 60 },
            { code: 'studio', name: 'Studio 团队版', monthly_price_fen: 29900, storage_limit_bytes: 200 * 1024 ** 3, monthly_cloud_export_minutes: 300 },
          ]}
          t={t}
        />
      </MemoryRouter>,
    );
    expect(upgradeHtml).toContain('前往升级 Pro / Studio 云空间');
    expect(upgradeHtml).toContain('Pro 个人版');
    expect(upgradeHtml).toContain('Studio 团队版');
    expect(upgradeHtml).toContain('/console/cloud-space');
    expect(upgradeHtml).not.toContain('授权登录 BeefTV 网页版');
  });

  it('builds safe OAuth callback URL preserving code and state', () => {
    expect(
      buildWebOAuthCallbackURL({
        redirect_uri: 'http://127.0.0.1:15175/api/web-auth/callback',
        code: 'code_abc',
        state: 'state_xyz',
      }),
    ).toBe('http://127.0.0.1:15175/api/web-auth/callback?code=code_abc&state=state_xyz');
  });

  it('approves Pro users and redirects, or switches Free users to upgrade CTA on 403', async () => {
    const dom = new JSDOM('<div id="root"></div>', {
      url: `http://127.0.0.1:18310/oauth/web/authorize${validQuery}`,
    });
    const keys = [
      'window',
      'document',
      'localStorage',
      'sessionStorage',
      'fetch',
      'IS_REACT_ACT_ENVIRONMENT',
    ];
    const previous = Object.fromEntries(keys.map((key) => [key, globalThis[key]]));

    let authorizeStatus = 200;
    const redirected = [];
    const mockFetch = async (url) => {
      if (String(url).startsWith('/api/status')) {
        return {
          ok: true,
          status: 200,
          json: async () => ({
            success: true,
            data: { site_context: { market: 'enterprise', site_variant: 'beeftv' } },
          }),
        };
      }
      if (String(url).startsWith('/api/user/session') || String(url).startsWith('/api/user/self')) {
        return {
          ok: true,
          status: 200,
          json: async () => ({
            success: true,
            data: { id: 101, username: 'pro_user', display_name: 'Pro User' },
          }),
        };
      }
      if (String(url) === '/api/oauth/web/authorize') {
        if (authorizeStatus === 403) {
          return {
            ok: false,
            status: 403,
            json: async () => ({
              success: false,
              code: 'web_membership_required',
              message: '网页版仅对 Pro 个人版或 Studio 团队版会员开放',
            }),
          };
        }
        return {
          ok: true,
          status: 200,
          json: async () => ({
            code: 'auth_code_123',
            state: 'st-123',
            redirect_uri: 'http://127.0.0.1:15175/api/web-auth/callback',
            expires_in: 120,
          }),
        };
      }
      if (String(url).startsWith('/api/beeftv/membership')) {
        return {
          ok: true,
          status: 200,
          json: async () => ({
            success: true,
            data: {
              plans: [
                { code: 'free', name: 'Free 免费版', monthly_price_fen: 0, storage_limit_bytes: 1024 ** 3, monthly_cloud_export_minutes: 0, web_access_enabled: false, enabled: true },
                { code: 'pro', name: 'Pro 个人版', monthly_price_fen: 2900, storage_limit_bytes: 50 * 1024 ** 3, monthly_cloud_export_minutes: 60, web_access_enabled: true, enabled: true },
                { code: 'studio', name: 'Studio 团队版', monthly_price_fen: 29900, storage_limit_bytes: 200 * 1024 ** 3, monthly_cloud_export_minutes: 300, web_access_enabled: true, enabled: true },
              ],
            },
          }),
        };
      }
      throw new Error(`unexpected fetch: ${url}`);
    };

    let root;
    try {
      dom.window.fetch = mockFetch;
      globalThis.window = dom.window;
      globalThis.document = dom.window.document;
      globalThis.localStorage = dom.window.localStorage;
      globalThis.sessionStorage = dom.window.sessionStorage;
      globalThis.fetch = mockFetch;
      globalThis.IS_REACT_ACT_ENVIRONMENT = true;
      resetEnterpriseSiteCheck();

      root = createRoot(dom.window.document.getElementById('root'));
      await act(async () => {
        root.render(
          <UserContext.Provider value={[{ user: null }, () => {}]}>
            <MemoryRouter initialEntries={[`/oauth/web/authorize${validQuery}`]}>
              <EnterpriseWebAuth redirectTo={(target) => redirected.push(target)} />
            </MemoryRouter>
          </UserContext.Provider>,
        );
      });
      await act(async () => {
        await new Promise((r) => setTimeout(r, 20));
      });

      const findApproveButton = () =>
        Array.from(dom.window.document.querySelectorAll('button')).find((b) =>
          b.textContent.includes('授权登录 BeefTV 网页版'),
        );
      expect(Boolean(findApproveButton())).toBe(true);

      await act(async () => {
        findApproveButton().click();
        await new Promise((r) => setTimeout(r, 30));
      });
      expect(redirected).toEqual([
        'http://127.0.0.1:15175/api/web-auth/callback?code=auth_code_123&state=st-123',
      ]);

      authorizeStatus = 403;
      await act(async () => {
        findApproveButton().click();
        await new Promise((r) => setTimeout(r, 30));
      });
      expect(dom.window.document.body.textContent).toContain('前往升级 Pro / Studio 云空间');
      expect(dom.window.document.body.textContent).toContain('Pro 个人版');
    } finally {
      if (root) {
        await act(async () => {
          root.unmount();
        });
      }
      for (const key of keys) {
        if (previous[key] === undefined) delete globalThis[key];
        else globalThis[key] = previous[key];
      }
      resetEnterpriseSiteCheck();
      dom.window.close();
    }
  });

  it('renders explicit empty state without hardcoded plans when admin disables web access on all plans', async () => {
    const dom = new JSDOM('<div id="root"></div>', {
      url: `http://127.0.0.1:18310/oauth/web/authorize${validQuery}`,
    });
    const keys = ['window', 'document', 'localStorage', 'sessionStorage', 'fetch', 'IS_REACT_ACT_ENVIRONMENT'];
    const previous = Object.fromEntries(keys.map((k) => [k, globalThis[k]]));

    const mockFetch = async (url) => {
      if (String(url).startsWith('/api/status')) {
        return {
          ok: true,
          status: 200,
          json: async () => ({
            success: true,
            data: { site_context: { market: 'enterprise', site_variant: 'beeftv' } },
          }),
        };
      }
      if (String(url).startsWith('/api/user/session') || String(url).startsWith('/api/user/self')) {
        return { ok: true, status: 200, json: async () => ({ success: true, data: { id: 1, username: 'free_user', role: 1 } }) };
      }
      if (String(url).startsWith('/api/oauth/web/authorize')) {
        return {
          ok: false,
          status: 403,
          json: async () => ({ success: false, code: 'web_membership_required', message: '暂未开通网页版' }),
        };
      }
      if (String(url).startsWith('/api/beeftv/membership')) {
        return {
          ok: true,
          status: 200,
          json: async () => ({
            success: true,
            data: {
              plans: [
                { code: 'pro', name: 'Pro 个人版', monthly_price_fen: 2900, storage_limit_bytes: 50 * 1024 ** 3, monthly_cloud_export_minutes: 60, web_access_enabled: false, enabled: true },
                { code: 'studio', name: 'Studio 团队版', monthly_price_fen: 29900, storage_limit_bytes: 200 * 1024 ** 3, monthly_cloud_export_minutes: 300, web_access_enabled: false, enabled: true },
              ],
            },
          }),
        };
      }
      throw new Error(`unexpected fetch: ${url}`);
    };

    let root;
    try {
      dom.window.fetch = mockFetch;
      globalThis.window = dom.window;
      globalThis.document = dom.window.document;
      globalThis.localStorage = dom.window.localStorage;
      globalThis.sessionStorage = dom.window.sessionStorage;
      globalThis.fetch = mockFetch;
      globalThis.IS_REACT_ACT_ENVIRONMENT = true;
      resetEnterpriseSiteCheck();

      root = createRoot(dom.window.document.getElementById('root'));
      await act(async () => {
        root.render(
          <UserContext.Provider value={[{ user: null }, () => {}]}>
            <MemoryRouter initialEntries={[`/oauth/web/authorize${validQuery}`]}>
              <EnterpriseWebAuth redirectTo={() => {}} />
            </MemoryRouter>
          </UserContext.Provider>,
        );
      });
      await act(async () => { await new Promise((r) => setTimeout(r, 20)); });
      const approveBtn = Array.from(dom.window.document.querySelectorAll('button')).find((b) =>
        b.textContent.includes('授权登录 BeefTV 网页版'),
      );
      await act(async () => {
        approveBtn.click();
        await new Promise((r) => setTimeout(r, 30));
      });
      expect(dom.window.document.body.textContent).toContain('当前暂未开放可升级的网页版套餐');
      expect(dom.window.document.body.textContent).not.toContain('Studio 团队版');
    } finally {
      if (root) {
        await act(async () => { root.unmount(); });
      }
      for (const key of keys) {
        if (previous[key] === undefined) delete globalThis[key];
        else globalThis[key] = previous[key];
      }
      resetEnterpriseSiteCheck();
      dom.window.close();
    }
  });
});
