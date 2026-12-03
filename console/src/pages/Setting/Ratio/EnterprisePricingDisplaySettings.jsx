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
  ENTERPRISE_PRICING_DISPLAY_OPTION_KEY,
  ENTERPRISE_PRICING_PREVIEW_URL,
  buildEnterprisePricingDisplayValue,
  hasCustomDisplayOverride,
  normalizeDisplayModelKey,
  parseEnterprisePricingDisplayValue,
  validateEnterprisePricingDisplayDraft,
} from './enterprise-pricing-display-state';

const { Text } = Typography;

export default function EnterprisePricingDisplaySettings({ options, refresh }) {
  const { t } = useTranslation();
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [catalogModels, setCatalogModels] = useState([]);
  const [draft, setDraft] = useState({});
  const [searchText, setSearchText] = useState('');
  const [filterKind, setFilterKind] = useState('all');
  const [newModelId, setNewModelId] = useState('');

  useEffect(() => {
    setDraft(
      parseEnterprisePricingDisplayValue(
        options?.[ENTERPRISE_PRICING_DISPLAY_OPTION_KEY],
      ),
    );
  }, [options]);

  const loadCatalogModels = useCallback(async () => {
    setLoading(true);
    try {
      const [previewRes, pricingRes] = await Promise.allSettled([
        API.get(ENTERPRISE_PRICING_PREVIEW_URL),
        API.get('/api/pricing'),
      ]);
      const byName = new Map();
      if (
        previewRes.status === 'fulfilled' &&
        previewRes.value?.data?.success &&
        Array.isArray(previewRes.value.data?.data?.models)
      ) {
        for (const item of previewRes.value.data.data.models) {
          const key = normalizeDisplayModelKey(item?.model_name);
          if (!key) continue;
          byName.set(key, {
            model_name: key,
            display_kind: item.display_kind || '',
            display_kind_override: Boolean(item.display_kind_override),
            mode: item.mode || '',
            unit: item.unit || '',
            in_enterprise_catalog: true,
          });
        }
      }
      if (
        pricingRes.status === 'fulfilled' &&
        pricingRes.value?.data?.success &&
        Array.isArray(pricingRes.value.data?.data)
      ) {
        for (const item of pricingRes.value.data.data) {
          const key = normalizeDisplayModelKey(item?.model_name);
          if (!key || byName.has(key)) continue;
          byName.set(key, {
            model_name: key,
            display_kind: '',
            display_kind_override: false,
            mode: item.quota_type === 1 ? 'per_request' : 'tokens',
            unit: '',
            in_enterprise_catalog: false,
          });
        }
      }
      setCatalogModels(Array.from(byName.values()));
    } catch (error) {
      showError(error?.message || t('加载模型列表失败'));
    } finally {
      setLoading(false);
    }
  }, [t]);

  useEffect(() => {
    loadCatalogModels();
  }, [loadCatalogModels]);

  const rows = useMemo(() => {
    const modelMap = new Map();
    catalogModels.forEach((item) => {
      modelMap.set(item.model_name, item);
    });
    const names = new Set([
      ...catalogModels.map((item) => item.model_name),
      ...Object.keys(draft).map(normalizeDisplayModelKey),
    ]);

    return Array.from(names)
      .filter(Boolean)
      .sort((a, b) => {
        const inEntA = modelMap.get(a)?.in_enterprise_catalog ? 0 : 1;
        const inEntB = modelMap.get(b)?.in_enterprise_catalog ? 0 : 1;
        if (inEntA !== inEntB) return inEntA - inEntB;
        return a.localeCompare(b);
      })
      .map((modelName) => {
        const meta = modelMap.get(modelName) || {};
        const entry = draft[modelName] || {
          display_kind: '',
          sort_order: '',
          display_name: '',
          feature_project: '',
        };
        const effectiveKind = entry.display_kind || meta.display_kind || '';
        return {
          key: modelName,
          model_name: modelName,
          server_display_kind: meta.display_kind || '',
          server_display_kind_override: Boolean(meta.display_kind_override),
          effective_display_kind: effectiveKind,
          in_enterprise_catalog: Boolean(meta.in_enterprise_catalog),
          display_kind: entry.display_kind || '',
          sort_order: entry.sort_order ?? '',
          display_name: entry.display_name || '',
          feature_project: entry.feature_project || '',
          customized: hasCustomDisplayOverride(entry),
        };
      });
  }, [catalogModels, draft]);

  const filteredRows = useMemo(() => {
    const keyword = searchText.trim().toLowerCase();
    return rows.filter((row) => {
      if (filterKind === 'customized' && !row.customized) return false;
      if (filterKind === 'enterprise' && !row.in_enterprise_catalog)
        return false;
      if (
        filterKind !== 'all' &&
        filterKind !== 'customized' &&
        filterKind !== 'enterprise' &&
        row.effective_display_kind !== filterKind
      ) {
        return false;
      }
      if (!keyword) return true;
      return (
        row.model_name.includes(keyword) ||
        row.display_name.toLowerCase().includes(keyword) ||
        row.feature_project.toLowerCase().includes(keyword)
      );
    });
  }, [rows, searchText, filterKind]);

  const updateField = useCallback((modelName, field, value) => {
    const key = normalizeDisplayModelKey(modelName);
    setDraft((prev) => ({
      ...prev,
      [key]: {
        display_kind: '',
        sort_order: '',
        display_name: '',
        feature_project: '',
        ...(prev[key] || {}),
        [field]: value ?? '',
      },
    }));
  }, []);

  const resetRow = useCallback((modelName) => {
    const key = normalizeDisplayModelKey(modelName);
    setDraft((prev) => {
      if (!(key in prev)) return prev;
      const next = { ...prev };
      delete next[key];
      return next;
    });
  }, []);

  const addModelRow = () => {
    const key = normalizeDisplayModelKey(newModelId);
    if (!key) return;
    setDraft((prev) => {
      if (prev[key]) return prev;
      return {
        ...prev,
        [key]: {
          display_kind: '',
          sort_order: '',
          display_name: '',
          feature_project: '',
        },
      };
    });
    setNewModelId('');
    setFilterKind('all');
    setSearchText(key);
  };

  const save = async () => {
    const validationError = validateEnterprisePricingDisplayDraft(draft);
    if (validationError) {
      showError(validationError);
      return;
    }
    setSaving(true);
    try {
      const res = await API.put('/api/option/', {
        key: ENTERPRISE_PRICING_DISPLAY_OPTION_KEY,
        value: buildEnterprisePricingDisplayValue(draft),
      });
      if (!res?.data?.success) {
        throw new Error(res?.data?.message || t('保存失败，请重试'));
      }
      showSuccess(t('保存成功'));
      await refresh?.();
      await loadCatalogModels();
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
        width: 260,
        render: (text, record) => (
          <Space vertical align='start' spacing={4}>
            <Space spacing={6} wrap>
              <Text strong>{text}</Text>
              {record.customized ? (
                <Tag color='green' shape='circle' size='small'>
                  {t('已自定义')}
                </Tag>
              ) : null}
            </Space>
            <Space spacing={4} wrap>
              {record.effective_display_kind ? (
                <Tag color='blue' size='small'>
                  {ENTERPRISE_DISPLAY_KIND_LABELS[
                    record.effective_display_kind
                  ] || record.effective_display_kind}
                </Tag>
              ) : null}
              {!record.in_enterprise_catalog ? (
                <Tag color='grey' size='small'>
                  {t('未在企业价格页')}
                </Tag>
              ) : null}
            </Space>
          </Space>
        ),
      },
      {
        title: t('展示分类'),
        dataIndex: 'display_kind',
        key: 'display_kind',
        width: 190,
        render: (_, record) => {
          const autoLabel =
            record.server_display_kind && !record.server_display_kind_override
              ? `${t('自动')}（${ENTERPRISE_DISPLAY_KIND_LABELS[record.server_display_kind] || record.server_display_kind}）`
              : t('自动分类（按系统规则）');
          return (
            <Select
              size='small'
              style={{ width: '100%' }}
              value={record.display_kind}
              onChange={(value) =>
                updateField(record.model_name, 'display_kind', value)
              }
              optionList={[
                { value: '', label: autoLabel },
                ...ENTERPRISE_DISPLAY_KIND_OPTIONS,
              ]}
            />
          );
        },
      },
      {
        title: t('排序权重'),
        dataIndex: 'sort_order',
        key: 'sort_order',
        width: 120,
        render: (_, record) => (
          <InputNumber
            size='small'
            step={1}
            precision={0}
            min={-10000}
            max={10000}
            placeholder={t('默认')}
            value={
              record.sort_order === '' || record.sort_order === null
                ? undefined
                : record.sort_order
            }
            style={{ width: '100%' }}
            onChange={(value) =>
              updateField(
                record.model_name,
                'sort_order',
                value === '' || value === null || value === undefined
                  ? ''
                  : value,
              )
            }
          />
        ),
      },
      {
        title: t('展示名称'),
        dataIndex: 'display_name',
        key: 'display_name',
        width: 200,
        render: (_, record) => (
          <Input
            size='small'
            value={record.display_name}
            placeholder={t('留空沿用默认名称')}
            maxLength={80}
            onChange={(value) =>
              updateField(record.model_name, 'display_name', value)
            }
          />
        ),
      },
      {
        title: t('计费项目文案'),
        dataIndex: 'feature_project',
        key: 'feature_project',
        width: 190,
        render: (_, record) => (
          <Input
            size='small'
            value={record.feature_project}
            placeholder={t('如：视频超分 / 透明底去背景')}
            maxLength={80}
            onChange={(value) =>
              updateField(record.model_name, 'feature_project', value)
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
            disabled={!record.customized}
            onClick={() => resetRow(record.model_name)}
          >
            {t('恢复默认')}
          </Button>
        ),
      },
    ],
    [resetRow, t, updateField],
  );

  const customizedCount = rows.filter((row) => row.customized).length;

  return (
    <Spin spinning={loading}>
      <Space vertical align='start' style={{ width: '100%' }}>
        <Banner
          type='info'
          fullMode={false}
          description={t(
            '这里调整价格页（/console/pricing）的模型展示分类、组内排序权重（数字越小越靠前）、展示名称和计费项目文案。仅影响展示，不改变真实计费、渠道路由或 API 模型 ID；留空则沿用系统默认规则。',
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
              {t('保存展示配置')}
            </Button>
            <Button icon={<IconRefresh />} onClick={loadCatalogModels}>
              {t('刷新模型列表')}
            </Button>
            <Text type='tertiary'>
              {t('已自定义')} {customizedCount}/{rows.length}
            </Text>
          </Space>
          <Space wrap>
            <Select
              value={filterKind}
              style={{ width: 150 }}
              onChange={setFilterKind}
              optionList={[
                { value: 'all', label: t('全部模型') },
                { value: 'enterprise', label: t('仅看企业价格页') },
                { value: 'customized', label: t('仅看已自定义') },
                ...ENTERPRISE_DISPLAY_KIND_OPTIONS,
              ]}
            />
            <Input
              prefix={<IconSearch />}
              value={searchText}
              placeholder={t('搜索模型或名称')}
              onChange={setSearchText}
              style={{ width: 220 }}
            />
          </Space>
        </Space>
        <Space wrap>
          <Input
            size='small'
            value={newModelId}
            placeholder={t('输入未上榜的模型 ID 以预设分类/排序')}
            onChange={setNewModelId}
            onEnterPress={addModelRow}
            style={{ width: 280 }}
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
          scroll={{ x: 1060 }}
          style={{ width: '100%' }}
        />
      </Space>
    </Spin>
  );
}
