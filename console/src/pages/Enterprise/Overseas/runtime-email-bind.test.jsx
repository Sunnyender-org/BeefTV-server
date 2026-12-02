import React, { act } from 'react';
import { describe, expect, mock, test } from 'bun:test';
import { createRoot } from 'react-dom/client';
import { JSDOM } from 'jsdom';
import { resetEnterpriseSiteCheck } from '../enterprise-api';
import {
  EMAIL_BIND_CONFIRM_URL,
  EMAIL_BIND_RESEND_URL,
  EMAIL_BIND_START_URL,
  EMPTY_EMAIL_BIND_FLOW,
  applyEmailBindConfirmResponse,
  applyEmailBindSendResponse,
  buildEmailBindConfirmRequest,
  buildEmailBindSendRequest,
} from '../../../helpers/email-bind-flow';
import EmailBindModal from '../../../components/settings/personal/modals/EmailBindModal.jsx';

async function flush(ms = 30) {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, ms));
  });
}

function setupDomEnv(fakeFetch) {
  const dom = new JSDOM('<div id="root"></div>', {
    url: 'https://beeftv.cn/console/account',
  });
  const keys = [
    'window',
    'document',
    'location',
    'navigator',
    'HTMLElement',
    'Node',
    'Event',
    'MouseEvent',
    'KeyboardEvent',
    'InputEvent',
    'MutationObserver',
    'getComputedStyle',
    'requestAnimationFrame',
    'cancelAnimationFrame',
    'localStorage',
    'sessionStorage',
    'fetch',
    'IS_REACT_ACT_ENVIRONMENT',
  ];
  const previous = Object.fromEntries(keys.map((k) => [k, globalThis[k]]));

  dom.window.matchMedia =
    dom.window.matchMedia ||
    (() => ({
      matches: false,
      addListener: () => {},
      removeListener: () => {},
      addEventListener: () => {},
      removeEventListener: () => {},
      dispatchEvent: () => false,
    }));

  const wrappedFetch = async (path, options) => {
    if (path === '/api/status') {
      return new Response(
        JSON.stringify({
          success: true,
          data: {
            site_context: { market: 'enterprise', site_variant: 'beeftv' },
            quota_per_unit: 500000,
          },
        }),
        { headers: { 'Content-Type': 'application/json' } },
      );
    }
    return fakeFetch(path, options);
  };

  Object.assign(globalThis, {
    window: dom.window,
    document: dom.window.document,
    location: dom.window.location,
    navigator: dom.window.navigator,
    HTMLElement: dom.window.HTMLElement,
    Node: dom.window.Node,
    Event: dom.window.Event,
    MouseEvent: dom.window.MouseEvent,
    KeyboardEvent: dom.window.KeyboardEvent,
    InputEvent: dom.window.InputEvent,
    MutationObserver: dom.window.MutationObserver,
    getComputedStyle: dom.window.getComputedStyle.bind(dom.window),
    requestAnimationFrame: (cb) => setTimeout(cb, 0),
    cancelAnimationFrame: (id) => clearTimeout(id),
    localStorage: dom.window.localStorage,
    sessionStorage: dom.window.sessionStorage,
    fetch: wrappedFetch,
    IS_REACT_ACT_ENVIRONMENT: true,
  });
  dom.window.fetch = wrappedFetch;
  dom.window.localStorage.setItem(
    'user',
    JSON.stringify({ id: 42, username: 'tester', email: 'current@example.com' }),
  );
  resetEnterpriseSiteCheck();

  return {
    dom,
    cleanup() {
      resetEnterpriseSiteCheck();
      Object.assign(globalThis, previous);
      dom.window.close();
    },
  };
}

describe('Enterprise runtime email-bind transport', () => {
  test('preserves top-level flow_token and old_email_required across start -> confirm rebind flow', async () => {
    const calls = [];
    const { cleanup } = setupDomEnv(async (path, options) => {
      const body = options?.body ? JSON.parse(options.body) : undefined;
      calls.push({ path, method: options?.method, body });
      if (path === EMAIL_BIND_START_URL) {
        return new Response(
          JSON.stringify({
            success: true,
            message: '',
            flow_token: 'flow_tok_123',
            email: 'new@example.com',
            current_email: '***@example.com',
            old_email_required: true,
            expires_in: 300,
            retry_after: 60,
          }),
          { headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (path === EMAIL_BIND_CONFIRM_URL) {
        return new Response(
          JSON.stringify({ success: true, message: '' }),
          { headers: { 'Content-Type': 'application/json' } },
        );
      }
      throw new Error(`unexpected path: ${path}`);
    });

    try {
      const { API } = await import('./runtime.js');
      const startReq = buildEmailBindSendRequest({
        flow: EMPTY_EMAIL_BIND_FLOW,
        email: 'new@example.com',
      });
      const startRes = await API.post(startReq.url, startReq.body);
      const started = applyEmailBindSendResponse(
        startRes.data,
        EMPTY_EMAIL_BIND_FLOW,
      );

      expect(started.success).toBe(true);
      expect(started.flow).toEqual({
        token: 'flow_tok_123',
        email: 'new@example.com',
        oldRequired: true,
        currentEmail: '***@example.com',
      });
      expect(started.retryAfter).toBe(60);

      const confirmReq = buildEmailBindConfirmRequest({
        flow: started.flow,
        email: 'new@example.com',
        code: '111222',
        oldCode: '333444',
      });
      const confirmRes = await API.post(confirmReq.url, confirmReq.body);
      const confirmed = applyEmailBindConfirmResponse(confirmRes.data);

      expect(confirmed.success).toBe(true);
      expect(confirmed.flow).toEqual(EMPTY_EMAIL_BIND_FLOW);
      expect(calls).toEqual([
        {
          path: EMAIL_BIND_START_URL,
          method: 'POST',
          body: { email: 'new@example.com' },
        },
        {
          path: EMAIL_BIND_CONFIRM_URL,
          method: 'POST',
          body: {
            flow_token: 'flow_tok_123',
            email: 'new@example.com',
            code: '111222',
            old_code: '333444',
          },
        },
      ]);
    } finally {
      cleanup();
    }
  });

  test('returns structured HTTP 200 success=false payloads without throwing for email-bind endpoints', async () => {
    const { cleanup } = setupDomEnv(async (path) => {
      if (path === EMAIL_BIND_RESEND_URL) {
        return new Response(
          JSON.stringify({
            success: false,
            expired: true,
            message: '绑定请求不存在或已过期，请重新发起',
          }),
          { headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (path === EMAIL_BIND_CONFIRM_URL) {
        return new Response(
          JSON.stringify({
            success: false,
            old_email_required: true,
            current_email: '***@example.com',
            message: '更换邮箱需要验证当前邮箱：请先获取当前邮箱的验证码，并在 old_code 中提交',
          }),
          { headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (path === '/api/token/') {
        return new Response(
          JSON.stringify({ success: false, message: 'token update failed' }),
          { headers: { 'Content-Type': 'application/json' } },
        );
      }
      throw new Error(`unexpected path: ${path}`);
    });

    try {
      const { API } = await import('./runtime.js');
      const resendRes = await API.post(EMAIL_BIND_RESEND_URL, {
        flow_token: 'stale',
      });
      const resendApplied = applyEmailBindSendResponse(resendRes.data, {
        token: 'stale',
        email: 'new@example.com',
        oldRequired: true,
        currentEmail: '***@example.com',
      });
      expect(resendApplied.success).toBe(false);
      expect(resendApplied.flow).toEqual(EMPTY_EMAIL_BIND_FLOW);
      expect(resendApplied.message).toBe('绑定请求不存在或已过期，请重新发起');

      const confirmRes = await API.post(EMAIL_BIND_CONFIRM_URL, {
        flow_token: 'tok',
        email: 'new@example.com',
        code: '123456',
      });
      const confirmApplied = applyEmailBindConfirmResponse(confirmRes.data);
      expect(confirmApplied.success).toBe(false);
      expect(confirmApplied.oldRequired).toBe(true);
      expect(confirmApplied.currentEmail).toBe('***@example.com');

      // Other endpoints keep enterpriseRequest throw-on-error semantics.
      await expect(API.put('/api/token/', { id: 1 })).rejects.toThrow(
        'token update failed',
      );
    } finally {
      cleanup();
    }
  });

  test('surfaces backend HTTP 429 and 502 HTML errors on email-bind routes', async () => {
    let mode = 'json429';
    const { cleanup } = setupDomEnv(async (path) => {
      expect(path).toBe(EMAIL_BIND_START_URL);
      if (mode === 'json429') {
        return new Response(
          JSON.stringify({
            success: false,
            message: '发送过于频繁，请等待 23 秒后再试',
          }),
          { status: 429, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (mode === 'text429') {
        return new Response('Too Many Requests', {
          status: 429,
          headers: { 'Content-Type': 'text/plain', 'Retry-After': '45' },
        });
      }
      return new Response('<html>502 Bad Gateway</html>', {
        status: 502,
        headers: { 'Content-Type': 'text/html; charset=utf-8' },
      });
    });

    try {
      const { API } = await import('./runtime.js');
      await expect(
        API.post(EMAIL_BIND_START_URL, { email: 'new@example.com' }),
      ).rejects.toMatchObject({
        status: 429,
        message: '发送过于频繁，请等待 23 秒后再试',
      });

      mode = 'text429';
      await expect(
        API.post(EMAIL_BIND_START_URL, { email: 'new@example.com' }),
      ).rejects.toMatchObject({
        status: 429,
        retryAfter: '45',
        message: '操作过于频繁，请在 45 秒后重试。',
      });

      mode = 'html502';
      await expect(
        API.post(EMAIL_BIND_START_URL, { email: 'new@example.com' }),
      ).rejects.toMatchObject({
        status: 502,
        message: '服务暂时不可用（HTTP 502），请稍后重试。',
      });
    } finally {
      cleanup();
    }
  });
});

describe('EmailBindModal interactive DOM', () => {
  test('renders controlled email input, dual verification fields when replacing an existing address, and invokes send/confirm handlers', async () => {
    const { dom, cleanup } = setupDomEnv(async () => new Response('{}'));
    const root = createRoot(dom.window.document.querySelector('#root'));
    const onSend = mock();
    const onConfirm = mock();

    try {
      await act(async () => {
        root.render(
          <EmailBindModal
            t={(v) => v}
            showEmailBindModal={true}
            setShowEmailBindModal={() => {}}
            inputs={{
              email: 'updated@example.com',
              email_verification_code: '111222',
              email_verification_code_old: '333444',
            }}
            handleInputChange={() => {}}
            sendVerificationCode={onSend}
            bindEmail={onConfirm}
            emailBindFlow={{
              token: 'flow_tok_123',
              email: 'updated@example.com',
              oldRequired: true,
              currentEmail: '***@example.com',
            }}
            disableButton={false}
            loading={false}
            countdown={60}
          />,
        );
      });
      await flush(30);

      const emailInput = dom.window.document.querySelector('input[name="email"]');
      const newCodeInput = dom.window.document.querySelector(
        'input[name="email_verification_code"]',
      );
      const oldCodeInput = dom.window.document.querySelector(
        'input[name="email_verification_code_old"]',
      );

      expect(emailInput?.value).toBe('updated@example.com');
      expect(newCodeInput?.placeholder).toBe('新邮箱验证码');
      expect(newCodeInput?.value).toBe('111222');
      expect(oldCodeInput?.placeholder).toBe('当前邮箱验证码');
      expect(oldCodeInput?.value).toBe('333444');
      expect(dom.window.document.body.textContent).toContain('***@example.com');

      const sendButton = [...dom.window.document.querySelectorAll('button')].find(
        (btn) => btn.textContent?.includes('获取验证码'),
      );
      const okButton = [
        ...dom.window.document.querySelectorAll('.semi-modal-footer button'),
      ].at(-1);
      expect(sendButton).toBeTruthy();
      expect(okButton).toBeTruthy();

      await act(async () => {
        sendButton.click();
        okButton.click();
      });
      expect(onSend).toHaveBeenCalledTimes(1);
      expect(onConfirm).toHaveBeenCalledTimes(1);
    } finally {
      await act(async () => {
        root.unmount();
      });
      cleanup();
    }
  });
});
