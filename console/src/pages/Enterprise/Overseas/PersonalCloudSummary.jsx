import React from 'react';
import { Trash2 } from 'lucide-react';
import { formatBytes, formatDateShort, percentUsed } from './membership-team-helpers.mjs';

function CloudUsage({ label, quotaLabel, used, limit, children }) {
  const hasUsage = used != null && Number.isFinite(Number(used)) && Number(used) >= 0;
  const hasLimit = Number(limit) > 0;

  return (
    <div className='enterprise-cloud-stat'>
      <div className='enterprise-cloud-label'>
        {hasUsage ? label : quotaLabel}
        {children}
      </div>
      <div className='enterprise-cloud-value'>
        {hasUsage ? formatBytes(used) : hasLimit ? formatBytes(limit) : '—'}
        {hasUsage && hasLimit && <span className='enterprise-stat-denom'> / {formatBytes(limit)}</span>}
      </div>
      {hasUsage && hasLimit && (
        <div className='enterprise-meter-track' aria-hidden='true'>
          <div className='enterprise-meter-fill' style={{ width: `${percentUsed(used, limit)}%` }} />
        </div>
      )}
    </div>
  );
}

export default function PersonalCloudSummary({ membership, usage, busy, onPurgeTrash }) {
  const end = membership?.current_period_end;
  const trashCount = Number(usage?.trash_canvas_count || 0);

  return (
    <section className='global-dashboard-panel enterprise-cloud-summary' aria-label='个人云空间'>
      <div className='enterprise-cloud-stat'>
        <div className='enterprise-cloud-label'>
          当前个人套餐
          {trashCount > 0 && (
            <button type='button' className='enterprise-inline-action' disabled={busy} onClick={onPurgeTrash}>
              <Trash2 size={14} aria-hidden='true' />
              清理回收站（{trashCount}）
            </button>
          )}
        </div>
        <div className='enterprise-cloud-value'>
          {membership?.plan_name || '免费版'}
          {membership?.plan_code !== 'free' && membership?.status === 'active' && (
            <span className='enterprise-pill enterprise-pill--success'>生效中</span>
          )}
          {membership?.status === 'grace' && (
            <span className='enterprise-pill enterprise-pill--warn'>宽限期</span>
          )}
          {membership?.status === 'expired' && (
            <span className='enterprise-pill enterprise-pill--danger'>已到期</span>
          )}
          {(end > 0 || membership?.plan_code === 'free') && (
            <span className='enterprise-cloud-date'>
              {end > 0 ? `${formatDateShort(end)} 到期` : '长期有效'}
            </span>
          )}
        </div>
      </div>
      <CloudUsage
        label='已用存储'
        quotaLabel='存储容量'
        used={usage?.storage_used_bytes}
        limit={usage?.storage_limit_bytes ?? membership?.storage_limit_bytes}
      >
        {usage?.canvas_count != null && <span>{usage.canvas_count} 个画布</span>}
      </CloudUsage>
      <CloudUsage
        label='本月下载'
        quotaLabel='每月下载额度'
        used={usage?.monthly_download_used_bytes}
        limit={usage?.monthly_download_limit_bytes ?? membership?.monthly_download_bytes}
      />
    </section>
  );
}
