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
import { Radio, RadioGroup, Space, Tag, Typography } from '@douyinfe/semi-ui';
import { IconUserAdd } from '@douyinfe/semi-icons';
import { getMarketMoneyConfig, USER_MARKETS } from './user-market';
import CompactModeToggle from '../../common/ui/CompactModeToggle';

const { Text } = Typography;

const UsersDescription = ({
  compactMode,
  setCompactMode,
  market,
  changeMarket,
  dedicatedBeefTV = false,
  loading,
  t,
}) => {
  return (
    <div className='flex flex-col gap-3 w-full'>
      <div className='flex flex-col md:flex-row justify-between items-start md:items-center gap-2 w-full'>
        <div className='flex items-center gap-2'>
          <IconUserAdd style={{ color: 'var(--semi-color-primary)' }} />
          <div>
            <div className='flex items-center gap-2'>
              <Text strong>{t('用户管理')}</Text>
              {dedicatedBeefTV && (
                <Tag color='violet' shape='circle' size='small'>
                  BeefTV · {getMarketMoneyConfig(USER_MARKETS.enterprise).currency}
                </Tag>
              )}
            </div>
            <div className='text-xs text-[var(--semi-color-text-2)] mt-0.5'>
              {dedicatedBeefTV
                ? t('管理 BeefTV 账号、人民币钱包余额与调用权限')
                : t('共享账号，各站资金、Key 和调用事实分开管理')}
            </div>
          </div>
        </div>
        <CompactModeToggle
          compactMode={compactMode}
          setCompactMode={setCompactMode}
          t={t}
        />
      </div>
      {!dedicatedBeefTV && (
        <div className='flex flex-col sm:flex-row sm:items-center justify-between gap-2'>
          <RadioGroup
            type='button'
            value={market}
            disabled={loading}
            onChange={(event) => changeMarket(event.target.value)}
            aria-label={t('用户市场视图')}
          >
            <Radio value='all'>{t('全部')}</Radio>
            <Radio value='domestic'>{t('国内')}</Radio>
            <Radio value='global'>{t('海外')}</Radio>
            <Radio value='enterprise'>BeefTV</Radio>
          </RadioGroup>
          <Space spacing='tight' wrap>
            {(market === 'all' || market === 'enterprise') && (
              <Tag color='violet' shape='circle'>
                {t('BeefTV 钱包')} ·{' '}
                {getMarketMoneyConfig(USER_MARKETS.enterprise).currency}
              </Tag>
            )}
            {(market === 'all' || market === 'domestic') && (
              <Tag color='amber' shape='circle'>
                {t('国内钱包')} ·{' '}
                {getMarketMoneyConfig(USER_MARKETS.domestic).currency}
              </Tag>
            )}
            {(market === 'all' || market === 'global') && (
              <Tag color='blue' shape='circle'>
                {t('海外钱包')} ·{' '}
                {getMarketMoneyConfig(USER_MARKETS.global).currency}
              </Tag>
            )}
          </Space>
        </div>
      )}
    </div>
  );
};

export default UsersDescription;
