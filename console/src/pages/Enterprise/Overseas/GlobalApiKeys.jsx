import React, { useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react';
import { Dropdown, Modal } from '@douyinfe/semi-ui';
import { Plus, RefreshCw, Copy, Eye, EyeOff, Ellipsis } from 'lucide-react';
import { StatusContext } from '../../../context/Status';
import { UserContext } from '../../../context/User';
import { API, getQuotaPerUnit, renderQuota } from './runtime';
import { showSuccess } from '../../../helpers/utils.jsx';
import { formatRevealedApiKey } from './global-console-state';
import FeedbackState from '../../../components/workspace/FeedbackState';
import AgentSetupCard from './AgentSetupCard';
import {
  buildAgentSetupPrompt,
} from './agent-setup-prompt.mjs';
import {
  applyExpiryPreset,
  buildApiKeyPayload,
  canToggleApiKeyStatus,
  createInitialApiKeyForm,
  effectiveApiKeyStatus,
  getApiKeyAllowIps,
  hasApiKeyQuotaChanged,
  loadAllApiKeys,
  parseApiKeyAllowIps,
  resolveApiKeyEndpoints,
  validateApiKeyAllowIps,
  validateApiKeyName,
  validateApiKeyQuotaCNY,
} from './api-key-list.mjs';
import './enterprise-api-keys.css';

const maskKey = raw => {
  const key = formatRevealedApiKey(raw);
  if (!key) return '—';
  if (key.includes('*')) return key;
  return key.length > 12 ? `${key.slice(0, 7)}**********${key.slice(-4)}` : '**********';
};

const statusLabel = value => ({
  1: '已启用',
  2: '已停用',
  3: '已过期',
  4: '额度已用尽',
})[value] || '不可用';

const EXPIRY_OPTIONS = [
  ['never', '永不过期'],
  ['7d', '7 天'],
  ['30d', '30 天'],
  ['90d', '90 天'],
  ['custom', '自定义'],
];

async function writeClipboardText(text) {
  if (globalThis.navigator?.clipboard?.writeText) {
    try {
      await globalThis.navigator.clipboard.writeText(text);
      return true;
    } catch {
      // Fall through to execCommand copy when async network calls consume transient activation.
    }
  }
  const doc = globalThis.document;
  if (!doc?.createElement || !doc?.body) return false;
  let textarea;
  try {
    textarea = doc.createElement('textarea');
    textarea.value = text;
    textarea.setAttribute('readonly', '');
    textarea.style.position = 'fixed';
    textarea.style.left = '-9999px';
    textarea.style.top = '-9999px';
    doc.body.appendChild(textarea);
    textarea.select();
    return doc.execCommand?.('copy') === true;
  } catch {
    return false;
  } finally {
    if (textarea?.parentNode) textarea.parentNode.removeChild(textarea);
  }
}

export function formatDeleteApiKeyWarning(item) {
  const label = item?.name || '未命名';
  return item?.managed
    ? `删除“${label}”后，该 BeefTV 桌面端将断开连接，后续需在客户端重新连接。此操作无法撤销。`
    : `删除“${label}”后，使用此密钥的工具将无法继续调用。此操作无法撤销。`;
}

export default function GlobalApiKeys({ initialItems, requestedTeamId } = {}) {
  const statusContext = useContext(StatusContext);
  const statusState = Array.isArray(statusContext) ? statusContext[0] : statusContext?.state;
  const userContext = useContext(UserContext);
  const userState = Array.isArray(userContext) ? userContext[0] : userContext?.state;
  const sessionRole = userState?.user?.role;
  const isAdminUser = Number(sessionRole || 0) >= 10;
  const externalApiDisabled = Boolean(statusState?.status?.external_api_disabled);
  const manualCreationDisabled = Boolean(statusState?.status?.manual_token_creation_disabled);
  const createBlocked = manualCreationDisabled && !isAdminUser;
  const { apiBase, originUrl } = resolveApiKeyEndpoints(statusState?.status?.site_context);
  const quotaPerUnit =
    Number(statusState?.status?.quota_per_unit) > 0
      ? Number(statusState.status.quota_per_unit)
      : getQuotaPerUnit();

  const [items, setItems] = useState(() => initialItems ?? []);
  const [loading, setLoading] = useState(() => initialItems === undefined);
  const [loadError, setLoadError] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const [dialogMode, setDialogMode] = useState(null); // 'create' | 'edit' | null
  const [editing, setEditing] = useState(null);
  const [form, setForm] = useState(() => createInitialApiKeyForm());
  const [submitted, setSubmitted] = useState(false);
  const [deleting, setDeleting] = useState(null);
  const [revealed, setRevealed] = useState(null);
  const [selectedAgentKeyId, setSelectedAgentKeyId] = useState('');
  const [agentCollapsed, setAgentCollapsed] = useState(false);
  const [availableTeams, setAvailableTeams] = useState(null);
  const handledTeamRequest = useRef(null);
  const deletingSnapshot = useRef(null);
  const generation = useRef(0);
  const operation = useRef(false);

  if (deleting) deletingSnapshot.current = deleting;
  const activeDeleting = deleting || deletingSnapshot.current;
  const quotaChanged = hasApiKeyQuotaChanged(
    form,
    dialogMode === 'edit' ? editing : null,
    quotaPerUnit,
  );
  const nameError = form.name || submitted ? validateApiKeyName(form.name) : '';
  const quotaError =
    !form.unlimitedQuota && quotaChanged && (form.quotaCNY || submitted)
      ? validateApiKeyQuotaCNY(form.quotaCNY, false)
      : '';
  const allowIpsError = form.allowIps || submitted ? validateApiKeyAllowIps(form.allowIps) : '';
  const parsedFormAllowIps = parseApiKeyAllowIps(form.allowIps);

  const load = useCallback(async () => {
    const request = ++generation.current;
    setLoading(true);
    setLoadError('');
    setError('');
    setRevealed(null);
    try {
      const keys = await loadAllApiKeys(
        path => API.get(path, { forceRefresh: true }),
        () => request === generation.current,
      );
      if (keys) setItems(keys);
      return keys;
    } catch (e) {
      if (request === generation.current) setLoadError(e.message);
      return null;
    } finally {
      if (request === generation.current) setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (initialItems !== undefined) return undefined;
    load();
    let cancelled = false;
    API.get('/api/beeftv/teams', { forceRefresh: true })
      .then((res) => {
        if (cancelled) return;
        const list = res?.data?.data?.teams;
        if (!Array.isArray(list)) throw new Error('无法读取团队列表');
        setAvailableTeams(list.filter(entry => entry?.team?.id &&
          entry.team.status === 'active' && entry.my_member?.status === 'active'));
      })
      .catch(() => {
        if (!cancelled) setAvailableTeams([]);
      });
    return () => {
      cancelled = true;
      generation.current++;
    };
  }, [initialItems, load]);

  useEffect(() => {
    const hide = () => {
      if (document.hidden) setRevealed(null);
    };
    document.addEventListener('visibilitychange', hide);
    return () => document.removeEventListener('visibilitychange', hide);
  }, []);

  async function action(fn) {
    if (operation.current) return false;
    operation.current = true;
    setBusy(true);
    setError('');
    try {
      await fn();
      return true;
    } catch (e) {
      setError(e.message || '操作失败，请重试。');
      return false;
    } finally {
      operation.current = false;
      setBusy(false);
    }
  }

  async function readKey(item) {
    const response = await API.post(`/api/token/${item.id}/key`);
    const key = formatRevealedApiKey(response.data.data?.key);
    if (!key || key.includes('*')) throw new Error('未能读取完整密钥，请重试。');
    return key;
  }

  async function copyEndpoint(text) {
    if (!(await writeClipboardText(text))) {
      throw new Error('无法访问剪贴板，请直接选中地址复制。');
    }
    showSuccess('已复制');
  }

  async function copyItemKey(item) {
    const key = revealed?.id === item.id && revealed.key ? revealed.key : await readKey(item);
    if (await writeClipboardText(key)) {
      showSuccess('已复制');
      return;
    }
    if (!document.hidden) setRevealed({ id: item.id, key });
    throw new Error('无法自动写入剪贴板，已为你展开密钥，请直接选中复制。');
  }

  function toggleKeyVisibility(item) {
    return action(async () => {
      if (revealed?.id === item.id) {
        setRevealed(null);
        return;
      }
      const key = await readKey(item);
      if (!document.hidden) setRevealed({ id: item.id, key });
    });
  }

  async function resolvePlainKey(item) {
    return revealed?.id === item.id && revealed.key ? revealed.key : await readKey(item);
  }

  async function copyAgentPrompt({ mode, includeKey, keyItem }) {
    return action(async () => {
      if (includeKey && !keyItem) throw new Error('请先新建或选择可用密钥。');
      const apiKey = includeKey ? await resolvePlainKey(keyItem) : '';
      const prompt = buildAgentSetupPrompt({ mode, apiBase, originUrl, apiKey });
      if (!(await writeClipboardText(prompt))) {
        throw new Error(includeKey
          ? '无法自动写入剪贴板，请先取消勾选带入密钥或手动复制密钥。'
          : '无法访问剪贴板，请直接在预览框中选中提示词复制。');
      }
      showSuccess(includeKey ? '已复制含密钥的 Agent 提示词' : '已复制提示词');
    });
  }

  const startCreate = useCallback((teamPublicId) => {
    if (createBlocked) {
      setError('当前已暂停创建新的外部 API Key，请使用 BeefTV 客户端登录或通过官方 MCP / CLI 接入。');
      return;
    }
    setError('');
    setSubmitted(false);
    setEditing(null);
    setForm({ ...createInitialApiKeyForm(null, quotaPerUnit), teamPublicId });
    setDialogMode('create');
  }, [createBlocked, quotaPerUnit]);
  const openCreateModal = () => startCreate('');

  useEffect(() => {
    if (!requestedTeamId || availableTeams === null || handledTeamRequest.current === requestedTeamId) return;
    handledTeamRequest.current = requestedTeamId;
    if (dialogMode) return;
    if (availableTeams.some(entry => entry.team.id === requestedTeamId)) {
      startCreate(requestedTeamId);
    } else {
      setError('目前无法为该团队创建密钥。请刷新页面重试，或返回团队协作检查成员状态。');
    }
  }, [requestedTeamId, availableTeams, dialogMode, startCreate]);

  const openEditModal = item => {
    setError('');
    setSubmitted(false);
    action(async () => {
      let latest = item;
      try {
        const response = await API.get(`/api/token/${item.id}`, { forceRefresh: true });
        if (response?.data?.data?.id) {
          latest = response.data.data;
        }
      } catch (err) {
        if (initialItems === undefined) throw err;
      }
      setEditing(latest);
      setForm(createInitialApiKeyForm(latest, quotaPerUnit));
      setDialogMode('edit');
    });
  };

  const closeDialog = () => {
    if (busy) return;
    setDialogMode(null);
    setEditing(null);
    setSubmitted(false);
    setError('');
  };

  const submitDialog = event => {
    event.preventDefault();
    setSubmitted(true);
    const { payload, firstError } = buildApiKeyPayload(form, {
      quotaPerUnit,
      existing: dialogMode === 'edit' ? editing : null,
    });
    if (firstError || !payload) {
      setError(firstError);
      return;
    }
    action(async () => {
      let createdId = null;
      if (dialogMode === 'edit') {
        await API.put('/api/token/', payload);
        showSuccess('API Key 设置已更新');
      } else {
        const response = await API.post('/api/token/', payload);
        createdId = response?.data?.data?.id ?? null;
        showSuccess('API Key 已创建');
      }
      setDialogMode(null);
      setEditing(null);
      setSubmitted(false);
      const keys = await load();
      if (createdId != null && Array.isArray(keys)) {
        setSelectedAgentKeyId(String(createdId));
        setAgentCollapsed(false);
      }
    });
  };

  const nowSeconds = Math.floor(Date.now() / 1000);
  const usableAgentKeys = useMemo(
    () => items.filter(item => item?.id && !item.managed && effectiveApiKeyStatus(item, nowSeconds) === 1),
    [items, nowSeconds],
  );

  useEffect(() => {
    if (!usableAgentKeys.length) {
      if (selectedAgentKeyId) setSelectedAgentKeyId('');
      return;
    }
    if (!usableAgentKeys.some(item => String(item.id) === String(selectedAgentKeyId))) {
      setSelectedAgentKeyId(String(usableAgentKeys[0].id));
    }
  }, [usableAgentKeys, selectedAgentKeyId]);

  return (
    <main className='global-console-page enterprise-api-keys'>
      <div className='global-console-shell global-console-shell--compact'>
        <section className='global-workspace' aria-labelledby='api-keys-title'>
          <header className='global-workspace-header'>
            <div className='global-workspace-title'>
              <h1 id='api-keys-title'>API Key</h1>
              {externalApiDisabled && (
                <span
                  className='api-key-status-badge'
                  title='外部 API Key 新请求已暂停，已提交任务仍可查询结果；BeefTV 客户端与网页体验不受影响'
                >
                  外部 API 调用已暂停
                </span>
              )}
            </div>
            <div className='api-key-actions'>
              <a
                className='global-button secondary'
                href='/mcp/'
              >
                MCP / CLI 接入
              </a>
              <button
                className='global-button'
                disabled={busy || createBlocked}
                title={
                  createBlocked
                    ? '当前已暂停创建新的外部 API Key，请使用 BeefTV 客户端或官方 MCP / CLI 接入'
                    : undefined
                }
                onClick={openCreateModal}
              >
                <Plus aria-hidden='true' />
                {createBlocked ? '已暂停新建 API Key' : '创建 API Key'}
              </button>
            </div>
          </header>
          <div className='global-workspace-content'>
            <div className='api-key-connection'>
              <div className='api-key-endpoint'>
                <span>Base URL</span>
                <code>{apiBase}</code>
                <button
                  type='button'
                  className='global-row-action api-key-copy-url'
                  aria-label='复制 Base URL'
                  title='复制 Base URL'
                  disabled={busy}
                  onClick={() => action(() => copyEndpoint(apiBase))}
                >
                  <Copy aria-hidden='true' />
                </button>
              </div>
              {statusState?.status?.site_context?.api_base === 'https://beeftv.cn/v1' && (
                <div className='api-key-endpoint'>
                  <span>批量直连（可选）</span>
                  <code>https://api.beeftv.cn/v1</code>
                  <button
                    type='button'
                    className='global-row-action api-key-copy-url'
                    aria-label='复制批量直连 Base URL'
                    title='一般用户直接复制左侧默认地址即可；脚本批量生图或需回传 b64_json 大图时可选此直连地址（仅 API，登录充值仍在 https://beeftv.cn；如已开启 IP 白名单请继续使用默认地址）'
                    disabled={busy}
                    onClick={() => action(() => copyEndpoint('https://api.beeftv.cn/v1'))}
                  >
                    <Copy aria-hidden='true' />
                  </button>
                </div>
              )}
            </div>
            <AgentSetupCard
              apiBase={apiBase}
              originUrl={originUrl}
              usableKeys={usableAgentKeys}
              loading={loading}
              loadError={loadError}
              busy={busy}
              creationDisabled={createBlocked}
              selectedKeyId={selectedAgentKeyId}
              collapsed={agentCollapsed}
              onToggleCollapsed={setAgentCollapsed}
              onSelectKey={setSelectedAgentKeyId}
              onOpenCreateModal={openCreateModal}
              onCopyPrompt={copyAgentPrompt}
            />
            {error && !dialogMode && !deleting && <FeedbackState kind='error' inline title={error} />}
            <section className='global-dashboard-panel'>
              <div className='global-dashboard-panel-head'>
                <h2>密钥列表</h2>
                <button className='global-row-action' disabled={loading || busy} onClick={load}>
                  <RefreshCw aria-hidden='true' />
                  刷新
                </button>
              </div>
              {loading ? (
                <FeedbackState kind='loading' title='正在读取密钥…' />
              ) : loadError ? (
                <FeedbackState kind='error' title={loadError} onRetry={load} />
              ) : !items.length ? (
                <FeedbackState title='暂无 API Key'>
                  {createBlocked
                    ? '当前已暂停创建新的外部 API Key，请使用 BeefTV 客户端或官方 MCP / CLI 接入。'
                    : '创建密钥后，即可在其他工具中使用 BeefTV 模型。'}
                </FeedbackState>
              ) : (
                <div className='api-key-table-scroll' tabIndex={0} role='region' aria-label='API Key 列表'>
                  <table className='api-key-table' role='table'>
                    <colgroup>
                      <col className='api-key-col-name' />
                      <col className='api-key-col-date' />
                      <col className='api-key-col-secret' />
                      <col className='api-key-col-cost' />
                      <col className='api-key-col-status' />
                      <col className='api-key-col-actions' />
                    </colgroup>
                    <thead>
                      <tr>
                        <th scope='col'>名称</th>
                        <th scope='col'>创建日期</th>
                        <th scope='col'>密钥</th>
                        <th scope='col'>累计消耗</th>
                        <th scope='col'>状态</th>
                        <th scope='col'>操作</th>
                      </tr>
                    </thead>
                    <tbody role='rowgroup'>
                      {items.map(item => {
                        const status = effectiveApiKeyStatus(item, nowSeconds);
                        const toggleable = canToggleApiKeyStatus(item, nowSeconds);
                        const isRevealed = revealed?.id === item.id;
                        const displayName = item.name || '未命名';
                        const allowIps = getApiKeyAllowIps(item);
                        const expiredTime = Number(item.expired_time ?? -1);
                        const hasExpiry = Number.isFinite(expiredTime) && expiredTime !== -1 && expiredTime > 0;
                        const manageActions = [
                          ...(!item.managed ? [{ label: '编辑', name: `编辑 ${displayName} 设置`, run: () => openEditModal(item) }] : []),
                          ...(toggleable ? [{
                            label: status === 1 ? '停用' : '启用',
                            run: () => action(async () => {
                              await API.put('/api/token/?status_only=true', { id: item.id, status: status === 1 ? 2 : 1 });
                              await load();
                            }),
                          }] : []),
                          {
                            label: '删除',
                            danger: true,
                            run: () => {
                              setError('');
                              setDeleting(item);
                            },
                          },
                        ];
                        const mobileActions = [
                          ...(!item.managed ? [
                            { label: isRevealed ? '隐藏密钥' : '显示密钥', run: () => toggleKeyVisibility(item) },
                            { label: '复制密钥', run: () => action(() => copyItemKey(item)) },
                          ] : []),
                          ...manageActions,
                        ];
                        return (
                          <tr key={item.id} role='row'>
                            <td className='api-key-name' role='cell'>
                              <div className='api-key-name-cell'>
                                <span>{displayName}</span>
                                {item.managed && <span className='api-key-tag'>桌面端连接</span>}
                                {(item.team_name || item.team_public_id) && (
                                  <span
                                    className='api-key-tag api-key-tag--team'
                                    title={`计费空间：团队 ${item.team_name || item.team_public_id}`}
                                  >
                                    团队：{item.team_name || item.team_public_id}
                                  </span>
                                )}
                                {allowIps.length > 0 && (
                                  <span
                                    className='api-key-tag api-key-tag--ip'
                                    title={`允许访问 IP：${allowIps.join(', ')}`}
                                  >
                                    IP 白名单已启用
                                  </span>
                                )}
                              </div>
                            </td>
                            <td className='api-key-created-cell' role='cell'>
                              <span className='api-key-mobile-label'>创建日期</span>
                              {item.created_time
                                ? new Date(item.created_time * 1000).toLocaleString('zh-CN', {
                                    hour12: false,
                                  })
                                : '—'}
                            </td>
                            <td className='api-key-secret-cell' role='cell'>
                              {item.managed ? (
                                <div className='api-key-secret'>
                                  <code className='is-masked'>{maskKey(item.key)}</code>
                                  <span className='api-key-managed-note'>桌面应用管理</span>
                                </div>
                              ) : (
                                <div className='api-key-secret'>
                                  <code className={isRevealed ? 'is-revealed' : 'is-masked'}>
                                    {isRevealed ? revealed.key : maskKey(item.key)}
                                  </code>
                                  <button
                                    className='global-row-action'
                                    aria-label={`${isRevealed ? '隐藏' : '显示'} ${displayName} 密钥`}
                                    disabled={busy}
                                    onClick={() => toggleKeyVisibility(item)}
                                  >
                                    {isRevealed ? <EyeOff /> : <Eye />}
                                  </button>
                                  <button
                                    className='global-row-action'
                                    aria-label={`复制 ${displayName} 密钥`}
                                    disabled={busy}
                                    onClick={() => action(() => copyItemKey(item))}
                                  >
                                    <Copy />
                                  </button>
                                </div>
                              )}
                            </td>
                            <td className='api-key-usage-cell' role='cell'>
                              <div><span className='api-key-mobile-label'>累计消耗</span>{item.used_quota == null ? '—' : renderQuota(item.used_quota)}</div>
                              {item.unlimited_quota === false && (
                                <div className='api-key-meta'>剩余额度 {renderQuota(item.remain_quota)}</div>
                              )}
                            </td>
                            <td className='api-key-status-cell' role='cell'>
                              <span className={status === 1 ? 'api-key-enabled' : ''}>{statusLabel(status)}</span>
                              {hasExpiry && (
                                <div className='api-key-meta'>
                                  {expiredTime <= nowSeconds
                                    ? '已到期'
                                    : `${new Date(expiredTime * 1000).toLocaleDateString('zh-CN')} 到期`}
                                </div>
                              )}
                            </td>
                            <td className='api-key-row-action-cell' role='cell'>
                              <div className='api-key-actions api-key-row-actions'>
                                {manageActions.map(entry => (
                                  <button
                                    key={entry.label}
                                    type='button'
                                    className={`global-row-action${entry.danger ? ' api-key-danger' : ''}`}
                                    aria-label={entry.name}
                                    disabled={busy}
                                    onClick={entry.run}
                                  >
                                    {entry.label}
                                  </button>
                                ))}
                              </div>
                              <div className='api-key-mobile-actions'>
                                <Dropdown
                                  trigger='click'
                                  position='bottomRight'
                                  motion={false}
                                  clickToHide
                                  render={(
                                    <Dropdown.Menu>
                                      {mobileActions.map(entry => (
                                        <Dropdown.Item
                                          key={entry.label}
                                          type={entry.danger ? 'danger' : undefined}
                                          disabled={busy}
                                          onClick={entry.run}
                                        >
                                          {entry.label}
                                        </Dropdown.Item>
                                      ))}
                                    </Dropdown.Menu>
                                  )}
                                >
                                  <button type='button' className='global-row-action' aria-label={`${displayName} 操作`} disabled={busy}>
                                    <Ellipsis aria-hidden='true' />
                                  </button>
                                </Dropdown>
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
          </div>
        </section>
      </div>
      <Modal
        centered
        className='api-key-dialog'
        title={dialogMode === 'edit' ? '编辑 API Key 设置' : '创建 API Key'}
        visible={!!dialogMode}
        onCancel={closeDialog}
        footer={null}
        width={480}
        style={{
          maxWidth: 'calc(100vw - 32px)',
        }}
      >
        <form className='api-key-form' onSubmit={submitDialog}>
          <div className='api-key-field'>
            <label htmlFor='api-key-name'>名称</label>
            <input
              id='api-key-name'
              autoFocus
              maxLength={50}
              required
              aria-invalid={!!nameError}
              aria-describedby={nameError ? 'api-key-name-error' : undefined}
              value={form.name}
              onChange={e => {
                setForm(prev => ({ ...prev, name: e.target.value }));
                setError('');
              }}
              placeholder='例如：工作室工具'
              disabled={busy}
            />
            {nameError && (
              <p id='api-key-name-error' role='alert'>
                {nameError}
              </p>
            )}
          </div>

          {dialogMode === 'create' && availableTeams?.length > 0 && (
            <div className='api-key-field'>
              <label htmlFor='api-key-team-scope'>计费空间</label>
              <select
                id='api-key-team-scope'
                value={form.teamPublicId || ''}
                disabled={busy}
                onChange={e => {
                  setForm(prev => ({ ...prev, teamPublicId: e.target.value }));
                  setError('');
                }}
              >
                <option value=''>个人账户余额</option>
                {availableTeams.map(entry => (
                  <option key={entry.team.id} value={entry.team.id}>
                    团队共享池：{entry.team.name}
                  </option>
                ))}
              </select>
              <p className='api-key-hint'>
                {form.teamPublicId
                  ? '此密钥的所有调用将仅从该团队共享余额池扣费，绝不动用个人余额；创建后不可更改归属团队。'
                  : '默认使用个人账户余额扣费。'}
              </p>
            </div>
          )}

          {dialogMode === 'edit' && (editing?.team_name || editing?.team_public_id) && (
            <div className='api-key-field'>
              <span className='api-key-field-label'>计费空间</span>
              <p className='api-key-hint'>
                已绑定团队「{editing.team_name || editing.team_public_id}」（仅从团队共享池扣费，创建后不可修改归属团队）。
              </p>
            </div>
          )}

          <div className='api-key-field'>
            <span className='api-key-field-label'>额度限制</span>
            <div className='api-key-segmented' role='group' aria-label='额度限制'>
              <button
                type='button'
                className={form.unlimitedQuota ? 'is-selected' : ''}
                aria-pressed={form.unlimitedQuota}
                disabled={busy}
                onClick={() => {
                  setForm(prev => ({ ...prev, unlimitedQuota: true }));
                  setError('');
                }}
              >
                不限额度
              </button>
              <button
                type='button'
                className={!form.unlimitedQuota ? 'is-selected' : ''}
                aria-pressed={!form.unlimitedQuota}
                disabled={busy}
                onClick={() => {
                  setForm(prev => ({
                    ...prev,
                    unlimitedQuota: false,
                    quotaCNY: prev.quotaCNY === '0' ? '' : prev.quotaCNY,
                  }));
                  setError('');
                }}
              >
                指定额度上限
              </button>
            </div>
            {!form.unlimitedQuota ? (
              <div className='api-key-subcontrol'>
                <label htmlFor='api-key-quota' className='api-key-subcontrol-label'>
                  {dialogMode === 'edit' ? '剩余可用额度（人民币）' : '额度上限（人民币）'}
                </label>
                <div className='api-key-quota-input-wrap'>
                  <span className='api-key-currency-prefix' aria-hidden='true'>
                    ¥
                  </span>
                  <input
                    id='api-key-quota'
                    aria-label={dialogMode === 'edit' ? '剩余可用额度（人民币）' : '额度上限（人民币）'}
                    inputMode='decimal'
                    aria-invalid={!!quotaError}
                    value={form.quotaCNY}
                    onChange={e => {
                      setForm(prev => ({ ...prev, quotaCNY: e.target.value }));
                      setError('');
                    }}
                    placeholder='例如：100'
                    disabled={busy}
                  />
                </div>
                {quotaError ? (
                  <p role='alert'>{quotaError}</p>
                ) : (
                  <p className='api-key-hint'>
                    {dialogMode === 'edit' && Number(editing?.used_quota) > 0
                      ? `已累计消耗 ${renderQuota(editing.used_quota)}；未修改此数值时，保存其他设置不会覆盖实时剩余额度。`
                      : '达到额度上限后此密钥自动停用，调用费用仍从账户余额扣除。'}
                  </p>
                )}
              </div>
            ) : (
              <p className='api-key-hint'>密钥不设单独额度上限，调用将从账户余额扣费。</p>
            )}
          </div>

          <div className='api-key-field'>
            <span className='api-key-field-label'>有效期</span>
            <div className='api-key-pill-group' role='group' aria-label='有效期'>
              {EXPIRY_OPTIONS.map(([key, label]) => (
                <button
                  key={key}
                  type='button'
                  className={form.expiryMode === key ? 'is-selected' : ''}
                  aria-pressed={form.expiryMode === key}
                  disabled={busy}
                  onClick={() => {
                    const next = applyExpiryPreset(key, Math.floor(Date.now() / 1000), form.customExpiry);
                    setForm(prev => ({ ...prev, ...next }));
                    setError('');
                  }}
                >
                  {label}
                </button>
              ))}
            </div>
            {form.expiryMode !== 'never' && (
              <div className='api-key-subcontrol'>
                <input
                  id='api-key-expiry'
                  aria-label='到期时间'
                  type='datetime-local'
                  value={form.customExpiry}
                  onChange={e => {
                    setForm(prev => ({
                      ...prev,
                      expiryMode: 'custom',
                      customExpiry: e.target.value,
                    }));
                    setError('');
                  }}
                  disabled={busy}
                />
              </div>
            )}
          </div>

          <div className='api-key-field'>
            <label htmlFor='api-key-allow-ips'>IP 白名单（可选）</label>
            <textarea
              id='api-key-allow-ips'
              rows={3}
              aria-invalid={!!allowIpsError}
              value={form.allowIps}
              onChange={e => {
                setForm(prev => ({ ...prev, allowIps: e.target.value }));
                setError('');
              }}
              placeholder='每行或逗号分隔，支持单 IP 或 CIDR（如 203.0.113.5、10.0.0.0/24），留空不限制'
              disabled={busy}
            />
            {allowIpsError ? (
              <p role='alert'>{allowIpsError}</p>
            ) : parsedFormAllowIps.length > 0 ? (
              <p className='api-key-hint'>已填写 {parsedFormAllowIps.length} 条允许规则，仅白名单内 IP 可调用。</p>
            ) : (
              <p className='api-key-hint'>留空表示不限制请求来源 IP。</p>
            )}
          </div>

          {error && <p role='alert'>{error}</p>}
          <div className='api-key-actions'>
            <button
              className='global-button secondary'
              type='button'
              disabled={busy}
              onClick={closeDialog}
            >
              取消
            </button>
            <button
              className='global-button'
              disabled={busy || !form.name.trim() || !!nameError || !!quotaError || !!allowIpsError}
            >
              {dialogMode === 'edit'
                ? busy
                  ? '正在保存…'
                  : '保存设置'
                : busy
                  ? '正在创建…'
                  : '创建'}
            </button>
          </div>
        </form>
      </Modal>
      <Modal
        centered
        className='api-key-dialog'
        title='删除 API Key'
        visible={!!deleting}
        onCancel={() => {
          if (!busy) setDeleting(null);
        }}
        footer={null}
        width={440}
        style={{
          maxWidth: 'calc(100vw - 32px)',
        }}
      >
        <div className='api-key-form'>
          <p>{formatDeleteApiKeyWarning(activeDeleting)}</p>
          {error && <p role='alert'>{error}</p>}
          <div className='api-key-actions'>
            <button className='global-button secondary' disabled={busy} onClick={() => setDeleting(null)}>
              取消
            </button>
            <button
              className='global-button danger'
              disabled={busy || !deleting}
              onClick={() =>
                action(async () => {
                  await API.delete(`/api/token/${deleting.id}`);
                  setDeleting(null);
                  setRevealed(null);
                  showSuccess('API Key 已删除');
                  await load();
                })
              }
            >
              {busy ? '正在删除…' : '确认删除'}
            </button>
          </div>
        </div>
      </Modal>
    </main>
  );
}
