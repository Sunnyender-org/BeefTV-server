import React, { useCallback, useContext, useEffect, useRef, useState } from 'react';
import { Modal, Switch } from '@douyinfe/semi-ui';
import { StatusContext } from '../../../context/Status';
import { showError, showSuccess } from '../../../helpers/utils.jsx';
import { API } from './runtime';

const EXTERNAL_API_DISABLED_KEY = 'token_setting.external_api_disabled';
const MANUAL_CREATION_DISABLED_KEY = 'token_setting.manual_token_creation_disabled';
const MAX_CONCURRENT_KEY = 'token_setting.external_api_max_concurrent_per_user';
const IMAGE_IPM_KEY = 'token_setting.external_api_image_ipm_per_user';
const REQUEST_RPM_KEY = 'token_setting.external_api_request_rpm_per_user';

const MAX_CONCURRENT_LIMIT = 10000;
const MAX_RATE_LIMIT = 100000;

function parseBoolOption(value) {
  if (typeof value === 'boolean') return value;
  return String(value ?? '').trim().toLowerCase() === 'true';
}

function clampExternalApiLimit(value, max) {
  const text = String(value ?? '').trim();
  if (!text) return 0;
  const num = Math.floor(Number(text));
  if (!Number.isFinite(num)) return num > 0 && max ? max : 0;
  if (num < 0) return 0;
  return max ? Math.min(num, max) : num;
}

function limitsToDraft(limits) {
  return {
    maxConcurrent: String(limits.maxConcurrent),
    imageIPM: String(limits.imageIPM),
    requestRPM: String(limits.requestRPM),
  };
}

function normalizeDraftLimits(draft) {
  return {
    maxConcurrent: clampExternalApiLimit(draft.maxConcurrent, MAX_CONCURRENT_LIMIT),
    imageIPM: clampExternalApiLimit(draft.imageIPM, MAX_RATE_LIMIT),
    requestRPM: clampExternalApiLimit(draft.requestRPM, MAX_RATE_LIMIT),
  };
}

function readStatusLimits(status) {
  return {
    maxConcurrent: clampExternalApiLimit(status?.external_api_max_concurrent_per_user, MAX_CONCURRENT_LIMIT),
    imageIPM: clampExternalApiLimit(status?.external_api_image_ipm_per_user, MAX_RATE_LIMIT),
    requestRPM: clampExternalApiLimit(status?.external_api_request_rpm_per_user, MAX_RATE_LIMIT),
  };
}

export default function ExternalApiAdminBar() {
  const statusContext = useContext(StatusContext);
  const statusState = Array.isArray(statusContext) ? statusContext[0] : statusContext?.state;
  const statusDispatch = Array.isArray(statusContext) ? statusContext[1] : statusContext?.dispatch;
  const statusRef = useRef(statusState?.status || {});
  statusRef.current = statusState?.status || {};
  const statusDispatchRef = useRef(statusDispatch);
  statusDispatchRef.current = statusDispatch;

  const [loading, setLoading] = useState(true);
  const [loaded, setLoaded] = useState(false);
  const [loadFailed, setLoadFailed] = useState(false);
  const [savingKey, setSavingKey] = useState('');
  const [externalApiDisabled, setExternalApiDisabled] = useState(() =>
    Boolean(statusState?.status?.external_api_disabled),
  );
  const [manualCreationDisabled, setManualCreationDisabled] = useState(() =>
    Boolean(statusState?.status?.manual_token_creation_disabled),
  );
  const [savedLimits, setSavedLimits] = useState(() => readStatusLimits(statusState?.status));
  const [draftLimits, setDraftLimits] = useState(() =>
    limitsToDraft(readStatusLimits(statusState?.status)),
  );
  const mountedRef = useRef(true);
  const busyRef = useRef(false);
  const confirmModalRef = useRef(null);
  const loadGenRef = useRef(0);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      loadGenRef.current += 1;
      confirmModalRef.current?.destroy?.();
      confirmModalRef.current = null;
    };
  }, []);

  const syncStatusContext = useCallback(patch => {
    const dispatch = statusDispatchRef.current;
    if (typeof dispatch !== 'function') return;
    const nextStatus = {
      ...(statusRef.current || {}),
      ...patch,
    };
    statusRef.current = nextStatus;
    dispatch({
      type: 'set',
      payload: nextStatus,
    });
  }, []);

  const loadOptions = useCallback(async () => {
    const gen = ++loadGenRef.current;
    setLoading(true);
    setLoadFailed(false);
    try {
      const res = await API.get('/api/option/', { forceRefresh: true });
      const data = res?.data?.data;
      if (!mountedRef.current || gen !== loadGenRef.current) return;
      if (!Array.isArray(data)) {
        setLoadFailed(true);
        showError('外部 API 总控配置响应异常');
        return;
      }

      let nextExternalDisabled = Boolean(statusRef.current?.external_api_disabled);
      let nextManualDisabled = Boolean(statusRef.current?.manual_token_creation_disabled);
      const nextLimits = {
        maxConcurrent: 0,
        imageIPM: 0,
        requestRPM: 0,
      };
      for (const item of data) {
        if (item?.key === EXTERNAL_API_DISABLED_KEY) {
          nextExternalDisabled = parseBoolOption(item.value);
        } else if (item?.key === MANUAL_CREATION_DISABLED_KEY) {
          nextManualDisabled = parseBoolOption(item.value);
        } else if (item?.key === MAX_CONCURRENT_KEY) {
          nextLimits.maxConcurrent = clampExternalApiLimit(item.value, MAX_CONCURRENT_LIMIT);
        } else if (item?.key === IMAGE_IPM_KEY) {
          nextLimits.imageIPM = clampExternalApiLimit(item.value, MAX_RATE_LIMIT);
        } else if (item?.key === REQUEST_RPM_KEY) {
          nextLimits.requestRPM = clampExternalApiLimit(item.value, MAX_RATE_LIMIT);
        }
      }
      setExternalApiDisabled(nextExternalDisabled);
      setManualCreationDisabled(nextManualDisabled);
      setSavedLimits(nextLimits);
      setDraftLimits(limitsToDraft(nextLimits));
      setLoaded(true);
      setLoadFailed(false);
      if (statusRef.current && Object.keys(statusRef.current).length > 0) {
        const cur = statusRef.current;
        const changed =
          Boolean(cur.external_api_disabled) !== nextExternalDisabled ||
          Boolean(cur.manual_token_creation_disabled) !== nextManualDisabled ||
          clampExternalApiLimit(cur.external_api_max_concurrent_per_user, MAX_CONCURRENT_LIMIT) !==
            nextLimits.maxConcurrent ||
          clampExternalApiLimit(cur.external_api_image_ipm_per_user, MAX_RATE_LIMIT) !==
            nextLimits.imageIPM ||
          clampExternalApiLimit(cur.external_api_request_rpm_per_user, MAX_RATE_LIMIT) !==
            nextLimits.requestRPM;
        if (changed) {
          syncStatusContext({
            external_api_disabled: nextExternalDisabled,
            manual_token_creation_disabled: nextManualDisabled,
            external_api_max_concurrent_per_user: nextLimits.maxConcurrent,
            external_api_image_ipm_per_user: nextLimits.imageIPM,
            external_api_request_rpm_per_user: nextLimits.requestRPM,
          });
        }
      }
    } catch (error) {
      if (mountedRef.current && gen === loadGenRef.current) {
        setLoadFailed(true);
        showError(error?.message || '外部 API 总控配置加载失败');
      }
    } finally {
      if (mountedRef.current && gen === loadGenRef.current) {
        setLoading(false);
      }
    }
  }, [syncStatusContext]);

  useEffect(() => {
    loadOptions();
  }, [loadOptions]);

  const updateToggleOption = async (key, nextValue, successText) => {
    if (!mountedRef.current || busyRef.current || loading || !loaded) return;
    busyRef.current = true;
    setSavingKey(key);
    try {
      await API.put('/api/option/', {
        key,
        value: String(Boolean(nextValue)),
      });
      if (!mountedRef.current) return;
      const value = Boolean(nextValue);
      if (key === EXTERNAL_API_DISABLED_KEY) {
        setExternalApiDisabled(value);
        syncStatusContext({ external_api_disabled: value });
      } else if (key === MANUAL_CREATION_DISABLED_KEY) {
        setManualCreationDisabled(value);
        syncStatusContext({ manual_token_creation_disabled: value });
      }
      showSuccess(successText);
    } catch (error) {
      if (mountedRef.current) {
        showError(error?.message || '保存失败');
      }
    } finally {
      busyRef.current = false;
      if (mountedRef.current) setSavingKey('');
    }
  };

  const handleToggleExternalApi = checked => {
    if (!mountedRef.current || busyRef.current || loading || !loaded) return;
    if (checked) {
      if (confirmModalRef.current) return;
      const modal = Modal.confirm({
        title: '确认全站暂停外部 API Key 调用？',
        content:
          '开启后，所有外部手动 API Key 无法发起新请求且 /v1/models 返回空列表；BeefTV 客户端登录用户、网页在线体验、后台测渠及已提交任务的进度查询不受影响。',
        okText: '确认暂停',
        cancelText: '取消',
        okButtonProps: { type: 'danger' },
        onOk: () => {
          if (!mountedRef.current) return;
          return updateToggleOption(
            EXTERNAL_API_DISABLED_KEY,
            true,
            '已开启全站暂停外部 API Key 调用',
          );
        },
        onCancel: () => {
          confirmModalRef.current = null;
        },
        afterClose: () => {
          confirmModalRef.current = null;
        },
      });
      confirmModalRef.current = modal;
      return;
    }
    updateToggleOption(
      EXTERNAL_API_DISABLED_KEY,
      false,
      '已恢复外部 API Key 调用（单渠道限制仍生效）',
    );
  };

  const handleToggleManualCreation = checked => {
    if (!mountedRef.current || busyRef.current || loading || !loaded) return;
    updateToggleOption(
      MANUAL_CREATION_DISABLED_KEY,
      checked,
      checked ? '已关闭网页端创建新 API Key 入口' : '已恢复网页端创建新 API Key 入口',
    );
  };

  const normalizedDraft = normalizeDraftLimits(draftLimits);
  const limitsDirty =
    loaded &&
    (normalizedDraft.maxConcurrent !== savedLimits.maxConcurrent ||
      normalizedDraft.imageIPM !== savedLimits.imageIPM ||
      normalizedDraft.requestRPM !== savedLimits.requestRPM);

  const handleSaveLimits = async event => {
    event?.preventDefault?.();
    if (!mountedRef.current || busyRef.current || loading || !loaded || !limitsDirty) return;

    const updates = [];
    if (normalizedDraft.maxConcurrent !== savedLimits.maxConcurrent) {
      updates.push([MAX_CONCURRENT_KEY, String(normalizedDraft.maxConcurrent)]);
    }
    if (normalizedDraft.imageIPM !== savedLimits.imageIPM) {
      updates.push([IMAGE_IPM_KEY, String(normalizedDraft.imageIPM)]);
    }
    if (normalizedDraft.requestRPM !== savedLimits.requestRPM) {
      updates.push([REQUEST_RPM_KEY, String(normalizedDraft.requestRPM)]);
    }
    if (updates.length === 0) return;

    busyRef.current = true;
    setSavingKey('limits');
    try {
      const results = await Promise.allSettled(
        updates.map(([key, value]) => API.put('/api/option/', { key, value })),
      );
      if (!mountedRef.current) return;
      const rejected = results.find(item => item.status === 'rejected');
      if (rejected) {
        showError(rejected.reason?.message || '保存限流配置失败');
        await loadOptions();
        return;
      }
      setSavedLimits(normalizedDraft);
      setDraftLimits(limitsToDraft(normalizedDraft));
      syncStatusContext({
        external_api_max_concurrent_per_user: normalizedDraft.maxConcurrent,
        external_api_image_ipm_per_user: normalizedDraft.imageIPM,
        external_api_request_rpm_per_user: normalizedDraft.requestRPM,
      });
      showSuccess('外部 API 限流配置已保存并立即生效');
    } finally {
      busyRef.current = false;
      if (mountedRef.current) setSavingKey('');
    }
  };

  const handleLimitChange = (field, raw) => {
    const digitsOnly = String(raw ?? '').replace(/[^\d]/g, '');
    setDraftLimits(prev => ({
      ...prev,
      [field]: digitsOnly,
    }));
  };

  const handleLimitBlur = (field, max) => {
    setDraftLimits(prev => ({
      ...prev,
      [field]: String(clampExternalApiLimit(prev[field], max)),
    }));
  };

  const handleLimitKeyDown = event => {
    if (event.key === 'Escape') {
      event.preventDefault();
      setDraftLimits(limitsToDraft(savedLimits));
    }
  };

  const controlsDisabled = loading || !loaded || Boolean(savingKey);

  return (
    <section className='api-key-admin-bar' aria-labelledby='api-key-admin-bar-title'>
      <div className='api-key-admin-bar-row api-key-admin-bar-row--top'>
        <div className='api-key-admin-bar-heading'>
          <h2 id='api-key-admin-bar-title'>外部 API 总控</h2>
          <span className='api-key-tag'>超级管理员</span>
          {loadFailed && !loaded ? (
            <>
              <span className='api-key-admin-bar-note is-paused'>
                配置读取失败，控件已锁定
              </span>
              <button
                type='button'
                className='global-row-action api-key-admin-retry'
                disabled={loading}
                onClick={loadOptions}
              >
                重试加载
              </button>
            </>
          ) : (
            <span
              className={`api-key-admin-bar-note${externalApiDisabled ? ' is-paused' : ''}`}
            >
              {externalApiDisabled
                ? '外部手动 Key 已全站暂停，不影响客户端与网页体验'
                : '仅约束外部手动 Key，不影响客户端登录与网页体验'}
            </span>
          )}
        </div>

        <div className='api-key-admin-bar-switches'>
          <div className='api-key-admin-switch'>
            <span id='api-key-admin-pause-label'>全站暂停外部 API</span>
            <Switch
              size='small'
              aria-labelledby='api-key-admin-pause-label'
              checked={externalApiDisabled}
              loading={loading || savingKey === EXTERNAL_API_DISABLED_KEY}
              disabled={controlsDisabled}
              onChange={handleToggleExternalApi}
            />
          </div>
          <div className='api-key-admin-switch'>
            <span id='api-key-admin-create-label'>禁止网页新建 Key</span>
            <Switch
              size='small'
              aria-labelledby='api-key-admin-create-label'
              checked={manualCreationDisabled}
              loading={loading || savingKey === MANUAL_CREATION_DISABLED_KEY}
              disabled={controlsDisabled}
              onChange={handleToggleManualCreation}
            />
          </div>
        </div>
      </div>

      <form
        className='api-key-admin-bar-row api-key-admin-bar-row--limits'
        onSubmit={handleSaveLimits}
        noValidate
      >
        <div className='api-key-admin-fields'>
          <label className='api-key-admin-field'>
            <span>单用户并发</span>
            <input
              type='text'
              inputMode='numeric'
              maxLength={5}
              aria-label='单用户并发上限'
              value={draftLimits.maxConcurrent}
              disabled={controlsDisabled}
              onChange={e => handleLimitChange('maxConcurrent', e.target.value)}
              onBlur={() => handleLimitBlur('maxConcurrent', MAX_CONCURRENT_LIMIT)}
              onKeyDown={handleLimitKeyDown}
            />
          </label>
          <label className='api-key-admin-field'>
            <span>生图 IPM</span>
            <input
              type='text'
              inputMode='numeric'
              maxLength={6}
              aria-label='生图 IPM（张/分）'
              value={draftLimits.imageIPM}
              disabled={controlsDisabled}
              onChange={e => handleLimitChange('imageIPM', e.target.value)}
              onBlur={() => handleLimitBlur('imageIPM', MAX_RATE_LIMIT)}
              onKeyDown={handleLimitKeyDown}
            />
            <span className='api-key-admin-unit'>张/分</span>
          </label>
          <label className='api-key-admin-field'>
            <span>总请求 RPM</span>
            <input
              type='text'
              inputMode='numeric'
              maxLength={6}
              aria-label='总请求 RPM（次/分）'
              value={draftLimits.requestRPM}
              disabled={controlsDisabled}
              onChange={e => handleLimitChange('requestRPM', e.target.value)}
              onBlur={() => handleLimitBlur('requestRPM', MAX_RATE_LIMIT)}
              onKeyDown={handleLimitKeyDown}
            />
            <span className='api-key-admin-unit'>次/分</span>
          </label>
          <span className='api-key-admin-hint'>0 表示不限</span>
        </div>

        <button
          type='submit'
          className='global-button api-key-admin-save'
          disabled={controlsDisabled || !limitsDirty}
        >
          {savingKey === 'limits' ? '保存中…' : '保存限流'}
        </button>
      </form>
    </section>
  );
}
