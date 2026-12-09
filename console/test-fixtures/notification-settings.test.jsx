/*
Copyright (C) 2025 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/

import { afterAll, beforeAll, describe, expect, it, mock } from 'bun:test';
import { JSDOM } from 'jsdom';
import React from 'react';

const noop = () => {};

const BRIDGED = [
  'window',
  'document',
  'navigator',
  'Element',
  'HTMLElement',
  'HTMLInputElement',
  'SVGElement',
  'Node',
  'NodeFilter',
  'MutationObserver',
  'DOMParser',
  'CustomEvent',
  'Event',
  'MouseEvent',
  'KeyboardEvent',
  'getComputedStyle',
  'requestAnimationFrame',
  'cancelAnimationFrame',
  'localStorage',
  'DocumentFragment',
  'ResizeObserver',
  'matchMedia',
  'IS_REACT_ACT_ENVIRONMENT',
];

const saved = new Map();
let dom;
let createRoot;
let act;
let NotificationSettings;
let StatusContext;
let UserContext;
let API;
let Toast;
let Simulate;
let origApiGet;
let origToastError;

beforeAll(async () => {
  dom = new JSDOM('<!doctype html><html><body></body></html>', {
    pretendToBeVisual: true,
    url: 'https://beefapi.test/console/personal',
  });
  dom.window.matchMedia = (query) => ({
    matches: false,
    media: query,
    onchange: null,
    addListener: noop,
    removeListener: noop,
    addEventListener: noop,
    removeEventListener: noop,
    dispatchEvent: () => false,
  });
  dom.window.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
  dom.window.HTMLCanvasElement.prototype.getContext = () => ({
    canvas: null,
    fillStyle: '',
    strokeStyle: '',
    globalAlpha: 1,
    globalCompositeOperation: 'source-over',
    save: noop,
    restore: noop,
    scale: noop,
    rotate: noop,
    translate: noop,
    transform: noop,
    setTransform: noop,
    beginPath: noop,
    closePath: noop,
    moveTo: noop,
    lineTo: noop,
    bezierCurveTo: noop,
    quadraticCurveTo: noop,
    arc: noop,
    rect: noop,
    fill: noop,
    stroke: noop,
    clip: noop,
    clearRect: noop,
    fillRect: noop,
    strokeRect: noop,
    drawImage: noop,
    getImageData: () => ({ data: [] }),
    putImageData: noop,
    createImageData: () => ({ data: [] }),
    createLinearGradient: () => ({ addColorStop: noop }),
    createRadialGradient: () => ({ addColorStop: noop }),
    measureText: () => ({ width: 0 }),
  });

  for (const key of BRIDGED) {
    saved.set(key, {
      had: Object.prototype.hasOwnProperty.call(globalThis, key),
      value: globalThis[key],
    });
    const value = dom.window[key];
    if (value !== undefined) globalThis[key] = value;
  }
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;

  ({ createRoot } = await import('react-dom/client'));
  ({ act, Simulate } = await import('react-dom/test-utils'));
  ({ Toast } = await import('@douyinfe/semi-ui'));
  const iconStub = () => null;
  mock.module('@lobehub/icons', () => ({
    OpenAI: iconStub,
    Claude: iconStub,
    Gemini: iconStub,
    Moonshot: iconStub,
    Zhipu: iconStub,
    Qwen: iconStub,
    DeepSeek: iconStub,
    Minimax: iconStub,
    Wenxin: iconStub,
    Spark: iconStub,
    Midjourney: iconStub,
    Hunyuan: iconStub,
    Cohere: iconStub,
    Cloudflare: iconStub,
    Ai360: iconStub,
    Yi: iconStub,
    Jina: iconStub,
    Mistral: iconStub,
    XAI: iconStub,
    Cursor: iconStub,
    Ollama: iconStub,
    Doubao: iconStub,
    Suno: iconStub,
    Xinference: iconStub,
    OpenRouter: iconStub,
    Dify: iconStub,
    Coze: iconStub,
    SiliconCloud: iconStub,
    FastGPT: iconStub,
    Kling: iconStub,
    Jimeng: iconStub,
    Perplexity: iconStub,
    Replicate: iconStub,
    Google: iconStub,
    Anthropic: iconStub,
    Meta: iconStub,
    Baidu: iconStub,
    Tencent: iconStub,
    TencentCloud: iconStub,
    Alibaba: iconStub,
    AlibabaCloud: iconStub,
    ByteDance: iconStub,
    Volcengine: iconStub,
    Flux: iconStub,
    Vidu: iconStub,
    Hailuo: iconStub,
    Luma: iconStub,
    Runway: iconStub,
    Pika: iconStub,
    Sora: iconStub,
    Aws: iconStub,
    Azure: iconStub,
    AzureAI: iconStub,
    VertexAI: iconStub,
    Groq: iconStub,
    Together: iconStub,
    Fireworks: iconStub,
    Nvidia: iconStub,
    Stability: iconStub,
    Fal: iconStub,
    Stepfun: iconStub,
    Baichuan: iconStub,
    Grok: iconStub,
    Bfl: iconStub,
    HuggingFace: iconStub,
    ModelScope: iconStub,
  }));
  ({ StatusContext } = await import('../src/context/Status'));
  ({ UserContext } = await import('../src/context/User'));
  ({ API } = await import('../src/helpers'));
  origApiGet = API.get;
  API.get = async () => ({
    data: { success: true, data: { sidebar_modules: null, permissions: {} } },
  });
  origToastError = Toast.error;
  Toast.error = noop;
  NotificationSettings = (
    await import(
      '../src/components/settings/personal/cards/NotificationSettings'
    )
  ).default;
}, 20000);

afterAll(() => {
  if (API && origApiGet) API.get = origApiGet;
  if (origToastError) Toast.error = origToastError;
  for (const key of BRIDGED) {
    const previous = saved.get(key);
    if (previous && previous.had) globalThis[key] = previous.value;
    else delete globalThis[key];
  }
  if (dom) dom.window.close();
});

const setInputValue = (input, val) => {
  const prevValue = input.value;
  const descriptor = Object.getOwnPropertyDescriptor(
    dom.window.HTMLInputElement.prototype,
    'value',
  );
  descriptor.set.call(input, val);
  if (input._valueTracker) {
    input._valueTracker.setValue(prevValue);
  }
  Simulate.change(input, { target: input });
};

describe('NotificationSettings', () => {
  it('preserves multi-digit and decimal threshold edits, validates empty values, and saves opt-out toggle', async () => {
    const container = dom.window.document.createElement('div');
    dom.window.document.body.appendChild(container);
    const root = createRoot(container);

    const saveNotificationSettings = mock();
    let latestState = {
      warningType: 'email',
      warningDisabled: false,
      warningThreshold: 10000000,
      webhookUrl: '',
      webhookSecret: '',
      notificationEmail: '',
      barkUrl: '',
      gotifyUrl: '',
      gotifyToken: '',
      gotifyPriority: 5,
      upstreamModelUpdateNotifyEnabled: false,
      acceptUnsetModelRatioModel: false,
      recordIpLog: false,
    };

    const Harness = ({ settingsOverride }) => {
      const [settings, setSettings] = React.useState(settingsOverride);
      React.useEffect(() => {
        setSettings(settingsOverride);
      }, [settingsOverride]);
      latestState = settings;

      const handleChange = (type, value) => {
        setSettings((prev) => ({
          ...prev,
          [type]: value?.target
            ? value.target.value !== undefined
              ? value.target.value
              : value.target.checked
            : value,
        }));
      };

      return (
        <StatusContext.Provider
          value={[
            {
              status: {
                quota_per_unit: 500000,
                quota_remind_threshold: 10000000,
              },
            },
            noop,
          ]}
        >
          <UserContext.Provider value={[{ user: { role: 1 } }, noop]}>
            <NotificationSettings
              t={(k) => k}
              notificationSettings={settings}
              handleNotificationSettingChange={handleChange}
              saveNotificationSettings={saveNotificationSettings}
            />
          </UserContext.Provider>
        </StatusContext.Provider>
      );
    };

    const flush = async () => {
      await act(async () => {
        await new Promise((r) => setTimeout(r, 20));
      });
    };

    try {
      await act(async () => {
        root.render(<Harness settingsOverride={latestState} />);
      });
      await flush();

      const findAmountInput = () =>
        Array.from(container.querySelectorAll('input')).find(
          (el) => el.getAttribute('placeholder') === '请输入提醒金额',
        );

      let amountInput = findAmountInput();
      expect(amountInput).toBeTruthy();
      expect(amountInput.value).toBe('20');

      // Type multi-digit amount: "5" -> "50" must not reset between keystrokes.
      await act(async () => {
        setInputValue(amountInput, '5');
      });
      await flush();
      expect(findAmountInput().value).toBe('5');

      await act(async () => {
        setInputValue(findAmountInput(), '50');
      });
      await flush();
      expect(findAmountInput().value).toBe('50');
      expect(latestState.warningThreshold).toBe(25000000);

      // Type decimal in intermediate states: "1" -> "1." -> "12.5".
      await act(async () => {
        setInputValue(findAmountInput(), '1');
      });
      await flush();
      await act(async () => {
        setInputValue(findAmountInput(), '1.');
      });
      await flush();
      expect(findAmountInput().value).toBe('1.');
      await act(async () => {
        setInputValue(findAmountInput(), '12.5');
      });
      await flush();
      expect(findAmountInput().value).toBe('12.5');
      expect(latestState.warningThreshold).toBe(6250000);

      // Valid threshold saves cleanly.
      const findSaveBtn = () =>
        Array.from(container.querySelectorAll('button')).find((btn) =>
          btn.textContent.includes('保存设置'),
        );
      await act(async () => {
        findSaveBtn().click();
      });
      await flush();
      expect(saveNotificationSettings).toHaveBeenCalledTimes(1);

      // Clearing amount while enabled keeps input empty and blocks submit validation.
      await act(async () => {
        setInputValue(findAmountInput(), '');
      });
      await flush();
      expect(findAmountInput().value).toBe('');
      await act(async () => {
        findSaveBtn().click();
      });
      await flush();
      expect(saveNotificationSettings).toHaveBeenCalledTimes(1);

      // Toggling alert disabled allows saving even when amount input is empty.
      const toggleSwitch = container.querySelector(
        '.semi-switch input[type="checkbox"], [role="switch"]',
      );
      expect(toggleSwitch).toBeTruthy();
      await act(async () => {
        toggleSwitch.click();
      });
      await flush();
      expect(latestState.warningDisabled).toBe(true);
      await act(async () => {
        findSaveBtn().click();
      });
      await flush();
      expect(saveNotificationSettings).toHaveBeenCalledTimes(2);

      // External threshold updates still resync cleanly into the input.
      await act(async () => {
        root.render(
          <Harness
            settingsOverride={{
              ...latestState,
              warningDisabled: false,
              warningThreshold: 17500000,
            }}
          />,
        );
      });
      await flush();
      expect(findAmountInput().value).toBe('35');
    } finally {
      await act(async () => {
        root.unmount();
      });
      container.remove();
    }
  });
});
