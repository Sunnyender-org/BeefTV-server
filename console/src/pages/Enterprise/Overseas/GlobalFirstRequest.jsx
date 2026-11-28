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

import React, { useEffect, useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { API } from './runtime';
import { copy } from '../../../helpers/utils.jsx';
import {
  FIRST_REQUEST_KEY_PLACEHOLDER,
  FIRST_REQUEST_MODEL,
  buildFirstCallCurl,
  formatRevealedApiKey,
  selectUsableApiKeys,
} from './global-console-state.js';

export const FIRST_REQUEST_COPY = {
  title: '首次调用',
  step1Number: '01',
  step1Title: '选择 API 密钥',
  step1Copy: '选择用于下方请求的密钥。',
  step1Empty: '请先创建一把密钥。',
  createKey: '创建 API 密钥',
  selectAria: 'API 密钥',
  loadingKeys: '正在读取密钥…',
  step2Number: '02',
  step2Title: '复制请求',
  step2Copy: '文本接入示例。请使用模型列表中实际可用的模型。',
  pasteHint: '将 $BEEFAPI_KEY 替换为你创建的密钥。',
  loadingKey: '正在读取所选密钥…',
  codeLabel: 'curl',
  copy: '复制',
  copied: '已复制',
  copyAria: '复制请求',
  step3Number: '03',
  step3Title: '检查调用记录',
  step3Copy: '调用完成后刷新，查看最新请求数量。',
  check: '检查调用记录',
  checking: '正在检查…',
};

export const revealTokenKey = async (tokenId, post) => {
  if (!tokenId || typeof post !== 'function') return '';
  try {
    const response = await post(`/api/token/${tokenId}/key`);
    return formatRevealedApiKey(response?.data?.data?.key);
  } catch (_) {
    return '';
  }
};

export function GlobalFirstRequestView({
  keys = [],
  selectedId = '',
  apiKey = '',
  copyLabel = FIRST_REQUEST_COPY.copy,
  checking = false,
  loadingKeys = false,
  loadingKey = false,
  onSelect,
  onCopy,
  onCheck,
}) {
  const hasKeys = keys.length > 0;
  const curlKey = apiKey || FIRST_REQUEST_KEY_PLACEHOLDER;
  const curl = buildFirstCallCurl(curlKey, FIRST_REQUEST_MODEL);
  const showPasteHint = !apiKey && !loadingKey;

  return (
    <section
      className='global-first-request'
      aria-labelledby='first-request-title'
    >
      <div className='global-first-request-head'>
        <h3 id='first-request-title'>{FIRST_REQUEST_COPY.title}</h3>
      </div>

      <ol className='global-first-request-steps'>
        <li className='global-first-request-step'>
          <div className='global-first-request-step-index'>
            {FIRST_REQUEST_COPY.step1Number}
          </div>
          <div className='global-first-request-step-body'>
            <h4>{FIRST_REQUEST_COPY.step1Title}</h4>
            <p>
              {loadingKeys
                ? FIRST_REQUEST_COPY.loadingKeys
                : hasKeys
                  ? FIRST_REQUEST_COPY.step1Copy
                  : FIRST_REQUEST_COPY.step1Empty}
            </p>
            {hasKeys ? (
              <label className='global-first-request-field'>
                <span>{FIRST_REQUEST_COPY.selectAria}</span>
                <select
                  aria-label={FIRST_REQUEST_COPY.selectAria}
                  value={String(selectedId)}
                  onChange={(event) => onSelect?.(event.target.value)}
                >
                  {keys.map((token) => (
                    <option key={token.id} value={String(token.id)}>
                      {token.name || `Key ${token.id}`}
                    </option>
                  ))}
                </select>
              </label>
            ) : loadingKeys ? null : (
              <Link className='global-button' to='/console/token'>
                {FIRST_REQUEST_COPY.createKey}
              </Link>
            )}
          </div>
        </li>

        <li className='global-first-request-step'>
          <div className='global-first-request-step-index'>
            {FIRST_REQUEST_COPY.step2Number}
          </div>
          <div className='global-first-request-step-body'>
            <h4>{FIRST_REQUEST_COPY.step2Title}</h4>
            <p>{FIRST_REQUEST_COPY.step2Copy}</p>
            <div className='global-first-request-codewrap'>
              <div className='global-first-request-codehead'>
                <span>{FIRST_REQUEST_COPY.codeLabel}</span>
                <button
                  type='button'
                  aria-label={FIRST_REQUEST_COPY.copyAria}
                  aria-live='polite'
                  onClick={onCopy}
                >
                  {copyLabel}
                </button>
              </div>
              <pre className='global-code'>{curl}</pre>
            </div>
            {loadingKey ? (
              <p className='global-first-request-hint'>
                {FIRST_REQUEST_COPY.loadingKey}
              </p>
            ) : showPasteHint ? (
              <p className='global-first-request-hint'>
                {FIRST_REQUEST_COPY.pasteHint}
              </p>
            ) : null}
          </div>
        </li>

        <li className='global-first-request-step'>
          <div className='global-first-request-step-index'>
            {FIRST_REQUEST_COPY.step3Number}
          </div>
          <div className='global-first-request-step-body'>
            <h4>{FIRST_REQUEST_COPY.step3Title}</h4>
            <p>{FIRST_REQUEST_COPY.step3Copy}</p>
            <button
              className='global-button secondary'
              type='button'
              disabled={checking}
              onClick={onCheck}
            >
              {checking
                ? FIRST_REQUEST_COPY.checking
                : FIRST_REQUEST_COPY.check}
            </button>
          </div>
        </li>
      </ol>
    </section>
  );
}

const GlobalFirstRequest = ({ tokens = [], checking = false, onCheck }) => {
  const keys = useMemo(() => selectUsableApiKeys(tokens), [tokens]);
  const [selectedId, setSelectedId] = useState(() => keys[0]?.id || '');
  const [apiKey, setApiKey] = useState('');
  const [loadingKey, setLoadingKey] = useState(false);
  const [copyLabel, setCopyLabel] = useState(FIRST_REQUEST_COPY.copy);
  const [keysReady, setKeysReady] = useState(!checking);

  useEffect(() => {
    if (!checking) setKeysReady(true);
  }, [checking]);

  useEffect(() => {
    if (keys.some((token) => String(token.id) === String(selectedId))) return;
    setSelectedId(keys[0]?.id || '');
  }, [keys, selectedId]);

  useEffect(() => {
    if (!selectedId) {
      setApiKey('');
      setLoadingKey(false);
      return undefined;
    }

    let cancelled = false;
    setLoadingKey(true);
    setApiKey('');
    revealTokenKey(selectedId, (path) => API.post(path)).then((key) => {
      if (cancelled) return;
      setApiKey(key);
      setLoadingKey(false);
    });

    return () => {
      cancelled = true;
    };
  }, [selectedId]);

  const handleCopy = async () => {
    const text = buildFirstCallCurl(
      apiKey || FIRST_REQUEST_KEY_PLACEHOLDER,
      FIRST_REQUEST_MODEL,
    );
    if (!(await copy(text))) return;
    setCopyLabel(FIRST_REQUEST_COPY.copied);
    window.setTimeout(() => setCopyLabel(FIRST_REQUEST_COPY.copy), 1400);
  };

  return (
    <GlobalFirstRequestView
      keys={keys}
      selectedId={selectedId}
      apiKey={apiKey}
      copyLabel={copyLabel}
      checking={checking}
      loadingKeys={!keysReady && keys.length === 0}
      loadingKey={loadingKey}
      onSelect={setSelectedId}
      onCopy={handleCopy}
      onCheck={onCheck}
    />
  );
};

export default GlobalFirstRequest;
