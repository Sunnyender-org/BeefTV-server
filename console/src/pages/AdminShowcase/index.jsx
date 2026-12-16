import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { Popconfirm, Switch } from '@douyinfe/semi-ui';
import { ArrowDown, ArrowUp, Edit3, Film, Play, Plus, RefreshCw, Search, Trash2 } from 'lucide-react';
import { API, showError, showSuccess } from '../../helpers';
import ShowcaseEditorModal from './ShowcaseEditorModal';
import ShowcasePreviewModal from './ShowcasePreviewModal';
import {
  SHOWCASE_FILTER_CATEGORIES,
  filterAdminShowcaseCases,
  moveShowcaseCaseOrder,
} from './showcase-helpers';
import './AdminShowcase.css';

const STATUS_FILTERS = [
  { key: 'all', label: '全部状态' },
  { key: 'enabled', label: '已启用' },
  { key: 'disabled', label: '已下架' },
];

export function AdminShowcaseView({
  cases = [],
  loading = false,
  error = '',
  busyId = '',
  reordering = false,
  onRefresh,
  onToggleEnabled,
  onMoveOrder,
  onCreateCase,
  onUpdateCase,
  onDeleteCase,
}) {
  const [categoryFilter, setCategoryFilter] = useState('全部');
  const [statusFilter, setStatusFilter] = useState('all');
  const [searchQuery, setSearchQuery] = useState('');
  const [previewItem, setPreviewItem] = useState(null);
  const [editorState, setEditorState] = useState({ open: false, mode: 'create', item: null });
  const [submitting, setSubmitting] = useState(false);
  const [submitError, setSubmitError] = useState('');

  const visibleCases = useMemo(
    () =>
      filterAdminShowcaseCases(cases, {
        category: categoryFilter,
        status: statusFilter,
        query: searchQuery,
      }),
    [cases, categoryFilter, statusFilter, searchQuery],
  );

  const enabledCount = useMemo(
    () => cases.filter((item) => item.enabled).length,
    [cases],
  );

  const nextSortOrder = useMemo(() => {
    const maxOrder = cases.reduce(
      (max, item) => Math.max(max, Number(item.sortOrder) || 0),
      0,
    );
    return maxOrder + 10;
  }, [cases]);

  const fullIndexById = useMemo(() => {
    const map = new Map();
    cases.forEach((item, index) => {
      map.set(item.id, index);
    });
    return map;
  }, [cases]);

  const openCreateModal = () => {
    setSubmitError('');
    setEditorState({ open: true, mode: 'create', item: null });
  };

  const openEditModal = (item) => {
    setSubmitError('');
    setEditorState({ open: true, mode: 'edit', item });
  };

  const closeEditor = () => {
    if (submitting) return;
    setEditorState({ open: false, mode: 'create', item: null });
    setSubmitError('');
  };

  const handleEditorSubmit = async (payload, targetId) => {
    setSubmitting(true);
    setSubmitError('');
    try {
      if (editorState.mode === 'edit') {
        await onUpdateCase?.(targetId, payload);
      } else {
        await onCreateCase?.(payload);
      }
      setEditorState({ open: false, mode: 'create', item: null });
    } catch (err) {
      setSubmitError(err?.message || '保存失败，请检查输入后重试');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className='admin-showcase-page'>
      <header className='admin-showcase-header'>
        <div>
          <div className='admin-showcase-title-row'>
            <h1 className='admin-showcase-title'>案例墙管理</h1>
            <span className='admin-showcase-count'>
              共 {cases.length} 个案例 · 已启用 {enabledCount} 个
            </span>
          </div>
          <p className='admin-showcase-subtitle'>
            管理桌面端与网页版「一秒做同款」案例墙目录，支持新增、编辑、排序、上下架与成片预览。
          </p>
        </div>

        <div className='admin-showcase-header-actions'>
          <button
            type='button'
            className='admin-showcase-btn'
            onClick={() => onRefresh?.()}
            disabled={loading || reordering}
          >
            <RefreshCw size={15} aria-hidden='true' />
            <span>{loading ? '加载中...' : '刷新'}</span>
          </button>
          <button
            type='button'
            className='admin-showcase-btn is-primary'
            onClick={openCreateModal}
          >
            <Plus size={15} aria-hidden='true' />
            <span>新建案例</span>
          </button>
        </div>
      </header>

      <div className='admin-showcase-toolbar'>
        <div className='admin-showcase-filters'>
          <div className='admin-showcase-segmented' role='tablist' aria-label='案例分类筛选'>
            {SHOWCASE_FILTER_CATEGORIES.map((cat) => {
              const active = categoryFilter === cat;
              return (
                <button
                  key={cat}
                  type='button'
                  role='tab'
                  aria-selected={active}
                  className={`admin-showcase-seg-btn ${active ? 'is-active' : ''}`}
                  onClick={() => setCategoryFilter(cat)}
                >
                  {cat}
                </button>
              );
            })}
          </div>

          <div className='admin-showcase-segmented' role='tablist' aria-label='启用状态筛选'>
            {STATUS_FILTERS.map((opt) => {
              const active = statusFilter === opt.key;
              return (
                <button
                  key={opt.key}
                  type='button'
                  role='tab'
                  aria-selected={active}
                  className={`admin-showcase-seg-btn ${active ? 'is-active' : ''}`}
                  onClick={() => setStatusFilter(opt.key)}
                >
                  {opt.label}
                </button>
              );
            })}
          </div>
        </div>

        <div className='admin-showcase-search'>
          <Search size={14} className='admin-showcase-search-icon' aria-hidden='true' />
          <input
            type='search'
            className='admin-showcase-input'
            value={searchQuery}
            placeholder='搜索标题、ID、模型或 Skill'
            aria-label='搜索案例'
            onChange={(e) => setSearchQuery(e.target.value)}
          />
        </div>
      </div>

      {error ? (
        <div className='admin-showcase-banner-error' role='alert'>
          <span>{error}</span>
          <button type='button' className='admin-showcase-btn' onClick={() => onRefresh?.()}>
            重试
          </button>
        </div>
      ) : null}

      <section className='admin-showcase-panel' aria-label='案例目录列表'>
        {loading && cases.length === 0 ? (
          <div className='admin-showcase-empty'>正在加载案例目录...</div>
        ) : visibleCases.length === 0 ? (
          <div className='admin-showcase-empty'>
            {cases.length === 0 ? '暂无案例数据，点击右上角「新建案例」添加。' : '当前筛选条件下没有匹配的案例。'}
          </div>
        ) : (
          <div className='admin-showcase-table-wrap'>
            <table className='admin-showcase-table'>
              <thead>
                <tr>
                  <th>预览</th>
                  <th>案例信息</th>
                  <th>分类</th>
                  <th>画幅 / 时长</th>
                  <th>绑定模型与 Skill</th>
                  <th>状态</th>
                  <th>排序</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {visibleCases.map((item) => {
                  const fullIndex = fullIndexById.get(item.id) ?? -1;
                  const canMoveUp = fullIndex > 0;
                  const canMoveDown = fullIndex >= 0 && fullIndex < cases.length - 1;
                  const isBusy = busyId === item.id || reordering;
                  const thumbClass =
                    item.aspect === '16:9'
                      ? 'admin-showcase-thumb-btn is-landscape'
                      : item.aspect === '1:1'
                        ? 'admin-showcase-thumb-btn is-square'
                        : 'admin-showcase-thumb-btn';

                  return (
                    <tr key={item.id} className={item.enabled ? '' : 'is-disabled'}>
                      <td>
                        <button
                          type='button'
                          className={thumbClass}
                          aria-label={`预览 ${item.title}`}
                          onClick={() => setPreviewItem(item)}
                        >
                          {item.posterUrl ? (
                            <img
                              src={item.posterUrl}
                              alt={item.title}
                              className='admin-showcase-thumb-img'
                              loading='lazy'
                            />
                          ) : (
                            <Film size={18} aria-hidden='true' />
                          )}
                          <span className='admin-showcase-thumb-play'>
                            <Play size={16} aria-hidden='true' />
                          </span>
                        </button>
                      </td>
                      <td className='admin-showcase-case-cell'>
                        <h3 className='admin-showcase-case-title'>{item.title}</h3>
                        {item.subtitle ? (
                          <p className='admin-showcase-case-sub'>{item.subtitle}</p>
                        ) : null}
                        <span className='admin-showcase-case-id'>{item.id}</span>
                      </td>
                      <td>
                        <span className='admin-showcase-badge'>{item.category}</span>
                      </td>
                      <td>
                        <div className='admin-showcase-meta-stack'>
                          <span>{item.aspect || '9:16'}</span>
                          <span>{item.durationLabel || '—'}</span>
                        </div>
                      </td>
                      <td>
                        <div className='admin-showcase-meta-stack'>
                          <span>
                            图：<code className='admin-showcase-mono'>{item.defaultImageModel || '—'}</code>
                          </span>
                          <span>
                            视：<code className='admin-showcase-mono'>{item.defaultVideoModel || '—'}</code>
                          </span>
                          <span>
                            Skill：<code className='admin-showcase-mono'>{item.skillId || '—'}</code>
                          </span>
                        </div>
                      </td>
                      <td>
                        <div className='admin-showcase-status-cell'>
                          <Switch
                            size='small'
                            checked={Boolean(item.enabled)}
                            disabled={isBusy}
                            aria-label={`切换 ${item.title} 上架状态`}
                            onChange={(checked) => onToggleEnabled?.(item, checked)}
                          />
                          <span
                            className={`admin-showcase-status-text ${
                              item.enabled ? 'is-enabled' : 'is-disabled'
                            }`}
                          >
                            {item.enabled ? '已启用' : '已下架'}
                          </span>
                        </div>
                      </td>
                      <td>
                        <div className='admin-showcase-order-cell'>
                          <span className='admin-showcase-order-num'>{item.sortOrder}</span>
                          <button
                            type='button'
                            className='admin-showcase-icon-btn'
                            aria-label={`上移 ${item.title}`}
                            disabled={!canMoveUp || isBusy}
                            onClick={() => onMoveOrder?.(item.id, 'up')}
                          >
                            <ArrowUp size={14} aria-hidden='true' />
                          </button>
                          <button
                            type='button'
                            className='admin-showcase-icon-btn'
                            aria-label={`下移 ${item.title}`}
                            disabled={!canMoveDown || isBusy}
                            onClick={() => onMoveOrder?.(item.id, 'down')}
                          >
                            <ArrowDown size={14} aria-hidden='true' />
                          </button>
                        </div>
                      </td>
                      <td>
                        <div className='admin-showcase-actions'>
                          <button
                            type='button'
                            className='admin-showcase-icon-btn'
                            aria-label={`编辑 ${item.title}`}
                            disabled={isBusy}
                            onClick={() => openEditModal(item)}
                          >
                            <Edit3 size={14} aria-hidden='true' />
                          </button>
                          <Popconfirm
                            title={`确认删除案例「${item.title}」？`}
                            content='删除后客户端案例墙将不再展示该模板，此操作不可撤销。'
                            okText='确认删除'
                            cancelText='取消'
                            okType='danger'
                            onConfirm={() => onDeleteCase?.(item)}
                          >
                            <button
                              type='button'
                              className='admin-showcase-icon-btn is-danger'
                              aria-label={`删除 ${item.title}`}
                              disabled={isBusy}
                            >
                              <Trash2 size={14} aria-hidden='true' />
                            </button>
                          </Popconfirm>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>

      <ShowcasePreviewModal
        visible={Boolean(previewItem)}
        item={previewItem}
        onClose={() => setPreviewItem(null)}
      />

      <ShowcaseEditorModal
        visible={editorState.open}
        mode={editorState.mode}
        initialItem={editorState.item}
        defaultSortOrder={nextSortOrder}
        submitting={submitting}
        submitError={submitError}
        onCancel={closeEditor}
        onSubmit={handleEditorSubmit}
      />
    </div>
  );
}

function extractApiError(err, fallback) {
  return (
    err?.response?.data?.message ||
    err?.message ||
    fallback
  );
}

export default function AdminShowcase() {
  const [cases, setCases] = useState([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [busyId, setBusyId] = useState('');
  const [reordering, setReordering] = useState(false);

  const loadCases = useCallback(async () => {
    setLoading(true);
    setError('');
    try {
      const res = await API.get('/api/beeftv/admin/showcase', {
        skipErrorHandler: true,
        forceRefresh: true,
      });
      if (!res?.data?.success) {
        throw new Error(res?.data?.message || '读取案例墙目录失败');
      }
      const list = Array.isArray(res?.data?.data?.cases) ? res.data.data.cases : [];
      setCases(list);
    } catch (err) {
      setError(extractApiError(err, '读取案例墙目录失败，请稍后重试'));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    loadCases();
  }, [loadCases]);

  const handleToggleEnabled = async (item, nextEnabled) => {
    setBusyId(item.id);
    try {
      const res = await API.put(
        `/api/beeftv/admin/showcase/${encodeURIComponent(item.id)}`,
        { enabled: nextEnabled },
        { skipErrorHandler: true },
      );
      if (!res?.data?.success) {
        throw new Error(res?.data?.message || '更新状态失败');
      }
      const updated = res.data.data;
      setCases((prev) => prev.map((c) => (c.id === item.id ? updated : c)));
      showSuccess(nextEnabled ? `已启用「${item.title}」` : `已下架「${item.title}」`);
    } catch (err) {
      showError(extractApiError(err, '更新案例状态失败'));
    } finally {
      setBusyId('');
    }
  };

  const handleMoveOrder = async (id, direction) => {
    const nextIDs = moveShowcaseCaseOrder(cases, id, direction);
    if (!nextIDs) return;
    setReordering(true);
    try {
      const res = await API.post(
        '/api/beeftv/admin/showcase/reorder',
        { ids: nextIDs },
        { skipErrorHandler: true },
      );
      if (!res?.data?.success) {
        throw new Error(res?.data?.message || '更新排序失败');
      }
      const list = Array.isArray(res?.data?.data?.cases) ? res.data.data.cases : [];
      if (list.length > 0) {
        setCases(list);
      } else {
        await loadCases();
      }
      showSuccess('排序已更新');
    } catch (err) {
      showError(extractApiError(err, '更新排序失败'));
    } finally {
      setReordering(false);
    }
  };

  const handleCreateCase = async (payload) => {
    try {
      const res = await API.post('/api/beeftv/admin/showcase', payload, {
        skipErrorHandler: true,
      });
      if (!res?.data?.success) {
        throw new Error(res?.data?.message || '创建案例失败');
      }
      showSuccess('案例已创建');
      await loadCases();
    } catch (err) {
      throw new Error(extractApiError(err, '创建案例失败'));
    }
  };

  const handleUpdateCase = async (id, payload) => {
    try {
      const res = await API.put(
        `/api/beeftv/admin/showcase/${encodeURIComponent(id)}`,
        payload,
        { skipErrorHandler: true },
      );
      if (!res?.data?.success) {
        throw new Error(res?.data?.message || '保存案例失败');
      }
      showSuccess('案例已更新');
      await loadCases();
    } catch (err) {
      throw new Error(extractApiError(err, '保存案例失败'));
    }
  };

  const handleDeleteCase = async (item) => {
    setBusyId(item.id);
    try {
      const res = await API.delete(
        `/api/beeftv/admin/showcase/${encodeURIComponent(item.id)}`,
        { skipErrorHandler: true },
      );
      if (!res?.data?.success) {
        throw new Error(res?.data?.message || '删除案例失败');
      }
      setCases((prev) => prev.filter((c) => c.id !== item.id));
      showSuccess(`已删除「${item.title}」`);
    } catch (err) {
      showError(extractApiError(err, '删除案例失败'));
    } finally {
      setBusyId('');
    }
  };

  return (
    <AdminShowcaseView
      cases={cases}
      loading={loading}
      error={error}
      busyId={busyId}
      reordering={reordering}
      onRefresh={loadCases}
      onToggleEnabled={handleToggleEnabled}
      onMoveOrder={handleMoveOrder}
      onCreateCase={handleCreateCase}
      onUpdateCase={handleUpdateCase}
      onDeleteCase={handleDeleteCase}
    />
  );
}
