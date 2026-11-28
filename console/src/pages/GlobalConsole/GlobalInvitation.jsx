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

import React, { useContext, useEffect, useRef, useState } from 'react';
import { ArrowUpRight, Copy, Users, ReceiptText, Wallet } from 'lucide-react';
import { API } from '../../helpers/api';
import {
  copy as copyToClipboard,
  showSuccess,
} from '../../helpers/utils';
import { isBeefTVSite } from '../../helpers/site-brand';
import { UserContext } from '../../context/User';
import { StatusContext } from '../../context/Status';
import './global-console.css';
import './invitation.css';

export const GLOBAL_INVITATION_COPY = {
  title: 'Invitations',
  subtitle: 'Share BeefAPI. Earn commission.',
  activity: 'Your activity',
  ratePaused: 'Commission is currently paused.',
  completed: 'Completed',
  emptyHint: 'Share your invitation link to get started.',
  previous: 'Previous',
  next: 'Next',
  page: 'Page',
  docs: 'Docs',
  copyLink: 'Copy link',
  copied: 'Invitation link copied',
  copyCode: 'Copy code',
  codeCopied: 'Invitation code copied',
  linkLabel: 'Share your invitation',
  codeLabel: 'Invitation code',
  linkHelp: 'Send this link to someone you’d like to invite.',
  rateLabel: 'Your commission',
  rateHelp: 'Of every payment your referrals make on this site.',
  pending: 'Available',
  lifetime: 'Lifetime',
  transferred: 'Moved to wallet',
  withdrawn: 'Paid out',
  debt: 'Refunds waiting',
  debtHelp:
    'Refunded orders reduce available commission first. If it was already moved or paid out, later commission pays the difference. Regular balance is not charged.',
  transfer: 'Move to wallet',
  transferTitle: 'Move commission to wallet',
  transferHelp:
    'The amount leaves invitation earnings and is added to this site wallet.',
  transferCta: 'Move',
  cancel: 'Cancel',
  transferring: 'Moving…',
  transferMin: 'Enter at least 1.00',
  transferOver: 'That is more than the available amount.',
  invitees: 'People you invited',
  rewards: 'Commission records',
  transfers: 'Wallet moves',
  withdrawals: 'Payouts',
  loading: 'Loading invitation details…',
  loadError: 'Unable to load invitation details. Try again.',
  retry: 'Retry',
  emptyInvitees: 'No one has joined with your link yet.',
  emptyRewards: 'No commission records yet.',
  emptyTransfers: 'No wallet moves yet.',
  emptyWithdrawals: 'No payouts yet.',
  amount: 'Amount',
  time: 'Time',
  status: 'Status',
  remark: 'Note',
  user: 'Account',
  close: 'Close',
  currency: 'USD',
  symbol: '$',
  rewardKinds: {
    award: 'Commission',
    first_topup_reward: 'First top-up bonus',
    refund: 'Refund clawback',
    transfer: 'Moved to wallet',
    withdrawal: 'Paid out',
    debt_offset: 'Refund offset',
  },
};

export const ENTERPRISE_INVITATION_COPY = {
  title: '邀请有礼',
  subtitle: '邀请好友通过专属链接注册并完成首充，双方各得 ¥5.00 算力额度。',
  activity: '邀请与奖励记录',
  ratePaused: '当前返佣已暂停。',
  completed: '已完成',
  emptyHint: '分享你的专属邀请链接，开始邀请好友。',
  previous: '上一页',
  next: '下一页',
  page: '页码',
  docs: '开发文档',
  helpLabel: '使用帮助',
  copyLink: '复制链接',
  copied: '邀请链接已复制',
  copyCode: '复制邀请码',
  codeCopied: '邀请码已复制',
  linkLabel: '专属邀请链接',
  codeLabel: '邀请码',
  linkHelp:
    '好友须通过此专属邀请链接注册，并完成首笔充值（最低 ¥20）后，你与好友各得 ¥5.00 算力额度，次日待系统确认后自动发放到账。',
  rateLabel: '首充双边奖励',
  rateHelp: '好友完成首充（≥ ¥20），次日确认后双方各得 ¥5.00 算力。',
  firstTopupCampaignBadge: '首充拉新活动',
  firstTopupPendingLabel: '待次日发放',
  firstTopupGrantedLabel: '已发放首充奖励',
  inviteeStatusWaiting: '待完成首充（≥ ¥20）',
  inviteeStatusPending: '已首充 · 待次日发放 +¥5.00',
  inviteeStatusGranted: '首充奖励已发放 +¥5.00',
  inviteeStatusCancelled: '首充奖励已取消',
  pending: '可转入',
  lifetime: '累计收益',
  transferred: '已转入余额',
  withdrawn: '已提现',
  debt: '待抵退款',
  debtHelp:
    '退款会先从可转入金额扣回。如果这笔收益已经转入或提现，会先抵之后的邀请收益，不会从普通余额扣。',
  transfer: '转入余额',
  transferTitle: '把邀请收益转入余额',
  transferHelp: '金额会离开邀请收益，进入本站余额。',
  transferCta: '转入',
  cancel: '取消',
  transferring: '正在转入…',
  transferMin: '至少转入 1.00',
  transferOver: '超过当前可转入金额。',
  invitees: '已邀请的人',
  rewards: '奖励记录',
  transfers: '转入记录',
  withdrawals: '提现记录',
  loading: '正在加载邀请信息…',
  loadError: '邀请信息加载失败，请重试。',
  retry: '重试',
  emptyInvitees: '还没有人用你的链接注册。',
  emptyRewards: '还没有奖励或收益记录。',
  emptyTransfers: '还没有转入记录。',
  emptyWithdrawals: '还没有结算记录。',
  amount: '金额',
  time: '时间',
  status: '状态',
  remark: '备注',
  user: '账号',
  close: '关闭',
  currency: 'CNY',
  symbol: '¥',
  rewardKinds: {
    award: '充值返佣',
    first_topup_reward: '首充拉新奖励',
    refund: '退款扣回',
    transfer: '转入余额',
    withdrawal: '提现',
    debt_offset: '退款待抵',
  },
};

const PAGE_SIZE = 10;

const formatMoney = (quota, symbol, perUnit) => {
  if (!Number.isFinite(perUnit) || perUnit <= 0) return '—';
  const amount = Number(quota || 0) / perUnit;
  return `${symbol}${amount.toLocaleString(undefined, {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  })}`;
};

const formatTime = (value) => {
  const ts = Number(value || 0);
  if (!ts) return '—';
  const date = new Date(ts * 1000);
  if (Number.isNaN(date.getTime())) return '—';
  return date.toLocaleString();
};

const createTransferIdempotencyKey = () => {
  if (globalThis.crypto?.randomUUID) {
    return globalThis.crypto.randomUUID();
  }
  return `aff-transfer-${Date.now()}-${Math.random().toString(36).slice(2, 14)}`;
};

export async function copyInvitationValue(copyFn, value) {
  if (!value) return false;
  return Boolean(await copyFn(value));
}

export function formatInvitationRewardLine(copy, item, perUnit) {
  const kindLabel = copy?.rewardKinds?.[item?.kind] || copy?.rewards || '';
  const value = Number(item?.amount || 0);
  const outgoing = ['transfer', 'withdrawal', 'debt_offset', 'refund'].includes(
    item?.kind,
  );
  const amount = outgoing ? -Math.abs(value) : value;
  const formatted = formatMoney(Math.abs(amount), copy?.symbol || '', perUnit);
  if (amount < 0) {
    return `${kindLabel} -${formatted}`;
  }
  if (amount > 0) {
    return `${kindLabel} +${formatted}`;
  }
  return `${kindLabel} ${formatted}`;
}

const maskName = (item) =>
  item?.display_name ||
  item?.username ||
  item?.email_masked ||
  `#${item?.id || ''}`;

export function InvitationWorkspace({
  copy = GLOBAL_INVITATION_COPY,
  api = API,
  preview = null,
}) {
  const isEnterpriseCopy = copy.currency === 'CNY';
  const [userState] = useContext(UserContext);
  const statusContext = useContext(StatusContext);
  const statusState = Array.isArray(statusContext)
    ? statusContext[0]
    : statusContext.state;
  const perUnit = Number(statusState?.status?.quota_per_unit);
  const unitReady = Number.isFinite(perUnit) && perUnit > 0;
  const money = (quota) => formatMoney(quota, copy.symbol, perUnit);
  const [summary, setSummary] = useState(preview?.summary || null);
  const [loading, setLoading] = useState(!preview);
  const [error, setError] = useState(preview?.error || '');
  const [tab, setTab] = useState(preview?.tab || 'invitees');
  const [invitees, setInvitees] = useState(
    preview?.invitees || { items: [], total: 0, page: 1 },
  );
  const [rewards, setRewards] = useState(
    preview?.rewards || { items: [], total: 0, page: 1 },
  );
  const [transfers, setTransfers] = useState(
    preview?.transfers || { items: [], total: 0, page: 1 },
  );
  const [withdrawals, setWithdrawals] = useState(
    preview?.withdrawals || { items: [], total: 0, page: 1 },
  );
  const [listStatus, setListStatus] = useState(() =>
    Object.fromEntries(
      ['invitees', 'rewards', 'transfers', 'withdrawals'].map((kind) => [
        kind,
        { loading: !preview, error: '' },
      ]),
    ),
  );
  const listRequests = useRef({});
  const transferDialog = useRef(null);
  const [transferOpen, setTransferOpen] = useState(false);
  const [transferAmount, setTransferAmount] = useState('1');
  const [transferring, setTransferring] = useState(false);
  const [transferKey, setTransferKey] = useState('');
  const [transferError, setTransferError] = useState('');

  const affCode = summary?.aff_code || userState?.user?.aff_code || '';
  const affLink = affCode
    ? `${window.location.origin}/register?aff=${affCode}`
    : '';
  const available = Number(summary?.aff_quota || 0);
  const canTransfer =
    unitReady &&
    available >= perUnit &&
    Number(summary?.aff_debt_quota || 0) <= 0;

  const loadSummary = async () => {
    setLoading(true);
    setError('');
    try {
      const [selfRes, summaryRes] = await Promise.all([
        api.get('/api/user/self'),
        api.get('/api/user/aff/summary'),
      ]);
      if (!summaryRes.data?.success) {
        throw new Error(summaryRes.data?.message || copy.loadError);
      }
      if (selfRes.data?.success && !summaryRes.data.data?.aff_code) {
        summaryRes.data.data.aff_code = selfRes.data.data.aff_code;
      }
      const data = { ...summaryRes.data.data };
      if (!data.aff_code) {
        const codeRes = await api.get('/api/user/aff');
        if (!codeRes.data?.success || !codeRes.data.data) {
          throw new Error(codeRes.data?.message || copy.loadError);
        }
        data.aff_code = codeRes.data.data;
      }
      setSummary(data);
    } catch (err) {
      setError(err?.message || copy.loadError);
      setSummary(null);
    } finally {
      setLoading(false);
    }
  };

  const loadList = async (kind, page) => {
    const path =
      kind === 'invitees'
        ? '/api/user/aff/invitees'
        : kind === 'rewards'
          ? '/api/user/aff/rewards'
          : kind === 'transfers'
            ? '/api/user/aff/transfers'
            : '/api/user/aff/withdrawals';
    const request = (listRequests.current[kind] || 0) + 1;
    listRequests.current[kind] = request;
    setListStatus((current) => ({
      ...current,
      [kind]: { loading: true, error: '' },
    }));
    try {
      const res = await api.get(
        `${path}?${new URLSearchParams({ p: page, size: PAGE_SIZE })}`,
      );
      if (!res.data?.success) {
        throw new Error(res.data?.message || copy.loadError);
      }
      if (listRequests.current[kind] !== request) return;
      const payload = {
        items: res.data.data?.items || [],
        total: res.data.data?.total || 0,
        page,
      };
      if (kind === 'invitees') setInvitees(payload);
      if (kind === 'rewards') setRewards(payload);
      if (kind === 'transfers') setTransfers(payload);
      if (kind === 'withdrawals') setWithdrawals(payload);
    } catch (err) {
      if (listRequests.current[kind] === request) {
        setListStatus((current) => ({
          ...current,
          [kind]: { loading: false, error: err?.message || copy.loadError },
        }));
      }
    } finally {
      if (listRequests.current[kind] === request) {
        setListStatus((current) => ({
          ...current,
          [kind]: { ...current[kind], loading: false },
        }));
      }
    }
  };

  useEffect(() => {
    if (preview) return;
    loadSummary();
    loadList('invitees', 1);
    loadList('rewards', 1);
    if (!isEnterpriseCopy) {
      loadList('transfers', 1);
      loadList('withdrawals', 1);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [preview]);

  useEffect(() => {
    if (!transferOpen || !transferDialog.current) return;
    const dialog = transferDialog.current;
    const previousFocus = document.activeElement;
    const previousOverflow = document.body.style.overflow;
    document.body.style.overflow = 'hidden';
    dialog.showModal();
    return () => {
      if (dialog.open) dialog.close();
      document.body.style.overflow = previousOverflow;
      previousFocus?.focus?.();
    };
  }, [transferOpen]);

  const hasPayouts = Number(summary?.aff_withdrawn_quota || 0) > 0;
  const visibleTab = (isEnterpriseCopy && ['transfers', 'withdrawals'].includes(tab)) ||
    (tab === 'withdrawals' && !hasPayouts) ? 'invitees' : tab;
  const metrics = [
    { key: 'pending', label: copy.pending, value: money(summary?.aff_quota) },
    {
      key: 'lifetime',
      label: copy.lifetime,
      value: money(summary?.aff_history_quota),
    },
    {
      key: 'transferred',
      label: copy.transferred,
      value: money(summary?.aff_transferred_quota),
    },
    ...(hasPayouts
      ? [
          {
            key: 'withdrawn',
            label: copy.withdrawn,
            value: money(summary.aff_withdrawn_quota),
          },
        ]
      : []),
  ];
  const tabs = [
    ['invitees', copy.invitees, invitees.total],
    ['rewards', copy.rewards, rewards.total],
    ...(!isEnterpriseCopy ? [['transfers', copy.transfers, transfers.total]] : []),
    ...(!isEnterpriseCopy && hasPayouts
      ? [['withdrawals', copy.withdrawals, withdrawals.total]]
      : []),
  ];

  const activeList =
    visibleTab === 'invitees'
      ? invitees
      : visibleTab === 'rewards'
        ? rewards
        : visibleTab === 'transfers'
          ? transfers
          : withdrawals;

  const copyLink = async () => {
    if (await copyInvitationValue(copyToClipboard, affLink)) {
      showSuccess(copy.copied);
    }
  };

  const copyCode = async () => {
    if (await copyInvitationValue(copyToClipboard, affCode)) {
      showSuccess(copy.codeCopied);
    }
  };

  const submitTransfer = async () => {
    if (transferring || !unitReady) return;
    setTransferError('');
    const amount = Number(transferAmount);
    const availableAmount = available / perUnit;
    if (!Number.isFinite(amount) || amount < 1) {
      setTransferError(copy.transferMin);
      return;
    }
    if (amount > availableAmount) {
      setTransferError(copy.transferOver);
      return;
    }
    setTransferring(true);
    try {
      const res = await api.post('/api/user/aff_transfer', {
        quota: Math.round(amount * perUnit),
        idempotency_key: transferKey || createTransferIdempotencyKey(),
      });
      if (!res.data?.success) {
        throw new Error(res.data?.message || copy.loadError);
      }
      showSuccess(res.data.message || copy.transferCta);
      setTransferOpen(false);
      setTransferAmount('1');
      await loadSummary();
      await loadList('transfers', 1);
    } catch (err) {
      setTransferError(err?.message || copy.loadError);
    } finally {
      setTransferring(false);
    }
  };

  const ratePercent =
    summary?.rate != null
      ? `${Number((Number(summary.rate) * 100).toFixed(4))}%`
      : '—';
  const heroPrimaryDisplay = ratePercent;
  // Legacy summaries may omit campaign fields; keep the existing campaign defaults.
  const campaignReward = money(summary?.first_topup_reward_quota ?? 5 * perUnit);
  const campaignMinimum = money(summary?.first_topup_min_quota ?? 20 * perUnit);

  const renderInviteeStatusBadge = (item) => {
    if (!isEnterpriseCopy) return `#${item.id}`;
    const status = item?.first_topup_status || 'waiting';
    if (status === 'granted') {
      return (
        <span className='invitation-status-badge invitation-status-badge--granted'>
          已发放 +{money(item.first_topup_reward_quota ?? summary?.first_topup_reward_quota ?? 5 * perUnit)}
        </span>
      );
    }
    if (status === 'pending') {
      return (
        <span className='invitation-status-badge invitation-status-badge--pending'>
          待次日发放 +{money(item.first_topup_reward_quota ?? summary?.first_topup_reward_quota ?? 5 * perUnit)}
        </span>
      );
    }
    if (status === 'cancelled') {
      return (
        <span className='invitation-status-badge invitation-status-badge--cancelled'>
          奖励已取消
        </span>
      );
    }
    return (
      <span className='invitation-status-badge invitation-status-badge--waiting'>
        待完成首充
      </span>
    );
  };

  const shareControls = (
    <div className='invitation-share-body'>
      <div>
        <h2>{copy.linkLabel}</h2>
        {!isEnterpriseCopy && <p>{copy.linkHelp}</p>}
      </div>
      <div className='invitation-link-field'>
        <input
          aria-label={copy.linkLabel}
          value={affLink}
          readOnly
          onFocus={(event) => event.target.select()}
        />
        <button
          className='global-button'
          type='button'
          onClick={copyLink}
          disabled={!affLink}
        >
          <Copy size={15} aria-hidden='true' />
          {copy.copyLink}
        </button>
      </div>
      <div className='invitation-code'>
        <span>{copy.codeLabel}</span>
        <code>{affCode || '—'}</code>
        <button
          type='button'
          className='invitation-copy-code'
          onClick={copyCode}
          disabled={!affCode}
          aria-label={copy.copyCode}
        >
          <Copy size={15} aria-hidden='true' />
        </button>
      </div>
    </div>
  );

  return (
    <main className={`global-console-page invitation-page${isEnterpriseCopy ? ' invitation-page--enterprise' : ''}`}>
      <div className='global-console-shell global-console-shell--compact'>
        <section
          className='global-workspace'
          aria-labelledby='invitation-title'
        >
          <header className='global-workspace-header'>
            <div className='global-workspace-title'>
              <h1 id='invitation-title'>{copy.title}</h1>
              {!isEnterpriseCopy && <p className='invitation-subtitle'>{copy.subtitle}</p>}
            </div>
            {!isEnterpriseCopy && <a
              className='invitation-docs'
              href={isBeefTVSite() ? '/help' : '/docs'}
            >
              {isBeefTVSite() ? copy.helpLabel || copy.docs : copy.docs}
              <ArrowUpRight size={16} aria-hidden='true' />
            </a>}
          </header>

          <div className='global-workspace-content'>
            {loading ? (
              <div className='global-empty-state'>{copy.loading}</div>
            ) : error ? (
              <div className='global-empty-state' role='alert'>
                <strong>{copy.loadError}</strong>
                {error !== copy.loadError && <span>{error}</span>}
                <button
                  className='global-button'
                  type='button'
                  onClick={loadSummary}
                >
                  {copy.retry}
                </button>
              </div>
            ) : (
              <>
                {isEnterpriseCopy ? (
                  <section className='invitation-offer' aria-label='邀请规则与分享'>
                    <div className='invitation-offer-rules'>
                      <div className='invitation-offer-reward'>
                        <h2>你和好友各得</h2>
                        <strong>{campaignReward}</strong>
                        <span>算力额度</span>
                      </div>
                      <ol className='invitation-steps' aria-label='参与方式'>
                        <li>
                          <span aria-hidden='true'>01</span>
                          <div>
                            <h3>分享邀请链接</h3>
                            <p>好友通过你的专属链接注册。</p>
                          </div>
                        </li>
                        <li>
                          <span aria-hidden='true'>02</span>
                          <div>
                            <h3>好友完成首充</h3>
                            <p>首笔充值达到 <b>{campaignMinimum}</b>。</p>
                          </div>
                        </li>
                        <li>
                          <span aria-hidden='true'>03</span>
                          <div>
                            <h3>次日确认发奖</h3>
                            <p>系统确认后自动发放奖励。</p>
                          </div>
                        </li>
                      </ol>
                    </div>
                    {shareControls}
                  </section>
                ) : (
                  <section
                    className='invitation-hero'
                    aria-label={copy.rateLabel}
                  >
                    <div className='invitation-rate'>
                      <span className='invitation-eyebrow'>{copy.rateLabel}</span>
                      <strong
                        className='invitation-rate-value'
                        style={{
                          '--invite-rate-size':
                            heroPrimaryDisplay.length > 5
                              ? '48px'
                              : heroPrimaryDisplay.length > 3
                                ? '64px'
                                : undefined,
                        }}
                      >
                        {heroPrimaryDisplay}
                      </strong>
                      <p>
                        {!isEnterpriseCopy && Number(summary?.rate) === 0
                          ? copy.ratePaused
                          : copy.rateHelp}
                      </p>
                    </div>
                    {shareControls}
                  </section>
                )}

                {isEnterpriseCopy && summary?.invited_first_topup_reward && (
                  <aside className='invitation-debt' role='status'>
                    <strong>
                      {summary.invited_first_topup_reward.status === 'granted'
                        ? `你的受邀首充奖励 ${campaignReward} 已发放到钱包余额`
                        : summary.invited_first_topup_reward.status === 'pending'
                          ? `你已完成首充，受邀奖励 ${campaignReward} 将于次日系统确认后自动发放到钱包余额`
                          : '受邀首充奖励已取消'}
                    </strong>
                  </aside>
                )}

                {isEnterpriseCopy ? (
                  <section className='invitation-reward-summary' aria-label='邀请奖励'>
                    <article>
                      <h2>待发放奖励</h2>
                      <strong>{money(summary?.first_topup_pending_quota)}</strong>
                      <p>次日确认后自动到账</p>
                    </article>
                    <article>
                      <h2>累计已发放</h2>
                      <strong>{money(summary?.first_topup_granted_quota)}</strong>
                      <p>本活动奖励已计入余额</p>
                    </article>
                  </section>
                ) : (
                  <section
                    className='invitation-metrics'
                    aria-label={copy.lifetime}
                  >
                    {metrics.map((item) => (
                      <div
                        className={`invitation-metric invitation-metric--${item.key}`}
                        key={item.key}
                      >
                        <span className='invitation-eyebrow'>{item.label}</span>
                        <strong>{item.value}</strong>
                        {item.key === 'pending' && (
                          <button
                            className='invitation-wallet-action'
                            type='button'
                            disabled={!canTransfer}
                            onClick={() => {
                              setTransferError('');
                              setTransferKey(createTransferIdempotencyKey());
                              setTransferOpen(true);
                            }}
                          >
                            {copy.transfer}
                            <ArrowUpRight size={15} aria-hidden='true' />
                          </button>
                        )}
                      </div>
                    ))}
                  </section>
                )}
                {!isEnterpriseCopy && Number(summary?.aff_debt_quota || 0) > 0 && (
                  <aside className='invitation-debt'>
                    <strong>
                      {copy.debt}: {money(summary.aff_debt_quota)}
                    </strong>
                    <p>{copy.debtHelp}</p>
                  </aside>
                )}

                <section
                  className='invitation-activity'
                  aria-label={copy.activity}
                >
                  <h2>{copy.activity}</h2>
                  <nav className='invitation-tabs' aria-label={copy.activity}>
                    {tabs.map(([key, label, total]) => (
                      <button
                        key={key}
                        type='button'
                        className={visibleTab === key ? 'active' : ''}
                        aria-pressed={visibleTab === key}
                        onClick={() => setTab(key)}
                      >
                        {label}
                        {total > 0 && (
                          <span className='invitation-tab-count'>{total}</span>
                        )}
                      </button>
                    ))}
                  </nav>
                  {listStatus[visibleTab]?.loading ? (
                    <div className='global-empty-state'>{copy.loading}</div>
                  ) : listStatus[visibleTab]?.error ? (
                    <div className='global-empty-state' role='alert'>
                      <strong>{copy.loadError}</strong>
                      <button
                        className='global-button secondary'
                        type='button'
                        onClick={() => loadList(visibleTab, activeList.page)}
                      >
                        {copy.retry}
                      </button>
                    </div>
                  ) : activeList.items.length === 0 ? (
                    <div className='invitation-empty'>
                      {visibleTab === 'invitees' ? (
                        <Users size={24} aria-hidden='true' />
                      ) : (
                        <ReceiptText size={24} aria-hidden='true' />
                      )}
                      <strong>
                        {visibleTab === 'invitees'
                          ? copy.emptyInvitees
                          : visibleTab === 'rewards'
                            ? copy.emptyRewards
                            : visibleTab === 'transfers'
                              ? copy.emptyTransfers
                              : copy.emptyWithdrawals}
                      </strong>
                      {visibleTab === 'invitees' && <p>{copy.emptyHint}</p>}
                    </div>
                  ) : (
                    <div className='invitation-list'>
                      {activeList.items.map((item) => (
                        <div
                          className='invitation-list-row'
                          key={`${tab}-${item.id}`}
                        >
                          <span
                            className='invitation-row-icon'
                            aria-hidden='true'
                          >
                            {visibleTab === 'invitees' ? (
                              maskName(item).slice(0, 1).toUpperCase()
                            ) : (
                              <Wallet size={18} />
                            )}
                          </span>
                          <div className='invitation-row-details'>
                            <div className='invitation-row-title'>
                              {visibleTab === 'invitees'
                                ? maskName(item)
                                : visibleTab === 'rewards'
                                  ? formatInvitationRewardLine(
                                      copy,
                                      item,
                                      perUnit,
                                    )
                                  : visibleTab === 'transfers'
                                    ? copy.transferred
                                    : money(item.amount)}
                            </div>
                            <div className='invitation-row-copy'>
                              {visibleTab === 'invitees'
                                ? item.email_masked || ''
                                : formatTime(item.created_at)}
                            </div>
                          </div>
                          <div
                            className={`invitation-row-meta ${visibleTab === 'invitees' ? 'invitation-row-id' : ''}`}
                          >
                            {visibleTab === 'invitees'
                              ? renderInviteeStatusBadge(item)
                              : visibleTab === 'withdrawals'
                                ? item.status === 'completed'
                                  ? copy.completed
                                  : item.status
                                : visibleTab === 'rewards'
                                  ? null
                                  : money(item.amount || 0)}
                          </div>
                        </div>
                      ))}
                    </div>
                  )}
                  {activeList.total > PAGE_SIZE &&
                  !listStatus[visibleTab]?.error ? (
                    <nav
                      className='invitation-pagination'
                      aria-label={`${copy[visibleTab]} ${copy.page}`}
                    >
                      <button
                        className='global-button secondary'
                        type='button'
                        disabled={
                          listStatus[visibleTab]?.loading ||
                          activeList.page <= 1
                        }
                        onClick={() =>
                          loadList(visibleTab, activeList.page - 1)
                        }
                      >
                        {copy.previous}
                      </button>
                      <span aria-live='polite'>
                        {copy.page} {activeList.page} /{' '}
                        {Math.ceil(activeList.total / PAGE_SIZE)}
                      </span>
                      <button
                        className='global-button secondary'
                        type='button'
                        disabled={
                          listStatus[visibleTab]?.loading ||
                          activeList.page >=
                            Math.ceil(activeList.total / PAGE_SIZE)
                        }
                        onClick={() =>
                          loadList(visibleTab, activeList.page + 1)
                        }
                      >
                        {copy.next}
                      </button>
                    </nav>
                  ) : null}
                </section>
              </>
            )}
          </div>
        </section>
      </div>

      {!isEnterpriseCopy && transferOpen ? (
        <dialog
          ref={transferDialog}
          className='invitation-transfer'
          aria-labelledby='invitation-transfer-title'
          onKeyDown={(event) => {
            if (event.key !== 'Tab') return;
            const controls = [
              ...event.currentTarget.querySelectorAll(
                'input:not(:disabled), button:not(:disabled)',
              ),
            ];
            const first = controls[0];
            const last = controls[controls.length - 1];
            if (event.shiftKey && document.activeElement === first) {
              event.preventDefault();
              last?.focus();
            } else if (!event.shiftKey && document.activeElement === last) {
              event.preventDefault();
              first?.focus();
            }
          }}
          onCancel={(event) => {
            if (transferring) event.preventDefault();
            else setTransferOpen(false);
          }}
          onClose={() => setTransferOpen(false)}
        >
          <div className='invitation-transfer-card'>
            <h2 id='invitation-transfer-title'>{copy.transferTitle}</h2>
            <p>{copy.transferHelp}</p>
            <label>
              {copy.amount}
              <input
                type='number'
                min='1'
                step='0.01'
                autoFocus
                disabled={transferring}
                aria-invalid={Boolean(transferError)}
                aria-describedby={transferError ? 'invitation-transfer-error' : undefined}
                value={transferAmount}
                onChange={(event) => {
                  setTransferAmount(event.target.value);
                  setTransferError('');
                }}
              />
            </label>
            {transferError && <p id='invitation-transfer-error' className='invitation-transfer-error' role='alert'>{transferError}</p>}
            <p>
              {copy.pending}: {money(available)}
            </p>
            <div className='invitation-transfer-actions'>
              <button
                className='global-button secondary'
                type='button'
                onClick={() => setTransferOpen(false)}
                disabled={transferring}
              >
                {copy.cancel}
              </button>
              <button
                className='global-button'
                type='button'
                onClick={submitTransfer}
                disabled={transferring}
              >
                {transferring ? copy.transferring : copy.transferCta}
              </button>
            </div>
          </div>
        </dialog>
      ) : null}
    </main>
  );
}

const GlobalInvitation = () => (
  <InvitationWorkspace copy={GLOBAL_INVITATION_COPY} />
);

export default GlobalInvitation;
