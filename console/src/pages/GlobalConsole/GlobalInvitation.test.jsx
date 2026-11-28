import React from 'react';
import { describe, expect, mock, test } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';
import { JSDOM } from 'jsdom';
import { UserContext } from '../../context/User';
import { StatusContext } from '../../context/Status';

mock.module('../../helpers/api.js', () => ({
  API: { get: mock(), post: mock() },
}));
mock.module('../../helpers/utils.jsx', () => ({
  copy: mock(),
  showError: mock(),
  showSuccess: mock(),
}));

const { InvitationWorkspace, ENTERPRISE_INVITATION_COPY, GLOBAL_INVITATION_COPY } =
  await import('./GlobalInvitation');

const perUnit = 500000;
const summary = {
  aff_code: 'PREVIEW',
  rate: 0.125,
  aff_quota: 12 * perUnit,
  aff_history_quota: 12 * perUnit,
  first_topup_min_quota: 35 * perUnit,
  first_topup_reward_quota: 7 * perUnit,
};

function renderInvitation({ copy = ENTERPRISE_INVITATION_COPY, unit = perUnit,
  summaryOverrides = {}, invitees = [] } = {}) {
  const previousWindow = Object.getOwnPropertyDescriptor(globalThis, 'window');
  Object.defineProperty(globalThis, 'window', {
    configurable: true,
    writable: true,
    value: { location: { origin: 'http://localhost:4173', hostname: 'localhost' } },
  });
  try {
    const html = renderToStaticMarkup(
      <UserContext.Provider value={[{ user: {} }, () => {}]}>
        <StatusContext.Provider value={[{ status: { quota_per_unit: unit } }, () => {}]}>
          <InvitationWorkspace copy={copy} preview={{
            summary: { ...summary, ...summaryOverrides },
            invitees: { items: invitees, total: invitees.length, page: 1 },
          }} />
        </StatusContext.Provider>
      </UserContext.Provider>,
    );
    return new JSDOM(html).window.document;
  } finally {
    if (previousWindow) Object.defineProperty(globalThis, 'window', previousWindow);
    else delete globalThis.window;
  }
}

describe('invitation activity presentation', () => {
  test('uses the configured reward and first-payment threshold instead of fixed campaign amounts', () => {
    const document = renderInvitation();
    const offer = document.querySelector('[aria-label="邀请规则与分享"]');
    expect(offer.textContent).toContain('¥7.00');
    expect(offer.textContent).toContain('¥35.00');
    expect(offer.textContent).not.toContain('¥5');
    expect(offer.textContent).not.toContain('¥20');
    expect(offer.querySelector('input').value).toBe('http://localhost:4173/register?aff=PREVIEW');
  });

  test('keeps unknown quota conversion amounts unavailable without a transfer action', () => {
    const document = renderInvitation({ unit: null });
    const offer = document.querySelector('[aria-label="邀请规则与分享"]');
    expect(offer.textContent).not.toMatch(/¥|NaN|Infinity/);
    expect(offer.querySelector('strong').textContent).toBe('—');
    expect(offer.querySelector('b').textContent).toBe('—');
    expect(document.querySelector('.invitation-wallet-action')).toBeNull();
  });

  test('retains the global commission percentage and paused state', () => {
    const document = renderInvitation({ copy: GLOBAL_INVITATION_COPY });
    expect(document.querySelector('.invitation-rate-value').textContent).toBe('12.5%');
    expect(document.body.textContent).toContain('Share BeefAPI. Earn commission.');
    expect(document.querySelector('[aria-label="邀请规则与分享"]')).toBeNull();
    const paused = renderInvitation({ copy: GLOBAL_INVITATION_COPY, summaryOverrides: { rate: 0 } });
    expect(paused.body.textContent).toContain('Commission is currently paused.');
  });

  test('distinguishes first-payment states and preserves each recorded reward amount', () => {
    const document = renderInvitation({ invitees: [
      { id: 1, username: 'waiting', first_topup_status: 'waiting' },
      { id: 2, username: 'pending', first_topup_status: 'pending', first_topup_reward_quota: 6 * perUnit },
      { id: 3, username: 'granted', first_topup_status: 'granted', first_topup_reward_quota: 8 * perUnit },
      { id: 4, username: 'cancelled', first_topup_status: 'cancelled' },
    ] });
    const states = [...document.querySelectorAll('.invitation-status-badge')].map(node => node.textContent);
    expect(states).toEqual(['待完成首充', '待次日发放 +¥6.00', '已发放 +¥8.00', '奖励已取消']);
  });

  test('shows the recipient reward state without announcing pending rewards as credited', () => {
    const pending = renderInvitation({ summaryOverrides: { invited_first_topup_reward: { status: 'pending' } } });
    expect(pending.querySelector('.invitation-debt').textContent).toContain('¥7.00 将于次日');
    const granted = renderInvitation({ summaryOverrides: { invited_first_topup_reward: { status: 'granted' } } });
    expect(granted.querySelector('.invitation-debt').textContent).toContain('¥7.00 已发放');
    const cancelled = renderInvitation({ summaryOverrides: { invited_first_topup_reward: { status: 'cancelled' } } });
    expect(cancelled.querySelector('.invitation-debt').textContent).toBe('受邀首充奖励已取消');
  });

  test('shows only pending and granted campaign rewards, excluding legacy balances', () => {
    const document = renderInvitation({ summaryOverrides: {
      first_topup_pending_quota: 15 * perUnit,
      first_topup_granted_quota: 40 * perUnit,
      aff_quota: 120 * perUnit,
      aff_history_quota: 999 * perUnit,
      aff_transferred_quota: 70 * perUnit,
      aff_withdrawn_quota: 60 * perUnit,
    } });
    const cards = [...document.querySelectorAll('.invitation-reward-summary article')];
    expect(cards).toHaveLength(2);
    expect(cards[0].textContent).toContain('待发放奖励');
    expect(cards[0].textContent).toContain('¥15.00');
    expect(cards[1].textContent).toContain('累计已发放');
    expect(cards[1].textContent).toContain('¥40.00');
    expect(cards.map(card => card.textContent).join('')).not.toMatch(/120.00|999.00|70.00|60.00/);
    expect(document.querySelector('.invitation-wallet-action')).toBeNull();
    expect(document.querySelector('.invitation-transfer')).toBeNull();
    expect(document.body.textContent).not.toMatch(/可转入|转入余额|已转入|转入记录|提现记录/);
  });

  test('does not substitute legacy balances when campaign rewards are zero', () => {
    const document = renderInvitation({ summaryOverrides: {
      first_topup_pending_quota: 0,
      first_topup_granted_quota: 0,
      aff_quota: 50 * perUnit,
      aff_history_quota: 100 * perUnit,
    } });
    const cards = [...document.querySelectorAll('.invitation-reward-summary article')];
    expect(cards).toHaveLength(2);
    for (const card of cards) expect(card.textContent).toContain('¥0.00');
  });

  test('preserves global wallet transfer and refund debt behavior', () => {
    const eligible = renderInvitation({ copy: GLOBAL_INVITATION_COPY });
    expect(eligible.querySelector('.invitation-wallet-action').disabled).toBe(false);
    expect(eligible.body.textContent).toContain('Wallet moves');
    const indebted = renderInvitation({ copy: GLOBAL_INVITATION_COPY,
      summaryOverrides: { aff_debt_quota: 2 * perUnit } });
    expect(indebted.querySelector('.invitation-wallet-action').disabled).toBe(true);
    expect(indebted.querySelector('.invitation-debt').textContent).toContain('Refunds waiting: $2.00');
    expect(indebted.querySelector('.invitation-debt').textContent).toContain('Regular balance is not charged.');
    const unknownUnit = renderInvitation({ copy: GLOBAL_INVITATION_COPY, unit: null });
    expect(unknownUnit.querySelector('.invitation-wallet-action').disabled).toBe(true);
  });
});
