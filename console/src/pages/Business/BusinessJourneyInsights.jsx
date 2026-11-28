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
  Select,
  Table,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import { useTranslation } from 'react-i18next';
import {
  formatDateTime,
  formatNumber,
  formatPercent,
  retentionCellState,
} from './business-journey-view-model';

const { Text } = Typography;

function RetentionCell({ cell, size, t }) {
  const state = retentionCellState(cell, size);
  if (state === 'pending') return <Tag color='orange'>{t('观察中')}</Tag>;
  if (state !== 'ready')
    return (
      <Text type='tertiary'>
        {t(state === 'missing' ? '数据不完整' : '暂无')}
      </Text>
    );
  return (
    <div className='tabular-nums'>
      <strong>{formatPercent(cell.rate)}</strong>
      <Text type='tertiary' size='small' className='block'>
        {formatNumber(cell.retained)} / {formatNumber(cell.eligible)}
      </Text>
    </div>
  );
}

export default function BusinessJourneyInsights({
  mode,
  data,
  cohort,
  onCohortChange,
  onDropoff,
  timeZone,
}) {
  const { t } = useTranslation();
  const funnel = data?.funnel;
  const stages = funnel?.stages || [];
  const max = Number(stages[0]?.visitors || 0);
  const columns = [
    { title: t('人群日期'), dataIndex: 'cohort_date', width: 130 },
    { title: t('人数'), dataIndex: 'size', width: 80, render: formatNumber },
    ...[
      ['web_d1', '网站回访 D1'],
      ['web_d7', '网站回访 D7'],
      ['usage_d1', '模型使用 D1'],
      ['usage_d7', '模型使用 D7'],
    ].map(([key, label]) => ({
      title: t(label),
      dataIndex: key,
      width: 145,
      render: (cell, record) => (
        <RetentionCell cell={cell} size={record.size} t={t} />
      ),
    })),
  ];
  return (
    <div className='min-w-0 space-y-4' data-testid={`journey-${mode}`}>
      {mode === 'conversion' ? (
        <Card title={t('转化路径')}>
          <Text type='secondary' className='mb-4 block'>
            {t('按起点日期选定同一批人，只统计观察期内按顺序完成的步骤。')}
          </Text>
          <dl className='mb-5 grid grid-cols-2 gap-4 border-b border-semi-color-border pb-4 sm:grid-cols-4'>
            {[
              [t('成熟样本'), formatNumber(funnel?.eligible)],
              [t('已转化'), formatNumber(funnel?.converted)],
              [t('观察中'), formatNumber(funnel?.pending)],
              [t('成熟样本转化率'), formatPercent(funnel?.conversion_rate)],
            ].map(([label, value]) => (
              <div key={label}>
                <dt className='text-sm text-semi-color-text-2'>{label}</dt>
                <dd className='mt-1 text-xl font-semibold tabular-nums'>
                  {value}
                </dd>
              </div>
            ))}
          </dl>
          {stages.length ? (
            <ol className='space-y-5'>
              {stages.map((step, index) => (
                <li key={step.key}>
                  <div className='mb-2 flex flex-wrap items-center justify-between gap-2'>
                    <span>{t(step.label || step.key)}</span>
                    <span className='font-semibold tabular-nums'>
                      {formatNumber(step.visitors)}
                      {index > 0 && (
                        <Text type='tertiary' size='small' className='ml-2'>
                          {formatPercent(
                            Number(stages[index - 1]?.visitors) > 0
                              ? step.conversion_from_previous
                              : null,
                          )}
                        </Text>
                      )}
                    </span>
                  </div>
                  <div className='h-2 overflow-hidden rounded bg-semi-color-fill-1'>
                    <div
                      className='h-full rounded bg-semi-color-primary'
                      style={{
                        width: `${max ? Math.min(100, (Number(step.visitors || 0) / max) * 100) : 0}%`,
                      }}
                    />
                  </div>
                  {index < stages.length - 1 && (
                    <Button
                      theme='borderless'
                      size='small'
                      className='mt-2'
                      onClick={() => onDropoff(index)}
                    >
                      {t('查看此步后未继续的人')}
                    </Button>
                  )}
                </li>
              ))}
            </ol>
          ) : (
            <Empty description={t('暂无符合条件的转化人群')} />
          )}
          <Text type='tertiary' size='small' className='mt-5 block'>
            {t('观察期未结束的人不算流失。历史付款不会计入本次首次付款转化。')}
          </Text>
        </Card>
      ) : (
        <Card title={t('留存')}>
          <div className='mb-4 flex flex-wrap items-center gap-3'>
            <span className='sr-only' id='journey-cohort-label'>
              {t('留存人群')}
            </span>
            <Select
              aria-labelledby='journey-cohort-label'
              value={cohort}
              onChange={onCohortChange}
              optionList={[
                { value: 'register', label: t('按注册日期') },
                { value: 'visit', label: t('按首次访问日期') },
              ]}
              style={{ width: 190 }}
            />
            <Text type='secondary'>
              {t('回来看网站与继续调用模型分别统计。')}
            </Text>
          </div>
          <div className='min-w-0 overflow-x-auto'>
            <Table
              rowKey='cohort_date'
              size='small'
              columns={columns}
              dataSource={data?.retention || []}
              pagination={false}
              scroll={{ x: 790 }}
              empty={<Empty description={t('暂无留存人群')} />}
            />
          </div>
          <Text type='tertiary' size='small' className='mt-4 block'>
            {t(
              'D1 / D7 按所选时区的自然日计算。分母为观察日已结束的人数，尚未成熟显示观察中。',
            )}
          </Text>
          <Text type='tertiary' size='small' className='mt-1 block'>
            {t('匿名访客按浏览器识别；清理缓存或更换设备可能被计为新访客。')}
          </Text>
        </Card>
      )}
      {data?.quality && (
        <div className='rounded-lg border border-semi-color-border p-3'>
          <Text type='secondary'>{t('数据完整性')}</Text>
          <dl className='mt-2 flex flex-wrap gap-x-6 gap-y-2 text-sm'>
            {[
              [t('顺序不完整事件'), data.quality.legacy_order_events],
              [t('身份待确认'), data.quality.identity_conflicts],
              [t('注册时间未采集'), data.quality.unknown_registration],
            ].map(([label, value]) => (
              <div key={label} className='flex gap-2'>
                <dt className='text-semi-color-text-2'>{label}</dt>
                <dd className='tabular-nums'>{formatNumber(value)}</dd>
              </div>
            ))}
          </dl>
        </div>
      )}
      {(data?.notes || []).length > 0 && (
        <div className='space-y-1'>
          {data.notes.map((note) => (
            <Text key={note} type='tertiary' size='small' className='block'>
              {t(note)}
            </Text>
          ))}
        </div>
      )}
      {(data?.as_of || data?.calculated_at) && (
        <Text type='tertiary' size='small' className='block'>
          {t('数据截至')}{' '}
          {formatDateTime(
            data.as_of || data.calculated_at,
            t('暂无'),
            timeZone,
          )}
        </Text>
      )}
    </div>
  );
}
