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

import { TrialEnableModal } from '../../../../pages/GlobalConsole/GlobalTrialAdmin';
import React, { useContext, useEffect, useMemo, useState } from 'react';
import {
  Input,
  InputNumber,
  Modal,
  Radio,
  RadioGroup,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import { Gift } from 'lucide-react';
import {
  API,
  getQuotaPerUnit,
  showError,
  showSuccess,
} from '../../../../helpers';
import { StatusContext } from '../../../../context/Status';
import { isDedicatedBeefTVMode } from '../../../../helpers/site-brand';
import {
  defaultUserActionMarket,
  formatMarketQuota,
  getMarketMoneyConfig,
  marketAmountToQuota,
  USER_MARKETS,
} from '../user-market';

const DEFAULT_GRANT_AMOUNT = 5;

const NewUserQuotaGrantModal = ({
  visible,
  onCancel,
  user,
  dedicatedBeefTV: dedicatedBeefTVProp,
  t,
  onSuccess,
}) => {
  const [statusState] = useContext(StatusContext);
  const dedicatedBeefTV =
    dedicatedBeefTVProp ?? isDedicatedBeefTVMode(statusState?.status);
  const [amount, setAmount] = useState(DEFAULT_GRANT_AMOUNT);
  const [quotaPerUnit, setQuotaPerUnit] = useState(0);
  const [loading, setLoading] = useState(false);
  const [market, setMarket] = useState(() =>
    defaultUserActionMarket(user, dedicatedBeefTV),
  );
  const targetMarket = dedicatedBeefTV ? USER_MARKETS.enterprise : market;
  const quotaUnitReady = Number.isFinite(quotaPerUnit) && quotaPerUnit > 0;

  const grantQuota = useMemo(() => {
    const marketAmount = Number(amount) || 0;
    if (!quotaUnitReady || marketAmount <= 0) {
      return 0;
    }
    return marketAmountToQuota(marketAmount, targetMarket);
  }, [amount, targetMarket, quotaPerUnit, quotaUnitReady]);

  useEffect(() => {
    if (visible) {
      const unit = Number(getQuotaPerUnit());
      setQuotaPerUnit(Number.isFinite(unit) && unit > 0 ? unit : 0);
      setAmount(DEFAULT_GRANT_AMOUNT);
      setMarket(defaultUserActionMarket(user, dedicatedBeefTV));
      setLoading(false);
    }
  }, [visible, user?.id, dedicatedBeefTV]);

  const handleSubmit = async () => {
    if (loading || !user?.id) {
      return;
    }
    const marketAmount = Number(amount) || 0;
    if (marketAmount <= 0) {
      showError(t('发放金额必须大于 0'));
      return;
    }

    setLoading(true);
    try {
      const res = await API.post('/api/user/manage', {
        id: user.id,
        action: 'grant_new_user_quota',
        value: grantQuota,
        market: targetMarket,
      });
      const { success, message } = res.data;
      if (success) {
        showSuccess(message || t('已发放新用户体验额度，用户会收到通知'));
        onSuccess?.();
        onCancel?.();
      } else {
        showError(message || t('操作失败，请重试'));
      }
    } catch (error) {
      showError(error.response?.data?.message || t('操作失败，请重试'));
    } finally {
      setLoading(false);
    }
  };

  if (!dedicatedBeefTV && user?.testerEnrollment)
    return (
      <TrialEnableModal
        visible={visible}
        onCancel={onCancel}
        user={user}
        onSuccess={onSuccess}
      />
    );

  return (
    <Modal
      title={
        <div className='flex items-center'>
          <Gift className='mr-2' size={18} />
          {t('发放新用户体验额度')}
        </div>
      }
      visible={visible}
      onCancel={onCancel}
      onOk={handleSubmit}
      confirmLoading={loading}
      okText={t('确认发放')}
      okButtonProps={{
        disabled: loading || Number(amount || 0) <= 0,
      }}
      maskClosable={false}
      centered
    >
      <div className='space-y-4'>
        {dedicatedBeefTV ? (
          <div
            className='flex items-center justify-between rounded-lg px-3 py-2'
            style={{ background: 'var(--semi-color-fill-0)' }}
          >
            <Typography.Text strong>{t('目标钱包')}</Typography.Text>
            <Tag color='violet' shape='circle'>
              {t('BeefTV 钱包')} ·{' '}
              {getMarketMoneyConfig(USER_MARKETS.enterprise).currency}
            </Tag>
          </div>
        ) : (
          <div>
            <Typography.Text strong className='block mb-2'>
              {t('目标钱包')}
            </Typography.Text>
            <RadioGroup
              type='button'
              value={targetMarket}
              onChange={(event) => setMarket(event.target.value)}
              style={{ width: '100%' }}
            >
              <Radio value={USER_MARKETS.domestic}>
                {t('国内钱包')} ·{' '}
                {getMarketMoneyConfig(USER_MARKETS.domestic).currency}
              </Radio>
              <Radio value={USER_MARKETS.global}>
                {t('海外钱包')} ·{' '}
                {getMarketMoneyConfig(USER_MARKETS.global).currency}
              </Radio>
              <Radio value={USER_MARKETS.enterprise}>
                {t('BeefTV 钱包')} ·{' '}
                {getMarketMoneyConfig(USER_MARKETS.enterprise).currency}
              </Radio>
            </RadioGroup>
          </div>
        )}
        <div>
          <Typography.Text strong className='block mb-2'>
            {t('目标用户')}
          </Typography.Text>
          <Input
            value={user?.username ? `${user.username} (#${user.id})` : '-'}
            disabled
            className='!rounded-lg'
          />
        </div>
        <div>
          <Typography.Text strong className='block mb-2'>
            {t('发放金额')}
          </Typography.Text>
          <InputNumber
            min={0.01}
            precision={2}
            step={1}
            value={amount}
            prefix={getMarketMoneyConfig(targetMarket).symbol}
            onChange={(value) => {
              if (value === null || value === undefined || value === '') {
                setAmount(null);
                return;
              }
              const num = Number(value);
              if (Number.isFinite(num)) {
                setAmount(num);
              }
            }}
            placeholder={t('请输入发放金额')}
            className='w-full !rounded-lg'
          />
          <Typography.Text type='tertiary' className='block mt-2 text-xs'>
            {quotaUnitReady
              ? t('预计到账额度：{{v}}', {
                  v: formatMarketQuota(grantQuota, targetMarket),
                })
              : t('额度换算配置异常，请刷新页面后重试')}
          </Typography.Text>
          <Typography.Text type='tertiary' className='block mt-1 text-xs'>
            {t('通知标题：新用户体验额度已到账')}
          </Typography.Text>
        </div>
      </div>
    </Modal>
  );
};

export default NewUserQuotaGrantModal;
