import React, { useCallback, useEffect, useState } from 'react';
import { Button, Input, InputNumber, Spin, Switch, Tag, Typography } from '@douyinfe/semi-ui';
import { API, isRoot, showError, showSuccess } from '../../../helpers';
import { formatBytes } from '../Overseas/membership-team-helpers.mjs';

const { Text } = Typography;

const GB = 1024 ** 3;

function planToDraft(p) {
  return {
    name: p.name || '',
    description: p.description || '',
    monthlyYuan: Number((Number(p.monthly_price_fen || 0) / 100).toFixed(2)),
    yearlyYuan: Number((Number(p.yearly_price_fen || 0) / 100).toFixed(2)),
    extraSeatMonthlyYuan: Number((Number(p.extra_seat_monthly_fen || 0) / 100).toFixed(2)),
    extraSeatYearlyYuan: Number((Number(p.extra_seat_yearly_fen || 0) / 100).toFixed(2)),
    storageGB: Math.max(0, Math.round(Number(p.storage_limit_bytes || 0) / GB)),
    monthlyDownloadGB: Math.max(0, Math.round(Number(p.monthly_download_bytes || 0) / GB)),
    versionHistoryDays: Number(p.version_history_days || 7),
    includedSeats: Number(p.included_seats || 1),
    maxSeats: Number(p.max_seats || 1),
    webAccessEnabled: Boolean(p.web_access_enabled),
    monthlyCloudExportMinutes: Math.max(0, Number(p.monthly_cloud_export_minutes || 0)),
    enabled: Boolean(p.enabled),
  };
}

export default function AdminPlansTab() {
  const rootUser = isRoot();
  const [loading, setLoading] = useState(true);
  const [plans, setPlans] = useState([]);
  const [drafts, setDrafts] = useState({});
  const [savingCode, setSavingCode] = useState('');

  const loadPlans = useCallback(async () => {
    setLoading(true);
    try {
      const res = await API.get('/api/beeftv/admin/membership/plans', { skipErrorHandler: true });
      if (res?.data?.success) {
        const items = res.data.data?.plans || [];
        setPlans(items);
        const next = {};
        for (const p of items) next[p.code] = planToDraft(p);
        setDrafts(next);
      } else {
        showError(res?.data?.message || '读取会员套餐失败');
      }
    } catch (err) {
      showError(err?.response?.data?.message || err?.message || '读取会员套餐失败');
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    loadPlans();
  }, [loadPlans]);

  const updateField = (code, key, value) => {
    setDrafts((prev) => ({
      ...prev,
      [code]: { ...(prev[code] || {}), [key]: value },
    }));
  };

  const handleSave = async (plan) => {
    const d = drafts[plan.code];
    if (!d) return;
    setSavingCode(plan.code);
    try {
      const payload = {
        name: String(d.name || '').trim(),
        description: String(d.description || '').trim(),
        monthly_price_fen: Math.max(0, Math.round(Number(d.monthlyYuan || 0) * 100)),
        yearly_price_fen: Math.max(0, Math.round(Number(d.yearlyYuan || 0) * 100)),
        extra_seat_monthly_fen: Math.max(0, Math.round(Number(d.extraSeatMonthlyYuan || 0) * 100)),
        extra_seat_yearly_fen: Math.max(0, Math.round(Number(d.extraSeatYearlyYuan || 0) * 100)),
        storage_limit_bytes: Math.max(1, Math.round(Number(d.storageGB || 1))) * GB,
        monthly_download_bytes: Math.max(1, Math.round(Number(d.monthlyDownloadGB || 1))) * GB,
        version_history_days: Math.max(1, Math.round(Number(d.versionHistoryDays || 7))),
        included_seats: Math.max(1, Math.round(Number(d.includedSeats || 1))),
        max_seats: Math.max(1, Math.round(Number(d.maxSeats || 1))),
        web_access_enabled: Boolean(d.webAccessEnabled),
        monthly_cloud_export_minutes: Math.max(0, Math.round(Number(d.monthlyCloudExportMinutes || 0))),
        enabled: Boolean(d.enabled),
      };
      const res = await API.put(
        `/api/beeftv/admin/membership/plans/${encodeURIComponent(plan.code)}`,
        payload,
        { skipErrorHandler: true },
      );
      if (res?.data?.success) {
        showSuccess(`${d.name || plan.code} 套餐配置已实时生效`);
        await loadPlans();
      } else {
        showError(res?.data?.message || '保存套餐配置失败');
      }
    } catch (err) {
      showError(err?.response?.data?.message || err?.message || '保存套餐配置失败');
    } finally {
      setSavingCode('');
    }
  };

  return (
    <Spin spinning={loading}>
      <div className='btv-admin-plans-grid'>
        {plans.map((plan) => {
          const d = drafts[plan.code] || planToDraft(plan);
          const isStudio = plan.scope === 'team';
          const isFree = plan.code === 'free';
          return (
            <article className='btv-admin-plan-card' key={plan.code}>
              <div className='btv-admin-plan-head'>
                <div>
                  <h3>{plan.name}</h3>
                  <span className='btv-admin-plan-code'>
                    {plan.code} · {isStudio ? '团队共享空间' : '个人独立空间'}
                  </span>
                </div>
                <Tag color={d.enabled ? 'green' : 'grey'} shape='circle' size='small'>
                  {d.enabled ? '已上架' : '已隐藏'}
                </Tag>
              </div>

              <div className='btv-admin-field'>
                <label>展示名称</label>
                <Input
                  value={d.name}
                  disabled={!rootUser}
                  onChange={(v) => updateField(plan.code, 'name', v)}
                />
              </div>

              <div className='btv-admin-field'>
                <label>一句话介绍</label>
                <Input
                  value={d.description}
                  disabled={!rootUser}
                  onChange={(v) => updateField(plan.code, 'description', v)}
                />
              </div>

              {!isFree && (
                <div className='btv-admin-field-grid'>
                  <div className='btv-admin-field'>
                    <label>月付价格（元）</label>
                    <InputNumber
                      min={0}
                      precision={2}
                      style={{ width: '100%' }}
                      value={d.monthlyYuan}
                      disabled={!rootUser}
                      onChange={(v) => updateField(plan.code, 'monthlyYuan', v)}
                    />
                  </div>
                  <div className='btv-admin-field'>
                    <label>年付价格（元）</label>
                    <InputNumber
                      min={0}
                      precision={2}
                      style={{ width: '100%' }}
                      value={d.yearlyYuan}
                      disabled={!rootUser}
                      onChange={(v) => updateField(plan.code, 'yearlyYuan', v)}
                    />
                  </div>
                </div>
              )}

              {isStudio && (
                <div className='btv-admin-field-grid'>
                  <div className='btv-admin-field'>
                    <label>额外席位月价（元）</label>
                    <InputNumber
                      min={0}
                      precision={2}
                      style={{ width: '100%' }}
                      value={d.extraSeatMonthlyYuan}
                      disabled={!rootUser}
                      onChange={(v) => updateField(plan.code, 'extraSeatMonthlyYuan', v)}
                    />
                  </div>
                  <div className='btv-admin-field'>
                    <label>额外席位年价（元）</label>
                    <InputNumber
                      min={0}
                      precision={2}
                      style={{ width: '100%' }}
                      value={d.extraSeatYearlyYuan}
                      disabled={!rootUser}
                      onChange={(v) => updateField(plan.code, 'extraSeatYearlyYuan', v)}
                    />
                  </div>
                </div>
              )}

              <div className='btv-admin-field-grid'>
                <div className='btv-admin-field'>
                  <label>云存储空间（GB）</label>
                  <InputNumber
                    min={1}
                    max={102400}
                    style={{ width: '100%' }}
                    value={d.storageGB}
                    disabled={!rootUser}
                    onChange={(v) => updateField(plan.code, 'storageGB', v)}
                  />
                </div>
                <div className='btv-admin-field'>
                  <label>月下载流量（GB）</label>
                  <InputNumber
                    min={1}
                    max={102400}
                    style={{ width: '100%' }}
                    value={d.monthlyDownloadGB}
                    disabled={!rootUser}
                    onChange={(v) => updateField(plan.code, 'monthlyDownloadGB', v)}
                  />
                </div>
              </div>

              <div className='btv-admin-field-grid'>
                <div className='btv-admin-field'>
                  <label>历史版本保留（天）</label>
                  <InputNumber
                    min={1}
                    max={365}
                    style={{ width: '100%' }}
                    value={d.versionHistoryDays}
                    disabled={!rootUser}
                    onChange={(v) => updateField(plan.code, 'versionHistoryDays', v)}
                  />
                </div>
                {isStudio ? (
                  <div className='btv-admin-field'>
                    <label>基础含席位 / 上限</label>
                    <div style={{ display: 'flex', gap: 6 }}>
                      <InputNumber
                        min={1}
                        max={200}
                        style={{ width: '50%' }}
                        value={d.includedSeats}
                        disabled={!rootUser}
                        onChange={(v) => updateField(plan.code, 'includedSeats', v)}
                      />
                      <InputNumber
                        min={1}
                        max={500}
                        style={{ width: '50%' }}
                        value={d.maxSeats}
                        disabled={!rootUser}
                        onChange={(v) => updateField(plan.code, 'maxSeats', v)}
                      />
                    </div>
                  </div>
                ) : (
                  <div className='btv-admin-field'>
                    <label>当前生效配额</label>
                    <Text type='tertiary' size='small' style={{ lineHeight: '32px' }}>
                      {formatBytes(d.storageGB * GB)} · 下载 {formatBytes(d.monthlyDownloadGB * GB)}/月
                    </Text>
                  </div>
                )}
              </div>

              <div className='btv-admin-field-grid'>
                <div className='btv-admin-field'>
                  <label>网页版在线创作</label>
                  <div style={{ display: 'flex', alignItems: 'center', gap: 8, minHeight: 32 }}>
                    <Switch
                      size='small'
                      checked={Boolean(d.webAccessEnabled)}
                      disabled={!rootUser}
                      onChange={(checked) => updateField(plan.code, 'webAccessEnabled', checked)}
                    />
                    <Text size='small' type={d.webAccessEnabled ? 'primary' : 'tertiary'}>
                      {d.webAccessEnabled ? '已开放网页版' : '仅限桌面端'}
                    </Text>
                  </div>
                </div>
                <div className='btv-admin-field'>
                  <label>月赠云端影音处理（分钟）</label>
                  <InputNumber
                    min={0}
                    max={100000}
                    precision={0}
                    style={{ width: '100%' }}
                    value={d.monthlyCloudExportMinutes}
                    disabled={!rootUser}
                    onChange={(v) => updateField(plan.code, 'monthlyCloudExportMinutes', v)}
                  />
                </div>
              </div>

              <div className='btv-admin-plan-footer'>
                <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
                  <Switch
                    size='small'
                    checked={d.enabled}
                    disabled={!rootUser || isFree}
                    onChange={(checked) => updateField(plan.code, 'enabled', checked)}
                  />
                  <Text size='small' type='tertiary'>
                    {isFree ? '基础免费版常驻启用' : d.enabled ? '对用户可见可购' : '隐藏停售'}
                  </Text>
                </div>
                {rootUser && (
                  <Button
                    theme='solid'
                    type='primary'
                    size='small'
                    loading={savingCode === plan.code}
                    onClick={() => handleSave(plan)}
                  >
                    保存配置
                  </Button>
                )}
              </div>
            </article>
          );
        })}
      </div>
      <p style={{ marginTop: 14, fontSize: 12.5, color: 'var(--global-soft, var(--semi-color-text-2))' }}>
        修改后立即生效，无需重启服务。存储空间、月下载流量、历史版本天数、网页版权限与月赠云端影音处理分钟数会实时同步至对应套餐账号；价格与席位调整影响新开通及后续续费订单。
      </p>
    </Spin>
  );
}
