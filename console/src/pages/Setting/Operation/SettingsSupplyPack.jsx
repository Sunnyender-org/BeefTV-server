import React, { useEffect, useRef, useState } from 'react';
import {
  Button,
  Col,
  Form,
  Row,
  Space,
  Spin,
  Table,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import {
  compareObjects,
  API,
  renderQuotaWithAmount,
  showError,
  showSuccess,
  showWarning,
  timestamp2string,
} from '../../../helpers';
import { useTranslation } from 'react-i18next';

function toTimestampSeconds(date) {
  if (!date) return 0;
  if (typeof date === 'number') return Math.floor(date);
  if (date instanceof Date) return Math.floor(date.getTime() / 1000);
  return 0;
}

function fromTimestampSeconds(ts) {
  if (!ts || ts <= 0) return null;
  return new Date(Number(ts) * 1000);
}

export default function SettingsSupplyPack(props) {
  const { t } = useTranslation();
  const [loading, setLoading] = useState(false);
  const [statsLoading, setStatsLoading] = useState(false);
  const [stats, setStats] = useState(null);
  const [newUserStatsLoading, setNewUserStatsLoading] = useState(false);
  const [newUserStats, setNewUserStats] = useState(null);
  const [recordsPage, setRecordsPage] = useState(1);
  const [recordsPageSize, setRecordsPageSize] = useState(10);
  const [inputs, setInputs] = useState({
    'supply_pack_setting.enabled': false,
    'supply_pack_setting.key': 'default',
    'supply_pack_setting.name': '端午补给包',
    'supply_pack_setting.badge': '限时',
    'supply_pack_setting.description': '¥25 购买 ¥50 额度，每个账号限购 1 次',
    'supply_pack_setting.pay_amount': 25,
    'supply_pack_setting.grant_amount': 50,
    'supply_pack_setting.only_subscription': false,
    'supply_pack_setting.limit_period': 'once',
    'supply_pack_setting.start_at': 0,
    'supply_pack_setting.end_at': 0,
    'supply_pack_setting.pending_order_ttl_seconds': 1800,
    'new_user_pack_setting.enabled': false,
    'new_user_pack_setting.key': 'new-user-welcome',
    'new_user_pack_setting.name': '新人福利包',
    'new_user_pack_setting.badge': '新人专享',
    'new_user_pack_setting.description':
      '25 元购买 50 元额度，仅限新人首单一次',
    'new_user_pack_setting.pay_amount': 25,
    'new_user_pack_setting.grant_amount': 50,
    'new_user_pack_setting.only_subscription': false,
    'new_user_pack_setting.limit_period': 'once',
    'new_user_pack_setting.start_at': 0,
    'new_user_pack_setting.end_at': 0,
    'new_user_pack_setting.pending_order_ttl_seconds': 1800,
  });
  const [inputsRow, setInputsRow] = useState(inputs);
  const refForm = useRef();

  function formatBalanceAmount(value) {
    return renderQuotaWithAmount(Number(value || 0));
  }

  function formatMoney(value, symbol) {
    const amount = Number(value || 0);
    if (!Number.isFinite(amount) || amount <= 0) return '';
    return `${symbol}${amount.toFixed(2)}`;
  }

  function formatPaymentMoney(summary) {
    const parts = [
      formatMoney(summary?.money_cny, '¥'),
      formatMoney(summary?.money_usd, '$'),
      summary?.money_other > 0
        ? `${t('其他')} ${Number(summary.money_other).toFixed(2)}`
        : '',
    ].filter(Boolean);
    return parts.length ? parts.join(' / ') : '-';
  }

  function formatStatsWindow() {
    if (!stats) return '-';
    const startAt = Number(stats.start_at || 0);
    const endAt = Number(stats.end_at || 0);
    if (startAt > 0 && endAt > 0) {
      return `${timestamp2string(startAt)} - ${timestamp2string(endAt)}`;
    }
    if (startAt > 0) return `${timestamp2string(startAt)} - ${t('现在')}`;
    if (endAt > 0) return `${t('截至')} ${timestamp2string(endAt)}`;
    return t('全部时间');
  }

  function fetchStats(page = recordsPage, pageSize = recordsPageSize) {
    setStatsLoading(true);
    API.get('/api/option/supply_pack/stats', {
      params: { p: page, page_size: pageSize },
    })
      .then((res) => {
        if (res?.data?.success) {
          setStats(res.data.data);
          setRecordsPage(page);
          setRecordsPageSize(pageSize);
        } else {
          showError(res?.data?.message || t('获取补给包统计失败'));
        }
      })
      .catch(() => showError(t('获取补给包统计失败')))
      .finally(() => setStatsLoading(false));
  }

  function fetchNewUserStats() {
    const key =
      String(inputs['new_user_pack_setting.key'] || '').trim() ||
      'new-user-welcome';
    setNewUserStatsLoading(true);
    API.get('/api/option/supply_pack/stats', {
      params: {
        key,
        start_at: Number(inputs['new_user_pack_setting.start_at']) || 0,
        end_at: Number(inputs['new_user_pack_setting.end_at']) || 0,
        p: 1,
        page_size: 5,
      },
    })
      .then((res) => {
        if (res?.data?.success) {
          setNewUserStats(res.data.data);
        } else {
          showError(res?.data?.message || t('获取新人福利包统计失败'));
        }
      })
      .catch(() => showError(t('获取新人福利包统计失败')))
      .finally(() => setNewUserStatsLoading(false));
  }

  function handleFieldChange(fieldName) {
    return (value) => {
      setInputs((prev) => ({ ...prev, [fieldName]: value }));
    };
  }

  function onSubmit() {
    const normalized = { ...inputs };
    const normalizePack = (prefix, defaults) => {
      normalized[`${prefix}.key`] =
        String(inputs[`${prefix}.key`] || '').trim() || defaults.key;
      normalized[`${prefix}.name`] =
        String(inputs[`${prefix}.name`] || '').trim() || defaults.name;
      normalized[`${prefix}.badge`] = String(
        inputs[`${prefix}.badge`] || '',
      ).trim();
      normalized[`${prefix}.description`] = String(
        inputs[`${prefix}.description`] || '',
      ).trim();
      normalized[`${prefix}.pay_amount`] =
        Number(inputs[`${prefix}.pay_amount`]) || 0;
      normalized[`${prefix}.grant_amount`] =
        Number(inputs[`${prefix}.grant_amount`]) || 0;
      normalized[`${prefix}.pending_order_ttl_seconds`] =
        Number(inputs[`${prefix}.pending_order_ttl_seconds`]) || 1800;
    };
    normalizePack('supply_pack_setting', {
      key: 'default',
      name: '补给包',
    });
    normalizePack('new_user_pack_setting', {
      key: 'new-user-welcome',
      name: '新人福利包',
    });
    normalized['new_user_pack_setting.only_subscription'] = false;
    normalized['new_user_pack_setting.limit_period'] = 'once';

    const validatePack = (prefix, label) => {
      if (normalized[`${prefix}.pay_amount`] <= 0) {
        showError(t('{{label}}售价必须大于 0', { label }));
        return false;
      }
      if (normalized[`${prefix}.grant_amount`] <= 0) {
        showError(t('{{label}}到账额度必须大于 0', { label }));
        return false;
      }
      if (
        normalized[`${prefix}.end_at`] > 0 &&
        normalized[`${prefix}.start_at`] > 0 &&
        normalized[`${prefix}.end_at`] <= normalized[`${prefix}.start_at`]
      ) {
        showError(t('{{label}}结束时间必须晚于开始时间', { label }));
        return false;
      }
      return true;
    };
    if (!validatePack('supply_pack_setting', t('补给包'))) return;
    if (!validatePack('new_user_pack_setting', t('新人福利包'))) return;
    if (
      normalized['supply_pack_setting.key'] ===
      normalized['new_user_pack_setting.key']
    ) {
      showError(t('新人福利包标识不能和补给包标识相同'));
      return;
    }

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
        fetchStats(1, recordsPageSize);
        fetchNewUserStats();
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
    for (let key in props.options) {
      if (key in inputs) {
        const raw = props.options[key];
        if (typeof inputs[key] === 'boolean') {
          currentInputs[key] = typeof raw === 'boolean' ? raw : raw === 'true';
        } else if (typeof inputs[key] === 'number') {
          currentInputs[key] = Number(raw) || 0;
        } else {
          currentInputs[key] = raw;
        }
      }
    }
    setInputs(currentInputs);
    setInputsRow(structuredClone(currentInputs));
    refForm.current?.setValues({
      ...currentInputs,
      'supply_pack_setting.start_at_date': fromTimestampSeconds(
        currentInputs['supply_pack_setting.start_at'],
      ),
      'supply_pack_setting.end_at_date': fromTimestampSeconds(
        currentInputs['supply_pack_setting.end_at'],
      ),
      'new_user_pack_setting.start_at_date': fromTimestampSeconds(
        currentInputs['new_user_pack_setting.start_at'],
      ),
      'new_user_pack_setting.end_at_date': fromTimestampSeconds(
        currentInputs['new_user_pack_setting.end_at'],
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [props.options]);

  useEffect(() => {
    fetchStats(1, recordsPageSize);
    fetchNewUserStats();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const summary = stats?.summary || {};
  const newUserSummary = newUserStats?.summary || {};
  const records = stats?.records?.items || [];
  const recordsTotal = stats?.records?.total || 0;
  const recordColumns = [
    {
      title: t('完成时间'),
      dataIndex: 'complete_time',
      width: 170,
      render: (value) => (value ? timestamp2string(value) : '-'),
    },
    {
      title: t('用户'),
      dataIndex: 'username',
      width: 150,
      render: (value, record) => (
        <Space spacing={2} vertical align='start'>
          <Typography.Text
            ellipsis={{ showTooltip: true }}
            style={{ maxWidth: 140 }}
          >
            {value || `#${record.user_id}`}
          </Typography.Text>
          {record.user_email && (
            <Typography.Text
              type='tertiary'
              size='small'
              ellipsis={{ showTooltip: true }}
              style={{ maxWidth: 140 }}
            >
              {record.user_email}
            </Typography.Text>
          )}
        </Space>
      ),
    },
    {
      title: t('订单号'),
      dataIndex: 'trade_no',
      render: (value) => (
        <Typography.Text
          ellipsis={{ showTooltip: true }}
          style={{ maxWidth: 220 }}
        >
          {value || '-'}
        </Typography.Text>
      ),
    },
    {
      title: t('支付方式'),
      dataIndex: 'payment_method',
      width: 110,
      render: (value) => value || '-',
    },
    {
      title: t('实收金额'),
      dataIndex: 'money',
      width: 110,
      render: (value) => Number(value || 0).toFixed(2),
    },
    {
      title: t('售价'),
      dataIndex: 'product_pay_amount',
      width: 110,
      render: (value) => formatBalanceAmount(value),
    },
    {
      title: t('到账额度'),
      dataIndex: 'amount',
      width: 110,
      render: (value) => formatBalanceAmount(value),
    },
  ];

  return (
    <Spin spinning={loading}>
      <Form
        values={inputs}
        getFormApi={(formAPI) => (refForm.current = formAPI)}
        style={{ marginBottom: 15 }}
      >
        <Form.Section text={t('补给包设置')}>
          <Typography.Text
            type='tertiary'
            style={{ marginBottom: 16, display: 'block' }}
          >
            {t(
              '补给包会显示在余额购买页。售价用于计算实付金额，到账额度用于支付成功后增加余额；可切换为会员专享，并按账号、周或月限制购买。',
            )}
          </Typography.Text>

          <div style={{ marginBottom: 16 }}>
            <Space
              wrap
              style={{
                display: 'flex',
                justifyContent: 'space-between',
                marginBottom: 8,
              }}
            >
              <Space wrap>
                <Typography.Text strong>{t('补给包数据回收')}</Typography.Text>
                <Tag color='blue'>{stats?.product_key || '-'}</Tag>
                <Typography.Text type='tertiary' size='small'>
                  {formatStatsWindow()}
                </Typography.Text>
              </Space>
              <Button
                size='small'
                theme='borderless'
                loading={statsLoading}
                onClick={() => fetchStats(recordsPage, recordsPageSize)}
              >
                {t('刷新统计')}
              </Button>
            </Space>
            <Spin spinning={statsLoading}>
              <Row gutter={16} style={{ marginBottom: 12 }}>
                <Col xs={12} sm={6}>
                  <Typography.Text type='tertiary'>
                    {t('售出份数')}
                  </Typography.Text>
                  <div style={{ fontSize: 22, fontWeight: 600 }}>
                    {summary.sold_count || 0}
                  </div>
                </Col>
                <Col xs={12} sm={6}>
                  <Typography.Text type='tertiary'>
                    {t('购买用户')}
                  </Typography.Text>
                  <div style={{ fontSize: 22, fontWeight: 600 }}>
                    {summary.buyer_count || 0}
                  </div>
                </Col>
                <Col xs={12} sm={6}>
                  <Typography.Text type='tertiary'>
                    {t('实收金额')}
                  </Typography.Text>
                  <div style={{ fontSize: 22, fontWeight: 600 }}>
                    {formatPaymentMoney(summary)}
                  </div>
                </Col>
                <Col xs={12} sm={6}>
                  <Typography.Text type='tertiary'>
                    {t('到账额度')}
                  </Typography.Text>
                  <div style={{ fontSize: 22, fontWeight: 600 }}>
                    {formatBalanceAmount(summary.total_grant_amount)}
                  </div>
                  <Typography.Text type='tertiary' size='small'>
                    {t('售价合计')}{' '}
                    {formatBalanceAmount(summary.total_pay_amount)}
                  </Typography.Text>
                </Col>
              </Row>
              <Table
                dataSource={records}
                columns={recordColumns}
                rowKey={(record) => `supply-pack-sale-${record.id}`}
                size='small'
                scroll={{ x: 820 }}
                pagination={{
                  currentPage: recordsPage,
                  pageSize: recordsPageSize,
                  total: recordsTotal,
                  pageSizeOptions: [10, 20, 50, 100],
                  onPageChange: (page) => fetchStats(page, recordsPageSize),
                  onPageSizeChange: (size) => fetchStats(1, size),
                }}
              />
            </Spin>
          </div>

          <Row gutter={16}>
            <Col xs={24} sm={12} md={6} lg={6} xl={6}>
              <Form.Switch
                field={'supply_pack_setting.enabled'}
                label={t('启用补给包')}
                size='default'
                checkedText={'｜'}
                uncheckedText={'〇'}
                onChange={handleFieldChange('supply_pack_setting.enabled')}
              />
            </Col>
            <Col xs={24} sm={12} md={6} lg={6} xl={6}>
              <Form.Switch
                field={'supply_pack_setting.only_subscription'}
                label={t('仅会员可购买')}
                size='default'
                checkedText={'｜'}
                uncheckedText={'〇'}
                onChange={handleFieldChange(
                  'supply_pack_setting.only_subscription',
                )}
              />
            </Col>
            <Col xs={24} sm={12} md={6} lg={6} xl={6}>
              <Form.Select
                field={'supply_pack_setting.limit_period'}
                label={t('限购周期')}
                optionList={[
                  { label: t('每账号一次'), value: 'once' },
                  { label: t('每周一次'), value: 'weekly' },
                  { label: t('每月一次'), value: 'monthly' },
                ]}
                onChange={handleFieldChange('supply_pack_setting.limit_period')}
              />
            </Col>
            <Col xs={24} sm={12} md={6} lg={6} xl={6}>
              <Form.Input
                field={'supply_pack_setting.key'}
                label={t('补给包标识')}
                placeholder={t('dragon-boat-2026')}
                onChange={handleFieldChange('supply_pack_setting.key')}
              />
            </Col>
          </Row>

          <Row gutter={16}>
            <Col xs={24} sm={12} md={6} lg={6} xl={6}>
              <Form.Input
                field={'supply_pack_setting.name'}
                label={t('补给包名称')}
                placeholder={t('端午补给包')}
                onChange={handleFieldChange('supply_pack_setting.name')}
              />
            </Col>
            <Col xs={24} sm={12} md={6} lg={6} xl={6}>
              <Form.Input
                field={'supply_pack_setting.badge'}
                label={t('前台角标')}
                placeholder={t('限时')}
                onChange={handleFieldChange('supply_pack_setting.badge')}
              />
            </Col>
            <Col xs={24} sm={12} md={6} lg={6} xl={6}>
              <Form.InputNumber
                field={'supply_pack_setting.pay_amount'}
                label={t('补给包售价')}
                min={1}
                max={100000}
                step={1}
                precision={0}
                onChange={handleFieldChange('supply_pack_setting.pay_amount')}
              />
            </Col>
            <Col xs={24} sm={12} md={6} lg={6} xl={6}>
              <Form.InputNumber
                field={'supply_pack_setting.grant_amount'}
                label={t('实际到账额度')}
                min={1}
                max={100000}
                step={1}
                precision={0}
                onChange={handleFieldChange('supply_pack_setting.grant_amount')}
              />
            </Col>
          </Row>

          <Row gutter={16}>
            <Col xs={24} sm={12} md={6} lg={6} xl={6}>
              <Form.DatePicker
                field={'supply_pack_setting.start_at_date'}
                label={t('开始时间（可选）')}
                type='dateTime'
                onChange={(v) =>
                  handleFieldChange('supply_pack_setting.start_at')(
                    toTimestampSeconds(v),
                  )
                }
              />
            </Col>
            <Col xs={24} sm={12} md={6} lg={6} xl={6}>
              <Form.DatePicker
                field={'supply_pack_setting.end_at_date'}
                label={t('结束时间（可选）')}
                type='dateTime'
                onChange={(v) =>
                  handleFieldChange('supply_pack_setting.end_at')(
                    toTimestampSeconds(v),
                  )
                }
              />
            </Col>
            <Col xs={24} sm={12} md={6} lg={6} xl={6}>
              <Form.InputNumber
                field={'supply_pack_setting.pending_order_ttl_seconds'}
                label={t('待支付锁定（秒）')}
                min={60}
                max={86400}
                step={60}
                precision={0}
                onChange={handleFieldChange(
                  'supply_pack_setting.pending_order_ttl_seconds',
                )}
              />
            </Col>
          </Row>

          <Form.TextArea
            field={'supply_pack_setting.description'}
            label={t('前台说明')}
            autosize
            onChange={handleFieldChange('supply_pack_setting.description')}
          />

          <div
            style={{
              marginTop: 24,
              paddingTop: 20,
              borderTop: '1px solid var(--semi-color-border)',
            }}
          >
            <Space
              wrap
              style={{
                display: 'flex',
                justifyContent: 'space-between',
                marginBottom: 12,
              }}
            >
              <Space wrap>
                <Typography.Text strong>{t('新人福利包设置')}</Typography.Text>
                <Tag color='orange'>
                  {inputs['new_user_pack_setting.key'] || '-'}
                </Tag>
                <Typography.Text type='tertiary' size='small'>
                  {t('仅未成功充值过的新人可见，购买完成后自动消失')}
                </Typography.Text>
              </Space>
              <Button
                size='small'
                theme='borderless'
                loading={newUserStatsLoading}
                onClick={fetchNewUserStats}
              >
                {t('刷新新人统计')}
              </Button>
            </Space>
            <Spin spinning={newUserStatsLoading}>
              <Row gutter={16} style={{ marginBottom: 12 }}>
                <Col xs={12} sm={6}>
                  <Typography.Text type='tertiary'>
                    {t('售出份数')}
                  </Typography.Text>
                  <div style={{ fontSize: 22, fontWeight: 600 }}>
                    {newUserSummary.sold_count || 0}
                  </div>
                </Col>
                <Col xs={12} sm={6}>
                  <Typography.Text type='tertiary'>
                    {t('购买用户')}
                  </Typography.Text>
                  <div style={{ fontSize: 22, fontWeight: 600 }}>
                    {newUserSummary.buyer_count || 0}
                  </div>
                </Col>
                <Col xs={12} sm={6}>
                  <Typography.Text type='tertiary'>
                    {t('实收金额')}
                  </Typography.Text>
                  <div style={{ fontSize: 22, fontWeight: 600 }}>
                    {formatPaymentMoney(newUserSummary)}
                  </div>
                </Col>
                <Col xs={12} sm={6}>
                  <Typography.Text type='tertiary'>
                    {t('到账额度')}
                  </Typography.Text>
                  <div style={{ fontSize: 22, fontWeight: 600 }}>
                    {formatBalanceAmount(newUserSummary.total_grant_amount)}
                  </div>
                  <Typography.Text type='tertiary' size='small'>
                    {t('售价合计')}{' '}
                    {formatBalanceAmount(newUserSummary.total_pay_amount)}
                  </Typography.Text>
                </Col>
              </Row>
            </Spin>

            <Row gutter={16}>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.Switch
                  field={'new_user_pack_setting.enabled'}
                  label={t('启用新人福利包')}
                  size='default'
                  checkedText={'｜'}
                  uncheckedText={'〇'}
                  onChange={handleFieldChange('new_user_pack_setting.enabled')}
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.Input
                  field={'new_user_pack_setting.key'}
                  label={t('新人福利包标识')}
                  placeholder={t('new-user-welcome')}
                  onChange={handleFieldChange('new_user_pack_setting.key')}
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.Input
                  field={'new_user_pack_setting.name'}
                  label={t('新人福利包名称')}
                  placeholder={t('新人福利包')}
                  onChange={handleFieldChange('new_user_pack_setting.name')}
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.Input
                  field={'new_user_pack_setting.badge'}
                  label={t('前台角标')}
                  placeholder={t('新人专享')}
                  onChange={handleFieldChange('new_user_pack_setting.badge')}
                />
              </Col>
            </Row>

            <Row gutter={16}>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.InputNumber
                  field={'new_user_pack_setting.pay_amount'}
                  label={t('新人包售价')}
                  min={1}
                  max={100000}
                  step={1}
                  precision={0}
                  onChange={handleFieldChange(
                    'new_user_pack_setting.pay_amount',
                  )}
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.InputNumber
                  field={'new_user_pack_setting.grant_amount'}
                  label={t('实际到账额度')}
                  min={1}
                  max={100000}
                  step={1}
                  precision={0}
                  onChange={handleFieldChange(
                    'new_user_pack_setting.grant_amount',
                  )}
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.DatePicker
                  field={'new_user_pack_setting.start_at_date'}
                  label={t('开始时间（可选）')}
                  type='dateTime'
                  onChange={(v) =>
                    handleFieldChange('new_user_pack_setting.start_at')(
                      toTimestampSeconds(v),
                    )
                  }
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.DatePicker
                  field={'new_user_pack_setting.end_at_date'}
                  label={t('结束时间（可选）')}
                  type='dateTime'
                  onChange={(v) =>
                    handleFieldChange('new_user_pack_setting.end_at')(
                      toTimestampSeconds(v),
                    )
                  }
                />
              </Col>
            </Row>

            <Row gutter={16}>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.InputNumber
                  field={'new_user_pack_setting.pending_order_ttl_seconds'}
                  label={t('待支付锁定（秒）')}
                  min={60}
                  max={86400}
                  step={60}
                  precision={0}
                  onChange={handleFieldChange(
                    'new_user_pack_setting.pending_order_ttl_seconds',
                  )}
                />
              </Col>
            </Row>

            <Form.TextArea
              field={'new_user_pack_setting.description'}
              label={t('新人包前台说明')}
              autosize
              onChange={handleFieldChange('new_user_pack_setting.description')}
            />
          </div>

          <Row style={{ marginTop: 16 }}>
            <Space>
              <Button size='default' type='primary' onClick={onSubmit}>
                {t('保存补给包设置')}
              </Button>
            </Space>
          </Row>
        </Form.Section>
      </Form>
    </Spin>
  );
}
