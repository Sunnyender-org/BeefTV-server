import { describe, expect, it } from 'bun:test';
import { JSDOM } from 'jsdom';

function setupDom(url = 'https://beeftv.cn/console/channel') {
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

function setNativeInputValue(input, value) {
  input.focus();
  const prevValue = input.value;
  const proto = window.HTMLInputElement.prototype;
  const setter = Object.getOwnPropertyDescriptor(proto, 'value')?.set;
  setter?.call(input, value);
  const ev = new window.Event('input', { bubbles: true });
  ev.simulated = true;
  if (input._valueTracker) input._valueTracker.setValue(prevValue);
  input.dispatchEvent(ev);
}

async function flush(act, ms = 40) {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, ms));
  });
}

function readDropdownText(doc) {
  return Array.from(doc.querySelectorAll('.semi-select-option-list, .semi-popover'))
    .map((el) => el.textContent || '')
    .join('\n');
}

async function finishPopoverClose(act, doc) {
  await act(async () => {
    const pops = Array.from(
      doc.querySelectorAll('.semi-popover, .semi-popover-wrapper, .semi-tooltip-wrapper'),
    );
    for (const el of pops) {
      el.dispatchEvent(new window.Event('animationend', { bubbles: true }));
    }
    await new Promise((resolve) => setTimeout(resolve, 60));
  });
}

describe('AllowCreateSelect and FormAllowCreateSelect (real Semi UI)', () => {
  it('FormAllowCreateSelect preserves Form values across async optionList loads and keeps dropdown open on allowCreate', async () => {
    const { dom, cleanup } = setupDom();
    const { default: React, act, useState } = await import('react');
    const { createRoot } = await import('react-dom/client');
    const { Form } = await import('@douyinfe/semi-ui');
    const { FormAllowCreateSelect } = await import(
      '../src/components/common/ui/AllowCreateSelect.jsx'
    );

    let formApi = null;
    let setExternalOptions = null;

    function Harness() {
      const [options, setOptions] = useState([]);
      const [models, setModels] = useState(['existing-custom']);
      setExternalOptions = setOptions;
      return (
        <Form
          initValues={{ models: ['existing-custom'] }}
          getFormApi={(api) => {
            formApi = api;
          }}
        >
          <FormAllowCreateSelect
            field='models'
            label='模型'
            multiple
            filter
            allowCreate
            autoClearSearchValue={false}
            searchPosition='dropdown'
            optionList={options}
            style={{ width: 320 }}
            onChange={(nextValue) => {
              const list = Array.isArray(nextValue) ? nextValue : [];
              setModels(list);
              // Mirror EditChannelModal / EditTagModal effect: append new model to optionList.
              setOptions((prev) => {
                const known = new Set(prev.map((o) => o.value));
                const extras = list
                  .filter((v) => !known.has(v))
                  .map((v) => ({ value: v, label: v }));
                return extras.length > 0 ? [...prev, ...extras] : prev;
              });
            }}
          />
          <div data-testid='model-count'>{models.length}</div>
        </Form>
      );
    }

    const root = createRoot(dom.window.document.getElementById('root'));
    try {
      await act(async () => {
        root.render(<Harness />);
      });
      await flush(act, 30);
      expect(formApi.getValue('models')).toEqual(['existing-custom']);

      // Simulate async /api/channel/models resolving after mount.
      await act(async () => {
        setExternalOptions([
          { value: 'gpt-4o', label: 'gpt-4o' },
          {
            value: 'video-depth-anything-small-beeftv',
            label: 'video-depth-anything-small-beeftv',
          },
          { value: 'existing-custom', label: 'existing-custom' },
        ]);
      });
      await flush(act, 40);

      // withField must stay mounted and preserve the existing Form value.
      expect(formApi.getValue('models')).toEqual(['existing-custom']);

      // Open dropdown: async-loaded options must be visible and NOT show "暂无数据".
      const trigger = dom.window.document.querySelector('.semi-select');
      expect(trigger).toBeTruthy();
      await act(async () => {
        trigger.click();
      });
      await flush(act, 50);
      const text = readDropdownText(dom.window.document);
      expect(text).toContain('gpt-4o');
      expect(text).toContain('video-depth-anything-small-beeftv');
      expect(text).not.toContain('暂无数据');

      // Create a custom model via allowCreate while parent appends it to optionList.
      const searchInput = dom.window.document.querySelector('.semi-select-filter input, .semi-popover input');
      expect(searchInput).toBeTruthy();
      await act(async () => {
        setNativeInputValue(searchInput, 'brand-new-model');
      });
      await flush(act, 40);
      const createOption = Array.from(
        dom.window.document.querySelectorAll('.semi-select-option'),
      ).find((el) => el.textContent?.includes('brand-new-model'));
      expect(createOption).toBeTruthy();
      await act(async () => {
        createOption.click();
      });
      await flush(act, 50);

      // Dropdown must remain open (not remounted by our own created value) and value updated.
      expect(dom.window.document.querySelectorAll('.semi-popover').length).toBeGreaterThan(0);
      expect(formApi.getValue('models')).toEqual(['existing-custom', 'brand-new-model']);

      // Simulate external upstream fetch adding a new model externally.
      await act(async () => {
        setExternalOptions((prev) => [
          ...prev,
          { value: 'upstream-fetched-model', label: 'upstream-fetched-model' },
        ]);
      });
      await flush(act, 40);
      expect(formApi.getValue('models')).toEqual(['existing-custom', 'brand-new-model']);

      const triggerAfterExternal = dom.window.document.querySelector('.semi-select');
      if (dom.window.document.querySelectorAll('.semi-popover').length === 0) {
        await act(async () => {
          triggerAfterExternal.click();
        });
        await flush(act, 50);
      }
      expect(readDropdownText(dom.window.document)).toContain('upstream-fetched-model');
    } finally {
      await act(async () => {
        root.unmount();
      });
      cleanup();
    }
  }, 20000);

  it('AllowCreateSelect updates dropdown text when option labels change for the same values', async () => {
    const { dom, cleanup } = setupDom('https://beeftv.cn/console/concurrency');
    const { default: React, act, useState } = await import('react');
    const { createRoot } = await import('react-dom/client');
    const { default: AllowCreateSelect } = await import(
      '../src/components/common/ui/AllowCreateSelect.jsx'
    );

    let setOptions = null;
    function LabelHarness() {
      const [options, _setOptions] = useState([{ value: 'm1', label: 'm1' }]);
      setOptions = _setOptions;
      return (
        <AllowCreateSelect
          filter
          allowCreate
          value='m1'
          optionList={options}
          onChange={() => {}}
          style={{ width: 280 }}
        />
      );
    }

    const root = createRoot(dom.window.document.getElementById('root'));
    try {
      await act(async () => {
        root.render(<LabelHarness />);
      });
      await flush(act, 30);

      await act(async () => {
        setOptions([{ value: 'm1', label: 'm1 (Display Name)' }]);
      });
      await flush(act, 40);

      const trigger = dom.window.document.querySelector('.semi-select');
      expect(trigger?.textContent).toContain('m1 (Display Name)');
      await act(async () => {
        trigger.click();
      });
      await flush(act, 40);
      expect(readDropdownText(dom.window.document)).toContain('m1 (Display Name)');
    } finally {
      await act(async () => {
        root.unmount();
      });
      cleanup();
    }
  }, 20000);

  it('Ratio group rule components show dynamically added groupNames without 暂无数据', async () => {
    const { dom, cleanup } = setupDom('https://beeftv.cn/console/setting');
    const { default: React, act, useState } = await import('react');
    const { createRoot } = await import('react-dom/client');
    const { default: AutoGroupList } = await import(
      '../src/pages/Setting/Ratio/components/AutoGroupList.jsx'
    );
    const { default: GroupGroupRatioRules } = await import(
      '../src/pages/Setting/Ratio/components/GroupGroupRatioRules.jsx'
    );
    const { default: GroupSpecialUsableRules } = await import(
      '../src/pages/Setting/Ratio/components/GroupSpecialUsableRules.jsx'
    );

    let setGroupNames = null;
    function RatioHarness() {
      const [names, _setNames] = useState(['default']);
      setGroupNames = _setNames;
      return (
        <div>
          <section data-testid='auto'>
            <AutoGroupList
              value={JSON.stringify(['default'])}
              groupNames={names}
              onChange={() => {}}
            />
          </section>
          <section data-testid='ggr'>
            <GroupGroupRatioRules
              value={JSON.stringify({ vip: { default: 0.8 } })}
              groupNames={names}
              onChange={() => {}}
            />
          </section>
          <section data-testid='gsu'>
            <GroupSpecialUsableRules value='' groupNames={names} onChange={() => {}} />
          </section>
        </div>
      );
    }

    const root = createRoot(dom.window.document.getElementById('root'));
    try {
      await act(async () => {
        root.render(<RatioHarness />);
      });
      await flush(act, 30);

      await act(async () => {
        setGroupNames(['default', 'vip-new']);
      });
      await flush(act, 40);

      for (const id of ['auto', 'ggr', 'gsu']) {
        const selects = Array.from(
          dom.window.document.querySelectorAll(`[data-testid="${id}"] .semi-select`),
        );
        expect(selects.length).toBeGreaterThan(0);
        const target = selects[selects.length - 1];
        await act(async () => {
          target.click();
        });
        await flush(act, 40);
        const text = readDropdownText(dom.window.document);
        expect(text).toContain('vip-new');
        expect(text).not.toContain('暂无数据');
        // Close dropdown via click outside before testing the next component.
        await act(async () => {
          dom.window.document.body.dispatchEvent(new window.MouseEvent('click', { bubbles: true }));
          dom.window.document.body.dispatchEvent(new window.MouseEvent('mousedown', { bubbles: true }));
          target.dispatchEvent(new window.KeyboardEvent('keydown', { key: 'Escape', keyCode: 27, bubbles: true }));
        });
        await flush(act, 30);
        await finishPopoverClose(act, dom.window.document);
        expect(dom.window.document.querySelectorAll('.semi-popover').length).toBe(0);
      }
    } finally {
      await act(async () => {
        root.unmount();
      });
      cleanup();
    }
  }, 20000);
});
