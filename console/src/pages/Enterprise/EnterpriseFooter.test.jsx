import React, { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { expect, test } from 'bun:test';
import { JSDOM } from 'jsdom';
import EnterpriseFooter from './EnterpriseFooter';
import GlobalAuthFrame from './Overseas/GlobalAuthFrame';
import { isBeefTVCNHost } from '../../helpers/site-brand';

test('isBeefTVCNHost admits only beeftv.cn and www.beeftv.cn', () => {
  expect(isBeefTVCNHost('beeftv.cn')).toBe(true);
  expect(isBeefTVCNHost('www.beeftv.cn')).toBe(true);
  expect(isBeefTVCNHost('BEEFTV.CN.')).toBe(true);
  expect(isBeefTVCNHost('beeftv.app')).toBe(false);
  expect(isBeefTVCNHost('www.beeftv.app')).toBe(false);
  expect(isBeefTVCNHost('beeftv.cn.evil.test')).toBe(false);
  expect(isBeefTVCNHost('localhost')).toBe(false);
});

test('EnterpriseFooter shows ICP filing only on beeftv.cn hosts', async () => {
  for (const [url, expectICP] of [
    ['https://beeftv.cn/privacy-policy', true],
    ['https://www.beeftv.cn/privacy-policy', true],
    ['https://beeftv.app/privacy-policy', false],
  ]) {
    const dom = new JSDOM("<div id='root'></div>", { url });
    const keys = ['window', 'document', 'IS_REACT_ACT_ENVIRONMENT'];
    const original = Object.fromEntries(keys.map((key) => [key, globalThis[key]]));
    Object.assign(globalThis, {
      window: dom.window,
      document: dom.window.document,
      IS_REACT_ACT_ENVIRONMENT: true,
    });
    const root = createRoot(document.querySelector('#root'));
    try {
      await act(async () => {
        root.render(
          <MemoryRouter initialEntries={['/privacy-policy']}>
            <EnterpriseFooter />
          </MemoryRouter>,
        );
      });
      const icpLink = document.querySelector(".ent-footer-bottom a[href='https://beian.miit.gov.cn/']");
      const sourceLink = document.querySelector(".ent-footer-bottom a[href='https://github.com/Sunnyender-org/BeefTV-server']");
      const upstreamLink = document.querySelector(".ent-footer-bottom a[href='https://github.com/QuantumNous/new-api']");
      expect(sourceLink?.textContent).toContain('AGPL-3.0');
      expect(upstreamLink?.textContent).toContain('New API');
      if (expectICP) {
        expect(icpLink?.textContent).toBe('沪ICP备2026063390号-1');
        expect(document.querySelector('.ent-footer-bottom')?.textContent).toContain('上海博文思智能科技有限公司');
      } else {
        expect(icpLink).toBeNull();
        expect(document.querySelector('.ent-footer-bottom')?.textContent).not.toContain('沪ICP备2026063390号-1');
        expect(document.querySelector('.ent-footer-bottom')?.textContent).toContain('© BeefTV');
      }
    } finally {
      await act(async () => root.unmount());
      Object.assign(globalThis, original);
      dom.window.close();
    }
  }
});

test('GlobalAuthFrame renders AGPL-3.0 corresponding source and QuantumNous attribution links', async () => {
  const dom = new JSDOM("<div id='root'></div>", { url: 'https://beeftv.cn/login' });
  const keys = ['window', 'document', 'IS_REACT_ACT_ENVIRONMENT'];
  const original = Object.fromEntries(keys.map((key) => [key, globalThis[key]]));
  Object.assign(globalThis, {
    window: dom.window,
    document: dom.window.document,
    IS_REACT_ACT_ENVIRONMENT: true,
  });
  const root = createRoot(document.querySelector('#root'));
  try {
    await act(async () => {
      root.render(
        <MemoryRouter initialEntries={['/login']}>
          <GlobalAuthFrame mode='login'>
            <div>form</div>
          </GlobalAuthFrame>
        </MemoryRouter>,
      );
    });
    const sourceLink = document.querySelector(".enterprise-auth-source a[href='https://github.com/Sunnyender-org/BeefTV-server']");
    const upstreamLink = document.querySelector(".enterprise-auth-source a[href='https://github.com/QuantumNous/new-api']");
    expect(sourceLink?.textContent).toContain('AGPL-3.0');
    expect(upstreamLink?.textContent).toContain('New API');
  } finally {
    await act(async () => root.unmount());
    Object.assign(globalThis, original);
    dom.window.close();
  }
});

test('EnterpriseFooter and GlobalPublicHeader omit /help and render English labels on beeftv.ai while keeping /help on beeftv.cn', async () => {
  // Other Enterprise tests call process-wide mock.module('react-i18next'), so verify
  // real i18next rendering inside a clean child process (matching BalanceAlertCard.test.jsx).
  const script = `
    import React, { act } from 'react';
    import { createRoot } from 'react-dom/client';
    import { MemoryRouter } from 'react-router-dom';
    import { JSDOM } from 'jsdom';
    import EnterpriseFooter from './src/pages/Enterprise/EnterpriseFooter.jsx';
    import GlobalPublicHeader from './src/pages/Enterprise/Overseas/GlobalPublicHeader.jsx';
    import enLocale from './src/i18n/locales/en.json';
    import i18n from './src/i18n/i18n.js';

    await i18n.changeLanguage('en');
    for (const [url, expectHelp] of [
      ['https://beeftv.ai/console', false],
      ['https://beeftv.cn/console', true],
    ]) {
      const dom = new JSDOM("<div id='root'></div>", { url });
      Object.assign(globalThis, {
        window: dom.window,
        document: dom.window.document,
        IS_REACT_ACT_ENVIRONMENT: true,
      });
      const root = createRoot(document.querySelector('#root'));
      await act(async () => {
        root.render(
          React.createElement(
            MemoryRouter,
            { initialEntries: ['/console'] },
            React.createElement(GlobalPublicHeader, { pathname: '/console' }),
            React.createElement(EnterpriseFooter),
          ),
        );
      });
      const helpLinks = document.querySelectorAll("a[href='/help']");
      if (expectHelp) {
        if (helpLinks.length !== 2) throw new Error('expected 2 /help links on beeftv.cn, got ' + helpLinks.length);
      } else {
        if (helpLinks.length !== 0) throw new Error('expected 0 /help links on beeftv.ai, got ' + helpLinks.length);
        if (!document.querySelector("footer a[href='https://github.com/glanderness/BeefTV#readme']")) {
          throw new Error('missing GitHub README docs link in footer');
        }
        const headerText = document.querySelector('header')?.textContent || '';
        for (const k of ['模型与价格', '用户指南', '我的账号']) {
          if (!headerText.includes(enLocale.translation[k])) {
            throw new Error('missing header translation for ' + k + ' in ' + headerText);
          }
        }
        if (/[\\u4e00-\\u9fff]/.test(headerText)) {
          throw new Error('unexpected CJK in header: ' + headerText);
        }
        const footerText = document.querySelector('footer')?.textContent || '';
        for (const k of ['模型与价格', '用户指南', '我的账号', '服务条款', '隐私说明', '服务端开源代码', '扫码添加 Lucas，备注 BeefTV']) {
          if (!footerText.includes(enLocale.translation[k])) {
            throw new Error('missing footer translation for ' + k + ' in ' + footerText);
          }
        }
        const navLabels = [...document.querySelectorAll('footer nav')].map((n) => n.getAttribute('aria-label'));
        for (const k of ['页脚导航', '条款']) {
          if (!navLabels.includes(enLocale.translation[k])) {
            throw new Error('missing footer nav aria-label for ' + k + ' in ' + JSON.stringify(navLabels));
          }
        }
      }
      await act(async () => root.unmount());
      dom.window.close();
    }
  `;
  const result = Bun.spawnSync([process.execPath, '-e', script], {
    cwd: new URL('../../../', import.meta.url).pathname,
    stdout: 'pipe',
    stderr: 'pipe',
  });
  if (result.exitCode !== 0) {
    throw new Error(result.stderr.toString() || result.stdout.toString() || 'child process failed');
  }
  expect(result.exitCode).toBe(0);
});
