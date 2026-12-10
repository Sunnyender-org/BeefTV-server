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
import { Button, Card, Spin, Tag, Typography } from '@douyinfe/semi-ui';
import { AlertTriangle, ArrowRight, CheckCircle2 } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { buildUpstreamMarginOverviewSummary } from './business-view-model';
import { formatCNY, formatMarginRate } from './business-upstream-margin';

const { Text } = Typography;

function formatCount(value) {
  return Number(value || 0).toLocaleString('zh-CN');
}

function marginToneClass(rate, profit) {
  if (profit < 0 || (rate !== null && rate !== undefined && rate < 0)) {
    return 'text-rose-600 dark:text-rose-400';
  }
  if (rate !== null && rate !== undefined && rate < 0.15) {
    return 'text-amber-600 dark:text-amber-400';
  }
  return 'text-emerald-600 dark:text-emerald-400';
}

export default function BusinessUpstreamMarginSummaryCard({
  data,
  loading = false,
  error = '',
  month = '',
  onOpenDetail,
}) {
  const { t } = useTranslation();
  const summary = buildUpstreamMarginOverviewSummary(data);
  const displayMonth = summary?.month || month;

  const providerSummaryText = summary?.providers?.length
    ? summary.providers
        .map((item) =>
          item.available
            ? `${item.name} ${formatCNY(item.realCostCNY)}`
            : `${item.name} ${item.readyLabel || t('待出账')}`,
        )
        .join(' · ')
    : '';

  const anomalyDetailText = summary
    ? summary.anomalyCount > 0
      ? [
          summary.discountMismatchCount > 0
            ? `${t('折扣偏差')} ${formatCount(summary.discountMismatchCount)}`
            : '',
          summary.negativeMarginCount > 0
            ? `${t('负毛利')} ${formatCount(summary.negativeMarginCount)}`
            : '',
        ]
          .filter(Boolean)
          .join(' · ') || t('请进入明细核对')
      : t('折扣与毛利正常')
    : '';

  return (
    <div className='mb-4 min-w-0' data-testid='business-upstream-margin-summary'>
      <Card
        title={
          <div className='flex flex-wrap items-center gap-2'>
            <span>{t('月度上游毛利摘要')}</span>
            {displayMonth && (
              <Tag size='small' color='blue' shape='circle'>
                {displayMonth}
              </Tag>
            )}
            {summary?.billReadyLabel && (
              <Tag
                size='small'
                color={summary.billAvailable ? 'green' : 'grey'}
                shape='circle'
              >
                {summary.billReadyLabel}
              </Tag>
            )}
            {loading && summary && <Spin size='small' />}
          </div>
        }
        headerExtraContent={
          <Button
            size='small'
            theme='borderless'
            icon={<ArrowRight size={14} />}
            iconPosition='right'
            onClick={onOpenDetail}
          >
            {t('查看上游毛利')}
          </Button>
        }
      >
        {loading && !summary ? (
          <div className='flex items-center gap-2 py-4'>
            <Spin size='small' />
            <Text type='secondary' size='small'>
              {t('正在加载上游账单毛利汇总...')}
            </Text>
          </div>
        ) : !summary ? (
          <div className='flex flex-wrap items-center justify-between gap-2 py-2'>
            <Text type='secondary' size='small'>
              {error || t('暂未获取到上游毛利汇总，可进入「上游毛利」查看详情。')}
            </Text>
            <Button size='small' onClick={onOpenDetail}>
              {t('前往核对')}
            </Button>
          </div>
        ) : (
          <>
            {error && (
              <div
                role='alert'
                className='mb-3 flex items-center gap-2 rounded-md bg-rose-50 px-3 py-2 text-xs text-rose-700 dark:bg-rose-950/40 dark:text-rose-300'
              >
                <AlertTriangle size={14} className='shrink-0' />
                <span>
                  {t('最新刷新失败，当前展示为上次缓存数据')}：{error}
                </span>
              </div>
            )}
            <div className='grid grid-cols-2 border-y border-semi-color-border lg:grid-cols-4'>
            <div className='min-w-0 px-3 py-3'>
              <Text type='secondary' size='small'>
                {t('API 净消耗')}
              </Text>
              <div className='mt-1 truncate text-xl font-semibold tabular-nums'>
                {formatCNY(summary.netCNY)}
              </div>
              <div className='mt-1 truncate'>
                <Text type='tertiary' size='small'>
                  {formatCount(summary.calls)} {t('次调用')}
                </Text>
              </div>
            </div>

            <div className='min-w-0 border-l border-semi-color-border px-3 py-3'>
              <Text type='secondary' size='small'>
                {t('上游实际成本')}
              </Text>
              <div className='mt-1 truncate text-xl font-semibold tabular-nums'>
                {summary.billAvailable
                  ? formatCNY(summary.realCostCNY)
                  : t('待出账')}
              </div>
              <div className='mt-1 truncate'>
                <Text type='tertiary' size='small'>
                  {providerSummaryText || t('按折后云账单汇总')}
                </Text>
              </div>
            </div>

            <div className='min-w-0 border-t border-semi-color-border px-3 py-3 lg:border-l lg:border-t-0'>
              <Text type='secondary' size='small'>
                {t('上游毛利率')}
              </Text>
              <div
                className={`mt-1 truncate text-xl font-semibold tabular-nums ${
                  summary.billAvailable
                    ? marginToneClass(
                        summary.grossMarginRate,
                        summary.grossProfitCNY,
                      )
                    : ''
                }`}
              >
                {summary.billAvailable
                  ? formatMarginRate(summary.grossMarginRate)
                  : '—'}
              </div>
              <div className='mt-1 truncate'>
                <Text type='tertiary' size='small'>
                  {summary.billAvailable
                    ? `${t('毛利')} ${formatCNY(summary.grossProfitCNY, {
                        signed: true,
                      })}`
                    : t('账单出齐后自动计算')}
                </Text>
              </div>
            </div>

            <div className='min-w-0 border-l border-t border-semi-color-border px-3 py-3 lg:border-t-0'>
              <Text type='secondary' size='small'>
                {t('异常模型')}
              </Text>
              <div className='mt-1 flex items-center gap-2'>
                <span
                  className={`text-xl font-semibold tabular-nums ${
                    summary.anomalyCount > 0
                      ? 'text-rose-600 dark:text-rose-400'
                      : 'text-emerald-600 dark:text-emerald-400'
                  }`}
                >
                  {formatCount(summary.anomalyCount)} {t('项')}
                </span>
                {summary.anomalyCount > 0 ? (
                  <AlertTriangle
                    size={16}
                    className='shrink-0 text-rose-600 dark:text-rose-400'
                  />
                ) : (
                  <CheckCircle2
                    size={16}
                    className='shrink-0 text-emerald-600 dark:text-emerald-400'
                  />
                )}
              </div>
              <div className='mt-1 truncate'>
                <Text type='tertiary' size='small'>
                  {anomalyDetailText}
                </Text>
              </div>
            </div>
          </div>
          </>
        )}
      </Card>
    </div>
  );
}
