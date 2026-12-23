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
  Space,
  Tag,
  Tooltip,
  Popover,
  Dropdown,
} from '@douyinfe/semi-ui';
import { IconMore } from '@douyinfe/semi-icons';
import UserEmail from './UserEmail';
import { renderNumber } from '../../../helpers';
import {
  formatMarketQuota,
  getMarketMoneyConfig,
  USER_MARKETS,
  visibleUserWalletMarkets,
  walletForMarket,
} from './user-market';

/**
 * Render username with remark
 */
const renderUsername = (
  text,
  record,
  t,
  discountByUserId,
  dedicatedBeefTV = false,
) => {
  const remark = record.remark;
  const granted =
    !dedicatedBeefTV && discountByUserId?.[record.id]?.enabled === true;
  const maxLen = 10;
  const displayRemark =
    remark && remark.length > maxLen ? remark.slice(0, maxLen) + '…' : remark;
  return (
    <Space spacing={2} wrap>
      <span className='truncate'>{text}</span>
      {remark ? (
        <Tooltip content={remark} position='top' showArrow>
          <Tag color='white' shape='circle' className='!text-xs'>
            <div className='flex items-center gap-1'>
              <div
                className='w-2 h-2 flex-shrink-0 rounded-full'
                style={{ backgroundColor: '#10b981' }}
              />
              {displayRemark}
            </div>
          </Tag>
        </Tooltip>
      ) : null}
      {Number(record.external_api_max_concurrent || 0) > 0 ? (
        <Tooltip
          content={t('该用户外部手动 API Key 独立并发上限：{{n}}', {
            n: Number(record.external_api_max_concurrent),
          })}
          position='top'
          showArrow
        >
          <Tag color='blue' shape='circle' size='small'>
            {t('API并发 {{n}}', {
              n: Number(record.external_api_max_concurrent),
            })}
          </Tag>
        </Tooltip>
      ) : null}
      {Number(record.external_api_image_ipm || 0) > 0 ||
      Number(record.external_api_request_rpm || 0) > 0 ? (
        <Tooltip
          content={t('该用户外部手动 API Key 独立频率上限：生图 {{ipm}}/分，请求 {{rpm}}/分（0 为跟随全站默认）', {
            ipm: Number(record.external_api_image_ipm || 0),
            rpm: Number(record.external_api_request_rpm || 0),
          })}
          position='top'
          showArrow
        >
          <Tag color='blue' shape='circle' size='small'>
            {t('API频率自定义')}
          </Tag>
        </Tooltip>
      ) : null}
      {record.external_api_model_limits &&
      Object.keys(record.external_api_model_limits).length > 0 ? (
        <Tooltip
          content={Object.entries(record.external_api_model_limits)
            .sort(([a], [b]) => a.localeCompare(b))
            .map(([m, lim]) => {
              const parts = [];
              if (Number(lim?.max_concurrent || 0) > 0) parts.push(`并发 ${lim.max_concurrent}`);
              if (Number(lim?.request_rpm || 0) > 0) parts.push(`RPM ${lim.request_rpm}`);
              return `${m}: ${parts.join('/')}`;
            })
            .join('；')}
          position='top'
          showArrow
        >
          <Tag color='cyan' shape='circle' size='small'>
            {t('模型特例 {{n}} 个', {
              n: Object.keys(record.external_api_model_limits).length,
            })}
          </Tag>
        </Tooltip>
      ) : null}
      {granted ? (
        <Tag color='red' shape='circle' size='small'>
          {t('永久 8 折')}
        </Tag>
      ) : null}
    </Space>
  );
};

const renderWallet = (record, market, t) => {
  const wallet = walletForMarket(record, market);
  const used = Number(wallet.used_quota || 0);
  const remain = Number(wallet.quota || 0);
  const isGlobal = market === USER_MARKETS.global;
  const keyCount = isGlobal
    ? Number(record.global_key_count || 0)
    : market === USER_MARKETS.enterprise
      ? Number(record.enterprise_key_count || 0)
      : Number(record.domestic_key_count || 0);
  const popoverContent = (
    <div className='text-xs p-2 min-w-48 space-y-1'>
      <div>
        {t('剩余')}：{formatMarketQuota(remain, market)}
      </div>
      <div>
        {t('已用')}：{formatMarketQuota(used, market)}
      </div>
      <div>
        {t('请求')}：{renderNumber(wallet.request_count || 0)}
      </div>
      <div>
        {t('API Key')}：{keyCount}
      </div>
    </div>
  );
  return (
    <Popover content={popoverContent} position='top'>
      <div
        className='w-full min-w-0 px-2.5 py-2 rounded-lg cursor-default'
        style={{
          background: 'var(--semi-color-fill-0)',
          border: '1px solid var(--semi-color-border)',
        }}
      >
        <div className='mb-1 text-[11px] font-medium text-[var(--semi-color-text-2)]'>
          {isGlobal
            ? t('海外')
            : market === USER_MARKETS.enterprise
              ? 'BeefTV'
              : t('国内')}{' '}
          · {getMarketMoneyConfig(market).currency}
        </div>
        <div className='flex items-baseline justify-between gap-2'>
          <span className='font-semibold tabular-nums text-[var(--semi-color-text-0)]'>
            {formatMarketQuota(remain, market)}
          </span>
          <span className='text-[11px] font-medium text-[var(--semi-color-text-2)]'>
            {keyCount} {t('Key')}
          </span>
        </div>
      </div>
    </Popover>
  );
};

const renderMarketIdentity = (record, t) => {
  const signupGlobal = record.signup_market === USER_MARKETS.global;
  const signupDomestic = record.signup_market === USER_MARKETS.domestic;
  const signupEnterprise = record.signup_market === USER_MARKETS.enterprise;
  return (
    <Space spacing={4} wrap>
      <Tag
        color={signupGlobal ? 'blue' : signupDomestic ? 'amber' : 'grey'}
        shape='circle'
        size='small'
      >
        {t('注册')} ·{' '}
        {signupGlobal
          ? t('海外')
          : signupDomestic
            ? t('国内')
            : signupEnterprise
              ? 'BeefTV'
              : t('未记录')}
      </Tag>
      {Array.isArray(record.markets) && record.markets.length > 1 && (
        <Tag color='green' shape='circle' size='small'>
          {t('多站点')}
        </Tag>
      )}
      {record.signup_entry_host && (
        <Tooltip content={record.signup_entry_host}>
          <span className='text-xs text-[var(--semi-color-text-2)] max-w-32 truncate'>
            {record.signup_entry_host}
          </span>
        </Tooltip>
      )}
    </Space>
  );
};

/**
 * Render operations column
 */
const renderOperations = (
  text,
  record,
  {
    setEditingUser,
    setShowEditUser,
    showPromoteModal,
    showDemoteModal,
    showEnableDisableModal,
    showDeleteModal,
    showResetPasskeyModal,
    showResetTwoFAModal,
    showUserSubscriptionsModal,
    showUserBeefTVTeamModal,
    showAffiliateWithdrawalModal,
    showNewUserQuotaGrantModal,
    showGrantRechargeDiscount,
    dedicatedBeefTV = false,
    t,
  },
) => {
  if (record.DeletedAt !== null) {
    return <></>;
  }

  const moreMenu = [
    {
      node: 'item',
      name: record.status === 1 ? t('禁用') : t('启用'),
      onClick: () =>
        showEnableDisableModal(
          record,
          record.status === 1 ? 'disable' : 'enable',
        ),
    },
    {
      node: 'item',
      name: t('提升'),
      onClick: () => showPromoteModal(record),
    },
    {
      node: 'item',
      name: t('降级'),
      onClick: () => showDemoteModal(record),
    },
    { node: 'divider' },
    {
      node: 'item',
      name: t('订阅管理'),
      onClick: () => showUserSubscriptionsModal(record),
    },
    {
      node: 'item',
      name: t('BeefTV 团队与会员'),
      onClick: () => showUserBeefTVTeamModal?.(record),
    },
    {
      node: 'item',
      name: t('提现'),
      onClick: () => showAffiliateWithdrawalModal(record),
    },
    {
      node: 'item',
      name: t('新用户送额度'),
      onClick: () => showNewUserQuotaGrantModal(record),
    },
    ...(!dedicatedBeefTV
      ? [
          {
            node: 'item',
            name: t('海外测试额度'),
            onClick: () =>
              showNewUserQuotaGrantModal({ ...record, testerEnrollment: true }),
          },
          {
            node: 'item',
            name: t('发放永久 8 折'),
            onClick: () => showGrantRechargeDiscount?.(record),
          },
        ]
      : []),
    {
      node: 'divider',
    },
    {
      node: 'item',
      name: t('重置 Passkey'),
      onClick: () => showResetPasskeyModal(record),
    },
    {
      node: 'item',
      name: t('重置 2FA'),
      onClick: () => showResetTwoFAModal(record),
    },
    {
      node: 'divider',
    },
    {
      node: 'item',
      name: t('注销'),
      type: 'danger',
      onClick: () => showDeleteModal(record),
    },
  ];

  return (
    <Space>
      <Button
        type='tertiary'
        size='small'
        onClick={() => {
          setEditingUser(record);
          setShowEditUser(true);
        }}
      >
        {t('详情')}
      </Button>
      <Dropdown menu={moreMenu} trigger='click' clickToHide position='bottomRight'>
        <Button
          type='tertiary'
          size='small'
          icon={<IconMore />}
          aria-label={t('更多操作')}
        />
      </Dropdown>
    </Space>
  );
};

/**
 * Get users table column definitions
 */
export const getUsersColumns = ({
  t,
  setEditingUser,
  setShowEditUser,
  showPromoteModal,
  showDemoteModal,
  showEnableDisableModal,
  showDeleteModal,
  showResetPasskeyModal,
  showResetTwoFAModal,
  showUserSubscriptionsModal,
  showUserBeefTVTeamModal,
  showAffiliateWithdrawalModal,
  showNewUserQuotaGrantModal,
  showGrantRechargeDiscount,
  discountByUserId = {},
  market = USER_MARKETS.all,
  dedicatedBeefTV = false,
  isMobile = false,
}) => {
  const visibleWallets = visibleUserWalletMarkets(market, dedicatedBeefTV);
  const walletColumns = [];
  if (visibleWallets.includes(USER_MARKETS.domestic)) {
    walletColumns.push({
      title: t('国内钱包'),
      key: 'domestic_wallet',
      width: 145,
      render: (text, record) => renderWallet(record, USER_MARKETS.domestic, t),
    });
  }
  if (visibleWallets.includes(USER_MARKETS.enterprise)) {
    walletColumns.push({
      title: dedicatedBeefTV ? t('钱包余额（CNY）') : t('BeefTV 钱包'),
      key: 'enterprise_wallet',
      width: 220,
      render: (text, record) =>
        renderWallet(record, USER_MARKETS.enterprise, t),
    });
  }
  if (visibleWallets.includes(USER_MARKETS.global)) {
    walletColumns.push({
      title: t('海外钱包'),
      key: 'global_wallet',
      width: 145,
      render: (text, record) => renderWallet(record, USER_MARKETS.global, t),
    });
  }
  const operateColumn = {
    title: '',
    dataIndex: 'operate',
    width: 100,
    render: (text, record) =>
      renderOperations(text, record, {
        setEditingUser,
        setShowEditUser,
        showPromoteModal,
        showDemoteModal,
        showEnableDisableModal,
        showDeleteModal,
        showResetPasskeyModal,
        showResetTwoFAModal,
        showUserSubscriptionsModal,
        showUserBeefTVTeamModal,
        showAffiliateWithdrawalModal,
        showNewUserQuotaGrantModal,
        showGrantRechargeDiscount,
        dedicatedBeefTV,
        t,
      }),
  };
  if (isMobile) {
    return [
      {
        title: t('用户'),
        key: 'mobile_user',
        render: (text, record) => (
          <div className='min-w-0 w-full'>
            <div className='font-medium text-[var(--semi-color-text-0)]'>
              {renderUsername(
                record.username,
                record,
                t,
                discountByUserId,
                dedicatedBeefTV,
              )}
            </div>
            <div className='mt-1'>
              <UserEmail email={record.email} t={t} />
            </div>
            <div className='mt-1 text-xs text-[var(--semi-color-text-2)]'>
              {t('ID')} {record.id}
            </div>
            {!dedicatedBeefTV && (
              <div className='mt-1'>{renderMarketIdentity(record, t)}</div>
            )}
          </div>
        ),
      },
      ...walletColumns,
      operateColumn,
    ];
  }
  return [
    {
      title: t('用户'),
      key: 'user',
      width: 230,
      render: (text, record) => (
        <div className='min-w-0'>
          <div className='font-medium text-[var(--semi-color-text-0)]'>
            {renderUsername(
              record.username,
              record,
              t,
              discountByUserId,
              dedicatedBeefTV,
            )}
          </div>
          <div className='mt-1'>
            <UserEmail email={record.email} t={t} />
          </div>
          <div className='mt-1 text-xs tabular-nums text-[var(--semi-color-text-2)]'>
            {t('ID')} {record.id}
          </div>
        </div>
      ),
    },
    ...(!dedicatedBeefTV
      ? [
          {
            title: t('市场身份'),
            key: 'market_identity',
            width: 135,
            render: (text, record) => renderMarketIdentity(record, t),
          },
        ]
      : []),
    ...walletColumns,
    operateColumn,
  ];
};
