import React, { act } from 'react';
import { describe, expect, it, mock } from 'bun:test';
import { createRoot } from 'react-dom/client';
import { renderToStaticMarkup } from 'react-dom/server';
import { MemoryRouter } from 'react-router-dom';
import { JSDOM } from 'jsdom';
import { UserContext } from '../../../context/User';
import { StatusContext } from '../../../context/Status';
import {
  bytesToGBInput,
  canManageTeamMember,
  computeSubscribeCostFen,
  estimateSeatExpansionFen,
  formatBytes,
  formatFenCNY,
  formatMemberStorageSummary,
  inviteStatusInfo,
  parseGBInputToBytes,
  validateCNYInput,
} from './membership-team-helpers.mjs';
import { buildApiKeyPayload, createInitialApiKeyForm } from './api-key-list.mjs';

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

const { default: GlobalMembershipTeam } = await import('./GlobalMembershipTeam');
const { MembershipCheckoutQRPanel } = await import('./MembershipModals');
const { default: GlobalApiKeys } = await import('./GlobalApiKeys');
const { default: TeamUsageLogsPanel } = await import('./TeamUsageLogsPanel');
const { summarizeTeamUsage } = await import('./TeamOverview');
const { API } = await import('./runtime');
const { default: TeamControlTab } = await import('./TeamControlTab');

const GB = 1024 ** 3;
const TB = 1024 ** 4;

const SAMPLE_PLANS = [
  {
    code: 'free',
    name: '免费版',
    description: '个人轻度云同步与体验',
    scope: 'personal',
    monthly_price_fen: 0,
    yearly_price_fen: 0,
    extra_seat_monthly_fen: 0,
    extra_seat_yearly_fen: 0,
    storage_limit_bytes: 1 * GB,
    monthly_download_bytes: 5 * GB,
    version_history_days: 7,
    included_seats: 1,
    max_seats: 1,
    monthly_bonus_quota: 0,
  },
  {
    code: 'pro',
    name: 'Pro 会员',
    description: '个人创作者高频云同步',
    scope: 'personal',
    monthly_price_fen: 2900,
    yearly_price_fen: 29900,
    extra_seat_monthly_fen: 0,
    extra_seat_yearly_fen: 0,
    storage_limit_bytes: 50 * GB,
    monthly_download_bytes: 100 * GB,
    version_history_days: 30,
    included_seats: 1,
    max_seats: 1,
    monthly_bonus_quota: 0,
  },
  {
    code: 'studio',
    name: 'Studio 团队版',
    description: '工作室多人协作与共享算力池调控',
    scope: 'team',
    monthly_price_fen: 29900,
    yearly_price_fen: 298000,
    extra_seat_monthly_fen: 4900,
    extra_seat_yearly_fen: 49000,
    storage_limit_bytes: 200 * GB,
    monthly_download_bytes: 1 * TB,
    version_history_days: 90,
    included_seats: 5,
    max_seats: 50,
    monthly_bonus_quota: 0,
  },
];

describe('membership-team-helpers', () => {
  it('formats storage sizes and CNY prices cleanly', () => {
    expect(formatBytes(1 * GB)).toBe('1 GB');
    expect(formatBytes(200 * GB)).toBe('200 GB');
    expect(formatBytes(1 * TB)).toBe('1 TB');
    expect(formatFenCNY(2900)).toContain('29');
    expect(formatFenCNY(298000)).toContain('2,980');
  });

  it('computes subscribe cost including extra Studio seats and yearly seat expansion cap', () => {
    expect(computeSubscribeCostFen(SAMPLE_PLANS[1], 'monthly', 3)).toBe(2900);
    expect(computeSubscribeCostFen(SAMPLE_PLANS[2], 'monthly', 2)).toBe(29900 + 2 * 4900);
    expect(computeSubscribeCostFen(SAMPLE_PLANS[2], 'yearly', 1)).toBe(298000 + 49000);
    // Fallback when extra_seat_yearly_fen is 0 matches backend monthly*12
    expect(computeSubscribeCostFen({ ...SAMPLE_PLANS[2], extra_seat_yearly_fen: 0 }, 'yearly', 1)).toBe(298000 + 4900 * 12);
    const now = 1_800_000_000;
    // Monthly mid-cycle (15 days left -> 1 month = ¥49/seat)
    expect(estimateSeatExpansionFen(SAMPLE_PLANS[2], 'monthly', 2, now + 15 * 86400, now)).toBe(2 * 4900);
    // Yearly full year (360 days left -> capped at ¥490/seat, never ¥588/seat)
    expect(estimateSeatExpansionFen(SAMPLE_PLANS[2], 'yearly', 2, now + 360 * 86400, now)).toBe(2 * 49000);
  });

  it('validates CNY decimal inputs accurately', () => {
    expect(validateCNYInput('100')).toBe('');
    expect(validateCNYInput('12.3456')).toBe('');
    expect(validateCNYInput('0')).not.toBe('');
    expect(validateCNYInput('0', { allowZero: true })).toBe('');
    expect(validateCNYInput('1.23456')).not.toBe('');
    expect(validateCNYInput('-5')).not.toBe('');
  });

  it('enforces team member role management hierarchy', () => {
    expect(canManageTeamMember('owner', 1, { user_id: 1, role: 'owner' })).toEqual({
      canEdit: false,
      canRemove: false,
      canLeave: false,
    });
    expect(canManageTeamMember('owner', 1, { user_id: 2, role: 'admin' })).toEqual({
      canEdit: true,
      canRemove: true,
      canLeave: false,
    });
    expect(canManageTeamMember('admin', 2, { user_id: 3, role: 'admin' })).toEqual({
      canEdit: false,
      canRemove: false,
      canLeave: false,
    });
    expect(canManageTeamMember('admin', 2, { user_id: 4, role: 'member' })).toEqual({
      canEdit: true,
      canRemove: true,
      canLeave: false,
    });
    expect(canManageTeamMember('member', 4, { user_id: 4, role: 'member' })).toEqual({
      canEdit: false,
      canRemove: false,
      canLeave: true,
    });
  });

  it('classifies invite statuses cleanly', () => {
    const now = 1_800_000_000;
    expect(inviteStatusInfo({ status: 'active', max_uses: 3, used_count: 1, expires_at: now + 60 }, now).key).toBe('active');
    expect(inviteStatusInfo({ status: 'revoked', max_uses: 3, used_count: 0, expires_at: now + 60 }, now).key).toBe('revoked');
    expect(inviteStatusInfo({ status: 'active', max_uses: 1, used_count: 1, expires_at: now + 60 }, now).key).toBe('exhausted');
    expect(inviteStatusInfo({ status: 'active', max_uses: 3, used_count: 0, expires_at: now - 10 }, now).key).toBe('expired');
  });

  it('parses and formats member cloud storage limits cleanly', () => {
    expect(parseGBInputToBytes('')).toEqual({ bytes: 0, error: '' });
    expect(parseGBInputToBytes('50')).toEqual({ bytes: 50 * GB, error: '' });
    expect(parseGBInputToBytes('-1').error).not.toBe('');
    expect(bytesToGBInput(50 * GB)).toBe('50');
    expect(bytesToGBInput(0)).toBe('');
    expect(formatMemberStorageSummary({ storage_used_bytes: 0, storage_limit_bytes: 0 })).toBe('共用团队池');
    expect(formatMemberStorageSummary({ storage_used_bytes: 2 * GB, storage_limit_bytes: 50 * GB })).toBe('2 GB / 50 GB');
  });
});

describe('GlobalMembershipTeam SSR rendering', () => {
  it('renders plan cards with calm download allowances and no 429/CDN technical jargon', () => {
    const html = renderToStaticMarkup(
      <MemoryRouter initialEntries={['/console/membership?tab=plans']}>
        <UserContext.Provider value={[{ user: { id: 1 } }, () => {}]}>
          <StatusContext.Provider value={[{ status: { quota_per_unit: 500000 } }, () => {}]}>
            <GlobalMembershipTeam
              initialData={{
                plans: SAMPLE_PLANS,
                personal_membership: {
                  plan_code: 'free',
                  plan_name: '免费版',
                  storage_limit_bytes: 1 * GB,
                  current_period_end: 0,
                  status: 'active',
                },
                teams: [],
                wallet_quota: 500 * 500000,
                quota_per_unit: 500000,
                billing_month: '2026-12',
              }}
            />
          </StatusContext.Provider>
        </UserContext.Provider>
      </MemoryRouter>,
    );

    expect(html).toContain('会员与团队');
    expect(html).toContain('免费版');
    expect(html).toContain('Pro 会员');
    expect(html).toContain('Studio 团队版');
    expect(html).toContain('每月 100 GB 云端下载流量');
    expect(html).toContain('每月 1 TB 云端下载流量');
    expect(html).not.toContain('429');
    expect(html).not.toContain('CDN');
    expect(html).not.toContain('IP 限流');
  });

  it('renders active Pro status pill from backend status field without requiring non-existent active boolean', () => {
    const html = renderToStaticMarkup(
      <MemoryRouter initialEntries={['/console/membership?tab=plans']}>
        <UserContext.Provider value={[{ user: { id: 1 } }, () => {}]}>
          <StatusContext.Provider value={[{ status: { quota_per_unit: 500000 } }, () => {}]}>
            <GlobalMembershipTeam
              initialData={{
                plans: SAMPLE_PLANS,
                personal_membership: {
                  plan_code: 'pro',
                  plan_name: 'Pro 个人版',
                  storage_limit_bytes: 50 * GB,
                  current_period_end: 1_900_000_000,
                  status: 'active',
                },
                teams: [],
                wallet_quota: 500 * 500000,
                quota_per_unit: 500000,
                billing_month: '2026-12',
              }}
            />
          </StatusContext.Provider>
        </UserContext.Provider>
      </MemoryRouter>,
    );
    expect(html).toContain('Pro 个人版');
    expect(html).toContain('生效中');
  });

  it('renders personal cloud storage usage, monthly download meter, and trash cleanup action when present', () => {
    const html = renderToStaticMarkup(
      <MemoryRouter initialEntries={['/console/membership?tab=plans']}>
        <UserContext.Provider value={[{ user: { id: 1 } }, () => {}]}>
          <StatusContext.Provider value={[{ status: { quota_per_unit: 500000 } }, () => {}]}>
            <GlobalMembershipTeam
              initialData={{
                plans: SAMPLE_PLANS,
                personal_membership: {
                  plan_code: 'pro',
                  plan_name: 'Pro 个人版',
                  storage_limit_bytes: 50 * GB,
                  monthly_download_bytes: 100 * GB,
                  current_period_end: 1_900_000_000,
                  status: 'active',
                },
                cloud_sync: {
                  enabled: true,
                  storage_limit_bytes: 50 * GB,
                  storage_used_bytes: 12 * GB,
                  monthly_download_limit_bytes: 100 * GB,
                  monthly_download_used_bytes: 25 * GB,
                  canvas_count: 6,
                  trash_canvas_count: 2,
                },
                teams: [],
                wallet_quota: 500 * 500000,
                quota_per_unit: 500000,
                billing_month: '2026-12',
              }}
            />
          </StatusContext.Provider>
        </UserContext.Provider>
      </MemoryRouter>,
    );
    const summary = new JSDOM(html).window.document.querySelector('.enterprise-cloud-summary');
    const metrics = Array.from(summary.querySelectorAll('.enterprise-cloud-value'), el => el.textContent);
    expect(metrics).toContain('12 GB / 50 GB');
    expect(metrics).toContain('25 GB / 100 GB');
    expect(summary.querySelectorAll('.enterprise-meter-fill')).toHaveLength(2);
    expect(html).toContain('6 个画布');
    expect(html).toContain('清理回收站（2）');
    expect(summary.textContent).toContain('本月下载');
  });

  it('keeps subscription actions and order history without the billing footnote', () => {
    const html = renderToStaticMarkup(
      <MemoryRouter initialEntries={['/console/membership?tab=plans']}>
        <UserContext.Provider value={[{ user: { id: 1 } }, () => {}]}>
          <StatusContext.Provider value={[{ status: { quota_per_unit: 500000 } }, () => {}]}>
            <GlobalMembershipTeam
              initialData={{
                plans: SAMPLE_PLANS,
                personal_membership: {
                  plan_code: 'pro',
                  plan_name: 'Pro 个人版',
                  storage_limit_bytes: 50 * GB,
                  monthly_download_bytes: 100 * GB,
                  current_period_end: 1_900_000_000,
                  status: 'active',
                },
                cloud_sync: {
                  enabled: true,
                  storage_limit_bytes: 50 * GB,
                  storage_used_bytes: 0,
                  monthly_download_limit_bytes: 100 * GB,
                  monthly_download_used_bytes: 0,
                  canvas_count: 0,
                  trash_canvas_count: 0,
                },
                teams: [],
                payment_methods: [
                  { type: 'wechat_native', name: '微信支付' },
                  { type: 'alipay_direct', name: '支付宝' },
                ],
                membership_orders: [
                  {
                    trade_no: 'WXM9A7K2P8L5M3N1Q6R4',
                    action: 'subscribe',
                    plan_code: 'pro',
                    plan_name: 'Pro 个人版',
                    billing_cycle: 'monthly',
                    amount_fen: 2900,
                    amount_cny: '29.00',
                    money: 29,
                    payment_method: 'wechat_native',
                    status: 'success',
                    create_time: 1_797_143_626,
                  },
                  {
                    trade_no: 'ALM9A7K2P8L5M3N1Q6R5',
                    action: 'subscribe',
                    plan_code: 'pro',
                    plan_name: 'Pro 个人版',
                    billing_cycle: 'monthly',
                    amount_fen: 2900,
                    // Intentionally omit amount_cny to verify formatFenCNY fallback has no double ¥¥.
                    payment_method: 'alipay_direct',
                    status: 'pending',
                    create_time: 1_797_143_700,
                  },
                ],
                wallet_quota: 500 * 500000,
                quota_per_unit: 500000,
                billing_month: '2026-12',
              }}
            />
          </StatusContext.Provider>
        </UserContext.Provider>
      </MemoryRouter>,
    );
    expect(html).not.toContain('enterprise-plans-footnote');
    expect(html).toContain('续费 Pro 个人云空间');
    expect(html).toContain('开通 Studio 团队云空间');
    expect(html).not.toContain('创建团队及共享算力池免费');
    expect(html).toContain('云空间订单');
    expect(html).toContain('WXM9A7K2P8L5M3N1Q6R4');
    expect(html).toContain('¥29.00');
    expect(html).toContain('已开通');
    expect(html).not.toContain('¥¥');
  });

  it('renders dedicated cloud_space and team page modes cleanly without cross-page clutter', () => {
    const cloudHtml = renderToStaticMarkup(
      <MemoryRouter initialEntries={['/console/cloud-space']}>
        <UserContext.Provider value={[{ user: { id: 1 } }, () => {}]}>
          <StatusContext.Provider value={[{ status: { quota_per_unit: 500000 } }, () => {}]}>
            <GlobalMembershipTeam
              pageMode='cloud_space'
              initialData={{
                plans: SAMPLE_PLANS,
                personal_membership: {
                  plan_code: 'free',
                  plan_name: '免费版',
                  storage_limit_bytes: 1 * GB,
                  current_period_end: 0,
                  status: 'active',
                },
                teams: [],
                wallet_quota: 500 * 500000,
                quota_per_unit: 500000,
                billing_month: '2026-12',
              }}
            />
          </StatusContext.Provider>
        </UserContext.Provider>
      </MemoryRouter>,
    );
    expect(cloudHtml).toContain('>云空间同步<');
    expect(cloudHtml).not.toContain('云空间套餐');
    expect(cloudHtml).not.toContain('enterprise-membership-tabs-bar');
    expect(cloudHtml).toMatch(/<header[^>]*>.*aria-label="计费周期".*<\/header>/);
    expect(cloudHtml).toContain('当前个人套餐');
    expect(cloudHtml).toContain('存储容量');
    expect(cloudHtml).not.toContain('enterprise-meter-fill');
    expect(cloudHtml).not.toContain('个人算力余额');
    expect(cloudHtml).not.toContain('管理团队');
    expect(cloudHtml).not.toContain('href="/console/team"');
    expect(cloudHtml).not.toContain('href="/console/topup"');
    expect(cloudHtml).toContain('含 5 个可分配云同步席位');

    const teamHtml = renderToStaticMarkup(
      <MemoryRouter initialEntries={['/console/team']}>
        <UserContext.Provider value={[{ user: { id: 1 } }, () => {}]}>
          <StatusContext.Provider value={[{ status: { quota_per_unit: 500000 } }, () => {}]}>
            <GlobalMembershipTeam
              pageMode='team'
              initialData={{
                plans: SAMPLE_PLANS,
                personal_membership: {
                  plan_code: 'free',
                  plan_name: '免费版',
                  storage_limit_bytes: 1 * GB,
                  current_period_end: 0,
                  status: 'active',
                },
                teams: [],
                wallet_quota: 500 * 500000,
                quota_per_unit: 500000,
                billing_month: '2026-12',
              }}
            />
          </StatusContext.Provider>
        </UserContext.Provider>
      </MemoryRouter>,
    );
    expect(teamHtml).toContain('>团队协作<');
    expect(teamHtml).toContain('免费创建团队');
    expect(teamHtml).toContain('输入邀请码加入');
    expect(teamHtml).toContain('最多 100 名成员');
    expect(teamHtml).not.toContain('云空间套餐');
    expect(teamHtml).not.toContain('当前个人套餐');
  });

  it('submits embedded Alipay QR form strictly once across repeated countdown re-renders', async () => {
    const dom = new JSDOM('<div id="root"></div>', { url: 'https://beeftv.cn/console/membership' });
    const keys = ['window', 'document', 'location', 'HTMLElement', 'HTMLFormElement', 'IS_REACT_ACT_ENVIRONMENT'];
    const prev = Object.fromEntries(keys.map((k) => [k, globalThis[k]]));
    globalThis.window = dom.window;
    globalThis.document = dom.window.document;
    globalThis.location = dom.window.location;
    globalThis.HTMLElement = dom.window.HTMLElement;
    globalThis.HTMLFormElement = dom.window.HTMLFormElement;
    globalThis.IS_REACT_ACT_ENVIRONMENT = true;

    let submitCount = 0;
    dom.window.HTMLFormElement.prototype.submit = () => {
      submitCount += 1;
    };

    const checkoutOrder = {
      modal: 'subscribe',
      status: 'pending',
      trade_no: 'ALMSTABLEQR0000001',
      payment_method: 'alipay_direct',
      amount_cny: '29.00',
      description: 'BeefTV Pro 个人版（按月）',
      qr_embed: {
        action_url: 'https://openapi.alipay.com/gateway.do?charset=utf-8',
        fields: {
          app_id: '2021007129684094',
          method: 'alipay.trade.page.pay',
          biz_content: '{"out_trade_no":"ALMSTABLEQR0000001"}',
          sign: 'test-signature',
        },
      },
    };

    const root = createRoot(dom.window.document.getElementById('root'));
    try {
      for (const sec of [180, 179, 178, 177, 176]) {
        await act(async () => {
          root.render(
            <MembershipCheckoutQRPanel
              checkoutOrder={checkoutOrder}
              countdownSec={sec}
              reconciling={false}
              modalError=''
              onManualReconcile={() => {}}
              onResetOrder={() => {}}
              onClose={() => {}}
            />,
          );
        });
      }
      expect(submitCount).toBe(1);
    } finally {
      await act(async () => {
        root.unmount();
      });
      for (const k of keys) {
        if (prev[k] === undefined) delete globalThis[k];
        else globalThis[k] = prev[k];
      }
      dom.window.close();
    }
  });
});

describe('membership checkout end states', () => {
  for (const [status, message] of [['expired', '订单已过期'], ['failed', '订单支付失败'], ['qr_expired', '付款码已到期']]) {
    it(`offers recovery for ${status} without inviting a second payment`, () => {
      const html = renderToStaticMarkup(<MembershipCheckoutQRPanel
        checkoutOrder={{ status, payment_method: 'wechat_native', code_url: 'preview' }} />);
      expect(html).toContain(message);
      expect(html).toContain('返回重新下单');
      expect(html).not.toContain('请使用微信扫一扫');
      expect(html.includes('我已付款，立即查单')).toBe(status === 'qr_expired');
    });
  }
});

describe('API Key team scope integration', () => {
  it('omits team_public_id for personal keys and includes it only for new team-bound keys', () => {
    const personalForm = { ...createInitialApiKeyForm(), name: '个人密钥' };
    const personalRes = buildApiKeyPayload(personalForm);
    expect(personalRes.firstError).toBe('');
    expect(personalRes.payload.team_public_id).toBeUndefined();

    const teamForm = { ...createInitialApiKeyForm(), name: '团队密钥', teamPublicId: 'team_abc123' };
    const teamRes = buildApiKeyPayload(teamForm);
    expect(teamRes.firstError).toBe('');
    expect(teamRes.payload.team_public_id).toBe('team_abc123');

    const editRes = buildApiKeyPayload(teamForm, {
      existing: { id: 42, name: '团队密钥', unlimited_quota: true, expired_time: -1, team_public_id: 'team_abc123' },
    });
    expect(editRes.firstError).toBe('');
    expect(editRes.payload.team_public_id).toBeUndefined();
  });

  it('renders a subtle team badge for team-bound keys in GlobalApiKeys table', () => {
    const html = renderToStaticMarkup(
      <MemoryRouter initialEntries={['/console/token']}>
        <StatusContext.Provider value={[{ status: {} }, () => {}]}>
          <GlobalApiKeys
            initialItems={[
              {
                id: 99,
                name: '剪辑组专用',
                key: 'beef**********9999',
                status: 1,
                can_enable: true,
                used_quota: 500000,
                created_time: 1_800_000_000,
                team_public_id: 'team_studio_1',
                team_name: '后期剪辑团队',
              },
            ]}
          />
        </StatusContext.Provider>
      </MemoryRouter>,
    );
    expect(html).toContain('团队：后期剪辑团队');
  });
});

describe('Decoupled Team Usage Logs & Expired Studio Controls', () => {
  it('renders type 6 as refund (+¥) and type 2 as consume (-¥) in TeamUsageLogsPanel', () => {
    const html = renderToStaticMarkup(
      <TeamUsageLogsPanel
        teamId='team_demo_1'
        canViewAllMembers={true}
        fmtQuota={(q) => `¥${(Number(q || 0) / 500000).toFixed(2)}`}
        initialData={{
          items: [
            {
              id: 1,
              created_at: 1797336000,
              username: 'alice',
              model_name: 'seedance-2-0',
              type: 2,
              quota: 1000000,
              content: '生成视频',
            },
            {
              id: 2,
              created_at: 1797336100,
              username: 'alice',
              model_name: 'seedance-2-0',
              type: 6,
              quota: 250000,
              content: '任务失败退费',
            },
          ],
          total: 2,
          net_quota: 750000,
          net_cny: '1.50',
          can_view_all: true,
        }}
      />,
    );
    expect(html).toContain('扣费');
    expect(html).toContain('-¥2.00');
    expect(html).toContain('退费');
    expect(html).toContain('+¥0.50');
    expect(html).not.toContain('区间净消耗');
    expect(html).not.toContain('¥1.50');
    expect(html).toContain('共 2 条记录 · 第 1 / 1 页');
  });

  it('nets charges and refunds by billing day and model, counting distinct active users', () => {
    const start = Date.UTC(2026, 11, 31, 16) / 1000;
    const rows = [
      [0, 12, 'A', 50, 0],
      [0, 12, 'B', 80, 0],
      [0, 13, 'A', 40, 0],
      [2, 14, 'A', 0, 20],
      [2, 14, '', 0, 10],
    ];
    const summary = summarizeTeamUsage({
      start_timestamp: start,
      buckets: rows.map(([offset, user_id, model_name, charged, refunded]) => ({
        day_start: start + offset * 86400, user_id, model_name, charged, refunded,
      })),
    }, 7);
    expect(summary.net).toBe(140);
    expect(summary.modelCount).toBe(2);
    expect(summary.models).toEqual([['B', 80], ['A', 70], ['', -10]]);
    expect(summary.active).toBe(2);
    expect(summary.days[0]).toEqual({ key: '2027-01-01', quota: 170, count: 2 });
    expect(summary.days[1].quota).toBe(0);
    expect(summary.days[2].quota).toBe(-30);
  });

  it('shows expired Studio cloud-space state and keeps seat revocation accessible in TeamControlTab', async () => {
    const view = (
      <MemoryRouter initialEntries={['/console/team']}>
        <TeamControlTab
          teams={[
          {
            team: { id: 'team_exp', name: '到期工作室', status: 'active' },
            my_role: 'owner',
            membership: { status: 'expired', seat_limit: 5 },
          },
        ]}
        effectiveTeamId='team_exp'
        activeTeamDetail={{
          team: {
            id: 'team_exp',
            name: '到期工作室',
            status: 'active',
            quota: 5000000,
            used_quota: 500000,
            member_count: 2,
            member_cap: 100,
            cloud_sync_seat_used: 2,
          },
          my_role: 'owner',
          my_member: { user_id: 1, role: 'owner', status: 'active', cloud_sync_enabled: true },
          membership: {
            plan_code: 'studio',
            plan_name: 'Studio 团队云空间',
            status: 'expired',
            seat_limit: 5,
            current_period_end: 1790000000,
            storage_limit_bytes: 200 * GB,
            monthly_download_bytes: TB,
          },
          cloud_sync: {
            storage_used_bytes: 10 * GB,
            storage_limit_bytes: 200 * GB,
            monthly_download_used_bytes: 0,
            monthly_download_limit_bytes: TB,
            canvas_count: 3,
            trash_canvas_count: 1,
          },
          members: [
            {
              user_id: 1,
              username: 'owner_u',
              role: 'owner',
              status: 'active',
              limit_mode: 'unlimited',
              cloud_sync_enabled: true,
            },
            {
              user_id: 2,
              username: 'editor_u',
              role: 'member',
              status: 'active',
              limit_mode: 'monthly',
              spend_limit_quota: 1000000,
              cloud_sync_enabled: true,
            },
          ],
          invites: [],
        }}
        detailLoading={false}
        teamLedger={{ items: [], total: 0, page: 1, loading: false }}
        isTeamManager={true}
        isTeamOwner={true}
        studioPlan={{ code: 'studio', name: 'Studio 团队云空间' }}
        walletQuota={0}
        busy={false}
        nowSeconds={1797336200}
        fmtQuota={(q) => `¥${(Number(q || 0) / 500000).toFixed(2)}`}
        onSelectTeam={() => {}}
        onOpenCreateTeam={() => {}}
        onOpenRenameTeam={() => {}}
        onOpenTransfer={() => {}}
        onOpenCreateInvite={() => {}}
        onOpenJoinTeam={() => {}}
        onOpenExpandSeats={() => {}}
        onOpenSubscribeStudio={() => {}}
        onOpenEditMember={() => {}}
        onToggleMemberCloudSyncSeat={() => {}}
        onSetRemoveTarget={() => {}}
        onRevokeInvite={() => {}}
          onPurgeTrash={() => {}}
          onLoadLedger={() => {}}
        />
      </MemoryRouter>
    );
    const html = renderToStaticMarkup(view);
    expect(html).toContain('云空间已到期');
    expect(html).toContain('/ 5 席');
    expect(html).not.toContain('/ 0 席');
    const doc = new JSDOM(html).window.document;
    const balance = doc.querySelector('.enterprise-team-balance');
    expect(balance.previousElementSibling.textContent).toBe('团队算力余额');
    expect(balance.querySelector('strong + button.global-button').textContent).toBe('转入余额');
    expect(doc.querySelector('.enterprise-team-actions').textContent).not.toContain('转入');
    expect(doc.querySelector('[aria-label="团队详情"]')).toBeNull();
    expect(doc.querySelector('.enterprise-team-title-row').textContent).toContain('云空间已到期');
    expect(doc.querySelector('[role=tab][aria-selected=true]').textContent).toBe('团队概览');
    const originalGet = API.get;
    const keys = ['window', 'document', 'HTMLElement', 'IS_REACT_ACT_ENVIRONMENT'];
    const previous = Object.fromEntries(keys.map(key => [key, globalThis[key]]));
    const dom = new JSDOM('<div id="root"></div>');
    globalThis.window = dom.window;
    globalThis.document = dom.window.document;
    globalThis.HTMLElement = dom.window.HTMLElement;
    globalThis.IS_REACT_ACT_ENVIRONMENT = true;
    API.get = mock(async () => ({ data: { data: { start_timestamp: 0, buckets: [], quota_per_unit: 500000 } } }));
    const root = createRoot(document.getElementById('root'));
    try {
      await act(async () => { root.render(view); });
      expect(document.body.textContent).toContain('近 7 天暂无团队消耗记录');
      await act(async () => { document.querySelectorAll('[role=tab]')[1].click(); });
      expect(document.querySelectorAll('a[href="/console/token?createForTeam=team_exp"]')).toHaveLength(1);
      const table = document.querySelector('.enterprise-member-list');
      expect([...table.querySelectorAll('thead th')].map((th) => th.textContent))
        .toEqual(['成员', '角色', '状态', '本月消耗', '消耗上限', '模型权限', '云同步席位']);
      expect(table.querySelector('details')).toBeNull();
      const [owner, editor] = table.querySelectorAll('.enterprise-member-row');
      expect(owner.cells[2].textContent).toBe('正常');
      expect(owner.cells[2].querySelector('button')).toBeNull();
      expect(editor.cells[2].querySelector('button').textContent).toBe('正常');
      expect(owner.querySelector('.enterprise-member-seat button').textContent).toBe('已分配');
      expect(owner.querySelector('.enterprise-member-limit button')).toBeNull();
      expect(editor.cells[3].textContent).not.toContain('每月');
      expect(editor.cells[4].textContent).toContain('每月 ¥2.00');
      expect(editor.cells[4].querySelector('button').textContent).toBe('每月 ¥2.00');
      expect(owner.cells[5].querySelector('button')).toBeNull();
      expect(editor.cells[5].querySelector('button').textContent).toBe('全模型');
      expect(editor.cells[6].querySelector('button').textContent).toBe('已分配');
      expect(editor.querySelector('.enterprise-member-more')).toBeTruthy();
    } finally {
      await act(async () => { root.unmount(); });
      API.get = originalGet;
      for (const key of keys) {
        if (previous[key] === undefined) delete globalThis[key];
        else globalThis[key] = previous[key];
      }
      dom.window.close();
    }
  });

  it('ignores out-of-range buckets in summarizeTeamUsage', () => {
    const start = Date.UTC(2026, 11, 31, 16) / 1000;
    const summary = summarizeTeamUsage({
      start_timestamp: start,
      buckets: [
        { day_start: start - 86400, user_id: 1, model_name: 'A', charged: 999, refunded: 0 },
        { day_start: start + 10 * 86400, user_id: 1, model_name: 'A', charged: 888, refunded: 0 },
        { day_start: start, user_id: 2, model_name: 'B', charged: 100, refunded: 20 },
      ],
    }, 7);
    expect(summary.net).toBe(80);
    expect(summary.active).toBe(1);
    expect(summary.models).toEqual([['B', 80]]);
  });

  it('hides revoke and empty edit modal entry for non-owner admin on free team', async () => {
    const baseDetail = {
      team: { id: 'team_free', name: '免费协作', status: 'active', quota: 1000000, member_count: 2, member_cap: 100 },
      my_role: 'admin',
      my_member: { user_id: 2, role: 'admin', status: 'active' },
      membership: { status: 'none', seat_limit: 0 },
      members: [
        { user_id: 1, username: 'owner_u', role: 'owner', status: 'active', limit_mode: 'unlimited' },
        { user_id: 2, username: 'admin_u', role: 'admin', status: 'active', limit_mode: 'unlimited' },
        { user_id: 3, username: 'member_u', role: 'member', status: 'active', limit_mode: 'unlimited' },
      ],
      invites: [],
    };
    const renderProps = {
      teams: [{ team: { id: 'team_free', name: '免费协作', status: 'active' }, my_role: 'admin', membership: { status: 'none' } }],
      effectiveTeamId: 'team_free',
      activeTeamDetail: baseDetail,
      detailLoading: false,
      isTeamManager: true,
      isTeamOwner: false,
      currentUserId: 2,
      studioPlan: { code: 'studio', name: 'Studio 团队云空间' },
      busy: false,
      fmtQuota: (q) => `¥${(Number(q || 0) / 500000).toFixed(2)}`,
      onSelectTeam: () => {},
      onOpenCreateTeam: () => {},
      onOpenSubscribe: () => {},
      onOpenJoinModal: () => {},
      onOpenTransfer: () => {},
      onOpenRenameModal: () => {},
      onOpenInviteModal: () => {},
      onRevokeInvite: () => {},
      onSaveMemberModels: async () => {},
      onChangeMemberStatus: async () => {},
      onOpenEditMember: () => {},
      onToggleMemberCloudSyncSeat: () => {},
      onRequestRemoveMember: () => {},
      onPurgeTeamTrash: () => {},
      onSwitchToPlans: () => {},
    };
    const originalGet = API.get;
    const keys = ['window', 'document', 'HTMLElement', 'IS_REACT_ACT_ENVIRONMENT'];
    const previous = Object.fromEntries(keys.map(key => [key, globalThis[key]]));
    const dom = new JSDOM('<div id="root"></div>');
    globalThis.window = dom.window;
    globalThis.document = dom.window.document;
    globalThis.HTMLElement = dom.window.HTMLElement;
    globalThis.IS_REACT_ACT_ENVIRONMENT = true;
    API.get = mock(async () => ({ data: { data: { start_timestamp: 0, buckets: [], quota_per_unit: 500000 } } }));
    const root = createRoot(document.getElementById('root'));
    try {
      await act(async () => { root.render(<MemoryRouter><TeamControlTab {...renderProps} /></MemoryRouter>); });
      await act(async () => { document.querySelectorAll('[role=tab]')[1].click(); });
      const rows = document.querySelectorAll('.enterprise-member-row');
      await act(async () => {
        rows[2].querySelector('#member-status-3').click();
        await new Promise((r) => setTimeout(r, 50));
      });
      expect(document.body.textContent).not.toContain('注销');
      await act(async () => {
        rows[2].querySelector('.enterprise-member-more').click();
        await new Promise((r) => setTimeout(r, 50));
      });
      expect(document.body.textContent).toContain('移除成员');
      expect(document.body.textContent).not.toContain('编辑成员权限');

      await act(async () => {
        root.render(<MemoryRouter><TeamControlTab {...renderProps} isTeamOwner={true} currentUserId={1} activeTeamDetail={{ ...baseDetail, my_role: 'owner', my_member: baseDetail.members[0] }} /></MemoryRouter>);
      });
      const ownerRows = document.querySelectorAll('.enterprise-member-row');
      await act(async () => {
        ownerRows[2].querySelector('#member-status-3').click();
        await new Promise((r) => setTimeout(r, 50));
      });
      expect(document.body.textContent).toContain('注销');
      await act(async () => {
        ownerRows[2].querySelector('.enterprise-member-more').click();
        await new Promise((r) => setTimeout(r, 50));
      });
      expect(document.body.textContent).toContain('编辑成员权限');
    } finally {
      await act(async () => { root.unmount(); });
      API.get = originalGet;
      for (const key of keys) {
        if (previous[key] === undefined) delete globalThis[key];
        else globalThis[key] = previous[key];
      }
      dom.window.close();
    }
  });
});
