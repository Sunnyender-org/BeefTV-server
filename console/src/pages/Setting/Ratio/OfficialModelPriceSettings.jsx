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

import React, { useCallback, useEffect, useMemo, useState } from 'react';
import {
  Banner,
  Button,
  Input,
  InputNumber,
  Modal,
  Select,
  Space,
  Spin,
  Table,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import {
  IconPlus,
  IconRefresh,
  IconSave,
  IconSearch,
} from '@douyinfe/semi-icons';
import { useTranslation } from 'react-i18next';
import { API, showError, showSuccess } from '../../../helpers';
import {
  ENTERPRISE_DISPLAY_KIND_LABELS,
  ENTERPRISE_DISPLAY_KIND_OPTIONS,
  ENTERPRISE_PRICING_PREVIEW_URL,
} from './enterprise-pricing-display-state';
import {
  OFFICIAL_MODEL_PRICES_BUILTIN_KEY,
  OFFICIAL_MODEL_PRICES_OPTION_KEY,
  OFFICIAL_PER_SECOND_RESOLUTIONS,
  buildOfficialModelPricesOptionValue,
  formatPerSecondSummary,
  normalizeOfficialModelName,
  normalizePerSecondMap,
  parseOfficialModelPricesValue,
  perRequestOfficialUnitSuffix,
  positiveOfficialPriceOrNull,
  resolveOfficialPriceEntry,
} from './official-model-price-state';

const { Text } = Typography;

export default function OfficialModelPriceSettings({ options, refresh }) {
  const { t } = useTranslation();
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [modelMetaMap, setModelMetaMap] = useState({});
  const [draft, setDraft] = useState({});
  const [searchText, setSearchText] = useState('');
  const [filterMode, setFilterMode] = useState('all');
  const [newModelId, setNewModelId] = useState('');
  const [perSecondModal, setPerSecondModal] = useState(null);
  const [customResName, setCustomResName] = useState('');

  const builtinPrices = useMemo(
    () =>
      parseOfficialModelPricesValue(
        options?.[OFFICIAL_MODEL_PRICES_BUILTIN_KEY],
      ),
    [options],
  );

  useEffect(() => {
    setDraft(
      parseOfficialModelPricesValue(
        options?.[OFFICIAL_MODEL_PRICES_OPTION_KEY],
      ),
    );
  }, [options]);

  const loadPricingModels = useCallback(async () => {
    setLoading(true);
    try {
      const [previewRes, pricingRes] = await Promise.allSettled([
        API.get(ENTERPRISE_PRICING_PREVIEW_URL),
        API.get('/api/pricing'),
      ]);
      const nextMeta = {};
      if (
        previewRes.status === 'fulfilled' &&
        previewRes.value?.data?.success &&
        Array.isArray(previewRes.value.data?.data?.models)
      ) {
        for (const item of previewRes.value.data.data.models) {
          const key = normalizeOfficialModelName(item?.model_name);
          if (!key) continue;
          nextMeta[key] = {
            model_name: key,
            display_kind: item.display_kind || '',
            mode: item.mode || '',
            unit: item.unit || '',
            in_enterprise_catalog: true,
          };
        }
      }
      if (
        pricingRes.status === 'fulfilled' &&
        pricingRes.value?.data?.success &&
        Array.isArray(pricingRes.value.data?.data)
      ) {
        for (const item of pricingRes.value.data.data) {
          const key = normalizeOfficialModelName(item?.model_name);
          if (!key) continue;
          if (!nextMeta[key]) {
            nextMeta[key] = {
              model_name: key,
              display_kind: '',
              mode: item.quota_type === 1 ? 'per_request' : 'tokens',
              unit: '',
              in_enterprise_catalog: false,
            };
          }
          nextMeta[key].quota_type = item.quota_type;
        }
      }
      setModelMetaMap(nextMeta);
    } catch (error) {
      showError(error?.message || t('加载模型列表失败'));
    } finally {
      setLoading(false);
    }
  }, [t]);

  useEffect(() => {
    loadPricingModels();
  }, [loadPricingModels]);

  const rows = useMemo(() => {
    const names = new Set([
      ...Object.keys(modelMetaMap),
      ...Object.keys(builtinPrices),
      ...Object.keys(draft),
    ]);

    return Array.from(names)
      .filter(Boolean)
      .sort((a, b) => {
        const entA = modelMetaMap[a]?.in_enterprise_catalog ? 0 : 1;
        const entB = modelMetaMap[b]?.in_enterprise_catalog ? 0 : 1;
        if (entA !== entB) return entA - entB;
        return a.localeCompare(b);
      })
      .map((modelName) => {
        const meta = modelMetaMap[modelName] || {};
        const resolved = resolveOfficialPriceEntry(
          modelName,
          draft,
          builtinPrices,
        );
        const eff = resolved.effective || {};
        return {
          key: modelName,
          model_name: modelName,
          status: resolved.status,
          has_draft: resolved.hasDraft,
          has_builtin: Boolean(resolved.builtin),
          display_kind: meta.display_kind || '',
          unit: meta.unit || '',
          quota_type: meta.quota_type,
          in_enterprise_catalog: Boolean(meta.in_enterprise_catalog),
          input: eff.input,
          output: eff.output,
          per_request: eff.per_request,
          per_second: eff.per_second || {},
          video_token_rates: Array.isArray(eff.video_token_rates)
            ? eff.video_token_rates
            : [],
          source: eff.source || '',
        };
      });
  }, [builtinPrices, draft, modelMetaMap]);

  const filteredRows = useMemo(() => {
    const keyword = searchText.trim().toLowerCase();
    return rows.filter((row) => {
      if (filterMode === 'custom' && row.status !== 'custom') return false;
      if (filterMode === 'builtin' && row.status !== 'builtin') return false;
      if (filterMode === 'empty' && row.status !== 'empty') return false;
      if (filterMode === 'enterprise' && !row.in_enterprise_catalog)
        return false;
      if (
        !['all', 'custom', 'builtin', 'empty', 'enterprise'].includes(
          filterMode,
        ) &&
        row.display_kind !== filterMode
      ) {
        return false;
      }
      if (!keyword) return true;
      return (
        row.model_name.includes(keyword) ||
        row.source.toLowerCase().includes(keyword)
      );
    });
  }, [rows, searchText, filterMode]);

  const updateDraftField = useCallback(
    (modelName, field, value) => {
      const normalized = normalizeOfficialModelName(modelName);
      setDraft((prev) => {
        // Seed from built-in default on first edit so modifying one field
        // (e.g. source or one resolution) does not drop the other built-in fields.
        const base = prev[normalized]
          ? { ...prev[normalized] }
          : builtinPrices[normalized]
            ? {
                ...builtinPrices[normalized],
                ...(builtinPrices[normalized].per_second
                  ? { per_second: { ...builtinPrices[normalized].per_second } }
                  : {}),
              }
            : {};
        return {
          ...prev,
          [normalized]: {
            ...base,
            [field]: value,
          },
        };
      });
    },
    [builtinPrices],
  );

  const resetCustomRow = useCallback((modelName) => {
    const normalized = normalizeOfficialModelName(modelName);
    setDraft((prev) => {
      if (!(normalized in prev)) return prev;
      const next = { ...prev };
      delete next[normalized];
      return next;
    });
  }, []);

  const openPerSecondEditor = useCallback((record) => {
    setCustomResName('');
    setPerSecondModal({
      model_name: record.model_name,
      values: { ...normalizePerSecondMap(record.per_second) },
    });
  }, []);

  const commitPerSecondModal = () => {
    if (!perSecondModal) return;
    updateDraftField(
      perSecondModal.model_name,
      'per_second',
      normalizePerSecondMap(perSecondModal.values),
    );
    setPerSecondModal(null);
  };

  const addCustomResolution = () => {
    const key = customResName.trim().toLowerCase();
    if (!key || !perSecondModal) return;
    setPerSecondModal((prev) => ({
      ...prev,
      values: {
        ...prev.values,
        [key]: prev.values[key] ?? '',
      },
    }));
    setCustomResName('');
  };

  const addModelRow = () => {
    const key = normalizeOfficialModelName(newModelId);
    if (!key) return;
    setDraft((prev) => (prev[key] ? prev : { ...prev, [key]: {} }));
    setNewModelId('');
    setFilterMode('all');
    setSearchText(key);
  };

  const save = async () => {
    setSaving(true);
    try {
      const res = await API.put('/api/option/', {
        key: OFFICIAL_MODEL_PRICES_OPTION_KEY,
        value: buildOfficialModelPricesOptionValue(draft),
      });
      if (!res?.data?.success) {
        throw new Error(res?.data?.message || t('保存失败，请重试'));
      }
      showSuccess(t('保存成功'));
      await refresh?.();
      await loadPricingModels();
    } catch (error) {
      showError(error?.message || t('保存失败，请重试'));
    } finally {
      setSaving(false);
    }
  };

  const columns = useMemo(
    () => [
      {
        title: t('模型名称'),
        dataIndex: 'model_name',
        key: 'model_name',
        width: 240,
        render: (text, record) => (
          <Space vertical align='start' spacing={4}>
            <Space spacing={6} wrap>
              <Text strong>{text}</Text>
              {record.status === 'custom' ? (
                <Tag color='green' shape='circle' size='small'>
                  {t('已自定义')}
                </Tag>
              ) : record.status === 'builtin' ? (
                <Tag color='blue' shape='circle' size='small'>
                  {t('内置默认')}
                </Tag>
              ) : (
                <Tag color='grey' shape='circle' size='small'>
                  {t('待补充')}
                </Tag>
              )}
            </Space>
            <Space spacing={4} wrap>
              {record.display_kind ? (
                <Tag size='small'>
                  {ENTERPRISE_DISPLAY_KIND_LABELS[record.display_kind] ||
                    record.display_kind}
                </Tag>
              ) : null}
              {record.quota_type === 1 ? (
                <Tag color='orange' size='small'>
                  {t('按次')}
                </Tag>
              ) : null}
            </Space>
          </Space>
        ),
      },
      {
        title: t('Token 官价 (¥/1M)'),
        key: 'token_prices',
        width: 220,
        render: (_, record) => (
          <Space vertical spacing={4} style={{ width: '100%' }}>
            <InputNumber
              size='small'
              min={0}
              step={0.01}
              precision={6}
              prefix={t('入')}
              suffix='¥'
              value={positiveOfficialPriceOrNull(record.input) ?? undefined}
              style={{ width: '100%' }}
              onChange={(value) =>
                updateDraftField(record.model_name, 'input', value)
              }
            />
            <InputNumber
              size='small'
              min={0}
              step={0.01}
              precision={6}
              prefix={t('出')}
              suffix='¥'
              value={positiveOfficialPriceOrNull(record.output) ?? undefined}
              style={{ width: '100%' }}
              onChange={(value) =>
                updateDraftField(record.model_name, 'output', value)
              }
            />
          </Space>
        ),
      },
      {
        title: t('按次/张/首/分官价'),
        dataIndex: 'per_request',
        key: 'per_request',
        width: 160,
        render: (_, record) => (
          <InputNumber
            size='small'
            min={0}
            step={0.01}
            precision={6}
            value={positiveOfficialPriceOrNull(record.per_request) ?? undefined}
            style={{ width: '100%' }}
            suffix={perRequestOfficialUnitSuffix(record)}
            onChange={(value) =>
              updateDraftField(record.model_name, 'per_request', value)
            }
          />
        ),
      },
      {
        title: t('按秒官价 (¥/秒)'),
        key: 'per_second',
        width: 220,
        render: (_, record) => {
          const summary = formatPerSecondSummary(record.per_second);
          const hasVideoTokens = record.video_token_rates.length > 0;
          return (
            <Space vertical align='start' spacing={4}>
              {summary ? (
                <Text size='small'>{summary}</Text>
              ) : hasVideoTokens ? (
                <Tag color='cyan' size='small'>
                  {t('已配置视频 Token 官价')} ({record.video_token_rates.length})
                </Tag>
              ) : (
                <Text type='tertiary' size='small'>
                  {t('未配置')}
                </Text>
              )}
              <Button
                size='small'
                theme='light'
                onClick={() => openPerSecondEditor(record)}
              >
                {summary
                  ? t('编辑各分辨率')
                  : hasVideoTokens
                    ? t('按秒覆盖档位')
                    : t('设置按秒价')}
              </Button>
            </Space>
          );
        },
      },
      {
        title: t('来源'),
        dataIndex: 'source',
        key: 'source',
        width: 220,
        render: (_, record) => (
          <Input
            size='small'
            value={record.source}
            placeholder={t('官方价格页链接或说明')}
            onChange={(value) =>
              updateDraftField(record.model_name, 'source', value)
            }
          />
        ),
      },
      {
        title: t('操作'),
        key: 'actions',
        width: 96,
        render: (_, record) => (
          <Button
            size='small'
            theme='borderless'
            type='tertiary'
            disabled={!record.has_draft}
            onClick={() => resetCustomRow(record.model_name)}
          >
            {record.has_builtin ? t('恢复内置') : t('清除')}
          </Button>
        ),
      },
    ],
    [openPerSecondEditor, resetCustomRow, t, updateDraftField],
  );

  const coveredCount = rows.filter((row) => row.status !== 'empty').length;
  const customCount = rows.filter((row) => row.status === 'custom').length;

  const modalResolutionKeys = useMemo(() => {
    if (!perSecondModal) return [];
    const extras = Object.keys(perSecondModal.values || {}).filter(
      (res) => !OFFICIAL_PER_SECOND_RESOLUTIONS.includes(res),
    );
    return [...OFFICIAL_PER_SECOND_RESOLUTIONS, ...extras.sort()];
  }, [perSecondModal]);

  return (
    <Spin spinning={loading}>
      <Space vertical align='start' style={{ width: '100%' }}>
        <Banner
          type='info'
          fullMode={false}
          description={t(
            '这里维护价格页「相对官方价格」的同口径参考官方价（人民币），支持 Token（¥/百万）、按张/首/分钟/次以及按分辨率每秒价（¥/秒）。系统已内置主流模型官方参考价；此处自定义保存后优先生效，只影响展示对比，不影响真实扣费。',
          )}
        />
        <Space wrap style={{ width: '100%', justifyContent: 'space-between' }}>
          <Space wrap>
            <Button
              type='primary'
              icon={<IconSave />}
              loading={saving}
              onClick={save}
            >
              {t('保存官方价')}
            </Button>
            <Button icon={<IconRefresh />} onClick={loadPricingModels}>
              {t('刷新模型列表')}
            </Button>
            <Text type='tertiary'>
              {t('已覆盖')} {coveredCount}/{rows.length}（{t('自定义')}{' '}
              {customCount}）
            </Text>
          </Space>
          <Space wrap>
            <Select
              value={filterMode}
              style={{ width: 160 }}
              onChange={setFilterMode}
              optionList={[
                { value: 'all', label: t('全部模型') },
                { value: 'enterprise', label: t('仅看企业价格页') },
                { value: 'custom', label: t('仅看已自定义') },
                { value: 'builtin', label: t('仅看内置默认') },
                { value: 'empty', label: t('仅看待补充') },
                ...ENTERPRISE_DISPLAY_KIND_OPTIONS,
              ]}
            />
            <Input
              prefix={<IconSearch />}
              value={searchText}
              placeholder={t('搜索模型或来源')}
              onChange={setSearchText}
              style={{ width: 220 }}
            />
          </Space>
        </Space>
        <Space wrap>
          <Input
            size='small'
            value={newModelId}
            placeholder={t('输入新模型 ID 添加官方价')}
            onChange={setNewModelId}
            onEnterPress={addModelRow}
            style={{ width: 240 }}
          />
          <Button
            size='small'
            icon={<IconPlus />}
            onClick={addModelRow}
            disabled={!newModelId.trim()}
          >
            {t('添加模型')}
          </Button>
        </Space>
        <Table
          rowKey='model_name'
          columns={columns}
          dataSource={filteredRows}
          pagination={{ pageSize: 20 }}
          size='small'
          scroll={{ x: 1180 }}
          style={{ width: '100%' }}
        />
      </Space>

      <Modal
        title={
          perSecondModal
            ? `${perSecondModal.model_name} · ${t('各分辨率官方每秒价 (¥/秒)')}`
            : ''
        }
        visible={Boolean(perSecondModal)}
        onOk={commitPerSecondModal}
        onCancel={() => setPerSecondModal(null)}
        okText={t('应用到草稿')}
        cancelText={t('取消')}
        width={480}
      >
        {perSecondModal ? (
          <Space vertical align='start' style={{ width: '100%' }} spacing={12}>
            <Text type='tertiary' size='small'>
              {t(
                '填写对应分辨率的同口径官方人民币每秒价，留空表示该分辨率暂无官方参考价。点击「应用到草稿」后，记得再点顶部「保存官方价」生效。',
              )}
            </Text>
            {modalResolutionKeys.map((res) => (
              <Space
                key={res}
                style={{ width: '100%', justifyContent: 'space-between' }}
              >
                <Text strong style={{ width: 80 }}>
                  {res}
                </Text>
                <InputNumber
                  size='small'
                  min={0}
                  step={0.01}
                  precision={6}
                  suffix='¥/秒'
                  style={{ width: 260 }}
                  value={
                    positiveOfficialPriceOrNull(perSecondModal.values?.[res]) ??
                    undefined
                  }
                  onChange={(value) =>
                    setPerSecondModal((prev) => ({
                      ...prev,
                      values: {
                        ...prev.values,
                        [res]: value ?? '',
                      },
                    }))
                  }
                />
              </Space>
            ))}
            <Space style={{ width: '100%' }}>
              <Input
                size='small'
                value={customResName}
                placeholder={t('新增其他分辨率键（如 540p）')}
                onChange={setCustomResName}
                onEnterPress={addCustomResolution}
                style={{ width: 240 }}
              />
              <Button
                size='small'
                icon={<IconPlus />}
                onClick={addCustomResolution}
                disabled={!customResName.trim()}
              >
                {t('添加档位')}
              </Button>
            </Space>
          </Space>
        ) : null}
      </Modal>
    </Spin>
  );
}
