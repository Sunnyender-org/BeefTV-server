import React, { act } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, test } from 'bun:test';
import { JSDOM } from 'jsdom';
import RouteErrorBoundary from './RouteErrorBoundary';

function withDom(run) {
  const dom = new JSDOM("<div id='root'></div>", {
    url: 'https://beeftv.cn/console/admin/log',
  });
  const keys = ['window', 'document', 'IS_REACT_ACT_ENVIRONMENT'];
  const original = Object.fromEntries(keys.map((key) => [key, globalThis[key]]));
  const originalConsoleError = console.error;
  console.error = () => {};
  Object.assign(globalThis, {
    window: dom.window,
    document: dom.window.document,
    IS_REACT_ACT_ENVIRONMENT: true,
  });
  const root = createRoot(document.querySelector('#root'));
  return Promise.resolve()
    .then(() => run({ root, dom }))
    .finally(async () => {
      await act(async () => root.unmount());
      console.error = originalConsoleError;
      Object.assign(globalThis, original);
      dom.window.close();
    });
}

function ThrowOnRender({ error }) {
  throw error;
}

test('RouteErrorBoundary catches chunk load errors, triggers recovery, and shows reload fallback instead of white screen', async () => {
  await withDom(async ({ root }) => {
    const recovered = [];
    let reloaded = 0;
    const chunkError = new TypeError(
      'Failed to fetch dynamically imported module: https://beeftv.cn/account-ui/assets/index-NqOeVBDs.js',
    );

    await act(async () => {
      root.render(
        <RouteErrorBoundary
          resetKey='/console/admin/log'
          onRecover={(err) => recovered.push(err)}
          onReload={() => {
            reloaded += 1;
          }}
        >
          <ThrowOnRender error={chunkError} />
        </RouteErrorBoundary>,
      );
    });

    expect(recovered).toEqual([chunkError]);
    const alert = document.querySelector("[role='alert']");
    expect(alert?.textContent).toContain('页面资源加载失败');
    const reloadButton = Array.from(document.querySelectorAll('button')).find(
      (btn) => btn.textContent === '重新加载',
    );
    const retryButton = Array.from(document.querySelectorAll('button')).find(
      (btn) => btn.textContent === '重试',
    );
    expect(reloadButton).toBeTruthy();
    expect(retryButton).toBeUndefined();
    await act(async () => {
      reloadButton.click();
    });
    expect(reloaded).toBe(1);
  });
});

test('RouteErrorBoundary resets automatically when route resetKey changes and recovers cleanly', async () => {
  await withDom(async ({ root }) => {
    await act(async () => {
      root.render(
        <RouteErrorBoundary resetKey='/console/admin/log' onRecover={() => false}>
          <ThrowOnRender error={new Error('boom')} />
        </RouteErrorBoundary>,
      );
    });
    expect(document.querySelector("[role='alert']")?.textContent).toContain(
      '页面暂时无法显示',
    );

    await act(async () => {
      root.render(
        <RouteErrorBoundary resetKey='/console/business' onRecover={() => false}>
          <div id='healthy-page'>经营复盘</div>
        </RouteErrorBoundary>,
      );
    });
    expect(document.querySelector("[role='alert']")).toBeNull();
    expect(document.querySelector('#healthy-page')?.textContent).toBe('经营复盘');
  });
});

test('RouteErrorBoundary retry button clears error state and re-renders children', async () => {
  await withDom(async ({ root }) => {
    let shouldThrow = true;
    function FlakyPage() {
      if (shouldThrow) throw new Error('transient');
      return <div id='recovered-page'>已恢复</div>;
    }

    await act(async () => {
      root.render(
        <RouteErrorBoundary resetKey='/console/user' onRecover={() => false}>
          <FlakyPage />
        </RouteErrorBoundary>,
      );
    });
    expect(document.querySelector("[role='alert']")).toBeTruthy();

    shouldThrow = false;
    const retryButton = Array.from(document.querySelectorAll('button')).find(
      (btn) => btn.textContent === '重试',
    );
    expect(retryButton).toBeTruthy();
    await act(async () => {
      retryButton.click();
    });
    expect(document.querySelector('#recovered-page')?.textContent).toBe('已恢复');
  });
});
