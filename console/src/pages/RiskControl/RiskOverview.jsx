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

import React, { useCallback, useEffect, useState } from 'react';
import {
  Banner,
  Button,
  Card,
  Space,
  Spin,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import {
  ClipboardCheck,
  RefreshCw,
  Search,
  SlidersHorizontal,
} from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { API } from '../../helpers';

const EMPTY_SUMMARY = Object.freeze({
  cyber_policy_events: 0,
  open_reviews: 0,
});

function modeLabel(value, t) {
  if (value === 'enforce') return t('执行');
  if (value === 'shadow') return t('影子');
  return t('关闭');
}

export default function RiskOverview({
  options,
  canManageSettings,
  onNavigate,
  onRefreshOptions,
}) {
  const { t } = useTranslation();
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [summary, setSummary] = useState(EMPTY_SUMMARY);

  const loadSummary = useCallback(async () => {
    setLoading(true);
    setError('');
    try {
      const [eventsRes, reviewRes] = await Promise.all([
        API.get(
          '/api/risk/admin/events?p=1&page_size=1&policy_family=cyber_policy&since_days=1',
        ),
        API.get('/api/risk/admin/review_items?p=1&page_size=1&status=open'),
      ]);
      if (!eventsRes.data?.success) {
        throw new Error(eventsRes.data?.message || t('风控事件加载失败'));
      }
      if (!reviewRes.data?.success) {
        throw new Error(reviewRes.data?.message || t('审核队列加载失败'));
      }
      setSummary({
        cyber_policy_events:
          Number(eventsRes.data?.data?.summary?.cyber_policy_events) || 0,
        open_reviews: Number(reviewRes.data?.data?.total) || 0,
      });
    } catch (requestError) {
      setError(requestError?.message || t('风控总览加载失败'));
    } finally {
      setLoading(false);
    }
  }, [t]);

  useEffect(() => {
    loadSummary();
  }, [loadSummary]);

  const refreshAll = async () => {
    const tasks = [loadSummary()];
    if (onRefreshOptions) tasks.push(onRefreshOptions());
    await Promise.all(tasks);
  };

  const metrics = [
    {
      label: t('风控状态'),
      rootOnly: true,
      value: options.RiskControlEnabled ? t('已启用') : t('未启用'),
      color: options.RiskControlEnabled
        ? 'var(--semi-color-success)'
        : 'var(--semi-color-text-2)',
    },
    {
      label: t('全局模式'),
      rootOnly: true,
      value: modeLabel(options.RiskControlMode, t),
      color:
        options.RiskControlMode === 'enforce'
          ? 'var(--semi-color-danger)'
          : 'var(--semi-color-text-0)',
    },
    {
      label: 'OpenAI Moderation',
      rootOnly: true,
      value: modeLabel(options.RiskControlOpenAIModerationMode, t),
      color: 'var(--semi-color-text-0)',
    },
    {
      label: t('OpenAI 安全标识'),
      rootOnly: true,
      value: modeLabel(options.RiskControlOpenAISafetyIdentifierMode, t),
      color: 'var(--semi-color-text-0)',
    },
    {
      label: t('待审核'),
      value: summary.open_reviews,
      color:
        summary.open_reviews > 0
          ? 'var(--semi-color-warning)'
          : 'var(--semi-color-success)',
    },
    {
      label: t('24 小时 Cyber'),
      value: summary.cyber_policy_events,
      color:
        summary.cyber_policy_events > 0
          ? 'var(--semi-color-danger)'
          : 'var(--semi-color-success)',
    },
  ].filter((metric) => canManageSettings || !metric.rootOnly);

  return (
    <Spin spinning={loading}>
      <Card bodyStyle={{ padding: 0 }}>
        <div
          style={{
            alignItems: 'center',
            display: 'flex',
            gap: 12,
            justifyContent: 'space-between',
            padding: '14px 16px',
          }}
        >
          <div>
            <Typography.Title heading={5} style={{ margin: 0 }}>
              {t('运行概况')}
            </Typography.Title>
            <Typography.Text type='tertiary'>
              {t('先确认风险面，再进入事件排查、审核处置或策略配置。')}
            </Typography.Text>
          </div>
          <Button
            aria-label={t('刷新风控总览')}
            icon={<RefreshCw size={15} />}
            onClick={refreshAll}
          >
            {t('刷新')}
          </Button>
        </div>

        {error ? (
          <Banner
            fullMode={false}
            type='danger'
            description={error}
            style={{ margin: '0 16px 12px' }}
          />
        ) : null}

        {!canManageSettings ? (
          <Banner
            fullMode={false}
            type='info'
            description={t(
              '当前为管理员审计视图。全局策略状态与策略配置仅 root 可见。',
            )}
            style={{ margin: '0 16px 12px' }}
          />
        ) : null}

        <div
          style={{
            borderBottom: '1px solid var(--semi-color-border)',
            borderTop: '1px solid var(--semi-color-border)',
            display: 'grid',
            gridTemplateColumns: 'repeat(auto-fit, minmax(150px, 1fr))',
          }}
        >
          {metrics.map((metric) => (
            <div
              key={metric.label}
              style={{ minWidth: 0, padding: '14px 16px' }}
            >
              <Typography.Text type='tertiary' style={{ fontSize: 12 }}>
                {metric.label}
              </Typography.Text>
              <div
                style={{
                  color: metric.color,
                  fontSize: 22,
                  fontVariantNumeric: 'tabular-nums',
                  fontWeight: 600,
                  lineHeight: 1.3,
                  marginTop: 3,
                }}
              >
                {metric.value}
              </div>
            </div>
          ))}
        </div>

        <div style={{ padding: 16 }}>
          <Banner
            fullMode={false}
            type='info'
            description={t(
              '原始事件记录所有命中，审核队列只收纳达到处置阈值的事件。OpenAI Cyber 命中表示渠道账号可能收到安全警告邮件，不代表后台已确认邮件送达。',
            )}
            style={{ marginBottom: 14 }}
          />
          <Space wrap>
            <Button
              type='primary'
              icon={<Search size={15} />}
              onClick={() => onNavigate('events')}
            >
              {t('查看 Cyber 事件')}
            </Button>
            <Button
              icon={<ClipboardCheck size={15} />}
              onClick={() => onNavigate('review')}
            >
              {t('处理待审核')}
            </Button>
            {canManageSettings ? (
              <Button
                type='tertiary'
                icon={<SlidersHorizontal size={15} />}
                onClick={() => onNavigate('settings')}
              >
                {t('打开策略配置')}
              </Button>
            ) : null}
            {summary.open_reviews === 0 ? (
              <Tag color='green'>{t('审核队列当前为空')}</Tag>
            ) : null}
          </Space>
        </div>
      </Card>
    </Spin>
  );
}
