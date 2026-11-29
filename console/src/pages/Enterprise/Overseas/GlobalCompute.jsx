/*
Copyright (C) 2025 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.
*/

import React, { useCallback, useContext, useEffect, useRef, useState } from 'react';
import { RefreshCw } from 'lucide-react';
import FeedbackState from '../../../components/workspace/FeedbackState';
import { UserContext } from '../../../context/User';
import { API } from './runtime';
import '../../GlobalConsole/global-console.css';
import './enterprise-compute.css';

const POLL_INTERVAL_MS = 5000;

const COPY = {
  title: 'GPU 实况',
  brand: 'BeefTV 自建集群',
  refresh: '刷新状态',
  loading: '正在读取算力状态…',
  unconfiguredTitle: 'GPU 实况暂未接入',
  unconfiguredCopy: '当前环境未配置自建 GPU 集群状态源。',
  loadError: '暂无法连接算力集群状态，请稍后重试。',
  idle: '空闲',
  offline: '离线',
  noQueue: '0 排队',
  adminTitle: '管理员 · 今日运行',
};

const TASK_MODE_LABELS = {
  ref2va: '全能参考',
  fl2va: '首尾帧',
  i2v: '首帧图生',
  t2va: '文生音画',
};

export function formatComputeTaskMode(mode) {
  const key = String(mode || '').trim().toLowerCase();
  return TASK_MODE_LABELS[key] || '视频生成';
}

export function formatComputeEta(seconds) {
  const total = Math.max(0, Math.round(Number(seconds) || 0));
  if (total <= 0) return '';
  if (total < 60) return `${total}s`;
  const mins = Math.floor(total / 60);
  const secs = total % 60;
  return secs > 0 ? `${mins} 分 ${secs} 秒` : `${mins} 分`;
}

export function formatComputeUpdatedTime(unixSeconds) {
  const ts = Number(unixSeconds || 0);
  if (!ts) return '';
  const date = new Date(ts > 1e12 ? ts : ts * 1000);
  if (Number.isNaN(date.getTime())) return '';
  return date.toLocaleTimeString('zh-CN', {
    hour12: false,
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  });
}

function clusterStateLabel(cluster, queue) {
  const status = String(cluster?.status || 'idle');
  const active = Number(queue?.active_jobs || 0);
  const total = Number(cluster?.gpu_count || 0);
  switch (status) {
    case 'offline':
      return COPY.offline;
    case 'queuing':
      return total > 0 ? `排队中 · ${active}/${total}` : '排队中';
    case 'saturated':
      return total > 0 ? `满载 · ${active}/${total}` : '满载';
    case 'running':
      return total > 0 ? `运行中 · ${active}/${total}` : '运行中';
    case 'idle':
      return COPY.idle;
    default:
      return '状态未知';
  }
}

function formatQueueSummary(queue) {
  const depth = Math.max(0, Number(queue?.depth || 0));
  if (depth === 0) return COPY.noQueue;
  const eta = formatComputeEta(queue?.eta_seconds);
  return eta ? `${depth} 排队 · 约 ${eta}` : `${depth} 排队`;
}

function formatMoneyCNY(value) {
  const num = Number(value);
  if (!Number.isFinite(num)) return '¥0.00';
  return `¥${num.toFixed(2)}`;
}

export const GlobalComputeView = ({
  data = null,
  loading = false,
  refreshing = false,
  error = '',
  stale = false,
  onRefresh,
}) => {
  const cluster = data?.cluster || null;
  const queue = data?.queue || null;
  const gpus = Array.isArray(data?.gpus) ? data.gpus : [];
  const admin = data?.admin || null;
  const status = String(cluster?.status || 'idle');
  const updatedText = formatComputeUpdatedTime(data?.updated_at);
  const isConfigured = data?.configured !== false;
  const hasSnapshot = Boolean(data && isConfigured && cluster);

  return (
    <main className='global-console-page global-compute-page'>
      <div className='global-console-shell global-console-shell--compact'>
        <section className='global-workspace' aria-labelledby='compute-title'>
          <header className='global-workspace-header'>
            <div className='global-workspace-title'>
              <h1 id='compute-title'>{COPY.title}</h1>
            </div>
            <div className='global-workspace-actions'>
              {hasSnapshot && updatedText ? (
                <span
                  className={`compute-updated-at${stale ? ' is-stale' : ''}`}
                  role={stale ? 'status' : undefined}
                >
                  {stale ? `刷新失败 · 上次 ${updatedText}` : `更新于 ${updatedText}`}
                </span>
              ) : null}
              <button
                className='global-button global-refresh-button'
                type='button'
                aria-label={COPY.refresh}
                title={COPY.refresh}
                onClick={onRefresh}
                disabled={loading || refreshing}
              >
                <RefreshCw
                  aria-hidden='true'
                  className={loading || refreshing ? 'global-refresh-icon--spinning' : ''}
                />
                <span>{loading || refreshing ? '正在刷新…' : '刷新'}</span>
              </button>
            </div>
          </header>

          <div className='global-workspace-content'>
            {loading && !hasSnapshot ? (
              <section className='global-data-surface'>
                <FeedbackState kind='loading' title={COPY.loading} />
              </section>
            ) : error && !hasSnapshot ? (
              <section className='global-data-surface'>
                <FeedbackState
                  kind='error'
                  title={error || COPY.loadError}
                  onRetry={onRefresh}
                />
              </section>
            ) : data && !isConfigured ? (
              <section className='global-data-surface'>
                <FeedbackState title={COPY.unconfiguredTitle}>
                  {COPY.unconfiguredCopy}
                </FeedbackState>
              </section>
            ) : hasSnapshot ? (
              <>
                <section
                  className='compute-panel'
                  aria-label={`${COPY.brand} ${cluster.name || 'MiniMax H3'}`}
                >
                  <div className='compute-panel-head'>
                    <div className='compute-cluster-id'>
                      <span
                        className={`compute-dot is-${status}`}
                        aria-hidden='true'
                      />
                      <span className='compute-cluster-brand'>{COPY.brand}</span>
                      <span className='compute-sep' aria-hidden='true'>·</span>
                      <span className='compute-cluster-model'>
                        {cluster.name || 'MiniMax H3'}
                      </span>
                      <span className='compute-sep compute-state-sep' aria-hidden='true'>·</span>
                      <span className={`compute-state-label is-${status}`}>
                        {clusterStateLabel(cluster, queue)}
                      </span>
                    </div>

                    <div className='compute-cluster-meta'>
                      {cluster.gpu_model ? (
                        <>
                          <span>{cluster.gpu_model}</span>
                          <span className='compute-sep compute-meta-sep' aria-hidden='true'>·</span>
                        </>
                      ) : null}
                      <span
                        className={`compute-queue-text${Number(queue?.depth || 0) > 0 ? ' is-queuing' : ''}`}
                      >
                        {formatQueueSummary(queue)}
                      </span>
                    </div>
                  </div>

                  {gpus.length > 0 ? (
                    <div className='compute-gpu-list'>
                      {gpus.map((gpu, idx) => {
                        const healthy = gpu.healthy !== false;
                        const running = healthy && Boolean(gpu.running);
                        const cellState = !healthy
                          ? 'offline'
                          : running
                            ? 'running'
                            : 'idle';
                        const progress = running
                          ? Math.max(0, Math.min(100, Number(gpu.progress_pct || 0)))
                          : 0;
                        const etaText = running ? formatComputeEta(gpu.eta_seconds) : '';
                        const specParts = [];
                        if (gpu.resolution) specParts.push(gpu.resolution);
                        if (Number(gpu.duration_s) > 0) specParts.push(`${gpu.duration_s}s`);

                        return (
                          <article
                            key={gpu.slot_label || `gpu-${idx}`}
                            className='compute-gpu-row-item'
                            data-state={cellState}
                          >
                            <div className='compute-gpu-identity'>
                              <span
                                className={`compute-slot-dot is-${cellState}`}
                                aria-hidden='true'
                              />
                              <span className='compute-gpu-id'>
                                {gpu.slot_label || `GPU ${String(idx + 1).padStart(2, '0')}`}
                              </span>
                              {!healthy ? (
                                <span className='compute-gpu-offline'>{COPY.offline}</span>
                              ) : running ? (
                                <>
                                  <span className='compute-gpu-task'>
                                    {formatComputeTaskMode(gpu.task_mode)}
                                  </span>
                                  {specParts.length > 0 ? (
                                    <span className='compute-gpu-spec'>
                                      {specParts.join(' · ')}
                                    </span>
                                  ) : null}
                                </>
                              ) : (
                                <span className='compute-gpu-idle'>{COPY.idle}</span>
                              )}
                            </div>

                            <div className='compute-gpu-bar-wrap'>
                              <div
                                className='compute-gpu-track'
                                role='progressbar'
                                aria-label={`${gpu.slot_label || `GPU ${idx + 1}`} 进度`}
                                aria-valuenow={progress}
                                aria-valuemin={0}
                                aria-valuemax={100}
                              >
                                <div
                                  className='compute-gpu-fill'
                                  style={{ width: `${progress}%` }}
                                />
                              </div>
                            </div>

                            <div className='compute-gpu-progress-meta'>
                              {running ? (
                                <>
                                  <span>{progress}%</span>
                                  {etaText ? (
                                    <span className='compute-gpu-eta'>剩 {etaText}</span>
                                  ) : null}
                                </>
                              ) : (
                                <span className='compute-gpu-eta'>—</span>
                              )}
                            </div>
                          </article>
                        );
                      })}
                    </div>
                  ) : (
                    <FeedbackState title='暂无在线算力卡' />
                  )}
                </section>

                {admin ? (
                  <section
                    className='compute-admin-panel'
                    aria-label={COPY.adminTitle}
                  >
                    <header className='compute-admin-head'>
                      <h2>{COPY.adminTitle}</h2>
                      <div className='compute-admin-meta'>
                        {admin.today?.date ? <span>{admin.today.date}</span> : null}
                        {Number(admin.rejected_429 || 0) > 0 ? (
                          <span>429 限流 {admin.rejected_429} 次</span>
                        ) : null}
                      </div>
                    </header>
                    <dl className='compute-admin-grid'>
                      <div className='compute-admin-metric'>
                        <dt>今日完成</dt>
                        <dd>{Number(admin.today?.succeeded || 0)} 条</dd>
                        <small>
                          {Number(admin.today?.seconds || 0)}s
                          {Number(admin.today?.failed || 0) > 0
                            ? ` · ${admin.today.failed} 失败`
                            : ''}
                        </small>
                      </div>
                      <div className='compute-admin-metric'>
                        <dt>今日估算营收</dt>
                        <dd>{formatMoneyCNY(admin.today?.est_revenue_cny)}</dd>
                        <small>
                          {Number(admin.today?.est_cost_cny || 0) > 0
                            ? `日卡费 ${formatMoneyCNY(admin.today.est_cost_cny)}`
                            : '未配置日卡费'}
                        </small>
                      </div>
                      <div className='compute-admin-metric'>
                        <dt>今日卡利用率</dt>
                        <dd>{Number(admin.today?.gpu_utilization_pct || 0).toFixed(1)}%</dd>
                        <small>
                          昨日 {Number(admin.yesterday?.succeeded || 0)} 条 ·{' '}
                          {formatMoneyCNY(admin.yesterday?.est_revenue_cny)}
                        </small>
                      </div>
                      <div className='compute-admin-metric'>
                        <dt>宿主机内存</dt>
                        <dd>
                          {admin.host_ram_used_gb != null && admin.host_ram_total_gb != null
                            ? `${Number(admin.host_ram_used_gb).toFixed(0)} / ${Number(admin.host_ram_total_gb).toFixed(0)} GB`
                            : '—'}
                        </dd>
                      </div>
                    </dl>
                  </section>
                ) : null}
              </>
            ) : (
              <section className='global-data-surface'>
                <FeedbackState kind='error' title={COPY.loadError} onRetry={onRefresh} />
              </section>
            )}
          </div>
        </section>
      </div>
    </main>
  );
};

const GlobalCompute = () => {
  const [userState] = useContext(UserContext);
  const sessionRole = userState?.user?.role;
  const hasAdminRole = typeof sessionRole === 'number' && sessionRole >= 10;
  const endpoint = hasAdminRole ? '/api/compute/h3/internal' : '/api/compute/h3';

  const [data, setData] = useState(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState('');
  const [stale, setStale] = useState(false);
  const reqSeq = useRef(0);
  const dataRef = useRef(null);

  const fetchStatus = useCallback(
    async ({ manual = false, silent = false } = {}) => {
      const seq = ++reqSeq.current;
      if (manual) {
        setRefreshing(true);
      } else if (!silent && !dataRef.current) {
        setLoading(true);
      }

      try {
        const res = await API.get(endpoint);
        if (seq !== reqSeq.current) return;
        const payload = res?.data;
        if (payload?.success === true && payload.data && typeof payload.data === 'object') {
          dataRef.current = payload.data;
          setData(payload.data);
          setError('');
          setStale(false);
        } else {
          const msg = payload?.message || COPY.loadError;
          if (dataRef.current) {
            setStale(true);
          } else {
            setError(msg);
          }
        }
      } catch (err) {
        if (seq !== reqSeq.current) return;
        const msg = err?.message || err?.response?.data?.message || COPY.loadError;
        if (dataRef.current) {
          setStale(true);
        } else {
          setError(msg);
        }
      } finally {
        if (seq === reqSeq.current) {
          setLoading(false);
          setRefreshing(false);
        }
      }
    },
    [endpoint],
  );

  useEffect(() => {
    dataRef.current = null;
    setData(null);
    setError('');
    setStale(false);
    fetchStatus();

    const timer = window.setInterval(() => {
      if (document.visibilityState === 'visible') {
        fetchStatus({ silent: true });
      }
    }, POLL_INTERVAL_MS);

    const onVisibility = () => {
      if (document.visibilityState === 'visible') {
        fetchStatus({ silent: true });
      }
    };
    document.addEventListener('visibilitychange', onVisibility);

    return () => {
      reqSeq.current += 1;
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', onVisibility);
    };
  }, [fetchStatus]);

  return (
    <GlobalComputeView
      data={data}
      loading={loading}
      refreshing={refreshing}
      error={error}
      stale={stale}
      onRefresh={() => fetchStatus({ manual: true })}
    />
  );
};

export default GlobalCompute;
