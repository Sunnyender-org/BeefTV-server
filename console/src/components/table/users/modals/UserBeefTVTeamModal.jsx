import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  Button,
  Empty,
  Input,
  InputNumber,
  Modal,
  Popconfirm,
  Select,
  SideSheet,
  Space,
  Spin,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import { IconPlusCircle, IconRefresh } from '@douyinfe/semi-icons';
import { API, isRoot, showError, showSuccess } from '../../../../helpers';
import { useIsMobile } from '../../../../hooks/common/useIsMobile';
import {
  bytesToGBInput,
  formatBytes,
  formatDateShort,
  formatMemberLimitSummary,
  memberStatusLabel,
  parseGBInputToBytes,
  roleLabel,
  validateCNYInput,
} from '../../../../pages/Enterprise/Overseas/membership-team-helpers.mjs';
import { quotaUnitsToCNYInput } from '../../../../pages/Enterprise/Overseas/api-key-list.mjs';

const { Text, Title } = Typography;

function formatCNYQuota(quota, quotaPerUnit = 500000) {
  const unit = Number(quotaPerUnit) > 0 ? Number(quotaPerUnit) : 500000;
  const amount = Number(quota || 0) / unit;
  return new Intl.NumberFormat('zh-CN', {
    style: 'currency',
    currency: 'CNY',
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  }).format(Number.isFinite(amount) ? amount : 0);
}

const UserBeefTVTeamModal = ({ visible, onCancel, user, onSuccess, t }) => {
  const isMobile = useIsMobile();
  const rootUser = isRoot();
  const targetUserId = Number(user?.id || 0);

  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState(false);
  const [overview, setOverview] = useState(null);
  const [loadError, setLoadError] = useState('');
  const [allTeams, setAllTeams] = useState([]);
  const [selectedTeamCache, setSelectedTeamCache] = useState(null);
  const [teamsError, setTeamsError] = useState('');
  const [teamsLoading, setTeamsLoading] = useState(false);
  const overviewSeqRef = useRef(0);
  const teamsSeqRef = useRef(0);
  const sessionEpochRef = useRef(0);
  const searchTimerRef = useRef(null);

  // Add to team modal
  const [addOpen, setAddOpen] = useState(false);
  const [addForm, setAddForm] = useState({
    teamPublicId: '',
    role: 'member',
    limitMode: 'unlimited',
    spendLimitCNY: '',
    storageLimitGB: '',
    cloudSyncEnabled: false,
  });

  // Edit membership modal
  const [editTarget, setEditTarget] = useState(null);
  const [editForm, setEditForm] = useState({
    role: 'member',
    status: 'active',
    limitMode: 'unlimited',
    spendLimitCNY: '',
    storageLimitGB: '',
    cloudSyncEnabled: false,
  });

  // Root personal storage override modal
  const [overrideOpen, setOverrideOpen] = useState(false);
  const [overrideForm, setOverrideForm] = useState({
    storageGB: '',
    note: '',
  });

  // Root manual membership grant modal
  const [grantOpen, setGrantOpen] = useState(false);
  const [grantForm, setGrantForm] = useState({
    planCode: 'pro',
    durationDays: 30,
    teamName: '',
    extraSeats: 0,
    note: '',
  });

  const quotaPerUnit = Number(overview?.quota_per_unit || 500000);
  const fmtQuota = useCallback(
    (q) => formatCNYQuota(q, quotaPerUnit),
    [quotaPerUnit],
  );

  const loadOverview = useCallback(async () => {
    if (!targetUserId) return;
    const seq = ++overviewSeqRef.current;
    setLoading(true);
    setLoadError('');
    try {
      const res = await API.get(
        `/api/beeftv/admin/users/${targetUserId}/overview`,
        { skipErrorHandler: true },
      );
      if (seq !== overviewSeqRef.current) return;
      if (res?.data?.success) {
        setOverview(res.data.data || null);
      } else {
        const msg = res?.data?.message || '读取用户团队与会员信息失败';
        setOverview(null);
        setLoadError(msg);
        showError(msg);
      }
    } catch (err) {
      if (seq !== overviewSeqRef.current) return;
      const msg =
        err?.response?.data?.message ||
        err?.message ||
        '读取用户团队与会员信息失败';
      setOverview(null);
      setLoadError(msg);
      showError(msg);
    } finally {
      if (seq === overviewSeqRef.current) {
        setLoading(false);
      }
    }
  }, [targetUserId]);

  const loadTeams = useCallback(async (keyword = '') => {
    const seq = ++teamsSeqRef.current;
    setTeamsLoading(true);
    setTeamsError('');
    try {
      const q = keyword
        ? `?keyword=${encodeURIComponent(keyword)}&page_size=100`
        : '?page_size=100';
      const res = await API.get(`/api/beeftv/admin/teams${q}`, {
        skipErrorHandler: true,
      });
      if (seq !== teamsSeqRef.current) return;
      if (res?.data?.success) {
        setAllTeams(res.data.data?.items || []);
      } else {
        setTeamsError(res?.data?.message || '读取可选团队列表失败');
      }
    } catch (err) {
      if (seq !== teamsSeqRef.current) return;
      setTeamsError(
        err?.response?.data?.message || err?.message || '读取可选团队列表失败',
      );
    } finally {
      if (seq === teamsSeqRef.current) {
        setTeamsLoading(false);
      }
    }
  }, []);

  const handleSearchTeams = useCallback(
    (keyword) => {
      if (searchTimerRef.current) {
        clearTimeout(searchTimerRef.current);
      }
      searchTimerRef.current = setTimeout(() => {
        loadTeams(keyword || '');
      }, 220);
    },
    [loadTeams],
  );

  useEffect(() => {
    sessionEpochRef.current += 1;
    if (searchTimerRef.current) {
      clearTimeout(searchTimerRef.current);
      searchTimerRef.current = null;
    }
    if (!visible || targetUserId <= 0) {
      overviewSeqRef.current += 1;
      teamsSeqRef.current += 1;
      setOverview(null);
      setLoadError('');
      setTeamsError('');
      setSelectedTeamCache(null);
      setAddOpen(false);
      setEditTarget(null);
      setGrantOpen(false);
      setOverrideOpen(false);
      return;
    }
    setOverview(null);
    setLoadError('');
    setTeamsError('');
    setSelectedTeamCache(null);
    setAddOpen(false);
    setEditTarget(null);
    setGrantOpen(false);
    setOverrideOpen(false);
    loadOverview();
    loadTeams();
    return () => {
      if (searchTimerRef.current) {
        clearTimeout(searchTimerRef.current);
        searchTimerRef.current = null;
      }
    };
  }, [visible, targetUserId, loadOverview, loadTeams]);

  const joinedTeamIds = useMemo(() => {
    const set = new Set();
    for (const entry of overview?.teams || []) {
      if (entry?.team?.id) set.add(entry.team.id);
    }
    return set;
  }, [overview]);

  const availableTeamOptions = useMemo(() => {
    const merged = [...(allTeams || [])];
    if (
      selectedTeamCache?.id &&
      !merged.some((item) => item?.id === selectedTeamCache.id)
    ) {
      merged.unshift(selectedTeamCache);
    }
    return merged
      .filter((item) => item?.status === 'active' && !joinedTeamIds.has(item.id))
      .map((item) => {
        const memberCap = Number(item.member_cap || 100);
        const memberFull = Number(item.member_count || 0) >= memberCap;
        const cloudNote =
          item.plan_status === 'active'
            ? `云同步 ${item.seat_used}/${item.seat_limit} 席`
            : item.plan_status === 'grace'
              ? `云空间宽限期 (${item.seat_used}/${item.seat_limit} 席)`
              : item.plan_status === 'expired'
                ? `云空间已到期 (${item.seat_used}/${item.seat_limit} 席)`
                : '免费算力团队';
        return {
          value: item.id,
          label: `${item.name} · 成员 ${item.member_count ?? 0}/${memberCap} · ${cloudNote} · 池余额 ${fmtQuota(item.quota)}${memberFull ? ' · 成员已满' : ''}`,
          disabled: memberFull,
        };
      });
  }, [allTeams, selectedTeamCache, joinedTeamIds, fmtQuota]);

  const openAddModal = () => {
    setSelectedTeamCache(null);
    setAddForm({
      teamPublicId: '',
      role: 'member',
      limitMode: 'unlimited',
      spendLimitCNY: '',
      storageLimitGB: '',
      cloudSyncEnabled: false,
    });
    setAddOpen(true);
    loadTeams();
  };

  const handleAddMember = async () => {
    if (!addForm.teamPublicId) {
      showError('请选择要加入的目标团队');
      return;
    }
    if (addForm.limitMode !== 'unlimited') {
      const err = validateCNYInput(addForm.spendLimitCNY, { allowZero: true });
      if (err) {
        showError(err);
        return;
      }
      if (!String(addForm.spendLimitCNY || '').trim()) {
        showError('请输入消费上限金额（元）');
        return;
      }
    }
    const parsedStorage = parseGBInputToBytes(addForm.storageLimitGB, { allowZero: true });
    if (parsedStorage.error) {
      showError(parsedStorage.error);
      return;
    }
    const epoch = sessionEpochRef.current;
    setBusy(true);
    try {
      const payload = {
        user_id: targetUserId,
        role: addForm.role,
        limit_mode: addForm.limitMode,
        storage_limit_bytes: parsedStorage.bytes,
        cloud_sync_enabled: Boolean(addForm.cloudSyncEnabled),
      };
      if (addForm.limitMode !== 'unlimited') {
        payload.spend_limit_cny = String(addForm.spendLimitCNY).trim();
      } else {
        payload.spend_limit_quota = 0;
      }
      const res = await API.post(
        `/api/beeftv/admin/teams/${encodeURIComponent(addForm.teamPublicId)}/members`,
        payload,
        { skipErrorHandler: true },
      );
      if (sessionEpochRef.current !== epoch) return;
      if (res?.data?.success) {
        showSuccess('已将用户加入团队');
        setAddOpen(false);
        await Promise.all([loadOverview(), loadTeams()]);
        onSuccess?.();
      } else {
        showError(res?.data?.message || '加入团队失败');
      }
    } catch (err) {
      if (sessionEpochRef.current !== epoch) return;
      showError(err?.response?.data?.message || err?.message || '加入团队失败');
    } finally {
      setBusy(false);
    }
  };

  const openEditModal = (entry) => {
    const member = entry?.member;
    if (!member || !entry?.team?.id) return;
    setEditTarget(entry);
    setEditForm({
      role: member.role || 'member',
      status: member.status || 'active',
      limitMode: member.limit_mode || 'unlimited',
      spendLimitCNY:
        member.limit_mode === 'unlimited'
          ? ''
          : quotaUnitsToCNYInput(member.spend_limit_quota || 0, quotaPerUnit),
      storageLimitGB: bytesToGBInput(member.storage_limit_bytes || 0),
      cloudSyncEnabled: Boolean(member.cloud_sync_enabled),
    });
  };

  const handleSaveEdit = async () => {
    if (!editTarget?.team?.id) return;
    const isOwner = editTarget?.member?.role === 'owner';
    if (editForm.limitMode !== 'unlimited') {
      const err = validateCNYInput(editForm.spendLimitCNY, { allowZero: true });
      if (err) {
        showError(err);
        return;
      }
      if (!String(editForm.spendLimitCNY || '').trim()) {
        showError('请输入消费上限金额（元）');
        return;
      }
    }
    const parsedStorage = parseGBInputToBytes(editForm.storageLimitGB, { allowZero: true });
    if (parsedStorage.error) {
      showError(parsedStorage.error);
      return;
    }
    const epoch = sessionEpochRef.current;
    setBusy(true);
    try {
      const payload = {
        limit_mode: editForm.limitMode,
        storage_limit_bytes: parsedStorage.bytes,
        cloud_sync_enabled: Boolean(editForm.cloudSyncEnabled),
      };
      if (!isOwner) {
        payload.role = editForm.role;
        payload.status = editForm.status;
      }
      if (editForm.limitMode !== 'unlimited') {
        payload.spend_limit_cny = String(editForm.spendLimitCNY).trim();
      } else {
        payload.spend_limit_quota = 0;
      }
      const res = await API.put(
        `/api/beeftv/admin/teams/${encodeURIComponent(editTarget.team.id)}/members/${targetUserId}`,
        payload,
        { skipErrorHandler: true },
      );
      if (sessionEpochRef.current !== epoch) return;
      if (res?.data?.success) {
        showSuccess('成员归属设置已更新');
        setEditTarget(null);
        await loadOverview();
        onSuccess?.();
      } else {
        showError(res?.data?.message || '保存失败');
      }
    } catch (err) {
      if (sessionEpochRef.current !== epoch) return;
      showError(err?.response?.data?.message || err?.message || '保存失败');
    } finally {
      setBusy(false);
    }
  };

  const handleRemoveMember = async (teamPublicId) => {
    if (!teamPublicId) return;
    const epoch = sessionEpochRef.current;
    setBusy(true);
    try {
      const res = await API.delete(
        `/api/beeftv/admin/teams/${encodeURIComponent(teamPublicId)}/members/${targetUserId}`,
        { skipErrorHandler: true },
      );
      if (sessionEpochRef.current !== epoch) return;
      if (res?.data?.success) {
        showSuccess('已将该用户移出团队');
        await Promise.all([loadOverview(), loadTeams()]);
        onSuccess?.();
      } else {
        showError(res?.data?.message || '移出团队失败');
      }
    } catch (err) {
      if (sessionEpochRef.current !== epoch) return;
      showError(err?.response?.data?.message || err?.message || '移出团队失败');
    } finally {
      setBusy(false);
    }
  };

  const handleGrantMembership = async () => {
    const days = Math.floor(Number(grantForm.durationDays) || 0);
    if (days < 1 || days > 3650) {
      showError('有效天数须在 1 到 3650 天之间');
      return;
    }
    const epoch = sessionEpochRef.current;
    setBusy(true);
    try {
      const payload = {
        user_id: targetUserId,
        plan_code: grantForm.planCode,
        duration_days: days,
        note: String(grantForm.note || '').trim(),
      };
      if (grantForm.planCode === 'studio') {
        payload.owner_type = 'team';
        payload.team_name = String(grantForm.teamName || '').trim();
        payload.extra_seats = Math.max(0, Math.floor(Number(grantForm.extraSeats) || 0));
      } else {
        payload.owner_type = 'user';
      }
      const res = await API.post('/api/beeftv/admin/membership/grant', payload, {
        skipErrorHandler: true,
      });
      if (sessionEpochRef.current !== epoch) return;
      if (res?.data?.success) {
        showSuccess(
          grantForm.planCode === 'studio'
            ? '已为该用户创建 Studio 团队空间'
            : '已为该用户开通/续费 Pro 个人会员',
        );
        setGrantOpen(false);
        await Promise.all([loadOverview(), loadTeams()]);
        onSuccess?.();
      } else {
        showError(res?.data?.message || '开通失败');
      }
    } catch (err) {
      if (sessionEpochRef.current !== epoch) return;
      showError(err?.response?.data?.message || err?.message || '开通失败');
    } finally {
      setBusy(false);
    }
  };

  const handleSaveOverride = async () => {
    const parsed = parseGBInputToBytes(overrideForm.storageGB, { allowZero: true });
    if (parsed.error) {
      showError(parsed.error);
      return;
    }
    const epoch = sessionEpochRef.current;
    setBusy(true);
    try {
      const res = await API.put(
        `/api/beeftv/admin/users/${targetUserId}/cloud-sync-override`,
        {
          custom_storage_limit_bytes: parsed.bytes,
          note: String(overrideForm.note || '').trim(),
        },
        { skipErrorHandler: true },
      );
      if (sessionEpochRef.current !== epoch) return;
      if (res?.data?.success) {
        showSuccess(parsed.bytes > 0 ? '已覆盖个人云空间上限' : '已恢复跟随套餐容量');
        setOverrideOpen(false);
        await loadOverview();
      } else {
        showError(res?.data?.message || '保存失败');
      }
    } catch (err) {
      if (sessionEpochRef.current !== epoch) return;
      showError(err?.response?.data?.message || err?.message || '保存失败');
    } finally {
      setBusy(false);
    }
  };

  const personal = overview?.personal_membership;
  const personalCloud = overview?.cloud_sync;
  const userTeams = overview?.teams || [];

  return (
    <>
      <SideSheet
        title={
          <div className='flex items-center gap-2'>
            <span>{t ? t('BeefTV 团队归属与会员') : 'BeefTV 团队归属与会员'}</span>
            {user?.username && (
              <Tag color='blue' shape='circle' size='small'>
                {user.username} #{user.id}
              </Tag>
            )}
          </div>
        }
        visible={visible}
        onCancel={() => !busy && onCancel?.()}
        maskClosable={!busy}
        closeOnEsc={!busy}
        width={isMobile ? '100%' : 720}
        bodyStyle={{ padding: '16px 24px 32px' }}
      >
        <Spin spinning={loading}>
          {loadError ? (
            <div
              className='rounded-xl py-8 px-4 text-center space-y-3'
              style={{ border: '1px dashed var(--semi-color-border)' }}
            >
              <Text type='danger'>{loadError}</Text>
              <div>
                <Button size='small' theme='outline' onClick={loadOverview}>
                  重试
                </Button>
              </div>
            </div>
          ) : (
          <div className='space-y-5'>
            {/* Section 1: Personal Membership Summary */}
            <div
              className='rounded-xl p-4'
              style={{
                background: 'var(--semi-color-fill-0)',
                border: '1px solid var(--semi-color-border)',
              }}
            >
              <div className='flex flex-wrap items-center justify-between gap-3'>
                <div>
                  <div className='text-xs text-[var(--semi-color-text-2)]'>
                    个人 BeefTV 会员
                  </div>
                  <div className='mt-1 flex items-center gap-2'>
                    <Title heading={5} style={{ margin: 0 }}>
                      {personal?.plan_name || 'Free 免费版'}
                    </Title>
                    {personal?.plan_code !== 'free' &&
                      personal?.status === 'active' && (
                        <Tag color='green' shape='circle' size='small'>
                          生效中
                        </Tag>
                      )}
                    {personal?.plan_code !== 'free' &&
                      personal?.status === 'grace' && (
                        <Tag color='orange' shape='circle' size='small'>
                          宽限期
                        </Tag>
                      )}
                  </div>
                  <div className='mt-1 text-xs text-[var(--semi-color-text-2)]'>
                    云空间 {formatBytes(personalCloud?.storage_used_bytes || 0)} /{' '}
                    {formatBytes(personalCloud?.storage_limit_bytes || personal?.storage_limit_bytes)}
                    {personalCloud?.has_custom_storage_override ? '（超管定制）' : ''} · 本月下载{' '}
                    {formatBytes(personalCloud?.monthly_download_used_bytes || 0)} /{' '}
                    {formatBytes(personalCloud?.monthly_download_limit_bytes || personal?.monthly_download_bytes)} ·{' '}
                    {personal?.current_period_end
                      ? `${formatDateShort(personal.current_period_end)} 到期`
                      : '基础版长期有效'}
                  </div>
                </div>
                <Space>
                  <Button
                    size='small'
                    theme='outline'
                    icon={<IconRefresh />}
                    onClick={() => {
                      loadOverview();
                      loadTeams();
                    }}
                  >
                    刷新
                  </Button>
                  {rootUser && (
                    <Button
                      size='small'
                      theme='outline'
                      onClick={() => {
                        setOverrideForm({
                          storageGB: bytesToGBInput(personalCloud?.custom_storage_limit_bytes || 0),
                          note: personalCloud?.custom_storage_note || '',
                        });
                        setOverrideOpen(true);
                      }}
                    >
                      定制空间
                    </Button>
                  )}
                  {rootUser && (
                    <Button
                      size='small'
                      theme='solid'
                      onClick={() => {
                        setGrantForm({
                          planCode: 'pro',
                          durationDays: 30,
                          teamName: `${user?.display_name || user?.username || '客户'}的团队`,
                          extraSeats: 0,
                          note: '',
                        });
                        setGrantOpen(true);
                      }}
                    >
                      开通会员 / 新建团队
                    </Button>
                  )}
                </Space>
              </div>
            </div>

            {/* Section 2: Team Memberships */}
            <div>
              <div className='mb-3 flex items-center justify-between gap-2'>
                <div>
                  <Title heading={6} style={{ margin: 0 }}>
                    所属团队与成员归属（{userTeams.length}）
                  </Title>
                  <Text type='tertiary' size='small'>
                    可直接将该用户加入或移出任意 Studio 团队，或调整其角色、冻结状态与消费上限。
                  </Text>
                </div>
                <Button
                  type='primary'
                  theme='solid'
                  size='small'
                  icon={<IconPlusCircle />}
                  onClick={openAddModal}
                >
                  加入团队
                </Button>
              </div>

              {userTeams.length === 0 ? (
                <div
                  className='rounded-xl py-8'
                  style={{ border: '1px dashed var(--semi-color-border)' }}
                >
                  <Empty description='该用户暂未归属任何 BeefTV 团队，可点击右上角「加入团队」直接分配。' />
                </div>
              ) : (
                <div className='space-y-3'>
                  {userTeams.map((entry) => {
                    const team = entry.team || {};
                    const member = entry.member || {};
                    const memPlan = entry.membership || {};
                    const isOwner = member.role === 'owner';
                    const canManageTeam = entry.can_manage !== false;
                    return (
                      <div
                        key={team.id}
                        className='rounded-xl p-4'
                        style={{
                          background: 'var(--semi-color-bg-2)',
                          border: '1px solid var(--semi-color-border)',
                        }}
                      >
                        <div className='flex items-start justify-between gap-3'>
                          <div className='min-w-0 flex-1 flex flex-wrap items-center gap-2'>
                            <Text strong>{team.name}</Text>
                            <Tag color='blue' shape='circle' size='small'>
                              {roleLabel(member.role)}
                            </Tag>
                            <Tag
                              color={member.status === 'active' ? 'green' : 'red'}
                              shape='circle'
                              size='small'
                            >
                              {memberStatusLabel(member.status)}
                            </Tag>
                            <Text type='tertiary' size='small'>
                              <code>{team.id}</code>
                            </Text>
                          </div>
                          <div className='shrink-0'>
                            {canManageTeam ? (
                              <Space spacing={6}>
                                <Button
                                  size='small'
                                  theme='outline'
                                  disabled={busy}
                                  onClick={() => openEditModal(entry)}
                                >
                                  调整
                                </Button>
                                {!isOwner && (
                                  <Popconfirm
                                    title={`确定将 ${user?.username || '该用户'} 移出「${team.name}」吗？`}
                                    content='移出后该用户的团队专属密钥将立即失效，并释放 1 个团队席位。'
                                    okType='danger'
                                    onConfirm={() => handleRemoveMember(team.id)}
                                  >
                                    <Button
                                      size='small'
                                      type='danger'
                                      theme='outline'
                                      disabled={busy}
                                    >
                                      移出团队
                                    </Button>
                                  </Popconfirm>
                                )}
                              </Space>
                            ) : (
                              <Tag color='grey' shape='circle' size='small'>
                                高级别团队（仅超管可调）
                              </Tag>
                            )}
                          </div>
                        </div>
                        <div className='mt-2.5 flex flex-wrap gap-x-4 gap-y-1 text-xs text-[var(--semi-color-text-2)]'>
                          {typeof team.quota === 'number' && (
                            <span>团队共享池：{fmtQuota(team.quota)}</span>
                          )}
                          <span>
                            席位：{team.seat_used || 0} / {memPlan.seat_limit || 0}
                          </span>
                          <span>
                            个人限额：{formatMemberLimitSummary(member, fmtQuota)}
                          </span>
                          <span>
                            云空间上限：
                            {Number(member.storage_limit_bytes || 0) > 0
                              ? formatBytes(member.storage_limit_bytes)
                              : '共用团队池'}
                          </span>
                          <span>本月已用：{fmtQuota(member.month_used_quota)}</span>
                          <span>累计已用：{fmtQuota(member.total_used_quota)}</span>
                        </div>
                      </div>
                    );
                  })}
                </div>
              )}
            </div>
          </div>
          )}
        </Spin>
      </SideSheet>

      {/* Modal 1: Add user into an existing team */}
      <Modal
        title={`将 ${user?.username || '用户'} 加入团队`}
        visible={addOpen}
        onCancel={() => !busy && setAddOpen(false)}
        onOk={handleAddMember}
        confirmLoading={busy}
        okText='确认加入'
        width={520}
      >
        <div className='space-y-4'>
          <div>
            <div className='mb-1 text-xs font-medium'>目标团队</div>
            <Select
              filter
              remote
              loading={teamsLoading}
              style={{ width: '100%' }}
              placeholder='搜索团队名称或 ID 并选择'
              value={addForm.teamPublicId || undefined}
              optionList={availableTeamOptions}
              onSearch={handleSearchTeams}
              onChange={(val) => {
                const picked = (allTeams || []).find((item) => item?.id === val);
                if (picked) setSelectedTeamCache(picked);
                setAddForm((prev) => ({ ...prev, teamPublicId: val || '' }));
              }}
              emptyContent={
                teamsError
                  ? `读取团队列表失败：${teamsError}`
                  : '没有可加入的团队（可能均已加入或尚未创建 Studio 团队）'
              }
            />
            {teamsError && (
              <div className='mt-1 text-xs text-[var(--semi-color-danger)]'>
                {teamsError}
              </div>
            )}
          </div>
          <div>
            <div className='mb-1 text-xs font-medium'>团队角色</div>
            <Select
              style={{ width: '100%' }}
              value={addForm.role}
              onChange={(val) => setAddForm((prev) => ({ ...prev, role: val }))}
              optionList={[
                { value: 'member', label: '成员（仅可见自己的限额与用量）' },
                { value: 'admin', label: '管理员（可管理成员限额与邀请码）' },
              ]}
            />
          </div>
          <div>
            <div className='mb-1 text-xs font-medium'>消费限额模式</div>
            <Select
              style={{ width: '100%' }}
              value={addForm.limitMode}
              onChange={(val) =>
                setAddForm((prev) => ({ ...prev, limitMode: val }))
              }
              optionList={[
                { value: 'unlimited', label: '不限额（受团队共享池余额限制）' },
                { value: 'monthly', label: '按月限额（每月 1 日 00:00 重置）' },
                { value: 'total', label: '总额上限（累计不超过设定金额）' },
              ]}
            />
          </div>
          {addForm.limitMode !== 'unlimited' && (
            <div>
              <div className='mb-1 text-xs font-medium'>消费上限（人民币元）</div>
              <Input
                value={addForm.spendLimitCNY}
                placeholder='例如：300'
                onChange={(val) =>
                  setAddForm((prev) => ({ ...prev, spendLimitCNY: val }))
                }
              />
            </div>
          )}
          <div>
            <div className='mb-1 text-xs font-medium'>团队云同步席位</div>
            <Select
              style={{ width: '100%' }}
              value={addForm.cloudSyncEnabled ? 'yes' : 'no'}
              onChange={(val) =>
                setAddForm((prev) => ({ ...prev, cloudSyncEnabled: val === 'yes' }))
              }
              optionList={[
                { value: 'no', label: '暂不分配（仅共享团队算力池）' },
                { value: 'yes', label: '同步分配云同步席位（需目标团队已开通 Studio 且有空余席位）' },
              ]}
            />
          </div>
          <div>
            <div className='mb-1 text-xs font-medium'>团队云空间个人上限（GB，留空表示共用团队池）</div>
            <Input
              value={addForm.storageLimitGB}
              placeholder='例如：50（留空不设单独上限）'
              onChange={(val) =>
                setAddForm((prev) => ({ ...prev, storageLimitGB: val }))
              }
            />
          </div>
        </div>
      </Modal>

      {/* Modal 2: Edit user's role / status / spend limit in a team */}
      <Modal
        title={`成员设置 · ${editTarget?.team?.name || ''}`}
        visible={!!editTarget}
        onCancel={() => !busy && setEditTarget(null)}
        onOk={handleSaveEdit}
        confirmLoading={busy}
        okText='保存修改'
        width={500}
      >
        {editTarget && (
          <div className='space-y-4'>
            {editTarget.member?.role === 'owner' ? (
              <div className='text-xs text-[var(--semi-color-text-2)]'>
                该用户是团队所有者，角色与正常状态不可更改，仅可调整其算力消费上限与团队云空间个人上限。
              </div>
            ) : (
              <>
                <div>
                  <div className='mb-1 text-xs font-medium'>团队角色</div>
                  <Select
                    style={{ width: '100%' }}
                    value={editForm.role}
                    onChange={(val) =>
                      setEditForm((prev) => ({ ...prev, role: val }))
                    }
                    optionList={[
                      { value: 'member', label: '成员' },
                      { value: 'admin', label: '管理员' },
                    ]}
                  />
                </div>
                <div>
                  <div className='mb-1 text-xs font-medium'>成员状态</div>
                  <Select
                    style={{ width: '100%' }}
                    value={editForm.status}
                    onChange={(val) =>
                      setEditForm((prev) => ({ ...prev, status: val }))
                    }
                    optionList={[
                      { value: 'active', label: '正常（允许使用团队池）' },
                      { value: 'frozen', label: '已冻结（立即暂停团队调用与管理权限）' },
                    ]}
                  />
                </div>
              </>
            )}
            <div>
              <div className='mb-1 text-xs font-medium'>消费限额模式</div>
              <Select
                style={{ width: '100%' }}
                value={editForm.limitMode}
                onChange={(val) =>
                  setEditForm((prev) => ({ ...prev, limitMode: val }))
                }
                optionList={[
                  { value: 'unlimited', label: '不限额' },
                  { value: 'monthly', label: '按月限额（每月 1 日重置）' },
                  { value: 'total', label: '总额上限' },
                ]}
              />
            </div>
            {editForm.limitMode !== 'unlimited' && (
              <div>
                <div className='mb-1 text-xs font-medium'>消费上限（人民币元）</div>
                <Input
                  value={editForm.spendLimitCNY}
                  placeholder='例如：300'
                  onChange={(val) =>
                    setEditForm((prev) => ({ ...prev, spendLimitCNY: val }))
                  }
                />
              </div>
            )}
            <div>
              <div className='mb-1 text-xs font-medium'>团队云同步席位</div>
              <Select
                style={{ width: '100%' }}
                value={editForm.cloudSyncEnabled ? 'yes' : 'no'}
                onChange={(val) =>
                  setEditForm((prev) => ({ ...prev, cloudSyncEnabled: val === 'yes' }))
                }
                optionList={[
                  { value: 'yes', label: '已分配云同步席位（需团队 Studio 生效且有空余席位）' },
                  { value: 'no', label: '不分配（仅共享团队算力池）' },
                ]}
              />
            </div>
            <div>
              <div className='mb-1 text-xs font-medium'>团队云空间个人上限（GB，留空或 0 表示共用团队池）</div>
              <Input
                value={editForm.storageLimitGB}
                placeholder='例如：50（留空不设单独上限）'
                onChange={(val) =>
                  setEditForm((prev) => ({ ...prev, storageLimitGB: val }))
                }
              />
            </div>
          </div>
        )}
      </Modal>

      {/* Modal 4: Root personal storage override */}
      <Modal
        title={`定制个人云空间 · ${user?.username || ''}`}
        visible={overrideOpen}
        onCancel={() => !busy && setOverrideOpen(false)}
        onOk={handleSaveOverride}
        confirmLoading={busy}
        okText='保存'
        width={440}
      >
        <div className='space-y-4'>
          <div>
            <div className='mb-1 text-xs font-medium'>个人云空间上限（GB，留空或填 0 恢复跟随会员套餐）</div>
            <Input
              value={overrideForm.storageGB}
              placeholder='例如：200'
              onChange={(val) => setOverrideForm((prev) => ({ ...prev, storageGB: val }))}
            />
          </div>
          <div>
            <div className='mb-1 text-xs font-medium'>备注（可选）</div>
            <Input
              maxLength={200}
              value={overrideForm.note}
              placeholder='例如：VIP 客户扩容'
              onChange={(val) => setOverrideForm((prev) => ({ ...prev, note: val }))}
            />
          </div>
        </div>
      </Modal>

      {/* Modal 3: Root-only manual membership grant / new Studio team */}
      <Modal
        title={`为 ${user?.username || '用户'} 开通会员 / 新建 Studio 团队`}
        visible={grantOpen}
        onCancel={() => !busy && setGrantOpen(false)}
        onOk={handleGrantMembership}
        confirmLoading={busy}
        okText='确认开通'
        width={480}
      >
        <div className='space-y-4'>
          <div>
            <div className='mb-1 text-xs font-medium'>套餐类型</div>
            <Select
              style={{ width: '100%' }}
              value={grantForm.planCode}
              onChange={(val) =>
                setGrantForm((prev) => ({ ...prev, planCode: val }))
              }
              optionList={[
                { value: 'pro', label: 'Pro 个人版（50 GB 云空间）' },
                { value: 'studio', label: 'Studio 团队版（新建团队空间，默认 5 席位）' },
              ]}
            />
          </div>
          {grantForm.planCode === 'studio' && (
            <>
              <div>
                <div className='mb-1 text-xs font-medium'>团队名称</div>
                <Input
                  maxLength={60}
                  value={grantForm.teamName}
                  placeholder='例如：某某影视工作室'
                  onChange={(val) =>
                    setGrantForm((prev) => ({ ...prev, teamName: val }))
                  }
                />
              </div>
              <div>
                <div className='mb-1 text-xs font-medium'>额外席位数（基础含 5 席）</div>
                <InputNumber
                  min={0}
                  max={195}
                  style={{ width: '100%' }}
                  value={grantForm.extraSeats}
                  onChange={(val) =>
                    setGrantForm((prev) => ({
                      ...prev,
                      extraSeats:
                        val === '' || val === null || val === undefined
                          ? ''
                          : Math.max(0, Math.floor(Number(val))),
                    }))
                  }
                />
              </div>
            </>
          )}
          <div>
            <div className='mb-1 text-xs font-medium'>有效天数</div>
            <InputNumber
              min={1}
              max={3650}
              style={{ width: '100%' }}
              value={grantForm.durationDays}
              onChange={(val) =>
                setGrantForm((prev) => ({
                  ...prev,
                  durationDays:
                    val === '' || val === null || val === undefined
                      ? ''
                      : Math.max(1, Math.floor(Number(val))),
                }))
              }
            />
          </div>
          <div>
            <div className='mb-1 text-xs font-medium'>备注（可选）</div>
            <Input
              maxLength={200}
              value={grantForm.note}
              placeholder='例如：对公转账开通 / 内部测试开通'
              onChange={(val) =>
                setGrantForm((prev) => ({ ...prev, note: val }))
              }
            />
          </div>
        </div>
      </Modal>
    </>
  );
};

export default UserBeefTVTeamModal;
