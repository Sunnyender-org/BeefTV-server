import React, { useEffect, useMemo, useRef, useState } from 'react';
import { Select } from '@douyinfe/semi-ui';
import { Check, ChevronDown, ChevronUp, Copy, Plus } from 'lucide-react';
import {
  AGENT_PROMPT_MODES,
  buildAgentSetupPrompt,
  maskApiKeyForPreview,
} from './agent-setup-prompt.mjs';

export default function AgentSetupCard({
  apiBase,
  originUrl,
  usableKeys = [],
  loading = false,
  loadError = '',
  busy = false,
  creationDisabled = false,
  selectedKeyId = '',
  collapsed = false,
  onToggleCollapsed,
  onSelectKey,
  onOpenCreateModal,
  onCopyPrompt,
}) {
  const [mode, setMode] = useState('integrate');
  const [includeKey, setIncludeKey] = useState(true);
  const [copied, setCopied] = useState(false);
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

  const markCopied = () => {
    setCopied(true);
    if (copyTimer.current) clearTimeout(copyTimer.current);
    copyTimer.current = setTimeout(() => setCopied(false), 1800);
  };

  const canCopy = !busy && !loading && (!includeKey || Boolean(selectedKey));
  const previewPrompt = useMemo(
    () =>
      buildAgentSetupPrompt({
        mode,
        apiBase,
        originUrl,
        apiKey: includeKey ? selectedKey?.key : '',
        maskKey: true,
      }),
    [mode, apiBase, originUrl, includeKey, selectedKey],
  );

  const keyPlaceholder = loading
    ? '正在加载密钥…'
    : loadError
      ? '密钥读取失败，请刷新列表'
      : creationDisabled
        ? '当前暂停新建外部 API Key'
        : '暂无可用密钥，请先新建';

  const handleCopyPromptClick = async () => {
    if (!canCopy) return;
    const ok = await onCopyPrompt?.({ mode, includeKey, keyItem: selectedKey });
    if (ok) markCopied();
  };

  return (
    <section className='api-key-agent-panel' aria-labelledby='api-key-agent-title'>
      <div className='api-key-agent-head'>
        <h2 id='api-key-agent-title'>通过 Agent 一键接入 BeefTV API</h2>
        <div className='api-key-agent-modes' role='group' aria-label='接入场景' hidden={collapsed}>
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
              <span>展开</span>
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
          <div className='api-key-agent-step api-key-agent-step--key'>
            <div className='api-key-agent-step-head'>
              <h3 id='api-key-agent-key-title'>选择对应密钥</h3>
              <button
                type='button'
                className='global-row-action api-key-agent-new-inline'
                disabled={busy || loading || creationDisabled}
                title={creationDisabled ? '当前暂停新建外部 API Key' : undefined}
                onClick={onOpenCreateModal}
              >
                <Plus aria-hidden='true' />
                <span>新建</span>
              </button>
            </div>

            <div className='api-key-agent-key-controls'>
              <Select
                id='api-key-agent-select'
                aria-labelledby='api-key-agent-key-title'
                value={selectedKey ? String(selectedKey.id) : ''}
                placeholder={keyPlaceholder}
                disabled={busy || loading || !selectedKey}
                onChange={onSelectKey}
                dropdownClassName='api-key-agent-options'
                dropdownMatchSelectWidth
                clickToHide
                motion={false}
                ellipsisTrigger
                maxHeight={240}
                arrowIcon={<ChevronDown aria-hidden='true' />}
                optionList={usableKeys.map(item => ({
                  value: String(item.id),
                  label: (
                    <span className='api-key-agent-option'>
                      <span className='api-key-agent-option-name'>{item.name || '未命名'}</span>
                      <code>{maskApiKeyForPreview(item.key)}</code>
                    </span>
                  ),
                }))}
              />

              <label className='api-key-agent-include-toggle'>
                <input
                  type='checkbox'
                  checked={includeKey}
                  disabled={busy || loading}
                  onChange={event => setIncludeKey(event.target.checked)}
                />
                <span>复制提示词时带入此密钥</span>
              </label>
            </div>
          </div>

          <div className='api-key-agent-step api-key-agent-step--prompt'>
            <div className='api-key-agent-step-head'>
              <h3>将提示词发送给 Agent</h3>
              <button
                type='button'
                className='global-button api-key-agent-copy-btn'
                disabled={!canCopy}
                onClick={handleCopyPromptClick}
              >
                {copied ? <Check aria-hidden='true' /> : <Copy aria-hidden='true' />}
                <span>{copied ? '已复制' : '复制提示词'}</span>
              </button>
            </div>
            <pre
              className='api-key-agent-preview'
              tabIndex={0}
              aria-label='Agent 接入提示词预览（密钥已掩码）'
            >
              {previewPrompt}
            </pre>
          </div>
        </div>
      )}
    </section>
  );
}
