import React, { useCallback, useEffect, useRef, useState } from 'react';
import {
  Button,
  Empty,
  Input,
  InputNumber,
  Modal,
  Pagination,
  Select,
  SideSheet,
  Space,
  Spin,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import { IconRefresh, IconSearch } from '@douyinfe/semi-icons';
import { API, isRoot, showError, showSuccess } from '../../../helpers';
import { useIsMobile } from '../../../hooks/common/useIsMobile';
import {
  bytesToGBInput,
  formatBytes,
  formatDateShort,
  formatMemberLimitSummary,
  formatMemberStorageSummary,
  memberStatusLabel,
  parseGBInputToBytes,
  percentUsed,
  roleLabel,
  validateCNYInput,
} from '../Overseas/membership-team-helpers.mjs';
import { quotaUnitsToCNYInput } from '../Overseas/api-key-list.mjs';

const { Text, Title } = Typography;

function formatCNYQuota(quota, quotaPerUnit = 500000) {
  const unit = Number(quotaPerUnit) > 0 ? Number(quotaPerUnit) : 500000;
  return new Intl.NumberFormat('zh-CN', {
    style: 'currency',
    currency: 'CNY',
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  }).format(Number(quota || 0) / unit);
}

const TEAMS_PAGE_SIZE = 20;

export default function AdminTeamsTab() {
  const rootUser = isRoot();
  const isMobile = useIsMobile();

  const [loading, setLoading] = useState(true);
  const [keyword, setKeyword] = useState('');
  const [page, setPage] = useState(1);
  const [items, setItems] = useState([]);
  const [total, setTotal] = useState(0);
  const [quotaPerUnit, setQuotaPerUnit] = useState(500000);

  // Drawer state
  const [selectedTeamId, setSelectedTeamId] = useState('');
  const [drawerLoading, setDrawerLoading] = useState(false);
  const [detail, setDetail] = useState(null);
  const [busy, setBusy] = useState(false);

  const listSeqRef = useRef(0);
  const detailSeqRef = useRef(0);
  const selectedTeamIdRef = useRef('');

  // Root team settings draft inside drawer
  const [customStorageGB, setCustomStorageGB] = useState('');
  const [teamStatus, setTeamStatus] = useState('active');
  const [extendDays, setExtendDays] = useState(30);

  // Edit member modal inside drawer
  const [editMember, setEditMember] = useState(null);
  const [memberForm, setMemberForm] = useState({
    role: 'member',
    status: 'active',
    limitMode: 'unlimited',
    spendLimitCNY: '',
    storageLimitGB: '',
    cloudSyncEnabled: false,
  });

  const loadTeams = useCallback(async (kw = '', targetPage = 1) => {
    const seq = ++listSeqRef.current;
    setLoading(true);
    try {
      const params = new URLSearchParams({
        p: String(Math.max(1, targetPage)),
        page_size: String(TEAMS_PAGE_SIZE),
      });
      if (kw.trim()) params.set('keyword', kw.trim());
      const res = await API.get(`/api/beeftv/admin/teams?${params.toString()}`, { skipErrorHandler: true });
      if (seq !== listSeqRef.current) return;
      if (res?.data?.success) {
        const d = res.data.data || {};
        setItems(d.items || []);
        setTotal(Number(d.total || 0));
        setPage(Math.max(1, targetPage));
        if (Number(d.quota_per_unit) > 0) setQuotaPerUnit(Number(d.quota_per_unit));
      } else {
        showError(res?.data?.message || '读取团队列表失败');
      }
    } catch (err) {
      if (seq !== listSeqRef.current) return;
      showError(err?.response?.data?.message || err?.message || '读取团队列表失败');
    } finally {
      if (seq === listSeqRef.current) {
        setLoading(false);
      }
    }
  }, []);

  const loadTeamDetail = useCallback(async (teamId) => {
    if (!teamId) return;
    const seq = ++detailSeqRef.current;
    setDrawerLoading(true);
    try {
      const res = await API.get(`/api/beeftv/admin/teams/${encodeURIComponent(teamId)}`, {
        skipErrorHandler: true,
      });
      if (seq !== detailSeqRef.current || selectedTeamIdRef.current !== teamId) return;
      if (res?.data?.success) {
        const d = res.data.data || null;
        if (d?.team?.id && d.team.id !== teamId) return;
        setDetail(d);
        setCustomStorageGB(bytesToGBInput(d?.team?.custom_storage_limit_bytes || 0));
        setTeamStatus(d?.team?.status || 'active');
      } else {
        showError(res?.data?.message || '读取团队详情失败');
      }
    } catch (err) {
      if (seq !== detailSeqRef.current || selectedTeamIdRef.current !== teamId) return;
      showError(err?.response?.data?.message || err?.message || '读取团队详情失败');
    } finally {
      if (seq === detailSeqRef.current) {
        setDrawerLoading(false);
      }
    }
  }, []);

  useEffect(() => {
    loadTeams('', 1);
  }, [loadTeams]);

  const openDrawer = (teamId) => {
    selectedTeamIdRef.current = teamId;
    setSelectedTeamId(teamId);
    setDetail(null);
    setEditMember(null);
    setCustomStorageGB('');
    setTeamStatus('active');
    setExtendDays(30);
    loadTeamDetail(teamId);
  };

  const closeDrawer = () => {
    if (busy) return;
    detailSeqRef.current += 1;
    selectedTeamIdRef.current = '';
    setSelectedTeamId('');
    setDetail(null);
    setEditMember(null);
  };

  const handleSaveTeamSettings = async () => {
    if (!selectedTeamId || detail?.team?.id !== selectedTeamId) return;
    const parsed = parseGBInputToBytes(customStorageGB, { allowZero: true });
    if (parsed.error) {
      showError(parsed.error);
      return;
    }
    setBusy(true);
    try {
      const res = await API.put(
        `/api/beeftv/admin/teams/${encodeURIComponent(selectedTeamId)}`,
        {
          status: teamStatus,
          custom_storage_limit_bytes: parsed.bytes,
        },
        { skipErrorHandler: true },
      );
      if (res?.data?.success) {
        showSuccess('团队空间配置已更新');
        await Promise.all([loadTeamDetail(selectedTeamId), loadTeams(keyword, page)]);
      } else {
        showError(res?.data?.message || '更新团队失败');
      }
    } catch (err) {
      showError(err?.response?.data?.message || err?.message || '更新团队失败');
    } finally {
      setBusy(false);
    }
  };

  const handleExtendStudio = async () => {
    if (!selectedTeamId || detail?.team?.id !== selectedTeamId) return;
    const days = Math.floor(Number(extendDays) || 0);
    if (days < 1 || days > 3650) {
      showError('续期天数须在 1 到 3650 天之间');
      return;
    }
    setBusy(true);
    try {
      const res = await API.post(
        '/api/beeftv/admin/membership/grant',
        {
          owner_type: 'team',
          team_public_id: selectedTeamId,
          plan_code: 'studio',
          duration_days: days,
          extra_seats: Number(detail?.membership?.extra_seats || 0),
          note: `后台延期 ${days} 天`,
        },
        { skipErrorHandler: true },
      );
      if (res?.data?.success) {
        showSuccess(`已为该团队延长 Studio 有效期 ${days} 天`);
        await Promise.all([loadTeamDetail(selectedTeamId), loadTeams(keyword, page)]);
      } else {
        showError(res?.data?.message || '延期失败');
      }
    } catch (err) {
      showError(err?.response?.data?.message || err?.message || '延期失败');
    } finally {
      setBusy(false);
    }
  };

  const openEditMember = (m) => {
    if (!detail || detail?.team?.id !== selectedTeamId) return;
    setEditMember(m);
    setMemberForm({
      role: m.role || 'member',
      status: m.status || 'active',
      limitMode: m.limit_mode || 'unlimited',
      spendLimitCNY:
        m.limit_mode === 'unlimited'
          ? ''
          : quotaUnitsToCNYInput(m.spend_limit_quota || 0, quotaPerUnit),
      storageLimitGB: bytesToGBInput(m.storage_limit_bytes || 0),
      cloudSyncEnabled: Boolean(m.cloud_sync_enabled),
    });
  };

  const handleSaveMember = async () => {
    if (!editMember || !selectedTeamId || detail?.team?.id !== selectedTeamId) return;
    if (memberForm.limitMode !== 'unlimited') {
      const err = validateCNYInput(memberForm.spendLimitCNY, { allowZero: true });
      if (err) {
        showError(err);
        return;
      }
      if (!String(memberForm.spendLimitCNY || '').trim()) {
        showError('请输入消费上限（元）');
        return;
      }
    }
    const parsedStorage = parseGBInputToBytes(memberForm.storageLimitGB, { allowZero: true });
    if (parsedStorage.error) {
      showError(parsedStorage.error);
      return;
    }
    setBusy(true);
    try {
      const payload = {
        limit_mode: memberForm.limitMode,
        storage_limit_bytes: parsedStorage.bytes,
        cloud_sync_enabled: Boolean(memberForm.cloudSyncEnabled),
      };
      if (editMember.role !== 'owner') {
        payload.role = memberForm.role;
        payload.status = memberForm.status;
      }
      if (memberForm.limitMode !== 'unlimited') {
        payload.spend_limit_cny = String(memberForm.spendLimitCNY).trim();
      } else {
        payload.spend_limit_quota = 0;
      }
      const res = await API.put(
        `/api/beeftv/admin/teams/${encodeURIComponent(selectedTeamId)}/members/${editMember.user_id}`,
        payload,
        { skipErrorHandler: true },
      );
      if (res?.data?.success) {
        showSuccess('成员限额与存储上限已保存');
        setEditMember(null);
        await loadTeamDetail(selectedTeamId);
      } else {
        showError(res?.data?.message || '保存成员失败');
      }
    } catch (err) {
      showError(err?.response?.data?.message || err?.message || '保存成员失败');
    } finally {
      setBusy(false);
    }
  };

  const fmtQuota = (q) => formatCNYQuota(q, quotaPerUnit);

  return (
    <div className='btv-admin-card'>
      <div className='btv-admin-toolbar'>
        <div style={{ display: 'flex', alignItems: 'center', gap: 8, flex: '1 1 260px', maxWidth: 420 }}>
          <Input
            prefix={<IconSearch />}
            placeholder='搜索团队名称或团队 ID'
            value={keyword}
            onChange={(v) => setKeyword(v)}
            onEnterPress={() => loadTeams(keyword, 1)}
            showClear
          />
          <Button theme='outline' onClick={() => loadTeams(keyword, 1)}>
            搜索
          </Button>
        </div>
        <Space>
          <Text type='tertiary' size='small'>
            共 {total} 个团队
          </Text>
          <Button size='small' theme='outline' icon={<IconRefresh />} onClick={() => loadTeams(keyword, page)}>
            刷新
          </Button>
        </Space>
      </div>

      <Spin spinning={loading}>
        {items.length === 0 ? (
          <div style={{ padding: '32px 0' }}>
            <Empty description='暂无 Studio 团队空间，可在「用户管理」中为客户开通或由用户在控制台自助购买。' />
          </div>
        ) : (
          <div className='btv-admin-table-wrap'>
            <table className='btv-admin-table'>
              <thead>
                <tr>
                  <th>团队名称 / ID</th>
                  <th>负责人</th>
                  <th>成员 / 云同步席位</th>
                  <th>共享算力池</th>
                  <th>云空间占用 / 上限</th>
                  <th>本月下载流量</th>
                  <th>套餐与到期</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {items.map((t) => {
                  const stPct = percentUsed(t.storage_used_bytes, t.storage_limit_bytes);
                  const dlPct = percentUsed(
                    t.monthly_download_used_bytes,
                    t.monthly_download_limit_bytes,
                  );
                  return (
                    <tr key={t.id}>
                      <td>
                        <div style={{ fontWeight: 600 }}>{t.name}</div>
                        <div style={{ fontSize: 12, color: 'var(--global-soft, var(--semi-color-text-2))' }}>
                          <code>{t.id}</code>
                          {t.status !== 'active' && (
                            <Tag color='red' size='small' style={{ marginLeft: 6 }}>
                              已停用
                            </Tag>
                          )}
                        </div>
                      </td>
                      <td>
                        <div>{t.owner_username || `#${t.owner_user_id}`}</div>
                        <div style={{ fontSize: 12, color: 'var(--global-soft, var(--semi-color-text-2))' }}>
                          {t.owner_email || `ID #${t.owner_user_id}`}
                        </div>
                      </td>
                      <td className='tabular-nums'>
                        <div>{t.member_count ?? 0} / {t.member_cap || 100} 人</div>
                        <div style={{ fontSize: 11.5, color: 'var(--global-soft, var(--semi-color-text-2))' }}>
                          {t.plan_status === 'none'
                            ? '未开通云空间'
                            : `云同步 ${t.seat_used} / ${t.seat_limit} 席`}
                        </div>
                      </td>
                      <td className='tabular-nums'>
                        <div style={{ fontWeight: 500 }}>{fmtQuota(t.quota)}</div>
                        <div style={{ fontSize: 11.5, color: 'var(--global-soft, var(--semi-color-text-2))' }}>
                          已耗 {fmtQuota(t.used_quota)}
                        </div>
                      </td>
                      <td className='tabular-nums'>
                        <div>
                          {formatBytes(t.storage_used_bytes)} / {formatBytes(t.storage_limit_bytes)}
                          {t.custom_storage_limit_bytes > 0 && (
                            <Tag color='blue' size='small' style={{ marginLeft: 6 }}>
                              定制
                            </Tag>
                          )}
                        </div>
                        <div className='btv-admin-mini-bar'>
                          <span style={{ width: `${stPct}%` }} />
                        </div>
                        <div style={{ fontSize: 11.5, color: 'var(--global-soft, var(--semi-color-text-2))', marginTop: 2 }}>
                          {t.canvas_count || 0} 个画布
                        </div>
                      </td>
                      <td className='tabular-nums'>
                        <div>
                          {formatBytes(t.monthly_download_used_bytes)} / {formatBytes(t.monthly_download_limit_bytes)}
                        </div>
                        <div className='btv-admin-mini-bar'>
                          <span style={{ width: `${dlPct}%` }} />
                        </div>
                      </td>
                      <td>
                        <Tag
                          color={
                            t.plan_status === 'active'
                              ? 'green'
                              : t.plan_status === 'grace'
                                ? 'orange'
                                : 'grey'
                          }
                          shape='circle'
                          size='small'
                        >
                          {t.plan_status === 'active'
                            ? 'Studio 生效'
                            : t.plan_status === 'grace'
                              ? '宽限期'
                              : t.plan_status === 'none'
                                ? '免费团队'
                                : '已到期'}
                        </Tag>
                        <div style={{ fontSize: 12, color: 'var(--global-soft, var(--semi-color-text-2))', marginTop: 4 }}>
                          {t.current_period_end ? formatDateShort(t.current_period_end) : '—'}
                        </div>
                      </td>
                      <td>
                        <Button size='small' theme='outline' onClick={() => openDrawer(t.id)}>
                          管理
                        </Button>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
            {total > TEAMS_PAGE_SIZE && (
              <div style={{ display: 'flex', justifyContent: 'flex-end', marginTop: 14 }}>
                <Pagination
                  total={total}
                  pageSize={TEAMS_PAGE_SIZE}
                  currentPage={page}
                  onPageChange={(nextPage) => loadTeams(keyword, nextPage)}
                />
              </div>
            )}
          </div>
        )}
      </Spin>

      {/* Team Detail & Controls SideSheet */}
      <SideSheet
        title={
          <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            <span>团队空间管理</span>
            {detail?.team?.name && <Tag color='blue'>{detail.team.name}</Tag>}
          </div>
        }
        visible={!!selectedTeamId}
        onCancel={closeDrawer}
        width={isMobile ? '100%' : 740}
        bodyStyle={{ padding: '16px 24px 36px' }}
      >
        <Spin spinning={drawerLoading}>
          {detail && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }}>
              {/* Quick metrics */}
              <div className='btv-admin-field-grid'>
                <div className='btv-admin-card' style={{ padding: 14 }}>
                  <div className='btv-admin-kpi-label'>共享算力池</div>
                  <div style={{ fontSize: 20, fontWeight: 600, marginTop: 4 }} className='tabular-nums'>
                    {fmtQuota(detail.team?.quota)}
                  </div>
                  <Text size='small' type='tertiary'>
                    成员 {detail.team?.member_count ?? (detail.members || []).length} 人 · 云同步席位 {detail.team?.seat_used || 0} / {detail.membership?.seat_limit || 0} ·{' '}
                    {detail.membership?.current_period_end
                      ? `${formatDateShort(detail.membership.current_period_end)} 到期`
                      : '免费算力团队'}
                  </Text>
                </div>
                <div className='btv-admin-card' style={{ padding: 14 }}>
                  <div className='btv-admin-kpi-label'>云空间与本月下载</div>
                  <div style={{ fontSize: 16, fontWeight: 600, marginTop: 4 }} className='tabular-nums'>
                    {formatBytes(detail.cloud_sync?.storage_used_bytes)} /{' '}
                    {formatBytes(detail.cloud_sync?.storage_limit_bytes)}
                  </div>
                  <Text size='small' type='tertiary'>
                    {detail.cloud_sync?.canvas_count || 0} 画布 · 本月下载{' '}
                    {formatBytes(detail.cloud_sync?.monthly_download_used_bytes)} /{' '}
                    {formatBytes(detail.cloud_sync?.monthly_download_limit_bytes)}
                  </Text>
                </div>
              </div>

              {/* Root-only storage override, status, and Studio extension */}
              {rootUser && (
                <div className='btv-admin-card' style={{ padding: 16 }}>
                  <Title heading={6} style={{ margin: '0 0 12px' }}>
                    超管容量覆盖与有效期
                  </Title>
                  <div className='btv-admin-field-grid'>
                    <div className='btv-admin-field'>
                      <label>定制云空间上限（GB，留空或 0 跟随套餐）</label>
                      <Input
                        value={customStorageGB}
                        placeholder='例如：500（留空恢复 200 GB）'
                        onChange={(v) => setCustomStorageGB(v)}
                      />
                    </div>
                    <div className='btv-admin-field'>
                      <label>团队状态</label>
                      <Select
                        style={{ width: '100%' }}
                        value={teamStatus}
                        onChange={(v) => setTeamStatus(v)}
                        optionList={[
                          { value: 'active', label: '正常启用' },
                          { value: 'disabled', label: '停用（暂停团队调用与空间访问）' },
                        ]}
                      />
                    </div>
                  </div>
                  <div style={{ marginTop: 12, display: 'flex', justifyContent: 'space-between', flexWrap: 'wrap', gap: 10 }}>
                    <Button theme='solid' size='small' loading={busy} onClick={handleSaveTeamSettings}>
                      保存空间与状态
                    </Button>
                    <Space>
                      <InputNumber
                        size='small'
                        min={1}
                        max={3650}
                        style={{ width: 100 }}
                        value={extendDays}
                        onChange={(v) => setExtendDays(v)}
                        suffix='天'
                      />
                      <Button size='small' theme='outline' loading={busy} onClick={handleExtendStudio}>
                        延长 Studio 有效期
                      </Button>
                    </Space>
                  </div>
                </div>
              )}

              {/* Members table */}
              <div>
                <Title heading={6} style={{ margin: '0 0 10px' }}>
                  团队成员（{(detail.members || []).length}）
                </Title>
                <div className='btv-admin-table-wrap'>
                  <table className='btv-admin-table'>
                    <thead>
                      <tr>
                        <th>成员</th>
                        <th>角色 / 状态</th>
                        <th>算力限额</th>
                        <th>云同步席位 / 存储</th>
                        <th>操作</th>
                      </tr>
                    </thead>
                    <tbody>
                      {(detail.members || []).map((m) => (
                        <tr key={m.user_id}>
                          <td>
                            <div style={{ fontWeight: 500 }}>
                              {m.display_name || m.username || `#${m.user_id}`}
                            </div>
                            <div style={{ fontSize: 12, color: 'var(--global-soft, var(--semi-color-text-2))' }}>
                              #{m.user_id} · {m.email || m.username}
                            </div>
                          </td>
                          <td>
                            <Space spacing={4}>
                              <Tag size='small' color={m.role === 'owner' ? 'blue' : 'grey'}>
                                {roleLabel(m.role)}
                              </Tag>
                              <Tag size='small' color={m.status === 'active' ? 'green' : 'red'}>
                                {memberStatusLabel(m.status)}
                              </Tag>
                            </Space>
                          </td>
                          <td>{formatMemberLimitSummary(m, fmtQuota)}</td>
                          <td className='tabular-nums'>
                            <div>
                              <Tag size='small' color={m.cloud_sync_enabled ? 'green' : 'grey'}>
                                {m.cloud_sync_enabled ? '已分配席位' : '未分配'}
                              </Tag>
                            </div>
                            <div style={{ fontSize: 11.5, color: 'var(--global-soft, var(--semi-color-text-2))', marginTop: 2 }}>
                              {formatMemberStorageSummary(m)}
                            </div>
                          </td>
                          <td>
                            <Button size='small' theme='outline' onClick={() => openEditMember(m)}>
                              调整
                            </Button>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              </div>
            </div>
          )}
        </Spin>
      </SideSheet>

      {/* Edit Member Modal */}
      <Modal
        title={`调整成员 · ${editMember?.display_name || editMember?.username || ''}`}
        visible={!!editMember}
        onCancel={() => !busy && setEditMember(null)}
        onOk={handleSaveMember}
        confirmLoading={busy}
        okText='保存'
        width={480}
      >
        {editMember && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
            {editMember.role !== 'owner' && (
              <div className='btv-admin-field-grid'>
                <div className='btv-admin-field'>
                  <label>角色</label>
                  <Select
                    style={{ width: '100%' }}
                    value={memberForm.role}
                    onChange={(v) => setMemberForm((prev) => ({ ...prev, role: v }))}
                    optionList={[
                      { value: 'member', label: '成员' },
                      { value: 'admin', label: '管理员' },
                    ]}
                  />
                </div>
                <div className='btv-admin-field'>
                  <label>状态</label>
                  <Select
                    style={{ width: '100%' }}
                    value={memberForm.status}
                    onChange={(v) => setMemberForm((prev) => ({ ...prev, status: v }))}
                    optionList={[
                      { value: 'active', label: '正常' },
                      { value: 'frozen', label: '冻结' },
                    ]}
                  />
                </div>
              </div>
            )}
            <div className='btv-admin-field'>
              <label>算力消费限额模式</label>
              <Select
                style={{ width: '100%' }}
                value={memberForm.limitMode}
                onChange={(v) => setMemberForm((prev) => ({ ...prev, limitMode: v }))}
                optionList={[
                  { value: 'unlimited', label: '不限额' },
                  { value: 'monthly', label: '按月限额' },
                  { value: 'total', label: '总额上限' },
                ]}
              />
            </div>
            {memberForm.limitMode !== 'unlimited' && (
              <div className='btv-admin-field'>
                <label>消费上限（人民币元）</label>
                <Input
                  value={memberForm.spendLimitCNY}
                  placeholder='例如：300'
                  onChange={(v) => setMemberForm((prev) => ({ ...prev, spendLimitCNY: v }))}
                />
              </div>
            )}
            <div className='btv-admin-field'>
              <label>团队云同步席位</label>
              <Select
                style={{ width: '100%' }}
                value={memberForm.cloudSyncEnabled ? 'yes' : 'no'}
                onChange={(v) => setMemberForm((prev) => ({ ...prev, cloudSyncEnabled: v === 'yes' }))}
                optionList={[
                  { value: 'yes', label: '已分配云同步席位（需团队 Studio 生效且有空余席位）' },
                  { value: 'no', label: '不分配（仅使用团队共享算力池）' },
                ]}
              />
            </div>
            <div className='btv-admin-field'>
              <label>团队云空间个人上限（GB，留空或 0 表示共用团队池）</label>
              <Input
                value={memberForm.storageLimitGB}
                placeholder='例如：50（留空不设单独上限）'
                onChange={(v) => setMemberForm((prev) => ({ ...prev, storageLimitGB: v }))}
              />
            </div>
          </div>
        )}
      </Modal>
    </div>
  );
}
