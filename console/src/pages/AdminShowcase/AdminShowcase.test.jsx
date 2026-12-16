import React, { act } from 'react';
import { afterEach, describe, expect, it, mock } from 'bun:test';
import { createRoot } from 'react-dom/client';
import { Simulate } from 'react-dom/test-utils';
import { JSDOM } from 'jsdom';

mock.module('../../helpers', () => ({
  API: {
    get: mock(),
    post: mock(),
    put: mock(),
    delete: mock(),
  },
  showError: mock(),
  showSuccess: mock(),
}));

const { AdminShowcaseView } = await import('./index.jsx');
const {
  buildShowcasePayload,
  createEmptyShowcaseDraft,
  draftFromShowcaseCase,
  moveShowcaseCaseOrder,
  validateShowcaseForm,
  validateShowcaseUrl,
} = await import('./showcase-helpers.js');

const SAMPLE_CASES = [
  {
    id: 'showcase-viral-character-swap',
    category: '爆款复刻',
    title: '原片运镜不变 · 一键换主角',
    subtitle: '保留爆款切镜、光影与群演互动',
    durationLabel: '15s',
    aspect: '9:16',
    coverVariant: 'viral-swap',
    posterUrl: '/showcase/viral-character-swap.webp',
    previewVideoUrl:
      'https://beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com/static/showcase/v1/viral-character-swap.mp4',
    referenceVideoUrl: '',
    defaultImageModel: 'gpt-image-2.6',
    defaultVideoModel: 'happywan',
    skillId: 'viral-video-clone',
    slotPlaceholder: '【替换为你的主角形象或参考图】',
    slotMediaKind: 'image',
    slotLabel: '上传主角参考图',
    promptTemplate: '模板 A',
    replacementHints: [
      { id: 'cyber-girl', label: '换成赛博机车少女', value: '赛博机车少女' },
    ],
    sortOrder: 10,
    enabled: true,
  },
  {
    id: 'showcase-ugc-tiktok-3beat',
    category: '电商带货',
    title: 'TikTok 15 秒三拍爆品带货',
    subtitle: '0-3s 痛点停滑 -> 手持实测',
    durationLabel: '15s',
    aspect: '9:16',
    coverVariant: 'ugc-3beat',
    posterUrl: '/showcase/ugc-tiktok-3beat.webp',
    previewVideoUrl:
      'https://beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com/static/showcase/v1/ugc-tiktok-3beat.mp4',
    referenceVideoUrl: '',
    defaultImageModel: 'gpt-image-2.5',
    defaultVideoModel: 'minimax-h3-beeftv',
    skillId: 'product-multilingual-ugc',
    slotPlaceholder: '【替换为你的产品】',
    slotMediaKind: 'image',
    slotLabel: '上传商品实拍图',
    promptTemplate: '模板 B',
    replacementHints: [],
    sortOrder: 20,
    enabled: false,
  },
  {
    id: 'showcase-talk-launch-cut',
    category: '口播剪辑',
    title: '产品发布会实录精华 60 秒精剪',
    subtitle: '自动提炼金句章节与双语字幕',
    durationLabel: '60s',
    aspect: '16:9',
    coverVariant: 'talk-pitch',
    posterUrl: '/showcase/talk-launch-cut.webp',
    previewVideoUrl:
      'https://beeftv-prod-1234567890.cos.ap-guangzhou.myqcloud.com/static/showcase/v1/talk-launch-cut.mp4',
    referenceVideoUrl: '',
    defaultImageModel: 'gpt-image-2.5',
    defaultVideoModel: 'minimax-h3-beeftv',
    skillId: 'talking-head-auto-edit',
    slotPlaceholder: '【替换为精剪目标】',
    slotMediaKind: 'video',
    slotLabel: '上传演示录像',
    promptTemplate: '模板 C',
    replacementHints: [],
    sortOrder: 30,
    enabled: true,
  },
];

let cleanupDom = null;

afterEach(async () => {
  if (cleanupDom) {
    await cleanupDom();
    cleanupDom = null;
  }
});

function mountShowcaseDom(element) {
  const dom = new JSDOM('<!doctype html><html><body><div id="root"></div></body></html>', {
    url: 'https://beeftv.cn/console/admin/showcase',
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
    'location',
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
    'getComputedStyle',
    'requestAnimationFrame',
    'cancelAnimationFrame',
    'IS_REACT_ACT_ENVIRONMENT',
  ];
  const previous = Object.fromEntries(keys.map((k) => [k, globalThis[k]]));

  Object.assign(globalThis, {
    window: dom.window,
    document: dom.window.document,
    location: dom.window.location,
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
    getComputedStyle: dom.window.getComputedStyle.bind(dom.window),
    requestAnimationFrame: (cb) => setTimeout(cb, 0),
    cancelAnimationFrame: (id) => clearTimeout(id),
    IS_REACT_ACT_ENVIRONMENT: true,
  });

  const container = dom.window.document.querySelector('#root');
  const root = createRoot(container);
  act(() => {
    root.render(element);
  });

  cleanupDom = async () => {
    await act(async () => {
      root.unmount();
    });
    for (const key of keys) {
      if (previous[key] === undefined) {
        delete globalThis[key];
      } else {
        globalThis[key] = previous[key];
      }
    }
    dom.window.close();
  };

  return { dom, container, root };
}

function setInputValue(input, value) {
  const proto =
    input.tagName === 'TEXTAREA'
      ? globalThis.window.HTMLTextAreaElement.prototype
      : globalThis.window.HTMLInputElement.prototype;
  const descriptor = Object.getOwnPropertyDescriptor(proto, 'value');
  const previousValue = input.value;
  descriptor.set.call(input, value);
  if (input._valueTracker) {
    input._valueTracker.setValue(previousValue);
  }
  Simulate.change(input, { target: input });
}

describe('showcase-helpers validation & ordering', () => {
  it('validates safe URLs and rejects unsafe schemes', () => {
    expect(validateShowcaseUrl('/showcase/a.webp')).toBe('');
    expect(validateShowcaseUrl('https://cdn.beeftv.cn/v.mp4')).toBe('');
    expect(validateShowcaseUrl('', { allowEmpty: true })).toBe('');
    expect(validateShowcaseUrl('', { allowEmpty: false })).toBeTruthy();
    expect(validateShowcaseUrl('javascript:alert(1)')).toBeTruthy();
    expect(validateShowcaseUrl('data:text/html,<svg onload=alert(1)>')).toBeTruthy();
    expect(validateShowcaseUrl('http://evil.example.com/a.mp4')).toBeTruthy();
    expect(validateShowcaseUrl('//evil.example.com/a.mp4')).toBeTruthy();
    expect(validateShowcaseUrl('/etc/passwd')).toBeTruthy();
  });

  it('validates form fields including slug, category, aspect, and replacementHints', () => {
    const draft = createEmptyShowcaseDraft(10);
    draft.id = 'Invalid Slug!';
    draft.title = '';
    draft.posterUrl = 'javascript:alert(1)';
    draft.previewVideoUrl = 'http://example.com/a.mp4';
    draft.replacementHints = [
      { id: 'h1', label: '标签', value: '值' },
      { id: 'h1', label: '重复', value: '值2' },
    ];

    const invalid = validateShowcaseForm(draft);
    expect(invalid.valid).toBe(false);
    expect(invalid.errors.id).toBeTruthy();
    expect(invalid.errors.title).toBeTruthy();
    expect(invalid.errors.posterUrl).toBeTruthy();
    expect(invalid.errors.previewVideoUrl).toBeTruthy();
    expect(invalid.errors.replacementHints).toBeTruthy();

    draft.id = 'valid-slug-1';
    draft.category = '模型直出';
    draft.mode = 'prompt_direct';
    draft.badge = 'H3 最新';
    draft.title = '合法案例';
    draft.posterUrl = '/showcase/valid.webp';
    draft.previewVideoUrl = 'https://cdn.beeftv.cn/valid.mp4';
    draft.slotMediaKind = 'image_or_audio';
    draft.featuredModelsText = 'minimax-h3-beeftv, gpt-image-2.6';
    draft.workflowSummary = '直出有声视频';
    draft.replacementHints = [{ id: 'h1', label: '标签', value: '替换为示例' }];

    const valid = validateShowcaseForm(draft);
    expect(valid.valid).toBe(true);
    expect(valid.errors).toEqual({});

    const payload = buildShowcasePayload(draft);
    expect(payload.category).toBe('模型直出');
    expect(payload.mode).toBe('prompt_direct');
    expect(payload.badge).toBe('H3 最新');
    expect(payload.slotMediaKind).toBe('image_or_audio');
    expect(payload.featuredModels).toEqual(['minimax-h3-beeftv', 'gpt-image-2.6']);
    expect(payload.hasAudio).toBe(true);

    const roundTrip = draftFromShowcaseCase({ ...payload, id: 'valid-slug-1' });
    expect(roundTrip.featuredModelsText).toBe('minimax-h3-beeftv, gpt-image-2.6');
    expect(roundTrip.mode).toBe('prompt_direct');
  });

  it('computes reordered ID lists cleanly', () => {
    expect(moveShowcaseCaseOrder(SAMPLE_CASES, 'showcase-viral-character-swap', 'up')).toBeNull();
    expect(moveShowcaseCaseOrder(SAMPLE_CASES, 'showcase-talk-launch-cut', 'down')).toBeNull();
    expect(moveShowcaseCaseOrder(SAMPLE_CASES, 'showcase-ugc-tiktok-3beat', 'up')).toEqual([
      'showcase-ugc-tiktok-3beat',
      'showcase-viral-character-swap',
      'showcase-talk-launch-cut',
    ]);
  });
});

describe('AdminShowcaseView UI', () => {
  it('renders rows, filters by category/status/search, and triggers toggle & reorder callbacks', async () => {
    const onRefresh = mock();
    const onToggleEnabled = mock();
    const onMoveOrder = mock();

    const { dom } = mountShowcaseDom(
      <AdminShowcaseView
        cases={SAMPLE_CASES}
        onRefresh={onRefresh}
        onToggleEnabled={onToggleEnabled}
        onMoveOrder={onMoveOrder}
      />,
    );

    const doc = dom.window.document;
    expect(doc.body.textContent).toContain('案例墙管理');
    expect(doc.body.textContent).toContain('共 3 个案例 · 已启用 2 个');
    expect(doc.querySelectorAll('tbody tr')).toHaveLength(3);
    expect(doc.body.textContent).toContain('原片运镜不变 · 一键换主角');
    expect(doc.body.textContent).toContain('viral-video-clone');

    // Boundary reorder buttons disabled correctly.
    const upFirst = doc.querySelector('button[aria-label="上移 原片运镜不变 · 一键换主角"]');
    const downFirst = doc.querySelector('button[aria-label="下移 原片运镜不变 · 一键换主角"]');
    const downLast = doc.querySelector('button[aria-label="下移 产品发布会实录精华 60 秒精剪"]');
    expect(upFirst.disabled).toBe(true);
    expect(downFirst.disabled).toBe(false);
    expect(downLast.disabled).toBe(true);

    await act(async () => {
      downFirst.click();
    });
    expect(onMoveOrder).toHaveBeenCalledWith('showcase-viral-character-swap', 'down');

    // Toggle enabled switch.
    const toggleBtn = doc.querySelector(
      '[aria-label="切换 原片运镜不变 · 一键换主角 上架状态"]',
    );
    expect(toggleBtn).toBeTruthy();
    await act(async () => {
      toggleBtn.click();
    });
    expect(onToggleEnabled).toHaveBeenCalledTimes(1);
    expect(onToggleEnabled.mock.calls[0][0].id).toBe('showcase-viral-character-swap');
    expect(onToggleEnabled.mock.calls[0][1]).toBe(false);

    // Filter by category tab.
    const ecommerceTab = Array.from(doc.querySelectorAll('button[role="tab"]')).find(
      (btn) => btn.textContent === '电商带货',
    );
    await act(async () => {
      ecommerceTab.click();
    });
    expect(doc.querySelectorAll('tbody tr')).toHaveLength(1);
    expect(doc.body.textContent).toContain('TikTok 15 秒三拍爆品带货');

    // Reset to 全部 and filter by 已下架 status.
    const allCategoryTab = Array.from(doc.querySelectorAll('button[role="tab"]')).find(
      (btn) => btn.textContent === '全部',
    );
    const disabledStatusTab = Array.from(doc.querySelectorAll('button[role="tab"]')).find(
      (btn) => btn.textContent === '已下架',
    );
    await act(async () => {
      allCategoryTab.click();
      disabledStatusTab.click();
    });
    expect(doc.querySelectorAll('tbody tr')).toHaveLength(1);
    expect(doc.body.textContent).toContain('showcase-ugc-tiktok-3beat');

    // Search filter.
    const allStatusTab = Array.from(doc.querySelectorAll('button[role="tab"]')).find(
      (btn) => btn.textContent === '全部状态',
    );
    const searchInput = doc.querySelector('input[aria-label="搜索案例"]');
    await act(async () => {
      allStatusTab.click();
      setInputValue(searchInput, 'talking-head-auto-edit');
    });
    expect(doc.querySelectorAll('tbody tr')).toHaveLength(1);
    expect(doc.body.textContent).toContain('产品发布会实录精华 60 秒精剪');
  });

  it('validates create modal form, supports replacement hints, and submits valid payload', async () => {
    const onCreateCase = mock(async () => {});
    const { dom } = mountShowcaseDom(
      <AdminShowcaseView cases={SAMPLE_CASES} onCreateCase={onCreateCase} />,
    );
    const doc = dom.window.document;

    const createBtn = Array.from(doc.querySelectorAll('button')).find((b) =>
      b.textContent.includes('新建案例'),
    );
    await act(async () => {
      createBtn.click();
    });

    const idInput = doc.querySelector('#showcase-id');
    const titleInput = doc.querySelector('#showcase-title');
    const posterInput = doc.querySelector('#showcase-poster');
    const videoInput = doc.querySelector('#showcase-video');
    expect(idInput).toBeTruthy();

    // Attempt submit with invalid javascript: URL -> blocks submit and renders inline error.
    await act(async () => {
      setInputValue(idInput, 'new-showcase-case');
      setInputValue(titleInput, '新增测试案例');
      setInputValue(posterInput, 'javascript:alert(1)');
      setInputValue(videoInput, 'https://cdn.beeftv.cn/demo.mp4');
    });

    const okBtn = Array.from(doc.querySelectorAll('.semi-modal button')).find((b) =>
      b.textContent.includes('创建案例'),
    );
    await act(async () => {
      okBtn.click();
    });
    expect(onCreateCase).not.toHaveBeenCalled();
    expect(doc.body.textContent).toContain('不支持的 URL 协议');

    // Add a replacement hint row and fix poster URL, then submit.
    const addHintBtn = Array.from(doc.querySelectorAll('.semi-modal button')).find((b) =>
      b.textContent.includes('添加替换提示'),
    );
    await act(async () => {
      addHintBtn.click();
    });
    const hintIdInput = doc.querySelector('input[aria-label="第 1 条替换提示 id"]');
    const hintLabelInput = doc.querySelector('input[aria-label="第 1 条替换提示标签"]');
    const hintValueInput = doc.querySelector('input[aria-label="第 1 条替换提示内容"]');

    await act(async () => {
      setInputValue(posterInput, '/showcase/new-demo.webp');
      setInputValue(hintIdInput, 'style-a');
      setInputValue(hintLabelInput, '赛博风格');
      setInputValue(hintValueInput, '赛博霓虹夜景风格');
    });

    await act(async () => {
      okBtn.click();
    });

    expect(onCreateCase).toHaveBeenCalledTimes(1);
    const submitted = onCreateCase.mock.calls[0][0];
    expect(submitted.id).toBe('new-showcase-case');
    expect(submitted.title).toBe('新增测试案例');
    expect(submitted.posterUrl).toBe('/showcase/new-demo.webp');
    expect(submitted.previewVideoUrl).toBe('https://cdn.beeftv.cn/demo.mp4');
    expect(submitted.replacementHints).toEqual([
      { id: 'style-a', label: '赛博风格', value: '赛博霓虹夜景风格' },
    ]);
  });
});
