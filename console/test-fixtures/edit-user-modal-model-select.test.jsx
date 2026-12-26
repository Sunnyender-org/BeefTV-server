import { describe, expect, it, mock } from 'bun:test';
import { JSDOM } from 'jsdom';

function setupDom(url = 'https://beeftv.cn/console/user') {
  const dom = new JSDOM('<!doctype html><html><body><div id="root"></div></body></html>', {
    url,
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
    'Event',
    'FocusEvent',
    'KeyboardEvent',
    'MouseEvent',
    'getComputedStyle',
    'requestAnimationFrame',
    'cancelAnimationFrame',
    'ResizeObserver',
    'MutationObserver',
    'localStorage',
    'sessionStorage',
    'matchMedia',
    'IS_REACT_ACT_ENVIRONMENT',
  ];
  const previous = Object.fromEntries(keys.map((k) => [k, globalThis[k]]));
  globalThis.window = dom.window;
  globalThis.document = dom.window.document;
  globalThis.navigator = dom.window.navigator;
  globalThis.HTMLElement = dom.window.HTMLElement;
  globalThis.Element = dom.window.Element;
  globalThis.Node = dom.window.Node;
  globalThis.SVGElement = dom.window.SVGElement;
  globalThis.HTMLInputElement = dom.window.HTMLInputElement;
  globalThis.Event = dom.window.Event;
  globalThis.FocusEvent = dom.window.FocusEvent;
  globalThis.KeyboardEvent = dom.window.KeyboardEvent;
  globalThis.MouseEvent = dom.window.MouseEvent;
  globalThis.getComputedStyle = dom.window.getComputedStyle.bind(dom.window);
  globalThis.requestAnimationFrame = (cb) => setTimeout(() => cb(Date.now()), 0);
  globalThis.cancelAnimationFrame = (id) => clearTimeout(id);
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
  globalThis.matchMedia = dom.window.matchMedia;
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
  return {
    dom,
    cleanup: () => {
      for (const k of keys) {
        if (previous[k] === undefined) delete globalThis[k];
        else globalThis[k] = previous[k];
      }
      dom.window.close();
    },
  };
}

function setNativeInputValue(input, value, { blur = false } = {}) {
  input.focus();
  const prevValue = input.value;
  const proto = window.HTMLInputElement.prototype;
  const setter = Object.getOwnPropertyDescriptor(proto, 'value')?.set;
  setter?.call(input, value);
  const ev = new window.Event('input', { bubbles: true });
  ev.simulated = true;
  if (input._valueTracker) input._valueTracker.setValue(prevValue);
  input.dispatchEvent(ev);
  if (blur) input.blur();
}

async function flush(act, ms = 40) {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, ms));
  });
}

async function finishPopoverClose(act, doc) {
  await act(async () => {
    const pops = Array.from(doc.querySelectorAll('.semi-popover, .semi-popover-wrapper, .semi-tooltip-wrapper'));
    for (const el of pops) {
      el.dispatchEvent(new window.Event('animationend', { bubbles: true }));
    }
    await new Promise((resolve) => setTimeout(resolve, 60));
  });
}

describe('EditUserModal external API model Select (real Semi UI)', () => {
  it('shows async-loaded models, saves selection, supports allowCreate custom model, and preserves editing existing custom override', async () => {
    const { dom, cleanup } = setupDom();
    const { default: React, act } = await import('react');
    const { createRoot } = await import('react-dom/client');
    const { API } = await import('../src/helpers/api');
    mock.module('../src/helpers/index.js', () => ({
      API,
      isRoot: () => true,
      showError: () => {},
      showSuccess: () => {},
      renderNumber: (n) => String(n ?? 0),
    }));
    mock.module(
      '../src/components/table/users/modals/UserBindingManagementModal.jsx',
      () => ({ default: () => null }),
    );
    mock.module(
      '../src/components/table/users/modals/UserBeefTVTeamModal.jsx',
      () => ({ default: () => null }),
    );
    mock.module(
      '../src/components/table/users/modals/AffiliateManualCreditPanel.jsx',
      () => ({ default: () => null }),
    );
    const { StatusContext } = await import('../src/context/Status');
    const { default: EditUserModal } = await import(
      '../src/components/table/users/modals/EditUserModal.jsx'
    );

    const requests = [];
    let resolveModels;
    const modelsDeferred = new Promise((resolve) => {
      resolveModels = resolve;
    });

    const userRecord = {
      id: 15926,
      username: 'mengli',
      display_name: 'MengLi',
      email: 'mengliyuhang@gmail.com',
      role: 1,
      status: 1,
      group: 'default',
      quota: 0,
      external_api_max_concurrent: 15,
      external_api_model_limits: {
        'legacy-custom-model': {
          max_concurrent: 7,
          request_rpm: 30,
        },
      },
    };

    const prevAdapter = API.defaults.adapter;
    API.defaults.adapter = async (config) => {
      const url = String(config.url || '');
      const method = String(config.method || 'GET').toUpperCase();
      const body = config.data
        ? typeof config.data === 'string'
          ? JSON.parse(config.data)
          : config.data
        : undefined;
      requests.push({ method, url, body });

      if (url.includes('/api/channel/models_enabled') && method === 'GET') {
        await modelsDeferred;
        return {
          status: 200,
          statusText: 'OK',
          headers: {},
          config,
          data: {
            success: true,
            data: ['birefnet-beeftv', 'video-depth-anything-small-beeftv'],
          },
        };
      }
      if (url.includes('/api/group/') && method === 'GET') {
        return {
          status: 200,
          statusText: 'OK',
          headers: {},
          config,
          data: { success: true, data: ['default'] },
        };
      }
      if (url.includes('/api/user/15926') && method === 'GET') {
        return {
          status: 200,
          statusText: 'OK',
          headers: {},
          config,
          data: { success: true, data: userRecord },
        };
      }
      if (url.includes('/api/user/15926/concurrency') && method === 'PUT') {
        const patch = body?.external_api_model_limit_patch;
        if (patch?.model) {
          if (patch.max_concurrent > 0 || patch.request_rpm > 0) {
            userRecord.external_api_model_limits[patch.model] = {
              max_concurrent: patch.max_concurrent,
              request_rpm: patch.request_rpm,
            };
          } else {
            delete userRecord.external_api_model_limits[patch.model];
          }
        }
        return {
          status: 200,
          statusText: 'OK',
          headers: {},
          config,
          data: {
            success: true,
            data: {
              external_api_model_limits: { ...userRecord.external_api_model_limits },
            },
          },
        };
      }
      return {
        status: 200,
        statusText: 'OK',
        headers: {},
        config,
        data: { success: true, data: {} },
      };
    };

    const findModelSelect = () => {
      const formSlots = Array.from(dom.window.document.querySelectorAll('.semi-form-field'));
      const modelSlot = formSlots.find((el) => el.textContent?.includes('模型 ID'));
      return modelSlot?.querySelector('.semi-select') || null;
    };

    const findSectionSaveBtn = () => {
      const modelSelect = findModelSelect();
      const row = modelSelect?.closest('.semi-row');
      return Array.from(row?.querySelectorAll('button') || []).find(
        (b) => b.textContent?.trim() === '保存',
      );
    };

    const root = createRoot(dom.window.document.getElementById('root'));
    try {
      await act(async () => {
        root.render(
          <StatusContext.Provider value={[{ status: {} }, () => {}]}>
            <EditUserModal
              visible
              editingUser={{ id: 15926 }}
              handleClose={() => {}}
              refresh={() => {}}
            />
          </StatusContext.Provider>,
        );
      });
      await flush(act, 50);

      // Click "编辑" on existing custom override while models_enabled is still pending.
      const editCustomBtn = Array.from(dom.window.document.querySelectorAll('button')).find(
        (b) => b.textContent?.trim() === '编辑',
      );
      expect(editCustomBtn).toBeTruthy();
      await act(async () => {
        editCustomBtn.click();
      });
      await flush(act, 30);
      expect(findModelSelect()?.textContent).toContain('legacy-custom-model');

      // Now resolve models_enabled asynchronously AFTER initial mount and while editing custom override.
      await act(async () => {
        resolveModels();
      });
      await flush(act, 60);

      // Existing custom model override value must still be preserved/displayed after options load.
      const selectAfterLoad = findModelSelect();
      expect(selectAfterLoad).toBeTruthy();
      expect(selectAfterLoad.textContent).toContain('legacy-custom-model');

      // Open dropdown and verify loaded models appear and "暂无数据" is NOT shown.
      await act(async () => {
        selectAfterLoad.click();
      });
      await flush(act, 50);
      const dropdownText = Array.from(
        dom.window.document.querySelectorAll('.semi-select-option-list, .semi-popover'),
      )
        .map((el) => el.textContent || '')
        .join('\n');
      expect(dropdownText).toContain('video-depth-anything-small-beeftv');
      expect(dropdownText).toContain('birefnet-beeftv');
      expect(dropdownText).not.toContain('暂无数据');

      // Select video-depth-anything-small-beeftv and save -> PUT /api/user/15926/concurrency.
      const depthOption = Array.from(
        dom.window.document.querySelectorAll('.semi-select-option'),
      ).find((el) => el.textContent?.trim() === 'video-depth-anything-small-beeftv');
      expect(depthOption).toBeTruthy();
      await act(async () => {
        depthOption.click();
      });
      // Semi UI controlled Select invokes onChange inside Popover close callback (after animationend).
      await flush(act, 30);
      await finishPopoverClose(act, dom.window.document);
      expect(findModelSelect()?.textContent).toContain('video-depth-anything-small-beeftv');

      const concInput = findModelSelect()
        ?.closest('.semi-row')
        ?.querySelector('input[placeholder="0=默认"]');
      expect(concInput).toBeTruthy();
      await act(async () => {
        setNativeInputValue(concInput, '25', { blur: true });
      });
      await flush(act, 20);

      const saveBtn = findSectionSaveBtn();
      expect(saveBtn).toBeTruthy();
      await act(async () => {
        saveBtn.click();
      });
      await flush(act, 50);

      const savedDepth = requests.filter(
        (r) => r.method === 'PUT' && r.url.includes('/api/user/15926/concurrency'),
      );
      expect(savedDepth.length).toBeGreaterThan(0);
      expect(savedDepth[0].body?.external_api_model_limit_patch).toEqual({
        model: 'video-depth-anything-small-beeftv',
        max_concurrent: 25,
        request_rpm: 30,
      });

      // Verify allowCreate still lets admins enter and save a custom model ID not in models_enabled.
      const selectForCreate = findModelSelect();
      await act(async () => {
        selectForCreate.click();
      });
      await flush(act, 30);
      const searchInput = selectForCreate.querySelector('input');
      expect(searchInput).toBeTruthy();
      await act(async () => {
        setNativeInputValue(searchInput, 'custom-brand-new-model');
      });
      await flush(act, 30);
      const createOpt = Array.from(
        dom.window.document.querySelectorAll('.semi-select-option'),
      ).find((el) => el.textContent?.includes('custom-brand-new-model'));
      expect(createOpt).toBeTruthy();
      await act(async () => {
        createOpt.click();
      });
      await flush(act, 30);
      await finishPopoverClose(act, dom.window.document);
      expect(findModelSelect()?.textContent).toContain('custom-brand-new-model');

      const concInput2 = findModelSelect()
        ?.closest('.semi-row')
        ?.querySelector('input[placeholder="0=默认"]');
      await act(async () => {
        setNativeInputValue(concInput2, '12', { blur: true });
      });
      await flush(act, 20);
      await act(async () => {
        findSectionSaveBtn()?.click();
      });
      await flush(act, 50);

      expect(
        requests.some(
          (r) =>
            r.method === 'PUT' &&
            r.url.includes('/api/user/15926/concurrency') &&
            r.body?.external_api_model_limit_patch?.model === 'custom-brand-new-model' &&
            r.body?.external_api_model_limit_patch?.max_concurrent === 12,
        ),
      ).toBe(true);
    } finally {
      API.defaults.adapter = prevAdapter;
      await act(async () => {
        root.unmount();
      });
      cleanup();
    }
  }, 20000);
});
