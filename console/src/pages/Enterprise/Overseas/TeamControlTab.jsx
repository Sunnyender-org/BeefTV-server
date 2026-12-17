import React, { useEffect, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { Dropdown } from '@douyinfe/semi-ui';
import {
  ChevronDown,
  Cloud,
  KeyRound,
  Plus,
  Ticket,
  Trash2,
  UserPlus,
  Users,
} from 'lucide-react';
import FeedbackState from '../../../components/workspace/FeedbackState';
import RecordPagination from '../../../components/workspace/RecordPagination';
import TeamOverview from './TeamOverview';
import { API } from './runtime';
import TeamMemberList from './TeamMemberList';
import TeamUsageLogsPanel from './TeamUsageLogsPanel';
import {
  formatBytes,
  formatDateTimeShort,
  formatMemberLimitSummary,
  inviteStatusInfo,
  ledgerKindLabel,
  memberStatusLabel,
  roleLabel,
} from './membership-team-helpers.mjs';

const LEDGER_PAGE_SIZE = 10;

const LEDGER_PAGINATION_COPY = {
  pagination: '团队余额详情分页',
  previous: '上一页',
  next: '下一页',
  pageLabel: (total, page, pages) => `共 ${total} 条记录 · 第 ${page} / ${pages} 页`,
};

function navigateTeamTabs(event) {
  const tabs = [...event.currentTarget.querySelectorAll('[role="tab"]')];
  const index = tabs.indexOf(event.target);
  if (index < 0) return;
  const next = {
    ArrowLeft: (index + tabs.length - 1) % tabs.length,
    ArrowRight: (index + 1) % tabs.length,
    Home: 0,
    End: tabs.length - 1,
  }[event.key];
  if (next === undefined) return;
  event.preventDefault();
  tabs[next].focus({ preventScroll: true });
  tabs[next].click();
}

export default function TeamControlTab({
  teams,
  effectiveTeamId,
  onSelectTeam,
  activeTeamDetail,
  teamLoading,
  teamError,
  onRetryTeamDetail,
  isTeamManager,
  isTeamOwner,
  currentUserId,
  studioPlan,
  seatExpansionMaxAdd,
  busy,
  fmtQuota,
  onOpenCreateTeam,
  onOpenSubscribe,
  onOpenJoinModal,
  onOpenTransfer,
  onOpenSeatsModal,
  onOpenRenameModal,
  onOpenInviteModal,
  onRevokeInvite,
  onSaveMemberModels,
  onChangeMemberStatus,
  onOpenEditMember,
  onToggleMemberCloudSyncSeat,
  onRequestRemoveMember,
  onPurgeTeamTrash,
  onSwitchToPlans,
}) {
  const [subTab, setSubTab] = useState('overview');
  const [overviewDays, setOverviewDays] = useState(7);
  const [ledgerPage, setLedgerPage] = useState(1);
  const [ledgerAttempt, setLedgerAttempt] = useState(0);
  const [ledgerResult, setLedgerResult] = useState(null);

  useEffect(() => {
    if (subTab !== 'ledger' || !isTeamManager || !activeTeamDetail || teamLoading) return;
    let cancelled = false;
    async function load() {
      setLedgerResult(null);
      try {
        const res = await API.get(
          `/api/beeftv/teams/${encodeURIComponent(effectiveTeamId)}/ledger?p=${ledgerPage}&page_size=${LEDGER_PAGE_SIZE}`,
          { forceRefresh: true },
        );
        const data = res?.data?.data;
        if (!Array.isArray(data?.items)) throw new Error('无法读取余额记录，请重试。');
        if (!cancelled) setLedgerResult({ page: ledgerPage, data });
      } catch (err) {
        if (!cancelled) setLedgerResult({ page: ledgerPage, error: err.message || '无法加载团队余额详情，请重试。' });
      }
    }
    load();
    return () => { cancelled = true; };
  }, [subTab, isTeamManager, activeTeamDetail, teamLoading, effectiveTeamId, ledgerPage, ledgerAttempt]);

  const ledgerData = ledgerResult?.data;
  const panelBody = useRef(null);
  const [panelViewportTop, setPanelViewportTop] = useState(null);

  // When a shorter tab replaces a long table, preserve the user's current scroll position.
  function keepPanelPosition() {
    setPanelViewportTop(window.scrollY > 0 ? panelBody.current.getBoundingClientRect().top : null);
  }

  function selectTab(tab) {
    keepPanelPosition();
    setSubTab(tab);
  }

  useEffect(() => {
    if (panelViewportTop === null) return;
    function releaseSpaceAtTop() {
      if (window.scrollY === 0) setPanelViewportTop(null);
    }
    window.addEventListener('scroll', releaseSpaceAtTop, { passive: true });
    return () => window.removeEventListener('scroll', releaseSpaceAtTop);
  }, [panelViewportTop]);

  const nowSeconds = Math.floor(Date.now() / 1000);

  if (teams.length === 0) {
    return (
      <section className='enterprise-team-stack' aria-label='团队与余额调控'>
        <div className='global-dashboard-panel enterprise-empty-team-card'>
          <Users size={28} aria-hidden='true' />
          <h3>暂未加入团队</h3>
          <p>
            最多 100 名成员可共享算力池，按人设置消费限额。需要同步画布时，可开通 Studio 云空间。
          </p>
          <div className='enterprise-empty-team-actions'>
            <button
              type='button'
              className='global-button'
              disabled={busy}
              onClick={onOpenCreateTeam}
            >
              <Plus aria-hidden='true' />
              免费创建团队
            </button>
            <button
              type='button'
              className='global-button secondary'
              disabled={busy}
              onClick={onOpenJoinModal}
            >
              <Ticket aria-hidden='true' />
              输入邀请码加入
            </button>
          </div>
        </div>
      </section>
    );
  }

  const cloudSync = activeTeamDetail?.cloud_sync || null;
  const planStatus = activeTeamDetail?.membership?.status || 'none';
  const hasTeamCloudSpace = planStatus !== 'none';
  const isStudioActive = planStatus === 'active';
  const isStudioExpired = planStatus === 'expired';
  const storageLimit = hasTeamCloudSpace
    ? Number(cloudSync?.storage_limit_bytes || activeTeamDetail?.membership?.storage_limit_bytes || 0)
    : 0;
  const storageUsed = cloudSync?.storage_used_bytes;
  const trashCount = Number(cloudSync?.trash_canvas_count || 0);
  const memberCount = Number(
    activeTeamDetail?.team?.member_count ?? (activeTeamDetail?.members || []).length,
  );
  const cloudSyncSeatUsed = Number(
    activeTeamDetail?.team?.cloud_sync_seat_used ?? activeTeamDetail?.team?.seat_used ?? 0,
  );
  const cloudSyncSeatLimit = hasTeamCloudSpace
    ? Number(activeTeamDetail?.membership?.seat_limit || 0)
    : 0;
  const memberCap = Number(
    activeTeamDetail?.team?.member_cap || Math.max(100, isStudioActive ? cloudSyncSeatLimit : 100),
  );
  const myCloudSyncAssigned = Boolean(activeTeamDetail?.my_member?.cloud_sync_enabled);

  const { team, my_member: me } = activeTeamDetail || {};
  const planLabel = {
    active: '云空间生效中',
    grace: '云空间宽限期',
    expired: '云空间已到期',
    none: '未开通团队云空间',
  }[planStatus] || planStatus;
  const identity = (
    <div className='enterprise-team-title-row'>
      <h2>{team?.name}</h2>
      <span className='enterprise-pill'>{roleLabel(activeTeamDetail?.my_role)}</span>
      {team?.status && team.status !== 'active' && (
        <span className='enterprise-pill enterprise-pill--danger'>已停用</span>
      )}
      {me?.status && me.status !== 'active' && (
        <span className='enterprise-pill enterprise-pill--danger'>{memberStatusLabel(me.status)}</span>
      )}
      {(isStudioExpired || planStatus === 'grace') && (
        <span className={`enterprise-pill enterprise-pill--${isStudioExpired ? 'danger' : 'warn'}`}>
          {planLabel}
        </span>
      )}
    </div>
  );
  const storageValue = storageUsed == null ? formatBytes(storageLimit) : (
    <>{formatBytes(storageUsed)} <em className='enterprise-stat-denom'>/ {formatBytes(storageLimit)}</em></>
  );
  const activeInvitesCount = (activeTeamDetail?.invites || []).filter(
    (inv) => inviteStatusInfo(inv, nowSeconds).key === 'active',
  ).length;

  return (
    <section className='enterprise-team-stack' aria-label='团队与余额调控'>
      {teams.length > 1 && (
        <div className='enterprise-team-switcher'>
          <div className='enterprise-team-chips' role='tablist' aria-label='选择团队'>
            {teams.map((item) => {
              const id = item.team?.id;
              const active = id === effectiveTeamId;
              return (
                <button
                  key={id}
                  type='button'
                  role='tab'
                  aria-selected={active}
                  className={`enterprise-team-chip${active ? ' is-selected' : ''}`}
                  onClick={() => onSelectTeam(id)}
                >
                  <span>{item.team?.name}</span>
                  <span className='enterprise-pill'>{roleLabel(item.my_role)}</span>
                </button>
              );
            })}
          </div>
        </div>
      )}

      {teamLoading || !activeTeamDetail ? (
        teamError ? (
          <FeedbackState kind='error' title={teamError} onRetry={onRetryTeamDetail} />
        ) : (
          <FeedbackState kind='loading' title='正在加载团队详情…' />
        )
      ) : teamError ? (
        <FeedbackState kind='error' title={teamError} onRetry={onRetryTeamDetail} />
      ) : isTeamManager ? (
        <>
          <div className='global-dashboard-panel enterprise-team-overview'>
            <div className='enterprise-team-overview-head'>
              {identity}
              <div className='enterprise-team-actions'>
                <button
                  type='button'
                  className='global-button'
                  disabled={busy}
                  onClick={onOpenInviteModal}
                >
                  <UserPlus aria-hidden='true' />
                  邀请成员
                </button>
                {isTeamOwner && (
                  <Dropdown
                    trigger='click'
                    position='bottomRight'
                    render={
                      <Dropdown.Menu>
                        <Dropdown.Item
                          disabled={busy || Number(activeTeamDetail.team?.quota || 0) <= 0}
                          onClick={() => onOpenTransfer('to_personal')}
                        >
                          退回个人余额
                        </Dropdown.Item>
                        {isStudioActive && (
                          <Dropdown.Item disabled={busy || seatExpansionMaxAdd === 0} onClick={onOpenSeatsModal}>
                            {seatExpansionMaxAdd === 0 ? '云同步席位已达上限' : '增购云同步席位'}
                          </Dropdown.Item>
                        )}
                        {studioPlan && (
                          <Dropdown.Item
                            disabled={busy}
                            onClick={() => onOpenSubscribe(studioPlan, effectiveTeamId)}
                          >
                            {hasTeamCloudSpace ? '续费 Studio 云空间' : '开通 Studio 团队云空间'}
                          </Dropdown.Item>
                        )}
                        <Dropdown.Divider />
                        <Dropdown.Item disabled={busy} onClick={onOpenRenameModal}>
                          修改团队名称
                        </Dropdown.Item>
                      </Dropdown.Menu>
                    }
                  >
                    <button
                      type='button'
                      className='global-button secondary'
                      disabled={busy}
                    >
                      更多管理
                      <ChevronDown size={14} aria-hidden='true' />
                    </button>
                  </Dropdown>
                )}
              </div>
            </div>

            <div className='enterprise-team-metrics-grid'>
              <div className='enterprise-team-stat'>
                <span>团队算力余额</span>
                <div className='enterprise-team-balance'>
                  <strong>{fmtQuota(team?.quota)}</strong>
                  {isTeamOwner && (
                    <button
                      type='button'
                      className='global-button enterprise-team-compact-action'
                      disabled={busy}
                      onClick={() => onOpenTransfer('to_team')}
                    >
                      转入余额
                    </button>
                  )}
                </div>
              </div>
              <div className='enterprise-team-stat'>
                <span>团队成员</span>
                <strong>{memberCount} <em className='enterprise-stat-denom'>/ {memberCap} 人</em></strong>
              </div>
              <div className='enterprise-team-stat'>
                <span>{hasTeamCloudSpace && storageUsed == null ? '云空间容量' : '团队云空间'}</span>
                <strong>{hasTeamCloudSpace ? storageValue : '未开通'}</strong>
                {hasTeamCloudSpace && trashCount > 0 && (
                  <button type='button' className='enterprise-inline-action' disabled={busy}
                    onClick={() => onPurgeTeamTrash(effectiveTeamId)}>
                    <Trash2 size={14} aria-hidden='true' /> 清理回收站（{trashCount}）
                  </button>
                )}
              </div>
              <div className='enterprise-team-stat'>
                <span>云同步席位</span>
                {hasTeamCloudSpace ? (
                  <strong>{cloudSyncSeatUsed} <em className='enterprise-stat-denom'>/ {cloudSyncSeatLimit} 席</em></strong>
                ) : isTeamOwner ? (
                  <button
                    type='button'
                    className='enterprise-inline-action'
                    disabled={busy}
                    onClick={() => studioPlan ? onOpenSubscribe(studioPlan, effectiveTeamId) : onSwitchToPlans()}
                  >
                    <Cloud aria-hidden='true' size={16} /> 开通云空间
                  </button>
                ) : <strong>未开通</strong>}
              </div>
            </div>

          </div>

          <section className='global-dashboard-panel'>
            <div className='global-dashboard-panel-head enterprise-subtabs-head'>
              <div className='enterprise-team-tabs' role='tablist' aria-label='团队管理视图' onKeyDown={navigateTeamTabs}>
                <button
                  type='button'
                  role='tab'
                  aria-selected={subTab === 'overview'}
                  tabIndex={subTab === 'overview' ? 0 : -1}
                  className={subTab === 'overview' ? 'is-selected' : ''}
                  onClick={() => selectTab('overview')}
                >
                  <span><span className='enterprise-team-full-label'>团队</span>概览</span>
                </button>
                <button
                  type='button'
                  role='tab'
                  aria-selected={subTab === 'members'}
                  tabIndex={subTab === 'members' ? 0 : -1}
                  className={subTab === 'members' ? 'is-selected' : ''}
                  onClick={() => selectTab('members')}
                >
                  <span>成员<span className='enterprise-team-full-label'>与权限</span></span>
                </button>
                <button
                  type='button'
                  role='tab'
                  aria-selected={subTab === 'usage'}
                  tabIndex={subTab === 'usage' ? 0 : -1}
                  className={subTab === 'usage' ? 'is-selected' : ''}
                  onClick={() => selectTab('usage')}
                >
                  <span>消耗<span className='enterprise-team-full-label'>明细</span></span>
                </button>
                <button
                  type='button'
                  role='tab'
                  aria-selected={subTab === 'ledger'}
                  tabIndex={subTab === 'ledger' ? 0 : -1}
                  className={subTab === 'ledger' ? 'is-selected' : ''}
                  onClick={() => selectTab('ledger')}
                >
                  余额详情
                </button>
                <button
                  type='button'
                  role='tab'
                  aria-selected={subTab === 'invites'}
                  tabIndex={subTab === 'invites' ? 0 : -1}
                  className={subTab === 'invites' ? 'is-selected' : ''}
                  onClick={() => selectTab('invites')}
                >
                  邀请码
                  {activeInvitesCount > 0 && (
                    <span className='enterprise-membership-tab-badge'>{activeInvitesCount}</span>
                  )}
                </button>
              </div>

              {subTab === 'overview' && (
                <div className='enterprise-membership-segmented' role='group' aria-label='概览时间范围'>
                  {[7, 30].map(days => (
                    <button key={days} type='button' aria-pressed={overviewDays === days}
                      className={overviewDays === days ? 'is-selected' : ''}
                      onClick={() => { keepPanelPosition(); setOverviewDays(days); }}>近 {days} 天</button>
                  ))}
                </div>
              )}
              {['members', 'usage', 'ledger'].includes(subTab) && (
                <Link className='enterprise-team-key-link' to={`/console/token?createForTeam=${encodeURIComponent(effectiveTeamId)}`}>
                  <KeyRound aria-hidden='true' />
                  创建团队 API Key
                </Link>
              )}
              {subTab === 'invites' && (
                <button
                  type='button'
                  className='global-row-action'
                  disabled={busy}
                  onClick={onOpenInviteModal}
                >
                  <Plus aria-hidden='true' />
                  新建邀请码
                </button>
              )}
            </div>

            <div className='enterprise-membership-panel-body' ref={panelBody}
              style={panelViewportTop === null ? undefined : { minHeight: `calc(100dvh - ${panelViewportTop}px)` }}>
              {subTab === 'overview' && (
                <TeamOverview key={overviewDays} teamId={effectiveTeamId} days={overviewDays} fmtQuota={fmtQuota} />
              )}
              {subTab === 'members' && (
                <TeamMemberList
                  key={effectiveTeamId}
                  detail={activeTeamDetail}
                  currentUserId={currentUserId}
                  isTeamOwner={isTeamOwner}
                  isStudioActive={isStudioActive}
                  hasTeamCloudSpace={hasTeamCloudSpace}
                  seatsFull={cloudSyncSeatLimit > 0 && cloudSyncSeatUsed >= cloudSyncSeatLimit}
                  fmtQuota={fmtQuota}
                  busy={busy}
                  onSaveMemberModels={onSaveMemberModels}
                  onChangeMemberStatus={onChangeMemberStatus}
                  onOpenEditMember={onOpenEditMember}
                  onToggleMemberCloudSyncSeat={onToggleMemberCloudSyncSeat}
                  onRequestRemoveMember={onRequestRemoveMember}
                />
              )}

              {subTab === 'usage' && (
                <TeamUsageLogsPanel
                  teamId={effectiveTeamId}
                  members={activeTeamDetail.members || []}
                  canViewAllMembers
                  fmtQuota={fmtQuota}
                />
              )}

              {subTab === 'invites' &&
                (!(activeTeamDetail.invites || []).length ? (
                  <FeedbackState title='暂无邀请记录'>
                    点击右上角「新建邀请码」生成后，发给成员即可加入团队。
                  </FeedbackState>
                ) : (
                  <div className='enterprise-membership-table-wrap' tabIndex={0} role='region' aria-label='邀请码记录'>
                    <table className='enterprise-membership-table'>
                      <thead>
                        <tr>
                          <th scope='col'>默认角色</th>
                          <th scope='col'>预设消费上限</th>
                          <th scope='col'>预设云同步席位</th>
                          <th scope='col'>已使用</th>
                          <th scope='col'>到期时间</th>
                          <th scope='col'>备注</th>
                          <th scope='col'>状态</th>
                          <th scope='col'>操作</th>
                        </tr>
                      </thead>
                      <tbody>
                        {(activeTeamDetail.invites || []).map((inv) => {
                          const st = inviteStatusInfo(inv, nowSeconds);
                          return (
                            <tr key={inv.id}>
                              <td>{roleLabel(inv.role)}</td>
                              <td>
                                {formatMemberLimitSummary(
                                  {
                                    limit_mode: inv.limit_mode,
                                    spend_limit_quota: inv.spend_limit_quota,
                                  },
                                  fmtQuota,
                                )}
                              </td>
                              <td>
                                {inv.cloud_sync_enabled ? (
                                  <span className='enterprise-pill enterprise-pill--success'>
                                    自动分配
                                    {Number(inv.storage_limit_bytes || 0) > 0
                                      ? `（上限 ${formatBytes(inv.storage_limit_bytes)}）`
                                      : ''}
                                  </span>
                                ) : (
                                  <span className='enterprise-membership-field-hint'>暂不分配</span>
                                )}
                              </td>
                              <td>
                                {inv.used_count} / {inv.max_uses}
                              </td>
                              <td>{formatDateTimeShort(inv.expires_at)}</td>
                              <td className='enterprise-table-note'>{inv.note || '—'}</td>
                              <td>
                                <span
                                  className={`enterprise-pill ${
                                    st.key === 'active'
                                      ? 'enterprise-pill--success'
                                      : st.key === 'revoked'
                                        ? 'enterprise-pill--danger'
                                        : ''
                                  }`}
                                >
                                  {st.label}
                                </span>
                              </td>
                              <td>
                                {st.key === 'active' ? (
                                  <button
                                    type='button'
                                    className='global-row-action danger'
                                    disabled={busy}
                                    onClick={() => onRevokeInvite(inv.id)}
                                  >
                                    撤销
                                  </button>
                                ) : (
                                  <span className='enterprise-membership-field-hint'>—</span>
                                )}
                              </td>
                            </tr>
                          );
                        })}
                      </tbody>
                    </table>
                  </div>
                ))}

              {subTab === 'ledger' &&
                (ledgerResult?.page !== ledgerPage ? (
                  <FeedbackState kind='loading' title='正在读取余额详情…' />
                ) : ledgerResult.error ? (
                  <FeedbackState kind='error' title={ledgerResult.error} onRetry={() => setLedgerAttempt(n => n + 1)} />
                ) : ledgerData.items.length === 0 ? (
                  <FeedbackState title='暂无资金划转记录'>
                    转入团队池、退回个人余额或增购席位的记录都会保存在这里。
                  </FeedbackState>
                ) : (
                  <>
                    <div className='enterprise-membership-table-wrap' tabIndex={0} role='region' aria-label='余额详情'>
                      <table className='enterprise-team-table enterprise-team-ledger-table'>
                        <thead>
                          <tr>
                            <th className='enterprise-team-col-time' scope='col'>时间</th>
                            <th className='enterprise-team-col-type' scope='col'>类型</th>
                            <th className='enterprise-team-col-amount' scope='col'>变动金额</th>
                            <th className='enterprise-team-col-balance' scope='col'>团队池结余</th>
                            <th scope='col'>备注</th>
                          </tr>
                        </thead>
                        <tbody>
                          {ledgerData.items.map((row) => {
                            const delta = Number(row.delta_quota || 0);
                            return (
                              <tr key={row.id}>
                                <td className='enterprise-team-col-time'>{formatDateTimeShort(row.created_at)}</td>
                                <td className='enterprise-team-col-type'>{ledgerKindLabel(row.entry_type)}</td>
                                <td className='enterprise-team-col-amount' data-label='变动金额'>
                                  <span
                                    className={`enterprise-ledger-amount ${
                                      delta > 0 ? 'is-positive' : delta < 0 ? 'is-negative' : ''
                                    }`}
                                  >
                                    {delta > 0 ? '+' : ''}
                                    {delta === 0 ? '—' : fmtQuota(delta)}
                                  </span>
                                </td>
                                <td className='enterprise-team-col-balance' data-label='团队池结余'>{fmtQuota(row.balance_after)}</td>
                                <td className='enterprise-table-note' data-label='备注'>{row.note || '—'}</td>
                              </tr>
                            );
                          })}
                        </tbody>
                      </table>
                    </div>
                    <RecordPagination
                      total={ledgerData.total}
                      page={ledgerPage}
                      pageSize={LEDGER_PAGE_SIZE}
                      onPageChange={setLedgerPage}
                      copy={LEDGER_PAGINATION_COPY}
                    />
                  </>
                ))}
            </div>
          </section>
        </>
      ) : (
        /* Regular Member Scoped View */
        <div className='global-dashboard-panel enterprise-member-self-card'>
          <div className='enterprise-team-overview-head'>
            {identity}
            <div className='enterprise-team-actions'>
              <Link className='global-button secondary' to={`/console/token?createForTeam=${encodeURIComponent(effectiveTeamId)}`}>
                <KeyRound aria-hidden='true' />
                创建团队 API Key
              </Link>
              <button
                type='button'
                className='global-button secondary'
                disabled={busy}
                onClick={() =>
                  onRequestRemoveMember({
                    user_id: activeTeamDetail.my_member?.user_id || currentUserId,
                    name: activeTeamDetail.team?.name || '该团队',
                    isSelf: true,
                  })
                }
              >
                退出团队
              </button>
            </div>
          </div>

          <div className='enterprise-team-metrics-grid'>
            <div className='enterprise-team-stat'>
              <span>本月消耗</span>
              <strong>{fmtQuota(me?.month_used_quota)}</strong>
            </div>
            <div className='enterprise-team-stat'>
              <span>我的消费上限</span>
              <strong>{formatMemberLimitSummary(me, fmtQuota)}</strong>
            </div>
            <div className='enterprise-team-stat'>
              <span>云同步席位</span>
              <strong>{!hasTeamCloudSpace ? '未开通' : myCloudSyncAssigned ? '已分配' : '未分配'}</strong>
            </div>
            <div className='enterprise-team-stat'>
              <span>算力池状态</span>
              <strong>{team?.pool_has_balance ? '充足' : '余额不足'}</strong>
              {!team?.pool_has_balance && <span className='enterprise-member-alert'>请联系管理员充值</span>}
            </div>
          </div>
          <section className='enterprise-member-usage-section' aria-label='我的团队消耗明细'>
            <h3 className='enterprise-member-usage-title'>我的团队消耗明细</h3>
            <TeamUsageLogsPanel
              teamId={effectiveTeamId}
              canViewAllMembers={false}
              fmtQuota={fmtQuota}
            />
          </section>
        </div>
      )}
    </section>
  );
}
