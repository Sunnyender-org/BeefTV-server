import React, { act } from 'react';
import { describe, expect, it, mock } from 'bun:test';
import { createRoot } from 'react-dom/client';
import { JSDOM } from 'jsdom';
import { resetEnterpriseSiteCheck } from '../enterprise-api';

mock.module('react-i18next', () => ({
  useTranslation: () => ({ t: (value) => value }),
}));

const { default: EnterpriseWallet } = await import('./GlobalTopUp');

async function flushTimersAndMicrotasks(ms = 30) {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, ms));
  });
}

function setupWalletDom(fakeFetch) {
  const dom = new JSDOM('<div id="root"></div>', {
    url: 'https://beeftv.app/console/topup',
  });
  const keys = [
    'window',
    'document',
    'location',
    'navigator',
    'HTMLElement',
    'localStorage',
    'sessionStorage',
    'fetch',
    'IS_REACT_ACT_ENVIRONMENT',
  ];
  const previous = Object.fromEntries(keys.map((k) => [k, globalThis[k]]));

  Object.assign(globalThis, {
    window: dom.window,
    document: dom.window.document,
    location: dom.window.location,
    navigator: dom.window.navigator,
    HTMLElement: dom.window.HTMLElement,
    localStorage: dom.window.localStorage,
    sessionStorage: dom.window.sessionStorage,
    fetch: fakeFetch,
    IS_REACT_ACT_ENVIRONMENT: true,
  });
  dom.window.fetch = fakeFetch;
  dom.window.localStorage.setItem(
    'user',
    JSON.stringify({ id: 7, username: 'tester' }),
  );
  resetEnterpriseSiteCheck();

  const root = createRoot(dom.window.document.querySelector('#root'));
  return {
    dom,
    root,
    async cleanup() {
      await act(async () => root.unmount());
      resetEnterpriseSiteCheck();
      Object.assign(globalThis, previous);
      dom.window.close();
    },
  };
}

const VALID_STATUS = {
  success: true,
  data: {
    quota_per_unit: 500000,
    site_context: { market: 'enterprise', site_variant: 'beeftv' },
  },
};

const VALID_INFO = {
  success: true,
  data: {
    enable_online_topup: true,
    enable_anyway_topup: false,
    min_topup: 20,
    pay_methods: [
      { type: 'wxpay', name: '微信支付' },
      { type: 'alipay', name: '支付宝' },
    ],
  },
};

describe('GlobalTopUp (EnterpriseWallet)', () => {
  it('renders a retryable friendly error instead of a stuck spinner when /api/status returns 502 HTML, and recovers cleanly on retry', async () => {
    let healthy = false;
    const calls = [];
    const fakeFetch = async (input) => {
      const url = new URL(String(input), 'https://beeftv.app');
      calls.push(url.pathname);
      if (!healthy) {
        return new Response(
          '<!doctype html><html><head><title>502 Bad Gateway</title></head><body><h1>502 Bad Gateway</h1></body></html>',
          { status: 502, headers: { 'Content-Type': 'text/html; charset=utf-8' } },
        );
      }
      if (url.pathname === '/api/status') return Response.json(VALID_STATUS);
      if (url.pathname === '/api/user/topup/info') return Response.json(VALID_INFO);
      if (url.pathname === '/api/user/topup/self') {
        return Response.json({
          success: true,
          data: {
            items: [
              {
                id: 101,
                money: 50,
                payment_currency: 'CNY',
                payment_method: 'wxpay',
                trade_no: 'BT202612020001',
                status: 'success',
                create_time: 1_764_640_000,
              },
            ],
          },
        });
      }
      if (url.pathname === '/api/user/self') {
        return Response.json({ success: true, data: { id: 7, quota: 50 * 500000 } });
      }
      if (url.pathname === '/api/user/amount') {
        return Response.json({ message: 'success', data: '50.00' });
      }
      throw new Error(`Unexpected fetch: ${url.pathname}`);
    };

    const env = setupWalletDom(fakeFetch);
    try {
      await act(async () => {
        env.root.render(<EnterpriseWallet />);
      });
      await flushTimersAndMicrotasks(30);

      const textAfterError = env.dom.window.document.body.textContent;
      expect(textAfterError).toContain('服务暂时不可用（HTTP 502），请稍后重试。');
      expect(textAfterError).not.toContain('Unexpected token');
      expect(textAfterError).not.toContain('正在读取钱包');
      expect(textAfterError).not.toContain('暂无充值记录');

      const alerts = env.dom.window.document.querySelectorAll('[role="alert"]');
      expect(alerts).toHaveLength(1);

      const retryButton = Array.from(
        env.dom.window.document.querySelectorAll('button'),
      ).find((btn) => btn.textContent?.trim() === '重试');
      expect(retryButton).toBeTruthy();

      // Backend recovers and user clicks 重试
      healthy = true;
      await act(async () => {
        retryButton.click();
      });
      await flushTimersAndMicrotasks(320);

      const textAfterRetry = env.dom.window.document.body.textContent;
      expect(textAfterRetry).not.toContain('正在读取钱包');
      expect(textAfterRetry).not.toContain('服务暂时不可用');
      expect(env.dom.window.document.querySelectorAll('[role="alert"]')).toHaveLength(0);
      expect(textAfterRetry).toContain('¥50.00');
      expect(textAfterRetry).toContain('微信支付');
      expect(textAfterRetry).toContain('支付宝');
      expect(textAfterRetry).toContain('BT202612020001');
      expect(textAfterRetry).toContain('已到账');
      expect(calls.filter((p) => p === '/api/status').length).toBeGreaterThanOrEqual(2);
    } finally {
      await env.cleanup();
    }
  });

  it('shows friendly error + retry when /api/user/topup/info returns 200 text/html and recovers on retry', async () => {
    let infoHealthy = false;
    const fakeFetch = async (input) => {
      const url = new URL(String(input), 'https://beeftv.app');
      if (url.pathname === '/api/status') return Response.json(VALID_STATUS);
      if (url.pathname === '/api/user/topup/info') {
        if (!infoHealthy) {
          return new Response(
            '<!doctype html><html><body><div id="root">SPA fallback</div></body></html>',
            { status: 200, headers: { 'Content-Type': 'text/html; charset=utf-8' } },
          );
        }
        return Response.json(VALID_INFO);
      }
      if (url.pathname === '/api/user/topup/self') {
        return Response.json({ success: true, data: { items: [] } });
      }
      if (url.pathname === '/api/user/self') {
        return Response.json({ success: true, data: { id: 7, quota: 0 } });
      }
      if (url.pathname === '/api/user/amount') {
        return Response.json({ message: 'success', data: '50.00' });
      }
      throw new Error(`Unexpected fetch: ${url.pathname}`);
    };

    const env = setupWalletDom(fakeFetch);
    try {
      await act(async () => {
        env.root.render(<EnterpriseWallet />);
      });
      await flushTimersAndMicrotasks(30);

      const textAfterError = env.dom.window.document.body.textContent;
      expect(textAfterError).toContain('服务响应异常，请稍后重试。');
      expect(textAfterError).not.toContain('Unexpected token');
      expect(textAfterError).not.toContain('正在读取钱包');

      const retryButton = Array.from(
        env.dom.window.document.querySelectorAll('button'),
      ).find((btn) => btn.textContent?.trim() === '重试');
      expect(retryButton).toBeTruthy();

      infoHealthy = true;
      await act(async () => {
        retryButton.click();
      });
      await flushTimersAndMicrotasks(320);

      const textAfterRetry = env.dom.window.document.body.textContent;
      expect(textAfterRetry).toContain('微信支付');
      expect(textAfterRetry).toContain('前往付款');
      expect(textAfterRetry).not.toContain('服务响应异常');
    } finally {
      await env.cleanup();
    }
  });

  it('guards HTML 502 responses on /api/user/amount quote fetches without breaking the loaded form', async () => {
    const fakeFetch = async (input) => {
      const url = new URL(String(input), 'https://beeftv.app');
      if (url.pathname === '/api/status') return Response.json(VALID_STATUS);
      if (url.pathname === '/api/user/topup/info') return Response.json(VALID_INFO);
      if (url.pathname === '/api/user/topup/self') {
        return Response.json({ success: true, data: { items: [] } });
      }
      if (url.pathname === '/api/user/self') {
        return Response.json({ success: true, data: { id: 7, quota: 100 * 500000 } });
      }
      if (url.pathname === '/api/user/amount') {
        return new Response('<html><body>502 Bad Gateway</body></html>', {
          status: 502,
          headers: { 'Content-Type': 'text/html' },
        });
      }
      throw new Error(`Unexpected fetch: ${url.pathname}`);
    };

    const env = setupWalletDom(fakeFetch);
    try {
      await act(async () => {
        env.root.render(<EnterpriseWallet />);
      });
      await flushTimersAndMicrotasks(320);

      const text = env.dom.window.document.body.textContent;
      expect(text).toContain('服务暂时不可用（HTTP 502），请稍后重试。');
      expect(text).not.toContain('Unexpected token');
      expect(text).toContain('微信支付');
      expect(text).toContain('前往付款');
    } finally {
      await env.cleanup();
    }
  });

  it('keeps the empty state when topup is disabled with zero configured payment methods', async () => {
    const fakeFetch = async (input) => {
      const url = new URL(String(input), 'https://beeftv.app');
      if (url.pathname === '/api/status') return Response.json(VALID_STATUS);
      if (url.pathname === '/api/user/topup/info') {
        return Response.json({
          success: true,
          data: {
            enable_online_topup: false,
            enable_anyway_topup: false,
            pay_methods: [],
          },
        });
      }
      if (url.pathname === '/api/user/topup/self') {
        return Response.json({ success: true, data: { items: [] } });
      }
      if (url.pathname === '/api/user/self') {
        return Response.json({ success: true, data: { id: 7, quota: 0 } });
      }
      throw new Error(`Unexpected fetch: ${url.pathname}`);
    };

    const env = setupWalletDom(fakeFetch);
    try {
      await act(async () => {
        env.root.render(<EnterpriseWallet />);
      });
      await flushTimersAndMicrotasks(30);

      const text = env.dom.window.document.body.textContent;
      expect(text).toContain('充值暂未开放，请联系客户支持。');
      expect(text).not.toContain('正在读取钱包');
      expect(env.dom.window.document.querySelectorAll('[role="alert"]')).toHaveLength(0);
    } finally {
      await env.cleanup();
    }
  });
});
