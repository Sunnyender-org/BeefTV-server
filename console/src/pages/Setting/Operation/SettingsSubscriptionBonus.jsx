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

import React, { useEffect, useMemo, useRef, useState } from 'react';
import {
  Button,
  Col,
  Form,
  InputNumber,
  Modal,
  Popconfirm,
  Row,
  Select,
  Space,
  Spin,
  Switch,
  Table,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import {
  API,
  compareObjects,
  renderQuota,
  showError,
  showSuccess,
  showWarning,
  timestamp2string,
} from '../../../helpers';
import { useTranslation } from 'react-i18next';

const DEFAULT_CAMPAIGN_KEY = '2026-06-membership-push';

function parsePlanGrants(raw) {
  if (!raw) return [];
  if (Array.isArray(raw)) return raw;
  try {
    const parsed = JSON.parse(raw);
    return Array.isArray(parsed) ? parsed : [];
  } catch (_) {
    return [];
  }
}

function toBool(value) {
  return typeof value === 'boolean' ? value : value === 'true';
}

export default function SettingsSubscriptionBonus(props) {
  const { t } = useTranslation();
  const refForm = useRef();
  const [loading, setLoading] = useState(false);
  const [plansLoading, setPlansLoading] = useState(false);
  const [statsLoading, setStatsLoading] = useState(false);
  const [recordsLoading, setRecordsLoading] = useState(false);
  const [recordsVisible, setRecordsVisible] = useState(false);
  const [plans, setPlans] = useState([]);
  const [stats, setStats] = useState(null);
  const [records, setRecords] = useState([]);
  const [recordsTotal, setRecordsTotal] = useState(0);
  const [recordsPage, setRecordsPage] = useState(1);
  const [recordsPageSize, setRecordsPageSize] = useState(20);
  const [grants, setGrants] = useState([]);
  const [inputs, setInputs] = useState({
    'subscription_new_user_discount_setting.enabled': true,
    'subscription_new_user_discount_setting.discount': 0.9,
    'subscription_new_user_discount_setting.window_days': 7,
    'subscription_bonus_setting.enabled': false,
    'subscription_bonus_setting.existing_active_grant_enabled': false,
    'subscription_bonus_setting.existing_active_campaign_key':
      DEFAULT_CAMPAIGN_KEY,
    'subscription_bonus_setting.existing_active_bonus': 0,
    'subscription_bonus_setting.new_purchase_grant_enabled': false,
    'subscription_bonus_setting.new_purchase_plan_grants': '[]',
  });
  const [inputsRow, setInputsRow] = useState(inputs);

  const quotaPerUnit = useMemo(() => {
    const raw =
      Number(props.options?.QuotaPerUnit || 0) ||
      Number(localStorage.getItem('quota_per_unit') || 0);
    return raw > 0 ? raw : 500000;
  }, [props.options]);

  function balanceAmountToQuota(balanceAmount) {
    const amount = Number(balanceAmount || 0);
    if (amount <= 0) return 0;
    return Math.round(amount * quotaPerUnit);
  }

  function quotaToBalanceAmount(quota) {
    const q = Number(quota || 0);
    if (q <= 0 || quotaPerUnit <= 0) return 0;
    return Number((q / quotaPerUnit).toFixed(2));
  }

  function formatQuotaDetails(quota) {
    const q = Math.round(Number(quota || 0));
    return `${quotaToBalanceAmount(q).toFixed(2)} ${t('账户余额单位')} / ${q} quota`;
  }

  function handleFieldChange(fieldName) {
    return (value) => {
      setInputs((prev) => ({ ...prev, [fieldName]: value }));
    };
  }

  function syncGrants(next) {
    setGrants(next);
    setInputs((prev) => ({
      ...prev,
      'subscription_bonus_setting.new_purchase_plan_grants':
        JSON.stringify(next),
    }));
  }

  function updateGrant(idx, field, value) {
    syncGrants(
      grants.map((grant, i) =>
        i === idx ? { ...grant, [field]: value } : grant,
      ),
    );
  }

  function addGrant() {
    syncGrants([
      ...grants,
      { plan_id: 0, bonus: balanceAmountToQuota(10), enabled: true },
    ]);
  }

  function removeGrant(idx) {
    syncGrants(grants.filter((_, i) => i !== idx));
  }

  function buildNormalizedInputs() {
    const normalizedGrants = grants.map((grant) => ({
      plan_id: Number(grant.plan_id || 0),
      bonus: Math.round(Number(grant.bonus || 0)),
      enabled: !!grant.enabled,
    }));
    const rawNewUserDiscount = Number(
      inputs['subscription_new_user_discount_setting.discount'],
    );
    const rawNewUserWindowDays = Number(
      inputs['subscription_new_user_discount_setting.window_days'],
    );
    const normalized = {
      ...inputs,
      'subscription_new_user_discount_setting.enabled':
        !!inputs['subscription_new_user_discount_setting.enabled'],
      'subscription_new_user_discount_setting.discount': Number.isFinite(
        rawNewUserDiscount,
      )
        ? Number(rawNewUserDiscount.toFixed(4))
        : 0.9,
      'subscription_new_user_discount_setting.window_days': Number.isFinite(
        rawNewUserWindowDays,
      )
        ? Math.round(rawNewUserWindowDays)
        : 7,
      'subscription_bonus_setting.existing_active_campaign_key': String(
        inputs['subscription_bonus_setting.existing_active_campaign_key'] ||
          DEFAULT_CAMPAIGN_KEY,
      ).trim(),
      'subscription_bonus_setting.existing_active_bonus': Math.round(
        Number(inputs['subscription_bonus_setting.existing_active_bonus'] || 0),
      ),
      'subscription_bonus_setting.new_purchase_plan_grants':
        JSON.stringify(normalizedGrants),
    };
    return { normalized, normalizedGrants };
  }

  function validateNormalized(normalized, normalizedGrants) {
    const newUserDiscount = Number(
      normalized['subscription_new_user_discount_setting.discount'],
    );
    if (
      !Number.isFinite(newUserDiscount) ||
      newUserDiscount <= 0 ||
      newUserDiscount > 1
    ) {
      showError(t('月卡新人优惠折扣必须大于 0 且不超过 10 折'));
      return false;
    }
    const newUserWindowDays = Number(
      normalized['subscription_new_user_discount_setting.window_days'],
    );
    if (
      !Number.isFinite(newUserWindowDays) ||
      newUserWindowDays <= 0 ||
      newUserWindowDays > 3650
    ) {
      showError(t('月卡新人优惠期必须为 1-3650 天'));
      return false;
    }
    const key = String(
      normalized['subscription_bonus_setting.existing_active_campaign_key'] ||
        '',
    ).trim();
    if (
      normalized['subscription_bonus_setting.existing_active_grant_enabled'] &&
      !key
    ) {
      showError(t('当前 active 会员赠送的活动 key 不能为空'));
      return false;
    }
    if (
      normalized['subscription_bonus_setting.existing_active_grant_enabled'] &&
      Number(
        normalized['subscription_bonus_setting.existing_active_bonus'] || 0,
      ) <= 0
    ) {
      showError(t('当前 active 会员赠送额度必须大于 0'));
      return false;
    }
    const enabledPlanIds = new Set();
    for (let i = 0; i < normalizedGrants.length; i++) {
      const grant = normalizedGrants[i];
      if (!grant.enabled) continue;
      if (!grant.plan_id) {
        showError(t('请选择第 {{n}} 行的月卡套餐', { n: i + 1 }));
        return false;
      }
      if (!grant.bonus || grant.bonus <= 0) {
        showError(t('第 {{n}} 行赠送额度必须大于 0', { n: i + 1 }));
        return false;
      }
      if (enabledPlanIds.has(grant.plan_id)) {
        showError(t('同一个月卡套餐不能重复配置赠送'));
        return false;
      }
      enabledPlanIds.add(grant.plan_id);
    }
    if (
      normalized['subscription_bonus_setting.new_purchase_grant_enabled'] &&
      enabledPlanIds.size === 0
    ) {
      showError(t('启用新购买赠送前，请至少配置一个启用的套餐赠送'));
      return false;
    }
    return true;
  }

  function fetchPlans() {
    setPlansLoading(true);
    API.get('/api/subscription/admin/plans')
      .then((res) => {
        if (res?.data?.success) {
          setPlans((res.data.data || []).map((item) => item.plan || item));
        }
      })
      .catch(() => {
        // 套餐列表不影响其它设置读取，保存前仍会由后端校验 plan_id。
      })
      .finally(() => setPlansLoading(false));
  }

  function fetchStats() {
    setStatsLoading(true);
    API.get('/api/option/subscription_bonus/stats')
      .then((res) => {
        if (res?.data?.success) {
          setStats(res.data.data || null);
        }
      })
      .catch(() => {
        // 静默失败：统计不阻塞配置。
      })
      .finally(() => setStatsLoading(false));
  }

  function fetchRecords(page = recordsPage, size = recordsPageSize) {
    setRecordsLoading(true);
    API.get(`/api/option/subscription_bonus/claims?p=${page}&size=${size}`)
      .then((res) => {
        if (res?.data?.success) {
          const data = res.data.data || {};
          setRecords(data.items || []);
          setRecordsTotal(Number(data.total || 0));
          setRecordsPage(Number(data.page || page));
          setRecordsPageSize(Number(data.size || size));
        } else {
          showError(res?.data?.message || t('获取发放记录失败'));
        }
      })
      .catch(() => showError(t('获取发放记录失败')))
      .finally(() => setRecordsLoading(false));
  }

  function openRecords() {
    setRecordsVisible(true);
    fetchRecords(1, recordsPageSize);
  }

  function grantExistingActive() {
    const { normalized, normalizedGrants } = buildNormalizedInputs();
    if (!validateNormalized(normalized, normalizedGrants)) return;
    if (compareObjects(normalized, inputsRow).length > 0) {
      showError(t('请先保存月卡赠送活动设置，再发放当前 active 会员赠送'));
      return;
    }
    setLoading(true);
    API.post('/api/option/subscription_bonus/grant_existing_active')
      .then((res) => {
        if (res?.data?.success) {
          const data = res.data.data || {};
          showSuccess(
            t('已发放 {{n}} 位当前 active 会员，跳过 {{s}} 位', {
              n: data.granted_users || 0,
              s: data.skipped_users || 0,
            }),
          );
          fetchStats();
          if (recordsVisible) {
            fetchRecords(1, recordsPageSize);
          }
          props.refresh?.();
        } else {
          showError(res?.data?.message || t('发放失败'));
        }
      })
      .catch(() => showError(t('发放失败，请重试')))
      .finally(() => setLoading(false));
  }

  function onSubmit() {
    const { normalized, normalizedGrants } = buildNormalizedInputs();

    if (!validateNormalized(normalized, normalizedGrants)) return;

    const savePriority = {
      'subscription_new_user_discount_setting.discount': 1,
      'subscription_new_user_discount_setting.window_days': 2,
      'subscription_new_user_discount_setting.enabled': 3,
      'subscription_bonus_setting.existing_active_campaign_key': 10,
      'subscription_bonus_setting.existing_active_bonus': 20,
      'subscription_bonus_setting.new_purchase_plan_grants': 30,
      'subscription_bonus_setting.existing_active_grant_enabled': 40,
      'subscription_bonus_setting.new_purchase_grant_enabled': 50,
      'subscription_bonus_setting.enabled': 60,
    };
    const updateArray = compareObjects(normalized, inputsRow).sort(
      (a, b) => (savePriority[a.key] || 100) - (savePriority[b.key] || 100),
    );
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
        setInputs(normalized);
        setGrants(normalizedGrants);
        setInputsRow(structuredClone(normalized));
        props.refresh?.();
      })
      .catch(() => showError(t('保存失败，请重试')))
      .finally(() => setLoading(false));
  }

  useEffect(() => {
    fetchPlans();
    fetchStats();
  }, []);

  useEffect(() => {
    const currentInputs = { ...inputs };
    let loadedGrants = [];
    for (let key in props.options) {
      if (key === 'subscription_bonus_setting.new_purchase_plan_grants') {
        loadedGrants = parsePlanGrants(props.options[key]);
        currentInputs[key] = JSON.stringify(loadedGrants);
      } else if (key in inputs) {
        const raw = props.options[key];
        if (typeof inputs[key] === 'boolean') {
          currentInputs[key] = toBool(raw);
        } else if (typeof inputs[key] === 'number') {
          currentInputs[key] = Number(raw) || 0;
        } else {
          currentInputs[key] = raw;
        }
      }
    }
    setInputs(currentInputs);
    setGrants(loadedGrants);
    setInputsRow(structuredClone(currentInputs));
    refForm.current?.setValues(currentInputs);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [props.options]);

  const enabled = inputs['subscription_bonus_setting.enabled'];
  const newUserDiscountEnabled =
    inputs['subscription_new_user_discount_setting.enabled'];
  const newUserDiscountRate = Number(
    inputs['subscription_new_user_discount_setting.discount'] || 0.9,
  );
  const existingEnabled =
    enabled &&
    inputs['subscription_bonus_setting.existing_active_grant_enabled'];
  const purchaseEnabled =
    enabled && inputs['subscription_bonus_setting.new_purchase_grant_enabled'];

  const planOptions = plans.map((plan) => ({
    value: plan.id,
    label: `#${plan.id} ${plan.title || t('未命名套餐')}`,
  }));

  const grantColumns = [
    {
      title: t('套餐'),
      dataIndex: 'plan_id',
      render: (value, _, idx) => (
        <Select
          value={value || undefined}
          optionList={planOptions}
          loading={plansLoading}
          placeholder={t('选择月卡套餐')}
          disabled={!purchaseEnabled}
          filter
          style={{ width: 260 }}
          onChange={(v) => updateGrant(idx, 'plan_id', Number(v) || 0)}
        />
      ),
    },
    {
      title: t('赠送额度'),
      dataIndex: 'bonus',
      render: (value, _, idx) => (
        <InputNumber
          min={0}
          precision={2}
          step={10}
          value={quotaToBalanceAmount(value)}
          disabled={!purchaseEnabled}
          suffix={t('余额')}
          style={{ width: 180 }}
          onChange={(v) => updateGrant(idx, 'bonus', balanceAmountToQuota(v))}
        />
      ),
    },
    {
      title: t('启用'),
      dataIndex: 'enabled',
      width: 90,
      render: (value, _, idx) => (
        <Switch
          checked={!!value}
          disabled={!enabled}
          onChange={(v) => updateGrant(idx, 'enabled', v)}
        />
      ),
    },
    {
      title: t('操作'),
      width: 100,
      render: (_, __, idx) => (
        <Popconfirm
          title={t('确认删除该套餐赠送？')}
          onConfirm={() => removeGrant(idx)}
          disabled={!enabled}
        >
          <Button type='danger' theme='borderless' disabled={!enabled}>
            {t('删除')}
          </Button>
        </Popconfirm>
      ),
    },
  ];

  const recordColumns = [
    {
      title: t('用户'),
      dataIndex: 'username',
      width: 180,
      render: (_, record) => (
        <Space spacing={4} vertical align='start'>
          <Typography.Text strong>
            #{record.user_id} {record.username || t('未知用户')}
          </Typography.Text>
          {record.user_email && (
            <Typography.Text type='tertiary' size='small'>
              {record.user_email}
            </Typography.Text>
          )}
        </Space>
      ),
    },
    {
      title: t('类型'),
      dataIndex: 'claim_type',
      width: 130,
      render: (value) =>
        value === 'existing_active'
          ? t('当前 active 会员')
          : value === 'new_purchase'
            ? t('新购月卡')
            : value || '-',
    },
    {
      title: t('套餐'),
      dataIndex: 'plan_title',
      width: 160,
      render: (value, record) =>
        record.plan_id ? `#${record.plan_id} ${value || t('未知套餐')}` : '-',
    },
    {
      title: t('赠送额度'),
      dataIndex: 'granted_quota',
      width: 130,
      render: (value) => renderQuota(Number(value || 0)),
    },
    {
      title: t('活动 key / 来源'),
      dataIndex: 'source_key',
      render: (_, record) => (
        <Space spacing={2} vertical align='start'>
          <Typography.Text
            ellipsis={{ showTooltip: true }}
            style={{ maxWidth: 260 }}
          >
            {record.campaign_key || '-'}
          </Typography.Text>
          <Typography.Text
            type='tertiary'
            size='small'
            ellipsis={{ showTooltip: true }}
            style={{ maxWidth: 260 }}
          >
            {record.source_key || '-'}
          </Typography.Text>
        </Space>
      ),
    },
    {
      title: t('发放时间'),
      dataIndex: 'created_at',
      width: 170,
      render: (value) => (value ? timestamp2string(value) : '-'),
    },
  ];

  return (
    <Spin spinning={loading}>
      <Form
        values={inputs}
        getFormApi={(formAPI) => (refForm.current = formAPI)}
        style={{ marginBottom: 15 }}
      >
        <Form.Section text={t('月卡赠送活动')}>
          <Typography.Text
            type='tertiary'
            style={{ marginBottom: 16, display: 'block' }}
          >
            {t(
              '用于月卡推广。当前 active 会员赠送需要手动触发，同一个活动 key 每个用户只会发一次；新购买赠送只在订单从待支付变为支付成功时触发，重复回调不会重复发放。',
            )}
          </Typography.Text>

          <div
            style={{
              marginBottom: 20,
              padding: 16,
              border: '1px solid var(--semi-color-border)',
              borderRadius: 8,
              background: 'var(--semi-color-fill-0)',
            }}
          >
            <Space spacing={4} vertical align='start' style={{ width: '100%' }}>
              <Typography.Text strong>{t('月卡新人优惠')}</Typography.Text>
              <Typography.Text type='tertiary'>
                {t(
                  '资格：注册仍在优惠期内，并且从未产生会员订单或会员记录；普通余额充值不影响月卡新人优惠。',
                )}
              </Typography.Text>
              <Row gutter={16} style={{ width: '100%', marginTop: 8 }}>
                <Col xs={24} sm={8} md={6} lg={6} xl={6}>
                  <Space spacing={8} vertical align='start'>
                    <Typography.Text size='small'>
                      {t('启用新人月卡优惠')}
                    </Typography.Text>
                    <Switch
                      checked={!!newUserDiscountEnabled}
                      checkedText={'｜'}
                      uncheckedText={'〇'}
                      onChange={handleFieldChange(
                        'subscription_new_user_discount_setting.enabled',
                      )}
                    />
                  </Space>
                </Col>
                <Col xs={24} sm={8} md={6} lg={6} xl={6}>
                  <Space spacing={8} vertical align='start'>
                    <Typography.Text size='small'>
                      {t('新人折扣')}
                    </Typography.Text>
                    <InputNumber
                      min={0.1}
                      max={10}
                      precision={1}
                      step={0.1}
                      suffix={t('折')}
                      value={Number((newUserDiscountRate * 10).toFixed(1))}
                      disabled={!newUserDiscountEnabled}
                      style={{ width: '100%' }}
                      onChange={(value) =>
                        handleFieldChange(
                          'subscription_new_user_discount_setting.discount',
                        )(Number(value || 0) / 10)
                      }
                    />
                  </Space>
                </Col>
                <Col xs={24} sm={8} md={6} lg={6} xl={6}>
                  <Space spacing={8} vertical align='start'>
                    <Typography.Text size='small'>
                      {t('新人优惠期')}
                    </Typography.Text>
                    <InputNumber
                      min={1}
                      max={3650}
                      precision={0}
                      step={1}
                      suffix={t('天')}
                      value={
                        inputs[
                          'subscription_new_user_discount_setting.window_days'
                        ]
                      }
                      disabled={!newUserDiscountEnabled}
                      style={{ width: '100%' }}
                      onChange={handleFieldChange(
                        'subscription_new_user_discount_setting.window_days',
                      )}
                    />
                  </Space>
                </Col>
              </Row>
            </Space>
          </div>

          <Row gutter={16}>
            <Col xs={24} sm={12} md={6} lg={6} xl={6}>
              <Form.Switch
                field='subscription_bonus_setting.enabled'
                label={t('启用月卡赠送活动')}
                size='default'
                checkedText={'｜'}
                uncheckedText={'〇'}
                onChange={handleFieldChange(
                  'subscription_bonus_setting.enabled',
                )}
              />
            </Col>
            <Col xs={24} sm={12} md={6} lg={6} xl={6}>
              <Form.Switch
                field='subscription_bonus_setting.existing_active_grant_enabled'
                label={t('允许发放当前 active 会员赠送')}
                size='default'
                checkedText={'｜'}
                uncheckedText={'〇'}
                disabled={!enabled}
                onChange={handleFieldChange(
                  'subscription_bonus_setting.existing_active_grant_enabled',
                )}
              />
            </Col>
            <Col xs={24} sm={12} md={6} lg={6} xl={6}>
              <Form.Switch
                field='subscription_bonus_setting.new_purchase_grant_enabled'
                label={t('启用新购买月卡赠送')}
                size='default'
                checkedText={'｜'}
                uncheckedText={'〇'}
                disabled={!enabled}
                onChange={handleFieldChange(
                  'subscription_bonus_setting.new_purchase_grant_enabled',
                )}
              />
            </Col>
          </Row>

          <Row gutter={16} style={{ marginTop: 8 }}>
            <Col xs={24} sm={12} md={8} lg={8} xl={8}>
              <Form.Input
                field='subscription_bonus_setting.existing_active_campaign_key'
                label={t('当前 active 会员活动 key')}
                disabled={!enabled}
                placeholder={DEFAULT_CAMPAIGN_KEY}
                onChange={handleFieldChange(
                  'subscription_bonus_setting.existing_active_campaign_key',
                )}
                extraText={t(
                  '同一个 key 每个用户只发一次；要再发一轮请换新 key。',
                )}
              />
            </Col>
            <Col xs={24} sm={12} md={8} lg={8} xl={8}>
              <Form.InputNumber
                field='subscription_bonus_setting.existing_active_bonus_amount'
                label={t('当前 active 会员赠送额度')}
                min={0.01}
                precision={2}
                step={10}
                suffix={t('余额')}
                value={quotaToBalanceAmount(
                  inputs['subscription_bonus_setting.existing_active_bonus'],
                )}
                disabled={!enabled}
                onChange={(v) =>
                  handleFieldChange(
                    'subscription_bonus_setting.existing_active_bonus',
                  )(balanceAmountToQuota(v))
                }
                extraText={`${t('将保存为内部额度')} ${formatQuotaDetails(
                  inputs['subscription_bonus_setting.existing_active_bonus'],
                )}`}
              />
            </Col>
            <Col xs={24} sm={24} md={8} lg={8} xl={8}>
              <div style={{ paddingTop: 28 }}>
                <Space wrap>
                  <Button
                    size='small'
                    theme='borderless'
                    loading={statsLoading}
                    onClick={fetchStats}
                  >
                    {t('刷新发放统计')}
                  </Button>
                  <Button size='small' theme='borderless' onClick={openRecords}>
                    {t('查看发放记录')}
                  </Button>
                  <Popconfirm
                    title={t(
                      '确认给当前 active 会员发放？同一活动 key 已发过的用户会自动跳过。',
                    )}
                    onConfirm={grantExistingActive}
                    disabled={!existingEnabled}
                  >
                    <Button
                      size='small'
                      type='warning'
                      disabled={!existingEnabled}
                    >
                      {t('发放当前 active 会员赠送')}
                    </Button>
                  </Popconfirm>
                </Space>
              </div>
            </Col>
          </Row>

          <div style={{ marginTop: 16 }}>
            <Space spacing='tight' wrap>
              <Typography.Text strong>{t('新购买赠送配置')}</Typography.Text>
              <Button
                size='small'
                onClick={addGrant}
                disabled={!purchaseEnabled}
              >
                {t('添加套餐赠送')}
              </Button>
              <Typography.Text type='tertiary'>
                {t('按套餐 ID 匹配，不受套餐名称或价格改动影响。')}
              </Typography.Text>
            </Space>
            <Table
              dataSource={grants}
              columns={grantColumns}
              pagination={false}
              size='small'
              rowKey={(r, i) =>
                `subscription-bonus-grant-${r.plan_id || 0}-${i}`
              }
              style={{ marginTop: 8 }}
            />
          </div>

          <Row style={{ marginTop: 16 }}>
            <Space wrap>
              <Button size='default' type='primary' onClick={onSubmit}>
                {t('保存月卡活动设置')}
              </Button>
              <Tag color='blue'>
                {t('余额单位换算')}
                {t('：1 =')} {quotaPerUnit} {t('quota')}
              </Tag>
              {stats && (
                <Typography.Text type='tertiary'>
                  {t('累计发放')} {stats.granted_claims || 0} {t('笔')}，
                  {formatQuotaDetails(stats.total_granted_quota || 0)}
                </Typography.Text>
              )}
            </Space>
          </Row>
        </Form.Section>
      </Form>
      <Modal
        title={t('月卡赠送发放记录')}
        visible={recordsVisible}
        onCancel={() => setRecordsVisible(false)}
        footer={null}
        width={1100}
      >
        <Table
          dataSource={records}
          columns={recordColumns}
          loading={recordsLoading}
          rowKey={(record) => `subscription-bonus-claim-${record.id}`}
          size='small'
          pagination={{
            currentPage: recordsPage,
            pageSize: recordsPageSize,
            total: recordsTotal,
            pageSizeOptions: [10, 20, 50, 100],
            onPageChange: (page) => fetchRecords(page, recordsPageSize),
            onPageSizeChange: (size) => fetchRecords(1, size),
          }}
        />
      </Modal>
    </Spin>
  );
}
