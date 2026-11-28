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

import React, { useEffect, useRef, useState } from 'react';
import {
  Button,
  Col,
  Form,
  Row,
  Spin,
  Typography,
  Table,
  InputNumber,
  Space,
  Popconfirm,
} from '@douyinfe/semi-ui';
import {
  compareObjects,
  API,
  showError,
  showSuccess,
  showWarning,
} from '../../../helpers';
import { useTranslation } from 'react-i18next';

// 1 USD = 500000 quota（与后端 common.QuotaPerUnit 对齐）。
// 阶梯里 threshold / bonus 都是 quota，UI 把它们除回 USD 显示。
const QUOTA_PER_UNIT = 500000;

const DEFAULT_TIERS = [
  { threshold: 100 * QUOTA_PER_UNIT, bonus: 10 * QUOTA_PER_UNIT },
  { threshold: 200 * QUOTA_PER_UNIT, bonus: 30 * QUOTA_PER_UNIT },
  { threshold: 500 * QUOTA_PER_UNIT, bonus: 100 * QUOTA_PER_UNIT },
  { threshold: 1000 * QUOTA_PER_UNIT, bonus: 300 * QUOTA_PER_UNIT },
];

function parseTiers(raw) {
  if (!raw) return DEFAULT_TIERS;
  if (Array.isArray(raw)) return raw;
  try {
    const parsed = JSON.parse(raw);
    if (Array.isArray(parsed) && parsed.length > 0) return parsed;
  } catch (_) {
    // ignore
  }
  return DEFAULT_TIERS;
}

export default function SettingsTopupBonus(props) {
  const { t } = useTranslation();
  const [loading, setLoading] = useState(false);
  const [inputs, setInputs] = useState({
    'topup_bonus_setting.enabled': false,
    'topup_bonus_setting.tiers': JSON.stringify(DEFAULT_TIERS),
  });
  const [tiers, setTiers] = useState(DEFAULT_TIERS);
  const [inputsRow, setInputsRow] = useState(inputs);
  const refForm = useRef();

  function handleFieldChange(fieldName) {
    return (value) => {
      setInputs((prev) => ({ ...prev, [fieldName]: value }));
    };
  }

  function updateTier(idx, field, value) {
    setTiers((prev) => {
      const next = prev.map((t, i) =>
        i === idx ? { ...t, [field]: Number(value) || 0 } : t,
      );
      setInputs((p) => ({
        ...p,
        'topup_bonus_setting.tiers': JSON.stringify(next),
      }));
      return next;
    });
  }

  function addTier() {
    setTiers((prev) => {
      const last = prev[prev.length - 1];
      const next = [
        ...prev,
        {
          threshold: last ? last.threshold * 2 : 100 * QUOTA_PER_UNIT,
          bonus: last ? Math.floor(last.bonus * 2) : 15 * QUOTA_PER_UNIT,
        },
      ];
      setInputs((p) => ({
        ...p,
        'topup_bonus_setting.tiers': JSON.stringify(next),
      }));
      return next;
    });
  }

  function removeTier(idx) {
    setTiers((prev) => {
      const next = prev.filter((_, i) => i !== idx);
      setInputs((p) => ({
        ...p,
        'topup_bonus_setting.tiers': JSON.stringify(next),
      }));
      return next;
    });
  }

  function onSubmit() {
    const sorted = [...tiers].sort((a, b) => a.threshold - b.threshold);
    // 校验：阈值递增、bonus 也应递增（否则高档反而送少没意义）
    for (let i = 1; i < sorted.length; i++) {
      if (sorted[i].threshold <= sorted[i - 1].threshold) {
        showError(t('阶梯阈值必须按档位递增，请检查第 ') + (i + 1) + t(' 档'));
        return;
      }
      if (sorted[i].bonus < sorted[i - 1].bonus) {
        showError(
          t('赠送额度通常应随档位递增，请检查第 ') + (i + 1) + t(' 档'),
        );
        return;
      }
    }
    const normalized = {
      ...inputs,
      'topup_bonus_setting.tiers': JSON.stringify(sorted),
    };

    const updateArray = compareObjects(normalized, inputsRow);
    if (!updateArray.length) return showWarning(t('你似乎并没有修改什么'));

    const requestQueue = updateArray.map((item) =>
      API.put('/api/option/', {
        key: item.key,
        value: String(normalized[item.key]),
      }),
    );
    setLoading(true);
    Promise.all(requestQueue)
      .then((res) => {
        if (requestQueue.length === 1) {
          if (res.includes(undefined)) return;
        } else if (res.includes(undefined)) {
          return showError(t('部分保存失败，请重试'));
        }
        showSuccess(t('保存成功'));
        props.refresh();
      })
      .catch(() => {
        showError(t('保存失败，请重试'));
      })
      .finally(() => {
        setLoading(false);
      });
  }

  useEffect(() => {
    const currentInputs = { ...inputs };
    let loadedTiers = DEFAULT_TIERS;
    for (let key in props.options) {
      if (key === 'topup_bonus_setting.tiers') {
        loadedTiers = parseTiers(props.options[key]);
        currentInputs[key] = JSON.stringify(loadedTiers);
      } else if (key in inputs) {
        const raw = props.options[key];
        if (typeof inputs[key] === 'boolean') {
          currentInputs[key] = typeof raw === 'boolean' ? raw : raw === 'true';
        } else {
          currentInputs[key] = raw;
        }
      }
    }
    setInputs(currentInputs);
    setTiers(loadedTiers);
    setInputsRow(structuredClone(currentInputs));
    refForm.current?.setValues(currentInputs);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [props.options]);

  const enabled = inputs['topup_bonus_setting.enabled'];

  const tierColumns = [
    {
      title: t('档位'),
      dataIndex: 'idx',
      width: 60,
      render: (_, __, idx) => idx + 1,
    },
    {
      title: t('达标充值（quota）'),
      dataIndex: 'threshold',
      render: (value, _, idx) => (
        <InputNumber
          min={0}
          step={QUOTA_PER_UNIT}
          value={value}
          disabled={!enabled}
          onChange={(v) => updateTier(idx, 'threshold', v)}
          suffix={`≈ $${(value / QUOTA_PER_UNIT).toFixed(2)}`}
          style={{ width: 220 }}
        />
      ),
    },
    {
      title: t('赠送额度（quota）'),
      dataIndex: 'bonus',
      render: (value, _, idx) => (
        <InputNumber
          min={0}
          step={QUOTA_PER_UNIT}
          value={value}
          disabled={!enabled}
          onChange={(v) => updateTier(idx, 'bonus', v)}
          suffix={`≈ $${(value / QUOTA_PER_UNIT).toFixed(2)}`}
          style={{ width: 220 }}
        />
      ),
    },
    {
      title: t('操作'),
      width: 100,
      render: (_, __, idx) => (
        <Popconfirm
          title={t('确认删除该档？')}
          onConfirm={() => removeTier(idx)}
          disabled={!enabled}
        >
          <Button type='danger' theme='borderless' disabled={!enabled}>
            {t('删除')}
          </Button>
        </Popconfirm>
      ),
    },
  ];

  return (
    <Spin spinning={loading}>
      <Form
        values={inputs}
        getFormApi={(formAPI) => (refForm.current = formAPI)}
        style={{ marginBottom: 15 }}
      >
        <Form.Section text={t('大额充值赠送')}>
          <Typography.Text
            type='tertiary'
            style={{ marginBottom: 16, display: 'block' }}
          >
            {t(
              '用户充值落账时立即结算赠送额度。命中规则：取最高一个阈值不超过本次充值主额度的档位（取最高命中档），赠送 quota 直接加到用户余额。和"消费返利"是两个独立机制，互不影响。',
            )}
          </Typography.Text>

          <Row gutter={16}>
            <Col xs={24} sm={12} md={6} lg={6} xl={6}>
              <Form.Switch
                field={'topup_bonus_setting.enabled'}
                label={t('启用大额充值赠送')}
                size='default'
                checkedText={'｜'}
                uncheckedText={'〇'}
                onChange={handleFieldChange('topup_bonus_setting.enabled')}
              />
            </Col>
          </Row>

          <div style={{ marginTop: 16 }}>
            <Space spacing='tight'>
              <Typography.Text strong>{t('阶梯设置')}</Typography.Text>
              <Button size='small' onClick={addTier} disabled={!enabled}>
                {t('添加档位')}
              </Button>
            </Space>
            <Table
              dataSource={tiers}
              columns={tierColumns}
              pagination={false}
              size='small'
              rowKey={(r, i) => `topup-bonus-tier-${i}`}
              style={{ marginTop: 8 }}
            />
          </div>

          <Row style={{ marginTop: 16 }}>
            <Space>
              <Button size='default' type='primary' onClick={onSubmit}>
                {t('保存大额充值赠送设置')}
              </Button>
            </Space>
          </Row>
        </Form.Section>
      </Form>
    </Spin>
  );
}
