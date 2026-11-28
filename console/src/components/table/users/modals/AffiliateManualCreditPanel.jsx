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

import React, { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Button,
  Col,
  Input,
  InputNumber,
  Modal,
  Row,
  Space,
  Spin,
  Tag,
  TextArea,
  Typography,
} from '@douyinfe/semi-ui';
import {
  IconAlertTriangle,
  IconCoinMoneyStroked,
  IconPlusCircle,
} from '@douyinfe/semi-icons';
import {
  API,
  getCurrencyConfig,
  getQuotaPerUnit,
  isRoot,
  renderQuota,
  showError,
  showSuccess,
} from '../../../../helpers';
import { displayAmountToQuota } from '../../../../helpers/quota';

const { Text } = Typography;

const createIdempotencyKey = () => {
  if (globalThis.crypto?.randomUUID) {
    return globalThis.crypto.randomUUID();
  }
  return `aff-credit-${Date.now()}-${Math.random().toString(36).slice(2, 14)}`;
};

const formatCreditTime = (timestamp) => {
  const value = Number(timestamp || 0);
  return value > 0 ? new Date(value * 1000).toLocaleString() : '-';
};

const AffiliateManualCreditPanel = ({
  userId,
  username,
  affQuota,
  affHistoryQuota,
  onBalancesChange,
  onRefresh,
}) => {
  const { t } = useTranslation();
  const [credits, setCredits] = useState([]);
  const [creditsLoading, setCreditsLoading] = useState(false);
  const [creditModalOpen, setCreditModalOpen] = useState(false);
  const [creditAmount, setCreditAmount] = useState('');
  const [creditReason, setCreditReason] = useState('');
  const [creditIdempotencyKey, setCreditIdempotencyKey] = useState('');
  const [creditLoading, setCreditLoading] = useState(false);
  const [reverseCredit, setReverseCredit] = useState(null);
  const [reverseReason, setReverseReason] = useState('');
  const [reverseLoading, setReverseLoading] = useState(false);

  const currency = getCurrencyConfig();
  const rawQuotaPerUnit = Number(getQuotaPerUnit());
  const quotaUnitReady =
    Number.isFinite(rawQuotaPerUnit) && rawQuotaPerUnit > 0;
  const amountPrecision = currency.type === 'TOKENS' ? 0 : 2;
  const minimumAmount = currency.type === 'TOKENS' ? 1 : 0.01;
  const creditQuota = useMemo(() => {
    const amount = Number(creditAmount);
    if (!quotaUnitReady || !Number.isFinite(amount) || amount <= 0) {
      return 0;
    }
    return displayAmountToQuota(amount);
  }, [creditAmount, quotaUnitReady]);
  const normalizedReason = creditReason.trim();
  const creditReady =
    creditQuota > 0 &&
    normalizedReason.length > 0 &&
    normalizedReason.length <= 255 &&
    creditIdempotencyKey.length >= 16;

  const loadCredits = async () => {
    if (!userId) return;
    setCreditsLoading(true);
    try {
      const res = await API.get(`/api/user/${userId}/aff_credits?p=1&size=5`, {
        skipErrorHandler: true,
      });
      const { success, message, data } = res.data;
      if (success) {
        setCredits(Array.isArray(data?.items) ? data.items : []);
      } else {
        showError(message || t('加载人工补记记录失败'));
      }
    } catch (error) {
      showError(error.response?.data?.message || t('加载人工补记记录失败'));
    } finally {
      setCreditsLoading(false);
    }
  };

  useEffect(() => {
    setCredits([]);
    loadCredits();
  }, [userId]);

  const applyBalances = (data) => {
    const nextAffQuota = Number(data?.aff_quota);
    const nextAffHistoryQuota = Number(data?.aff_history_quota);
    if (Number.isFinite(nextAffQuota) && Number.isFinite(nextAffHistoryQuota)) {
      onBalancesChange?.({
        aff_quota: nextAffQuota,
        aff_history_quota: nextAffHistoryQuota,
      });
    }
  };

  const openCreditModal = () => {
    setCreditAmount('');
    setCreditReason('');
    setCreditIdempotencyKey(createIdempotencyKey());
    setCreditModalOpen(true);
  };

  const performCredit = async () => {
    setCreditLoading(true);
    try {
      const res = await API.post(
        `/api/user/${userId}/aff_credits`,
        {
          quota: creditQuota,
          reason: normalizedReason,
          idempotency_key: creditIdempotencyKey,
        },
        { skipErrorHandler: true },
      );
      const { success, message, data } = res.data;
      if (!success) {
        showError(message || t('人工补记返佣失败'));
        return;
      }
      applyBalances(data);
      await loadCredits();
      onRefresh?.();
      setCreditModalOpen(false);
      if (data?.credit?.status === 'granted') {
        showSuccess(
          data?.replayed
            ? t('该笔返佣已补记，无需重复操作')
            : t('返佣补记成功'),
        );
      } else {
        showError(t('该补记流水已撤销，如需重新补记请创建新流水'));
      }
    } catch (error) {
      showError(error.response?.data?.message || t('人工补记返佣失败'));
    } finally {
      setCreditLoading(false);
    }
  };

  const confirmCredit = () => {
    if (!creditReady || creditLoading) {
      return;
    }
    Modal.confirm({
      title: t('确认人工补记返佣'),
      centered: true,
      okText: t('确认补记'),
      content: (
        <div className='space-y-2'>
          <Text className='block'>
            {t('目标用户')}：{username || '-'} (#{userId})
          </Text>
          <Text className='block'>
            {t('本次补记')}：{renderQuota(creditQuota)}
          </Text>
          <Text type='secondary' className='block'>
            {t('原始额度')}：{creditQuota.toLocaleString()}
          </Text>
          <Text className='block'>
            {t('补记后待使用返佣')}：
            {renderQuota(Number(affQuota || 0) + creditQuota)}
          </Text>
          <Text className='block'>
            {t('补记后累计返佣')}：
            {renderQuota(Number(affHistoryQuota || 0) + creditQuota)}
          </Text>
          <Text type='secondary' className='block'>
            {t('补记原因')}：{normalizedReason}
          </Text>
        </div>
      ),
      onOk: performCredit,
    });
  };

  const openReverseModal = (credit) => {
    setReverseCredit(credit);
    setReverseReason('');
  };

  const performReverse = async () => {
    const reason = reverseReason.trim();
    if (!reverseCredit?.id || !reason || reverseLoading) {
      return;
    }
    setReverseLoading(true);
    try {
      const res = await API.post(
        `/api/user/${userId}/aff_credits/${reverseCredit.id}/reverse`,
        { reason },
        { skipErrorHandler: true },
      );
      const { success, message, data } = res.data;
      if (!success) {
        showError(message || t('撤销返佣补记失败'));
        return;
      }
      applyBalances(data);
      await loadCredits();
      onRefresh?.();
      setReverseCredit(null);
      showSuccess(data?.replayed ? t('该笔补记已撤销') : t('返佣补记已撤销'));
    } catch (error) {
      showError(error.response?.data?.message || t('撤销返佣补记失败'));
    } finally {
      setReverseLoading(false);
    }
  };

  return (
    <>
      <div
        className='mt-4 pt-3'
        style={{ borderTop: '1px solid var(--semi-color-border)' }}
      >
        <div className='flex flex-wrap items-center justify-between gap-3 mb-3'>
          <div>
            <Text strong>{t('返佣余额')}</Text>
            <Text type='secondary' size='small' className='block mt-1'>
              {t('只补国内邀请收益')}
            </Text>
          </div>
          <Button
            theme='solid'
            icon={<IconPlusCircle />}
            onClick={openCreditModal}
          >
            {t('人工补记返佣')}
          </Button>
        </div>

        <Row gutter={[12, 12]}>
          <Col xs={24} sm={12}>
            <div
              className='px-3 py-2 rounded-lg'
              style={{ background: 'var(--semi-color-fill-0)' }}
            >
              <Text type='secondary' size='small' className='block'>
                {t('待使用返佣')}
              </Text>
              <Text
                strong
                className='block mt-1'
                style={{ fontVariantNumeric: 'tabular-nums' }}
              >
                {renderQuota(Number(affQuota || 0))}
              </Text>
            </div>
          </Col>
          <Col xs={24} sm={12}>
            <div
              className='px-3 py-2 rounded-lg'
              style={{ background: 'var(--semi-color-fill-0)' }}
            >
              <Text type='secondary' size='small' className='block'>
                {t('累计返佣')}
              </Text>
              <Text
                strong
                className='block mt-1'
                style={{ fontVariantNumeric: 'tabular-nums' }}
              >
                {renderQuota(Number(affHistoryQuota || 0))}
              </Text>
            </div>
          </Col>
        </Row>

        <div className='mt-4'>
          <Text strong size='small'>
            {t('最近人工补记')}
          </Text>
          {creditsLoading ? (
            <div className='flex items-center py-4'>
              <Spin size='small' />
              <Text type='secondary' size='small' className='ml-2'>
                {t('加载中')}
              </Text>
            </div>
          ) : credits.length === 0 ? (
            <Text type='secondary' size='small' className='block py-3'>
              {t('暂无人工补记记录')}
            </Text>
          ) : (
            <div className='mt-1'>
              {credits.map((credit, index) => (
                <div
                  key={credit.id}
                  className='flex flex-wrap items-center justify-between gap-2 py-2'
                  style={
                    index < credits.length - 1
                      ? { borderBottom: '1px solid var(--semi-color-border)' }
                      : undefined
                  }
                >
                  <div className='min-w-0'>
                    <Space spacing={6} wrap>
                      <Text
                        strong
                        style={{ fontVariantNumeric: 'tabular-nums' }}
                      >
                        {renderQuota(Number(credit.amount || 0))}
                      </Text>
                      <Tag
                        color={credit.status === 'reversed' ? 'grey' : 'green'}
                        shape='circle'
                        size='small'
                      >
                        {credit.status === 'reversed'
                          ? t('已撤销')
                          : t('已补记')}
                      </Tag>
                      <Text type='tertiary' size='small'>
                        #{credit.id}
                      </Text>
                    </Space>
                    <Text type='secondary' size='small' className='block mt-1'>
                      {credit.reason}
                    </Text>
                    <Text type='tertiary' size='small' className='block mt-1'>
                      {formatCreditTime(credit.created_at)}
                    </Text>
                  </div>
                  {isRoot() && credit.status === 'granted' && (
                    <Button
                      type='danger'
                      theme='borderless'
                      size='small'
                      onClick={() => openReverseModal(credit)}
                    >
                      {t('撤销')}
                    </Button>
                  )}
                </div>
              ))}
            </div>
          )}
        </div>
      </div>

      <Modal
        centered
        visible={creditModalOpen}
        title={
          <div className='flex items-center'>
            <IconCoinMoneyStroked className='mr-2' />
            {t('人工补记返佣')}
          </div>
        }
        okText={t('核对并补记')}
        onOk={confirmCredit}
        onCancel={() => {
          if (!creditLoading) {
            setCreditModalOpen(false);
          }
        }}
        confirmLoading={creditLoading}
        maskClosable={false}
        okButtonProps={{ disabled: !creditReady || creditLoading }}
      >
        <div className='space-y-4'>
          <div>
            <Text strong className='block mb-2'>
              {t('目标用户')}
            </Text>
            <Input value={`${username || '-'} (#${userId})`} disabled />
          </div>
          <div>
            <Text strong className='block mb-2'>
              {t('补记金额')}
            </Text>
            <InputNumber
              prefix={currency.symbol}
              min={minimumAmount}
              precision={amountPrecision}
              step={minimumAmount}
              value={creditAmount}
              onChange={(value) =>
                setCreditAmount(
                  value === null || value === undefined ? '' : value,
                )
              }
              placeholder={t('请输入补记金额')}
              style={{ width: '100%' }}
              showClear
            />
            <Text type='secondary' size='small' className='block mt-2'>
              {quotaUnitReady
                ? t('预计补记：{{amount}}（原始额度 {{quota}}）', {
                    amount: renderQuota(creditQuota),
                    quota: creditQuota.toLocaleString(),
                  })
                : t('额度换算配置异常，请刷新页面后重试')}
            </Text>
          </div>
          <div>
            <Text strong className='block mb-2'>
              {t('补记原因')}
            </Text>
            <TextArea
              value={creditReason}
              onChange={setCreditReason}
              placeholder={t('必填，例如线下订单号或转账说明，仅管理员可见')}
              maxCount={255}
              autosize={{ minRows: 3, maxRows: 5 }}
              showClear
            />
          </div>
          <div
            className='px-3 py-2 rounded-lg'
            style={{ background: 'var(--semi-color-warning-light-default)' }}
          >
            <Text size='small'>
              {t('提交后会同时增加待使用返佣和累计返佣，并写入人工补记流水。')}
            </Text>
          </div>
        </div>
      </Modal>

      <Modal
        centered
        visible={Boolean(reverseCredit)}
        title={
          <div className='flex items-center'>
            <IconAlertTriangle className='mr-2' />
            {t('撤销返佣补记')}
          </div>
        }
        okType='danger'
        okText={t('确认撤销')}
        onOk={performReverse}
        onCancel={() => {
          if (!reverseLoading) {
            setReverseCredit(null);
          }
        }}
        confirmLoading={reverseLoading}
        maskClosable={false}
        okButtonProps={{
          disabled: !reverseReason.trim() || reverseLoading,
        }}
      >
        <div className='space-y-4'>
          <div>
            <Text strong className='block mb-2'>
              {t('待撤销流水')}
            </Text>
            <Input
              value={
                reverseCredit
                  ? `#${reverseCredit.id} · ${renderQuota(
                      Number(reverseCredit.amount || 0),
                    )}`
                  : '-'
              }
              disabled
            />
          </div>
          <Text type='danger' className='block'>
            {t(
              '仅当待使用返佣和累计返佣都足够时才能整笔撤销，不会从用户普通余额中追扣。',
            )}
          </Text>
          <div>
            <Text strong className='block mb-2'>
              {t('撤销原因')}
            </Text>
            <TextArea
              value={reverseReason}
              onChange={setReverseReason}
              placeholder={t('必填，例如补错用户或金额录入错误，仅管理员可见')}
              maxCount={255}
              autosize={{ minRows: 3, maxRows: 5 }}
              showClear
            />
          </div>
        </div>
      </Modal>
    </>
  );
};

export default AffiliateManualCreditPanel;
