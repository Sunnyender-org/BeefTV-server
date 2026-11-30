import React, { useEffect, useMemo, useRef, useState } from 'react';
import { Check, ChevronDown, ChevronUp, Copy, Plus, Terminal } from 'lucide-react';
import {
  AGENT_PROMPT_MODES,
  DEFAULT_AGENT_AUTO_KEY_NAME,
  buildAgentSetupPrompt,
  maskApiKeyForPreview,
} from './agent-setup-prompt.mjs';

export default function AgentSetupCard({
  apiBase,
  originUrl,
  usableKeys = [],
  allItems = [],
  loading = false,
  loadError = '',
  busy = false,
  selectedKeyId = '',
  collapsed = false,
  onToggleCollapsed,
  onSelectKey,
  onOpenCreateModal,
  onCopyPrompt,
  onCopyEnv,
}) {
  const [mode, setMode] = useState('integrate');
  const [includeKey, setIncludeKey] = useState(true);
  const [copiedAction, setCopiedAction] = useState('');
  const copyTimer = useRef(null);

  const selectedKey = useMemo(
    () => usableKeys.find(item => String(item.id) === String(selectedKeyId)) || usableKeys[0] || null,
    [usableKeys, selectedKeyId],
  );

  useEffect(
    () => () => {
      if (copyTimer.current) clearTimeout(copyTimer.current);
    },
    [],
  );

  const markCopied = actionKey => {
    setCopiedAction(actionKey);
    if (copyTimer.current) clearTimeout(copyTimer.current);
    copyTimer.current = setTimeout(() => setCopiedAction(''), 1800);
  };

  const isLoadFailed = Boolean(loadError) && !selectedKey;
  const willAutoCreate = !loading && !isLoadFailed && !selectedKey && includeKey;
  const willInjectSelectedKey = !loading && !isLoadFailed && Boolean(selectedKey) && includeKey;

  const previewPrompt = useMemo(
    () =>
      buildAgentSetupPrompt({
        mode,
        apiBase,
        originUrl,
        apiKey: willInjectSelectedKey && selectedKey ? selectedKey.key : '',
        maskKey: true,
        autoCreateKey: willAutoCreate,
      }),
    [mode, apiBase, originUrl, willInjectSelectedKey, selectedKey, willAutoCreate],
  );

  const hasNonManagedKeys = useMemo(
    () => allItems.some(item => !item?.managed),
    [allItems],
  );
  const hasManagedKeys = useMemo(
    () => allItems.some(item => Boolean(item?.managed)),
    [allItems],
  );

  const emptyKeyCopy = !includeKey
    ? '当前仅复制占位提示词；如需直接带入密钥，勾选下方选项或自定义创建。'
    : hasNonManagedKeys
      ? '已有密钥已停用、到期或耗尽，点左侧复制将自动新建可用密钥。'
      : hasManagedKeys
        ? '桌面端连接不支持导出明文，点左侧复制将自动新建普通密钥。'
        : '尚无可用普通密钥，点左侧复制将自动新建并写入提示词。';

  const handleCopyPromptClick = async () => {
    const ok = await onCopyPrompt?.({
      mode,
      includeKey: willInjectSelectedKey || willAutoCreate,
      autoCreate: willAutoCreate,
      keyItem: selectedKey,
    });
    if (ok) markCopied('prompt');
  };

  const handleCopyEnvClick = async format => {
    if (!selectedKey) return;
    const ok = await onCopyEnv?.({ keyItem: selectedKey, format });
    if (ok) markCopied(format);
  };

  const copyPromptLabel =
    copiedAction === 'prompt'
      ? '已复制'
      : willAutoCreate
        ? '一键生成密钥并复制'
        : '复制 Agent 提示词';

  return (
    <section className='api-key-agent-panel' aria-labelledby='api-key-agent-title'>
      <div className='api-key-agent-head'>
        <h2 id='api-key-agent-title'>让 Agent 一键接入</h2>
        <div className='api-key-agent-modes' role='group' aria-label='接入场景'>
          {AGENT_PROMPT_MODES.map(option => (
            <button
              key={option.id}
              type='button'
              className={mode === option.id ? 'is-selected' : ''}
              aria-pressed={mode === option.id}
              disabled={busy}
              onClick={() => setMode(option.id)}
            >
              {option.label}
            </button>
          ))}
        </div>
        <button
          type='button'
          className='global-row-action api-key-agent-toggle'
          aria-expanded={!collapsed}
          aria-controls='api-key-agent-body'
          onClick={() => onToggleCollapsed?.(!collapsed)}
        >
          {collapsed ? (
            <>
              <span>展开指引</span>
              <ChevronDown aria-hidden='true' />
            </>
          ) : (
            <>
              <span>收起</span>
              <ChevronUp aria-hidden='true' />
            </>
          )}
        </button>
      </div>

      {!collapsed && (
        <div id='api-key-agent-body' className='api-key-agent-body'>
          <div className='api-key-agent-step api-key-agent-step--prompt'>
            <div className='api-key-agent-step-head'>
              <div className='api-key-agent-step-title'>
                <span className='api-key-agent-step-num' aria-hidden='true'>01</span>
                <div>
                  <h3>发送提示词给 Agent</h3>
                  <p>贴给 Claude Code、Codex 或 Cursor 自动配置。</p>
                </div>
              </div>
              <button
                type='button'
                className='global-button api-key-agent-copy-btn'
                disabled={busy || loading}
                onClick={handleCopyPromptClick}
              >
                {copiedAction === 'prompt' ? <Check aria-hidden='true' /> : <Copy aria-hidden='true' />}
                <span>{copyPromptLabel}</span>
              </button>
            </div>
            <div className='api-key-agent-preview-wrap'>
              <pre
                className='api-key-agent-preview'
                tabIndex={0}
                aria-label='Agent 接入提示词预览'
              >
                {previewPrompt}
              </pre>
            </div>
            {willInjectSelectedKey && selectedKey ? (
              <p className='api-key-agent-preview-note'>
                预览已掩码，点击复制时写入「{selectedKey.name || '未命名'}」完整密钥。
              </p>
            ) : willAutoCreate ? (
              <p className='api-key-agent-preview-note'>
                点击复制时自动新建「{DEFAULT_AGENT_AUTO_KEY_NAME}」并写入完整密钥。
              </p>
            ) : null}
          </div>

          <div className='api-key-agent-step api-key-agent-step--key'>
            <div className='api-key-agent-step-head'>
              <div className='api-key-agent-step-title'>
                <span className='api-key-agent-step-num' aria-hidden='true'>02</span>
                <div>
                  <h3>配置 API Key</h3>
                  <p>
                    {loading
                      ? '正在读取可用密钥…'
                      : isLoadFailed
                        ? '暂时无法读取密钥列表。'
                        : selectedKey
                          ? '默认随提示词带入，也可单独导出环境配置。'
                          : '默认点复制自动新建，也可自定义额度创建。'}
                  </p>
                </div>
              </div>
              {!loading && selectedKey && (
                <button
                  type='button'
                  className='global-row-action api-key-agent-new-inline'
                  disabled={busy}
                  onClick={onOpenCreateModal}
                >
                  <Plus aria-hidden='true' />
                  <span>新建</span>
                </button>
              )}
            </div>

            {loading ? (
              <p className='api-key-agent-key-status' role='status'>
                正在加载密钥列表…
              </p>
            ) : isLoadFailed ? (
              <p className='api-key-agent-key-status'>
                密钥列表读取失败，请在下方重试后选用密钥。
              </p>
            ) : selectedKey ? (
              <div className='api-key-agent-key-controls'>
                <label className='api-key-agent-select-wrap' htmlFor='api-key-agent-select'>
                  <span className='api-key-agent-select-label'>选用密钥</span>
                  <select
                    id='api-key-agent-select'
                    value={String(selectedKey.id)}
                    disabled={busy}
                    onChange={event => onSelectKey?.(event.target.value)}
                  >
                    {usableKeys.map(item => (
                      <option key={item.id} value={String(item.id)}>
                        {`${item.name || '未命名'} (${maskApiKeyForPreview(item.key)})`}
                      </option>
                    ))}
                  </select>
                </label>

                <div className='api-key-agent-env-actions'>
                  <button
                    type='button'
                    className='global-button secondary api-key-agent-env-btn'
                    disabled={busy}
                    onClick={() => handleCopyEnvClick('dotenv')}
                  >
                    {copiedAction === 'dotenv' ? <Check aria-hidden='true' /> : <Copy aria-hidden='true' />}
                    <span>{copiedAction === 'dotenv' ? '已复制 .env' : '复制 .env'}</span>
                  </button>
                  <button
                    type='button'
                    className='global-button secondary api-key-agent-env-btn'
                    disabled={busy}
                    onClick={() => handleCopyEnvClick('export')}
                  >
                    {copiedAction === 'export' ? <Check aria-hidden='true' /> : <Terminal aria-hidden='true' />}
                    <span>{copiedAction === 'export' ? '已复制 export' : '复制 export'}</span>
                  </button>
                </div>

                <label className='api-key-agent-include-toggle'>
                  <input
                    type='checkbox'
                    checked={includeKey}
                    disabled={busy}
                    onChange={event => setIncludeKey(event.target.checked)}
                  />
                  <span>复制提示词时带入此密钥</span>
                </label>
                {includeKey && (
                  <p className='api-key-agent-caution'>
                    含完整密钥，勿发到公开群聊，可随时在下方停用或设限额。
                  </p>
                )}
              </div>
            ) : (
              <div className='api-key-agent-empty'>
                <p>{emptyKeyCopy}</p>
                <label className='api-key-agent-include-toggle'>
                  <input
                    type='checkbox'
                    checked={includeKey}
                    disabled={busy}
                    onChange={event => setIncludeKey(event.target.checked)}
                  />
                  <span>复制提示词时自动新建密钥并带入</span>
                </label>
                {includeKey && (
                  <p className='api-key-agent-caution'>
                    含完整密钥，勿发到公开群聊，可随时在下方停用或设限额。
                  </p>
                )}
                <button
                  type='button'
                  className='global-button secondary'
                  disabled={busy}
                  onClick={onOpenCreateModal}
                >
                  <Plus aria-hidden='true' />
                  <span>自定义创建 API Key</span>
                </button>
              </div>
            )}
          </div>
        </div>
      )}
    </section>
  );
}
