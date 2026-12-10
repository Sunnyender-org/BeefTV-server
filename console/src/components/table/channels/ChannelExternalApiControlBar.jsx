import React, { useCallback, useContext, useEffect, useState } from 'react';
import {
  Button,
  Card,
  InputNumber,
  Modal,
  Space,
  Switch,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import { useTranslation } from 'react-i18next';
import { StatusContext } from '../../../context/Status';
import { UserContext } from '../../../context/User';
import { API, isRoot, showError, showSuccess, toBoolean } from '../../../helpers';

const EXTERNAL_API_DISABLED_KEY = 'token_setting.external_api_disabled';
const MANUAL_CREATION_DISABLED_KEY =
  'token_setting.manual_token_creation_disabled';
const MAX_CONCURRENT_KEY = 'token_setting.external_api_max_concurrent_per_user';
const IMAGE_IPM_KEY = 'token_setting.external_api_image_ipm_per_user';
const REQUEST_RPM_KEY = 'token_setting.external_api_request_rpm_per_user';

const toNonNegInt = (value, max) => {
  const num = Math.floor(Number(value));
  if (!Number.isFinite(num) || num < 0) return 0;
  return max ? Math.min(num, max) : num;
};

export default function ChannelExternalApiControlBar() {
  const { t } = useTranslation();
  const statusContext = useContext(StatusContext);
  const statusState = Array.isArray(statusContext)
    ? statusContext[0]
    : statusContext?.state;
  const statusDispatch = Array.isArray(statusContext)
    ? statusContext[1]
    : statusContext?.dispatch;
  const userContext = useContext(UserContext);
  const userState = Array.isArray(userContext)
    ? userContext[0]
    : userContext?.state;
  const canManageGlobalOptions =
    userState?.user?.role != null
      ? Number(userState.user.role) >= 100
      : isRoot();

  const [loading, setLoading] = useState(false);
  const [savingKey, setSavingKey] = useState('');
  const [externalApiDisabled, setExternalApiDisabled] = useState(() =>
    Boolean(statusState?.status?.external_api_disabled),
  );
  const [manualCreationDisabled, setManualCreationDisabled] = useState(() =>
    Boolean(statusState?.status?.manual_token_creation_disabled),
  );
  const [savedLimits, setSavedLimits] = useState(() => ({
    maxConcurrent: toNonNegInt(
      statusState?.status?.external_api_max_concurrent_per_user,
      10000,
    ),
    imageIPM: toNonNegInt(
      statusState?.status?.external_api_image_ipm_per_user,
      100000,
    ),
    requestRPM: toNonNegInt(
      statusState?.status?.external_api_request_rpm_per_user,
      100000,
    ),
  }));
  const [draftLimits, setDraftLimits] = useState(savedLimits);

  const syncStatusContext = useCallback(
    (patch) => {
      if (typeof statusDispatch !== 'function') return;
      statusDispatch({
        type: 'set',
        payload: {
          ...(statusState?.status || {}),
          ...patch,
        },
      });
    },
    [statusDispatch, statusState],
  );

  useEffect(() => {
    if (canManageGlobalOptions) return;
    setExternalApiDisabled(Boolean(statusState?.status?.external_api_disabled));
    setManualCreationDisabled(
      Boolean(statusState?.status?.manual_token_creation_disabled),
    );
    const nextLimits = {
      maxConcurrent: toNonNegInt(
        statusState?.status?.external_api_max_concurrent_per_user,
        10000,
      ),
      imageIPM: toNonNegInt(
        statusState?.status?.external_api_image_ipm_per_user,
        100000,
      ),
      requestRPM: toNonNegInt(
        statusState?.status?.external_api_request_rpm_per_user,
        100000,
      ),
    };
    setSavedLimits(nextLimits);
    setDraftLimits(nextLimits);
  }, [
    canManageGlobalOptions,
    statusState?.status?.external_api_disabled,
    statusState?.status?.manual_token_creation_disabled,
    statusState?.status?.external_api_max_concurrent_per_user,
    statusState?.status?.external_api_image_ipm_per_user,
    statusState?.status?.external_api_request_rpm_per_user,
  ]);

  const loadOptions = useCallback(async () => {
    if (!canManageGlobalOptions) return;
    setLoading(true);
    try {
      const res = await API.get('/api/option/');
      const { success, message, data } = res.data || {};
      if (!success || !Array.isArray(data)) {
        if (message) showError(message);
        return;
      }
      const nextLimits = {
        maxConcurrent: 0,
        imageIPM: 0,
        requestRPM: 0,
      };
      data.forEach((item) => {
        if (item.key === EXTERNAL_API_DISABLED_KEY) {
          setExternalApiDisabled(toBoolean(item.value));
        } else if (item.key === MANUAL_CREATION_DISABLED_KEY) {
          setManualCreationDisabled(toBoolean(item.value));
        } else if (item.key === MAX_CONCURRENT_KEY) {
          nextLimits.maxConcurrent = toNonNegInt(item.value, 10000);
        } else if (item.key === IMAGE_IPM_KEY) {
          nextLimits.imageIPM = toNonNegInt(item.value, 100000);
        } else if (item.key === REQUEST_RPM_KEY) {
          nextLimits.requestRPM = toNonNegInt(item.value, 100000);
        }
      });
      setSavedLimits(nextLimits);
      setDraftLimits(nextLimits);
    } catch {
      showError(t('外部 API 总控开关加载失败'));
    } finally {
      setLoading(false);
    }
  }, [canManageGlobalOptions, t]);

  useEffect(() => {
    loadOptions();
  }, [loadOptions]);

  const updateOption = async (key, nextValue, successText) => {
    if (!canManageGlobalOptions) return;
    setSavingKey(key);
    try {
      const res = await API.put('/api/option/', {
        key,
        value: String(Boolean(nextValue)),
      });
      const { success, message } = res.data || {};
      if (!success) {
        showError(message || t('保存失败'));
        return;
      }
      if (key === EXTERNAL_API_DISABLED_KEY) {
        const value = Boolean(nextValue);
        setExternalApiDisabled(value);
        syncStatusContext({ external_api_disabled: value });
      } else if (key === MANUAL_CREATION_DISABLED_KEY) {
        const value = Boolean(nextValue);
        setManualCreationDisabled(value);
        syncStatusContext({ manual_token_creation_disabled: value });
      }
      showSuccess(successText);
    } catch (error) {
      showError(error?.message || t('保存失败'));
    } finally {
      setSavingKey('');
    }
  };

  const limitsDirty =
    draftLimits.maxConcurrent !== savedLimits.maxConcurrent ||
    draftLimits.imageIPM !== savedLimits.imageIPM ||
    draftLimits.requestRPM !== savedLimits.requestRPM;

  const handleSaveLimits = async () => {
    if (!canManageGlobalOptions || !limitsDirty) return;
    const normalized = {
      maxConcurrent: toNonNegInt(draftLimits.maxConcurrent, 10000),
      imageIPM: toNonNegInt(draftLimits.imageIPM, 100000),
      requestRPM: toNonNegInt(draftLimits.requestRPM, 100000),
    };
    const updates = [];
    if (normalized.maxConcurrent !== savedLimits.maxConcurrent) {
      updates.push([MAX_CONCURRENT_KEY, String(normalized.maxConcurrent)]);
    }
    if (normalized.imageIPM !== savedLimits.imageIPM) {
      updates.push([IMAGE_IPM_KEY, String(normalized.imageIPM)]);
    }
    if (normalized.requestRPM !== savedLimits.requestRPM) {
      updates.push([REQUEST_RPM_KEY, String(normalized.requestRPM)]);
    }
    if (updates.length === 0) return;

    setSavingKey('limits');
    try {
      const results = await Promise.all(
        updates.map(([key, value]) => API.put('/api/option/', { key, value })),
      );
      const failed = results.find((res) => !res?.data?.success);
      if (failed) {
        showError(failed?.data?.message || t('保存限流配置失败'));
        await loadOptions();
        return;
      }
      setSavedLimits(normalized);
      setDraftLimits(normalized);
      syncStatusContext({
        external_api_max_concurrent_per_user: normalized.maxConcurrent,
        external_api_image_ipm_per_user: normalized.imageIPM,
        external_api_request_rpm_per_user: normalized.requestRPM,
      });
      showSuccess(t('外部 API 限流配置已保存并立即生效'));
    } catch (error) {
      showError(error?.message || t('保存限流配置失败'));
      await loadOptions();
    } finally {
      setSavingKey('');
    }
  };

  const handleToggleExternalApi = (checked) => {
    if (checked) {
      Modal.confirm({
        title: t('确认全站暂停外部 API Key 调用？'),
        content: t(
          '开启后，所有外部手动 API Key 无法发起新请求且 /v1/models 返回空列表；BeefTV 客户端登录用户、网页在线体验、后台测渠及已提交任务的进度查询不受影响。',
        ),
        okButtonProps: { type: 'danger' },
        onOk: () =>
          updateOption(
            EXTERNAL_API_DISABLED_KEY,
            true,
            t('已开启全站暂停外部 API Key 调用'),
          ),
      });
      return;
    }
    updateOption(
      EXTERNAL_API_DISABLED_KEY,
      false,
      t('已恢复外部 API Key 调用（单渠道限制仍生效）'),
    );
  };

  const handleToggleManualCreation = (checked) => {
    updateOption(
      MANUAL_CREATION_DISABLED_KEY,
      checked,
      checked
        ? t('已关闭网页端创建新 API Key 入口')
        : t('已恢复网页端创建新 API Key 入口'),
    );
  };

  return (
    <Card bodyStyle={{ padding: '12px 16px' }} style={{ marginBottom: 12 }}>
      <div
        style={{
          display: 'flex',
          flexDirection: 'column',
          gap: 10,
        }}
      >
        <div
          style={{
            display: 'flex',
            flexWrap: 'wrap',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: 12,
          }}
        >
          <Space wrap align='center' spacing={8}>
            <Typography.Text strong>{t('外部 API Key 总控')}</Typography.Text>
            <Tag color={externalApiDisabled ? 'red' : 'green'} type='light'>
              {externalApiDisabled
                ? t('全站外部 API 已暂停')
                : t('外部 API 按渠道开放')}
            </Tag>
            <Tag
              color={manualCreationDisabled ? 'orange' : 'grey'}
              type='light'
            >
              {manualCreationDisabled
                ? t('已关闭新建 Key')
                : t('允许新建 Key')}
            </Tag>
            {savedLimits.maxConcurrent > 0 && (
              <Tag color='blue' type='light'>
                {t('外部并发')} {savedLimits.maxConcurrent}
              </Tag>
            )}
            {savedLimits.imageIPM > 0 && (
              <Tag color='blue' type='light'>
                {t('生图 IPM')} {savedLimits.imageIPM}
              </Tag>
            )}
            {savedLimits.requestRPM > 0 && (
              <Tag color='blue' type='light'>
                {t('总 RPM')} {savedLimits.requestRPM}
              </Tag>
            )}
            <Typography.Text type='tertiary' size='small'>
              {t('不影响 BeefTV 客户端登录、网页体验与已提交任务取结果')}
            </Typography.Text>
          </Space>

          {canManageGlobalOptions ? (
            <Space wrap align='center' spacing={16}>
              <Space align='center' spacing={8}>
                <Typography.Text size='small'>
                  {t('全站暂停外部 API')}
                </Typography.Text>
                <Switch
                  size='small'
                  checked={externalApiDisabled}
                  loading={loading || savingKey === EXTERNAL_API_DISABLED_KEY}
                  disabled={loading || Boolean(savingKey)}
                  onChange={handleToggleExternalApi}
                />
              </Space>
              <Space align='center' spacing={8}>
                <Typography.Text size='small'>
                  {t('禁止网页新建 Key')}
                </Typography.Text>
                <Switch
                  size='small'
                  checked={manualCreationDisabled}
                  loading={
                    loading || savingKey === MANUAL_CREATION_DISABLED_KEY
                  }
                  disabled={loading || Boolean(savingKey)}
                  onChange={handleToggleManualCreation}
                />
              </Space>
            </Space>
          ) : (
            <Typography.Text type='tertiary' size='small'>
              {t('仅超级管理员可修改总控开关与限流')}
            </Typography.Text>
          )}
        </div>

        {canManageGlobalOptions && (
          <div
            style={{
              display: 'flex',
              flexWrap: 'wrap',
              alignItems: 'center',
              justifyContent: 'space-between',
              gap: 12,
              paddingTop: 8,
              borderTop: '1px solid var(--semi-color-border)',
            }}
          >
            <Space wrap align='center' spacing={16}>
              <Space align='center' spacing={6}>
                <Typography.Text size='small'>
                  {t('单用户并发上限')}
                </Typography.Text>
                <InputNumber
                  size='small'
                  min={0}
                  max={10000}
                  step={1}
                  precision={0}
                  style={{ width: 88 }}
                  placeholder='0=不限'
                  disabled={loading || Boolean(savingKey)}
                  value={draftLimits.maxConcurrent}
                  onChange={(value) =>
                    setDraftLimits((prev) => ({
                      ...prev,
                      maxConcurrent: toNonNegInt(value, 10000),
                    }))
                  }
                />
              </Space>
              <Space align='center' spacing={6}>
                <Typography.Text size='small'>
                  {t('生图 IPM（张/分）')}
                </Typography.Text>
                <InputNumber
                  size='small'
                  min={0}
                  max={100000}
                  step={1}
                  precision={0}
                  style={{ width: 88 }}
                  placeholder='0=不限'
                  disabled={loading || Boolean(savingKey)}
                  value={draftLimits.imageIPM}
                  onChange={(value) =>
                    setDraftLimits((prev) => ({
                      ...prev,
                      imageIPM: toNonNegInt(value, 100000),
                    }))
                  }
                />
              </Space>
              <Space align='center' spacing={6}>
                <Typography.Text size='small'>
                  {t('总请求 RPM（次/分）')}
                </Typography.Text>
                <InputNumber
                  size='small'
                  min={0}
                  max={100000}
                  step={1}
                  precision={0}
                  style={{ width: 88 }}
                  placeholder='0=不限'
                  disabled={loading || Boolean(savingKey)}
                  value={draftLimits.requestRPM}
                  onChange={(value) =>
                    setDraftLimits((prev) => ({
                      ...prev,
                      requestRPM: toNonNegInt(value, 100000),
                    }))
                  }
                />
              </Space>
              <Typography.Text type='tertiary' size='small'>
                {t('0 表示不限，仅限制外部手动 API Key 写提交')}
              </Typography.Text>
            </Space>

            <Button
              size='small'
              type='primary'
              theme='solid'
              loading={savingKey === 'limits'}
              disabled={loading || Boolean(savingKey) || !limitsDirty}
              onClick={handleSaveLimits}
            >
              {t('保存限流')}
            </Button>
          </div>
        )}
      </div>
    </Card>
  );
}
