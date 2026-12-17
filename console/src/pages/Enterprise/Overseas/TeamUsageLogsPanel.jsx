import React, { useCallback, useEffect, useRef, useState } from 'react';
import { RefreshCw, Search } from 'lucide-react';
import { API } from './runtime';
import FeedbackState from '../../../components/workspace/FeedbackState';
import RecordPagination from '../../../components/workspace/RecordPagination';
import { formatDateTimeShort } from './membership-team-helpers.mjs';

const USAGE_LOGS_PAGE_SIZE = 15;
const LOG_TYPE_REFUND = 6;

const USAGE_PAGINATION_COPY = {
  pagination: '团队消耗明细分页',
  previous: '上一页',
  next: '下一页',
  pageLabel: (total, page, pages) => `共 ${total} 条记录 · 第 ${page} / ${pages} 页`,
};

function resolveRangeStartTimestamp(preset) {
  const days = { today: 1, '7d': 7, '30d': 30 }[preset];
  // Billing periods include today and start at midnight in Beijing.
  const today = Math.floor((Date.now() / 1000 + 28800) / 86400) * 86400 - 28800;
  return days ? today - (days - 1) * 86400 : 0;
}

export default function TeamUsageLogsPanel({
  teamId,
  members = [],
  canViewAllMembers = false,
  fmtQuota,
  initialData = null,
}) {
  const [memberFilter, setMemberFilter] = useState('');
  const [modelInput, setModelInput] = useState('');
  const [rangePreset, setRangePreset] = useState('30d');
  const [applied, setApplied] = useState({
    memberUserId: '',
    modelName: '',
    rangePreset: '30d',
  });
  const [page, setPage] = useState(1);
  const [loading, setLoading] = useState(!initialData);
  const [error, setError] = useState('');
  const [data, setData] = useState(() =>
    initialData
      ? {
          items: Array.isArray(initialData.items) ? initialData.items : [],
          total: Number(initialData.total || 0),
          canViewAll: Boolean(initialData.canViewAll ?? initialData.can_view_all ?? canViewAllMembers),
        }
      : {
          items: [],
          total: 0,
          canViewAll: canViewAllMembers,
        },
  );

  const seqRef = useRef(0);

  useEffect(() => {
    setMemberFilter('');
    setModelInput('');
    setRangePreset('30d');
    setApplied({ memberUserId: '', modelName: '', rangePreset: '30d' });
    setPage(1);
    setData({
      items: [],
      total: 0,
      canViewAll: canViewAllMembers,
    });
  }, [teamId, canViewAllMembers]);

  const loadLogs = useCallback(async () => {
    if (!teamId) return;
    const reqSeq = ++seqRef.current;
    setLoading(true);
    setError('');
    try {
      const params = new URLSearchParams({
        p: String(page),
        page_size: String(USAGE_LOGS_PAGE_SIZE),
      });
      if (canViewAllMembers && applied.memberUserId) {
        params.set('member_user_id', applied.memberUserId);
      }
      if (applied.modelName.trim()) {
        params.set('model_name', applied.modelName.trim());
      }
      const startTS = resolveRangeStartTimestamp(applied.rangePreset);
      if (startTS > 0) {
        params.set('start_timestamp', String(startTS));
      }
      const res = await API.get(
        `/api/beeftv/teams/${encodeURIComponent(teamId)}/usage-logs?${params.toString()}`,
        { forceRefresh: true },
      );
      if (reqSeq !== seqRef.current) return;
      const d = res?.data?.data || {};
      setData({
        items: Array.isArray(d.items) ? d.items : [],
        total: Number(d.total || 0),
        canViewAll: Boolean(d.can_view_all_members),
      });
    } catch (err) {
      if (reqSeq !== seqRef.current) return;
      setError(err?.message || '无法读取团队消耗明细，请重试。');
    } finally {
      if (reqSeq === seqRef.current) setLoading(false);
    }
  }, [teamId, page, applied, canViewAllMembers]);

  useEffect(() => {
    loadLogs();
    return () => {
      seqRef.current += 1;
    };
  }, [loadLogs]);

  const handleSubmitFilter = (e) => {
    e.preventDefault();
    setPage(1);
    setApplied({
      memberUserId: memberFilter,
      modelName: modelInput.trim(),
      rangePreset,
    });
  };

  const handleReset = () => {
    setMemberFilter('');
    setModelInput('');
    setRangePreset('30d');
    setPage(1);
    setApplied({ memberUserId: '', modelName: '', rangePreset: '30d' });
  };

  const showMemberColumn = canViewAllMembers || data.canViewAll;

  return (
    <div className='enterprise-team-usage-panel'>
      <form className='enterprise-team-usage-filters' onSubmit={handleSubmitFilter}>
        {showMemberColumn && (
          <select
            aria-label='按成员筛选'
            value={memberFilter}
            onChange={(e) => {
              const nextVal = e.target.value;
              setMemberFilter(nextVal);
              setPage(1);
              setApplied((prev) => ({ ...prev, memberUserId: nextVal }));
            }}
          >
            <option value=''>全部成员</option>
            {members.map((m) => (
              <option key={m.user_id} value={String(m.user_id)}>
                {m.display_name || m.username || `用户 #${m.user_id}`}
              </option>
            ))}
          </select>
        )}

        <select
          aria-label='时间范围'
          value={rangePreset}
          onChange={(e) => {
            const nextRange = e.target.value;
            setRangePreset(nextRange);
            setPage(1);
            setApplied((prev) => ({ ...prev, rangePreset: nextRange }));
          }}
        >
          <option value='today'>今天</option>
          <option value='7d'>近 7 天</option>
          <option value='30d'>近 30 天</option>
          <option value='all'>全部时间</option>
        </select>

        <div className='enterprise-team-usage-search'>
          <Search size={14} aria-hidden='true' />
          <input
            type='text'
            value={modelInput}
            aria-label='按模型名称筛选'
            placeholder='按模型名称筛选'
            onChange={(e) => setModelInput(e.target.value)}
          />
        </div>

        <button type='submit' className='global-row-action' disabled={loading}>
          查询
        </button>
        <button type='button' className='global-row-action' disabled={loading} onClick={handleReset}>
          重置
        </button>
        <button
          type='button'
          className='global-row-action'
          disabled={loading}
          onClick={loadLogs}
          title='刷新消耗明细'
        >
          <RefreshCw size={13} aria-hidden='true' />
          刷新
        </button>
      </form>

      {loading && data.items.length === 0 ? (
        <FeedbackState kind='loading' title='正在读取团队消耗明细…' />
      ) : error ? (
        <FeedbackState kind='error' title={error} onRetry={loadLogs} />
      ) : data.items.length === 0 ? (
        <FeedbackState title='暂无团队算力消耗记录'>
          当前筛选范围内没有消费或退费记录。
        </FeedbackState>
      ) : (
        <>
          <div className='enterprise-membership-table-wrap' tabIndex={0} role='region' aria-label='团队消耗记录'>
            <table className='enterprise-team-table enterprise-team-usage-table'>
              <thead>
                <tr>
                  <th className='enterprise-team-col-time' scope='col'>时间</th>
                  {showMemberColumn && <th className='enterprise-team-col-person' scope='col'>成员</th>}
                  <th className='enterprise-team-col-model' scope='col'>模型</th>
                  <th className='enterprise-team-col-type' scope='col'>类型</th>
                  <th className='enterprise-team-col-amount' scope='col'>金额</th>
                </tr>
              </thead>
              <tbody>
                {data.items.map((row) => {
                  const isRefund = Number(row.type) === LOG_TYPE_REFUND;
                  const amountText = row.amount_cny ? `¥${row.amount_cny}` : fmtQuota(row.quota);
                  return (
                    <tr key={`${row.id}-${row.created_at}-${row.request_id || ''}`}>
                      <td className='enterprise-team-col-time'>{formatDateTimeShort(row.created_at)}</td>
                      {showMemberColumn && (
                        <td className='enterprise-team-col-person' data-label='成员'>
                          <div className='enterprise-member-identity'>
                            <strong>{row.display_name || row.username || `用户 #${row.user_id}`}</strong>
                            {row.token_name && <span>{row.token_name}</span>}
                          </div>
                        </td>
                      )}
                      <td className='enterprise-team-col-model' data-label='模型'>
                        <code className='enterprise-usage-model-code'>{row.model_name || '—'}</code>
                      </td>
                      <td className='enterprise-team-col-type'>
                        <span
                          className={`enterprise-pill ${
                            isRefund ? 'enterprise-pill--success' : ''
                          }`}
                        >
                          {isRefund ? '退费' : '扣费'}
                        </span>
                      </td>
                      <td className='enterprise-team-col-amount' data-label='金额'>
                        <span
                          className={`tabular-nums enterprise-ledger-amount ${
                            isRefund ? 'is-positive' : 'is-negative'
                          }`}
                        >
                          {isRefund ? `+${amountText}` : `-${amountText}`}
                        </span>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
          <RecordPagination
            total={data.total}
            page={page}
            pageSize={USAGE_LOGS_PAGE_SIZE}
            loading={loading}
            onPageChange={setPage}
            copy={USAGE_PAGINATION_COPY}
          />
        </>
      )}
    </div>
  );
}
