import React, { act } from 'react';
import { createRoot } from 'react-dom/client';
import { Simulate } from 'react-dom/test-utils';
import { MemoryRouter } from 'react-router-dom';
import { describe, expect, spyOn, test } from 'bun:test';
import { JSDOM } from 'jsdom';
import { Toast } from '@douyinfe/semi-ui';
import { UserContext } from '../src/context/User';
import { StatusContext } from '../src/context/Status';
import { resetEnterpriseSiteCheck } from '../src/pages/Enterprise/enterprise-api';

function setupDom() {
  const dom = new JSDOM('<div id="root"></div>', {
    url: 'https://beeftv.cn/login',
  });
  dom.window.matchMedia = () => ({
    matches: false,
    media: '',
    onchange: null,
    addListener: () => {},
    removeListener: () => {},
    addEventListener: () => {},
    removeEventListener: () => {},
    dispatchEvent: () => false,
  });
  dom.window.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
  const keys = [
    'window',
    'document',
    'navigator',
    'HTMLElement',
    'SVGElement',
    'Element',
    'Node',
    'Event',
    'MouseEvent',
    'KeyboardEvent',
    'MutationObserver',
    'ResizeObserver',
    'localStorage',
    'sessionStorage',
    'getComputedStyle',
    'requestAnimationFrame',
    'cancelAnimationFrame',
    'fetch',
    'IS_REACT_ACT_ENVIRONMENT',
  ];
  const previous = Object.fromEntries(keys.map((k) => [k, globalThis[k]]));
  Object.assign(globalThis, {
    window: dom.window,
    document: dom.window.document,
    navigator: dom.window.navigator,
    HTMLElement: dom.window.HTMLElement,
    SVGElement: dom.window.SVGElement,
    Element: dom.window.Element,
    Node: dom.window.Node,
    Event: dom.window.Event,
    MouseEvent: dom.window.MouseEvent,
    KeyboardEvent: dom.window.KeyboardEvent,
    MutationObserver: dom.window.MutationObserver,
    ResizeObserver: dom.window.ResizeObserver,
    localStorage: dom.window.localStorage,
    sessionStorage: dom.window.sessionStorage,
    getComputedStyle: dom.window.getComputedStyle.bind(dom.window),
    requestAnimationFrame: (cb) => setTimeout(cb, 0),
    cancelAnimationFrame: clearTimeout,
    IS_REACT_ACT_ENVIRONMENT: true,
  });
  return {
    dom,
    restore() {
      Object.assign(globalThis, previous);
    },
  };
}

function setReactInputValue(input, value) {
  const setter = Object.getOwnPropertyDescriptor(
    window.HTMLInputElement.prototype,
    'value',
  ).set;
  const previousValue = input.value;
  setter.call(input, value);
  const tracker = input._valueTracker;
  if (tracker) {
    tracker.setValue(previousValue);
  }
  Simulate.change(input, { target: input });
}

describe('LoginForm 429 and auth error feedback', () => {
  test('surfaces a single Retry-After rate-limit toast on HTTP 429 instead of wrong-password copy', async () => {
    const env = setupDom();
    const toastSpy = spyOn(Toast, 'error').mockImplementation(() => '');
    let mode = '429';
    globalThis.fetch = async (path) => {
      if (path === '/api/status') {
        return new Response(
          JSON.stringify({
            success: true,
            data: {
              site_context: { market: 'enterprise', site_variant: 'beeftv' },
              quota_per_unit: 500000,
              turnstile_check: false,
              tencent_captcha_check: false,
              user_agreement_enabled: false,
              privacy_policy_enabled: false,
            },
          }),
        );
      }
      if (String(path).startsWith('/api/user/login')) {
        if (mode === '429') {
          return new Response('', {
            status: 429,
            headers: { 'Retry-After': '540' },
          });
        }
        if (mode === 'banned') {
          return new Response(
            JSON.stringify({
              success: false,
              message: '用户已被封禁',
            }),
            { status: 200 },
          );
        }
        return new Response(
          JSON.stringify({
            success: false,
            message: '用户名或密码错误',
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({ success: true, data: {} }));
    };

    resetEnterpriseSiteCheck();
    const { default: LoginForm } = await import(
      '../src/pages/Enterprise/Overseas/LoginForm.jsx'
    );
    const root = createRoot(env.dom.window.document.querySelector('#root'));

    try {
      await act(async () => {
        root.render(
          <StatusContext.Provider
            value={[
              {
                status: {
                  turnstile_check: false,
                  tencent_captcha_check: false,
                  user_agreement_enabled: false,
                  privacy_policy_enabled: false,
                },
              },
              () => {},
            ]}
          >
            <UserContext.Provider value={[{ user: null }, () => {}]}>
              <MemoryRouter initialEntries={['/login']}>
                <LoginForm />
              </MemoryRouter>
            </UserContext.Provider>
          </StatusContext.Provider>,
        );
      });

      const usernameInput = env.dom.window.document.querySelector(
        'input[name="username"]',
      );
      const passwordInput = env.dom.window.document.querySelector(
        'input[name="password"]',
      );
      const submitButton = env.dom.window.document.querySelector(
        'button[type="submit"]',
      );

      await act(async () => {
        setReactInputValue(usernameInput, '1960302075@qq.com');
        setReactInputValue(passwordInput, '88888888');
      });

      await act(async () => {
        submitButton.click();
      });

      expect(toastSpy).toHaveBeenCalledTimes(1);
      const firstToast = String(toastSpy.mock.calls[0][0]);
      expect(firstToast).toContain('操作过于频繁，请在 9 分钟后重试。');
      expect(firstToast).not.toContain('请核对账号和密码');

      toastSpy.mockClear();
      mode = 'wrong_password';
      await act(async () => {
        env.dom.window.document.querySelector('button[type="submit"]').click();
        await new Promise((r) => setTimeout(r, 0));
      });

      expect(toastSpy).toHaveBeenCalledTimes(1);
      expect(String(toastSpy.mock.calls[0][0])).toContain('用户名或密码错误');
      expect(String(toastSpy.mock.calls[0][0])).not.toContain('封禁');

      toastSpy.mockClear();
      mode = 'banned';
      await act(async () => {
        env.dom.window.document.querySelector('button[type="submit"]').click();
        await new Promise((r) => setTimeout(r, 0));
      });

      expect(toastSpy).toHaveBeenCalledTimes(1);
      expect(String(toastSpy.mock.calls[0][0])).toContain('用户已被封禁');
    } finally {
      await act(async () => {
        root.unmount();
      });
      toastSpy.mockRestore();
      resetEnterpriseSiteCheck();
      env.restore();
    }
  });
});
