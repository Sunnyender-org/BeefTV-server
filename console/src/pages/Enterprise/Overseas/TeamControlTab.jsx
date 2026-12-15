import React, { useState } from 'react';
import { Link } from 'react-router-dom';
import { Dropdown } from '@douyinfe/semi-ui';
import {
  ArrowDownLeft,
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
import TeamUsageLogsPanel from './TeamUsageLogsPanel';
import {
  canManageTeamMember,
  formatBytes,
  formatDateShort,
  formatDateTimeShort,
  formatMemberLimitSummary,
  formatMemberStorageSummary,
  inviteStatusInfo,
  ledgerKindLabel,
  memberStatusLabel,
  percentUsed,
  roleLabel,
} from './membership-team-helpers.mjs';

const LEDGER_PAGE_SIZE = 10;

const LEDGER_PAGINATION_COPY = {
  pagination: '团队资金流水分页',
  previous: '上一页',
  next: '下一页',
  pageLabel: (total, page, pages) => `共 ${total} 条记录 · 第 ${page} / ${pages} 页`,
};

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
  billingMonth,
  studioPlan,
  busy,
  fmtQuota,
  ledgerData,
  ledgerPage,
  ledgerLoading,
  ledgerError,
  onLedgerPageChange,
  onRetryLedger,
  onOpenCreateTeam,
  onOpenSubscribe,
  onOpenJoinModal,
  onOpenTransfer,
  onOpenSeatsModal,
  onOpenRenameModal,
  onOpenInviteModal,
  onRevokeInvite,
  onOpenEditMember,
  onToggleMemberCloudSyncSeat,
  onRequestRemoveMember,
  onPurgeTeamTrash,
  onSwitchToPlans,
}) {
  const [subTab, setSubTab] = useState('members');
  const nowSeconds = Math.floor(Date.now() / 1000);

  if (teams.length === 0) {
    return (
      <section className='enterprise-team-stack' aria-label='团队与余额调控'>
        <div className='global-dashboard-panel enterprise-empty-team-card'>
          <Users size={28} aria-hidden='true' />
          <h3>还没有加入任何团队</h3>
          <p>
            免费创建团队即可开启团队共享算力池、邀请最多 100 名成员协作、按人设置消费限额并查看消耗明细；如需团队云端同步画布，随时可按需开通 Studio 云空间并分配席位。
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
  const storageUsed = Number(cloudSync?.storage_used_bytes || 0);
  const storagePct = percentUsed(storageUsed, storageLimit);
  const dlLimit = hasTeamCloudSpace
    ? Number(cloudSync?.monthly_download_limit_bytes || activeTeamDetail?.membership?.monthly_download_bytes || 0)
    : 0;
  const dlUsed = Number(cloudSync?.monthly_download_used_bytes || 0);
  const dlPct = percentUsed(dlUsed, dlLimit);
  const trashCount = Number(cloudSync?.trash_canvas_count || 0);
  const canvasCount = Number(cloudSync?.canvas_count || 0);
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
              <div>
                <div className='enterprise-team-title-row'>
                  <h2>{activeTeamDetail.team?.name}</h2>
                  <span className='enterprise-pill enterprise-pill--accent'>
                    {roleLabel(activeTeamDetail.my_role)}
                  </span>
                  <span
                    className={`enterprise-pill ${
                      activeTeamDetail.team?.status === 'active'
                        ? 'enterprise-pill--success'
                        : 'enterprise-pill--danger'
                    }`}
                  >
                    {activeTeamDetail.team?.status === 'active' ? '正常' : '已停用'}
                  </span>
                  <span
                    className={`enterprise-pill ${
                      isStudioActive
                        ? 'enterprise-pill--success'
                        : planStatus === 'grace'
                          ? 'enterprise-pill--warn'
                          : isStudioExpired
                            ? 'enterprise-pill--danger'
                            : ''
                    }`}
                  >
                    {isStudioActive
                      ? 'Studio 云空间生效中'
                      : planStatus === 'grace'
                        ? '云空间宽限期'
                        : isStudioExpired
                          ? '云空间已到期'
                          : '免费算力团队'}
                  </span>
                </div>
                <div className='enterprise-team-id-meta'>
                  <span>团队 ID：<code>{activeTeamDetail.team?.id}</code></span>
                  <span>
                    {hasTeamCloudSpace
                      ? `${activeTeamDetail.membership?.plan_name || 'Studio 团队云空间'}${
                          activeTeamDetail.membership?.current_period_end
                            ? ` · ${formatDateShort(activeTeamDetail.membership.current_period_end)} 到期`
                            : ''
                        }`
                      : '未开通团队云空间 · 共享算力池正常可用'}
                  </span>
                </div>
              </div>

              <div className='enterprise-team-actions'>
                {isTeamOwner && (
                  <button
                    type='button'
                    className='global-button'
                    disabled={busy}
                    onClick={() => onOpenTransfer('to_team')}
                  >
                    <ArrowDownLeft aria-hidden='true' />
                    转入团队池
                  </button>
                )}
                <button
                  type='button'
                  className='global-button secondary'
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
                          <Dropdown.Item disabled={busy} onClick={onOpenSeatsModal}>
                            增购云同步席位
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
                <span>团队共享算力池</span>
                <strong>{fmtQuota(activeTeamDetail.team?.quota)}</strong>
                <small>
                  累计消耗 {fmtQuota(activeTeamDetail.team?.used_quota)} ·{' '}
                  {Number(activeTeamDetail.team?.request_count || 0)} 次请求
                </small>
              </div>

              <div className='enterprise-team-stat'>
                <span>团队成员</span>
                <strong>
                  {memberCount}{' '}
                  <em className='enterprise-stat-denom'>/ {memberCap} 人</em>
                </strong>
                <small>
                  协作上限 {memberCap} 人 ·{' '}
                  <Link className='enterprise-membership-inline-link' to='/console/token'>
                    团队 API Key
                  </Link>
                </small>
              </div>

              <div className='enterprise-team-stat'>
                <span>团队共享云空间</span>
                {hasTeamCloudSpace ? (
                  <>
                    <strong>
                      {formatBytes(storageUsed)}{' '}
                      <em className='enterprise-stat-denom'>/ {formatBytes(storageLimit)}</em>
                    </strong>
                    <div className='enterprise-meter-track' aria-hidden='true'>
                      <div className='enterprise-meter-fill' style={{ width: `${storagePct}%` }} />
                    </div>
                    <small className='enterprise-stat-foot-row'>
                      <span>
                        {canvasCount} 个画布 · 本月下载 {formatBytes(dlUsed)} / {formatBytes(dlLimit)}
                      </span>
                      {trashCount > 0 && (
                        <button
                          type='button'
                          className='enterprise-inline-action'
                          disabled={busy}
                          onClick={() => onPurgeTeamTrash(effectiveTeamId)}
                        >
                          <Trash2 size={12} aria-hidden='true' />
                          清回收站（{trashCount}）
                        </button>
                      )}
                    </small>
                  </>
                ) : (
                  <>
                    <strong>未开通</strong>
                    <small className='enterprise-stat-foot-row'>
                      <span>不影响使用团队共享算力池</span>
                      {isTeamOwner && (
                        <button
                          type='button'
                          className='enterprise-inline-action'
                          disabled={busy}
                          onClick={() =>
                            studioPlan ? onOpenSubscribe(studioPlan, effectiveTeamId) : onSwitchToPlans()
                          }
                        >
                          <Cloud size={12} aria-hidden='true' />
                          开通云空间
                        </button>
                      )}
                    </small>
                  </>
                )}
              </div>

              <div className='enterprise-team-stat'>
                <span>云同步席位</span>
                <strong>
                  {cloudSyncSeatUsed}{' '}
                  <em className='enterprise-stat-denom'>/ {cloudSyncSeatLimit} 席</em>
                </strong>
                <small className='enterprise-stat-foot-row'>
                  <span>
                    {hasTeamCloudSpace
                      ? '在下方成员列表可随时分配或回收'
                      : '开通 Studio 含 5 席，可按需分配'}
                  </span>
                  {isTeamOwner && isStudioActive && (
                    <button
                      type='button'
                      className='enterprise-inline-action'
                      disabled={busy}
                      onClick={onOpenSeatsModal}
                    >
                      增购席位
                    </button>
                  )}
                </small>
              </div>
            </div>
          </div>

          {/* Unified Secondary Sub-Tabs: Members | Usage Logs | Invites | Ledger */}
          <section className='global-dashboard-panel'>
            <div className='global-dashboard-panel-head enterprise-subtabs-head'>
              <div className='enterprise-membership-segmented' role='tablist' aria-label='团队管理视图'>
                <button
                  type='button'
                  role='tab'
                  aria-selected={subTab === 'members'}
                  className={subTab === 'members' ? 'is-selected' : ''}
                  onClick={() => setSubTab('members')}
                >
                  成员与权限
                  <span className='enterprise-membership-tab-badge'>
                    {(activeTeamDetail.members || []).length}
                  </span>
                </button>
                <button
                  type='button'
                  role='tab'
                  aria-selected={subTab === 'usage'}
                  className={subTab === 'usage' ? 'is-selected' : ''}
                  onClick={() => setSubTab('usage')}
                >
                  消耗明细
                </button>
                <button
                  type='button'
                  role='tab'
                  aria-selected={subTab === 'invites'}
                  className={subTab === 'invites' ? 'is-selected' : ''}
                  onClick={() => setSubTab('invites')}
                >
                  邀请码
                  {activeInvitesCount > 0 && (
                    <span className='enterprise-membership-tab-badge'>{activeInvitesCount}</span>
                  )}
                </button>
                <button
                  type='button'
                  role='tab'
                  aria-selected={subTab === 'ledger'}
                  className={subTab === 'ledger' ? 'is-selected' : ''}
                  onClick={() => setSubTab('ledger')}
                >
                  资金流水
                </button>
              </div>

              {subTab === 'members' && (
                <Link className='global-row-action' to='/console/token'>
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

            <div className='enterprise-membership-panel-body'>
              {subTab === 'members' && (
                <div className='enterprise-membership-table-wrap'>
                  <table className='enterprise-membership-table'>
                    <thead>
                      <tr>
                        <th scope='col'>成员</th>
                        <th scope='col'>角色</th>
                        <th scope='col'>状态</th>
                        <th scope='col'>算力消费上限</th>
                        <th scope='col'>本月 / 累计消耗</th>
                        <th scope='col'>云同步席位</th>
                        <th scope='col'>操作</th>
                      </tr>
                    </thead>
                    <tbody>
                      {(activeTeamDetail.members || []).map((member) => {
                        const perms = canManageTeamMember(
                          activeTeamDetail.my_role,
                          currentUserId || activeTeamDetail.my_member?.user_id,
                          member,
                        );
                        const displayName =
                          member.display_name || member.username || `用户 #${member.user_id}`;
                        const isSelf =
                          Number(member.user_id) ===
                          Number(activeTeamDetail.my_member?.user_id || currentUserId);
                        const canManageTargetSeat = perms.canEdit || (isTeamOwner && isSelf);
                        const canToggleSeat =
                          canManageTargetSeat &&
                          (isStudioActive || (hasTeamCloudSpace && Boolean(member.cloud_sync_enabled)));
                        const seatFullForAssign =
                          !member.cloud_sync_enabled &&
                          cloudSyncSeatLimit > 0 &&
                          cloudSyncSeatUsed >= cloudSyncSeatLimit;
                        const frozenForAssign =
                          !member.cloud_sync_enabled && member.status === 'frozen';
                        return (
                          <tr key={member.user_id}>
                            <td>
                              <div className='enterprise-member-identity'>
                                <strong>
                                  {displayName}
                                  {isSelf ? '（我）' : ''}
                                </strong>
                                <span>{member.email || member.username}</span>
                              </div>
                            </td>
                            <td>
                              <span
                                className={`enterprise-pill${
                                  member.role === 'owner' ? ' enterprise-pill--accent' : ''
                                }`}
                              >
                                {roleLabel(member.role)}
                              </span>
                            </td>
                            <td>
                              <span
                                className={`enterprise-pill ${
                                  member.status === 'active'
                                    ? 'enterprise-pill--success'
                                    : 'enterprise-pill--danger'
                                }`}
                              >
                                {memberStatusLabel(member.status)}
                              </span>
                            </td>
                            <td>{formatMemberLimitSummary(member, fmtQuota)}</td>
                            <td>
                              <span className='tabular-nums'>
                                {fmtQuota(member.month_used_quota)} / {fmtQuota(member.total_used_quota)}
                              </span>
                            </td>
                            <td>
                              {!hasTeamCloudSpace ? (
                                <span className='enterprise-membership-field-hint'>未开通云空间</span>
                              ) : (
                                <div className='enterprise-seat-cell'>
                                  <span
                                    className={`enterprise-pill ${
                                      member.cloud_sync_enabled ? 'enterprise-pill--success' : ''
                                    }`}
                                  >
                                    {member.cloud_sync_enabled ? '已分配' : '未分配'}
                                  </span>
                                  {canToggleSeat && onToggleMemberCloudSyncSeat && (
                                    <button
                                      type='button'
                                      className='enterprise-inline-action'
                                      disabled={busy || seatFullForAssign || frozenForAssign}
                                      title={
                                        frozenForAssign
                                          ? '冻结状态的成员无法分配云同步席位，请先恢复正常状态'
                                          : seatFullForAssign
                                            ? '云同步席位已满，请先回收其他成员席位或增购席位'
                                            : undefined
                                      }
                                      onClick={() => onToggleMemberCloudSyncSeat(member)}
                                    >
                                      {member.cloud_sync_enabled ? '回收' : '分配'}
                                    </button>
                                  )}
                                  {member.cloud_sync_enabled &&
                                    (Number(member.storage_used_bytes || 0) > 0 ||
                                      Number(member.storage_limit_bytes || 0) > 0) && (
                                      <small className='enterprise-seat-storage-meta tabular-nums'>
                                        {formatMemberStorageSummary(member)}
                                      </small>
                                    )}
                                </div>
                              )}
                            </td>
                            <td>
                              <div className='enterprise-table-actions'>
                                {perms.canEdit && (
                                  <button
                                    type='button'
                                    className='global-row-action'
                                    disabled={busy}
                                    onClick={() => onOpenEditMember(member)}
                                  >
                                    调整
                                  </button>
                                )}
                                {perms.canRemove && (
                                  <button
                                    type='button'
                                    className='global-row-action danger'
                                    disabled={busy}
                                    onClick={() =>
                                      onRequestRemoveMember({
                                        user_id: member.user_id,
                                        name: displayName,
                                        isSelf: false,
                                      })
                                    }
                                  >
                                    移除
                                  </button>
                                )}
                                {perms.canLeave && (
                                  <button
                                    type='button'
                                    className='global-row-action danger'
                                    disabled={busy}
                                    onClick={() =>
                                      onRequestRemoveMember({
                                        user_id: member.user_id,
                                        name: activeTeamDetail.team?.name || '该团队',
                                        isSelf: true,
                                      })
                                    }
                                  >
                                    退出团队
                                  </button>
                                )}
                                {!perms.canEdit && !perms.canRemove && !perms.canLeave && (
                                  <span className='enterprise-membership-field-hint'>—</span>
                                )}
                              </div>
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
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
                  <div className='enterprise-membership-table-wrap'>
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
                              <td>{inv.note || '—'}</td>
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
                (ledgerLoading && ledgerData.items.length === 0 ? (
                  <FeedbackState kind='loading' title='正在读取资金流水…' />
                ) : ledgerError ? (
                  <FeedbackState kind='error' title={ledgerError} onRetry={onRetryLedger} />
                ) : ledgerData.items.length === 0 ? (
                  <FeedbackState title='暂无资金划转记录'>
                    转入团队池、退回个人余额或增购席位的记录都会保存在这里。
                  </FeedbackState>
                ) : (
                  <>
                    <div className='enterprise-membership-table-wrap'>
                      <table className='enterprise-membership-table'>
                        <thead>
                          <tr>
                            <th scope='col'>时间</th>
                            <th scope='col'>类型</th>
                            <th scope='col'>变动金额</th>
                            <th scope='col'>团队池结余</th>
                            <th scope='col'>备注</th>
                          </tr>
                        </thead>
                        <tbody>
                          {ledgerData.items.map((row) => {
                            const delta = Number(row.delta_quota || 0);
                            return (
                              <tr key={row.id}>
                                <td>{formatDateTimeShort(row.created_at)}</td>
                                <td>{ledgerKindLabel(row.entry_type)}</td>
                                <td>
                                  <span
                                    className={`enterprise-ledger-amount ${
                                      delta > 0 ? 'is-positive' : delta < 0 ? 'is-negative' : ''
                                    }`}
                                  >
                                    {delta > 0 ? '+' : ''}
                                    {delta === 0 ? '—' : fmtQuota(delta)}
                                  </span>
                                </td>
                                <td>{fmtQuota(row.balance_after)}</td>
                                <td>{row.note || '—'}</td>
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
                      loading={ledgerLoading}
                      onPageChange={onLedgerPageChange}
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
            <div>
              <div className='enterprise-team-title-row'>
                <h2>{activeTeamDetail.team?.name}</h2>
                <span className='enterprise-pill'>成员</span>
                <span
                  className={`enterprise-pill ${
                    activeTeamDetail.my_member?.status === 'active'
                      ? 'enterprise-pill--success'
                      : 'enterprise-pill--danger'
                  }`}
                >
                  {memberStatusLabel(activeTeamDetail.my_member?.status)}
                </span>
              </div>
              <div className='enterprise-team-id-meta'>
                <span>团队 ID：<code>{activeTeamDetail.team?.id}</code></span>
                <span>
                  算力池状态：
                  {activeTeamDetail.team?.pool_has_balance
                    ? '余额充足'
                    : '余额不足，请联系团队管理员充值'}
                </span>
              </div>
            </div>
            <div className='enterprise-team-actions'>
              <Link className='global-button secondary' to='/console/token'>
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
              <span>我的算力上限</span>
              <strong>{formatMemberLimitSummary(activeTeamDetail.my_member, fmtQuota)}</strong>
              <small>
                {activeTeamDetail.my_member?.has_limit
                  ? `本月剩余 ${fmtQuota(activeTeamDetail.my_member?.remaining_limit_quota)}`
                  : '直接使用团队共享余额池'}
              </small>
            </div>
            <div className='enterprise-team-stat'>
              <span>本月 / 累计消耗</span>
              <strong>{fmtQuota(activeTeamDetail.my_member?.month_used_quota)}</strong>
              <small>累计 {fmtQuota(activeTeamDetail.my_member?.total_used_quota)}</small>
            </div>
            <div className='enterprise-team-stat'>
              <span>团队云同步席位</span>
              {!hasTeamCloudSpace ? (
                <>
                  <strong>未开通</strong>
                  <small>当前团队仅使用共享算力池，未开通团队云空间</small>
                </>
              ) : !myCloudSyncAssigned ? (
                <>
                  <strong>未分配</strong>
                  <small>如需在客户端同步团队画布，请联系管理员为你开启云同步席位</small>
                </>
              ) : (
                <>
                  <strong>
                    {formatBytes(storageUsed)}{' '}
                    <em className='enterprise-stat-denom'>/ {formatBytes(storageLimit)}</em>
                  </strong>
                  <div className='enterprise-meter-track' aria-hidden='true'>
                    <div className='enterprise-meter-fill' style={{ width: `${storagePct}%` }} />
                  </div>
                  <small>
                    已分配云同步席位 ·{' '}
                    {Number(activeTeamDetail.my_member?.storage_limit_bytes || 0) > 0
                      ? `个人上限 ${formatBytes(activeTeamDetail.my_member.storage_limit_bytes)}`
                      : '共用团队池'}
                  </small>
                </>
              )}
            </div>
            <div className='enterprise-team-stat'>
              <span>团队本月下载</span>
              {hasTeamCloudSpace && myCloudSyncAssigned ? (
                <>
                  <strong>
                    {formatBytes(dlUsed)}{' '}
                    <em className='enterprise-stat-denom'>/ {formatBytes(dlLimit)}</em>
                  </strong>
                  <div className='enterprise-meter-track' aria-hidden='true'>
                    <div className='enterprise-meter-fill' style={{ width: `${dlPct}%` }} />
                  </div>
                  <small>每月 1 日自动重置</small>
                </>
              ) : (
                <>
                  <strong>—</strong>
                  <small>分配团队云同步席位后可用</small>
                </>
              )}
            </div>
          </div>

          <div className='enterprise-member-self-note'>
            提示：在 BeefTV 客户端顶部空间切换器可直接切换团队共享算力池；若已获分配团队云同步席位，也可在云同步弹窗中同步团队画布，退出团队不会影响你的个人云空间或本地文件。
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
