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
