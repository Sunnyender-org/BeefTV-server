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
import { Tag, Space, Skeleton } from '@douyinfe/semi-ui';
import { formatTpmStat, renderMixedQuota } from '../../../helpers';
import CompactModeToggle from '../../common/ui/CompactModeToggle';
import { useMinimumLoadingTime } from '../../../hooks/common/useMinimumLoadingTime';
import {
  renderTopupPaymentMoney,
  getPaymentQuotaTooltip,
} from './usage-logs-actions-format';

const renderSubscriptionPlanCounts = (stat, t) => {
  const plans = Array.isArray(stat?.subscription_plan_counts)
    ? stat.subscription_plan_counts
    : [];
  if (plans.length === 0) {
    return `${stat?.subscription_count || 0} ${t('张')}`;
  }
  return plans
    .map((plan) => {
      const title = String(plan?.plan_title || '').trim() || t('未知会员');
      const unit = Number(plan?.plan_id || 0) > 0 ? t('张') : t('单');
      return `${title} ${Number(plan?.count || 0)} ${unit}`;
    })
    .join(' · ');
};

const LogsActions = ({
  stat,
  statUsername = '',
  statError = false,
  loadingStat,
  showStat,
  compactMode,
  setCompactMode,
  isAdminUser,
  t,
}) => {
  const showSkeleton = useMinimumLoadingTime(loadingStat);
  const needSkeleton = !showStat || showSkeleton;

  const placeholder = (
    <Space>
      <Skeleton.Title style={{ width: 108, height: 21, borderRadius: 6 }} />
      <Skeleton.Title style={{ width: 65, height: 21, borderRadius: 6 }} />
      <Skeleton.Title style={{ width: 64, height: 21, borderRadius: 6 }} />
    </Space>
  );

  const statTagStyle = {
    fontWeight: 500,
    boxShadow: '0 2px 8px rgba(0, 0, 0, 0.1)',
    padding: '6px 12px',
    height: 'auto',
    lineHeight: '20px',
  };

  return (
    <div className='flex flex-col md:flex-row justify-between items-start md:items-center gap-2 w-full'>
      <Skeleton loading={needSkeleton} active placeholder={placeholder}>
        {statError || !stat ? (
          <Space wrap>
            <Tag color='red' style={statTagStyle} className='!rounded-lg'>
              {t('统计暂不可用，请重试')}
            </Tag>
          </Space>
        ) : (
        <Space wrap>
          <Tag
            color='blue'
            style={statTagStyle}
            className='!rounded-lg'
          >
            {t('消耗额度')}:{' '}
            {renderMixedQuota({
              total: Number(stat.quota || 0),
              usd: stat.usd_quota,
              enterprise: stat.enterprise_quota,
            })}
          </Tag>
          {/* 支付额度：仅管理员视角展示，随时间范围、市场及用户名筛选联动。
              会员支付已进入该口径；会员售出 chip 只展示套餐结构。 */}
          {isAdminUser && (
            <Tag
              color={stat?.topup_error ? 'red' : 'green'}
              style={statTagStyle}
              className='!rounded-lg'
              title={getPaymentQuotaTooltip(statUsername, t, Boolean(stat?.topup_error))}
            >
              {t('支付额度')}: {renderTopupPaymentMoney(stat)}
            </Tag>
          )}
          {/* 会员售出只展示结构明细；金额已进入支付额度口径，避免重复读数。 */}
          {isAdminUser && !stat?.topup_error && (stat.subscription_count || 0) > 0 && (
            <Tag
              color='orange'
              style={statTagStyle}
              className='!rounded-lg'
            >
              {t('会员售出')}: {renderSubscriptionPlanCounts(stat, t)}
            </Tag>
          )}
          <Tag
            color='pink'
            style={statTagStyle}
            className='!rounded-lg'
          >
            {t('RPM:')} {stat.rpm}
          </Tag>
          <Tag
            color='white'
            style={{
              ...statTagStyle,
              border: 'none',
            }}
            className='!rounded-lg'
            aria-label={
              stat?.tpm_partial
                ? t('输入用量未知，TPM 仅统计已知输出')
                : `${t('TPM:')} ${stat.tpm}`
            }
            title={
              stat?.tpm_partial
                ? t('输入用量未知，TPM 仅统计已知输出')
                : undefined
            }
          >
            {
              formatTpmStat(stat, {
                tpm: t('TPM'),
                partial: t('仅含已知输出'),
              }).text
            }
          </Tag>
        </Space>
        )}
      </Skeleton>

      <CompactModeToggle
        compactMode={compactMode}
        setCompactMode={setCompactMode}
        t={t}
      />
    </div>
  );
};

export default LogsActions;
