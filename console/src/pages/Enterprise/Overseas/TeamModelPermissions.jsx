import React, { useEffect, useState } from 'react';
import { Modal } from '@douyinfe/semi-ui';
import FeedbackState from '../../../components/workspace/FeedbackState';
import { API } from './runtime';

export default function TeamModelPermissions({ member, busy, onSave, onClose }) {
  const [excluded, setExcluded] = useState(() => new Set(member.excluded_models || []));
  const [models, setModels] = useState(null);
  const [query, setQuery] = useState('');
  const [attempt, setAttempt] = useState(0);
  const [loadError, setLoadError] = useState('');
  const [saveError, setSaveError] = useState('');

  useEffect(() => {
    let cancelled = false;
    async function load() {
      try {
        const response = await API.get('/api/enterprise/prices', { forceRefresh: true });
        const rows = response?.data?.models;
        if (!Array.isArray(rows)) throw new Error('无法读取模型列表');
        // Keep excluded IDs even when a model disappears from the current catalog.
        const names = new Set(member.excluded_models || []);
        rows.forEach(row => {
          const name = row.model_name?.trim();
          if (name) names.add(name);
        });
        if (!cancelled) setModels([...names]);
      } catch (err) {
        if (!cancelled) setLoadError(err.message || '模型列表加载失败');
      }
    }
    load();
    return () => { cancelled = true; };
  }, [attempt, member]);

  const search = query.trim().toLowerCase();
  const visible = models?.filter(name => name.toLowerCase().includes(search));
  const changed = excluded.size !== (member.excluded_models?.length || 0)
    || member.excluded_models?.some(name => !excluded.has(name));
  const save = async () => {
    setSaveError('');
    try {
      await onSave(member, [...excluded]);
      onClose();
    } catch (err) {
      setSaveError(err.message || '保存失败，请重试。');
    }
  };

  return (
    <Modal visible className='enterprise-membership-dialog' width={480}
      style={{ maxWidth: 'calc(100vw - 32px)' }} footer={null} onCancel={() => !busy && onClose()}
      title={`模型权限 · ${member.display_name || member.username || member.user_id}`}>
      <div className='enterprise-membership-form'>
        <div className='enterprise-membership-field'>
          <label htmlFor='team-model-search'>勾选后，该成员将无法用团队算力调用这些模型。</label>
          <input id='team-model-search' type='search' placeholder='搜索模型名称' value={query}
            disabled={busy || !models?.length} onChange={event => setQuery(event.target.value)} />
        </div>
        {loadError ? (
          <FeedbackState inline kind='error' title={loadError}
            onRetry={() => { setLoadError(''); setAttempt(attempt + 1); }} />
        ) : !models ? (
          <FeedbackState inline kind='loading' title='正在加载模型…' />
        ) : (
          <div className='enterprise-model-options' role='group' aria-label='排除模型'>
            {!visible.length && <FeedbackState inline title={models.length ? '没有匹配的模型' : '暂无可用模型'} />}
            {visible.map(name => (
              <label key={name}>
                <input type='checkbox' checked={excluded.has(name)} disabled={busy} onChange={event => {
                  const next = new Set(excluded);
                  if (event.target.checked) next.add(name);
                  else next.delete(name);
                  setExcluded(next);
                  setSaveError('');
                }} />
                <span>{name}</span>
              </label>
            ))}
          </div>
        )}
        {saveError && <p className='enterprise-membership-field-error' role='alert'>{saveError}</p>}
        <div className='enterprise-modal-actions'>
          <span className='enterprise-model-count' aria-live='polite'>已排除 {excluded.size} 项</span>
          <button type='button' className='global-button secondary' disabled={busy} onClick={onClose}>取消</button>
          <button type='button' className='global-button' disabled={busy || !models || !changed} onClick={save}>
            {busy ? '保存中…' : changed && !excluded.size ? '恢复全模型' : '保存'}
          </button>
        </div>
      </div>
    </Modal>
  );
}
