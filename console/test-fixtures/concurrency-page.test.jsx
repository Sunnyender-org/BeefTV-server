import { describe, expect, it } from 'bun:test';
import React, { act } from 'react';
import { createRoot } from 'react-dom/client';
import { JSDOM } from 'jsdom';

describe('ConcurrencyPage', () => {
  it('loads global controls, model table, and user overrides, saves model rules, and locks non-root global controls', async () => {
    const dom = new JSDOM('<!doctype html><html><body><div id="root"></div></body></html>', {
      url: 'https://beeftv.cn/console/concurrency',
    });
    const keys = [
      'window',
      'document',
      'navigator',
      'HTMLElement',
      'Element',
      'Node',
      'SVGElement',
      'HTMLInputElement',
      'getComputedStyle',
      'requestAnimationFrame',
      'cancelAnimationFrame',
      'ResizeObserver',
      'MutationObserver',
      'localStorage',
      'sessionStorage',
      'IS_REACT_ACT_ENVIRONMENT',
    ];
    const previous = Object.fromEntries(keys.map(k => [k, globalThis[k]]));
    globalThis.window = dom.window;
    globalThis.document = dom.window.document;
    globalThis.navigator = dom.window.navigator;
    globalThis.HTMLElement = dom.window.HTMLElement;
    globalThis.Element = dom.window.Element;
    globalThis.Node = dom.window.Node;
    globalThis.SVGElement = dom.window.SVGElement;
    globalThis.HTMLInputElement = dom.window.HTMLInputElement;
    globalThis.getComputedStyle = dom.window.getComputedStyle.bind(dom.window);
    globalThis.requestAnimationFrame = cb => setTimeout(() => cb(Date.now()), 0);
    globalThis.cancelAnimationFrame = id => clearTimeout(id);
    globalThis.ResizeObserver = class {
      observe() {}
      unobserve() {}
      disconnect() {}
    };
    globalThis.MutationObserver = dom.window.MutationObserver;
    globalThis.localStorage = dom.window.localStorage;
    globalThis.sessionStorage = dom.window.sessionStorage;
    globalThis.IS_REACT_ACT_ENVIRONMENT = true;
    dom.window.matchMedia = () => ({
      matches: false,
      media: '',
      onchange: null,
      addListener() {},
      removeListener() {},
      addEventListener() {},
      removeEventListener() {},
      dispatchEvent() {
        return false;
      },
    });
    if (dom.window.HTMLCanvasElement) {
      dom.window.HTMLCanvasElement.prototype.getContext = () => ({
        fillStyle: '',
        fillRect() {},
        clearRect() {},
        getImageData: () => ({ data: [] }),
        putImageData() {},
        createImageData: () => [],
        setTransform() {},
        drawImage() {},
        save() {},
        restore() {},
        beginPath() {},
        moveTo() {},
        lineTo() {},
        closePath() {},
        stroke() {},
        translate() {},
        scale() {},
        rotate() {},
        arc() {},
        fill() {},
        measureText: () => ({ width: 0 }),
        transform() {},
        rect() {},
        clip() {},
      });
    }

    const { StatusContext } = await import('../src/context/Status');
    const { API } = await import('../src/helpers/api');
    const { default: ConcurrencyPage } = await import('../src/pages/Concurrency/index.jsx');

    const requests = [];
    let isRoot = true;
    const prevAdapter = API.defaults.adapter;
    API.defaults.adapter = async config => {
      const url = String(config.url || '');
      const method = String(config.method || 'GET').toUpperCase();
      const body = config.data
        ? typeof config.data === 'string'
          ? JSON.parse(config.data)
          : config.data
        : undefined;
      requests.push({ method, url, body });

      if (url.includes('/api/admin/external-api-concurrency') && method === 'GET') {
        return {
          status: 200,
          statusText: 'OK',
          headers: {},
          config,
          data: {
            success: true,
            data: {
              global: {
                external_api_disabled: false,
                manual_token_creation_disabled: false,
                max_concurrent_per_user: 5,
                image_ipm_per_user: 20,
                request_rpm_per_user: 20,
                can_edit_global_switches: isRoot,
                can_edit_global_limits: isRoot,
                can_edit_model_limits: isRoot,
              },
              models: [
                {
                  model: 'video-depth-anything-small-beeftv',
                  display_name: 'Video Depth Anything Small',
                  category: 'video',
                  self_hosted: true,
                  external_api_blocked: false,
                  channel_external_api_disabled: false,
                  max_concurrent: 30,
                  request_rpm: 120,
                  effective_max_concurrent: 30,
                  effective_request_rpm: 120,
                  user_override_count: 1,
                },
                {
                  model: 'deepseek-v4.1-flash',
                  display_name: 'DeepSeek V4.1 Flash',
                  category: 'text',
                  self_hosted: false,
                  external_api_blocked: false,
                  channel_external_api_disabled: false,
                  max_concurrent: 0,
                  request_rpm: 0,
                  effective_max_concurrent: 5,
                  effective_request_rpm: 20,
                  user_override_count: 0,
                },
              ],
              user_overrides: [
                {
                  id: 90,
                  username: 'vip_depth',
                  display_name: 'VIP 客户',
                  email: 'vip@example.com',
                  role: 1,
                  group: '企业',
                  status: 1,
                  can_manage: true,
                  relay_max_concurrent: 50,
                  external_api_max_concurrent: 0,
                  external_api_image_ipm: 0,
                  external_api_request_rpm: 0,
                  external_api_model_limits: {
                    'video-depth-anything-small-beeftv': {
                      max_concurrent: 50,
                      request_rpm: 120,
                    },
                  },
                },
              ],
            },
          },
        };
      }
      if (url.includes('/api/admin/external-api-concurrency/models') && method === 'PUT') {
        return {
          status: 200,
          statusText: 'OK',
          headers: {},
          config,
          data: { success: true, data: body },
        };
      }
      return { status: 200, statusText: 'OK', headers: {}, config, data: { success: true, data: {} } };
    };

    const root = createRoot(dom.window.document.getElementById('root'));
    try {
      await act(async () => {
        root.render(
          <StatusContext.Provider value={[{ status: {} }, () => {}]}>
            <ConcurrencyPage />
          </StatusContext.Provider>,
        );
      });
      await act(async () => {
        await new Promise(resolve => setTimeout(resolve, 60));
      });

      const text = dom.window.document.body.textContent;
      expect(text).toContain('并发管理');
      expect(text).toContain('全站外部 API');
      expect(text).toContain('自部署');
      expect(text).toContain('商业模型');
      expect(text).toContain('已单独设置');
      expect(text).toContain('video-depth-anything-small-beeftv');
      expect(text).toContain('30 并发');
      expect(text).toContain('120 次/分');
      expect(text).toContain('deepseek-v4.1-flash');

      // Filter by commercial scope tab hides self-hosted row in the models table.
      const commercialTab = Array.from(dom.window.document.querySelectorAll('button[role="tab"]')).find(
        b => b.textContent?.includes('商业模型'),
      );
      expect(commercialTab).toBeTruthy();
      await act(async () => {
        commercialTab.click();
        await new Promise(resolve => setTimeout(resolve, 25));
      });
      const modelsTbodyText =
        dom.window.document.querySelectorAll('.semi-table-tbody')[0]?.textContent || '';
      expect(modelsTbodyText).not.toContain('video-depth-anything-small-beeftv');
      expect(modelsTbodyText).toContain('deepseek-v4.1-flash');

      // Return to all models and test inline row edit -> PUT.
      const allTab = Array.from(dom.window.document.querySelectorAll('button[role="tab"]')).find(
        b => b.textContent?.includes('全部'),
      );
      await act(async () => {
        allTab?.click();
        await new Promise(resolve => setTimeout(resolve, 25));
      });
      const editBtn = Array.from(dom.window.document.querySelectorAll('button')).find(
        b => b.textContent?.trim() === '编辑',
      );
      expect(editBtn).toBeTruthy();
      await act(async () => {
        editBtn.click();
        await new Promise(resolve => setTimeout(resolve, 35));
      });
      const saveInlineBtn = Array.from(dom.window.document.querySelectorAll('button')).find(
        b => b.textContent?.trim() === '保存',
      );
      expect(saveInlineBtn).toBeTruthy();
      await act(async () => {
        saveInlineBtn.click();
        await new Promise(resolve => setTimeout(resolve, 50));
      });
      expect(
        requests.some(
          r =>
            r.method === 'PUT' &&
            r.url.includes('/api/admin/external-api-concurrency/models') &&
            r.body?.model === 'video-depth-anything-small-beeftv',
        ),
      ).toBe(true);

      // Switch to user overrides tab via clicking the "1 人" override button.
      const userCountBtn = Array.from(dom.window.document.querySelectorAll('button')).find(
        b => b.textContent?.trim() === '1 人',
      );
      expect(userCountBtn).toBeTruthy();
      await act(async () => {
        userCountBtn.click();
        await new Promise(resolve => setTimeout(resolve, 40));
      });
      expect(dom.window.document.body.textContent).toContain('vip_depth');
      expect(dom.window.document.body.textContent).toContain('并发 50 / RPM 120');

      // Empty "加特例" submission must NOT send a PUT /api/user/:id/concurrency revoke request.
      const beforeEmptyAddCount = requests.filter(
        r => r.method === 'PUT' && r.url.includes('/api/user/90/concurrency'),
      ).length;
      const addOverrideBtn = Array.from(dom.window.document.querySelectorAll('button')).find(
        b => b.textContent?.trim() === '加特例',
      );
      expect(addOverrideBtn).toBeTruthy();
      await act(async () => {
        addOverrideBtn.click();
        await new Promise(resolve => setTimeout(resolve, 40));
      });
      // Select deepseek-v4.1-flash (not yet overridden on vip_depth) inside the modal.
      const modelSelectTrigger = dom.window.document.querySelector('.semi-modal .semi-select');
      expect(modelSelectTrigger).toBeTruthy();
      await act(async () => {
        modelSelectTrigger.click();
        await new Promise(resolve => setTimeout(resolve, 35));
      });
      const dsOption = Array.from(dom.window.document.querySelectorAll('.semi-select-option')).find(
        el => el.textContent?.includes('deepseek-v4.1-flash'),
      );
      expect(dsOption).toBeTruthy();
      await act(async () => {
        dsOption.click();
        await new Promise(resolve => setTimeout(resolve, 25));
      });
      const saveUserModalBtn = Array.from(
        dom.window.document.querySelectorAll('.semi-modal button'),
      ).find(b => b.textContent?.trim() === '保存');
      expect(saveUserModalBtn).toBeTruthy();
      await act(async () => {
        saveUserModalBtn.click();
        await new Promise(resolve => setTimeout(resolve, 40));
      });
      const afterEmptyAddCount = requests.filter(
        r => r.method === 'PUT' && r.url.includes('/api/user/90/concurrency'),
      ).length;
      expect(afterEmptyAddCount).toBe(beforeEmptyAddCount);
      const cancelUserModalBtn = Array.from(
        dom.window.document.querySelectorAll('.semi-modal button'),
      ).find(b => b.textContent?.trim() === '取消');
      await act(async () => {
        cancelUserModalBtn?.click();
        await new Promise(resolve => setTimeout(resolve, 25));
      });

      // Non-root admin refresh locks global controls and hides model-level edit buttons.
      isRoot = false;
      const refreshBtn = Array.from(dom.window.document.querySelectorAll('button')).find(
        b => b.textContent?.trim() === '刷新',
      );
      await act(async () => {
        refreshBtn?.click();
        await new Promise(resolve => setTimeout(resolve, 50));
      });
      const nonRootText = dom.window.document.body.textContent;
      expect(nonRootText).toContain('仅超管可改');
      expect(nonRootText).toContain('仅超管可见全站默认数值与全局模型规则');
      const pauseSwitch = dom.window.document.querySelector('input[aria-labelledby="concurrency-pause-label"]');
      expect(pauseSwitch?.disabled).toBe(true);
      const nonRootBtnLabels = Array.from(dom.window.document.querySelectorAll('button')).map(b =>
        b.textContent?.trim(),
      );
      expect(nonRootBtnLabels).not.toContain('新增规则');
      expect(nonRootBtnLabels).not.toContain('编辑');
      expect(nonRootBtnLabels).not.toContain('重置');
    } finally {
      API.defaults.adapter = prevAdapter;
      await act(async () => {
        root.unmount();
      });
      for (const k of keys) {
        if (previous[k] === undefined) delete globalThis[k];
        else globalThis[k] = previous[k];
      }
      dom.window.close();
    }
  });

  it('shows async-loaded model options in user override modal even when opened before fetch resolves', async () => {
    const dom = new JSDOM('<!doctype html><html><body><div id="root"></div></body></html>', {
      url: 'https://beeftv.cn/console/concurrency',
    });
    const keys = [
      'window',
      'document',
      'navigator',
      'HTMLElement',
      'Element',
      'Node',
      'SVGElement',
      'HTMLInputElement',
      'getComputedStyle',
      'requestAnimationFrame',
      'cancelAnimationFrame',
      'ResizeObserver',
      'MutationObserver',
      'localStorage',
      'sessionStorage',
      'IS_REACT_ACT_ENVIRONMENT',
    ];
    const previous = Object.fromEntries(keys.map(k => [k, globalThis[k]]));
    globalThis.window = dom.window;
    globalThis.document = dom.window.document;
    globalThis.navigator = dom.window.navigator;
    globalThis.HTMLElement = dom.window.HTMLElement;
    globalThis.Element = dom.window.Element;
    globalThis.Node = dom.window.Node;
    globalThis.SVGElement = dom.window.SVGElement;
    globalThis.HTMLInputElement = dom.window.HTMLInputElement;
    globalThis.getComputedStyle = dom.window.getComputedStyle.bind(dom.window);
    globalThis.requestAnimationFrame = cb => setTimeout(() => cb(Date.now()), 0);
    globalThis.cancelAnimationFrame = id => clearTimeout(id);
    globalThis.ResizeObserver = class {
      observe() {}
      unobserve() {}
      disconnect() {}
    };
    globalThis.MutationObserver = dom.window.MutationObserver;
    globalThis.localStorage = dom.window.localStorage;
    globalThis.sessionStorage = dom.window.sessionStorage;
    globalThis.IS_REACT_ACT_ENVIRONMENT = true;
    dom.window.matchMedia = () => ({
      matches: false,
      media: '',
      onchange: null,
      addListener() {},
      removeListener() {},
      addEventListener() {},
      removeEventListener() {},
      dispatchEvent() {
        return false;
      },
    });
    if (dom.window.HTMLCanvasElement) {
      dom.window.HTMLCanvasElement.prototype.getContext = () => ({
        fillStyle: '',
        fillRect() {},
        clearRect() {},
        getImageData: () => ({ data: [] }),
        putImageData() {},
        createImageData: () => [],
        setTransform() {},
        drawImage() {},
        save() {},
        restore() {},
        beginPath() {},
        moveTo() {},
        lineTo() {},
        closePath() {},
        stroke() {},
        translate() {},
        scale() {},
        rotate() {},
        arc() {},
        fill() {},
        measureText: () => ({ width: 0 }),
        transform() {},
        rect() {},
        clip() {},
      });
    }

    const { StatusContext } = await import('../src/context/Status');
    const { API } = await import('../src/helpers/api');
    const { default: ConcurrencyPage } = await import('../src/pages/Concurrency/index.jsx');

    let resolveLoad;
    const loadDeferred = new Promise(resolve => {
      resolveLoad = resolve;
    });
    const prevAdapter = API.defaults.adapter;
    API.defaults.adapter = async config => {
      const url = String(config.url || '');
      if (url.includes('/api/admin/external-api-concurrency')) {
        await loadDeferred;
        return {
          status: 200,
          statusText: 'OK',
          headers: {},
          config,
          data: {
            success: true,
            data: {
              global: {
                external_api_disabled: false,
                manual_token_creation_disabled: false,
                max_concurrent_per_user: 5,
                image_ipm_per_user: 20,
                request_rpm_per_user: 20,
                can_edit_global_switches: true,
                can_edit_global_limits: true,
                can_edit_model_limits: true,
              },
              models: [
                {
                  model: 'video-depth-anything-small-beeftv',
                  display_name: 'Video Depth Anything Small',
                  category: 'video',
                  self_hosted: true,
                  external_api_blocked: false,
                  channel_external_api_disabled: false,
                  max_concurrent: 30,
                  request_rpm: 120,
                  effective_max_concurrent: 30,
                  effective_request_rpm: 120,
                  user_override_count: 0,
                },
              ],
              user_overrides: [],
            },
          },
        };
      }
      return { status: 200, statusText: 'OK', headers: {}, config, data: { success: true, data: {} } };
    };

    const root = createRoot(dom.window.document.getElementById('root'));
    try {
      await act(async () => {
        root.render(
          <StatusContext.Provider value={[{ status: {} }, () => {}]}>
            <ConcurrencyPage />
          </StatusContext.Provider>,
        );
      });
      await act(async () => {
        await new Promise(resolve => setTimeout(resolve, 30));
      });

      // Switch to user overrides tab and open modal BEFORE the API resolves.
      const userTab = Array.from(dom.window.document.querySelectorAll('button[role="tab"], .semi-tabs-tab')).find(
        el => el.textContent?.includes('用户特例'),
      );
      expect(userTab).toBeTruthy();
      await act(async () => {
        userTab.click();
        await new Promise(resolve => setTimeout(resolve, 25));
      });
      const addUserBtn = Array.from(dom.window.document.querySelectorAll('button')).find(
        b => b.textContent?.includes('添加用户特例'),
      );
      expect(addUserBtn).toBeTruthy();
      await act(async () => {
        addUserBtn.click();
        await new Promise(resolve => setTimeout(resolve, 30));
      });

      // Resolve options AFTER modal Select is already mounted with [].
      await act(async () => {
        resolveLoad();
        await new Promise(resolve => setTimeout(resolve, 60));
      });

      const modelSelects = Array.from(dom.window.document.querySelectorAll('.semi-modal .semi-select'));
      const modelSelect = modelSelects[modelSelects.length - 1];
      expect(modelSelect).toBeTruthy();
      await act(async () => {
        modelSelect.click();
        await new Promise(resolve => setTimeout(resolve, 50));
      });

      const dropdownText = Array.from(
        dom.window.document.querySelectorAll('.semi-select-option-list, .semi-popover'),
      )
        .map(el => el.textContent || '')
        .join('\n');
      expect(dropdownText).toContain('video-depth-anything-small-beeftv');
      expect(dropdownText).not.toContain('暂无数据');
    } finally {
      API.defaults.adapter = prevAdapter;
      await act(async () => {
        root.unmount();
      });
      for (const k of keys) {
        if (previous[k] === undefined) delete globalThis[k];
        else globalThis[k] = previous[k];
      }
      dom.window.close();
    }
  });
});
