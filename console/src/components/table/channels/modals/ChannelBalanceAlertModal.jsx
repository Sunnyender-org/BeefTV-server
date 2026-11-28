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
  Input,
  InputNumber,
  Modal,
  Select,
  Space,
  Switch,
  Table,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import { renderChannelBalance } from '../../../../helpers/render';
import { timestamp2string } from '../../../../helpers';

const intervalOptions = [
  { value: 5, label: '5 分钟' },
  { value: 10, label: '10 分钟' },
  { value: 15, label: '15 分钟' },
  { value: 30, label: '30 分钟' },
  { value: 60, label: '1 小时' },
  { value: 180, label: '3 小时' },
  { value: 360, label: '6 小时' },
];

const suppressOptions = [
  { value: 21600, label: '6 小时' },
  { value: 43200, label: '12 小时' },
  { value: 86400, label: '24 小时' },
  { value: 172800, label: '48 小时' },
];

const statusMeta = {
  low: { color: 'orange', text: '将预警' },
  empty: { color: 'red', text: '已耗尽' },
  limited: { color: 'red', text: '限额触顶' },
  ok: { color: 'green', text: '正常' },
};

const defaultDraft = {
  enabled: false,
  emails: '',
  threshold: 0,
  interval_minutes: 60,
  suppress_seconds: 86400,
};

const ChannelBalanceAlertModal = ({
  visible,
  onCancel,
  config,
  sites,
  loading,
  saving,
  onSave,
  onCheck,
  onTestEmail,
  t,
}) => {
  const [draft, setDraft] = useState({ ...defaultDraft, ...config });
  const [draftDirty, setDraftDirty] = useState(false);
  const prevVisibleRef = useRef(false);

  useEffect(() => {
    if (visible && !prevVisibleRef.current) {
      setDraft({ ...defaultDraft, ...config });
      setDraftDirty(false);
    }
    if (!visible) {
      setDraftDirty(false);
    }
    prevVisibleRef.current = visible;
  }, [config, visible]);

  useEffect(() => {
    if (visible && !draftDirty) {
      setDraft({ ...defaultDraft, ...config });
    }
  }, [config, draftDirty, visible]);

  const updateDraft = (patch) => {
    setDraft((prev) => ({ ...defaultDraft, ...prev, ...patch }));
    setDraftDirty(true);
  };

  const columns = useMemo(
    () => [
      {
        title: t('上游站点'),
        dataIndex: 'site',
        width: 260,
        render: (text, record) => (
          <Space vertical align='start' spacing={2}>
            <Typography.Text strong ellipsis={{ showTooltip: true }}>
              {text || record.label}
            </Typography.Text>
            {record.upstream_type && (
              <Tag color='grey' type='ghost'>
                {record.upstream_type}
              </Tag>
            )}
          </Space>
        ),
      },
      {
        title: t('上游账户'),
        dataIndex: 'account_label',
        width: 190,
        render: (text) => (
          <Typography.Text ellipsis={{ showTooltip: true }}>
            {text || t('未知账户')}
          </Typography.Text>
        ),
      },
      {
        title: t('关联渠道'),
        dataIndex: 'channel_names',
        render: (_, record) => (
          <Space wrap spacing={4}>
            {(record.channel_names || []).slice(0, 4).map((name, index) => (
              <Tag key={`${record.key}-${index}`} color='white' type='ghost'>
                #{record.channel_ids?.[index]} {name}
              </Tag>
            ))}
            {(record.channel_names || []).length > 4 && (
              <Tag color='grey'>+{record.channel_names.length - 4}</Tag>
            )}
          </Space>
        ),
      },
      {
        title: t('当前余额/限额'),
        dataIndex: 'balance',
        width: 120,
        render: (_, record) =>
          renderChannelBalance(record.balance, record.balance_updated_time),
      },
      {
        title: t('阈值/恢复'),
        dataIndex: 'threshold',
        width: 100,
        render: (value) => `$${Number(value || 0).toFixed(2)}`,
      },
      {
        title: t('最近检测'),
        dataIndex: 'balance_updated_time',
        width: 150,
        render: (value) => (value ? timestamp2string(value) : t('未更新')),
      },
      {
        title: t('状态'),
        dataIndex: 'status',
        width: 100,
        render: (value) => {
          const meta = statusMeta[value] || statusMeta.ok;
          return <Tag color={meta.color}>{t(meta.text)}</Tag>;
        },
      },
    ],
    [t],
  );

  return (
    <Modal
      title={t('上游余额/额度预警')}
      visible={visible}
      onCancel={onCancel}
      width={960}
      footer={
        <div className='flex justify-between gap-2'>
          <Space>
            <Button loading={loading} onClick={onCheck}>
              {t('立即检测')}
            </Button>
            <Button loading={loading} onClick={() => onTestEmail(draft.emails)}>
              {t('发送测试邮件')}
            </Button>
          </Space>
          <Space>
            <Button onClick={onCancel}>{t('取消')}</Button>
            <Button
              type='primary'
              loading={saving}
              onClick={() => onSave(draft)}
            >
              {t('保存')}
            </Button>
          </Space>
        </div>
      }
    >
      <div className='flex flex-col gap-4'>
        <div className='grid grid-cols-1 md:grid-cols-2 gap-4'>
          <div className='flex items-center gap-3'>
            <Typography.Text strong>{t('启用余额/额度预警')}</Typography.Text>
            <Switch
              checked={draft.enabled}
              onChange={(checked) => updateDraft({ enabled: checked })}
            />
          </div>
          <div>
            <Typography.Text strong>{t('默认预警阈值')}</Typography.Text>
            <InputNumber
              className='mt-2 w-full'
              min={0}
              precision={2}
              prefix={t('$')}
              value={draft.threshold}
              onChange={(value) =>
                updateDraft({ threshold: Number(value) || 0 })
              }
            />
          </div>
          <div>
            <Typography.Text strong>{t('预警邮箱')}</Typography.Text>
            <Input
              className='mt-2'
              value={draft.emails || ''}
              placeholder={t('多个邮箱用逗号分隔')}
              onChange={(value) => updateDraft({ emails: value })}
              showClear
            />
          </div>
          <div className='grid grid-cols-2 gap-3'>
            <div>
              <Typography.Text strong>{t('检测频率')}</Typography.Text>
              <Select
                className='mt-2 w-full'
                value={draft.interval_minutes}
                optionList={intervalOptions.map((item) => ({
                  ...item,
                  label: t(item.label),
                }))}
                onChange={(value) =>
                  updateDraft({ interval_minutes: Number(value) })
                }
              />
            </div>
            <div>
              <Typography.Text strong>{t('重复提醒间隔')}</Typography.Text>
              <Select
                className='mt-2 w-full'
                value={draft.suppress_seconds}
                optionList={suppressOptions.map((item) => ({
                  ...item,
                  label: t(item.label),
                }))}
                onChange={(value) =>
                  updateDraft({ suppress_seconds: Number(value) })
                }
              />
            </div>
          </div>
        </div>

        <div>
          <Typography.Text strong>{t('聚合方式')}</Typography.Text>
          <div className='mt-2'>
            <Tag color='blue' type='light'>
              {t('按上游账户聚合')}
            </Tag>
          </div>
        </div>

        <Table
          rowKey='key'
          columns={columns}
          dataSource={sites}
          loading={loading}
          pagination={false}
          size='small'
          scroll={{ x: 1060, y: 420 }}
          empty={t('暂无可预警的上游账户')}
        />
      </div>
    </Modal>
  );
};

export default ChannelBalanceAlertModal;
