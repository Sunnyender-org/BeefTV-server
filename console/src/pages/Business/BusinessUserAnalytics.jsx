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
import { Card, Empty, Tag, Typography } from '@douyinfe/semi-ui';
import { VChart } from '@visactor/react-vchart';
import { Activity, Gauge, Repeat2, Users } from 'lucide-react';
import { useTranslation } from 'react-i18next';

const { Text, Title } = Typography;

const CHART_CONFIG = {
  mode: 'desktop-browser',
  autoFit: true,
};

function formatNumber(value) {
  return Number(value || 0).toLocaleString('zh-CN');
}

function formatPercent(value) {
  return `${(Number(value || 0) * 100).toFixed(2)}%`;
}

function formatDateTime(value) {
  if (!value) return '暂无';
  const date = new Date(Number(value) * 1000);
  if (Number.isNaN(date.getTime())) return '暂无';
  return date.toLocaleString('zh-CN', {
    hour12: false,
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  });
}

function themedLineSpec(values, color, chartTheme, valueFormatter) {
  return {
    type: 'line',
    background: 'transparent',
    data: [{ id: 'user-metric', values }],
    xField: 'week',
    yField: 'value',
    color: [color],
    line: { style: { lineWidth: 2 } },
    point: { visible: true, style: { size: 7 } },
    axes: [
      {
        orient: 'bottom',
        label: { style: { fill: chartTheme.axisText } },
        domainLine: { style: { stroke: chartTheme.axisLine } },
      },
      {
        orient: 'left',
        label: {
          formatMethod: valueFormatter,
          style: { fill: chartTheme.axisText },
        },
        domainLine: { style: { stroke: chartTheme.axisLine } },
        grid: {
          visible: true,
          style: { stroke: chartTheme.grid, lineDash: [4, 4] },
        },
      },
    ],
    tooltip: {
      visible: true,
      mark: {
        content: [{ key: (datum) => datum.label, value: valueFormatter }],
      },
    },
  };
}

const Definition = ({ term, children }) => (
  <div className='border-t border-semi-color-border py-3 first:border-t-0 first:pt-0 last:pb-0'>
    <div className='mb-1 font-medium text-semi-color-text-0'>{term}</div>
    <Text type='secondary' size='small'>
      {children}
    </Text>
  </div>
);

const BusinessUserAnalytics = ({ data, chartTheme }) => {
  const { t } = useTranslation();
  if (!data) return <Empty />;

  const metrics = data.metrics || {};
  const quality = data.data_quality || {};
  const series = data.series || [];
  const wauDelta = metrics.wau_change_available
    ? Number(metrics.wau_change_rate || 0)
    : null;
  const kpis = [
    {
      title: 'WAU',
      value: formatNumber(metrics.wau),
      sub: `${data.week_window?.start_date || '-'} ${t('至')} ${
        data.week_window?.end_date || '-'
      }`,
      icon: <Activity size={17} />,
      color: 'blue',
      badge:
        wauDelta === null
          ? null
          : `${wauDelta >= 0 ? '↑' : '↓'} ${Math.abs(wauDelta * 100).toFixed(1)}%`,
      badgeColor: wauDelta >= 0 ? 'green' : 'red',
    },
    {
      title: 'MAU',
      value: formatNumber(metrics.mau),
      sub: `${data.month_window?.start_date || '-'} ${t('至')} ${
        data.month_window?.end_date || '-'
      }`,
      icon: <Users size={17} />,
      color: 'cyan',
    },
    {
      title: 'WAU / MAU',
      value: formatPercent(metrics.wau_mau_ratio),
      sub: t('月活客户中的最近周活跃占比'),
      icon: <Gauge size={17} />,
      color: 'violet',
    },
    {
      title: t('周活跃留存'),
      value: formatPercent(metrics.weekly_active_retention),
      sub: t('{{retained}} / {{previous}} 位上周活跃客户本周回访', {
        retained: formatNumber(metrics.retained_users),
        previous: formatNumber(metrics.previous_week_users),
      }),
      icon: <Repeat2 size={17} />,
      color: 'green',
    },
  ];

  const wauValues = series.map((point) => ({
    week: point.week_end?.slice(5) || point.week_end,
    label: t('WAU'),
    value: Number(point.wau || 0),
  }));
  const retentionValues = series.map((point) => ({
    week: point.week_end?.slice(5) || point.week_end,
    label: t('周活跃留存'),
    value: Number(point.weekly_active_retention || 0) * 100,
  }));
  const registrationCoverage = Number(quality.exact_registration_coverage || 0);

  return (
    <div data-testid='business-user-analytics'>
      <div className='mb-4'>
        <Title heading={5} style={{ margin: 0 }}>
          {t('用户活跃与留存')}
        </Title>
        <Text type='secondary'>
          {t(
            '按完整自然周观察使用频率与回访，统计日截至 {{date}}；管理员和内部账号已排除。',
            { date: data.as_of_date || '-' },
          )}
        </Text>
      </div>

      <div className='mb-4 grid grid-cols-1 gap-4 sm:grid-cols-2 xl:grid-cols-4'>
        {kpis.map((item) => (
          <Card key={item.title} bodyStyle={{ padding: 16 }}>
            <div className='flex items-start justify-between gap-3'>
              <div className='min-w-0'>
                <div className='flex flex-wrap items-center gap-2'>
                  <Text type='secondary'>{item.title}</Text>
                  {item.badge && (
                    <Tag size='small' color={item.badgeColor}>
                      {item.badge}
                    </Tag>
                  )}
                </div>
                <div className='mt-2 text-2xl font-semibold tabular-nums'>
                  {item.value}
                </div>
                <div className='mt-1 truncate'>
                  <Text type='tertiary' size='small'>
                    {item.sub}
                  </Text>
                </div>
              </div>
              <Tag color={item.color} shape='circle'>
                {item.icon}
              </Tag>
            </div>
          </Card>
        ))}
      </div>

      <div className='mb-4 grid grid-cols-1 gap-4 xl:grid-cols-2'>
        <Card title={t('8 周 WAU 趋势')} bodyStyle={{ height: 320 }}>
          {wauValues.length ? (
            <VChart
              spec={themedLineSpec(
                wauValues,
                chartTheme.colors[0],
                chartTheme,
                (value) => formatNumber(value),
              )}
              option={CHART_CONFIG}
            />
          ) : (
            <Empty />
          )}
        </Card>
        <Card title={t('8 周回访留存趋势')} bodyStyle={{ height: 320 }}>
          {retentionValues.length ? (
            <VChart
              spec={themedLineSpec(
                retentionValues,
                chartTheme.colors[1],
                chartTheme,
                (value) => `${Number(value || 0).toFixed(0)}%`,
              )}
              option={CHART_CONFIG}
            />
          ) : (
            <Empty />
          )}
        </Card>
      </div>

      <div className='grid grid-cols-1 gap-4 xl:grid-cols-[minmax(0,7fr)_minmax(320px,5fr)]'>
        <Card title={t('指标口径')}>
          <Definition term='WAU'>
            {t(
              'Weekly Active Users：最近一个完整自然周内，至少成功调用 API 1 次的去重客户数。它用于观察短期活跃规模。',
            )}
          </Definition>
          <Definition term='MAU'>
            {t(
              'Monthly Active Users：截至统计日，最近 30 个完整自然日内，至少成功调用 API 1 次的去重客户数。它用于观察月度活跃规模。',
            )}
          </Definition>
          <Definition term='WAU / MAU'>
            {t(
              'WAU 除以 MAU，表示月活客户中有多少在最近完整周仍活跃。它更接近使用频率或粘性，不等同于留存率。',
            )}
          </Definition>
          <Definition term={t('周活跃留存')}>
            {t(
              '上一个完整自然周活跃的客户中，本周再次成功调用 API 的比例。分母是上周 WAU，分子是连续两周都活跃的客户。',
            )}
          </Definition>
        </Card>

        <Card title={t('样本与过滤')}>
          <div className='grid grid-cols-2 border-y border-semi-color-border'>
            {[
              [t('客户账号'), formatNumber(quality.customer_accounts)],
              [
                t('已过滤内部账号'),
                formatNumber(quality.excluded_internal_accounts),
              ],
              [
                t('精确注册时间样本'),
                formatNumber(quality.exact_registration_accounts),
              ],
              [t('注册时间覆盖率'), formatPercent(registrationCoverage)],
            ].map(([label, value], index) => (
              <div
                key={label}
                className={`min-w-0 px-3 py-3 ${
                  index % 2 ? 'border-l border-semi-color-border' : ''
                } ${index > 1 ? 'border-t border-semi-color-border' : ''}`}
              >
                <Text type='secondary' size='small'>
                  {label}
                </Text>
                <div className='mt-1 text-lg font-semibold tabular-nums'>
                  {value}
                </div>
              </div>
            ))}
          </div>
          <div className='mt-3 space-y-2'>
            <Text type='secondary' size='small' className='block'>
              {quality.activity_filter_note}
            </Text>
            <Text type='secondary' size='small' className='block'>
              {quality.registration_coverage_note}
            </Text>
            <Text type='tertiary' size='small' className='block'>
              {t('首个可核验注册时间')}：
              {formatDateTime(quality.first_exact_registration_at)}
            </Text>
          </div>
        </Card>
      </div>
    </div>
  );
};

export default BusinessUserAnalytics;
