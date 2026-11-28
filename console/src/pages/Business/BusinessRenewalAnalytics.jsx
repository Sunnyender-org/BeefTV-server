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

import React, { useMemo } from 'react';
import { Button, Card, Empty, Table, Tag, Typography } from '@douyinfe/semi-ui';
import { useTranslation } from 'react-i18next';

const { Text, Title } = Typography;

/** 样本偏少时直接标出，避免过度解读 */
export const MIN_SAMPLE_HINT = 10;

export function formatPercent(value) {
  const n = Number(value);
  if (!Number.isFinite(n)) return '0.0%';
  return `${(n * 100).toFixed(1)}%`;
}

export function formatCount(value) {
  return Number(value || 0).toLocaleString('zh-CN');
}

export function calcChurned(eligible, renewed) {
  return Math.max(Number(eligible || 0) - Number(renewed || 0), 0);
}

/**
 * 从接口数据整理套餐行：按实际返回展示，不硬编码套餐名。
 * 排序：到期次数多 → 续费率低（方便先看到体量大的）。
 */
export function buildPlanRows(plans = []) {
  return (plans || [])
    .map((p) => {
      const eligible = Number(p.eligible || 0);
      const renewed = Number(p.renewed_d7 || 0);
      return {
        plan_id: p.plan_id,
        plan_title: p.plan_title || `#${p.plan_id}`,
        eligible,
        renewed_d7: renewed,
        churned: calcChurned(eligible, renewed),
        renewal_rate: Number(p.renewal_rate || 0),
        thin: eligible > 0 && eligible < MIN_SAMPLE_HINT,
      };
    })
    .filter((p) => p.eligible > 0)
    .sort((a, b) => {
      if (b.eligible !== a.eligible) return b.eligible - a.eligible;
      return a.renewal_rate - b.renewal_rate;
    });
}

export default function BusinessRenewalAnalytics({
  data,
  onBackfill,
  backfillLoading,
}) {
  const { t } = useTranslation();

  const metrics = data?.metrics || {};
  const quality = data?.data_quality || {};
  const plans = data?.plans || [];

  const eligible = Number(metrics.eligible || 0);
  const renewed = Number(metrics.renewed_d7 || 0);
  const churned = calcChurned(eligible, renewed);
  const rate = Number(metrics.renewal_rate || 0);
  const thinOverall = eligible > 0 && eligible < MIN_SAMPLE_HINT;
  const ambiguous = Number(quality.ambiguous_subscriptions || 0);
  const missingEnd = Number(quality.missing_base_end_time || 0);
  const excludedCount = ambiguous + missingEnd;

  const planRows = useMemo(() => buildPlanRows(plans), [plans]);

  const planColumns = [
    {
      title: t('套餐'),
      dataIndex: 'plan_title',
      render: (v, row) => (
        <div className='flex flex-wrap items-center gap-2'>
          <span className='font-medium'>{v}</span>
          {row.thin && (
            <Tag size='small' color='grey'>
              {t('样本 {{n}}', { n: formatCount(row.eligible) })}
            </Tag>
          )}
        </div>
      ),
    },
    {
      title: t('到期次数'),
      dataIndex: 'eligible',
      align: 'right',
      render: formatCount,
    },
    {
      title: t('已续费'),
      dataIndex: 'renewed_d7',
      align: 'right',
      render: (v) => (
        <span className='tabular-nums text-emerald-600 dark:text-emerald-400'>
          {formatCount(v)}
        </span>
      ),
    },
    {
      title: t('未续'),
      dataIndex: 'churned',
      align: 'right',
      render: (v) => (
        <span className='tabular-nums text-rose-600 dark:text-rose-400'>
          {formatCount(v)}
        </span>
      ),
    },
    {
      title: t('续费率'),
      dataIndex: 'renewal_rate',
      align: 'right',
      render: (v) => (
        <span className='text-base font-semibold tabular-nums'>
          {formatPercent(v)}
        </span>
      ),
    },
  ];

  return (
    <div data-testid='business-renewal-analytics'>
      <div className='mb-4'>
        <Title heading={5} style={{ margin: 0 }}>
          {t('会员月卡续费率')}
        </Title>
        <Text type='secondary' className='mt-1 block leading-relaxed'>
          {t(
            '只统计付费月卡；到期前续费，或到期后 7 天内续费，都算续费。同一用户多次到期，按多个周期分别计算。',
          )}
        </Text>
      </div>

      {/* 整体续费率 */}
      <Card className='mb-4' bodyStyle={{ padding: 20 }}>
        <Text type='secondary' size='small'>
          {t('整体月卡续费率')}
        </Text>
        {eligible <= 0 ? (
          <div className='mt-3'>
            <div className='text-3xl font-semibold tabular-nums text-semi-color-text-2'>
              —
            </div>
            <Text type='secondary' className='mt-2 block'>
              {t('暂无已完整观察 7 天的到期周期，还没有可展示的续费率。')}
            </Text>
          </div>
        ) : (
          <>
            <div className='mt-1 flex flex-wrap items-baseline gap-3'>
              <div className='text-4xl font-semibold tabular-nums tracking-tight sm:text-5xl'>
                {formatPercent(rate)}
              </div>
              {thinOverall && (
                <Tag color='orange' size='large'>
                  {t('样本 {{n}}，仅供参考', { n: formatCount(eligible) })}
                </Tag>
              )}
            </div>
            <div className='mt-5 grid grid-cols-1 gap-3 sm:grid-cols-3'>
              <div className='rounded-lg bg-semi-color-fill-0 px-3 py-3'>
                <Text type='tertiary' size='small'>
                  {t('到期次数')}
                </Text>
                <div className='mt-1 text-xl font-semibold tabular-nums'>
                  {formatCount(eligible)}
                </div>
              </div>
              <div className='rounded-lg bg-semi-color-fill-0 px-3 py-3'>
                <Text type='tertiary' size='small'>
                  {t('已续费')}
                </Text>
                <div className='mt-1 text-xl font-semibold tabular-nums text-emerald-600 dark:text-emerald-400'>
                  {formatCount(renewed)}
                </div>
              </div>
              <div className='rounded-lg bg-semi-color-fill-0 px-3 py-3'>
                <Text type='tertiary' size='small'>
                  {t('未续')}
                </Text>
                <div className='mt-1 text-xl font-semibold tabular-nums text-rose-600 dark:text-rose-400'>
                  {formatCount(churned)}
                </div>
              </div>
            </div>
            <Text type='tertiary' size='small' className='mt-3 block'>
              {t('续费率 = 已续费次数 ÷ 到期次数')}
            </Text>
          </>
        )}
      </Card>

      {/* 各套餐续费率 */}
      <Card
        className='mb-4'
        title={t('各套餐续费率')}
        bodyStyle={{ padding: 16 }}
      >
        {planRows.length === 0 ? (
          <Empty description={t('暂无套餐续费数据')} />
        ) : (
          <>
            {/* 大屏：卡片一览 */}
            <div className='mb-4 hidden gap-3 sm:grid sm:grid-cols-2 xl:grid-cols-3 2xl:grid-cols-4'>
              {planRows.map((row) => (
                <div
                  key={row.plan_id}
                  className='rounded-lg border border-semi-color-border px-4 py-3'
                  data-testid={`renewal-plan-card-${row.plan_id}`}
                >
                  <div className='mb-2 flex flex-wrap items-center gap-2'>
                    <span className='font-medium text-semi-color-text-0'>
                      {row.plan_title}
                    </span>
                    {row.thin && (
                      <Tag size='small' color='grey'>
                        {t('样本 {{n}}', { n: formatCount(row.eligible) })}
                      </Tag>
                    )}
                  </div>
                  <div className='text-3xl font-semibold tabular-nums tracking-tight'>
                    {formatPercent(row.renewal_rate)}
                  </div>
                  <div className='mt-3 grid grid-cols-3 gap-2 text-center'>
                    <div>
                      <Text type='tertiary' size='small'>
                        {t('到期')}
                      </Text>
                      <div className='font-semibold tabular-nums'>
                        {formatCount(row.eligible)}
                      </div>
                    </div>
                    <div>
                      <Text type='tertiary' size='small'>
                        {t('续费')}
                      </Text>
                      <div className='font-semibold tabular-nums text-emerald-600 dark:text-emerald-400'>
                        {formatCount(row.renewed_d7)}
                      </div>
                    </div>
                    <div>
                      <Text type='tertiary' size='small'>
                        {t('未续')}
                      </Text>
                      <div className='font-semibold tabular-nums text-rose-600 dark:text-rose-400'>
                        {formatCount(row.churned)}
                      </div>
                    </div>
                  </div>
                </div>
              ))}
            </div>
            {/* 表格：明细与小屏兜底 */}
            <Table
              size='small'
              rowKey='plan_id'
              columns={planColumns}
              dataSource={planRows}
              pagination={false}
              empty={<Empty />}
              scroll={{ x: 'max-content' }}
            />
          </>
        )}
      </Card>

      {/* 数据说明：简短、老板能看懂 */}
      <div className='space-y-2 px-1'>
        {excludedCount > 0 && (
          <Text type='tertiary' size='small' className='block'>
            {t('已排除 {{count}} 条无法可靠计入的历史记录。', {
              count: formatCount(excludedCount),
            })}
          </Text>
        )}
        {quality.observation_as_of && (
          <Text type='tertiary' size='small' className='block'>
            {t('数据观察到 {{date}}（到期满 7 天才能计入）。', {
              date: quality.observation_as_of,
            })}
          </Text>
        )}
        {quality.backfill_required && typeof onBackfill === 'function' && (
          <div className='flex flex-wrap items-center gap-2 pt-1 opacity-70'>
            <Text type='tertiary' size='small'>
              {t('管理员：历史数据可能不完整')}
            </Text>
            <Button
              size='small'
              type='tertiary'
              theme='borderless'
              loading={backfillLoading}
              onClick={onBackfill}
            >
              {t('修复历史数据')}
            </Button>
          </div>
        )}
      </div>
    </div>
  );
}
