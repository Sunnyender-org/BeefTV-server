import React, { act } from 'react';
import { beforeEach, describe, expect, it, mock } from 'bun:test';
import { createRoot } from 'react-dom/client';
import { renderToStaticMarkup } from 'react-dom/server';
import { MemoryRouter } from 'react-router-dom';
import { JSDOM } from 'jsdom';
import { StatusContext } from '../../../context/Status';
import { UserContext } from '../../../context/User';
import { resetEnterpriseSiteCheck } from '../enterprise-api';

if (typeof globalThis.sessionStorage === 'undefined') {
  const store = new Map();
  globalThis.sessionStorage = {
    getItem: key => (store.has(key) ? store.get(key) : null),
    setItem: (key, value) => store.set(key, String(value)),
    removeItem: key => store.delete(key),
    clear: () => store.clear(),
  };
}

mock.module('../../../helpers/utils.jsx', () => ({
  copy: mock(),
  showError: mock(),
  showSuccess: mock(),
}));

const { default: GlobalApiKeys, formatDeleteApiKeyWarning } = await import('./GlobalApiKeys');
const { selectUsableApiKeys } = await import('./global-console-state');
const {
  applyExpiryPreset,
  buildApiKeyPayload,
  cnyToQuotaUnits,
  createInitialApiKeyForm,
  getApiKeyAllowIps,
  isValidIpOrCidr,
  parseApiKeyAllowIps,
  quotaUnitsToCNYInput,
  validateApiKeyAllowIps,
  validateApiKeyQuotaCNY,
} = await import('./api-key-list.mjs');

describe('GlobalApiKeys page', () => {
  beforeEach(() => {
    globalThis.sessionStorage?.clear?.();
  });
  it('renders dynamic OpenAI-compatible /v1 Base URL', () => {
    const html = renderToStaticMarkup(
      <MemoryRouter initialEntries={['/console/token']}>
        <StatusContext.Provider
          value={[
            {
              status: {
                site_context: {
                  api_base: 'https://beeftv.app/v1',
                  public_origin: 'https://beeftv.app/',
                },
              },
            },
            () => {},
          ]}
        >
          <GlobalApiKeys />
        </StatusContext.Provider>
      </MemoryRouter>,
    );

    expect(html).toContain('API Key');
    expect(html).toContain('创建 API Key');
    expect(html).not.toContain('返回概览');
    expect(html).toContain('<code>https://beeftv.app/v1</code>');
    expect(html).not.toContain('<code>https://beeftv.app</code>');
  });

  it('distinguishes desktop managed connections from manual keys and respects server can_enable', () => {
    const rows = [
      {
        id: 11,
        name: '外部脚本密钥',
        key: 'beef**********1111',
        status: 1,
        can_enable: true,
        used_quota: 500000,
        created_time: 1_800_000_000,
      },
      {
        id: 12,
        name: 'BeefTV 桌面端',
        key: 'beef**********2222',
        status: 1,
        can_enable: true,
        managed: true,
        used_quota: 1000000,
        created_time: 1_800_000_000,
      },
      {
        id: 13,
        name: '耗尽停用密钥',
        key: 'beef**********3333',
        status: 2,
        can_enable: false,
        used_quota: 2500000,
        created_time: 1_800_000_000,
      },
    ];
    const html = renderToStaticMarkup(
      <MemoryRouter initialEntries={['/console/token']}>
        <StatusContext.Provider value={[{ status: {} }, () => {}]}>
          <GlobalApiKeys initialItems={rows} />
        </StatusContext.Provider>
      </MemoryRouter>,
    );

    expect(html).toContain('桌面端连接');
    expect(html).toContain('桌面应用管理');
    expect(html).toContain('显示 外部脚本密钥 密钥');
    expect(html).toContain('复制 外部脚本密钥 密钥');
    expect(html).not.toContain('显示 BeefTV 桌面端 密钥');
    expect(html).not.toContain('复制 BeefTV 桌面端 密钥');
    expect(html).not.toContain('>启用<');
    expect((html.match(/>停用</g) || []).length).toBe(1);

    expect(selectUsableApiKeys(rows).map(item => item.id)).toEqual([11]);
    expect(formatDeleteApiKeyWarning(rows[1])).toContain('该 BeefTV 桌面端将断开连接');
    expect(formatDeleteApiKeyWarning(rows[0])).toContain('使用此密钥的工具将无法继续调用');
    expect(html).toContain('编辑 外部脚本密钥 设置');
    expect(html).toContain('编辑 耗尽停用密钥 设置');
    expect(html).not.toContain('编辑 BeefTV 桌面端 设置');
  });

  it('shows active IP allowlist badge, remaining quota, and expiry date on configured keys', () => {
    const futureExpiry = Math.floor(Date.now() / 1000) + 14 * 86400;
    const rows = [
      {
        id: 21,
        name: '生产渲染节点',
        key: 'beef**********8888',
        status: 1,
        can_enable: true,
        unlimited_quota: false,
        remain_quota: 50 * 500000,
        used_quota: 12.5 * 500000,
        expired_time: futureExpiry,
        allow_ips: '203.0.113.10\n10.0.0.0/24',
        created_time: 1_800_000_000,
      },
    ];
    const html = renderToStaticMarkup(
      <MemoryRouter initialEntries={['/console/token']}>
        <StatusContext.Provider value={[{ status: { quota_per_unit: 500000 } }, () => {}]}>
          <GlobalApiKeys initialItems={rows} />
        </StatusContext.Provider>
      </MemoryRouter>,
    );

    expect(html).toContain('IP 白名单已启用');
    expect(html).toContain('203.0.113.10, 10.0.0.0/24');
    expect(html).toContain('剩余额度 ¥50.00');
    expect(html).toContain('到期');
    expect(html).toContain('编辑 生产渲染节点 设置');
  });

  it('validates and converts CNY quota, expiry presets, and IP/CIDR allowlist for create and edit', () => {
    const now = 1_800_000_000;

    expect(
      buildApiKeyPayload(createInitialApiKeyForm(), { quotaPerUnit: 500000, nowSeconds: now }).firstError,
    ).toBe('请输入名称。');

    const defaultNamed = buildApiKeyPayload(
      { ...createInitialApiKeyForm(), name: '默认密钥' },
      { quotaPerUnit: 500000, nowSeconds: now },
    );
    expect(defaultNamed.firstError).toBe('');
    expect(defaultNamed.payload).toEqual({
      name: '默认密钥',
      expired_time: -1,
      unlimited_quota: true,
      remain_quota: 0,
      allow_ips: '',
      model_limits_enabled: false,
      model_limits: '',
      group: '',
      cross_group_retry: false,
    });

    expect(cnyToQuotaUnits('12.5', 500000)).toBe(6_250_000);
    expect(quotaUnitsToCNYInput(6_250_000, 500000)).toBe('12.5');
    expect(validateApiKeyQuotaCNY('', false)).toContain('请输入额度金额');
    expect(validateApiKeyQuotaCNY('0', false)).toContain('大于 0');
    expect(validateApiKeyQuotaCNY('-5', false)).toContain('正数');

    expect(isValidIpOrCidr('203.0.113.5')).toBe(true);
    expect(isValidIpOrCidr('10.0.0.0/24')).toBe(true);
    expect(isValidIpOrCidr('2001:db8::1')).toBe(true);
    expect(isValidIpOrCidr('2001:db8::/32')).toBe(true);
    expect(isValidIpOrCidr('999.0.0.1')).toBe(false);
    expect(isValidIpOrCidr('10.0.0.0/33')).toBe(false);
    expect(isValidIpOrCidr('not-an-ip')).toBe(false);
    expect(parseApiKeyAllowIps('203.0.113.5, 10.0.0.0/24\n203.0.113.5，192.168.1.1')).toEqual([
      '203.0.113.5',
      '10.0.0.0/24',
      '192.168.1.1',
    ]);
    expect(validateApiKeyAllowIps('10.0.0.1, bad-ip')).toContain('bad-ip');
    expect(getApiKeyAllowIps({ allow_ips: '', subnet: '198.51.100.2, 198.51.100.0/24' })).toEqual([
      '198.51.100.2',
      '198.51.100.0/24',
    ]);
    expect(getApiKeyAllowIps({ allow_ips: '203.0.113.9', subnet: '198.51.100.2' })).toEqual([
      '203.0.113.9',
    ]);

    const preset30d = applyExpiryPreset('30d', now);
    const existing = {
      id: 42,
      name: '旧名称',
      unlimited_quota: false,
      remain_quota: 20 * 500000,
      expired_time: now + 7 * 86400,
      allow_ips: '192.0.2.1',
      model_limits_enabled: true,
      model_limits: 'gpt-5.4,seedance-2.0',
      group: 'enterprise',
      cross_group_retry: false,
    };

    // Editing name/IP without modifying quota sends update_remain_quota: false so concurrent consumption is preserved
    const metaOnlyEdit = buildApiKeyPayload(
      {
        ...createInitialApiKeyForm(existing, 500000),
        name: '仅改名称与白名单',
        allowIps: '203.0.113.5',
      },
      { quotaPerUnit: 500000, existing, nowSeconds: now },
    );
    expect(metaOnlyEdit.firstError).toBe('');
    expect(metaOnlyEdit.payload.update_remain_quota).toBe(false);
    expect(metaOnlyEdit.payload.expected_remain_quota).toBeUndefined();

    // Exhausted key (remain_quota = 0) can still edit name/IP without quota error when quota is untouched
    const exhaustedKey = { ...existing, remain_quota: 0 };
    const exhaustedMetaEdit = buildApiKeyPayload(
      { ...createInitialApiKeyForm(exhaustedKey, 500000), name: '耗尽密钥改名' },
      { quotaPerUnit: 500000, existing: exhaustedKey, nowSeconds: now },
    );
    expect(exhaustedMetaEdit.firstError).toBe('');
    expect(exhaustedMetaEdit.payload.update_remain_quota).toBe(false);

    // Modifying restricted quota sends update_remain_quota: true and expected_remain_quota for atomic delta
    const editForm = {
      ...createInitialApiKeyForm(existing, 500000),
      name: '团队共享密钥',
      quotaCNY: '88.5',
      ...preset30d,
      allowIps: '203.0.113.5, 10.0.0.0/24',
    };
    const builtEdit = buildApiKeyPayload(editForm, {
      quotaPerUnit: 500000,
      existing,
      nowSeconds: now,
    });
    expect(builtEdit.firstError).toBe('');
    expect(builtEdit.payload).toMatchObject({
      id: 42,
      name: '团队共享密钥',
      unlimited_quota: false,
      remain_quota: 88.5 * 500000,
      update_remain_quota: true,
      expected_remain_quota: 20 * 500000,
      allow_ips: '203.0.113.5\n10.0.0.0/24',
      model_limits_enabled: true,
      model_limits: 'gpt-5.4,seedance-2.0',
      group: 'enterprise',
    });
    expect(builtEdit.payload.expired_time).toBeGreaterThan(now + 29 * 86400);

    const pastExpiry = buildApiKeyPayload(
      {
        ...editForm,
        expiryMode: 'custom',
        customExpiry: '2020-01-01T00:00',
      },
      { quotaPerUnit: 500000, existing, nowSeconds: now },
    );
    expect(pastExpiry.firstError).toContain('晚于当前时间');

    // Editing non-expiry metadata on an already-expired key preserves original expired_time without error
    const pastExpiredTime = now - 3555; // includes non-zero seconds to verify exact timestamp preservation
    const expiredExisting = {
      ...existing,
      id: 55,
      name: '已过期密钥',
      unlimited_quota: true,
      remain_quota: 0,
      expired_time: pastExpiredTime,
      allow_ips: '',
    };
    const expiredInitial = createInitialApiKeyForm(expiredExisting, 500000);
    const expiredMetaEdit = buildApiKeyPayload(
      { ...expiredInitial, name: '已过期密钥-归档', allowIps: '203.0.113.9' },
      { quotaPerUnit: 500000, existing: expiredExisting, nowSeconds: now },
    );
    expect(expiredMetaEdit.firstError).toBe('');
    expect(expiredMetaEdit.payload).toMatchObject({
      id: 55,
      name: '已过期密钥-归档',
      expired_time: pastExpiredTime,
      allow_ips: '203.0.113.9',
    });

    // Explicitly changing expiry of an already-expired key to another past timestamp still fails validation
    const expiredChangedPast = buildApiKeyPayload(
      { ...expiredInitial, customExpiry: '2020-01-01T00:00' },
      { quotaPerUnit: 500000, existing: expiredExisting, nowSeconds: now },
    );
    expect(expiredChangedPast.payload).toBeNull();
    expect(expiredChangedPast.errors.expiry).toContain('晚于当前时间');

    // Switching an already-expired key to never expire clears expiry cleanly
    const expiredToNever = buildApiKeyPayload(
      { ...expiredInitial, ...applyExpiryPreset('never', now) },
      { quotaPerUnit: 500000, existing: expiredExisting, nowSeconds: now },
    );
    expect(expiredToNever.firstError).toBe('');
    expect(expiredToNever.payload.expired_time).toBe(-1);

    // Overdrawn key (remain_quota < 0) can be repaired to positive CNY quota with negative expected_remain_quota
    const overdrawnKey = { ...existing, remain_quota: -500 };
    const overdrawnForm = {
      ...createInitialApiKeyForm(overdrawnKey, 500000),
      quotaCNY: '0.002',
    };
    const repairedPayload = buildApiKeyPayload(overdrawnForm, {
      quotaPerUnit: 500000,
      existing: overdrawnKey,
      nowSeconds: now,
    });
    expect(repairedPayload.firstError).toBe('');
    expect(repairedPayload.payload).toMatchObject({
      id: 42,
      remain_quota: 1000,
      update_remain_quota: true,
      expected_remain_quota: -500,
    });
  });

  it('fetches fresh GET /api/token/:id on edit open and sends update_remain_quota=false when quota is untouched', async () => {
    const dom = new JSDOM('<div id="root"></div>', { url: 'https://beeftv.app/console/token' });
    const keys = ['window', 'document', 'navigator', 'HTMLElement', 'localStorage', 'sessionStorage', 'fetch', 'IS_REACT_ACT_ENVIRONMENT'];
    const previous = Object.fromEntries(keys.map(k => [k, globalThis[k]]));
    const requests = [];
    let liveRemainQuota = 32 * 500000;

    const fakeFetch = async (input, init = {}) => {
      const url = new URL(String(input), 'https://beeftv.app');
      const method = (init.method || 'GET').toUpperCase();
      const body = init.body ? JSON.parse(init.body) : null;
      requests.push({ method, path: url.pathname + url.search, body });

      if (url.pathname === '/api/status') {
        return Response.json({
          success: true,
          data: {
            quota_per_unit: 500000,
            site_context: {
              market: 'enterprise',
              site_variant: 'beeftv',
              api_base: 'https://beeftv.app/v1',
              public_origin: 'https://beeftv.app',
            },
          },
        });
      }
      if (method === 'GET' && url.pathname === '/api/token/') {
        return Response.json({
          success: true,
          data: {
            total: 1,
            items: [
              {
                id: 21,
                name: '生产渲染节点',
                key: 'beef**********8888',
                status: 1,
                can_enable: true,
                unlimited_quota: false,
                // List snapshot initially had 50 CNY before live consumption dropped it to 32 CNY
                remain_quota: requests.filter(r => r.path.startsWith('/api/token/?')).length === 1 ? 50 * 500000 : liveRemainQuota,
                used_quota: 18 * 500000,
                expired_time: -1,
                allow_ips: '',
                created_time: 1_800_000_000,
              },
            ],
          },
        });
      }
      if (method === 'GET' && url.pathname === '/api/token/21') {
        return Response.json({
          success: true,
          data: {
            id: 21,
            name: '生产渲染节点',
            key: 'beef**********8888',
            status: 1,
            can_enable: true,
            unlimited_quota: false,
            remain_quota: liveRemainQuota,
            used_quota: 18 * 500000,
            expired_time: -1,
            allow_ips: '',
            created_time: 1_800_000_000,
          },
        });
      }
      if (method === 'PUT' && url.pathname === '/api/token/') {
        if (body.update_remain_quota === true) {
          const delta = body.remain_quota - body.expected_remain_quota;
          liveRemainQuota += delta;
        }
        return Response.json({ success: true, data: { id: 21 } });
      }
      throw new Error(`Unexpected fetch: ${method} ${url.pathname}`);
    };

    Object.assign(globalThis, {
      window: dom.window,
      document: dom.window.document,
      navigator: dom.window.navigator,
      HTMLElement: dom.window.HTMLElement,
      localStorage: dom.window.localStorage,
      sessionStorage: dom.window.sessionStorage,
      fetch: fakeFetch,
      IS_REACT_ACT_ENVIRONMENT: true,
    });
    dom.window.fetch = fakeFetch;
    dom.window.HTMLElement.prototype.attachEvent = () => {};
    dom.window.HTMLElement.prototype.detachEvent = () => {};
    dom.window.localStorage.setItem('user', JSON.stringify({ id: 1, username: 'tester' }));
    resetEnterpriseSiteCheck();

    const root = createRoot(dom.window.document.querySelector('#root'));
    try {
      await act(async () => {
        root.render(
          <MemoryRouter initialEntries={['/console/token']}>
            <StatusContext.Provider value={[{ status: { quota_per_unit: 500000 } }, () => {}]}>
              <GlobalApiKeys />
            </StatusContext.Provider>
          </MemoryRouter>,
        );
      });
      await act(async () => {
        await new Promise(resolve => setTimeout(resolve, 15));
      });

      const editBtn = dom.window.document.querySelector('button[aria-label="编辑 生产渲染节点 设置"]');
      expect(editBtn).not.toBeNull();

      await act(async () => {
        editBtn.click();
        await new Promise(resolve => setTimeout(resolve, 15));
      });

      // Verify GET /api/token/21 was called and fresh 32 CNY (not stale 50 CNY) is displayed with "剩余可用额度（人民币）"
      expect(requests.some(r => r.method === 'GET' && r.path === '/api/token/21')).toBe(true);
      const quotaInput = dom.window.document.querySelector('#api-key-quota');
      expect(quotaInput).not.toBeNull();
      expect(quotaInput.getAttribute('aria-label')).toBe('剩余可用额度（人民币）');
      expect(quotaInput.value).toBe('32');

      // Change expiry preset to "7 天" WITHOUT touching quota, then save -> must send update_remain_quota: false
      const preset7dBtn = [...dom.window.document.querySelectorAll('button')].find(
        node => node.textContent === '7 天',
      );
      expect(preset7dBtn).toBeDefined();
      await act(async () => {
        preset7dBtn.click();
      });

      const saveBtn = [...dom.window.document.querySelectorAll('button')].find(
        node => node.textContent === '保存设置',
      );
      expect(saveBtn).toBeDefined();
      await act(async () => {
        saveBtn.click();
        await new Promise(resolve => setTimeout(resolve, 15));
      });

      const putReq = requests.find(r => r.method === 'PUT' && r.path === '/api/token/');
      expect(putReq).toBeDefined();
      expect(putReq.body.update_remain_quota).toBe(false);
      expect(putReq.body.expired_time).toBeGreaterThan(0);
      expect(liveRemainQuota).toBe(32 * 500000);
    } finally {
      await act(async () => {
        root.unmount();
      });
      resetEnterpriseSiteCheck();
      for (const k of keys) {
        if (previous[k] === undefined) delete globalThis[k];
        else globalThis[k] = previous[k];
      }
      dom.window.close();
    }
  });

  it('supports one-click Agent prompt copy, optional key injection without leaking plaintext to DOM', async () => {
    const dom = new JSDOM('<div id="root"></div>', { url: 'https://beeftv.cn/console/token' });
    const keys = ['window', 'document', 'navigator', 'HTMLElement', 'localStorage', 'sessionStorage', 'fetch', 'IS_REACT_ACT_ENVIRONMENT'];
    const previous = Object.fromEntries(keys.map(k => [k, globalThis[k]]));
    const requests = [];
    const copied = [];

    const fakeFetch = async (input, init = {}) => {
      const url = new URL(String(input), 'https://beeftv.cn');
      const method = (init.method || 'GET').toUpperCase();
      requests.push({ method, path: url.pathname + url.search });

      if (url.pathname === '/api/status') {
        return Response.json({
          success: true,
          data: {
            quota_per_unit: 500000,
            site_context: {
              market: 'enterprise',
              site_variant: 'beeftv',
              api_base: 'https://beeftv.cn/v1',
              public_origin: 'https://beeftv.cn',
            },
          },
        });
      }
      if (method === 'GET' && url.pathname === '/api/token/') {
        return Response.json({
          success: true,
          data: {
            total: 3,
            items: [
              {
                id: 31,
                name: 'Agent 研发密钥',
                key: 'beef**********3131',
                status: 1,
                can_enable: true,
                unlimited_quota: true,
                expired_time: -1,
                used_quota: 0,
                created_time: 1_800_000_000,
              },
              {
                id: 32,
                name: 'BeefTV 桌面端',
                key: 'beef**********3232',
                status: 1,
                managed: true,
                can_enable: true,
                unlimited_quota: true,
                expired_time: -1,
                used_quota: 0,
                created_time: 1_800_000_000,
              },
              {
                id: 33,
                name: '已停用密钥',
                key: 'beef**********3333',
                status: 2,
                can_enable: true,
                unlimited_quota: true,
                expired_time: -1,
                used_quota: 0,
                created_time: 1_800_000_000,
              },
            ],
          },
        });
      }
      if (method === 'POST' && url.pathname === '/api/token/31/key') {
        return Response.json({
          success: true,
          data: { key: 'beeftv-live-secret-3131' },
        });
      }
      throw new Error(`Unexpected fetch: ${method} ${url.pathname}`);
    };

    Object.defineProperty(dom.window.navigator, 'clipboard', {
      configurable: true,
      value: {
        writeText: async text => {
          copied.push(text);
        },
      },
    });

    Object.assign(globalThis, {
      window: dom.window,
      document: dom.window.document,
      navigator: dom.window.navigator,
      HTMLElement: dom.window.HTMLElement,
      localStorage: dom.window.localStorage,
      sessionStorage: dom.window.sessionStorage,
      fetch: fakeFetch,
      IS_REACT_ACT_ENVIRONMENT: true,
    });
    dom.window.fetch = fakeFetch;
    dom.window.HTMLElement.prototype.attachEvent = () => {};
    dom.window.HTMLElement.prototype.detachEvent = () => {};
    dom.window.localStorage.setItem('user', JSON.stringify({ id: 1, username: 'tester' }));
    resetEnterpriseSiteCheck();

    const root = createRoot(dom.window.document.querySelector('#root'));
    try {
      await act(async () => {
        root.render(
          <MemoryRouter initialEntries={['/console/token']}>
            <StatusContext.Provider
              value={[
                {
                  status: {
                    quota_per_unit: 500000,
                    site_context: {
                      api_base: 'https://beeftv.cn/v1',
                      public_origin: 'https://beeftv.cn',
                    },
                  },
                },
                () => {},
              ]}
            >
              <GlobalApiKeys />
            </StatusContext.Provider>
          </MemoryRouter>,
        );
      });
      await act(async () => {
        await new Promise(resolve => setTimeout(resolve, 15));
      });

      const select = dom.window.document.querySelector('#api-key-agent-select');
      expect(select).not.toBeNull();
      expect(select.textContent).toContain('Agent 研发密钥');

      // Default checked: on-screen preview stays masked, copy fetches plaintext on demand
      const includeCheckbox = dom.window.document.querySelector('.api-key-agent-include-toggle input');
      expect(includeCheckbox).not.toBeNull();
      expect(includeCheckbox.checked).toBe(true);
      const initialPreview = dom.window.document.querySelector('.api-key-agent-preview')?.textContent || '';
      expect(initialPreview).toContain('sk-beef**********3131');
      expect(initialPreview).not.toContain('beeftv-live-secret-3131');

      const copyPromptBtn = [...dom.window.document.querySelectorAll('button')].find(
        node => node.textContent?.includes('复制提示词'),
      );
      expect(copyPromptBtn).toBeDefined();
      await act(async () => {
        copyPromptBtn.click();
        await new Promise(resolve => setTimeout(resolve, 15));
      });
      expect(requests.filter(r => r.path === '/api/token/31/key').length).toBe(1);
      expect(copied[0]).toContain('https://beeftv.cn/v1');
      expect(copied[0]).toContain('https://docs.beeftv.cn/openapi.json');
      expect(copied[0]).toContain('BEEFTV_API_KEY=sk-beeftv-live-secret-3131');

      // Switch to migrate mode + opt out of including key -> NO key reveal call, placeholder prompt only
      const migrateBtn = [...dom.window.document.querySelectorAll('button')].find(
        node => node.textContent === '迁移已有项目',
      );
      expect(migrateBtn).toBeDefined();
      await act(async () => {
        migrateBtn.click();
        includeCheckbox.click();
      });

      const previewText = dom.window.document.querySelector('.api-key-agent-preview')?.textContent || '';
      expect(previewText).toContain('迁移到 BeefTV 云端 API');
      expect(previewText).not.toContain('sk-beef**********3131');
      expect(previewText).not.toContain('beeftv-live-secret-3131');

      await act(async () => {
        copyPromptBtn.click();
        await new Promise(resolve => setTimeout(resolve, 15));
      });
      expect(requests.filter(r => r.path === '/api/token/31/key').length).toBe(1);
      expect(copied[1]).not.toContain('beeftv-live-secret-3131');
      expect(copied[1]).toContain('迁移到 BeefTV 云端 API');
    } finally {
      await act(async () => {
        root.unmount();
      });
      resetEnterpriseSiteCheck();
      for (const k of keys) {
        if (previous[k] === undefined) delete globalThis[k];
        else globalThis[k] = previous[k];
      }
      dom.window.close();
    }
  });

  it('does not disguise token list load failure as empty state in AgentSetupCard and auto-selects newly created keys', async () => {
    const dom = new JSDOM('<div id="root"></div>', { url: 'https://beeftv.cn/console/token' });
    const keys = ['window', 'document', 'navigator', 'HTMLElement', 'localStorage', 'sessionStorage', 'fetch', 'IS_REACT_ACT_ENVIRONMENT'];
    const previous = Object.fromEntries(keys.map(k => [k, globalThis[k]]));
    let failTokenList = true;
    const tokenList = [
      {
        id: 41,
        name: '已有密钥',
        key: 'beef**********4141',
        status: 1,
        can_enable: true,
        unlimited_quota: true,
        expired_time: -1,
        used_quota: 0,
        created_time: 1_800_000_000,
      },
    ];

    const fakeFetch = async (input, init = {}) => {
      const url = new URL(String(input), 'https://beeftv.cn');
      const method = (init.method || 'GET').toUpperCase();
      if (url.pathname === '/api/status') {
        return Response.json({
          success: true,
          data: {
            quota_per_unit: 500000,
            site_context: {
              market: 'enterprise',
              site_variant: 'beeftv',
              api_base: 'https://beeftv.cn/v1',
              public_origin: 'https://beeftv.cn',
            },
          },
        });
      }
      if (method === 'GET' && url.pathname === '/api/token/') {
        if (failTokenList) {
          return Response.json({ success: false, message: '密钥服务暂不可用' }, { status: 500 });
        }
        return Response.json({
          success: true,
          data: { total: tokenList.length, items: tokenList },
        });
      }
      if (method === 'POST' && url.pathname === '/api/token/') {
        tokenList.unshift({
          id: 42,
          name: '新建 Agent 密钥',
          key: 'beef**********4242',
          status: 1,
          can_enable: true,
          unlimited_quota: true,
          expired_time: -1,
          used_quota: 0,
          created_time: 1_800_000_100,
        });
        return Response.json({ success: true, data: { id: 42 } });
      }
      throw new Error(`Unexpected fetch: ${method} ${url.pathname}`);
    };

    Object.assign(globalThis, {
      window: dom.window,
      document: dom.window.document,
      navigator: dom.window.navigator,
      HTMLElement: dom.window.HTMLElement,
      localStorage: dom.window.localStorage,
      sessionStorage: dom.window.sessionStorage,
      fetch: fakeFetch,
      IS_REACT_ACT_ENVIRONMENT: true,
    });
    dom.window.fetch = fakeFetch;
    dom.window.HTMLElement.prototype.attachEvent = () => {};
    dom.window.HTMLElement.prototype.detachEvent = () => {};
    dom.window.localStorage.setItem('user', JSON.stringify({ id: 1, username: 'tester' }));
    resetEnterpriseSiteCheck();

    const root = createRoot(dom.window.document.querySelector('#root'));
    try {
      await act(async () => {
        root.render(
          <MemoryRouter initialEntries={['/console/token']}>
            <StatusContext.Provider value={[{ status: { quota_per_unit: 500000 } }, () => {}]}>
              <GlobalApiKeys />
            </StatusContext.Provider>
          </MemoryRouter>,
        );
      });
      await act(async () => {
        await new Promise(resolve => setTimeout(resolve, 20));
      });

      const step2Text = dom.window.document.querySelector('.api-key-agent-step--key')?.textContent || '';
      expect(step2Text).toContain('密钥读取失败，请刷新列表');
      expect(step2Text).not.toContain('尚无可用普通密钥');
      const copyBtnOnError = dom.window.document.querySelector('.api-key-agent-copy-btn');
      expect(copyBtnOnError?.textContent).toContain('复制提示词');
      expect(copyBtnOnError?.disabled).toBe(true);

      // Recover list, collapse panel, then create a new key -> auto-expands and selects key 42
      failTokenList = false;
      const refreshBtn = [...dom.window.document.querySelectorAll('button')].find(
        node => node.textContent?.includes('刷新'),
      );
      await act(async () => {
        refreshBtn.click();
        await new Promise(resolve => setTimeout(resolve, 20));
      });

      const collapseBtn = dom.window.document.querySelector('.api-key-agent-toggle');
      await act(async () => {
        collapseBtn.click();
      });
      expect(dom.window.document.querySelector('#api-key-agent-body')).toBeNull();

      const headerCreateBtn = [...dom.window.document.querySelectorAll('.global-workspace-header button')].find(
        node => node.textContent?.includes('创建 API Key'),
      );
      await act(async () => {
        headerCreateBtn.click();
        await new Promise(resolve => setTimeout(resolve, 15));
      });
      const nameInput = dom.window.document.querySelector('#api-key-name');
      expect(nameInput).not.toBeNull();
      const propsKey = Object.keys(nameInput).find(k => k.startsWith('__reactProps$'));
      expect(propsKey).toBeDefined();
      await act(async () => {
        nameInput.value = '新建 Agent 密钥';
        nameInput[propsKey].onChange({ target: nameInput });
      });
      const submitBtn = [...dom.window.document.querySelectorAll('.api-key-dialog button')].find(
        node => node.textContent === '创建',
      );
      expect(submitBtn).toBeDefined();
      expect(submitBtn.disabled).toBe(false);
      await act(async () => {
        submitBtn.click();
        await new Promise(resolve => setTimeout(resolve, 25));
      });

      expect(dom.window.document.querySelector('#api-key-agent-body')).not.toBeNull();
      const select = dom.window.document.querySelector('#api-key-agent-select');
      expect(select?.textContent).toContain('新建 Agent 密钥');
    } finally {
      await act(async () => {
        root.unmount();
      });
      resetEnterpriseSiteCheck();
      for (const k of keys) {
        if (previous[k] === undefined) delete globalThis[k];
        else globalThis[k] = previous[k];
      }
      dom.window.close();
    }
  });

  it('keeps the selector in place and requires explicit creation when no usable key exists', async () => {
    const dom = new JSDOM('<div id="root"></div>', { url: 'https://beeftv.cn/console/token' });
    const keys = ['window', 'document', 'navigator', 'HTMLElement', 'localStorage', 'sessionStorage', 'fetch', 'IS_REACT_ACT_ENVIRONMENT'];
    const previous = Object.fromEntries(keys.map(k => [k, globalThis[k]]));
    const copied = [];
    const requests = [];
    const tokenList = [
      {
        id: 51,
        name: 'BeefTV 桌面端',
        key: 'beef**********5151',
        status: 1,
        managed: true,
        can_enable: true,
        unlimited_quota: true,
        expired_time: -1,
        used_quota: 0,
        created_time: 1_800_000_000,
      },
    ];

    const fakeFetch = async (input, init = {}) => {
      const url = new URL(String(input), 'https://beeftv.cn');
      const method = (init.method || 'GET').toUpperCase();
      const body = init.body ? JSON.parse(init.body) : null;
      requests.push({ method, path: url.pathname, body });

      if (url.pathname === '/api/status') {
        return Response.json({
          success: true,
          data: {
            quota_per_unit: 500000,
            site_context: {
              market: 'enterprise',
              site_variant: 'beeftv',
              api_base: 'https://beeftv.cn/v1',
              public_origin: 'https://beeftv.cn',
            },
          },
        });
      }
      if (method === 'GET' && url.pathname === '/api/token/') {
        return Response.json({
          success: true,
          data: { total: tokenList.length, items: tokenList },
        });
      }
      throw new Error(`Unexpected fetch: ${method} ${url.pathname}`);
    };

    Object.defineProperty(dom.window.navigator, 'clipboard', {
      configurable: true,
      value: {
        writeText: async text => {
          copied.push(text);
        },
      },
    });

    Object.assign(globalThis, {
      window: dom.window,
      document: dom.window.document,
      navigator: dom.window.navigator,
      HTMLElement: dom.window.HTMLElement,
      localStorage: dom.window.localStorage,
      sessionStorage: dom.window.sessionStorage,
      fetch: fakeFetch,
      IS_REACT_ACT_ENVIRONMENT: true,
    });
    dom.window.fetch = fakeFetch;
    dom.window.HTMLElement.prototype.attachEvent = () => {};
    dom.window.HTMLElement.prototype.detachEvent = () => {};
    dom.window.localStorage.setItem('user', JSON.stringify({ id: 1, username: 'tester' }));
    resetEnterpriseSiteCheck();

    const root = createRoot(dom.window.document.querySelector('#root'));
    try {
      await act(async () => {
        root.render(
          <MemoryRouter initialEntries={['/console/token']}>
            <StatusContext.Provider
              value={[
                {
                  status: {
                    quota_per_unit: 500000,
                    site_context: {
                      api_base: 'https://beeftv.cn/v1',
                      public_origin: 'https://beeftv.cn',
                    },
                  },
                },
                () => {},
              ]}
            >
              <GlobalApiKeys />
            </StatusContext.Provider>
          </MemoryRouter>,
        );
      });
      await act(async () => {
        await new Promise(resolve => setTimeout(resolve, 20));
      });

      const select = dom.window.document.querySelector('#api-key-agent-select');
      expect(select?.textContent).toContain('暂无可用密钥，请先新建');
      expect(select?.getAttribute('aria-disabled')).toBe('true');
      const createBtn = dom.window.document.querySelector('.api-key-agent-new-inline');
      expect(createBtn?.textContent).toBe('新建');
      expect(createBtn?.disabled).toBe(false);

      const copyBtn = dom.window.document.querySelector('.api-key-agent-copy-btn');
      expect(copyBtn?.disabled).toBe(true);
      await act(async () => { copyBtn.click(); });
      expect(copied).toHaveLength(0);

      const includeKey = dom.window.document.querySelector('.api-key-agent-include-toggle input');
      await act(async () => { includeKey.click(); });
      expect(copyBtn?.disabled).toBe(false);
      await act(async () => {
        copyBtn.click();
        await new Promise(resolve => setTimeout(resolve, 15));
      });
      expect(copied[0]).toContain('若当前环境尚无');
      expect(requests.some(request => request.method === 'POST')).toBe(false);
    } finally {
      await act(async () => {
        root.unmount();
      });
      resetEnterpriseSiteCheck();
      for (const k of keys) {
        if (previous[k] === undefined) delete globalThis[k];
        else globalThis[k] = previous[k];
      }
      dom.window.close();
    }
  });

  it('hides external API global control bar for regular users and non-root admins', () => {
    for (const role of [1, 10]) {
      const html = renderToStaticMarkup(
        <MemoryRouter initialEntries={['/console/token']}>
          <UserContext.Provider value={[{ user: { id: 2, role } }, () => {}]}>
            <StatusContext.Provider value={[{ status: {} }, () => {}]}>
              <GlobalApiKeys initialItems={[]} />
            </StatusContext.Provider>
          </UserContext.Provider>
        </MemoryRouter>,
      );
      expect(html).not.toContain('外部 API 总控');
      expect(html).not.toContain('保存限流');
    }

    const rootHtml = renderToStaticMarkup(
      <MemoryRouter initialEntries={['/console/token']}>
        <UserContext.Provider value={[{ user: { id: 1, role: 100 } }, () => {}]}>
          <StatusContext.Provider
            value={[
              {
                status: {
                  external_api_max_concurrent_per_user: 5,
                  external_api_image_ipm_per_user: 20,
                  external_api_request_rpm_per_user: 20,
                },
              },
              () => {},
            ]}
          >
            <GlobalApiKeys initialItems={[]} />
          </StatusContext.Provider>
        </UserContext.Provider>
      </MemoryRouter>,
    );
    expect(rootHtml).toContain('外部 API 总控');
    expect(rootHtml).toContain('全站暂停外部 API');
    expect(rootHtml).toContain('禁止网页新建 Key');
    expect(rootHtml).toContain('保存限流');
  });

  it('lets root users load and save external API limits and toggles on /console/token without non-root option fetches', async () => {
    const dom = new JSDOM('<!doctype html><html><body><div id="root"></div></body></html>', {
      url: 'https://beeftv.cn/console/token',
    });
    const keys = [
      'window',
      'document',
      'navigator',
      'HTMLElement',
      'localStorage',
      'sessionStorage',
      'fetch',
      'IS_REACT_ACT_ENVIRONMENT',
    ];
    const previous = Object.fromEntries(keys.map(k => [k, globalThis[k]]));
    const requests = [];
    const dispatchedStatuses = [];

    const fakeFetch = async (input, init = {}) => {
      const url = new URL(typeof input === 'string' ? input : input.url, 'https://beeftv.cn');
      const method = (init.method || 'GET').toUpperCase();
      const body = init.body ? JSON.parse(init.body) : null;
      requests.push({ method, path: url.pathname, body });

      if (url.pathname === '/api/status') {
        return Response.json({
          success: true,
          data: {
            quota_per_unit: 500000,
            site_context: {
              market: 'enterprise',
              site_variant: 'beeftv',
              api_base: 'https://beeftv.cn/v1',
              public_origin: 'https://beeftv.cn',
            },
          },
        });
      }
      if (method === 'GET' && url.pathname === '/api/token/') {
        return Response.json({
          success: true,
          data: { total: 0, items: [] },
        });
      }
      if (method === 'GET' && url.pathname === '/api/option/') {
        return Response.json({
          success: true,
          data: [
            { key: 'token_setting.external_api_disabled', value: 'false' },
            { key: 'token_setting.manual_token_creation_disabled', value: 'false' },
            { key: 'token_setting.external_api_max_concurrent_per_user', value: '5' },
            { key: 'token_setting.external_api_image_ipm_per_user', value: '20' },
            { key: 'token_setting.external_api_request_rpm_per_user', value: '20' },
          ],
        });
      }
      if (method === 'PUT' && url.pathname === '/api/option/') {
        return Response.json({ success: true, message: '' });
      }
      throw new Error(`Unexpected fetch: ${method} ${url.pathname}`);
    };

    Object.assign(globalThis, {
      window: dom.window,
      document: dom.window.document,
      navigator: dom.window.navigator,
      HTMLElement: dom.window.HTMLElement,
      localStorage: dom.window.localStorage,
      sessionStorage: dom.window.sessionStorage,
      fetch: fakeFetch,
      IS_REACT_ACT_ENVIRONMENT: true,
    });
    dom.window.fetch = fakeFetch;
    dom.window.HTMLElement.prototype.attachEvent = () => {};
    dom.window.HTMLElement.prototype.detachEvent = () => {};
    dom.window.localStorage.setItem('user', JSON.stringify({ id: 1, username: 'root', role: 100 }));
    resetEnterpriseSiteCheck();

    const root = createRoot(dom.window.document.querySelector('#root'));
    // Mirror EnterpriseApp.jsx:290 where statusDispatch is recreated on every render.
    function StatefulStatusHost({ children }) {
      const [statusState, setStatusState] = React.useState({
        status: {
          quota_per_unit: 500000,
          site_context: {
            api_base: 'https://beeftv.cn/v1',
            public_origin: 'https://beeftv.cn',
          },
        },
      });
      const statusDispatch = action => {
        dispatchedStatuses.push(action.payload);
        setStatusState({ status: action.payload });
      };
      return (
        <StatusContext.Provider value={[statusState, statusDispatch]}>
          {children}
        </StatusContext.Provider>
      );
    }
    try {
      await act(async () => {
        root.render(
          <MemoryRouter initialEntries={['/console/token']}>
            <UserContext.Provider value={[{ user: { id: 1, role: 100 } }, () => {}]}>
              <StatefulStatusHost>
                <GlobalApiKeys />
              </StatefulStatusHost>
            </UserContext.Provider>
          </MemoryRouter>,
        );
      });
      await act(async () => {
        await new Promise(resolve => setTimeout(resolve, 40));
      });
      expect(requests.filter(r => r.method === 'GET' && r.path === '/api/option/').length).toBe(1);

      const concurrentInput = dom.window.document.querySelector('input[aria-label="单用户并发上限"]');
      const ipmInput = dom.window.document.querySelector('input[aria-label="生图 IPM（张/分）"]');
      const rpmInput = dom.window.document.querySelector('input[aria-label="总请求 RPM（次/分）"]');
      const saveBtn = dom.window.document.querySelector('.api-key-admin-save');

      expect(concurrentInput?.value).toBe('5');
      expect(ipmInput?.value).toBe('20');
      expect(rpmInput?.value).toBe('20');
      expect(saveBtn?.disabled).toBe(true);

      const propsKey = Object.keys(concurrentInput).find(k => k.startsWith('__reactProps$'));
      expect(propsKey).toBeDefined();
      await act(async () => {
        concurrentInput[propsKey].onChange({ target: { value: '8' } });
      });
      expect(saveBtn?.disabled).toBe(false);

      await act(async () => {
        saveBtn.click();
        await new Promise(resolve => setTimeout(resolve, 25));
      });

      const putCalls = requests.filter(r => r.method === 'PUT' && r.path === '/api/option/');
      expect(putCalls).toEqual([
        {
          method: 'PUT',
          path: '/api/option/',
          body: { key: 'token_setting.external_api_max_concurrent_per_user', value: '8' },
        },
      ]);
      expect(dispatchedStatuses.at(-1)?.external_api_max_concurrent_per_user).toBe(8);
      expect(saveBtn?.disabled).toBe(true);

      // Toggle "禁止网页新建 Key" switch -> PUT /api/option/ + StatusContext sync
      const manualCreateSwitch = dom.window.document.querySelector(
        'input[aria-labelledby="api-key-admin-create-label"]',
      );
      expect(manualCreateSwitch).not.toBeNull();
      await act(async () => {
        manualCreateSwitch.click();
        await new Promise(resolve => setTimeout(resolve, 25));
      });
      const toggleCalls = requests.filter(
        r => r.method === 'PUT' && r.path === '/api/option/' && r.body?.key === 'token_setting.manual_token_creation_disabled',
      );
      expect(toggleCalls).toEqual([
        {
          method: 'PUT',
          path: '/api/option/',
          body: { key: 'token_setting.manual_token_creation_disabled', value: 'true' },
        },
      ]);
      expect(dispatchedStatuses.at(-1)?.manual_token_creation_disabled).toBe(true);
      expect(requests.filter(r => r.method === 'GET' && r.path === '/api/option/').length).toBe(1);

      // Re-render as non-root admin (role: 10): control bar unmounts and makes no /api/option/ fetch
      const optionGetsBefore = requests.filter(r => r.method === 'GET' && r.path === '/api/option/').length;
      await act(async () => {
        root.render(
          <MemoryRouter initialEntries={['/console/token']}>
            <UserContext.Provider value={[{ user: { id: 2, role: 10 } }, () => {}]}>
              <StatusContext.Provider value={[{ status: {} }, () => {}]}>
                <GlobalApiKeys />
              </StatusContext.Provider>
            </UserContext.Provider>
          </MemoryRouter>,
        );
      });
      await act(async () => {
        await new Promise(resolve => setTimeout(resolve, 20));
      });
      expect(dom.window.document.querySelector('.api-key-admin-bar')).toBeNull();
      expect(requests.filter(r => r.method === 'GET' && r.path === '/api/option/').length).toBe(
        optionGetsBefore,
      );
    } finally {
      await act(async () => {
        root.unmount();
      });
      resetEnterpriseSiteCheck();
      for (const k of keys) {
        if (previous[k] === undefined) delete globalThis[k];
        else globalThis[k] = previous[k];
      }
      dom.window.close();
    }
  });

  it('locks controls on initial /api/option/ failure, recovers on retry, and never fetches /api/option/ for non-root mounts', async () => {
    const dom = new JSDOM('<!doctype html><html><body><div id="root"></div></body></html>', {
      url: 'https://beeftv.cn/console/token',
    });
    const keys = [
      'window',
      'document',
      'navigator',
      'HTMLElement',
      'localStorage',
      'sessionStorage',
      'fetch',
      'IS_REACT_ACT_ENVIRONMENT',
    ];
    const previous = Object.fromEntries(keys.map(k => [k, globalThis[k]]));
    const requests = [];
    let failOptions = true;

    const fakeFetch = async (input, init = {}) => {
      const url = new URL(typeof input === 'string' ? input : input.url, 'https://beeftv.cn');
      const method = (init.method || 'GET').toUpperCase();
      requests.push({ method, path: url.pathname });

      if (url.pathname === '/api/status') {
        return Response.json({
          success: true,
          data: {
            quota_per_unit: 500000,
            site_context: {
              market: 'enterprise',
              site_variant: 'beeftv',
              api_base: 'https://beeftv.cn/v1',
              public_origin: 'https://beeftv.cn',
            },
          },
        });
      }
      if (method === 'GET' && url.pathname === '/api/token/') {
        return Response.json({ success: true, data: { total: 0, items: [] } });
      }
      if (method === 'GET' && url.pathname === '/api/option/') {
        if (failOptions) {
          return Response.json({ success: false, message: '上游超时' }, { status: 502 });
        }
        return Response.json({
          success: true,
          data: [
            { key: 'token_setting.external_api_disabled', value: 'true' },
            { key: 'token_setting.manual_token_creation_disabled', value: 'false' },
            { key: 'token_setting.external_api_max_concurrent_per_user', value: '5' },
            { key: 'token_setting.external_api_image_ipm_per_user', value: '20' },
            { key: 'token_setting.external_api_request_rpm_per_user', value: '20' },
          ],
        });
      }
      throw new Error(`Unexpected fetch: ${method} ${url.pathname}`);
    };

    Object.assign(globalThis, {
      window: dom.window,
      document: dom.window.document,
      navigator: dom.window.navigator,
      HTMLElement: dom.window.HTMLElement,
      localStorage: dom.window.localStorage,
      sessionStorage: dom.window.sessionStorage,
      fetch: fakeFetch,
      IS_REACT_ACT_ENVIRONMENT: true,
    });
    dom.window.fetch = fakeFetch;
    dom.window.HTMLElement.prototype.attachEvent = () => {};
    dom.window.HTMLElement.prototype.detachEvent = () => {};
    dom.window.localStorage.setItem('user', JSON.stringify({ id: 2, username: 'admin', role: 10 }));
    resetEnterpriseSiteCheck();

    const root = createRoot(dom.window.document.querySelector('#root'));
    try {
      // Initial mount as non-root admin (role: 10): zero /api/option/ fetches
      await act(async () => {
        root.render(
          <MemoryRouter initialEntries={['/console/token']}>
            <UserContext.Provider value={[{ user: { id: 2, role: 10 } }, () => {}]}>
              <StatusContext.Provider value={[{ status: {} }, () => {}]}>
                <GlobalApiKeys />
              </StatusContext.Provider>
            </UserContext.Provider>
          </MemoryRouter>,
        );
      });
      await act(async () => {
        await new Promise(resolve => setTimeout(resolve, 25));
      });
      expect(dom.window.document.querySelector('.api-key-admin-bar')).toBeNull();
      expect(requests.some(r => r.path === '/api/option/')).toBe(false);

      // Initial mount as Root with failed GET /api/option/: controls stay disabled & retry recovers
      dom.window.localStorage.setItem('user', JSON.stringify({ id: 1, username: 'root', role: 100 }));
      await act(async () => {
        root.render(
          <MemoryRouter initialEntries={['/console/token']}>
            <UserContext.Provider value={[{ user: { id: 1, role: 100 } }, () => {}]}>
              <StatusContext.Provider value={[{ status: {} }, () => {}]}>
                <GlobalApiKeys />
              </StatusContext.Provider>
            </UserContext.Provider>
          </MemoryRouter>,
        );
      });
      await act(async () => {
        await new Promise(resolve => setTimeout(resolve, 25));
      });

      expect(dom.window.document.querySelector('input[aria-label="单用户并发上限"]')?.disabled).toBe(true);
      expect(
        dom.window.document.querySelector('input[aria-labelledby="api-key-admin-pause-label"]')?.disabled,
      ).toBe(true);
      const retryBtn = dom.window.document.querySelector('.api-key-admin-retry');
      expect(retryBtn?.textContent).toBe('重试加载');

      failOptions = false;
      await act(async () => {
        retryBtn.click();
        await new Promise(resolve => setTimeout(resolve, 25));
      });
      expect(dom.window.document.querySelector('.api-key-admin-retry')).toBeNull();
      expect(dom.window.document.querySelector('input[aria-label="单用户并发上限"]')?.disabled).toBe(false);
      expect(dom.window.document.querySelector('input[aria-label="单用户并发上限"]')?.value).toBe('5');
    } finally {
      await act(async () => {
        root.unmount();
      });
      resetEnterpriseSiteCheck();
      for (const k of keys) {
        if (previous[k] === undefined) delete globalThis[k];
        else globalThis[k] = previous[k];
      }
      dom.window.close();
    }
  });
});
