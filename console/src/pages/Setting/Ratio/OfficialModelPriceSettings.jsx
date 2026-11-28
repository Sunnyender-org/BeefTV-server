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
  Space,
  Spin,
  Table,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import { IconRefresh, IconSave, IconSearch } from '@douyinfe/semi-icons';
import { useTranslation } from 'react-i18next';
import { API, showError, showSuccess } from '../../../helpers';

const { Text } = Typography;
const OPTION_KEY = 'OfficialModelPrices';

const normalizeModelName = (modelName) =>
  String(modelName || '')
    .trim()
    .toLowerCase();

const parseOfficialModelPrices = (raw) => {
  if (!raw) return {};
  if (typeof raw === 'object') return raw;
  try {
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === 'object' ? parsed : {};
  } catch {
    return {};
  }
};

const numericOrNull = (value) => {
  const n = Number(value);
  return Number.isFinite(n) && n > 0 ? Math.round(n * 1000) / 1000 : null;
};

const buildOptionValue = (draft) => {
  const output = {};
  Object.entries(draft).forEach(([modelName, item]) => {
    const normalized = normalizeModelName(modelName);
    if (!normalized) return;

    const input = numericOrNull(item?.input);
    const outputPrice = numericOrNull(item?.output);
    const videoTokenRates = Array.isArray(item?.video_token_rates)
      ? item.video_token_rates
      : [];
    if (!input && !outputPrice && videoTokenRates.length === 0) return;

    output[normalized] = {
      ...(input ? { input } : {}),
      ...(outputPrice ? { output: outputPrice } : {}),
      ...(videoTokenRates.length ? { video_token_rates: videoTokenRates } : {}),
      ...(item?.source?.trim() ? { source: item.source.trim() } : {}),
      ...(item?.updated_at?.trim()
        ? { updated_at: item.updated_at.trim() }
        : {}),
    };
  });
  return JSON.stringify(output, null, 2);
};

export default function OfficialModelPriceSettings({ options, refresh }) {
  const { t } = useTranslation();
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [pricingModels, setPricingModels] = useState([]);
  const [draft, setDraft] = useState({});
  const [searchText, setSearchText] = useState('');

  useEffect(() => {
    setDraft(parseOfficialModelPrices(options?.[OPTION_KEY]));
  }, [options]);

  const loadPricingModels = async () => {
    setLoading(true);
    try {
      const res = await API.get('/api/pricing');
      if (!res?.data?.success) {
        throw new Error(res?.data?.message || t('加载模型列表失败'));
      }
      setPricingModels(Array.isArray(res.data.data) ? res.data.data : []);
    } catch (error) {
      showError(error.message || t('加载模型列表失败'));
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    loadPricingModels();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const rows = useMemo(() => {
    const names = new Set([
      ...pricingModels.map((item) => normalizeModelName(item.model_name)),
      ...Object.keys(draft).map(normalizeModelName),
    ]);
    const pricingMap = {};
    pricingModels.forEach((item) => {
      pricingMap[normalizeModelName(item.model_name)] = item;
    });

    return Array.from(names)
      .filter(Boolean)
      .sort()
      .map((modelName) => {
        const price = draft[modelName] || {};
        const pricing = pricingMap[modelName];
        return {
          key: modelName,
          model_name: modelName,
          input: price.input,
          output: price.output,
          source: price.source || '',
          configured: Boolean(
            numericOrNull(price.input) ||
              numericOrNull(price.output) ||
              (Array.isArray(price.video_token_rates) &&
                price.video_token_rates.length > 0),
          ),
          quota_type: pricing?.quota_type,
        };
      });
  }, [draft, pricingModels]);

  const filteredRows = useMemo(() => {
    const keyword = searchText.trim().toLowerCase();
    if (!keyword) return rows;
    return rows.filter((row) => row.model_name.includes(keyword));
  }, [rows, searchText]);

  const updateDraft = useCallback((modelName, field, value) => {
    const normalized = normalizeModelName(modelName);
    setDraft((prev) => ({
      ...prev,
      [normalized]: {
        ...(prev[normalized] || {}),
        [field]: value,
      },
    }));
  }, []);

  const save = async () => {
    setSaving(true);
    try {
      const res = await API.put('/api/option/', {
        key: OPTION_KEY,
        value: buildOptionValue(draft),
      });
      if (!res?.data?.success) {
        throw new Error(res?.data?.message || t('保存失败，请重试'));
      }
      showSuccess(t('保存成功'));
      await refresh?.();
    } catch (error) {
      showError(error.message || t('保存失败，请重试'));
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
          <Space spacing={8}>
            <Text>{text}</Text>
            {record.configured ? (
              <Tag color='green' shape='circle'>
                {t('已配置')}
              </Tag>
            ) : (
              <Tag color='grey' shape='circle'>
                {t('待补充')}
              </Tag>
            )}
            {record.quota_type === 1 ? (
              <Tag color='orange' shape='circle'>
                {t('按次')}
              </Tag>
            ) : null}
          </Space>
        ),
      },
      {
        title: t('官方输入价'),
        dataIndex: 'input',
        key: 'input',
        width: 160,
        render: (_, record) => (
          <InputNumber
            size='small'
            min={0}
            step={0.01}
            precision={3}
            value={numericOrNull(record.input) ?? undefined}
            style={{ width: '100%' }}
            suffix='¥/1M'
            onChange={(value) => updateDraft(record.model_name, 'input', value)}
          />
        ),
      },
      {
        title: t('官方输出价'),
        dataIndex: 'output',
        key: 'output',
        width: 160,
        render: (_, record) => (
          <InputNumber
            size='small'
            min={0}
            step={0.01}
            precision={3}
            value={numericOrNull(record.output) ?? undefined}
            style={{ width: '100%' }}
            suffix='¥/1M'
            onChange={(value) =>
              updateDraft(record.model_name, 'output', value)
            }
          />
        ),
      },
      {
        title: t('来源'),
        dataIndex: 'source',
        key: 'source',
        render: (_, record) => (
          <Input
            size='small'
            value={record.source}
            placeholder={t('官方价格页或备注')}
            onChange={(value) =>
              updateDraft(record.model_name, 'source', value)
            }
          />
        ),
      },
    ],
    [t, updateDraft],
  );

  const configuredCount = rows.filter((row) => row.configured).length;

  return (
    <Spin spinning={loading}>
      <Space vertical align='start' style={{ width: '100%' }}>
        <Banner
          type='info'
          fullMode={false}
          description={t(
            '这里维护价格页「官方 n 折」的参考官方价。单位是人民币/百万 token；火山视频可带各分辨率官方 token 价。只影响展示对比，不影响真实扣费。',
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
              {t('已配置')} {configuredCount}/{rows.length}
            </Text>
          </Space>
          <Input
            prefix={<IconSearch />}
            value={searchText}
            placeholder={t('搜索模型')}
            onChange={setSearchText}
            style={{ width: 260 }}
          />
        </Space>
        <Table
          rowKey='model_name'
          columns={columns}
          dataSource={filteredRows}
          pagination={{ pageSize: 20 }}
          size='small'
          style={{ width: '100%' }}
        />
      </Space>
    </Spin>
  );
}
