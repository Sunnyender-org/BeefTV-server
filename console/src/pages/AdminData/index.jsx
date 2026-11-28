/*
Copyright (C) 2025 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.
*/

import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { DatePicker } from '@douyinfe/semi-ui';
import { VChart } from '@visactor/react-vchart';
import { ArrowDown, ArrowUp, BarChart3, RefreshCw, Search, X } from 'lucide-react';
import { API } from '../../helpers';
import {
  CHART_TABS,
  OTHER_SERIES_COLOR,
  TIME_PRESETS,
  buildAdminDataModel,
  formatCny,
  formatCount,
  formatShare,
  formatTokens,
  formatUnitCny,
  resolveTimeRange,
} from './admin-data-view-model';
import './admin-data.css';

function useIsDarkTheme() {
  const readDark = () => {
    if (typeof document === 'undefined') return false;
    return (
      document.documentElement.classList.contains('dark') ||
      document.body.getAttribute('theme-mode') === 'dark'
    );
  };
  const [dark, setDark] = useState(readDark);
  useEffect(() => {
    if (typeof MutationObserver === 'undefined') return undefined;
    const sync = () => setDark(readDark());
    const observer = new MutationObserver(sync);
    observer.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['class'],
    });
    observer.observe(document.body, {
      attributes: true,
      attributeFilter: ['theme-mode'],
    });
    return () => observer.disconnect();
  }, []);
  return dark;
}

function chartPalette(dark) {
  return dark
    ? {
        axisText: '#9ca3af',
        axisLine: 'rgba(255,255,255,0.14)',
        grid: 'rgba(255,255,255,0.08)',
        legendText: '#d1d5db',
      }
    : {
        axisText: '#626b78',
        axisLine: 'rgba(15,23,42,0.14)',
        grid: 'rgba(15,23,42,0.08)',
        legendText: '#334155',
      };
}

function formatAxisCny(value) {
  const num = Number(value || 0);
  if (!Number.isFinite(num)) return '¥0';
  return num < 0 ? `-¥${Math.abs(num)}` : `¥${num}`;
}

function buildChartSpec(activeTab, vm, dark) {
  const theme = chartPalette(dark);
  const baseAxes = (yFormatter) => [
    {
      orient: 'bottom',
      label: { style: { fill: theme.axisText, fontSize: 11 } },
      domainLine: { style: { stroke: theme.axisLine } },
      tick: { visible: false },
    },
    {
      orient: 'left',
      label: {
        formatMethod: yFormatter,
        style: { fill: theme.axisText, fontSize: 11 },
      },
      domainLine: { visible: false },
      grid: { visible: true, style: { stroke: theme.grid, lineDash: [4, 4] } },
    },
  ];

  const legend = {
    visible: true,
    orient: 'bottom',
    position: 'start',
    maxRow: 2,
    item: { label: { style: { fill: theme.legendText, fontSize: 12 } } },
  };

  if (activeTab === 'cost_distribution') {
    if (!vm.costDistributionSeries.length) return null;
    return {
      type: 'bar',
      background: 'transparent',
      data: [{ id: 'cost-dist', values: vm.costDistributionSeries }],
      xField: 'time',
      yField: 'value',
      seriesField: 'model',
      stack: true,
      color: { specified: vm.modelColorMap },
      bar: { style: { cornerRadius: [2, 2, 0, 0] } },
      axes: baseAxes(formatAxisCny),
      legends: legend,
      tooltip: {
        visible: true,
        dimension: {
          content: [
            {
              key: (datum) => datum.model,
              value: (datum) => `${formatCny(datum.value)}（${formatCount(datum.calls)} 次）`,
            },
          ],
        },
      },
    };
  }

  if (activeTab === 'cost_trend') {
    if (!vm.costTrendSeries.length) return null;
    return {
      type: 'area',
      background: 'transparent',
      data: [{ id: 'cost-trend', values: vm.costTrendSeries }],
      xField: 'time',
      yField: 'value',
      color: ['#2563EB'],
      line: { style: { lineWidth: 2 } },
      area: { style: { fillOpacity: dark ? 0.22 : 0.14 } },
      point: { visible: vm.costTrendSeries.length <= 36, style: { size: 5 } },
      axes: baseAxes(formatAxisCny),
      legends: { visible: false },
      tooltip: {
        visible: true,
        dimension: {
          content: [
            { key: () => '净消耗', value: (datum) => formatCny(datum.value) },
            { key: () => '调用次数', value: (datum) => `${formatCount(datum.calls)} 次` },
          ],
        },
      },
    };
  }

  if (activeTab === 'calls_distribution') {
    if (!vm.callsDistributionSeries.length) return null;
    return {
      type: 'bar',
      background: 'transparent',
      data: [{ id: 'calls-dist', values: vm.callsDistributionSeries }],
      xField: 'time',
      yField: 'value',
      seriesField: 'model',
      stack: true,
      color: { specified: vm.modelColorMap },
      bar: { style: { cornerRadius: [2, 2, 0, 0] } },
      axes: baseAxes((v) => formatCount(v)),
      legends: legend,
      tooltip: {
        visible: true,
        dimension: {
          content: [
            {
              key: (datum) => datum.model,
              value: (datum) => `${formatCount(datum.value)} 次`,
            },
          ],
        },
      },
    };
  }

  if (activeTab === 'calls_ranking') {
    if (!vm.callsRankingSeries.length) return null;
    return {
      type: 'bar',
      direction: 'horizontal',
      background: 'transparent',
      data: [{ id: 'calls-rank', values: [...vm.callsRankingSeries].reverse() }],
      yField: 'model',
      xField: 'value',
      color: ['#0D9488'],
      bar: { style: { cornerRadius: [0, 4, 4, 0] } },
      axes: [
        {
          orient: 'left',
          label: { style: { fill: theme.legendText, fontSize: 12 } },
          domainLine: { style: { stroke: theme.axisLine } },
          tick: { visible: false },
        },
        {
          orient: 'bottom',
          label: {
            formatMethod: (v) => formatCount(v),
            style: { fill: theme.axisText, fontSize: 11 },
          },
          domainLine: { visible: false },
          grid: { visible: true, style: { stroke: theme.grid, lineDash: [4, 4] } },
        },
      ],
      legends: { visible: false },
      tooltip: {
        visible: true,
        mark: {
          title: { value: (datum) => datum.model },
          content: [
            { key: () => '调用次数', value: (datum) => `${formatCount(datum.value)} 次` },
            { key: () => '净消耗', value: (datum) => formatCny(datum.cny) },
          ],
        },
      },
    };
  }

  if (activeTab === 'user_cost_ranking') {
    if (!vm.userCostRankingSeries.length) return null;
    return {
      type: 'bar',
      direction: 'horizontal',
      background: 'transparent',
      data: [{ id: 'user-rank', values: [...vm.userCostRankingSeries].reverse() }],
      yField: 'username',
      xField: 'value',
      color: ['#EA580C'],
      bar: { style: { cornerRadius: [0, 4, 4, 0] } },
      axes: [
        {
          orient: 'left',
          label: { style: { fill: theme.legendText, fontSize: 12 } },
          domainLine: { style: { stroke: theme.axisLine } },
          tick: { visible: false },
        },
        {
          orient: 'bottom',
          label: {
            formatMethod: formatAxisCny,
            style: { fill: theme.axisText, fontSize: 11 },
          },
          domainLine: { visible: false },
          grid: { visible: true, style: { stroke: theme.grid, lineDash: [4, 4] } },
        },
      ],
      legends: { visible: false },
      tooltip: {
        visible: true,
        mark: {
          title: { value: (datum) => datum.username },
          content: [
            { key: () => '净消耗', value: (datum) => formatCny(datum.value) },
            { key: () => '调用次数', value: (datum) => `${formatCount(datum.calls)} 次` },
          ],
        },
      },
    };
  }

  if (activeTab === 'user_cost_trend') {
    if (!vm.userCostTrendSeries.length) return null;
    return {
      type: 'line',
      background: 'transparent',
      data: [{ id: 'user-trend', values: vm.userCostTrendSeries }],
      xField: 'time',
      yField: 'value',
      seriesField: 'username',
      color: { specified: vm.userColorMap },
      line: { style: { lineWidth: 2 } },
      point: { visible: false },
      axes: baseAxes(formatAxisCny),
      legends: legend,
      tooltip: {
        visible: true,
        dimension: {
          content: [
            {
              key: (datum) => datum.username,
              value: (datum) => `${formatCny(datum.value)}（${formatCount(datum.calls)} 次）`,
            },
          ],
        },
      },
    };
  }

  return null;
}

function SortHeader({ label, field, sortState, onSort, alignRight = false }) {
  const active = sortState.field === field;
  const Icon = sortState.order === 'asc' ? ArrowUp : ArrowDown;
  return (
    <th className={alignRight ? 'is-num' : ''}>
      <button
        type='button'
        className='admin-data-sort-btn'
        onClick={() => onSort(field)}
      >
        <span>{label}</span>
        {active ? <Icon size={13} aria-hidden='true' /> : null}
      </button>
    </th>
  );
}

export default function AdminDataOverview() {
  const dark = useIsDarkTheme();
  const initialRange = useMemo(() => resolveTimeRange('today'), []);

  const [preset, setPreset] = useState('today');
  const [range, setRange] = useState({ start: initialRange.start, end: initialRange.end });
  const [granularity, setGranularity] = useState(initialRange.defaultGranularity);
  const [activeChartTab, setActiveChartTab] = useState('cost_distribution');
  const [activeTableTab, setActiveTableTab] = useState('models');
  const [usernameDraft, setUsernameDraft] = useState('');
  const [selectedUser, setSelectedUser] = useState('');
  const [selectedModel, setSelectedModel] = useState('');
  const [tableFilter, setTableFilter] = useState('');
  const [modelSort, setModelSort] = useState({ field: 'cny', order: 'desc' });
  const [userSort, setUserSort] = useState({ field: 'cny', order: 'desc' });

  const [modelRows, setModelRows] = useState([]);
  const [userRows, setUserRows] = useState([]);
  const [loading, setLoading] = useState(true);
  const [hasLoaded, setHasLoaded] = useState(false);
  const [error, setError] = useState('');

  const requestSeqRef = useRef(0);

  const loadData = useCallback(async (startTs, endTs, username) => {
    const seq = ++requestSeqRef.current;
    setLoading(true);
    setError('');
    try {
      const modelParams = new URLSearchParams({
        start_timestamp: String(startTs),
        end_timestamp: String(endTs),
      });
      if (username) {
        modelParams.set('username', username);
      }
      const userParams = new URLSearchParams({
        start_timestamp: String(startTs),
        end_timestamp: String(endTs),
      });
      const [modelRes, userRes] = await Promise.all([
        API.get(`/api/data/?${modelParams.toString()}`),
        API.get(`/api/data/users?${userParams.toString()}`),
      ]);
      if (seq !== requestSeqRef.current) return;
      if (!modelRes?.data?.success) {
        throw new Error(modelRes?.data?.message || '读取模型消耗数据失败');
      }
      if (!userRes?.data?.success) {
        throw new Error(userRes?.data?.message || '读取用户消耗数据失败');
      }
      setModelRows(Array.isArray(modelRes.data.data) ? modelRes.data.data : []);
      setUserRows(Array.isArray(userRes.data.data) ? userRes.data.data : []);
      setHasLoaded(true);
    } catch (err) {
      if (seq !== requestSeqRef.current) return;
      setError(err?.message || '加载数据概览失败，请稍后重试');
    } finally {
      if (seq === requestSeqRef.current) {
        setLoading(false);
      }
    }
  }, []);

  useEffect(() => {
    loadData(range.start, range.end, selectedUser);
  }, [loadData, range.start, range.end, selectedUser]);

  const handlePreset = (nextPreset) => {
    const resolved = resolveTimeRange(nextPreset);
    setPreset(nextPreset);
    setRange({ start: resolved.start, end: resolved.end });
    setGranularity(resolved.defaultGranularity);
  };

  const handleCustomRange = (dates) => {
    if (!Array.isArray(dates) || dates.length !== 2 || !dates[0] || !dates[1]) return;
    const startSec = Math.floor(new Date(dates[0]).getTime() / 1000);
    const endSec = Math.floor(new Date(dates[1]).getTime() / 1000);
    if (!Number.isFinite(startSec) || !Number.isFinite(endSec) || endSec <= startSec) return;
    setPreset('custom');
    setRange({ start: startSec, end: endSec });
    setGranularity(endSec - startSec > 48 * 3600 ? 'day' : 'hour');
  };

  const handleUserSearch = (event) => {
    event.preventDefault();
    setSelectedUser(usernameDraft.trim());
  };

  const handleToggleSort = (target) => (field) => {
    const setter = target === 'models' ? setModelSort : setUserSort;
    setter((prev) =>
      prev.field === field
        ? { field, order: prev.order === 'desc' ? 'asc' : 'desc' }
        : { field, order: 'desc' },
    );
  };

  const vm = useMemo(
    () =>
      buildAdminDataModel({
        modelRows,
        userRows,
        granularity,
        selectedModel,
        selectedUser,
        modelSort,
        userSort,
      }),
    [modelRows, userRows, granularity, selectedModel, selectedUser, modelSort, userSort],
  );

  const chartSpec = useMemo(
    () => buildChartSpec(activeChartTab, vm, dark),
    [activeChartTab, vm, dark],
  );

  const keyword = tableFilter.trim().toLowerCase();
  const visibleModelRows = useMemo(
    () =>
      keyword
        ? vm.modelTable.filter((row) => row.modelName.toLowerCase().includes(keyword))
        : vm.modelTable,
    [vm.modelTable, keyword],
  );
  const visibleUserRows = useMemo(
    () =>
      keyword
        ? vm.userTable.filter((row) => row.username.toLowerCase().includes(keyword))
        : vm.userTable,
    [vm.userTable, keyword],
  );

  const pickerValue = useMemo(
    () => [new Date(range.start * 1000), new Date(range.end * 1000)],
    [range.start, range.end],
  );

  return (
    <div className='admin-data-page'>
      <div className='admin-data-header'>
        <div>
          <h1 className='admin-data-title'>数据概览</h1>
          <p className='admin-data-subtitle'>
            全站模型与用户净消耗分析（已扣减失败与差额退款，不含非 BeefTV 市场历史数据）
          </p>
        </div>
        <button
          type='button'
          className='admin-data-btn'
          onClick={() => loadData(range.start, range.end, selectedUser)}
          disabled={loading}
        >
          <RefreshCw size={14} aria-hidden='true' />
          <span>{loading ? '刷新中...' : '刷新'}</span>
        </button>
      </div>

      <div className='admin-data-toolbar'>
        <div className='admin-data-segmented' role='group' aria-label='快捷时间范围'>
          {TIME_PRESETS.map((item) => (
            <button
              key={item.key}
              type='button'
              className={`admin-data-seg-btn${preset === item.key ? ' is-active' : ''}`}
              onClick={() => handlePreset(item.key)}
            >
              {item.label}
            </button>
          ))}
        </div>

        <DatePicker
          type='dateTimeRange'
          value={pickerValue}
          onChange={handleCustomRange}
          format='yyyy-MM-dd HH:mm'
          style={{ width: 364, maxWidth: '100%' }}
          insetInput
        />

        <div className='admin-data-segmented' role='group' aria-label='聚合粒度'>
          <button
            type='button'
            className={`admin-data-seg-btn${granularity === 'hour' ? ' is-active' : ''}`}
            onClick={() => setGranularity('hour')}
          >
            按小时
          </button>
          <button
            type='button'
            className={`admin-data-seg-btn${granularity === 'day' ? ' is-active' : ''}`}
            onClick={() => setGranularity('day')}
          >
            按天
          </button>
        </div>

        <form className='admin-data-user-form' onSubmit={handleUserSearch}>
          <input
            type='text'
            className='admin-data-input'
            placeholder='按用户名下钻分析...'
            value={usernameDraft}
            onChange={(e) => setUsernameDraft(e.target.value)}
            aria-label='按用户名筛选'
          />
          <button type='submit' className='admin-data-btn'>
            <Search size={14} aria-hidden='true' />
            <span>查询</span>
          </button>
        </form>
      </div>

      {selectedUser || selectedModel ? (
        <div className='admin-data-chips'>
          {selectedUser ? (
            <span className='admin-data-chip'>
              <span>用户：{selectedUser}</span>
              <button
                type='button'
                aria-label='清除用户筛选'
                onClick={() => {
                  setSelectedUser('');
                  setUsernameDraft('');
                }}
              >
                <X size={13} />
              </button>
            </span>
          ) : null}
          {selectedModel ? (
            <span className='admin-data-chip'>
              <span>图表已筛选模型：{selectedModel}</span>
              <button
                type='button'
                aria-label='清除模型筛选'
                onClick={() => setSelectedModel('')}
              >
                <X size={13} />
              </button>
            </span>
          ) : null}
        </div>
      ) : null}

      {error ? (
        <div className='workspace-inline-error' role='alert'>
          {error}
        </div>
      ) : null}

      <section className='admin-data-kpis' aria-label='核心消耗指标'>
        <div className='admin-data-kpi'>
          <div className='admin-data-kpi-label'>净消耗总额</div>
          <div className='admin-data-kpi-value'>
            {hasLoaded ? formatCny(vm.summary.totalCny) : '—'}
          </div>
          <div className='admin-data-kpi-sub'>
            {selectedUser ? `仅统计用户 ${selectedUser}` : `覆盖 ${vm.summary.modelCount} 个活跃模型`}
          </div>
        </div>
        <div className='admin-data-kpi'>
          <div className='admin-data-kpi-label'>总调用次数</div>
          <div className='admin-data-kpi-value'>
            {hasLoaded ? formatCount(vm.summary.totalCalls) : '—'}
          </div>
          <div className='admin-data-kpi-sub'>
            Token 用量 {hasLoaded ? formatTokens(vm.summary.totalTokens) : '—'}
          </div>
        </div>
        <div className='admin-data-kpi'>
          <div className='admin-data-kpi-label'>活跃消耗用户</div>
          <div className='admin-data-kpi-value'>
            {hasLoaded ? formatCount(vm.summary.activeUsers) : '—'}
          </div>
          <div className='admin-data-kpi-sub'>
            {hasLoaded && vm.summary.activeUsers > 0
              ? `人均 ${formatCny(vm.summary.totalCny / vm.summary.activeUsers)}`
              : '所选时段内有消耗记录'}
          </div>
        </div>
        <div className='admin-data-kpi'>
          <div className='admin-data-kpi-label'>消耗最高模型</div>
          <div className='admin-data-kpi-value is-model'>
            {hasLoaded ? vm.summary.topModelName : '—'}
          </div>
          <div className='admin-data-kpi-sub'>
            {hasLoaded && vm.summary.topModelName !== '-'
              ? `${formatCny(vm.summary.topModelCny)} · 占 ${formatShare(vm.summary.topModelShare)}`
              : '暂无记录'}
          </div>
        </div>
      </section>

      <section className='admin-data-panel' aria-label='模型数据分析图表'>
        <div className='admin-data-panel-head'>
          <div className='admin-data-panel-title'>
            <BarChart3 size={16} aria-hidden='true' />
            <span>模型数据分析</span>
            <span className='admin-data-panel-meta'>
              {activeChartTab === 'cost_distribution' || activeChartTab === 'calls_distribution'
                ? '展示 Top 10 模型，其余自动合并为「其他」'
                : activeChartTab === 'user_cost_trend'
                  ? '展示 Top 8 消费用户趋势'
                  : ''}
            </span>
          </div>
          <div className='admin-data-view-tabs' role='tablist' aria-label='图表视图'>
            {CHART_TABS.map((tab) => (
              <button
                key={tab.key}
                type='button'
                role='tab'
                aria-selected={activeChartTab === tab.key}
                className={`admin-data-view-tab${activeChartTab === tab.key ? ' is-active' : ''}`}
                onClick={() => setActiveChartTab(tab.key)}
              >
                {tab.label}
              </button>
            ))}
          </div>
        </div>

        <div className='admin-data-chart-wrap'>
          {loading ? <div className='admin-data-loading-bar' aria-hidden='true' /> : null}
          {chartSpec ? (
            <VChart
              key={`${activeChartTab}-${granularity}-${dark ? 'dark' : 'light'}`}
              spec={chartSpec}
              option={{ mode: 'desktop-browser', autoFit: true }}
            />
          ) : (
            <div className='admin-data-chart-empty'>
              <span>{loading && !hasLoaded ? '正在加载消耗数据...' : '所选时间范围内暂无消耗记录'}</span>
            </div>
          )}
        </div>
      </section>

      <section className='admin-data-panel' aria-label='消耗明细排行'>
        <div className='admin-data-panel-head'>
          <div className='admin-data-segmented' role='tablist' aria-label='明细维度'>
            <button
              type='button'
              role='tab'
              aria-selected={activeTableTab === 'models'}
              className={`admin-data-seg-btn${activeTableTab === 'models' ? ' is-active' : ''}`}
              onClick={() => {
                setActiveTableTab('models');
                setTableFilter('');
              }}
            >
              模型明细 ({vm.modelTable.length})
            </button>
            <button
              type='button'
              role='tab'
              aria-selected={activeTableTab === 'users'}
              className={`admin-data-seg-btn${activeTableTab === 'users' ? ' is-active' : ''}`}
              onClick={() => {
                setActiveTableTab('users');
                setTableFilter('');
              }}
            >
              用户明细 ({vm.userTable.length})
            </button>
          </div>

          <div className='admin-data-table-controls'>
            <input
              type='text'
              className='admin-data-input'
              placeholder={activeTableTab === 'models' ? '过滤模型名称...' : '过滤用户名...'}
              value={tableFilter}
              onChange={(e) => setTableFilter(e.target.value)}
              aria-label={activeTableTab === 'models' ? '过滤模型名称' : '过滤用户名'}
            />
          </div>
        </div>

        <div className='admin-data-table-scroll'>
          {activeTableTab === 'models' ? (
            <table className='admin-data-table'>
              <thead>
                <tr>
                  <SortHeader label='模型' field='modelName' sortState={modelSort} onSort={handleToggleSort('models')} />
                  <SortHeader label='净消耗' field='cny' sortState={modelSort} onSort={handleToggleSort('models')} alignRight />
                  <th className='is-num'>占比</th>
                  <SortHeader label='调用次数' field='calls' sortState={modelSort} onSort={handleToggleSort('models')} alignRight />
                  <SortHeader label='均次消耗' field='avgCny' sortState={modelSort} onSort={handleToggleSort('models')} alignRight />
                  <SortHeader label='Token 用量' field='tokens' sortState={modelSort} onSort={handleToggleSort('models')} alignRight />
                  <th className='is-num'>操作</th>
                </tr>
              </thead>
              <tbody>
                {visibleModelRows.length === 0 ? (
                  <tr>
                    <td colSpan={7} style={{ textAlign: 'center', padding: '28px 12px', color: 'var(--global-dim)' }}>
                      {loading && !hasLoaded ? '正在加载模型明细...' : '暂无匹配的模型记录'}
                    </td>
                  </tr>
                ) : (
                  visibleModelRows.map((row) => {
                    const isPicked = selectedModel === row.modelName;
                    const color = vm.modelColorMap[row.modelName] || OTHER_SERIES_COLOR;
                    return (
                      <tr key={row.modelName} className={isPicked ? 'is-selected' : ''}>
                        <td>
                          <span className='admin-data-name-cell'>
                            <span className='admin-data-swatch' style={{ backgroundColor: color }} />
                            <span>{row.modelName}</span>
                          </span>
                        </td>
                        <td className='is-num'>{formatCny(row.cny)}</td>
                        <td className='is-num'>
                          <span className='admin-data-share-cell'>
                            <span className='admin-data-share-track' aria-hidden='true'>
                              <span
                                className='admin-data-share-fill'
                                style={{
                                  width: `${Math.max(row.share > 0 ? 3 : 0, Math.min(100, row.share * 100))}%`,
                                  backgroundColor: color,
                                }}
                              />
                            </span>
                            <span>{formatShare(row.share)}</span>
                          </span>
                        </td>
                        <td className='is-num'>{formatCount(row.calls)}</td>
                        <td className='is-num'>{formatUnitCny(row.avgCny)}</td>
                        <td className='is-num'>{formatTokens(row.tokens)}</td>
                        <td className='is-num'>
                          <span className='admin-data-row-actions'>
                            <button
                              type='button'
                              className={`admin-data-link-btn${isPicked ? ' is-active' : ''}`}
                              onClick={() => setSelectedModel(isPicked ? '' : row.modelName)}
                            >
                              {isPicked ? '取消筛选' : '只看此模型'}
                            </button>
                          </span>
                        </td>
                      </tr>
                    );
                  })
                )}
              </tbody>
            </table>
          ) : (
            <table className='admin-data-table'>
              <thead>
                <tr>
                  <SortHeader label='用户' field='username' sortState={userSort} onSort={handleToggleSort('users')} />
                  <SortHeader label='净消耗' field='cny' sortState={userSort} onSort={handleToggleSort('users')} alignRight />
                  <th className='is-num'>占比</th>
                  <SortHeader label='调用次数' field='calls' sortState={userSort} onSort={handleToggleSort('users')} alignRight />
                  <SortHeader label='均次消耗' field='avgCny' sortState={userSort} onSort={handleToggleSort('users')} alignRight />
                  <SortHeader label='Token 用量' field='tokens' sortState={userSort} onSort={handleToggleSort('users')} alignRight />
                  <th className='is-num'>操作</th>
                </tr>
              </thead>
              <tbody>
                {visibleUserRows.length === 0 ? (
                  <tr>
                    <td colSpan={7} style={{ textAlign: 'center', padding: '28px 12px', color: 'var(--global-dim)' }}>
                      {loading && !hasLoaded ? '正在加载用户明细...' : '暂无匹配的用户记录'}
                    </td>
                  </tr>
                ) : (
                  visibleUserRows.map((row) => {
                    const isPicked = selectedUser === row.username;
                    return (
                      <tr key={row.username} className={isPicked ? 'is-selected' : ''}>
                        <td>
                          <span className='admin-data-name-cell'>{row.username}</span>
                        </td>
                        <td className='is-num'>{formatCny(row.cny)}</td>
                        <td className='is-num'>
                          <span className='admin-data-share-cell'>
                            <span className='admin-data-share-track' aria-hidden='true'>
                              <span
                                className='admin-data-share-fill'
                                style={{
                                  width: `${Math.max(row.share > 0 ? 3 : 0, Math.min(100, row.share * 100))}%`,
                                }}
                              />
                            </span>
                            <span>{formatShare(row.share)}</span>
                          </span>
                        </td>
                        <td className='is-num'>{formatCount(row.calls)}</td>
                        <td className='is-num'>{formatUnitCny(row.avgCny)}</td>
                        <td className='is-num'>{formatTokens(row.tokens)}</td>
                        <td className='is-num'>
                          <span className='admin-data-row-actions'>
                            <button
                              type='button'
                              className={`admin-data-link-btn${isPicked ? ' is-active' : ''}`}
                              onClick={() => {
                                if (isPicked) {
                                  setSelectedUser('');
                                  setUsernameDraft('');
                                } else {
                                  setSelectedUser(row.username);
                                  setUsernameDraft(row.username);
                                  setActiveTableTab('models');
                                }
                              }}
                            >
                              {isPicked ? '取消下钻' : '看模型构成'}
                            </button>
                          </span>
                        </td>
                      </tr>
                    );
                  })
                )}
              </tbody>
            </table>
          )}
        </div>
      </section>
    </div>
  );
}
