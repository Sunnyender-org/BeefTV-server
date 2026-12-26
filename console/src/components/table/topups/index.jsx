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

import React, { useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Badge,
  Button,
  Empty,
  Input,
  Modal,
  Select,
  Space,
  Tag,
  Toast,
  Typography,
} from '@douyinfe/semi-ui';
import {
  IllustrationNoResult,
  IllustrationNoResultDark,
} from '@douyinfe/semi-illustrations';
import { IconSearch } from '@douyinfe/semi-icons';
import { Coins, Receipt, RefreshCw } from 'lucide-react';
import CardPro from '../../common/ui/CardPro';
import CardTable from '../../common/ui/CardTable';
import CompactModeToggle from '../../common/ui/CompactModeToggle';
import UserInfoModal from '../usage-logs/modals/UserInfoModal';
import { StatusContext } from '../../../context/Status';
import {
  API,
  getQuotaPerUnit,
  renderQuotaForGroup,
  showError,
  timestamp2string,
} from '../../../helpers';
import { createCardProPagination } from '../../../helpers/utils';
import { useIsMobile } from '../../../hooks/common/useIsMobile';
import { useTableCompactMode } from '../../../hooks/common/useTableCompactMode';
import {
  formatTopupCreditAmount,
  formatTopupPaymentAmount,
} from '../../topup/topupHistoryFormat';

const { Text } = Typography;

const STATUS_CONFIG = {
  success: { type: 'success', key: '成功' },
  pending: { type: 'warning', key: '待支付' },
  failed: { type: 'danger', key: '失败' },
  expired: { type: 'danger', key: '已过期' },
};

const PAYMENT_METHOD_MAP = {
  stripe: 'Stripe',
  creem: 'Creem',
  waffo: 'Waffo',
  alipay: '支付宝',
  alipay_direct: '支付宝',
  wxpay: '微信',
  wechat_native: '微信支付',
  infini: 'Infini',
  paypal: 'PayPal',
  anyway: 'Anyway',
};

const getUsdExchangeRate = (statusObj) => {
  const fromContext = Number(statusObj?.usd_exchange_rate);
  if (Number.isFinite(fromContext) && fromContext > 0) return fromContext;
  try {
    const status = JSON.parse(localStorage.getItem('status') || '{}');
    const rate = Number(status?.usd_exchange_rate);
    return Number.isFinite(rate) && rate > 0 ? rate : 1;
  } catch {
    return 1;
  }
};

const isBeefTVMembershipOrder = (record) =>
  record?.product_type === 'beeftv_membership';

const canAdminCompleteTopup = (record) =>
  record?.status === 'pending' &&
  !isBeefTVMembershipOrder(record) &&
  record?.product_type !== 'global_credit' &&
  record?.product_key !== 'enterprise-card-credit';

const canAdminReconcileAnyway = (record) =>
  record?.status === 'pending' &&
  record?.payment_method === 'anyway' &&
  record?.product_key === 'enterprise-card-credit';

const isSubscriptionTopup = (record) => {
  const tradeNo = String(record?.trade_no || '').toLowerCase();
  return Number(record?.amount || 0) === 0 && tradeNo.startsWith('sub');
};

const canRecordRefundFact = (record) =>
  record?.status === 'success' &&
  ((record.product_type === 'enterprise_credit' &&
    ['alipay', 'wxpay'].includes(record.payment_method)) ||
    (record.product_type === 'global_credit' &&
      record.payment_method === 'anyway'));

const createRefundFactKey = () => {
  if (globalThis.crypto?.randomUUID) {
    return globalThis.crypto.randomUUID();
  }
  return `aff-refund-${Date.now()}-${Math.random().toString(36).slice(2, 14)}`;
};

const AdminTopUpsTable = () => {
  const { t } = useTranslation();
  const isMobile = useIsMobile();
  const [statusState] = useContext(StatusContext);
  const [compactMode, setCompactMode] = useTableCompactMode('admin-topups');
  const statusObj = statusState?.status;
  const quotaPerUnit = useMemo(() => {
    const fromContext = Number(statusObj?.quota_per_unit);
    return Number.isFinite(fromContext) && fromContext > 0
      ? fromContext
      : getQuotaPerUnit();
  }, [statusObj?.quota_per_unit]);
  const usdExchangeRate = useMemo(
    () => getUsdExchangeRate(statusObj),
    [statusObj?.usd_exchange_rate],
  );

  const [loading, setLoading] = useState(false);
  const [topups, setTopups] = useState([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);
  const [keywordInput, setKeywordInput] = useState('');
  const [appliedKeyword, setAppliedKeyword] = useState('');
  const [market, setMarket] = useState('');
  const [orderType, setOrderType] = useState('all');

  const [showUserInfo, setShowUserInfoModal] = useState(false);
  const [userInfoData, setUserInfoData] = useState(null);

  const [refundFactRecord, setRefundFactRecord] = useState(null);
  const [refundAmount, setRefundAmount] = useState('');
  const [refundReason, setRefundReason] = useState('');
  const [refundSubmitting, setRefundSubmitting] = useState(false);
  const [refundFactKey, setRefundFactKey] = useState('');
  const [reconcilingTradeNo, setReconcilingTradeNo] = useState('');

  const requestSeqRef = useRef(0);

  const loadTopups = useCallback(
    async (nextPage, nextPageSize, nextKeyword, nextMarket, nextOrderType = 'all') => {
      const seq = ++requestSeqRef.current;
      setLoading(true);
      try {
        const params = new URLSearchParams({
          p: String(nextPage),
          page_size: String(nextPageSize),
          market: nextMarket || '',
          order_type: nextOrderType || 'all',
        });
        const trimmed = String(nextKeyword || '').trim();
        if (trimmed) {
          params.set('keyword', trimmed);
        }
        const res = await API.get(`/api/user/topup?${params.toString()}`, {
          skipErrorHandler: true,
        });
        if (seq !== requestSeqRef.current) return;
        const { success, message, data } = res.data || {};
        if (success) {
          setTopups(Array.isArray(data?.items) ? data.items : []);
          setTotal(Number(data?.total || 0));
        } else {
          Toast.error({ content: message || t('加载失败') });
        }
      } catch {
        if (seq !== requestSeqRef.current) return;
        Toast.error({ content: t('加载账单失败') });
      } finally {
        if (seq === requestSeqRef.current) {
          setLoading(false);
        }
      }
    },
    [t],
  );

  useEffect(() => {
    loadTopups(page, pageSize, appliedKeyword, market, orderType);
  }, [loadTopups, page, pageSize, appliedKeyword, market, orderType]);

  const showUserInfoFunc = useCallback(
    async (userId, marketScope) => {
      if (!userId) return;
      try {
        const res = await API.get(`/api/user/${userId}`, {
          skipErrorHandler: true,
        });
        const { success, message, data } = res.data || {};
        if (success && data) {
          setUserInfoData(marketScope ? { ...data, market: marketScope } : data);
          setShowUserInfoModal(true);
        } else {
          showError(message || t('获取用户信息失败'));
        }
      } catch (error) {
        showError(error?.message || t('获取用户信息失败'));
      }
    },
    [t],
  );

  const handleAdminComplete = useCallback(
    async (tradeNo) => {
      try {
        const res = await API.post(
          '/api/user/topup/complete',
          { trade_no: tradeNo },
          { skipErrorHandler: true },
        );
        const { success, message } = res.data || {};
        if (success) {
          Toast.success({ content: t('补单成功') });
          await loadTopups(page, pageSize, appliedKeyword, market, orderType);
        } else {
          Toast.error({ content: message || t('补单失败') });
        }
      } catch (e) {
        Toast.error({
          content: e?.response?.data?.message || t('补单失败'),
        });
      }
    },
    [appliedKeyword, loadTopups, market, orderType, page, pageSize, t],
  );

  const handleAdminReconcileAnyway = useCallback(
    async (tradeNo) => {
      if (!tradeNo || reconcilingTradeNo) return;
      setReconcilingTradeNo(tradeNo);
      try {
        const res = await API.post(
          '/api/user/topup/reconcile-anyway',
          { trade_no: tradeNo },
          { skipErrorHandler: true },
        );
        const { success, message, data } = res.data || {};
        if (!success) {
          Toast.error({ content: message || t('查单失败') });
          return;
        }
        if (data?.status === 'success') {
          Toast.success({ content: data?.credited ? t('已核验并入账') : t('订单已到账') });
        } else if (data?.status === 'expired' || data?.status === 'failed') {
          Toast.warning({ content: t('订单已过期或未支付') });
        } else {
          Toast.info({ content: data?.message || t('订单仍在等待支付确认') });
        }
        await loadTopups(page, pageSize, appliedKeyword, market, orderType);
      } catch (e) {
        Toast.error({
          content: e?.response?.data?.message || t('查单失败'),
        });
      } finally {
        setReconcilingTradeNo('');
      }
    },
    [appliedKeyword, loadTopups, market, orderType, page, pageSize, reconcilingTradeNo, t],
  );

  const confirmAdminComplete = useCallback(
    (tradeNo) => {
      Modal.confirm({
        title: t('确认补单'),
        content: t('是否将该订单标记为成功并为用户入账？'),
        onOk: () => handleAdminComplete(tradeNo),
      });
    },
    [handleAdminComplete, t],
  );

  const handleRecordRefundFact = async () => {
    if (!refundFactRecord?.trade_no || refundSubmitting) {
      return;
    }
    const amount = Number(refundAmount);
    const reason = String(refundReason || '').trim();
    if (!Number.isFinite(amount) || amount <= 0) {
      Toast.error({ content: t('请填写退款金额') });
      return;
    }
    if (!reason) {
      Toast.error({ content: t('请填写退款原因') });
      return;
    }
    setRefundSubmitting(true);
    try {
      const res = await API.post(
        `/api/user/topup/${encodeURIComponent(refundFactRecord.trade_no)}/refund_fact`,
        {
          refund_amount: amount,
          reason,
          idempotency_key: refundFactKey || createRefundFactKey(),
        },
        { skipErrorHandler: true },
      );
      const { success, message } = res.data || {};
      if (success) {
        Toast.success({ content: t('已登记退款') });
        setRefundFactRecord(null);
        setRefundAmount('');
        setRefundReason('');
        await loadTopups(page, pageSize, appliedKeyword, market, orderType);
      } else {
        Toast.error({ content: message || t('登记退款失败') });
      }
    } catch (e) {
      Toast.error({
        content: e?.response?.data?.message || t('登记退款失败'),
      });
    } finally {
      setRefundSubmitting(false);
    }
  };

  const handleSearchSubmit = (e) => {
    e?.preventDefault?.();
    const next = keywordInput.trim();
    if (next === appliedKeyword && page === 1) {
      loadTopups(1, pageSize, next, market, orderType);
      return;
    }
    setAppliedKeyword(next);
    setPage(1);
  };

  const handleReset = () => {
    const unchanged =
      keywordInput === '' &&
      appliedKeyword === '' &&
      market === '' &&
      orderType === 'all' &&
      page === 1;
    setKeywordInput('');
    setAppliedKeyword('');
    setMarket('');
    setOrderType('all');
    setPage(1);
    if (unchanged) {
      loadTopups(1, pageSize, '', '', 'all');
    }
  };

  const columns = useMemo(
    () => [
      {
        title: t('市场'),
        key: 'market',
        width: 72,
        render: (_, record) => {
          const isEnterprise =
            record.product_type === 'enterprise_credit' ||
            isBeefTVMembershipOrder(record);
          return (
            <Tag
              color={
                isEnterprise
                  ? 'violet'
                  : record.product_type === 'global_credit'
                    ? 'blue'
                    : 'grey'
              }
            >
              {isEnterprise
                ? t('企业')
                : record.product_type === 'global_credit'
                  ? t('海外')
                  : t('国内')}
            </Tag>
          );
        },
      },
      {
        title: t('用户'),
        key: 'user',
        width: 196,
        render: (_, record) => {
          const userId = record.user_id;
          if (!userId) return <Text type='tertiary'>-</Text>;
          const marketScope =
            record.product_type === 'enterprise_credit' ||
            isBeefTVMembershipOrder(record)
              ? 'enterprise'
              : record.product_type === 'global_credit'
                ? 'global'
                : 'domestic';
          const primaryLabel =
            String(record.username || '').trim() ||
            String(record.email || '').trim() ||
            `#${userId}`;
          const secondaryEmail =
            record.username && record.email ? record.email : '';
          return (
            <div className='flex flex-col items-start gap-0.5'>
              <Tag
                color='cyan'
                style={{ cursor: 'pointer' }}
                onClick={() => showUserInfoFunc(userId, marketScope)}
              >
                {primaryLabel}
                {primaryLabel !== `#${userId}` ? ` (#${userId})` : ''}
              </Tag>
              {secondaryEmail ? (
                <Text size='small' type='tertiary'>
                  {secondaryEmail}
                </Text>
              ) : null}
            </div>
          );
        },
      },
      {
        title: t('订单号'),
        dataIndex: 'trade_no',
        key: 'trade_no',
        width: 248,
        render: (text) =>
          text ? (
            <span className='whitespace-nowrap'>
              <Text copyable>{text}</Text>
            </span>
          ) : (
            '-'
          ),
      },
      {
        title: t('支付方式'),
        dataIndex: 'payment_method',
        key: 'payment_method',
        width: 100,
        render: (pm) => {
          const displayName = PAYMENT_METHOD_MAP[pm];
          return (
            <Text className='whitespace-nowrap'>
              {displayName ? t(displayName) : pm || '-'}
            </Text>
          );
        },
      },
      {
        title: t('订单内容'),
        dataIndex: 'amount',
        key: 'amount',
        width: 236,
        render: (amount, record) => {
          if (isBeefTVMembershipOrder(record)) {
            return (
              <div className='flex flex-col items-start gap-1'>
                <Tag color='blue' shape='circle' size='small'>
                  {t('会员与云空间')}
                </Tag>
                <Text size='small'>
                  {record.product_name || record.product_key || t('BeefTV 会员')}
                </Text>
              </div>
            );
          }
          if (isSubscriptionTopup(record)) {
            return (
              <Tag color='purple' shape='circle' size='small'>
                {record.product_name || t('订阅套餐')}
              </Tag>
            );
          }
          const bonusQuota = Number(record.bonus_quota || 0);
          const marketScope =
            record.product_type === 'enterprise_credit'
              ? 'enterprise'
              : record.product_type === 'global_credit'
                ? 'global'
                : 'domestic';
          return (
            <div className='flex flex-col gap-0.5 whitespace-nowrap'>
              <span className='flex items-center gap-1'>
                <Coins size={15} />
                <Text>
                  {record.credit_currency && record.status === 'pending'
                    ? `${t('预计到账')} `
                    : ''}
                  {record.credit_currency ? `${record.credit_currency} ` : ''}
                  {formatTopupCreditAmount(amount, record, quotaPerUnit)}
                </Text>
              </span>
              {bonusQuota > 0 ? (
                <Text size='small' type='success'>
                  {t('赠额')}: +{renderQuotaForGroup(bonusQuota, marketScope)}
                </Text>
              ) : null}
            </div>
          );
        },
      },
      {
        title: t('支付金额'),
        dataIndex: 'money',
        key: 'money',
        width: 104,
        render: (money, record) => (
          <Text type='danger' className='whitespace-nowrap'>
            {formatTopupPaymentAmount(money, record, usdExchangeRate)}
          </Text>
        ),
      },
      {
        title: t('状态'),
        dataIndex: 'status',
        key: 'status',
        width: 88,
        render: (status) => {
          const config = STATUS_CONFIG[status] || {
            type: 'primary',
            key: status || '-',
          };
          return (
            <span className='flex items-center gap-2 whitespace-nowrap'>
              <Badge dot type={config.type} />
              <span>{t(config.key)}</span>
            </span>
          );
        },
      },
      {
        title: t('创建时间'),
        dataIndex: 'create_time',
        key: 'create_time',
        width: 162,
        render: (time) => (
          <span className='whitespace-nowrap'>
            {time ? timestamp2string(time) : '-'}
          </span>
        ),
      },
      {
        title: t('完成时间'),
        dataIndex: 'complete_time',
        key: 'complete_time',
        width: 162,
        render: (time) => (
          <span className='whitespace-nowrap'>
            {time > 0 ? timestamp2string(time) : '-'}
          </span>
        ),
      },
      {
        title: t('操作'),
        key: 'action',
        width: 88,
        render: (_, record) => {
          const actions = [];
          if (canAdminCompleteTopup(record)) {
            actions.push(
              <Button
                key='complete'
                type='tertiary'
                theme='outline'
                size='small'
                onClick={() => confirmAdminComplete(record.trade_no)}
              >
                {t('补单')}
              </Button>,
            );
          }
          if (canAdminReconcileAnyway(record)) {
            actions.push(
              <Button
                key='reconcile-anyway'
                type='tertiary'
                theme='outline'
                size='small'
                loading={reconcilingTradeNo === record.trade_no}
                disabled={Boolean(reconcilingTradeNo) && reconcilingTradeNo !== record.trade_no}
                onClick={() => handleAdminReconcileAnyway(record.trade_no)}
              >
                {t('核验查单')}
              </Button>,
            );
          }
          if (canRecordRefundFact(record)) {
            actions.push(
              <Button
                key='refund-fact'
                type='tertiary'
                theme='outline'
                size='small'
                onClick={() => {
                  setRefundFactRecord(record);
                  setRefundAmount('');
                  setRefundReason('');
                  setRefundFactKey(createRefundFactKey());
                }}
              >
                {t('记录已退款')}
              </Button>,
            );
          }
          return actions.length > 0 ? (
            <div className='flex items-center gap-2 whitespace-nowrap'>
              {actions}
            </div>
          ) : (
            <Text type='tertiary'>-</Text>
          );
        },
      },
    ],
    [confirmAdminComplete, handleAdminReconcileAnyway, quotaPerUnit, reconcilingTradeNo, showUserInfoFunc, t, usdExchangeRate],
  );

  const statsArea = (
    <div className='flex flex-col md:flex-row justify-between items-start md:items-center gap-2 w-full'>
      <Space>
        <div className='flex items-center gap-2'>
          <Receipt size={16} />
          <Text strong>{t('支付订单')}</Text>
        </div>
        <Tag color='blue' className='!rounded-lg'>
          {t('共 {{total}} 条记录', { total })}
        </Tag>
      </Space>
      <Space>
        <Button
          type='tertiary'
          size='small'
          icon={<RefreshCw size={14} />}
          loading={loading}
          onClick={() =>
            loadTopups(page, pageSize, appliedKeyword, market, orderType)
          }
        >
          {t('刷新')}
        </Button>
        <CompactModeToggle
          compactMode={compactMode}
          setCompactMode={setCompactMode}
          t={t}
        />
      </Space>
    </div>
  );

  const searchArea = (
    <form
      onSubmit={handleSearchSubmit}
      className='flex flex-col sm:flex-row flex-wrap items-stretch sm:items-center gap-2 w-full'
    >
      <Select
        aria-label={t('市场')}
        value={market}
        size='small'
        style={{ minWidth: 120 }}
        onChange={(value) => {
          setMarket(value);
          setPage(1);
        }}
        optionList={[
          { value: '', label: t('全部市场') },
          { value: 'enterprise', label: t('企业') },
          { value: 'domestic', label: t('国内') },
          { value: 'global', label: t('海外') },
        ]}
      />
      <Select
        aria-label={t('订单类型')}
        value={orderType}
        size='small'
        style={{ minWidth: 132 }}
        onChange={(value) => {
          setOrderType(value);
          setPage(1);
        }}
        optionList={[
          { value: 'all', label: t('全部类型') },
          { value: 'topup', label: t('算力充值') },
          { value: 'membership', label: t('会员与云空间') },
        ]}
      />
      <Input
        prefix={<IconSearch />}
        placeholder={t('搜索订单号、用户名、邮箱、团队或方案')}
        value={keywordInput}
        size='small'
        style={{ minWidth: 260, flex: '1 1 260px', maxWidth: 420 }}
        onChange={(value) => {
          setKeywordInput(value);
          if (value === '' && appliedKeyword !== '') {
            setAppliedKeyword('');
            setPage(1);
          }
        }}
        showClear
      />
      <div className='flex gap-2 justify-end'>
        <Button
          type='tertiary'
          htmlType='submit'
          loading={loading}
          size='small'
        >
          {t('查询')}
        </Button>
        <Button type='tertiary' size='small' onClick={handleReset}>
          {t('重置')}
        </Button>
      </div>
    </form>
  );

  return (
    <>
      <UserInfoModal
        showUserInfo={showUserInfo}
        setShowUserInfoModal={setShowUserInfoModal}
        userInfoData={userInfoData}
        t={t}
      />

      <Modal
        title={t('记录已退款')}
        visible={Boolean(refundFactRecord)}
        onCancel={() => {
          if (refundSubmitting) return;
          setRefundFactRecord(null);
          setRefundAmount('');
          setRefundReason('');
        }}
        onOk={handleRecordRefundFact}
        confirmLoading={refundSubmitting}
        okText={t('确认登记')}
        cancelText={t('取消')}
        maskClosable={!refundSubmitting}
        centered
      >
        <div className='space-y-4 px-1 py-1'>
          <Text className='block'>
            {t(
              '只登记已经完成的退款，不会向支付渠道发起退款，也不会动用户余额。',
            )}
          </Text>
          <div>
            <Text strong className='block mb-2'>
              {t('退款金额')}
              {refundFactRecord?.product_type === 'global_credit'
                ? ' ($)'
                : ' (¥)'}
            </Text>
            <Input
              value={refundAmount}
              onChange={setRefundAmount}
              placeholder={t('累计退款金额')}
            />
          </div>
          <div>
            <Text strong className='block mb-2'>
              {t('退款原因')}
            </Text>
            <Input
              value={refundReason}
              onChange={setRefundReason}
              placeholder={t('退款原因')}
            />
          </div>
        </div>
      </Modal>

      <CardPro
        type='type2'
        statsArea={statsArea}
        searchArea={searchArea}
        paginationArea={createCardProPagination({
          currentPage: page,
          pageSize,
          total,
          onPageChange: (nextPage) => setPage(nextPage),
          onPageSizeChange: (nextSize) => {
            setPageSize(nextSize);
            setPage(1);
          },
          isMobile,
          t,
        })}
        t={t}
      >
        <CardTable
          columns={columns}
          dataSource={topups}
          loading={loading}
          scroll={{ x: 'max-content' }}
          rowKey={(record) =>
            record?.order_key ||
            record?.trade_no ||
            `${record?.order_source || record?.product_type || 'topup'}-${record?.id}`
          }
          pagination={false}
          hidePagination={true}
          compactMode={compactMode}
          size='small'
          empty={
            <Empty
              image={
                <IllustrationNoResult style={{ width: 150, height: 150 }} />
              }
              darkModeImage={
                <IllustrationNoResultDark style={{ width: 150, height: 150 }} />
              }
              description={t('暂无支付订单')}
              style={{ padding: 30 }}
            />
          }
        />
      </CardPro>
    </>
  );
};

export default AdminTopUpsTable;
