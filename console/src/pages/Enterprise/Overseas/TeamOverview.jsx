import React, { useEffect, useState } from 'react';
import FeedbackState from '../../../components/workspace/FeedbackState';
import UsageTrendChart from '../../../components/workspace/UsageTrendChart';
import { API, formatCNY } from './runtime';

export function summarizeTeamUsage({ start_timestamp: start, buckets }, length) {
  const activeMembers = new Set();
  const models = new Map();
  const days = Array.from({ length }, (_, index) => ({
    key: new Date((start + index * 86400 + 8 * 3600) * 1000).toISOString().slice(0, 10),
    quota: 0,
    members: new Set(),
  }));
  let net = 0;
  for (const row of buckets) {
    const dayIndex = Math.floor((row.day_start - start) / 86400);
    const day = days[dayIndex];
    if (!day) continue;
    const name = row.model_name?.trim() || '';
    const delta = row.charged - row.refunded;
    day.quota += delta;
    net += delta;
    models.set(name, (models.get(name) || 0) + delta);
    if (row.charged > 0 && row.user_id > 0) {
      activeMembers.add(row.user_id);
      day.members.add(row.user_id);
    }
  }
  return {
    net,
    active: activeMembers.size,
    modelCount: models.size - Number(models.has('')),
    models: [...models].sort((a, b) => b[1] - a[1]),
    days: days.map(({ key, quota, members }) => ({ key, quota, count: members.size })),
  };
}

function ModelSpend({ models, fmtQuota }) {
  const [expanded, setExpanded] = useState(false);
  const max = Math.max(1, ...models.map(([, quota]) => Math.abs(quota)));
  return (
    <section className='enterprise-team-model-spend'>
      <div className='global-section-head'>
        <h2>模型净消耗</h2>
        {models.length > 5 && (
          <button type='button' className='enterprise-inline-action' aria-expanded={expanded}
            onClick={() => setExpanded(!expanded)}>
            {expanded ? '收起' : `查看全部（${models.length}）`}
          </button>
        )}
      </div>
      <ol>
        {(expanded ? models : models.slice(0, 5)).map(([name, quota]) => (
          <li key={name}>
            <span>{name || '未标注模型'}</span>
            <strong>{fmtQuota(quota)}</strong>
            <div aria-hidden='true'>
              <i className={quota < 0 ? 'is-refund' : ''} style={{ width: `${Math.abs(quota) / max * 100}%` }} />
            </div>
          </li>
        ))}
      </ol>
    </section>
  );
}

export default function TeamOverview({ teamId, days, fmtQuota }) {
  const [data, setData] = useState(null);
  const [error, setError] = useState('');
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    let cancelled = false;
    async function load() {
      try {
        const res = await API.get(
          `/api/beeftv/teams/${encodeURIComponent(teamId)}/usage-logs?summary_days=${days}`,
          { forceRefresh: true },
        );
        if (cancelled) return;
        const summary = res.data.data;
        if (!Array.isArray(summary?.buckets) || !Number.isFinite(summary.start_timestamp) || !(summary.quota_per_unit > 0)) {
          throw new Error('未收到完整的团队消耗数据');
        }
        setData({ ...summarizeTeamUsage(summary, days), quotaPerUnit: summary.quota_per_unit });
      } catch (err) {
        if (!cancelled) setError(err?.message || '请稍后重试');
      }
    }
    load();
    return () => { cancelled = true; };
  }, [teamId, days, attempt]);

  if (error) return <FeedbackState kind='error' title='团队概览加载失败'
    onRetry={() => { setError(''); setAttempt(attempt + 1); }}>{error}</FeedbackState>;
  if (!data) return <FeedbackState kind='loading' title='正在加载团队概览' />;
  if (!data.models.length) return <FeedbackState title={`近 ${days} 天暂无团队消耗记录`} />;

  const formatSpend = quota => {
    const amount = quota / data.quotaPerUnit;
    if (amount && Math.abs(amount) < 0.000001) return amount < 0 ? '−<¥0.000001' : '<¥0.000001';
    return amount && Math.abs(amount) < 0.01 ? formatCNY(amount) : fmtQuota(quota);
  };
  return (
    <div className='enterprise-team-report'>
      <div className='enterprise-team-metrics-grid'>
        {[
          ['净消耗', formatSpend(data.net)],
          ['日均消耗', formatSpend(data.net / days)],
          ['活跃成员', data.active],
          ['使用模型', data.modelCount],
        ].map(([label, value]) => (
          <div className='enterprise-team-stat' key={label}>
            <span>{label}</span>
            <strong>{value}</strong>
          </div>
        ))}
      </div>
      <div className='enterprise-team-charts'>
        <UsageTrendChart series={data} quotaPerUnit={data.quotaPerUnit} formatSpend={formatSpend}
          title='每日净消耗' description={`近 ${days} 天团队净消耗与活跃成员（北京时间）`}
          countTitle='活跃成员' countLabel={count => `${count} 人`} />
        <ModelSpend models={data.models} fmtQuota={formatSpend} />
      </div>
    </div>
  );
}
