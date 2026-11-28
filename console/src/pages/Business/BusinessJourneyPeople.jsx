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

import React from 'react';
import {
  Button,
  Card,
  Empty,
  Pagination,
  Table,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import { useTranslation } from 'react-i18next';
import { useIsMobile } from '../../hooks/common/useIsMobile';
import {
  formatDateTime,
  formatNumber,
  paidAmountLabel,
  refundAmountLabel,
  stageColor,
  translateJourneyLabel,
  truncateId,
  JOURNEY_PAGE_SIZE_OPTIONS,
} from './business-journey-view-model';

const { Text } = Typography;

export default function BusinessJourneyPeople({
  data,
  loading,
  view,
  market,
  timeZone,
  page,
  limit,
  onPageChange,
  onLimitChange,
  onOpen,
}) {
  const { t } = useTranslation();
  const mobile = useIsMobile();
  const items = data?.items || [];
  const date = (value) => formatDateTime(value, t('暂无'), timeZone);
  const identity = (record) =>
    record.user_id && !record.identity_conflict
      ? record.username || `#${record.user_id}`
      : truncateId(record.visitor_id);
  const account = (record) =>
    record.identity_conflict
      ? t('身份归属不确定')
      : record.user_id
        ? record.registered_at
          ? date(record.registered_at)
          : t('注册时间未采集')
        : t('匿名访客');
  const action = (record) =>
    translateJourneyLabel(record.last_action || '最后操作未采集', t);
  const stage = (record) =>
    record.last_stage_label ? t(record.last_stage_label) : t('暂无');
  const amount = (record, period) =>
    paidAmountLabel({ ...record, market }, period);
  const columns = [
    {
      title: t(view === 'users' ? '账号' : '访客 / 账号'),
      dataIndex: 'person_key',
      width: 185,
      render: (_, record) => (
        <div>
          <Button
            theme='borderless'
            style={{
              padding: 0,
              height: 'auto',
              textAlign: 'left',
              whiteSpace: 'normal',
            }}
            onClick={() => onOpen(record)}
            aria-label={t('查看 {{name}} 的旅程', { name: identity(record) })}
          >
            {identity(record)}
          </Button>
          <Text type='tertiary' size='small' className='mt-1 block'>
            {account(record)}
          </Text>
          {record.user_id > 0 && (
            <Text type='tertiary' size='small' className='block'>
              #{record.user_id}
            </Text>
          )}
        </div>
      ),
    },
    {
      title: t('来源'),
      dataIndex: 'source',
      width: 135,
      render: (value, record) => (
        <div className='break-words'>
          {value || t('未知来源')}
          {record.campaign && (
            <Text type='tertiary' size='small' className='block'>
              {record.campaign}
            </Text>
          )}
        </div>
      ),
    },
    {
      title: t('首次 / 最近访问'),
      width: 145,
      render: (_, record) => (
        <div className='tabular-nums'>
          {date(record.first_seen_at)}
          <Text type='tertiary' size='small' className='block'>
            {date(record.last_seen_at)}
          </Text>
        </div>
      ),
    },
    {
      title: t('最后操作'),
      width: 205,
      render: (_, record) => (
        <div>
          <div>{action(record)}</div>
          <Text type='tertiary' size='small' className='block break-all'>
            {record.last_action_path || record.last_path}
          </Text>
          <Text type='tertiary' size='small' className='block'>
            {date(record.last_action_at)}
          </Text>
        </div>
      ),
    },
    {
      title: t('最高阶段'),
      width: 150,
      render: (_, record) => (
        <Tag color={stageColor(record.last_stage)}>{stage(record)}</Tag>
      ),
    },
    {
      title: t('首次成功调用'),
      width: 140,
      render: (_, record) =>
        record.first_success_at
          ? date(record.first_success_at)
          : t('尚无成功记录'),
    },
    {
      title: t('付费记录'),
      width: 180,
      render: (_, record) => (
        <div className='tabular-nums'>
          <div>
            {t('本期付款')} {amount(record, true)}
          </div>
          <Text type='tertiary' size='small' className='block'>
            {t('历史付款')} {amount(record, false)}
          </Text>
          {(record.refunded_amount_usd > 0 ||
            record.refunded_amount_cny > 0) && (
            <Text type='tertiary' size='small' className='block'>
              {t('已记录退款')} {refundAmountLabel({ ...record, market })}
            </Text>
          )}
          {record.first_paid_at > 0 && (
            <Text type='tertiary' size='small' className='block'>
              {t('首次')} {date(record.first_paid_at)}
            </Text>
          )}
        </div>
      ),
    },
    {
      title: t('会话 / 事件'),
      width: 120,
      render: (_, record) =>
        `${formatNumber(record.sessions)} / ${formatNumber(record.events)}`,
    },
  ];
  const pagination = {
    currentPage: page,
    pageSize: limit,
    total: Number(data?.total || 0),
    showSizeChanger: !mobile,
    pageSizeOpts: JOURNEY_PAGE_SIZE_OPTIONS,
    onPageChange,
    onPageSizeChange: onLimitChange,
  };
  return (
    <Card
      title={t('用户明细')}
      headerExtraContent={
        <Text type='tertiary'>
          {t('共 {{count}} 条', { count: formatNumber(data?.total) })}
        </Text>
      }
      bodyStyle={{ padding: mobile ? 12 : 20 }}
    >
      <Text type='tertiary' size='small' className='mb-4 block'>
        {t('付款只计成功支付，赠送测试额度不计付款。')}
      </Text>
      {mobile ? (
        <>
          {!items.length && <Empty description={t('所选范围内没有访客')} />}
          <div className='space-y-3'>
            {items.map((record) => (
              <article
                key={record.person_key || record.visitor_id || record.user_id}
                className='rounded-lg border border-semi-color-border p-3'
              >
                <div className='flex items-start justify-between gap-2'>
                  <div className='min-w-0 break-all font-medium'>
                    {identity(record)}
                    <Text type='tertiary' size='small' className='mt-1 block'>
                      {account(record)}
                    </Text>
                  </div>
                </div>
                <dl className='my-3 grid grid-cols-[auto_1fr] gap-x-3 gap-y-2 text-sm'>
                  <dt className='text-semi-color-text-2'>{t('最高阶段')}</dt>
                  <dd>
                    <Tag
                      color={stageColor(record.last_stage)}
                      style={{ whiteSpace: 'normal', height: 'auto' }}
                    >
                      {stage(record)}
                    </Tag>
                  </dd>
                  <dt className='text-semi-color-text-2'>{t('最后操作')}</dt>
                  <dd className='min-w-0 break-words'>
                    {action(record)}
                    <div className='break-all text-xs text-semi-color-text-2'>
                      {record.last_action_path || record.last_path}
                    </div>
                    <div className='text-xs text-semi-color-text-2'>
                      {date(record.last_action_at)}
                    </div>
                  </dd>
                  <dt className='text-semi-color-text-2'>
                    {t('首次成功调用')}
                  </dt>
                  <dd>
                    {record.first_success_at
                      ? date(record.first_success_at)
                      : t('尚无成功记录')}
                  </dd>
                  <dt className='text-semi-color-text-2'>{t('本期付款')}</dt>
                  <dd>{amount(record, true)}</dd>
                  <dt className='text-semi-color-text-2'>{t('历史付款')}</dt>
                  <dd>
                    {amount(record, false)}
                    {(record.refunded_amount_usd > 0 ||
                      record.refunded_amount_cny > 0) && (
                      <Text type='tertiary' size='small' className='block'>
                        {t('已记录退款')}{' '}
                        {refundAmountLabel({ ...record, market })}
                      </Text>
                    )}
                  </dd>
                  <dt className='text-semi-color-text-2'>{t('来源')}</dt>
                  <dd className='break-words'>
                    {record.source || t('未知来源')}
                  </dd>
                </dl>
                <Button block onClick={() => onOpen(record)}>
                  {t('查看旅程')}
                </Button>
              </article>
            ))}
          </div>
          <div className='mt-4 flex justify-center'>
            <Pagination {...pagination} size='small' showTotal={false} />
          </div>
        </>
      ) : (
        <Table
          size='small'
          rowKey={(record) =>
            record.person_key || record.visitor_id || record.user_id
          }
          columns={columns}
          dataSource={items}
          loading={loading}
          pagination={pagination}
          scroll={{ x: 1360 }}
          empty={<Empty description={t('所选范围内没有访客')} />}
        />
      )}
    </Card>
  );
}
