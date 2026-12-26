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

  it('supports allowlisted wechat_native 1 CNY flow with inline QR (no popup), manual reconcile, order label, and close on settlement', async () => {
    const amountRequests = [];
    const nativeRequests = [];
    const reconcileRequests = [];
    let orderSettled = false;
    let openCalls = 0;

    const fakeFetch = async (input, init) => {
      const url = new URL(String(input), 'https://beeftv.app');
      const body = init?.body ? JSON.parse(String(init.body)) : null;
      if (url.pathname === '/api/status') return Response.json(VALID_STATUS);
      if (url.pathname === '/api/user/topup/info') {
        return Response.json({
          success: true,
          data: {
            enable_online_topup: true,
            enable_anyway_topup: false,
            min_topup: 20,
            pay_methods: [
              { type: 'alipay', name: '支付宝' },
              {
                type: 'wechat_native',
                name: '微信支付',
                color: 'rgba(var(--semi-green-5), 1)',
                min_topup: '1',
              },
            ],
          },
        });
      }
      if (url.pathname === '/api/user/topup/self') {
        const items = nativeRequests.length
          ? [
              {
                id: 501,
                money: 1,
                payment_currency: 'CNY',
                payment_method: 'wechat_native',
                trade_no: 'WXT1234567890ABCDEFtpf1q0',
                status: orderSettled ? 'success' : 'pending',
                create_time: 1_764_640_100,
              },
            ]
          : [];
        return Response.json({ success: true, data: { items } });
      }
      if (url.pathname === '/api/user/self') {
        return Response.json({
          success: true,
          data: { id: 7, quota: orderSettled ? 1 * 500000 : 0 },
        });
      }
      if (url.pathname === '/api/user/amount') {
        amountRequests.push(body);
        return Response.json({
          message: 'success',
          data: Number(body.amount).toFixed(2),
        });
      }
      if (url.pathname === '/api/payments/enterprise/wechat/native') {
        nativeRequests.push(body);
        return Response.json({
          success: true,
          data: {
            trade_no: 'WXT1234567890ABCDEFtpf1q0',
            code_url: 'weixin://wxpay/bizpayurl?pr=unitTestCode123',
            amount_cny: '1.00',
            expires_at: '2026-12-02T15:00:00+08:00',
            payment_method: 'wechat_native',
          },
        });
      }
      if (url.pathname === '/api/payments/enterprise/wechat/reconcile') {
        reconcileRequests.push(body);
        orderSettled = true;
        return Response.json({
          success: true,
          data: {
            status: 'success',
            credited: true,
            trade_state: 'SUCCESS',
          },
        });
      }
      throw new Error(`Unexpected fetch: ${url.pathname}`);
    };

    const env = setupWalletDom(fakeFetch);
    env.dom.window.open = () => {
      openCalls++;
      return { close() {}, location: { href: '' } };
    };
    try {
      await act(async () => {
        env.root.render(<EnterpriseWallet />);
      });
      await flushTimersAndMicrotasks(320);

      // Select wechat_native payment method
      const wechatBtn = Array.from(
        env.dom.window.document.querySelectorAll('button[role="radio"]'),
      ).find((btn) => btn.textContent?.includes('微信支付'));
      expect(wechatBtn).toBeTruthy();
      expect(
        wechatBtn.querySelector('.workspace-payment-icon--wechat'),
      ).toBeTruthy();

      await act(async () => {
        wechatBtn.click();
      });

      // Enter 1 CNY (allowed by wechat_native min_topup="1")
      const amountInput = env.dom.window.document.querySelector(
        'input[aria-label="充值金额（元）"]',
      );
      expect(amountInput).toBeTruthy();
      expect(amountInput.getAttribute('placeholder')).toContain('最低 1 元');

      const propsKey = Object.keys(amountInput).find((k) =>
        k.startsWith('__reactProps$'),
      );
      expect(propsKey).toBeTruthy();
      await act(async () => {
        amountInput.value = '1';
        amountInput[propsKey].onChange({ target: amountInput });
      });
      await flushTimersAndMicrotasks(320);

      expect(
        amountRequests.some(
          (req) => req?.amount === 1 && req?.payment_method === 'wechat_native',
        ),
      ).toBe(true);

      // Click 前往付款
      const payBtn = Array.from(
        env.dom.window.document.querySelectorAll('button'),
      ).find((btn) => btn.textContent?.trim() === '前往付款');
      expect(payBtn).toBeTruthy();
      expect(payBtn.disabled).toBe(false);

      await act(async () => {
        payBtn.click();
      });
      await flushTimersAndMicrotasks(60);

      expect(openCalls).toBe(0);
      expect(nativeRequests).toEqual([{ amount: 1 }]);

      const qrSection = env.dom.window.document.querySelector(
        '.enterprise-wechat-qr',
      );
      expect(qrSection).toBeTruthy();
      expect(qrSection.querySelector('.enterprise-wechat-qr-code svg')).toBeTruthy();
      expect(qrSection.textContent).toContain('¥1.00');
      expect(qrSection.textContent).toContain('WXT1234567890ABCDEFtpf1q0');
      expect(qrSection.textContent).toContain('有效期至');
      expect(qrSection.textContent).toContain('我已付款，立即查单');
      expect(qrSection.textContent).toContain('关闭二维码');

      // Do NOT burn the 20s EpayReconcileRateLimit slot 1s after QR generation:
      // wait > 1.1s and verify zero automatic /reconcile requests were fired yet.
      await flushTimersAndMicrotasks(1150);
      expect(reconcileRequests).toHaveLength(0);

      // Click 我已付款，立即查单 -> settles, closes QR, refreshes balance & orders
      const checkBtn = Array.from(qrSection.querySelectorAll('button')).find(
        (btn) => btn.textContent?.includes('我已付款，立即查单'),
      );
      expect(checkBtn).toBeTruthy();
      await act(async () => {
        checkBtn.click();
      });
      await flushTimersAndMicrotasks(60);

      expect(reconcileRequests).toEqual([
        { trade_no: 'WXT1234567890ABCDEFtpf1q0' },
      ]);
      expect(
        env.dom.window.document.querySelector('.enterprise-wechat-qr'),
      ).toBeNull();
      const bodyText = env.dom.window.document.body.textContent;
      expect(bodyText).toContain('充值已到账');
      expect(bodyText).toContain('微信支付');
      expect(bodyText).not.toContain('自建');
      expect(bodyText).toContain('已到账');
    } finally {
      await env.cleanup();
    }
  });

  it('closes wechat_native QR card with error when reconcile reports expired order and supports manual close', async () => {
    let reconcileMode = 'expired';
    const fakeFetch = async (input) => {
      const url = new URL(String(input), 'https://beeftv.app');
      if (url.pathname === '/api/status') return Response.json(VALID_STATUS);
      if (url.pathname === '/api/user/topup/info') {
        return Response.json({
          success: true,
          data: {
            enable_online_topup: true,
            enable_anyway_topup: false,
            min_topup: 20,
            pay_methods: [
              {
                type: 'wechat_native',
                name: '微信支付',
                min_topup: '1',
              },
            ],
          },
        });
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
      if (url.pathname === '/api/payments/enterprise/wechat/native') {
        return Response.json({
          success: true,
          data: {
            trade_no: 'WXT9876543210ABCDEFtpf1q0',
            code_url: 'weixin://wxpay/bizpayurl?pr=expireTest123',
            amount_cny: '50.00',
            expires_at: '2026-12-02T15:00:00+08:00',
            payment_method: 'wechat_native',
          },
        });
      }
      if (url.pathname === '/api/payments/enterprise/wechat/reconcile') {
        return Response.json({
          success: true,
          data: {
            status: reconcileMode,
            credited: false,
            trade_state: 'CLOSED',
          },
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

      const payBtn = Array.from(
        env.dom.window.document.querySelectorAll('button'),
      ).find((btn) => btn.textContent?.trim() === '前往付款');
      await act(async () => {
        payBtn.click();
      });
      await flushTimersAndMicrotasks(50);

      let qrSection = env.dom.window.document.querySelector('.enterprise-wechat-qr');
      expect(qrSection).toBeTruthy();

      // Clicking 关闭二维码 hides the QR card cleanly.
      const closeBtn = Array.from(qrSection.querySelectorAll('button')).find(
        (btn) => btn.textContent?.trim() === '关闭二维码',
      );
      await act(async () => {
        closeBtn.click();
      });
      expect(env.dom.window.document.querySelector('.enterprise-wechat-qr')).toBeNull();

      // Re-open QR and trigger reconcile returning expired -> auto-closes with error
      await act(async () => {
        payBtn.click();
      });
      await flushTimersAndMicrotasks(50);
      qrSection = env.dom.window.document.querySelector('.enterprise-wechat-qr');
      expect(qrSection).toBeTruthy();
      const checkBtn = Array.from(qrSection.querySelectorAll('button')).find(
        (btn) => btn.textContent?.includes('我已付款，立即查单'),
      );
      await act(async () => {
        checkBtn.click();
      });
      await flushTimersAndMicrotasks(50);
      expect(env.dom.window.document.querySelector('.enterprise-wechat-qr')).toBeNull();
      expect(env.dom.window.document.body.textContent).toContain('已过期或已关闭');
    } finally {
      await env.cleanup();
    }
  });

  it('rejects non-weixin code_url without rendering QR card or opening popup', async () => {
    let openCalls = 0;
    const fakeFetch = async (input) => {
      const url = new URL(String(input), 'https://beeftv.app');
      if (url.pathname === '/api/status') return Response.json(VALID_STATUS);
      if (url.pathname === '/api/user/topup/info') {
        return Response.json({
          success: true,
          data: {
            enable_online_topup: true,
            enable_anyway_topup: false,
            min_topup: 20,
            pay_methods: [
              { type: 'wechat_native', name: '微信支付', min_topup: '1' },
            ],
          },
        });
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
      if (url.pathname === '/api/payments/enterprise/wechat/native') {
        return Response.json({
          success: true,
          data: {
            trade_no: 'WXT0000000000BADURLtpf1q0',
            code_url: 'https://evil.example/phish',
            amount_cny: '50.00',
            payment_method: 'wechat_native',
          },
        });
      }
      throw new Error(`Unexpected fetch: ${url.pathname}`);
    };

    const env = setupWalletDom(fakeFetch);
    env.dom.window.open = () => {
      openCalls++;
      return { close() {}, location: { href: '' } };
    };
    try {
      await act(async () => {
        env.root.render(<EnterpriseWallet />);
      });
      await flushTimersAndMicrotasks(320);

      const payBtn = Array.from(
        env.dom.window.document.querySelectorAll('button'),
      ).find((btn) => btn.textContent?.trim() === '前往付款');
      await act(async () => {
        payBtn.click();
      });
      await flushTimersAndMicrotasks(50);

      expect(openCalls).toBe(0);
      expect(env.dom.window.document.querySelector('.enterprise-wechat-qr')).toBeNull();
      expect(env.dom.window.document.body.textContent).toContain('微信支付二维码获取失败');
    } finally {
      await env.cleanup();
    }
  });

  it('clears stale QR on method switch and failed retry, strictly validates amount_cny, and keeps Epay min_topup unchanged', async () => {
    let nativeCall = 0;
    const fakeFetch = async (input) => {
      const url = new URL(String(input), 'https://beeftv.app');
      if (url.pathname === '/api/status') return Response.json(VALID_STATUS);
      if (url.pathname === '/api/user/topup/info') {
        return Response.json({
          success: true,
          data: {
            enable_online_topup: true,
            enable_anyway_topup: false,
            min_topup: 20,
            pay_methods: [
              // Even if an Epay method carries a method-level min_topup, only
              // wechat_native uses method-level min_topup.
              { type: 'alipay', name: '支付宝', min_topup: '1' },
              { type: 'wechat_native', name: '微信支付', min_topup: '1' },
            ],
          },
        });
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
      if (url.pathname === '/api/payments/enterprise/wechat/native') {
        nativeCall++;
        if (nativeCall === 1 || nativeCall === 2) {
          return Response.json({
            success: true,
            data: {
              trade_no: `WXTSTALE00000000000${nativeCall}tpf1q0`,
              code_url: `weixin://wxpay/bizpayurl?pr=ok${nativeCall}`,
              amount_cny: '50.00',
              expires_at: '2026-12-02T15:00:00+08:00',
              payment_method: 'wechat_native',
            },
          });
        }
        if (nativeCall === 3) {
          // Mismatched / invalid amount_cny must fail without falling back to local amount
          return Response.json({
            success: true,
            data: {
              trade_no: 'WXTMISMATCH00000000tpf1q0',
              code_url: 'weixin://wxpay/bizpayurl?pr=mismatch',
              amount_cny: '49.99',
              payment_method: 'wechat_native',
            },
          });
        }
        return Response.json(
          { success: false, message: '创建微信支付二维码失败，请稍后重试' },
          { status: 502 },
        );
      }
      throw new Error(`Unexpected fetch: ${url.pathname}`);
    };

    const env = setupWalletDom(fakeFetch);
    try {
      await act(async () => {
        env.root.render(<EnterpriseWallet />);
      });
      await flushTimersAndMicrotasks(320);

      // Default method is alipay: must keep global min_topup=20 (not 1).
      const amountInput = env.dom.window.document.querySelector(
        'input[aria-label="充值金额（元）"]',
      );
      expect(amountInput.getAttribute('placeholder')).toContain('最低 20 元');

      // Switch to wechat_native and open QR #1
      const radios = Array.from(
        env.dom.window.document.querySelectorAll('button[role="radio"]'),
      );
      const alipayBtn = radios.find((b) => b.textContent?.includes('支付宝'));
      const wechatBtn = radios.find((b) =>
        b.textContent?.includes('微信支付'),
      );
      await act(async () => {
        wechatBtn.click();
      });
      await flushTimersAndMicrotasks(320);
      expect(amountInput.getAttribute('placeholder')).toContain('最低 1 元');

      const payBtn = () =>
        Array.from(env.dom.window.document.querySelectorAll('button')).find(
          (b) => b.textContent?.trim() === '前往付款',
        );
      await act(async () => {
        payBtn().click();
      });
      await flushTimersAndMicrotasks(50);
      expect(env.dom.window.document.querySelector('.enterprise-wechat-qr')).toBeTruthy();

      // Switching away to alipay immediately clears the QR card.
      await act(async () => {
        alipayBtn.click();
      });
      expect(env.dom.window.document.querySelector('.enterprise-wechat-qr')).toBeNull();

      // Switch back to wechat_native, open QR #2, then click 前往付款 again when server returns mismatched amount_cny -> old QR #2 cleared and error shown!
      await act(async () => {
        wechatBtn.click();
      });
      await flushTimersAndMicrotasks(320);
      await act(async () => {
        payBtn().click();
      });
      await flushTimersAndMicrotasks(50);
      expect(env.dom.window.document.querySelector('.enterprise-wechat-qr')?.textContent).toContain('WXTSTALE000000000002tpf1q0');

      await act(async () => {
        payBtn().click();
      });
      await flushTimersAndMicrotasks(50);
      expect(env.dom.window.document.querySelector('.enterprise-wechat-qr')).toBeNull();
      expect(env.dom.window.document.body.textContent).toContain('微信支付二维码获取失败');
    } finally {
      await env.cleanup();
    }
  });

  it('supports allowlisted alipay_direct 1 CNY popup checkout, auto-reconcile, plain Alipay label, and gateway allowlist check', async () => {
    let checkoutCall = 0;
    let reconcileCalls = 0;
    let orderSettled = false;

    const fakeFetch = async (input, init) => {
      const url = new URL(String(input), 'https://beeftv.cn');
      if (url.pathname === '/api/status') {
        return Response.json(VALID_STATUS);
      }
      if (url.pathname === '/api/user/topup/info') {
        return Response.json({
          success: true,
          data: {
            enable_online_topup: true,
            enable_anyway_topup: false,
            min_topup: 20,
            pay_methods: [
              { type: 'wechat_native', name: '微信支付', min_topup: '20' },
              { type: 'alipay_direct', name: '支付宝', min_topup: '1' },
            ],
          },
        });
      }
      if (url.pathname === '/api/user/topup/self') {
        return Response.json({
          success: true,
          data: {
            items:
              checkoutCall > 0
                ? [
                    {
                      id: 99,
                      trade_no: 'ALTDIRECT0000000001tpf1q0',
                      payment_method: 'alipay_direct',
                      money: 1,
                      status: orderSettled ? 'success' : 'pending',
                      create_time: 1796389200,
                    },
                  ]
                : [],
          },
        });
      }
      if (url.pathname === '/api/user/self') {
        return Response.json({
          success: true,
          data: { id: 1, quota: orderSettled ? 500000 : 0 },
        });
      }
      if (url.pathname === '/api/user/amount') {
        const body = JSON.parse(init?.body || '{}');
        return Response.json({
          message: 'success',
          data: Number(body.amount || 0).toFixed(2),
        });
      }
      if (url.pathname === '/api/payments/enterprise/alipay/checkout') {
        checkoutCall++;
        if (checkoutCall === 1) {
          return Response.json({
            success: true,
            data: {
              trade_no: 'ALTDIRECT0000000001tpf1q0',
              url: 'https://openapi.alipay.com/gateway.do?charset=utf-8',
              data: {
                app_id: '2021007129684094',
                method: 'alipay.trade.page.pay',
                biz_content: '{"out_trade_no":"ALTDIRECT0000000001tpf1q0"}',
                sign: 'mock-rsa2-sig',
              },
              amount_cny: '1.00',
              payment_method: 'alipay_direct',
            },
          });
        }
        if (checkoutCall === 2) {
          // Authoritative server amount differs from stale client quote -> must proceed without stranding order
          return Response.json({
            success: true,
            data: {
              trade_no: 'ALTDIRECT0000000002tpf1q0',
              url: 'https://openapi.alipaydev.com/gateway.do?charset=utf-8',
              data: {
                app_id: '2021007129684094',
                method: 'alipay.trade.page.pay',
                sign: 'mock-rsa2-sig-2',
              },
              amount_cny: '2.00',
              payment_method: 'alipay_direct',
            },
          });
        }
        return Response.json({
          success: true,
          data: {
            trade_no: 'ALTDIRECT0000000003tpf1q0',
            url: 'https://evil.example.com/gateway.do',
            data: { method: 'alipay.trade.page.pay' },
            amount_cny: '1.00',
            payment_method: 'alipay_direct',
          },
        });
      }
      if (url.pathname === '/api/payments/enterprise/alipay/reconcile') {
        reconcileCalls++;
        orderSettled = true;
        return Response.json({
          success: true,
          data: { status: 'success', credited: true },
        });
      }
      throw new Error(`Unexpected fetch: ${url.pathname}`);
    };

    const env = setupWalletDom(fakeFetch);
    const submittedForms = [];
    let openedPopups = 0;
    env.dom.window.open = () => {
      openedPopups++;
      const popupDoc = env.dom.window.document.implementation.createHTMLDocument('');
      const popup = {
        closed: false,
        opener: env.dom.window,
        document: popupDoc,
        close() {
          this.closed = true;
        },
      };
      const origCreate = popupDoc.createElement.bind(popupDoc);
      popupDoc.createElement = (tag) => {
        const el = origCreate(tag);
        if (String(tag).toLowerCase() === 'form') {
          el.submit = () => {
            const fields = {};
            for (const input of el.querySelectorAll('input[type="hidden"]')) {
              fields[input.name] = input.value;
            }
            submittedForms.push({
              action: el.action,
              method: el.method,
              acceptCharset: el.acceptCharset,
              fields,
            });
          };
        }
        return el;
      };
      return popup;
    };
    globalThis.window.open = env.dom.window.open;

    try {
      await act(async () => {
        env.root.render(<EnterpriseWallet />);
      });
      await flushTimersAndMicrotasks(320);

      const radios = Array.from(
        env.dom.window.document.querySelectorAll('button[role="radio"]'),
      );
      const alipayBtn = radios.find((b) => b.textContent?.includes('支付宝'));
      expect(alipayBtn).toBeTruthy();
      expect(alipayBtn.textContent).not.toContain('自建');

      await act(async () => {
        alipayBtn.click();
      });
      await flushTimersAndMicrotasks(320);

      const amountInput = env.dom.window.document.querySelector(
        'input[aria-label="充值金额（元）"]',
      );
      expect(amountInput.getAttribute('placeholder')).toContain('最低 1 元');

      const propsKey = Object.keys(amountInput).find((k) =>
        k.startsWith('__reactProps$'),
      );
      expect(propsKey).toBeTruthy();
      await act(async () => {
        amountInput.value = '1';
        amountInput[propsKey].onChange({ target: amountInput });
      });
      await flushTimersAndMicrotasks(320);

      const payBtn = () =>
        Array.from(env.dom.window.document.querySelectorAll('button')).find(
          (b) => b.textContent?.trim() === '前往付款',
        );
      await act(async () => {
        payBtn().click();
      });
      await flushTimersAndMicrotasks(1200);

      expect(submittedForms).toHaveLength(1);
      expect(submittedForms[0].action).toBe(
        'https://openapi.alipay.com/gateway.do?charset=utf-8',
      );
      expect(submittedForms[0].acceptCharset).toBe('utf-8');
      expect(submittedForms[0].fields.app_id).toBe('2021007129684094');
      expect(reconcileCalls).toBeGreaterThanOrEqual(1);
      expect(env.dom.window.document.body.textContent).toContain('ALTDIRECT0000000001tpf1q0');
      expect(env.dom.window.document.body.textContent).toContain('已到账');
      expect(env.dom.window.document.body.textContent).not.toContain('alipay_direct');

      // Stale client quote / server price update + official sandbox gateway must succeed without stranding order
      await act(async () => {
        payBtn().click();
      });
      await flushTimersAndMicrotasks(100);
      expect(submittedForms).toHaveLength(2);
      expect(submittedForms[1].action).toBe(
        'https://openapi.alipaydev.com/gateway.do?charset=utf-8',
      );
      expect(env.dom.window.document.body.textContent).toContain('本次付款 ¥2.00');

      // Untrusted gateway host must be rejected and synchronously-reserved popup closed
      const popupsBeforeBadHost = openedPopups;
      await act(async () => {
        payBtn().click();
      });
      await flushTimersAndMicrotasks(100);
      expect(submittedForms).toHaveLength(2);
      expect(openedPopups).toBe(popupsBeforeBadHost + 1);
      expect(env.dom.window.document.body.textContent).toContain('支付宝付款地址无效');
    } finally {
      await env.cleanup();
    }
  });

  it('renders alipay_direct inline QR iframe (no popup) when qr_embed is returned, omits extra checkout-window button, supports manual reconcile, and rejects untrusted embed host', async () => {
    let checkoutCall = 0;
    let reconcileCalls = 0;
    let orderSettled = false;

    const fakeFetch = async (input, init) => {
      const url = new URL(String(input), 'https://beeftv.cn');
      if (url.pathname === '/api/status') return Response.json(VALID_STATUS);
      if (url.pathname === '/api/user/topup/info') {
        return Response.json({
          success: true,
          data: {
            enable_online_topup: true,
            enable_anyway_topup: false,
            min_topup: 20,
            pay_methods: [
              { type: 'wechat_native', name: '微信支付', min_topup: '20' },
              { type: 'alipay_direct', name: '支付宝', min_topup: '1', inline_qr: 'true' },
            ],
          },
        });
      }
      if (url.pathname === '/api/user/topup/self') {
        return Response.json({
          success: true,
          data: {
            items:
              checkoutCall > 0
                ? [
                    {
                      id: 109,
                      trade_no: 'ALTINLINEQR0000001tpf1q0',
                      payment_method: 'alipay_direct',
                      money: 1,
                      status: orderSettled ? 'success' : 'pending',
                      create_time: 1796389200,
                    },
                  ]
                : [],
          },
        });
      }
      if (url.pathname === '/api/user/self') {
        return Response.json({
          success: true,
          data: { id: 1, quota: orderSettled ? 500000 : 0 },
        });
      }
      if (url.pathname === '/api/user/amount') {
        const body = JSON.parse(init?.body || '{}');
        return Response.json({
          message: 'success',
          data: Number(body.amount || 0).toFixed(2),
        });
      }
      if (url.pathname === '/api/payments/enterprise/alipay/checkout') {
        checkoutCall++;
        if (checkoutCall === 1) {
          return Response.json({
            success: true,
            data: {
              trade_no: 'ALTINLINEQR0000001tpf1q0',
              url: 'https://openapi.alipay.com/gateway.do?charset=utf-8',
              data: {
                app_id: '2021007129684094',
                method: 'alipay.trade.page.pay',
                biz_content: '{"out_trade_no":"ALTINLINEQR0000001tpf1q0"}',
                sign: 'mock-page-sig',
              },
              qr_embed: {
                action_url: 'https://openapi.alipay.com/gateway.do?charset=utf-8',
                fields: {
                  app_id: '2021007129684094',
                  method: 'alipay.trade.page.pay',
                  sign_type: 'RSA2',
                  biz_content:
                    '{"out_trade_no":"ALTINLINEQR0000001tpf1q0","qr_pay_mode":"4","qrcode_width":"192"}',
                  sign: 'mock-qr-sig',
                },
              },
              amount_cny: '1.00',
              expires_at: '2026-12-05T15:30:00+08:00',
              payment_method: 'alipay_direct',
            },
          });
        }
        return Response.json({
          success: true,
          data: {
            trade_no: 'ALTINLINEQR0000002tpf1q0',
            url: 'https://openapi.alipay.com/gateway.do?charset=utf-8',
            data: { method: 'alipay.trade.page.pay' },
            qr_embed: {
              action_url: 'https://evil.example.com/gateway.do?charset=utf-8',
              fields: {
                method: 'alipay.trade.page.pay',
                biz_content: '{}',
                sign: 'bad',
              },
            },
            amount_cny: '1.00',
            payment_method: 'alipay_direct',
          },
        });
      }
      if (url.pathname === '/api/payments/enterprise/alipay/reconcile') {
        reconcileCalls++;
        orderSettled = true;
        return Response.json({
          success: true,
          data: { status: 'success', credited: true },
        });
      }
      throw new Error(`Unexpected fetch: ${url.pathname}`);
    };

    const env = setupWalletDom(fakeFetch);
    const iframeSubmissions = [];
    const popupSubmissions = [];
    let popupOpens = 0;

    const origFormSubmit = env.dom.window.HTMLFormElement.prototype.submit;
    env.dom.window.HTMLFormElement.prototype.submit = function submitSpy() {
      const fields = {};
      for (const input of this.querySelectorAll('input[type="hidden"]')) {
        fields[input.name] = input.value;
      }
      iframeSubmissions.push({
        action: this.action,
        target: this.target,
        acceptCharset: this.acceptCharset,
        fields,
      });
    };

    env.dom.window.open = () => {
      popupOpens++;
      const popupDoc = env.dom.window.document.implementation.createHTMLDocument('');
      const popup = { closed: false, opener: env.dom.window, document: popupDoc, close() {} };
      const origCreate = popupDoc.createElement.bind(popupDoc);
      popupDoc.createElement = (tag) => {
        const el = origCreate(tag);
        if (String(tag).toLowerCase() === 'form') {
          el.submit = () => {
            popupSubmissions.push({ action: el.action, acceptCharset: el.acceptCharset });
          };
        }
        return el;
      };
      return popup;
    };
    globalThis.window.open = env.dom.window.open;

    try {
      await act(async () => {
        env.root.render(<EnterpriseWallet />);
      });
      await flushTimersAndMicrotasks(320);

      const alipayBtn = Array.from(
        env.dom.window.document.querySelectorAll('button[role="radio"]'),
      ).find((b) => b.textContent?.includes('支付宝'));
      await act(async () => {
        alipayBtn.click();
      });
      await flushTimersAndMicrotasks(320);

      const amountInput = env.dom.window.document.querySelector('input[aria-label="充值金额（元）"]');
      const propsKey = Object.keys(amountInput).find((k) => k.startsWith('__reactProps$'));
      await act(async () => {
        amountInput.value = '1';
        amountInput[propsKey].onChange({ target: amountInput });
      });
      await flushTimersAndMicrotasks(320);

      const payBtn = () =>
        Array.from(env.dom.window.document.querySelectorAll('button')).find(
          (b) => b.textContent?.trim() === '前往付款',
        );
      await act(async () => {
        payBtn().click();
      });
      await flushTimersAndMicrotasks(80);

      // Zero popup opened; sandboxed Alipay QR iframe mounted and POST form submitted to it
      expect(popupOpens).toBe(0);
      expect(iframeSubmissions).toHaveLength(1);
      expect(iframeSubmissions[0].action).toBe('https://openapi.alipay.com/gateway.do?charset=utf-8');
      expect(iframeSubmissions[0].acceptCharset).toBe('utf-8');
      expect(iframeSubmissions[0].target).toBe('beeftv-alipay-qr-ALTINLINEQR0000001tpf1q0');
      expect(iframeSubmissions[0].fields.biz_content).toContain('"qr_pay_mode":"4"');

      const iframe = env.dom.window.document.querySelector('iframe.enterprise-alipay-qr-iframe');
      expect(iframe).toBeTruthy();
      expect(iframe.getAttribute('name')).toBe('beeftv-alipay-qr-ALTINLINEQR0000001tpf1q0');
      expect(iframe.getAttribute('sandbox')).toBe('allow-scripts allow-forms allow-same-origin');
      expect(env.dom.window.document.body.textContent).toContain('支付宝扫码支付');

      // Inline QR actions match WeChat Pay: only check & close, no extra checkout-window button
      const qrActionLabels = Array.from(
        env.dom.window.document.querySelectorAll('.enterprise-wechat-qr-actions button'),
      ).map((b) => b.textContent?.trim());
      expect(qrActionLabels).toEqual(['我已付款，立即查单', '关闭二维码']);
      expect(env.dom.window.document.body.textContent).not.toContain('新窗口打开收银台');

      // Manual reconcile settles order and dismisses QR card
      const checkBtn = Array.from(env.dom.window.document.querySelectorAll('button')).find(
        (b) => b.textContent?.trim() === '我已付款，立即查单',
      );
      await act(async () => {
        checkBtn.click();
      });
      await flushTimersAndMicrotasks(80);
      expect(reconcileCalls).toBe(1);
      expect(env.dom.window.document.querySelector('.enterprise-wechat-qr')).toBeNull();
      expect(env.dom.window.document.body.textContent).toContain('充值已到账');

      // Untrusted qr_embed host fails closed without opening popup or mounting iframe
      await act(async () => {
        payBtn().click();
      });
      await flushTimersAndMicrotasks(80);
      expect(popupOpens).toBe(0);
      expect(env.dom.window.document.querySelector('.enterprise-wechat-qr')).toBeNull();
      expect(env.dom.window.document.body.textContent).toContain('支付宝付款地址无效');

      // Mobile viewport bypasses un-scannable QR and uses synchronous popup checkout instead
      const origInnerWidth = env.dom.window.innerWidth;
      Object.defineProperty(env.dom.window, 'innerWidth', { value: 390, configurable: true });
      checkoutCall = 0;
      await act(async () => {
        payBtn().click();
      });
      await flushTimersAndMicrotasks(80);
      Object.defineProperty(env.dom.window, 'innerWidth', { value: origInnerWidth, configurable: true });
      expect(popupOpens).toBe(1);
      expect(popupSubmissions).toHaveLength(1);
      expect(env.dom.window.document.querySelector('.enterprise-wechat-qr')).toBeNull();
    } finally {
      env.dom.window.HTMLFormElement.prototype.submit = origFormSubmit;
      await env.cleanup();
    }
  });

  it('shows converted CNY bonus badges on international card presets and matches threshold crossing in summary', async () => {
    const fakeFetch = async (input) => {
      const url = new URL(String(input), 'https://beeftv.cn');
      if (url.pathname === '/api/status') return Response.json(VALID_STATUS);
      if (url.pathname === '/api/user/topup/info') {
        return Response.json({
          success: true,
          data: {
            enable_online_topup: true,
            enable_anyway_topup: true,
            anyway_card: {
              payment_currency: 'USD',
              credit_currency: 'CNY',
              min_amount: 5,
              max_amount: 10000,
              usd_cny_rate: '6.7814',
            },
            min_topup: 20,
            topup_bonus: {
              enabled: true,
              tiers: [
                { threshold: 100, bonus: 5 },
                { threshold: 200, bonus: 15 },
                { threshold: 500, bonus: 75 },
                { threshold: 1000, bonus: 150 },
              ],
            },
            pay_methods: [
              { type: 'wxpay', name: '微信支付' },
              { type: 'alipay', name: '支付宝' },
            ],
          },
        });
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
      await flushTimersAndMicrotasks(320);

      const cardBtn = Array.from(
        env.dom.window.document.querySelectorAll('button[role="radio"]'),
      ).find((btn) => btn.textContent?.includes('国际银行卡'));
      expect(cardBtn).toBeTruthy();

      await act(async () => {
        cardBtn.click();
      });

      const chipBadges = Array.from(
        env.dom.window.document.querySelectorAll('.global-pay-chip'),
      ).map((chip) => ({
        label: chip.querySelector('span')?.textContent?.trim(),
        bonus: chip.querySelector('.global-pay-chip-bonus')?.textContent?.trim() || null,
      }));
      expect(chipBadges).toEqual([
        { label: '$5', bonus: null },
        { label: '$10', bonus: null },
        { label: '$20', bonus: '赠 ¥5' },
        { label: '$50', bonus: '赠 ¥15' },
        { label: '$100', bonus: '赠 ¥75' },
      ]);

      // Selecting $20 reflects converted credit, bonus, and total in order summary
      const chip20 = Array.from(
        env.dom.window.document.querySelectorAll('.global-pay-chip'),
      ).find((chip) => chip.querySelector('span')?.textContent?.trim() === '$20');
      await act(async () => {
        chip20.click();
      });
      const summaryText20 = env.dom.window.document.querySelector('.global-pay-summary')?.textContent;
      expect(summaryText20).toContain('$20.00 USD');
      expect(summaryText20).toContain('¥135.63');
      expect(summaryText20).toContain('+¥5.00');
      expect(summaryText20).toContain('¥140.63');

      // $14.746... -> $14.75 * 6.7814 = 100.02565 (hits tier); $14.74 * 6.7814 = 99.957836 (misses tier).
      // Test exact rounding boundary: with rate 6.7814, $14.74 -> ¥99.96 (no bonus), $14.75 -> ¥100.03 (+¥5.00).
      const cardInput = env.dom.window.document.querySelector('input[aria-label="付款金额（美元）"]');
      const propsKey = Object.keys(cardInput).find((k) => k.startsWith('__reactProps$'));
      await act(async () => {
        cardInput.value = '14.74';
        cardInput[propsKey].onChange({ target: cardInput });
      });
      expect(env.dom.window.document.querySelector('.global-pay-summary')?.textContent).not.toContain('活动赠送');

      await act(async () => {
        cardInput.value = '14.75';
        cardInput[propsKey].onChange({ target: cardInput });
      });
      expect(env.dom.window.document.querySelector('.global-pay-summary')?.textContent).toContain('+¥5.00');
    } finally {
      await env.cleanup();
    }
  });

  it('does not show false bonus when USD * rate rounds to ¥100.00 display but stays below ¥100 raw', async () => {
    const fakeFetch = async (input) => {
      const url = new URL(String(input), 'https://beeftv.cn');
      if (url.pathname === '/api/status') return Response.json(VALID_STATUS);
      if (url.pathname === '/api/user/topup/info') {
        return Response.json({
          success: true,
          data: {
            enable_online_topup: false,
            enable_anyway_topup: true,
            anyway_card: {
              payment_currency: 'USD',
              credit_currency: 'CNY',
              min_amount: 5,
              max_amount: 10000,
              usd_cny_rate: '6.7794',
            },
            min_topup: 20,
            topup_bonus: {
              enabled: true,
              tiers: [{ threshold: 100, bonus: 5 }],
            },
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
      await flushTimersAndMicrotasks(60);

      // 14.75 * 6.7794 = 99.99615 -> displays ¥100.00 but backend truncates < 100 * 500000, so no bonus.
      const cardInput = env.dom.window.document.querySelector('input[aria-label="付款金额（美元）"]');
      const propsKey = Object.keys(cardInput).find((k) => k.startsWith('__reactProps$'));
      await act(async () => {
        cardInput.value = '14.75';
        cardInput[propsKey].onChange({ target: cardInput });
      });
      const summaryText = env.dom.window.document.querySelector('.global-pay-summary')?.textContent;
      expect(summaryText).toContain('¥100.00');
      expect(summaryText).not.toContain('活动赠送');
    } finally {
      await env.cleanup();
    }
  });

  it('shows manual check button for pending anyway card orders and handles success, expired, and 429', async () => {
    const reconcileCalls = [];
    let mode = 'success';
    let settled = false;
    const tradeNo = 'enterprise_card_manual_check_001';

    const fakeFetch = async (input, init) => {
      const url = new URL(String(input), 'https://beeftv.cn');
      if (url.pathname === '/api/status') return Response.json(VALID_STATUS);
      if (url.pathname === '/api/user/topup/info') {
        return Response.json({
          success: true,
          data: {
            enable_online_topup: false,
            enable_anyway_topup: true,
            anyway_card: {
              payment_currency: 'USD',
              credit_currency: 'CNY',
              min_amount: 5,
              max_amount: 10000,
              usd_cny_rate: '6.7814',
            },
            pay_methods: [],
          },
        });
      }
      if (url.pathname === '/api/user/topup/self') {
        return Response.json({
          success: true,
          data: {
            items: [
              {
                id: 99,
                trade_no: tradeNo,
                payment_method: 'anyway',
                payment_currency: 'USD',
                money: 20,
                credit_amount: 135.63,
                status: settled ? 'success' : 'pending',
                create_time: 1798131077,
              },
            ],
          },
        });
      }
      if (url.pathname === '/api/user/self') {
        return Response.json({
          success: true,
          data: { id: 7, quota: settled ? 72814000 : 0 },
        });
      }
      if (url.pathname === '/api/payments/enterprise/reconcile') {
        reconcileCalls.push(JSON.parse(init.body));
        if (mode === 'rate_limit') {
          return new Response(
            JSON.stringify({ success: false, message: 'Too many requests' }),
            { status: 429, headers: { 'Content-Type': 'application/json' } },
          );
        }
        if (mode === 'expired') {
          return Response.json({
            success: true,
            data: { status: 'expired', credited: false },
          });
        }
        settled = true;
        return Response.json({
          success: true,
          data: { status: 'success', credited: true },
        });
      }
      throw new Error(`Unexpected fetch: ${url.pathname}`);
    };

    const env = setupWalletDom(fakeFetch);
    try {
      await act(async () => {
        env.root.render(<EnterpriseWallet />);
      });
      await flushTimersAndMicrotasks(60);

      const getCheckBtn = () =>
        Array.from(env.dom.window.document.querySelectorAll('.workspace-order-check-btn')).find(
          (btn) => btn.textContent?.includes('已付款？查询到账'),
        );
      expect(getCheckBtn()).toBeTruthy();

      // 429 branch
      const realNow = Date.now;
      let fakeNow = realNow();
      Date.now = () => fakeNow;
      try {
        mode = 'rate_limit';
        await act(async () => {
          getCheckBtn().click();
        });
        await flushTimersAndMicrotasks(40);
        expect(env.dom.window.document.querySelector('.workspace-order-feedback')?.textContent).toContain('查询过于频繁');

        // Rapid second click within 21s cooldown shows local wait notice instead of burning another 429 call
        await act(async () => {
          getCheckBtn().click();
        });
        await flushTimersAndMicrotasks(20);
        expect(reconcileCalls).toHaveLength(1);
        expect(env.dom.window.document.querySelector('.workspace-order-feedback')?.textContent).toContain('刚刚已为您查询过');

        // expired branch (after cooldown)
        fakeNow += 22000;
        mode = 'expired';
        await act(async () => {
          getCheckBtn().click();
        });
        await flushTimersAndMicrotasks(40);
        expect(env.dom.window.document.querySelector('.workspace-order-feedback')?.textContent).toContain('已过期或未完成');

        // success branch -> refreshes orders and hides pending action buttons
        fakeNow += 22000;
        mode = 'success';
        await act(async () => {
          getCheckBtn().click();
        });
        await flushTimersAndMicrotasks(60);

        expect(reconcileCalls).toHaveLength(3);
        expect(reconcileCalls[0]).toEqual({ trade_no: tradeNo });
        expect(env.dom.window.document.querySelector('.workspace-order-feedback')?.textContent).toContain('充值已到账');
        expect(getCheckBtn()).toBeUndefined();
      } finally {
        Date.now = realNow;
      }
    } finally {
      await env.cleanup();
    }
  });
});
