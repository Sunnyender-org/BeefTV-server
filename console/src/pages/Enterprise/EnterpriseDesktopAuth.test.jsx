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
const { EnterpriseConsentBody, default: EnterpriseDesktopAuth } = await import(
  './EnterpriseDesktopAuth.jsx'
);

const t = (value) => value;

describe('EnterpriseDesktopAuth', () => {
  it('renders login and register guidance for unauthenticated desktop-auth with the code return path', () => {
    storage.clear();
    const html = renderToStaticMarkup(
      <MemoryRouter initialEntries={['/desktop-auth?code=TV01-CODE']}>
        <EnterpriseDesktopAuth />
      </MemoryRouter>,
    );
    expect(html).toContain('先登录 BeefTV');
    expect(html).toContain('登录或注册后，再确认这次 BeefTV 连接。');
    expect(html).toContain('href="/login"');
    expect(html).toContain('href="/register"');
    expect(html).toContain('>登录<');
    expect(html).toContain('>注册<');
    expect(html).not.toContain('正在确认连接');
    expect(html).not.toContain('无法完成连接');
    expect(html).not.toContain('beefex://');
    expect(html).not.toContain('device_code');
    expect(html).not.toContain('sk-');
    expect(html).not.toContain('允许连接');
  });

  it('renders BeefTV consent copy without a custom URL scheme or raw secret', () => {
    storage.set('user', '{"id":12,"username":"ada"}');
    const html = renderToStaticMarkup(
      <MemoryRouter initialEntries={['/desktop-auth?code=ABCD-EFGH']}>
        <EnterpriseDesktopAuth />
      </MemoryRouter>,
    );
    expect(html).toContain('正在确认连接');
    expect(html).toContain('请稍候，正在核对这次 BeefTV 连接请求。');
    expect(html).not.toContain('beefex://');
    expect(html).not.toContain('device_code');
    expect(html).not.toContain('sk-');
    expect(html).not.toContain('Beefex');
    expect(html).not.toContain('允许连接');
  });

  it('shows account, app, fee copy and approve only for a confirm view', () => {
    const html = renderToStaticMarkup(
      <EnterpriseConsentBody
        status='confirm'
        hostname='MacBook'
        account={{ display_name: 'Ada', email: 'ada@example.com' }}
        t={t}
      />,
    );
    expect(html).toContain('允许连接');
    expect(html).toContain('拒绝');
    expect(html).toContain('ada@example.com');
    expect(html).toContain('BeefTV · MacBook');
    expect(html).toContain('生成费用从账号余额扣除。没有余额也可以先连接。');
    expect(html).not.toContain('beefex://');
    expect(html).not.toContain('sk-');
  });

  it('renders login and register actions for the auth guidance view', () => {
    const html = renderToStaticMarkup(
      <MemoryRouter>
        <EnterpriseConsentBody
          status='auth'
          from={{
            pathname: '/desktop-auth',
            search: '?code=TV01-CODE',
            hash: '',
          }}
          t={t}
        />
      </MemoryRouter>,
    );
    expect(html).toContain('href="/login"');
    expect(html).toContain('href="/register"');
    expect(html).toContain('>登录<');
    expect(html).toContain('>注册<');
    expect(html).not.toContain('允许连接');
  });

  it('does not render approve for error, expired, denied or success', () => {
    for (const status of [
      'error',
      'expired',
      'denied',
      'success',
      'progress',
    ]) {
      const html = renderToStaticMarkup(
        <EnterpriseConsentBody status={status} hostname='MacBook' t={t} />,
      );
      expect(html).not.toContain('允许连接');
    }
  });

  it('clears desktop-auth return-to once signed-in consent loads and only saves when unauthenticated', async () => {
    const dom = new JSDOM('<div id="root"></div>', {
      url: 'https://beeftv.app/desktop-auth?code=ABCD-EFGH',
    });
    const keys = [
      'window',
      'document',
      'localStorage',
      'sessionStorage',
      'fetch',
      'IS_REACT_ACT_ENVIRONMENT',
    ];
    const previous = Object.fromEntries(
      keys.map((key) => [key, globalThis[key]]),
    );
    const mockFetch = async (url) => {
      if (String(url).startsWith('/api/status')) {
        return {
          ok: true,
          status: 200,
          json: async () => ({
            success: true,
            data: {
              site_context: { market: 'enterprise', site_variant: 'beeftv' },
            },
          }),
        };
      }
      if (String(url).startsWith('/api/user/session')) {
        return {
          ok: true,
          status: 200,
          json: async () => ({
            success: true,
            data: { id: 12, username: 'ada', role: 1, status: 1 },
          }),
        };
      }
      return {
        ok: true,
        status: 200,
        json: async () => ({
          client_id: 'beeftv-enterprise-v1',
          market: 'enterprise',
          status: 'pending',
          hostname: 'MacBook',
          account: { id: 12, display_name: 'Ada', email: 'ada@example.com' },
        }),
      };
    };
    dom.window.fetch = mockFetch;
    Object.assign(globalThis, {
      window: dom.window,
      document: dom.window.document,
      localStorage: dom.window.localStorage,
      sessionStorage: dom.window.sessionStorage,
      fetch: mockFetch,
      IS_REACT_ACT_ENVIRONMENT: true,
    });
    // Leave localStorage.user empty so EnterpriseDesktopAuth exercises cookie recovery + UserContext sync!
    dom.window.sessionStorage.setItem(
      'post_login_redirect',
      '/desktop-auth?code=ABCD-EFGH',
    );
    const dispatched = [];

    const root = createRoot(dom.window.document.querySelector('#root'));
    try {
      await act(async () => {
        root.render(
          <UserContext.Provider value={[{ user: null }, (a) => dispatched.push(a)]}>
            <MemoryRouter initialEntries={['/desktop-auth?code=ABCD-EFGH']}>
              <EnterpriseDesktopAuth />
            </MemoryRouter>
          </UserContext.Provider>,
        );
      });
      expect(dom.window.document.body.textContent).toContain('允许连接');
      expect(dom.window.sessionStorage.getItem('post_login_redirect')).toBeNull();
      expect(dispatched).toEqual([
        {
          type: 'login',
          payload: { id: 12, username: 'ada', role: 1, status: 1 },
        },
      ]);
    } finally {
      await act(async () => root.unmount());
      resetEnterpriseSiteCheck();
      Object.assign(globalThis, previous);
      dom.window.close();
    }
  });

  it('does not leave recovered user in UserContext when device session returns 401', async () => {
    const dom = new JSDOM('<div id="root"></div>', {
      url: 'https://beeftv.app/desktop-auth?code=ABCD-EFGH',
    });
    const keys = [
      'window',
      'document',
      'localStorage',
      'sessionStorage',
      'fetch',
      'IS_REACT_ACT_ENVIRONMENT',
    ];
    const previous = Object.fromEntries(
      keys.map((key) => [key, globalThis[key]]),
    );
    const mockFetch = async (url) => {
      if (String(url).startsWith('/api/status')) {
        return {
          ok: true,
          status: 200,
          json: async () => ({
            success: true,
            data: {
              site_context: { market: 'enterprise', site_variant: 'beeftv' },
            },
          }),
        };
      }
      if (String(url).startsWith('/api/user/session')) {
        return {
          ok: true,
          status: 200,
          json: async () => ({
            success: true,
            data: { id: 12, username: 'ada', role: 1, status: 1 },
          }),
        };
      }
      return {
        ok: false,
        status: 401,
        json: async () => ({ success: false, message: 'unauthorized' }),
      };
    };
    dom.window.fetch = mockFetch;
    Object.assign(globalThis, {
      window: dom.window,
      document: dom.window.document,
      localStorage: dom.window.localStorage,
      sessionStorage: dom.window.sessionStorage,
      fetch: mockFetch,
      IS_REACT_ACT_ENVIRONMENT: true,
    });
    const dispatched = [];
    const root = createRoot(dom.window.document.querySelector('#root'));
    try {
      await act(async () => {
        root.render(
          <UserContext.Provider value={[{ user: null }, (a) => dispatched.push(a)]}>
            <MemoryRouter initialEntries={['/desktop-auth?code=ABCD-EFGH']}>
              <EnterpriseDesktopAuth />
            </MemoryRouter>
          </UserContext.Provider>,
        );
      });
      expect(dispatched).toEqual([{ type: 'logout', skipNavigate: true }]);
      expect(dom.window.document.body.textContent).toContain('先登录 BeefTV');
      expect(dom.window.localStorage.getItem('user')).toBeNull();
      expect(dom.window.sessionStorage.getItem('post_login_redirect')).toBe(
        '/desktop-auth?code=ABCD-EFGH',
      );
    } finally {
      await act(async () => root.unmount());
      resetEnterpriseSiteCheck();
      Object.assign(globalThis, previous);
      dom.window.close();
    }
  });
});
