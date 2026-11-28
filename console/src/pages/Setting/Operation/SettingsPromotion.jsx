import React, { useEffect, useState, useRef } from 'react';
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
  Card,
  Tag,
} from '@douyinfe/semi-ui';
import {
  compareObjects,
  API,
  showError,
  showSuccess,
  showWarning,
} from '../../../helpers';
import { useTranslation } from 'react-i18next';

// 1 USD = 500000 quota（与后端 common.QuotaPerUnit 保持一致）
const QUOTA_PER_UNIT = 500000;

const DEFAULT_TIERS = [
  { threshold: 20 * QUOTA_PER_UNIT, cashback: 3 * QUOTA_PER_UNIT },
  { threshold: 50 * QUOTA_PER_UNIT, cashback: 10 * QUOTA_PER_UNIT },
  { threshold: 100 * QUOTA_PER_UNIT, cashback: 25 * QUOTA_PER_UNIT },
  { threshold: 200 * QUOTA_PER_UNIT, cashback: 50 * QUOTA_PER_UNIT },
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

export default function SettingsPromotion(props) {
  const { t } = useTranslation();
  const [loading, setLoading] = useState(false);
  const [stats, setStats] = useState(null);
  const [statsLoading, setStatsLoading] = useState(false);
  const [inputs, setInputs] = useState({
    'promotion_setting.enabled': false,
    'promotion_setting.start_at': 0,
    'promotion_setting.end_at': 0,
    'promotion_setting.tiers': JSON.stringify(DEFAULT_TIERS),
    'promotion_setting.scan_interval': 300,
    'promotion_setting.batch_size': 500,
  });
  const [tiers, setTiers] = useState(DEFAULT_TIERS);
  const [inputsRow, setInputsRow] = useState(inputs);
  const refForm = useRef();

  function fetchStats() {
    setStatsLoading(true);
    API.get('/api/option/promotion/stats')
      .then((res) => {
        if (res?.data?.success) {
          setStats(res.data.data || null);
        }
      })
      .catch(() => {
        // 静默失败：统计面板不影响主功能
      })
      .finally(() => setStatsLoading(false));
  }

  useEffect(() => {
    fetchStats();
  }, []);

  function formatUSD(quota) {
    const v = Number(quota || 0) / QUOTA_PER_UNIT;
    return `$${v.toFixed(2)}`;
  }

  function formatTimestamp(ts) {
    if (!ts || ts <= 0) return '-';
    return new Date(Number(ts) * 1000).toLocaleString();
  }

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
        'promotion_setting.tiers': JSON.stringify(next),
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
          threshold: last ? last.threshold * 2 : 20 * QUOTA_PER_UNIT,
          cashback: last ? last.cashback * 2 : 3 * QUOTA_PER_UNIT,
        },
      ];
      setInputs((p) => ({
        ...p,
        'promotion_setting.tiers': JSON.stringify(next),
      }));
      return next;
    });
  }

  function removeTier(idx) {
    setTiers((prev) => {
      const next = prev.filter((_, i) => i !== idx);
      setInputs((p) => ({
        ...p,
        'promotion_setting.tiers': JSON.stringify(next),
      }));
      return next;
    });
  }

  function onRollback() {
    setLoading(true);
    API.post('/api/option/promotion/rollback')
      .then((res) => {
        if (res?.data?.success) {
          const d = res.data.data || {};
          const affected = d.affected_users ?? 0;
          const revoked = ((d.revoked_quota ?? 0) / QUOTA_PER_UNIT).toFixed(2);
          showSuccess(
            t('已回滚 {{n}} 位用户共计 ${{v}} 返利', {
              n: affected,
              v: revoked,
            }),
          );
          fetchStats();
          props.refresh?.();
        } else {
          showError(res?.data?.message || t('回滚失败'));
        }
      })
      .catch(() => showError(t('回滚失败，请重试')))
      .finally(() => setLoading(false));
  }

  function onSubmit() {
    const sorted = [...tiers].sort((a, b) => a.threshold - b.threshold);
    for (let i = 1; i < sorted.length; i++) {
      if (sorted[i].cashback <= sorted[i - 1].cashback) {
        showError(
          t('阶梯返利额度必须按档位递增，请检查第 ') + (i + 1) + t(' 档'),
        );
        return;
      }
    }
    const normalized = {
      ...inputs,
      'promotion_setting.tiers': JSON.stringify(sorted),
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
      if (key === 'promotion_setting.tiers') {
        loadedTiers = parseTiers(props.options[key]);
        currentInputs[key] = JSON.stringify(loadedTiers);
      } else if (key in inputs) {
        const raw = props.options[key];
        if (typeof inputs[key] === 'boolean') {
          // 父组件 getOptions 已 toBoolean 过，所以可能是 boolean；
          // 首次从 /api/option/ 拉回时也可能是 "true"/"false" 字符串，两者都要兼容
          currentInputs[key] = typeof raw === 'boolean' ? raw : raw === 'true';
        } else if (typeof inputs[key] === 'number') {
          currentInputs[key] = Number(raw) || 0;
        } else {
          currentInputs[key] = raw;
        }
      }
    }
    setInputs(currentInputs);
    setTiers(loadedTiers);
    setInputsRow(structuredClone(currentInputs));
    refForm.current?.setValues({
      ...currentInputs,
      'promotion_setting.start_at_date': fromTimestampSeconds(
        currentInputs['promotion_setting.start_at'],
      ),
      'promotion_setting.end_at_date': fromTimestampSeconds(
        currentInputs['promotion_setting.end_at'],
      ),
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [props.options]);

  const enabled = inputs['promotion_setting.enabled'];

  const tierColumns = [
    {
      title: t('档位'),
      dataIndex: 'idx',
      width: 60,
      render: (_, __, idx) => idx + 1,
    },
    {
      title: t('达标消费（quota）'),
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
      title: t('返利额度（quota）'),
      dataIndex: 'cashback',
      render: (value, _, idx) => (
        <InputNumber
          min={0}
          step={QUOTA_PER_UNIT}
          value={value}
          disabled={!enabled}
          onChange={(v) => updateTier(idx, 'cashback', v)}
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
        <Form.Section text={t('消费返利活动')}>
          <Typography.Text
            type='tertiary'
            style={{ marginBottom: 16, display: 'block' }}
          >
            {t(
              '活动窗口内（以"活动开始时间"起，至"活动结束时间"止）用户真实自费消费达到档位阈值即补发返利。未设置起止时间时回退为自然周（周一 00:00 起算）。返利产生的消费不计入自费基数，防止刷档。',
            )}
          </Typography.Text>

          <Card
            style={{ marginBottom: 16 }}
            title={
              <Space>
                <Typography.Text strong>{t('发放总览')}</Typography.Text>
                <Button
                  size='small'
                  theme='borderless'
                  loading={statsLoading}
                  onClick={fetchStats}
                >
                  {t('刷新')}
                </Button>
              </Space>
            }
          >
            <Spin spinning={statsLoading}>
              <Row gutter={16} style={{ marginBottom: 12 }}>
                <Col xs={12} sm={6}>
                  <Typography.Text type='tertiary'>
                    {t('累计发放')}
                  </Typography.Text>
                  <div style={{ fontSize: 22, fontWeight: 600 }}>
                    {formatUSD(stats?.total_granted_quota)}
                  </div>
                  <Typography.Text type='tertiary' size='small'>
                    {(stats?.total_granted_quota ?? 0).toLocaleString()}{' '}
                    {t('quota')}
                  </Typography.Text>
                </Col>
                <Col xs={12} sm={6}>
                  <Typography.Text type='tertiary'>
                    {t('获返利用户')}
                  </Typography.Text>
                  <div style={{ fontSize: 22, fontWeight: 600 }}>
                    {stats?.granted_users ?? 0}
                  </div>
                </Col>
                <Col xs={12} sm={6}>
                  <Typography.Text type='tertiary'>
                    {t('参与结算用户')}
                  </Typography.Text>
                  <div style={{ fontSize: 22, fontWeight: 600 }}>
                    {stats?.active_users ?? 0}
                  </div>
                </Col>
                <Col xs={12} sm={6}>
                  <Typography.Text type='tertiary'>
                    {t('结算记录数')}
                  </Typography.Text>
                  <div style={{ fontSize: 22, fontWeight: 600 }}>
                    {stats?.claim_rows ?? 0}
                  </div>
                </Col>
              </Row>

              {stats?.tier_breakdown?.length > 0 && (
                <div style={{ marginBottom: 12 }}>
                  <Typography.Text
                    strong
                    style={{ display: 'block', marginBottom: 6 }}
                  >
                    {t('档位分布')}
                  </Typography.Text>
                  <Table
                    size='small'
                    pagination={false}
                    rowKey={(r) => `tier-stat-${r.tier}`}
                    dataSource={stats.tier_breakdown}
                    columns={[
                      {
                        title: t('档位'),
                        dataIndex: 'tier',
                        width: 80,
                        render: (v) => (
                          <Tag color='blue'>
                            {t('档 ')}
                            {v + 1}
                          </Tag>
                        ),
                      },
                      {
                        title: t('达标消费'),
                        dataIndex: 'tier',
                        render: (v) => {
                          const tier = stats.tiers?.[v];
                          return tier ? formatUSD(tier.threshold) : '-';
                        },
                      },
                      {
                        title: t('单笔返利'),
                        dataIndex: 'tier',
                        render: (v) => {
                          const tier = stats.tiers?.[v];
                          return tier ? formatUSD(tier.cashback) : '-';
                        },
                      },
                      { title: t('用户数'), dataIndex: 'users' },
                      {
                        title: t('小计'),
                        dataIndex: 'quota',
                        render: (v) => formatUSD(v),
                      },
                    ]}
                  />
                </div>
              )}

              {stats?.period_breakdown?.length > 0 && (
                <div>
                  <Typography.Text
                    strong
                    style={{ display: 'block', marginBottom: 6 }}
                  >
                    {t('周期分布')}
                  </Typography.Text>
                  <Table
                    size='small'
                    pagination={false}
                    rowKey='period_key'
                    dataSource={stats.period_breakdown}
                    columns={[
                      { title: t('周期'), dataIndex: 'period_key', width: 160 },
                      {
                        title: t('开始'),
                        dataIndex: 'period_start',
                        render: (v) => formatTimestamp(v),
                      },
                      {
                        title: t('结束'),
                        dataIndex: 'period_end',
                        render: (v) => formatTimestamp(v),
                      },
                      { title: t('用户数'), dataIndex: 'users', width: 100 },
                      {
                        title: t('累计发放'),
                        dataIndex: 'quota',
                        width: 140,
                        render: (v) => formatUSD(v),
                      },
                    ]}
                  />
                </div>
              )}

              {!stats?.tier_breakdown?.length &&
                !stats?.period_breakdown?.length && (
                  <Typography.Text type='tertiary'>
                    {t('暂无返利发放记录')}
                  </Typography.Text>
                )}
            </Spin>
          </Card>

          <Row gutter={16}>
            <Col xs={24} sm={12} md={6} lg={6} xl={6}>
              <Form.Switch
                field={'promotion_setting.enabled'}
                label={t('启用返利活动')}
                size='default'
                checkedText={'｜'}
                uncheckedText={'〇'}
                onChange={handleFieldChange('promotion_setting.enabled')}
              />
            </Col>
            <Col xs={24} sm={12} md={6} lg={6} xl={6}>
              <Form.DatePicker
                field={'promotion_setting.start_at_date'}
                label={t('活动开始时间（可选）')}
                type='dateTime'
                disabled={!enabled}
                onChange={(v) =>
                  handleFieldChange('promotion_setting.start_at')(
                    toTimestampSeconds(v),
                  )
                }
              />
            </Col>
            <Col xs={24} sm={12} md={6} lg={6} xl={6}>
              <Form.DatePicker
                field={'promotion_setting.end_at_date'}
                label={t('活动结束时间（可选）')}
                type='dateTime'
                disabled={!enabled}
                onChange={(v) =>
                  handleFieldChange('promotion_setting.end_at')(
                    toTimestampSeconds(v),
                  )
                }
              />
            </Col>
            <Col xs={24} sm={12} md={6} lg={6} xl={6}>
              <Form.InputNumber
                field={'promotion_setting.scan_interval'}
                label={t('结算扫描间隔（秒）')}
                placeholder={t('默认 300，最小 60')}
                min={60}
                max={3600}
                disabled={!enabled}
                onChange={handleFieldChange('promotion_setting.scan_interval')}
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
              rowKey={(r, i) => `tier-${i}`}
              style={{ marginTop: 8 }}
            />
          </div>

          <Row style={{ marginTop: 16 }}>
            <Space>
              <Button size='default' type='primary' onClick={onSubmit}>
                {t('保存返利活动设置')}
              </Button>
              <Popconfirm
                title={t('确认回滚全部已发放返利？')}
                content={t(
                  '此操作会从所有用户余额扣回已发放的返利额度，并把 promotion_claims 记录清零。不可逆。',
                )}
                onConfirm={onRollback}
                okType={t('danger')}
                okText={t('确认回滚')}
                cancelText={t('取消')}
              >
                <Button size='default' type='danger' theme='solid'>
                  {t('回滚全部已发放返利')}
                </Button>
              </Popconfirm>
            </Space>
          </Row>
        </Form.Section>
      </Form>
    </Spin>
  );
}
