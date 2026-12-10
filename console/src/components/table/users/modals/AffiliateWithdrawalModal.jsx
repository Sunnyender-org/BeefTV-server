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

import React, { useContext, useEffect, useMemo, useState } from 'react';
import {
  Input,
  InputNumber,
  Modal,
  Select,
  Tag,
  TextArea,
  Typography,
} from '@douyinfe/semi-ui';
import { Banknote } from 'lucide-react';
import {
  API,
  getQuotaPerUnit,
  renderQuota,
  showError,
  showSuccess,
} from '../../../../helpers';
import { StatusContext } from '../../../../context/Status';
import { isDedicatedBeefTVMode } from '../../../../helpers/site-brand';
import {
  USER_MARKETS,
  defaultWalletAdjustMarket,
  formatMarketQuota,
} from '../user-market';

const AffiliateWithdrawalModal = ({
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
  const [amount, setAmount] = useState(1);
  const [remark, setRemark] = useState('');
  const [market, setMarket] = useState(() =>
    defaultWalletAdjustMarket(dedicatedBeefTV),
  );
  const targetMarket = dedicatedBeefTV ? USER_MARKETS.enterprise : market;
  const [balances, setBalances] = useState(null);
  const [balancesLoading, setBalancesLoading] = useState(false);
  const [balanceError, setBalanceError] = useState('');
  const symbol = targetMarket === USER_MARKETS.global ? '$' : '¥';
  const displayQuota = (quota) =>
    targetMarket === USER_MARKETS.domestic
      ? renderQuota(quota)
      : formatMarketQuota(quota, targetMarket);
  const [quotaPerUnit, setQuotaPerUnit] = useState(0);
  const [loading, setLoading] = useState(false);
  const [idempotencyKey, setIdempotencyKey] = useState('');
  const availableQuota =
    balances?.[targetMarket]?.aff_quota ??
    (targetMarket === USER_MARKETS.domestic ? user?.aff_quota : 0) ??
    0;
  const quotaUnitReady = Number.isFinite(quotaPerUnit) && quotaPerUnit > 0;
  const availableUsd = useMemo(
    () => (quotaUnitReady ? availableQuota / quotaPerUnit : 0),
    [availableQuota, quotaPerUnit, quotaUnitReady],
  );
  const withdrawalQuota = useMemo(() => {
    const usd = Number(amount) || 0;
    if (!quotaUnitReady || usd <= 0) {
      return 0;
    }
    return Math.floor(usd * quotaPerUnit);
  }, [amount, quotaPerUnit, quotaUnitReady]);

  useEffect(() => {
    let active = true;
    if (visible) {
      const unit = Number(getQuotaPerUnit());
      setQuotaPerUnit(Number.isFinite(unit) && unit > 0 ? unit : 0);
      setAmount(1);
      setRemark('');
      setMarket(defaultWalletAdjustMarket(dedicatedBeefTV));
      setLoading(false);
      setBalances(null);
      setBalanceError('');
      setBalancesLoading(Boolean(user?.id));
      setIdempotencyKey(
        globalThis.crypto?.randomUUID?.() ||
          `aff-withdraw-${Date.now()}-${Math.random().toString(36).slice(2, 14)}`,
      );
      if (user?.id) {
        API.get(`/api/user/${user.id}`)
          .then((res) => {
            if (!active) return;
            if (!res.data?.success || !res.data.data?.affiliate_balances) {
              throw new Error(t('返佣余额加载失败，请关闭后重试'));
            }
            setBalances(res.data.data.affiliate_balances);
          })
          .catch(() => {
            if (active) setBalanceError(t('返佣余额加载失败，请关闭后重试'));
          })
          .finally(() => {
            if (active) setBalancesLoading(false);
          });
      }
    }
    return () => {
      active = false;
    };
  }, [visible, user?.id, dedicatedBeefTV]);

  const handleSubmit = async () => {
    if (loading || balancesLoading || balanceError || !balances) {
      return;
    }
    if (!user?.id) {
      return;
    }
    if (!quotaUnitReady) {
      showError(t('额度换算配置异常，请刷新页面后重试'));
      return;
    }
    const usd = Number(amount) || 0;
    if (usd < 1) {
      showError(
        targetMarket === USER_MARKETS.global
          ? t('提现金额最低为 $1')
          : t('提现金额最低为 ¥1'),
      );
      return;
    }
    if (usd > availableUsd) {
      showError(
        t('提现金额超过可用额度 {{v}}', {
          v: `${symbol}${availableUsd.toFixed(2)}`,
        }),
      );
      return;
    }

    const quota = withdrawalQuota;
    setLoading(true);
    try {
      const res = await API.post(`/api/user/${user.id}/aff_withdraw`, {
        quota,
        remark,
        market: targetMarket,
        idempotency_key: idempotencyKey,
      });
      const { success, message } = res.data;
      if (success) {
        showSuccess(message || t('已记录提现'));
        onSuccess?.();
        onCancel?.();
      } else {
        showError(message || t('操作失败，请重试'));
      }
    } catch (error) {
      showError(t('操作失败，请重试'));
    } finally {
      setLoading(false);
    }
  };

  return (
    <Modal
      title={
        <div className='flex items-center'>
          <Banknote className='mr-2' size={18} />
          {t('邀请收益提现')}
        </div>
      }
      visible={visible}
      onCancel={onCancel}
      onOk={handleSubmit}
      confirmLoading={loading}
      okButtonProps={{
        disabled:
          loading ||
          balancesLoading ||
          !!balanceError ||
          !balances ||
          !quotaUnitReady ||
          withdrawalQuota <= 0,
      }}
      maskClosable={false}
      centered
    >
      <div className='space-y-4'>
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
        {dedicatedBeefTV ? (
          <div
            className='flex items-center justify-between rounded-lg px-3 py-2'
            style={{ background: 'var(--semi-color-fill-0)' }}
          >
            <Typography.Text strong>{t('结算钱包')}</Typography.Text>
            <Tag color='violet' shape='circle'>
              BeefTV · CNY
            </Tag>
          </div>
        ) : (
          <div>
            <Typography.Text strong className='block mb-2'>
              {t('结算站点')}
            </Typography.Text>
            <Select
              value={targetMarket}
              onChange={setMarket}
              className='w-full'
              optionList={[
                { value: USER_MARKETS.domestic, label: t('国内') },
                { value: USER_MARKETS.global, label: t('海外') },
                { value: USER_MARKETS.enterprise, label: 'BeefTV' },
              ]}
            />
          </div>
        )}
        <div>
          <Typography.Text strong className='block mb-2'>
            {t('可结算邀请收益')}
          </Typography.Text>
          <Input
            value={
              balancesLoading
                ? t('加载中...')
                : balanceError
                  ? t('加载失败')
                  : displayQuota(availableQuota)
            }
            disabled
            className='!rounded-lg'
          />
        </div>
        {balanceError ? (
          <Typography.Text type='danger' role='alert'>
            {balanceError}
          </Typography.Text>
        ) : null}
        <div>
          <Typography.Text strong className='block mb-2'>
            {t('提现金额')} · {t('最低 {{v}}', { v: `${symbol}1` })}
          </Typography.Text>
          <InputNumber
            min={1}
            step={0.01}
            value={amount}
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
            prefix={symbol}
            className='w-full !rounded-lg'
            placeholder={t('请输入提现金额')}
          />
          <Typography.Text type='tertiary' className='block mt-2 text-xs'>
            {t('可提现上限：{{v}}', {
              v: `${symbol}${availableUsd.toFixed(2)}`,
            })}
          </Typography.Text>
          <Typography.Text type='tertiary' className='block mt-1 text-xs'>
            {quotaUnitReady
              ? t('实际扣减额度：{{v}}', { v: displayQuota(withdrawalQuota) })
              : t('额度换算配置异常，请刷新页面后重试')}
          </Typography.Text>
        </div>
        <div>
          <Typography.Text strong className='block mb-2'>
            {t('线下结算备注（可选）')}
          </Typography.Text>
          <TextArea
            value={remark}
            maxCount={255}
            autosize
            rows={2}
            onChange={setRemark}
            placeholder={t('例如：6 月代理结算')}
          />
        </div>
      </div>
    </Modal>
  );
};

export default AffiliateWithdrawalModal;
