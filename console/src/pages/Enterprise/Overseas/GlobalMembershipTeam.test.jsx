import React from 'react';
import { describe, expect, it, mock } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';
import { MemoryRouter } from 'react-router-dom';
import { UserContext } from '../../../context/User';
import { StatusContext } from '../../../context/Status';
import {
  canManageTeamMember,
  computeSubscribeCostFen,
  estimateSeatExpansionFen,
  formatBytes,
  formatFenCNY,
  inviteStatusInfo,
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
const { default: GlobalApiKeys } = await import('./GlobalApiKeys');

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
