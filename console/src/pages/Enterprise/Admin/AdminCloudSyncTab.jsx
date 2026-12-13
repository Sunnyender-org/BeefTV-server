import React, { useCallback, useEffect, useRef, useState } from 'react';
import {
  Button,
  Empty,
  InputNumber,
  Popconfirm,
  Select,
  Spin,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import { IconDelete, IconRefresh } from '@douyinfe/semi-icons';
import { API, isRoot, showError, showSuccess } from '../../../helpers';
import { formatBytes, percentUsed } from '../Overseas/membership-team-helpers.mjs';

const { Text } = Typography;

export default function AdminCloudSyncTab() {
  const rootUser = isRoot();
  const [loading, setLoading] = useState(true);
  const [overview, setOverview] = useState(null);
  const [saving, setSaving] = useState(false);
  const [gcBusy, setGcBusy] = useState(false);
  const [lastGCResult, setLastGCResult] = useState(null);

  // Form draft
  const [accessMode, setAccessMode] = useState('open');
  const [allowUsers, setAllowUsers] = useState([]);
  const [trashDays, setTrashDays] = useState(1);
  const [maxBlobMB, setMaxBlobMB] = useState(500);
  const [maxCanvases, setMaxCanvases] = useState(200);

  // User search for allowlist picker
  const [userOptions, setUserOptions] = useState([]);
  const [searchingUsers, setSearchingUsers] = useState(false);
  const searchTimerRef = useRef(null);

  const applyOverview = (data) => {
    setOverview(data);
    const cfg = data?.config || {};
    setAccessMode(cfg.access_mode || 'open');
    setAllowUsers(cfg.allowlist_users || []);
    setTrashDays(Number(cfg.trash_retention_days || 1));
    setMaxBlobMB(Number(cfg.max_blob_mb || 500));
    setMaxCanvases(Number(cfg.max_canvases_per_user || 200));
  };

  const loadOverview = useCallback(async () => {
    setLoading(true);
    try {
      const res = await API.get('/api/beeftv/admin/cloud-sync/overview', {
        skipErrorHandler: true,
      });
      if (res?.data?.success) {
        applyOverview(res.data.data || null);
      } else {
        showError(res?.data?.message || '读取云同步监控失败');
      }
    } catch (err) {
      showError(err?.response?.data?.message || err?.message || '读取云同步监控失败');
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    loadOverview();
    return () => {
      if (searchTimerRef.current) clearTimeout(searchTimerRef.current);
    };
  }, [loadOverview]);

  const handleSearchUsers = (kw) => {
    if (searchTimerRef.current) clearTimeout(searchTimerRef.current);
    const trimmed = String(kw || '').trim();
    if (!trimmed) {
      setUserOptions([]);
      return;
    }
    searchTimerRef.current = setTimeout(async () => {
      setSearchingUsers(true);
      try {
        const res = await API.get(
          `/api/user/search?keyword=${encodeURIComponent(trimmed)}&p=1&page_size=20`,
          { skipErrorHandler: true },
        );
        const list = res?.data?.data?.items || res?.data?.data || [];
        if (Array.isArray(list)) {
          setUserOptions(
            list.map((u) => ({
              value: u.id,
              label: `${u.display_name || u.username} (#${u.id}${u.email ? ` · ${u.email}` : ''})`,
              user: {
                user_id: u.id,
                username: u.username,
                display_name: u.display_name,
                email: u.email,
              },
            })),
          );
        }
      } catch {
        // Ignore transient search errors
      } finally {
        setSearchingUsers(false);
      }
    }, 240);
  };

  const handleAddAllowUser = (val) => {
    const picked = userOptions.find((o) => o.value === val)?.user;
    if (!picked) return;
    setAllowUsers((prev) =>
      prev.some((u) => u.user_id === picked.user_id) ? prev : [...prev, picked],
    );
  };

  const handleRemoveAllowUser = (uid) => {
    setAllowUsers((prev) => prev.filter((u) => u.user_id !== uid));
  };

  const handleSaveConfig = async () => {
    setSaving(true);
    try {
      const res = await API.put(
        '/api/beeftv/admin/cloud-sync/config',
        {
          access_mode: accessMode,
          allowlist_user_ids: allowUsers.map((u) => u.user_id),
          trash_retention_days: Math.max(1, Math.min(30, Math.round(Number(trashDays) || 1))),
          max_blob_mb: Math.max(10, Math.min(2048, Math.round(Number(maxBlobMB) || 500))),
          max_canvases_per_user: Math.max(10, Math.min(5000, Math.round(Number(maxCanvases) || 200))),
        },
        { skipErrorHandler: true },
      );
      if (res?.data?.success) {
        applyOverview(res.data.data || null);
        showSuccess('云同步运行配置已保存并实时生效');
      } else {
        showError(res?.data?.message || '保存配置失败');
      }
    } catch (err) {
      showError(err?.response?.data?.message || err?.message || '保存配置失败');
    } finally {
      setSaving(false);
    }
  };

  const handleRunGC = async () => {
    setGcBusy(true);
    try {
      const res = await API.post('/api/beeftv/admin/cloud-sync/gc', {}, { skipErrorHandler: true });
      if (res?.data?.success) {
        const d = res.data.data || {};
        setLastGCResult(d);
        showSuccess(
          `清理完成：回收 ${d.purged_trash_canvases || 0} 个过期画布，删除 ${d.deleted_cos_blobs || 0} 个对象，释放 ${formatBytes(d.freed_bytes || 0)}`,
        );
        await loadOverview();
      } else {
        showError(res?.data?.message || '执行回收站清理失败');
      }
    } catch (err) {
      showError(err?.response?.data?.message || err?.message || '执行回收站清理失败');
    } finally {
      setGcBusy(false);
    }
  };

  const consumers = overview?.top_consumers || [];
  const storageConfigured = overview?.config?.storage_configured !== false;

  return (
    <Spin spinning={loading}>
      {/* KPI Row */}
      <div className='btv-admin-kpi-grid'>
        <div className='btv-admin-kpi'>
          <span className='btv-admin-kpi-label'>全站云存储占用</span>
          <strong className='btv-admin-kpi-value'>
            {formatBytes(overview?.total_storage_bytes || 0)}
          </strong>
          <span className='btv-admin-kpi-sub'>
            共 {Number(overview?.total_blob_count || 0).toLocaleString('zh-CN')} 个素材对象
          </span>
        </div>
        <div className='btv-admin-kpi'>
          <span className='btv-admin-kpi-label'>活跃云端画布</span>
          <strong className='btv-admin-kpi-value'>
            {Number(overview?.active_canvas_count || 0).toLocaleString('zh-CN')}
          </strong>
          <span className='btv-admin-kpi-sub'>
            覆盖 {Number(overview?.active_space_count || 0)} 个活跃空间
          </span>
        </div>
        <div className='btv-admin-kpi'>
          <span className='btv-admin-kpi-label'>回收站待清理画布</span>
          <strong className='btv-admin-kpi-value'>
            {Number(overview?.trash_canvas_count || 0).toLocaleString('zh-CN')}
          </strong>
          <span className='btv-admin-kpi-sub'>保留 {trashDays} 天后自动清理</span>
        </div>
        <div className='btv-admin-kpi'>
          <span className='btv-admin-kpi-label'>
            本月全站下载流量（{overview?.usage_month || '本月'}）
          </span>
          <strong className='btv-admin-kpi-value'>
            {formatBytes(overview?.monthly_download_bytes || 0)}
          </strong>
          <span className='btv-admin-kpi-sub'>
            {storageConfigured ? 'COS 对象存储已连接' : 'COS 对象存储未配置'}
          </span>
        </div>
      </div>

      {/* Main 2-column split */}
      <div className='btv-admin-sync-grid'>
        {/* Left: Live Runtime Config + GC Trigger */}
        <section className='btv-admin-card'>
          <h2 className='btv-admin-section-title'>运行开关与限额配置</h2>
          <p className='btv-admin-section-desc'>
            直接写入配置中心，全节点实时生效，无需重启服务。
          </p>

          <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
            <div className='btv-admin-field'>
              <label>开放范围</label>
              <div className='btv-admin-segmented' role='radiogroup' aria-label='云同步开放模式'>
                {[
                  { key: 'open', label: '全量开放' },
                  { key: 'allowlist', label: '仅白名单内测' },
                  { key: 'disabled', label: '暂停服务' },
                ].map((opt) => (
                  <button
                    key={opt.key}
                    type='button'
                    disabled={!rootUser}
                    className={accessMode === opt.key ? 'is-selected' : ''}
                    onClick={() => setAccessMode(opt.key)}
                  >
                    {opt.label}
                  </button>
                ))}
              </div>
            </div>

            {accessMode === 'allowlist' && (
              <div className='btv-admin-field'>
                <label>内测白名单用户（已选 {allowUsers.length} 人）</label>
                {rootUser && (
                  <Select
                    filter
                    remote
                    loading={searchingUsers}
                    style={{ width: '100%' }}
                    placeholder='搜索用户名或邮箱添加至白名单'
                    value={null}
                    optionList={userOptions}
                    onSearch={handleSearchUsers}
                    onChange={handleAddAllowUser}
                    emptyContent='输入关键词搜索用户'
                  />
                )}
                <div className='btv-admin-allowlist-tags'>
                  {allowUsers.length === 0 ? (
                    <Text type='tertiary' size='small'>
                      当前白名单为空（没有任何账号可使用云同步）
                    </Text>
                  ) : (
                    allowUsers.map((u) => (
                      <Tag
                        key={u.user_id}
                        closable={rootUser}
                        color='blue'
                        onClose={() => handleRemoveAllowUser(u.user_id)}
                      >
                        {u.display_name || u.username || `用户`} #{u.user_id}
                      </Tag>
                    ))
                  )}
                </div>
              </div>
            )}

            <div className='btv-admin-field-grid'>
              <div className='btv-admin-field'>
                <label>回收站保留（1–30 天）</label>
                <InputNumber
                  min={1}
                  max={30}
                  style={{ width: '100%' }}
                  value={trashDays}
                  disabled={!rootUser}
                  onChange={(v) => setTrashDays(v)}
                />
              </div>
              <div className='btv-admin-field'>
                <label>单素材体积上限（MB）</label>
                <InputNumber
                  min={10}
                  max={2048}
                  style={{ width: '100%' }}
                  value={maxBlobMB}
                  disabled={!rootUser}
                  onChange={(v) => setMaxBlobMB(v)}
                />
              </div>
            </div>

            <div className='btv-admin-field'>
              <label>单空间画布数量上限（个人空间；团队空间自动 ×5）</label>
              <InputNumber
                min={10}
                max={5000}
                style={{ width: '100%' }}
                value={maxCanvases}
                disabled={!rootUser}
                onChange={(v) => setMaxCanvases(v)}
              />
            </div>

            {rootUser && (
              <div
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  justifyContent: 'space-between',
                  gap: 10,
                  flexWrap: 'wrap',
                  paddingTop: 12,
                  borderTop: '1px solid var(--global-line, var(--semi-color-border))',
                }}
              >
                <Button theme='solid' type='primary' loading={saving} onClick={handleSaveConfig}>
                  保存配置
                </Button>
                <Popconfirm
                  title='立即执行全站回收站与孤儿素材清理？'
                  content='仅清理超过保留天数的回收站画布与超过 1 小时未确认的临时上传对象，不影响任何有效画布。'
                  onConfirm={handleRunGC}
                >
                  <Button theme='outline' icon={<IconDelete />} loading={gcBusy}>
                    立即清理过期回收站
                  </Button>
                </Popconfirm>
              </div>
            )}

            {lastGCResult && (
              <div
                style={{
                  padding: '8px 12px',
                  borderRadius: 8,
                  fontSize: 12,
                  background: 'var(--global-surface, var(--semi-color-fill-0))',
                  color: 'var(--global-soft, var(--semi-color-text-2))',
                }}
              >
                最近清理结果：过期临时上传 {lastGCResult.expired_pending_claimed || 0} 条 · 回收画布{' '}
                {lastGCResult.purged_trash_canvases || 0} 个 · 删除 COS 对象{' '}
                {lastGCResult.deleted_cos_blobs || 0} 个 · 释放{' '}
                {formatBytes(lastGCResult.freed_bytes || 0)}
              </div>
            )}
          </div>
        </section>

        {/* Right: Top Storage Consumers */}
        <section className='btv-admin-card'>
          <div className='btv-admin-toolbar'>
            <div>
              <h2 className='btv-admin-section-title' style={{ marginBottom: 2 }}>
                存储占用排行（Top 20）
              </h2>
              <Text type='tertiary' size='small'>
                按实际占用空间倒序展示个人空间与 Studio 团队空间
              </Text>
            </div>
            <Button size='small' theme='outline' icon={<IconRefresh />} onClick={loadOverview}>
              刷新
            </Button>
          </div>

          {consumers.length === 0 ? (
            <div style={{ padding: '28px 0' }}>
              <Empty description='暂无云端存储占用记录' />
            </div>
          ) : (
            <div className='btv-admin-table-wrap'>
              <table className='btv-admin-table'>
                <thead>
                  <tr>
                    <th>空间</th>
                    <th>套餐</th>
                    <th>存储占用 / 上限</th>
                    <th>本月下载</th>
                    <th>画布</th>
                  </tr>
                </thead>
                <tbody>
                  {consumers.map((c, idx) => {
                    const pct = percentUsed(c.used_bytes, c.quota_bytes);
                    return (
                      <tr key={`${c.space_type}-${c.team_id || c.user_id || idx}`}>
                        <td>
                          <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
                            <Tag size='small' color={c.space_type === 'team' ? 'blue' : 'grey'}>
                              {c.space_type === 'team' ? '团队' : '个人'}
                            </Tag>
                            <span style={{ fontWeight: 500 }}>{c.label}</span>
                          </div>
                          <div style={{ fontSize: 11.5, color: 'var(--global-soft, var(--semi-color-text-2))', marginTop: 2 }}>
                            {c.sub_label}
                          </div>
                        </td>
                        <td>
                          <Tag size='small' shape='circle'>
                            {String(c.plan_code || 'free').toUpperCase()}
                          </Tag>
                        </td>
                        <td className='tabular-nums'>
                          <div>
                            {formatBytes(c.used_bytes)} / {formatBytes(c.quota_bytes)}
                          </div>
                          <div className='btv-admin-mini-bar'>
                            <span style={{ width: `${pct}%` }} />
                          </div>
                        </td>
                        <td className='tabular-nums'>
                          {formatBytes(c.monthly_download_used_bytes)} /{' '}
                          {formatBytes(c.monthly_download_limit_bytes)}
                        </td>
                        <td className='tabular-nums'>{c.canvas_count}</td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
        </section>
      </div>
    </Spin>
  );
}
