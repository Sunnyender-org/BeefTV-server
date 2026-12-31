import FeedbackState from '../../../components/workspace/FeedbackState';
import RecordPagination from '../../../components/workspace/RecordPagination';
import RecordSummaryStrip from '../../../components/workspace/RecordSummaryStrip';
import DisclosureIcon from '../../../components/workspace/DisclosureIcon';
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

For commercial licensing, please contact support@quantumnous.com
*/

import React, { useEffect, useRef, useState } from 'react';
import { RefreshCw } from 'lucide-react';
import { API, formatEnterpriseQuota, getQuotaPerUnit } from './runtime';
import { isBeefTVGlobalHost } from '../../../helpers/site-brand';
import { copy, showSuccess } from '../../../helpers/utils.jsx';
import { normalizePageItems } from './global-console-state.js';
import {
  TASK_USAGE_COMPLETED,
  TASK_USAGE_FAILED,
  TASK_USAGE_PENDING,
  isTaskInFlight,
  taskLogModelName,
  taskLogUsageFromRecord,
  taskLogTimingBreakdown,
  buildTaskLogTimingItems,
  formatTaskDuration,
  taskLogTypeLabel,
  taskLogResultUrl,
  taskLogResultLabel,
  parseVideoSecondBilling,
} from '../../../helpers/task-log-billing';
import TaskImagePreview from '../../../components/table/task-logs/TaskImagePreview';
import '../../GlobalConsole/global-console.css';
import './enterprise-interactions.css';

const IS_GLOBAL_EN = isBeefTVGlobalHost();

const COPY = IS_GLOBAL_EN ? {
  title: 'Task Logs',
  refresh: 'Refresh tasks',
  apply: 'Search',
  reset: 'Reset',
  loading: 'Loading tasks…',
  emptyTitle: 'No task records yet',
  empty: 'Video and image tasks will appear here with progress and billing.',
  time: 'Time',
  model: 'Model',
  status: 'Status',
  cost: 'Cost',
  result: 'Result',
  none: 'None',
  reserved: 'Held',
  refunded: 'Refunded',
  awaiting: 'Pending',
  pendingNote: 'Generating · Pending settlement',
  failedNote: 'Failed · Hold refunded',
  resolution: 'Resolution',
  unitPrice: 'Unit price',
  outputDuration: 'Output duration',
  referenceDuration: 'Reference video',
  totalDuration: 'Total billed',
  billedDuration: 'Billed duration',
  billedTokens: 'Billed tokens',
  formula: 'Formula',
  reserve: 'Hold',
  extra: 'Additional charge',
  return: 'Refund',
  final: 'Final cost',
  duration: 'Total time',
  queueDuration: 'Queue time',
  runDuration: 'Run time',
  taskId: 'Task ID',
  apiKey: 'API Key',
  reason: 'Failure reason',
  preview: 'View result',
  copy: 'Copy',
  pagination: 'Task pagination',
  previous: 'Previous',
  next: 'Next',
  show: 'Show details',
  hide: 'Hide details',
  loadError: 'Failed to load tasks. Please refresh and try again.',
  summaryAria: 'Task spend summary',
  summaryCharged: 'Actual spend',
  summaryPending: 'In-progress hold',
  summaryTotal: 'Total tasks',
  summaryError: 'Summary unavailable',
  defaultRangeLabel: 'Last 30 days',
  filteredRangeLabel: 'Filtered',
  pageLabel: (total, page, pages) =>
    `${total} total · Page ${page} / ${pages}`,
} : {
  title: '任务日志',
  refresh: '刷新任务',
  apply: '查询',
  reset: '重置',
  loading: '正在读取任务…',
  emptyTitle: '暂无任务记录',
  empty: '提交视频任务后，可在这里查看进度和费用。',
  time: '时间',
  model: '模型',
  status: '状态',
  cost: '费用',
  result: '结果',
  none: '无',
  reserved: '已预扣',
  refunded: '已退回',
  awaiting: '待结算',
  pendingNote: '生成中 · 等待结算',
  failedNote: '失败 · 预扣已退回',
  resolution: '分辨率',
  unitPrice: '计费单价',
  outputDuration: '生成时长',
  referenceDuration: '参考视频',
  totalDuration: '合计计费',
  billedDuration: '计费时长',
  billedTokens: '计费 Tokens',
  formula: '计费计算',
  reserve: '预扣',
  extra: '补扣',
  return: '退回',
  final: '最终费用',
  duration: '总用时',
  queueDuration: '排队时长',
  runDuration: '执行时长',
  taskId: '任务编号',
  apiKey: 'API Key',
  reason: '失败原因',
  preview: '查看结果',
  copy: '复制',
  pagination: '任务分页',
  previous: '上一页',
  next: '下一页',
  show: '查看详情',
  hide: '收起详情',
  loadError: '读取任务失败，请刷新重试。',
  summaryAria: '任务消耗汇总',
  summaryCharged: '实际消耗',
  summaryPending: '进行中预扣',
  summaryTotal: '任务总数',
  summaryError: '汇总暂不可用',
  defaultRangeLabel: '近 30 天',
  filteredRangeLabel: '当前筛选',
  pageLabel: (total, page, pages) =>
    `共 ${total} 条 · 第 ${page} / ${pages} 页`,
};

const STATUS_LABEL = IS_GLOBAL_EN ? {
  SUCCESS: 'Succeeded',
  FAILURE: 'Failed',
  IN_PROGRESS: 'Running',
  QUEUED: 'Queued',
  SUBMITTED: 'Queued',
  SUBMITTING: 'Submitting',
  RECONCILING: 'Reconciling',
  NOT_START: 'Not started',
} : {
  SUCCESS: '成功',
  FAILURE: '失败',
  IN_PROGRESS: '进行中',
  QUEUED: '排队中',
  SUBMITTED: '排队中',
  SUBMITTING: '正在提交',
  RECONCILING: '核对中',
  NOT_START: '未开始',
};

export const formatEnterpriseTaskCost = (quota) => formatEnterpriseQuota(quota);

const formatTime = (unix) => {
  const n = Number(unix || 0);
  if (!n) return IS_GLOBAL_EN ? '—' : '暂无';
  return new Date(n * 1000).toLocaleString(IS_GLOBAL_EN ? 'en-US' : 'zh-CN');
};

const statusLabel = (status) => STATUS_LABEL[status] || status || (IS_GLOBAL_EN ? 'Unknown' : '未知');

const progressLabel = (progress) => {
  const text = String(progress || '').trim();
  return text || (IS_GLOBAL_EN ? '—' : '暂无');
};

const costLabel = (usage) => {
  if (usage.state === TASK_USAGE_PENDING) {
    return `${COPY.reserved} ${formatEnterpriseTaskCost(usage.reserved)}`;
  }
  if (usage.state === TASK_USAGE_FAILED) {
    return COPY.refunded;
  }
  return formatEnterpriseTaskCost(usage.charged);
};

const shouldToggleFromRowClick = (event) => {
  if (event.target.closest?.('button, a')) return false;
  const selection =
    typeof window !== 'undefined' ? window.getSelection?.() : null;
  return !(selection && selection.toString());
};



export const GlobalTaskReceipt = ({ record, id, nowUnix }) => {
  const usage = taskLogUsageFromRecord(record);
  const timingItems = buildTaskLogTimingItems(record, {
    nowUnix,
    en: IS_GLOBAL_EN,
    t: IS_GLOBAL_EN
      ? (key) =>
          ({
            已排队: 'Queued',
            已用时: 'Elapsed',
            总用时: 'Total time',
            排队时长: 'Queue time',
            执行时长: 'Run time',
          }[key] || key)
      : undefined,
  });
  const secondBilling =
    usage.state === TASK_USAGE_FAILED
      ? null
      : parseVideoSecondBilling(record?.video_second_billing, {
          chargedQuota: usage.charged,
          quotaPerUnit: getQuotaPerUnit(),
          usageState: usage.state,
        });
  const taskId = String(record?.task_id || '').trim();
  const tokenName = String(record?.token_name || '').trim();
  const reason = String(record?.fail_reason || '').trim();
  const resultUrl = taskLogResultUrl(record);
  return (
    <section className='global-usage-receipt workspace-task-detail' id={id}>
      <div className='workspace-task-detail-grid'>
        <div className='workspace-task-detail-group workspace-task-detail-billing'>
          <h3>{IS_GLOBAL_EN ? 'Cost breakdown' : '费用明细'}</h3>
          {usage.state !== TASK_USAGE_COMPLETED && (
            <p className='workspace-task-detail-note'>
              {usage.state === TASK_USAGE_PENDING ? COPY.pendingNote : COPY.failedNote}
            </p>
          )}
          <dl className='workspace-task-detail-fields'>
            {secondBilling && (
              <>
                {secondBilling.resolution && (
                  <div>
                    <dt>{COPY.resolution}</dt>
                    <dd>{secondBilling.resolution}</dd>
                  </div>
                )}
                {secondBilling.mode === 'video_tokens' ? (
                  <>
                    {secondBilling.outputSecondsText && (
                      <div>
                        <dt>{COPY.outputDuration}</dt>
                        <dd>{secondBilling.outputSecondsText}</dd>
                      </div>
                    )}
                    {secondBilling.inputSecondsText && (
                      <div>
                        <dt>{COPY.referenceDuration}</dt>
                        <dd>{secondBilling.inputSecondsText}</dd>
                      </div>
                    )}
                    <div>
                      <dt>{COPY.unitPrice}</dt>
                      <dd>{secondBilling.rateText}</dd>
                    </div>
                    <div>
                      <dt>{COPY.billedTokens}</dt>
                      <dd>{secondBilling.totalTokensText}</dd>
                    </div>
                  </>
                ) : (
                  <>
                    <div>
                      <dt>{COPY.unitPrice}</dt>
                      <dd>{secondBilling.rateText}</dd>
                    </div>
                    {secondBilling.hasSplit ? (
                      <>
                        {secondBilling.outputSeconds > 0 && (
                          <div>
                            <dt>{COPY.outputDuration}</dt>
                            <dd>{secondBilling.outputSecondsText}</dd>
                          </div>
                        )}
                        <div>
                          <dt>{COPY.referenceDuration}</dt>
                          <dd>{secondBilling.inputSecondsText}</dd>
                        </div>
                        <div>
                          <dt>{COPY.totalDuration}</dt>
                          <dd>{secondBilling.totalSecondsText}</dd>
                        </div>
                      </>
                    ) : (
                      <div>
                        <dt>{COPY.billedDuration}</dt>
                        <dd>{secondBilling.totalSecondsText}</dd>
                      </div>
                    )}
                  </>
                )}
                {usage.state === TASK_USAGE_COMPLETED &&
                  usage.charged > 0 &&
                  secondBilling.formulaText && (
                  <div>
                    <dt>{COPY.formula}</dt>
                    <dd className='workspace-task-detail-formula'>
                      {secondBilling.formulaText}
                    </dd>
                  </div>
                )}
              </>
            )}
            <div><dt>{COPY.reserve}</dt><dd>{formatEnterpriseTaskCost(usage.reserved)}</dd></div>
            {usage.state !== TASK_USAGE_PENDING && usage.adjustment !== 0 && (
              <div><dt>{usage.adjustment > 0 ? COPY.extra : COPY.return}</dt><dd>{formatEnterpriseTaskCost(Math.abs(usage.adjustment))}</dd></div>
            )}
            <div className='workspace-task-detail-final'>
              <dt>{usage.state === TASK_USAGE_PENDING ? COPY.awaiting : COPY.final}</dt>
              <dd>{usage.state === TASK_USAGE_PENDING ? '—' : usage.state === TASK_USAGE_FAILED ? COPY.refunded : formatEnterpriseTaskCost(usage.charged)}</dd>
            </div>
          </dl>
        </div>
        <div className='workspace-task-detail-group'>
          <h3>{IS_GLOBAL_EN ? 'Task details' : '任务信息'}</h3>
          <dl className='workspace-task-detail-fields'>
            <div>
              <dt>{COPY.taskId}</dt>
              <dd className='workspace-task-detail-id'>
                <code>{taskId || COPY.none}</code>
                {taskId && <button type='button' className='global-row-action' aria-label={IS_GLOBAL_EN ? `Copy ${COPY.taskId}` : `复制${COPY.taskId}`} onClick={async () => { if (await copy(taskId)) showSuccess(IS_GLOBAL_EN ? 'Task ID copied' : '任务编号已复制'); }}>{COPY.copy}</button>}
              </dd>
            </div>
            {tokenName && (
              <div>
                <dt>{COPY.apiKey}</dt>
                <dd>{tokenName}</dd>
              </div>
            )}
            {timingItems.map((item) => (
              <div key={item.key}>
                <dt>{item.key}</dt>
                <dd className='tabular-nums'>{item.value}</dd>
              </div>
            ))}
            {resultUrl && (
              <div>
                <dt>{COPY.result}</dt>
                <dd>
                  {record.result_media_type === 'image' ? (
                    <TaskImagePreview src={resultUrl} />
                  ) : (
                    <a href={resultUrl} target='_blank' rel='noopener noreferrer'>
                      {COPY.preview}
                    </a>
                  )}
                </dd>
              </div>
            )}
          </dl>
        </div>
      </div>
      {reason && <p className='workspace-task-detail-error'><span>{COPY.reason}</span>{reason}</p>}

    </section>
  );
};

export const GlobalTaskView = ({
  tasks = [],
  summary,
  summaryLoading,
  summaryError = false,
  appliedTaskId = '',
  loading = false,
  error = false,
  page = 1,
  pageSize = 20,
  total = 0,
  taskId = '',
  onTaskIdChange,
  onApply,
  onReset,
  onRefresh,
  onPageChange,
}) => {
  const [expanded, setExpanded] = useState(() => new Set());
  const [nowUnix, setNowUnix] = useState(() => Math.floor(Date.now() / 1000));
  const hasInFlight = tasks.some(isTaskInFlight);
  useEffect(() => setExpanded(new Set()), [tasks]);
  useEffect(() => {
    if (!hasInFlight) return undefined;
    setNowUnix(Math.floor(Date.now() / 1000));
    const timer = window.setInterval(() => {
      setNowUnix(Math.floor(Date.now() / 1000));
    }, 15_000);
    return () => window.clearInterval(timer);
  }, [hasInFlight]);
  const toggle = (id) =>
    setExpanded((current) => {
      const next = new Set(current);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });

  const showSummary = !error && (summary !== undefined || summaryError);
  const isSummaryLoading = summaryLoading ?? loading;
  const completedCount = Number(summary?.completed_count || 0);
  const pendingCount = Number(summary?.pending_count || 0);
  const failedCount = Number(summary?.failed_count || 0);
  const totalCount =
    summary && Number.isFinite(Number(summary.total_count))
      ? Number(summary.total_count)
      : Number(total || 0);
  const scopeText = String(appliedTaskId || '').trim()
    ? COPY.filteredRangeLabel
    : COPY.defaultRangeLabel;
  const summaryItems = showSummary
    ? [
        {
          key: 'charged',
          label: COPY.summaryCharged,
          value:
            isSummaryLoading || summaryError || summary == null
              ? '—'
              : formatEnterpriseTaskCost(summary.charged_quota),
          detail:
            !isSummaryLoading && summaryError
              ? COPY.summaryError
              : !isSummaryLoading && completedCount > 0
                ? IS_GLOBAL_EN ? `${completedCount.toLocaleString('en-US')} settled` : `已结算 ${completedCount.toLocaleString('zh-CN')} 条`
                : '',
          primary: true,
          error: !isSummaryLoading && summaryError,
        },
        {
          key: 'pending',
          label: COPY.summaryPending,
          value:
            isSummaryLoading || summaryError || summary == null
              ? '—'
              : formatEnterpriseTaskCost(summary.pending_reserved_quota),
          detail:
            !isSummaryLoading && !summaryError && pendingCount > 0
              ? IS_GLOBAL_EN ? `${pendingCount.toLocaleString('en-US')} pending` : `${pendingCount.toLocaleString('zh-CN')} 条待结算`
              : '',
        },
        {
          key: 'total',
          label: COPY.summaryTotal,
          value:
            loading && isSummaryLoading
              ? '—'
              : IS_GLOBAL_EN ? `${totalCount.toLocaleString('en-US')}` : `${totalCount.toLocaleString('zh-CN')} 条`,
          detail:
            !isSummaryLoading && !summaryError && failedCount > 0
              ? IS_GLOBAL_EN ? `${scopeText} · ${failedCount.toLocaleString('en-US')} refunded` : `${scopeText} · 失败退回 ${failedCount.toLocaleString('zh-CN')} 条`
              : scopeText,
        },
      ]
    : [];

  return (
    <main className='global-console-page global-usage-page global-task-page'>
      <div className='global-console-shell global-console-shell--compact'>
        <section className='global-workspace' aria-labelledby='task-title'>
          <header className='global-workspace-header'>
            <div className='global-workspace-title'>
              <h1 id='task-title'>{COPY.title}</h1>
            </div>
            <div className='global-workspace-actions'>
              <button
                className='global-button global-refresh-button'
                type='button'
                aria-label={COPY.refresh}
                title={COPY.refresh}
                onClick={onRefresh}
                disabled={loading}
              >
                <RefreshCw
                  aria-hidden='true'
                  className={loading ? 'global-refresh-icon--spinning' : ''}
                />
                <span>{loading ? (IS_GLOBAL_EN ? 'Refreshing…' : '正在刷新…') : (IS_GLOBAL_EN ? 'Refresh' : '刷新')}</span>
              </button>
            </div>
          </header>
          <div className='global-workspace-content'>
            <section className='global-data-surface' aria-live='polite'>
              <form
                className='global-usage-filters'
                onSubmit={(event) => {
                  event.preventDefault();
                  onApply?.();
                }}
              >
                <label>
                  <input
                    value={taskId}
                    onChange={(event) => onTaskIdChange?.(event.target.value)}
                    placeholder={COPY.taskId}
                    aria-label={COPY.taskId}
                  />
                </label>
                <div className='global-usage-filter-actions'>
                  <button
                    className='global-button'
                    type='submit'
                    disabled={loading}
                  >
                    {COPY.apply}
                  </button>
                  <button
                    className='global-button secondary'
                    type='button'
                    disabled={loading}
                    onClick={onReset}
                  >
                    {COPY.reset}
                  </button>
                </div>
              </form>
              {showSummary ? (
                <RecordSummaryStrip
                  ariaLabel={COPY.summaryAria}
                  items={summaryItems}
                />
              ) : null}
              <div className='global-usage-head' aria-hidden='true'>
                <span>{COPY.time}</span>
                <span>{COPY.model}</span>
                <span>{COPY.status}</span>
                <span>{COPY.cost}</span>
                <span>{COPY.result}</span>
                <span />
              </div>
              {loading ? (
                <FeedbackState kind='loading' title={COPY.loading} />
              ) : error ? (
                <FeedbackState kind='error' title={typeof error === 'string' ? error : COPY.loadError} onRetry={onRefresh} />
              ) : tasks.length === 0 ? (
                <FeedbackState title={COPY.emptyTitle}>{COPY.empty}</FeedbackState>
              ) : (
                <div className='global-usage-list'>
                  {tasks.map((record) => {
                    const usage = taskLogUsageFromRecord(record);
                    const timing = taskLogTimingBreakdown(record, nowUnix);
                    const isOpen = expanded.has(record.id);
                    const receiptId = `task-receipt-${record.id}`;
                    const statusSubline = timing.isQueued && timing.queueSeconds != null
                      ? IS_GLOBAL_EN ? `Queued ${formatTaskDuration(timing.queueSeconds, { en: true })}` : `已排队 ${formatTaskDuration(timing.queueSeconds)}`
                      : timing.isInFlight && record.status === 'IN_PROGRESS'
                        ? [
                            record.progress ? progressLabel(record.progress) : '',
                            timing.queueSeconds != null && timing.queueSeconds > 0
                              ? IS_GLOBAL_EN ? `Waited ${formatTaskDuration(timing.queueSeconds, { en: true })}` : `曾排队 ${formatTaskDuration(timing.queueSeconds)}`
                              : '',
                            timing.runSeconds != null
                              ? IS_GLOBAL_EN ? `Ran ${formatTaskDuration(timing.runSeconds, { en: true })}` : `已执行 ${formatTaskDuration(timing.runSeconds)}`
                              : '',
                          ]
                            .filter(Boolean)
                            .join(' · ')
                        : timing.isInFlight && record.progress
                          ? progressLabel(record.progress)
                          : '';
                    return (
                      <div className='global-usage-item' key={record.id}>
                        <article
                          className='global-usage-row'
                          data-expanded={isOpen ? 'true' : 'false'}
                          onClick={(event) => {
                            if (shouldToggleFromRowClick(event))
                              toggle(record.id);
                          }}
                        >
                          <span data-label={COPY.time}>
                            {formatTime(record.submit_time)}
                          </span>
                          <span
                            data-label={COPY.model}
                            className='global-task-identity'
                          >
                            <span className='global-task-model'>
                              {taskLogModelName(record) ||
                                taskLogTypeLabel(record, { en: IS_GLOBAL_EN })}
                            </span>
                            {taskLogModelName(record) ? (
                              <small className='global-task-kind'>
                                {taskLogTypeLabel(record, { en: IS_GLOBAL_EN })}
                              </small>
                            ) : null}
                          </span>
                          <strong data-label={COPY.status}>
                            {statusLabel(record.status)}
                            {statusSubline ? (
                              <small className='global-task-kind tabular-nums'>
                                {statusSubline}
                              </small>
                            ) : null}
                          </strong>
                          <b data-label={COPY.cost}>{costLabel(usage)}</b>
                          <span data-label={COPY.result}>
                            {taskLogResultUrl(record) &&
                            record.result_media_type === 'image' ? (
                              <TaskImagePreview
                                src={taskLogResultUrl(record)}
                              />
                            ) : taskLogResultUrl(record) ? (
                              <a
                                href={taskLogResultUrl(record)}
                                target='_blank'
                                rel='noopener noreferrer'
                                onClick={(event) => event.stopPropagation()}
                              >
                                {COPY.preview}
                              </a>
                            ) : (
                              taskLogResultLabel(record, { en: IS_GLOBAL_EN })
                            )}
                          </span>
                          <button
                            type='button'
                            className='global-usage-toggle'
                            aria-expanded={isOpen}
                            aria-controls={receiptId}
                            onClick={() => toggle(record.id)}
                          >
                            <DisclosureIcon />
                            <span className='global-usage-toggle-text'>
                              {isOpen ? COPY.hide : COPY.show}
                            </span>
                          </button>
                        </article>
                        {isOpen ? (
                          <GlobalTaskReceipt id={receiptId} record={record} nowUnix={nowUnix} />
                        ) : null}
                      </div>
                    );
                  })}
                </div>
              )}
              <RecordPagination total={total} page={page} pageSize={pageSize}
                loading={loading} onPageChange={onPageChange} copy={COPY} />
            </section>
          </div>
        </section>
      </div>
    </main>
  );
};

const GlobalTask = () => {
  const loadVersion = useRef(0);
  const summaryVersion = useRef(0);
  const [taskId, setTaskId] = useState('');
  const [appliedTaskId, setAppliedTaskId] = useState('');
  const [tasks, setTasks] = useState([]);
  const [summary, setSummary] = useState(null);
  const [summaryLoading, setSummaryLoading] = useState(true);
  const [summaryError, setSummaryError] = useState(false);
  const [page, setPage] = useState(1);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState(false);
  const pageSize = 20;

  const loadSummary = (id, startTimestamp, endTimestamp) => {
    const version = ++summaryVersion.current;
    setSummaryLoading(true);
    setSummaryError(false);
    const statParams = new URLSearchParams({
      task_id: id || '',
      start_timestamp: String(startTimestamp),
      end_timestamp: String(endTimestamp),
    });
    API.get(`/api/task/self/stat?${statParams.toString()}`)
      .then((statResponse) => {
        if (version !== summaryVersion.current) return;
        if (
          statResponse?.data?.success &&
          statResponse.data?.data &&
          Number.isFinite(Number(statResponse.data.data.charged_quota))
        ) {
          setSummary(statResponse.data.data);
          setSummaryError(false);
        } else {
          setSummary(null);
          setSummaryError(true);
        }
      })
      .catch(() => {
        if (version !== summaryVersion.current) return;
        setSummary(null);
        setSummaryError(true);
      })
      .finally(() => {
        if (version === summaryVersion.current) {
          setSummaryLoading(false);
        }
      });
  };

  const load = async (
    nextPage = 1,
    id = appliedTaskId,
    { refreshSummary = true } = {},
  ) => {
    const trimmedId = String(id || '').trim();
    const version = ++loadVersion.current;
    setLoading(true);
    setError(false);
    const now = Math.floor(Date.now() / 1000);
    const startTimestamp = now - 30 * 24 * 60 * 60;
    const endTimestamp = now + 3600;
    const params = new URLSearchParams({
      p: String(nextPage),
      page_size: String(pageSize),
      task_id: trimmedId,
      start_timestamp: String(startTimestamp),
      end_timestamp: String(endTimestamp),
    });
    if (refreshSummary) {
      loadSummary(trimmedId, startTimestamp, endTimestamp);
    }
    try {
      const response = await API.get(`/api/task/self?${params.toString()}`);
      if (version !== loadVersion.current) return;
      if (!response.data?.success) {
        throw new Error(response.data?.message || COPY.loadError);
      }
      const payload = response.data.data || {};
      setTasks(normalizePageItems(payload));
      setTotal(Number(payload.total || 0));
      setPage(Number(payload.page || nextPage));
    } catch (err) {
      if (version !== loadVersion.current) return;
      summaryVersion.current++;
      setTasks([]);
      setTotal(0);
      setSummary(null);
      setSummaryLoading(false);
      setSummaryError(false);
      setError(err.message || COPY.loadError);
    } finally {
      if (version === loadVersion.current) setLoading(false);
    }
  };

  useEffect(() => {
    load(1, '', { refreshSummary: true });
    return () => {
      loadVersion.current++;
      summaryVersion.current++;
    };
  }, []);

  return (
    <GlobalTaskView
      tasks={tasks}
      summary={summary}
      summaryLoading={summaryLoading}
      summaryError={summaryError}
      appliedTaskId={appliedTaskId}
      loading={loading}
      error={error}
      page={page}
      pageSize={pageSize}
      total={total}
      taskId={taskId}
      onTaskIdChange={setTaskId}
      onApply={() => {
        const trimmed = String(taskId || '').trim();
        setTaskId(trimmed);
        setAppliedTaskId(trimmed);
        load(1, trimmed, { refreshSummary: true });
      }}
      onReset={() => {
        setTaskId('');
        setAppliedTaskId('');
        load(1, '', { refreshSummary: true });
      }}
      onRefresh={() => load(page, appliedTaskId, { refreshSummary: true })}
      onPageChange={(next) =>
        load(next, appliedTaskId, { refreshSummary: false })
      }
    />
  );
};

export default GlobalTask;
