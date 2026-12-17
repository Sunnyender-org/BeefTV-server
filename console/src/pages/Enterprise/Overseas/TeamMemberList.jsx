import React, { useState } from 'react';
import { Dropdown, Tooltip } from '@douyinfe/semi-ui';
import { ChevronDown, Ellipsis } from 'lucide-react';
import { showError } from '../../../helpers/utils.jsx';
import TeamModelPermissions from './TeamModelPermissions';
import FeedbackState from '../../../components/workspace/FeedbackState';
import {
  canManageTeamMember,
  formatMemberLimitSummary,
  formatMemberStorageSummary,
  memberStatusLabel,
  roleLabel,
} from './membership-team-helpers.mjs';

const LIMIT_MODES = [
  { value: 'unlimited', label: '不限额' },
  { value: 'monthly', label: '按月限额' },
  { value: 'total', label: '累计总上限' },
];

function MemberValueMenu({ id, value, label, disabled, children }) {
  return (
    <Dropdown trigger='click' position='bottomLeft' autoAdjustOverflow clickToHide clickTriggerToHide showTick
      render={<Dropdown.Menu>{children}</Dropdown.Menu>}>
      <button id={id} type='button' className='enterprise-member-value-menu' disabled={disabled}
        aria-label={`${label}，当前${value}`}>
        <span>{value}</span>
        <ChevronDown size={14} aria-hidden='true' />
      </button>
    </Dropdown>
  );
}

export default function TeamMemberList({
  detail, currentUserId, isTeamOwner, isStudioActive, hasTeamCloudSpace,
  seatsFull, fmtQuota, busy, onOpenEditMember, onToggleMemberCloudSyncSeat,
  onRequestRemoveMember, onSaveMemberModels, onChangeMemberStatus,
}) {
  const [editingModels, setEditingModels] = useState(null);
  const closeModels = () => {
    const targetUserId = editingModels?.user_id;
    setEditingModels(null);
    if (!targetUserId) return;
    requestAnimationFrame(() => {
      document.getElementById(`member-models-${targetUserId}`)?.focus({ preventScroll: true });
    });
  };
  const { members = [], my_member: me, my_role: myRole, team } = detail;
  if (!members?.length) return <FeedbackState title='暂无成员记录' />;

  return (<>
    <table className='enterprise-team-table enterprise-member-list' aria-label='成员与权限'>
      <thead>
        <tr>
          <th scope='col'>成员</th>
          <th scope='col'>角色</th>
          <th scope='col'>状态</th>
          <th scope='col'>本月消耗</th>
          <th scope='col'>消耗上限</th>
          <th scope='col'>模型权限</th>
          <th scope='col'>云同步席位</th>
        </tr>
      </thead>
      <tbody>
        {members.map((member) => {
          const perms = canManageTeamMember(myRole, currentUserId || me?.user_id, member);
          const canEditModal = perms.canEdit && (isTeamOwner || isStudioActive);
          const hasMoreActions = canEditModal || perms.canRemove || perms.canLeave;
          const name = member.display_name || member.username || `用户 #${member.user_id}`;
          const isSelf = Number(member.user_id) === Number(me?.user_id || currentUserId);
          const assigned = member.cloud_sync_enabled;
          const canToggleSeat = (perms.canEdit || (isTeamOwner && isSelf)) &&
            (isStudioActive || (hasTeamCloudSpace && assigned)) && onToggleMemberCloudSyncSeat;
          const seatBlocked = !assigned && (member.status === 'frozen'
            ? '请先恢复成员状态'
            : seatsFull ? '席位已满，请先回收或增购' : '');
          const contact = member.email || member.username;
          const spent = member.month_used_quota == null ? '—' : fmtQuota(member.month_used_quota);
          const limit = formatMemberLimitSummary(member, fmtQuota);
          const restricted = Boolean(member.excluded_models?.length);
          const modelAccess = restricted ? '部分模型' : '全模型';
          const seat = !hasTeamCloudSpace ? '未开通' : assigned == null ? '—' : assigned ? '已分配' : '无席位';

          return (
            <tr key={member.user_id} className='enterprise-member-row'>
              <th scope='row'>
                <div className='enterprise-member-identity'>
                  <div className='enterprise-member-name'>
                    <strong>{name}{isSelf && '（我）'}</strong>
                    {hasMoreActions && (
                      <Dropdown
                        trigger='click'
                        position='bottomLeft'
                        render={
                          <Dropdown.Menu>
                            {canEditModal && (
                              <Dropdown.Item disabled={busy} onClick={() => onOpenEditMember(member)}>
                                编辑成员权限
                              </Dropdown.Item>
                            )}
                            {(perms.canRemove || perms.canLeave) && (
                              <Dropdown.Item type='danger' disabled={busy}
                                onClick={() => onRequestRemoveMember({
                                  user_id: member.user_id,
                                  name: perms.canLeave ? team?.name || '该团队' : name,
                                  isSelf: perms.canLeave,
                                  hasSeat: assigned,
                                })}>
                                {perms.canLeave ? '退出团队' : '移除成员'}
                              </Dropdown.Item>
                            )}
                          </Dropdown.Menu>
                        }
                      >
                        <button type='button' className='enterprise-member-more' disabled={busy}
                          aria-label={`${name}的更多操作`} aria-haspopup='menu'>
                          <Ellipsis size={16} aria-hidden='true' />
                        </button>
                      </Dropdown>
                    )}
                  </div>
                  {contact && contact !== name && <span>{contact}</span>}
                </div>
              </th>
              <td className='enterprise-member-role'>{roleLabel(member.role)}</td>
              <td className={member.status === 'active' ? '' : 'enterprise-member-alert'}>
                {perms.canEdit ? (
                  <MemberValueMenu id={`member-status-${member.user_id}`} value={memberStatusLabel(member.status)}
                    label={`${name}的状态`} disabled={busy}>
                    {['active', 'frozen'].map(status => (
                      <Dropdown.Item key={status} active={member.status === status}
                        onClick={() => {
                          if (member.status !== status) onChangeMemberStatus(member, status);
                        }}>
                        {memberStatusLabel(status)}
                      </Dropdown.Item>
                    ))}
                    {isTeamOwner && (
                      <>
                        <Dropdown.Divider />
                        <Dropdown.Item type='danger' onClick={() => {
                          requestAnimationFrame(() => onRequestRemoveMember({
                            user_id: member.user_id, name, hasSeat: assigned, revoke: true,
                            teamId: team.id, teamName: team.name,
                          }));
                        }}>注销</Dropdown.Item>
                      </>
                    )}
                  </MemberValueMenu>
                ) : memberStatusLabel(member.status)}
              </td>
              <td className='enterprise-member-spend'>
                <span className='enterprise-member-caption'>本月消耗</span>
                {member.total_used_quota == null ? spent : (
                  <Tooltip content={`累计消耗 ${fmtQuota(member.total_used_quota)}`}>
                    <span tabIndex={0}>{spent}</span>
                  </Tooltip>
                )}
              </td>
              <td className='enterprise-member-limit'>
                <span className='enterprise-member-caption'>消耗上限</span>
                {perms.canEdit ? (
                  <MemberValueMenu value={limit} label={`${name}的消耗上限`} disabled={busy}>
                    {LIMIT_MODES.map(({ value, label }) => (
                      <Dropdown.Item key={value} active={value === (member.limit_mode || 'unlimited')}
                        onClick={() => onOpenEditMember(member, 'limit', value)}>
                        {label}
                      </Dropdown.Item>
                    ))}
                  </MemberValueMenu>
                ) : <span>{limit}</span>}
              </td>
              <td className='enterprise-member-models'>
                <span className='enterprise-member-caption'>模型权限</span>
                {perms.canEdit ? (
                  <MemberValueMenu id={`member-models-${member.user_id}`} value={modelAccess} label={`${name}的模型权限`} disabled={busy}>
                    <Dropdown.Item active={!restricted} onClick={() => {
                      if (restricted) onSaveMemberModels(member, []).catch(err => showError(err.message || '恢复全模型失败，请重试。'));
                    }}>全模型</Dropdown.Item>
                    <Dropdown.Item active={restricted} onClick={() => {
                      // Let the menu's Enter event finish before the dialog takes focus.
                      requestAnimationFrame(() => setEditingModels(member));
                    }}>部分模型</Dropdown.Item>
                  </MemberValueMenu>
                ) : <span>{modelAccess}</span>}
              </td>
              <td className='enterprise-member-seat'>
                <span className='enterprise-member-caption'>云同步席位</span>
                <div>
                  {canToggleSeat ? (
                    <MemberValueMenu value={seat} label={`${name}的云同步席位`} disabled={busy}>
                      <Dropdown.Item active={assigned === true} disabled={Boolean(seatBlocked)}
                        onClick={() => { if (!assigned) onToggleMemberCloudSyncSeat(member); }}>
                        已分配
                      </Dropdown.Item>
                      <Dropdown.Item active={assigned === false}
                        onClick={() => { if (assigned) onToggleMemberCloudSyncSeat(member); }}>
                        无席位
                      </Dropdown.Item>
                    </MemberValueMenu>
                  ) : <span>{seat}</span>}
                  {hasTeamCloudSpace && assigned && member.storage_used_bytes != null && (
                    <small>{formatMemberStorageSummary(member)}</small>
                  )}
                  {canToggleSeat && seatBlocked && <small>{seatBlocked}</small>}
                </div>
              </td>
            </tr>
          );
        })}
      </tbody>
    </table>
    {editingModels && (
      <TeamModelPermissions member={editingModels} busy={busy} onSave={onSaveMemberModels}
        onClose={closeModels} />
    )}
  </>);
}
