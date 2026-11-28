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

import React, { useEffect, useState } from 'react';
import {
  Avatar,
  Button,
  Card,
  Input,
  Switch,
  Typography,
} from '@douyinfe/semi-ui';
import { Bell, Mail } from 'lucide-react';

export const PRESET_AMOUNTS = [10, 20, 50, 100];

export const quotaToCurrencyAmount = (quota, quotaPerUnit = 500000) => {
  const unit = Number(quotaPerUnit) > 0 ? Number(quotaPerUnit) : 500000;
  const raw = Number(quota) / unit;
  if (!Number.isFinite(raw) || raw <= 0) {
    return '';
  }
  return Number(raw.toFixed(4)).toString();
};

export const currencyAmountToQuota = (amount, quotaPerUnit = 500000) => {
  const unit = Number(quotaPerUnit) > 0 ? Number(quotaPerUnit) : 500000;
  const parsed = Number(amount);
  if (!Number.isFinite(parsed) || parsed <= 0) {
    return 0;
  }
  return Math.round(parsed * unit);
};

const BalanceAlertCard = ({
  t = (key) => key,
  userEmail = '',
  currencySymbol = '¥',
  quotaPerUnit = 500000,
  defaultThresholdQuota = 10000000,
  warningDisabled = false,
  warningThreshold = 10000000,
  onToggleDisabled,
  onThresholdQuotaChange,
  onSave,
  onBindEmail,
  saving = false,
}) => {
  const effectiveDefaultQuota =
    Number(defaultThresholdQuota) > 0
      ? Number(defaultThresholdQuota)
      : 10000000;
  const effectiveQuota =
    Number(warningThreshold) > 0
      ? Number(warningThreshold)
      : effectiveDefaultQuota;

  const [amountInput, setAmountInput] = useState(() =>
    quotaToCurrencyAmount(effectiveQuota, quotaPerUnit),
  );
  const [validationError, setValidationError] = useState('');

  useEffect(() => {
    setAmountInput((prev) =>
      currencyAmountToQuota(prev, quotaPerUnit) === effectiveQuota
        ? prev
        : quotaToCurrencyAmount(effectiveQuota, quotaPerUnit),
    );
  }, [effectiveQuota, quotaPerUnit]);

  const handleAmountChange = (val) => {
    setAmountInput(val);
    setValidationError('');
    const nextQuota = currencyAmountToQuota(val, quotaPerUnit);
    if (nextQuota > 0) {
      onThresholdQuotaChange?.(nextQuota);
    }
  };

  const handlePresetClick = (presetAmount) => {
    const nextQuota = currencyAmountToQuota(presetAmount, quotaPerUnit);
    setAmountInput(String(presetAmount));
    setValidationError('');
    if (nextQuota > 0) {
      onThresholdQuotaChange?.(nextQuota);
    }
  };

  const handleSaveClick = () => {
    const parsedQuota = currencyAmountToQuota(amountInput, quotaPerUnit);
    if (!warningDisabled && parsedQuota <= 0) {
      setValidationError(t('提醒金额必须大于 0'));
      return;
    }
    setValidationError('');
    const targetQuota =
      parsedQuota > 0 ? parsedQuota : effectiveQuota || effectiveDefaultQuota;
    onSave?.({
      quota_warning_disabled: Boolean(warningDisabled),
      quota_warning_threshold: targetQuota,
    });
  };

  const activePreset = Number(amountInput);
  const trimmedEmail = String(userEmail || '').trim();

  return (
    <Card className='!rounded-2xl balance-alert-card'>
      <div className='flex items-center mb-4'>
        <Avatar size='small' color='orange' className='mr-3 shadow-md'>
          <Bell size={16} />
        </Avatar>
        <div>
          <Typography.Text className='text-lg font-medium'>
            {t('余额预警')}
          </Typography.Text>
          <div className='text-xs text-gray-600'>
            {t('当账户余额低于设定金额时，自动发送提醒邮件至注册邮箱')}
          </div>
        </div>
      </div>

      <div className='flex flex-col gap-4'>
        <div className='flex items-center justify-between gap-4 flex-wrap'>
          <div>
            <div className='text-sm font-medium'>{t('开启余额邮件提醒')}</div>
          </div>
          <Switch
            checked={!warningDisabled}
            aria-label={t('开启余额邮件提醒')}
            onChange={(checked) => {
              setValidationError('');
              onToggleDisabled?.(!checked);
            }}
          />
        </div>

        <div className='flex items-center justify-between gap-4 flex-wrap'>
          <div className='flex items-center gap-2 min-w-0'>
            <Mail size={16} className='flex-shrink-0 text-gray-500' />
            <div className='min-w-0'>
              <div className='text-sm font-medium'>{t('接收邮箱')}</div>
              <div
                className='text-sm text-gray-500'
                style={{ overflowWrap: 'anywhere' }}
              >
                {trimmedEmail || t('尚未绑定邮箱，绑定后自动发送提醒')}
              </div>
            </div>
          </div>
          {!trimmedEmail && onBindEmail && (
            <Button
              type='primary'
              theme='outline'
              size='small'
              onClick={onBindEmail}
            >
              {t('去绑定')}
            </Button>
          )}
        </div>

        {!warningDisabled && (
          <div className='flex flex-col gap-2'>
            <div className='text-sm font-medium'>{t('提醒金额阈值')}</div>
            <div className='flex items-center gap-2 flex-wrap'>
              <Input
                type='number'
                min='0.01'
                step='any'
                prefix={currencySymbol}
                value={amountInput}
                placeholder={t('请输入提醒金额')}
                aria-label={t('提醒金额阈值')}
                onChange={handleAmountChange}
                style={{ width: '100%', maxWidth: '220px' }}
              />
              <div className='flex items-center gap-2 flex-wrap'>
                {PRESET_AMOUNTS.map((preset) => {
                  const selected =
                    Number.isFinite(activePreset) && activePreset === preset;
                  return (
                    <Button
                      key={preset}
                      size='small'
                      type={selected ? 'primary' : 'tertiary'}
                      theme={selected ? 'light' : 'borderless'}
                      aria-pressed={selected}
                      onClick={() => handlePresetClick(preset)}
                    >
                      {`${currencySymbol}${preset}`}
                    </Button>
                  );
                })}
              </div>
            </div>
            {validationError && (
              <div role='alert' className='text-xs text-red-500'>
                {validationError}
              </div>
            )}
          </div>
        )}

        <div className='flex justify-end pt-2'>
          <Button type='primary' loading={saving} onClick={handleSaveClick}>
            {t('保存设置')}
          </Button>
        </div>
      </div>
    </Card>
  );
};

export default BalanceAlertCard;
