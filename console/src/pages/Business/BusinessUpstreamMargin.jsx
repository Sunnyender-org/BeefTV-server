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

import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import {
  Banner,
  Button,
  Card,
  Empty,
  Input,
  Radio,
  RadioGroup,
  Select,
  Space,
  Spin,
  Table,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import {
  AlertTriangle,
  ExternalLink,
  Layers,
  RefreshCw,
  Search,
  Server,
  TrendingUp,
  Wallet,
} from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { API } from '../../helpers';
import { BUSINESS_TIMEZONE } from './business-view-model';
import {
  buildUpstreamMonthOptions,
  currentUpstreamMonth,
  defaultContractProviderForUpstream,
  defaultUpstreamReviewMonth,
  deriveContractProviders,
  filterUpstreamContracts,
  filterUpstreamModels,
  formatCNY,
  formatDiscountFactor,
  formatMarginRate,
  formatUSD,
  isUpstreamAnomalyRow,
  previousUpstreamMonth,
  providerDisplayLabel,
  upstreamStatusMeta,
} from './business-upstream-margin';

const { Text, Title } = Typography;

function formatCount(value) {
  return Number(value || 0).toLocaleString('zh-CN');
}

function formatUpdatedAt(unixSeconds) {
  if (!unixSeconds) return '';
  const date = new Date(Number(unixSeconds) * 1000);
  if (Number.isNaN(date.getTime())) return '';
  return date.toLocaleString('zh-CN', {
    hour12: false,
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  });
}

function marginToneClass(rate, profit) {
  if (profit < 0 || (rate !== null && rate !== undefined && rate < 0)) {
    return 'text-rose-600 dark:text-rose-400';
  }
  if (rate !== null && rate !== undefined && rate < 0.15) {
    return 'text-amber-600 dark:text-amber-400';
  }
  return 'text-emerald-600 dark:text-emerald-400';
}

export default function BusinessUpstreamMargin({
  reloadToken = 0,
  onDataChange,
}) {
  const { t } = useTranslation();
  const [provider, setProvider] = useState('all');
  const [month, setMonth] = useState(() => defaultUpstreamReviewMonth());
  const [data, setData] = useState(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [errorMessage, setErrorMessage] = useState('');
  const [modelScope, setModelScope] = useState('all');
  const [modelSearch, setModelSearch] = useState('');
  const [contractProvider, setContractProvider] = useState('all');
  const [contractSearch, setContractSearch] = useState('');
  const requestIdRef = useRef(0);
  const reloadTokenRef = useRef(reloadToken);
  const loadedKeyRef = useRef('');

  const monthOptions = useMemo(() => buildUpstreamMonthOptions(new Date(), 8), []);
  const prevMonth = useMemo(() => previousUpstreamMonth(), []);
  const currMonth = useMemo(() => currentUpstreamMonth(), []);

  const fetchReport = useCallback(
    async ({ targetProvider = provider, targetMonth, forceRefresh = false } = {}) => {
      const reqId = requestIdRef.current + 1;
      requestIdRef.current = reqId;
      const cacheKey = `${targetProvider}|${targetMonth}`;
      if (loadedKeyRef.current !== cacheKey) {
        setLoading(true);
      }
      setRefreshing(true);
      setErrorMessage('');
      try {
        const res = await API.get('/api/business/upstream-margin', {
          params: {
            provider: targetProvider,
            month: targetMonth,
            tz: BUSINESS_TIMEZONE,
            ...(forceRefresh ? { refresh: '1' } : {}),
          },
        });
        if (reqId !== requestIdRef.current) return;
        if (res.data?.success) {
          const payload = res.data.data;
          if (
            (payload?.month && payload.month !== targetMonth) ||
            (payload?.provider && payload.provider !== targetProvider)
          ) {
            return;
          }
          loadedKeyRef.current = cacheKey;
          setData(payload);
          if (typeof onDataChange === 'function') {
            onDataChange(payload);
          }
        } else {
          const msg = res.data?.message || t('加载上游毛利数据失败');
          setErrorMessage(msg);
        }
      } catch (err) {
        if (reqId !== requestIdRef.current) return;
        const msg =
          err?.response?.data?.message ||
          err?.message ||
          t('加载上游毛利数据失败');
        setErrorMessage(msg);
      } finally {
        if (reqId === requestIdRef.current) {
          setLoading(false);
          setRefreshing(false);
        }
      }
    },
    [onDataChange, provider, t],
  );

  useEffect(() => {
    fetchReport({ targetProvider: provider, targetMonth: month, forceRefresh: false });
  }, [fetchReport, month, provider]);

  useEffect(() => {
    if (reloadToken !== reloadTokenRef.current) {
      reloadTokenRef.current = reloadToken;
      fetchReport({ targetProvider: provider, targetMonth: month, forceRefresh: true });
    }
  }, [fetchReport, month, provider, reloadToken]);

  const handleProviderChange = (nextProvider) => {
    if (nextProvider === provider) return;
    setLoading(true);
    setProvider(nextProvider);
    setModelScope('all');
    const available = deriveContractProviders(data?.contracts?.items || []);
    setContractProvider(defaultContractProviderForUpstream(nextProvider, available));
  };

  const handleMonthChange = (nextMonth) => {
    if (!nextMonth || nextMonth === month) return;
    setLoading(true);
    setMonth(nextMonth);
  };

  const activeData =
    data &&
    (!data.month || data.month === month) &&
    (!data.provider || data.provider === provider)
      ? data
      : null;

  const billStatus = activeData?.bill_status || {};
  const providerStatuses = activeData?.provider_statuses || [];
  const apiSummary = activeData?.api_summary || {};
  const productLines = activeData?.product_lines || [];
  const allModels = activeData?.models || [];
  const infra = activeData?.infrastructure || {};
  const totalBill = activeData?.total_bill || {};
  const contracts = activeData?.contracts || {};
  const notes = activeData?.notes || [];

  const providerBillAvailMap = useMemo(() => {
    const map = {};
    providerStatuses.forEach((ps) => {
      if (ps?.provider) {
        map[ps.provider] = Boolean(ps.bill_status?.available);
      }
    });
    return map;
  }, [providerStatuses]);

  const isRowBillAvailable = useCallback(
    (rowProvider) => {
      if (rowProvider && Object.prototype.hasOwnProperty.call(providerBillAvailMap, rowProvider)) {
        return providerBillAvailMap[rowProvider];
      }
      return Boolean(billStatus.available);
    },
    [billStatus.available, providerBillAvailMap],
  );

  const filteredModels = useMemo(
    () =>
      filterUpstreamModels(allModels, {
        scope: modelScope,
        search: modelSearch,
      }),
    [allModels, modelScope, modelSearch],
  );

  const contractProviders = useMemo(
    () => deriveContractProviders(contracts.items || []),
    [contracts.items],
  );

  const effectiveContractProvider = useMemo(() => {
    if (contractProvider === 'all') return 'all';
    if (contractProviders.includes(contractProvider)) return contractProvider;
    return defaultContractProviderForUpstream(provider, contractProviders);
  }, [contractProvider, contractProviders, provider]);

  const filteredContracts = useMemo(
    () =>
      filterUpstreamContracts(contracts.items || [], {
        provider: effectiveContractProvider,
        search: contractSearch,
      }),
    [contracts.items, effectiveContractProvider, contractSearch],
  );

  const apiHasRate =
    apiSummary.gross_margin_rate !== null &&
    apiSummary.gross_margin_rate !== undefined;
  const apiNoRevenueWithCost =
    !apiHasRate &&
    Number(apiSummary.net_cny || 0) <= 0 &&
    Number(apiSummary.real_cost_cny || 0) > 0;

  const hasContractSettlement = Number(apiSummary.contract_settled_count || 0) > 0;
  const hasContractAdj =
    hasContractSettlement &&
    Math.abs(Number(apiSummary.contract_adjustment_cny || 0)) >= 0.01;

  const costCardTitle =
    provider === 'tencent'
      ? t('腾讯云折后成本（不含券）')
      : provider === 'byteplus'
        ? hasContractSettlement
          ? t('BytePlus 合同结算成本（不含券）')
          : t('BytePlus 折后成本（不含券）')
        : hasContractSettlement
          ? t('上游结算总成本（不含券）')
          : t('上游折后总成本（不含券）');

  const costCardSub = billStatus.available
    ? [
        Number(apiSummary.real_cost_usd || 0) > 0
          ? `${provider === 'all' ? t('含 BytePlus') : t('原币')} ${formatUSD(apiSummary.real_cost_usd)}`
          : '',
        hasContractAdj
          ? `${t('API原折后')} ${formatCNY(apiSummary.billed_real_cost_cny)}（${t('人工复核待调账')} ${formatCNY(-Number(apiSummary.contract_adjustment_cny), { signed: true })}）`
          : '',
        `${t('刊例原价')} ${formatCNY(apiSummary.list_cost_cny)}`,
        `${t('实付')} ${formatCNY(apiSummary.cash_pay_cny)}`,
        `${t('券')} ${formatCNY(apiSummary.voucher_pay_cny)}`,
      ]
        .filter(Boolean)
        .join(' · ')
    : billStatus.error || t('尚未拉取到上游账单');

  const heroCards = [
    {
      title: t('按量 API 净消耗'),
      value: formatCNY(apiSummary.net_cny),
      sub: `${t('毛消耗')} ${formatCNY(apiSummary.gross_cny)} · ${t('退费')} ${formatCNY(apiSummary.refund_cny)} · ${formatCount(apiSummary.calls)} ${t('笔')}`,
      icon: <Wallet size={17} />,
      color: 'blue',
    },
    {
      title: costCardTitle,
      value: billStatus.available ? formatCNY(apiSummary.real_cost_cny) : '—',
      sub: costCardSub,
      icon: <Layers size={17} />,
      color: 'cyan',
    },
    {
      title: t('不含券毛利 / 毛利率'),
      value: billStatus.available
        ? formatCNY(apiSummary.gross_profit_cny, { signed: true })
        : '—',
      badge: billStatus.available
        ? apiHasRate
          ? formatMarginRate(apiSummary.gross_margin_rate)
          : apiNoRevenueWithCost
            ? t('无收入')
            : null
        : null,
      badgeColor: !apiHasRate
        ? 'grey'
        : Number(apiSummary.gross_profit_cny || 0) < 0
          ? 'red'
          : Number(apiSummary.gross_margin_rate) < 0.15
            ? 'amber'
            : 'green',
      valueClass: billStatus.available
        ? marginToneClass(
            apiSummary.gross_margin_rate,
            apiSummary.gross_profit_cny,
          )
        : '',
      sub:
        Number(apiSummary.billed_net_cny || 0) > 0 &&
        Math.abs(Number(apiSummary.billed_net_cny) - Number(apiSummary.net_cny || 0)) >= 0.01
          ? `${t('部分云商降级 · 仅计已出账净消耗')} ${formatCNY(apiSummary.billed_net_cny)}`
          : t('已拆分固定 GPU 租机、套餐包与服务器；未扣充值满赠'),
      icon: <TrendingUp size={17} />,
      color: 'green',
    },
    {
      title: t('待核对异常项'),
      value: billStatus.available ? formatCount(apiSummary.anomaly_count) : '—',
      sub: billStatus.available
        ? `${t('折扣偏差')} ${formatCount(apiSummary.discount_mismatch_count)} · ${t('负毛利')} ${formatCount(apiSummary.negative_margin_count)}`
        : t('账单就绪后自动核对折扣偏差与负毛利'),
      valueClass: !billStatus.available
        ? ''
        : Number(apiSummary.anomaly_count || 0) > 0
          ? 'text-rose-600 dark:text-rose-400'
          : 'text-emerald-600 dark:text-emerald-400',
      icon: <AlertTriangle size={17} />,
      color: !billStatus.available
        ? 'grey'
        : Number(apiSummary.anomaly_count || 0) > 0
          ? 'red'
          : 'green',
    },
  ];

  const modelColumns = [
    {
      title: t('模型 / 产品线'),
      dataIndex: 'label',
      width: 270,
      render: (_, row) => (
        <div className='inline-block w-[calc(100%-28px)] align-top'>
          <div className='flex flex-wrap items-center gap-1.5'>
            <span className='font-medium text-semi-color-text-0'>
              {row.label || row.key}
            </span>
            {provider === 'all' && row.provider && (
              <Tag
                size='small'
                color={row.provider === 'tencent' ? 'blue' : 'purple'}
              >
                {row.provider_name || providerDisplayLabel(row.provider)}
              </Tag>
            )}
            <Tag size='small' color='grey'>
              {row.product_line_name || row.product_line}
            </Tag>
          </div>
          <div className='mt-0.5 flex flex-wrap items-center gap-2 text-xs text-semi-color-text-2'>
            {row.upstream_code && (
              <span className='font-mono'>{row.upstream_code}</span>
            )}
            {row.calls > 0 && (
              <span className='tabular-nums'>
                {formatCount(row.calls)} {t('笔')}
              </span>
            )}
          </div>
          {row.contract_note && (
            <div className='mt-1 line-clamp-1 text-xs text-semi-color-text-2'>
              {row.contract_note}
            </div>
          )}
        </div>
      ),
    },
    {
      title: t('BeefTV 净消耗'),
      dataIndex: 'net_cny',
      align: 'right',
      width: 130,
      render: (value, row) => (
        <div className='tabular-nums'>
          <div className='font-medium'>{formatCNY(value)}</div>
          {Number(row.refund_cny || 0) > 0 && (
            <div className='text-xs text-semi-color-text-2'>
              {t('退')} {formatCNY(row.refund_cny)}
            </div>
          )}
        </div>
      ),
    },
    {
      title: t('上游结算成本'),
      dataIndex: 'real_cost_cny',
      align: 'right',
      width: 155,
      render: (value, row) => {
        const avail = isRowBillAvailable(row.provider);
        const isContract = row.settlement_mode === 'contract';
        const hasAdj =
          isContract &&
          Math.abs(Number(row.contract_adjustment_cny || 0)) >= 0.01;
        return (
          <div className='tabular-nums'>
            <div className='font-medium'>
              {avail ? formatCNY(value) : '—'}
            </div>
            {avail && Number(row.real_cost_usd || 0) > 0 && (
              <div className='text-xs text-semi-color-text-2'>
                {formatUSD(row.real_cost_usd)}
              </div>
            )}
            {avail && hasAdj ? (
              <div className='text-xs text-semi-color-text-2'>
                {t('API折后')} {formatCNY(row.billed_real_cost_cny)}
              </div>
            ) : (
              avail &&
              Math.abs(Number(row.list_cost_cny || 0) - Number(value || 0)) >= 0.01 && (
                <div className='text-xs text-semi-color-text-2'>
                  {t('原价')} {formatCNY(row.list_cost_cny)}
                </div>
              )
            )}
          </div>
        );
      },
    },
    {
      title: t('不含券毛利'),
      dataIndex: 'gross_profit_cny',
      align: 'right',
      width: 140,
      render: (value, row) => {
        if (!isRowBillAvailable(row.provider)) {
          return <Text type='tertiary'>—</Text>;
        }
        const rateLabel =
          row.gross_margin_rate !== null && row.gross_margin_rate !== undefined
            ? formatMarginRate(row.gross_margin_rate)
            : Number(row.net_cny || 0) <= 0 && Number(row.real_cost_cny || 0) > 0
              ? t('无收入')
              : '—';
        return (
          <div className={`tabular-nums ${marginToneClass(row.gross_margin_rate, value)}`}>
            <div className='font-semibold'>
              {formatCNY(value, { signed: true })}
            </div>
            <div className='text-xs'>{rateLabel}</div>
          </div>
        );
      },
    },
    {
      title: t('结算 / 合同折扣'),
      dataIndex: 'billed_discount',
      width: 175,
      render: (_, row) => {
        const avail = isRowBillAvailable(row.provider);
        if (row.settlement_mode === 'contract') {
          return (
            <div className='tabular-nums text-xs'>
              <div>
                <Text type='secondary'>{t('按合同')}：</Text>
                <span className='font-medium text-semi-color-primary'>
                  {formatDiscountFactor(row.contract_discount)}
                </span>
              </div>
              <div className='mt-0.5 text-semi-color-text-2'>
                {t('API实账')}：
                {avail ? formatDiscountFactor(row.billed_discount) : '—'}
              </div>
            </div>
          );
        }
        return (
          <div className='tabular-nums text-xs'>
            <div>
              <Text type='secondary'>{t('实收')}：</Text>
              <span className='font-medium'>
                {avail ? formatDiscountFactor(row.billed_discount) : '—'}
              </span>
            </div>
            <div className='mt-0.5'>
              <Text type='secondary'>{t('合同')}：</Text>
              <span
                className={
                  row.status === 'discount_mismatch'
                    ? 'font-semibold text-rose-600 dark:text-rose-400'
                    : 'font-medium'
                }
              >
                {formatDiscountFactor(row.contract_discount)}
              </span>
            </div>
          </div>
        );
      },
    },
    {
      title: t('并发上限'),
      dataIndex: 'concurrency_limit',
      width: 95,
      render: (v) =>
        v ? (
          <span className='tabular-nums text-xs'>{v}</span>
        ) : (
          <Text type='tertiary' size='small'>
            —
          </Text>
        ),
    },
    {
      title: t('核对状态'),
      dataIndex: 'status',
      width: 110,
      render: (status) => {
        const meta = upstreamStatusMeta(status);
        return (
          <Tag color={meta.color} size='small'>
            {t(meta.label)}
          </Tag>
        );
      },
    },
  ];

  const infraColumns = [
    {
      title: t('云产品'),
      dataIndex: 'business_code_name',
      render: (name, row) => (
        <div className='min-w-[120px]'>
          <div className='font-medium text-semi-color-text-0'>
            {name || row.business_code}
          </div>
          <div className='font-mono text-xs text-semi-color-text-2'>
            {row.business_code}
          </div>
        </div>
      ),
    },
    {
      title: t('原价'),
      dataIndex: 'list_cost_cny',
      align: 'right',
      render: (v) => <span className='tabular-nums text-xs'>{formatCNY(v)}</span>,
    },
    {
      title: t('折后账单'),
      dataIndex: 'real_cost_cny',
      align: 'right',
      render: (v, row) => (
        <div className='tabular-nums'>
          <div className='font-medium'>{formatCNY(v)}</div>
          {Number(row.real_cost_usd || 0) > 0 && (
            <div className='text-xs text-semi-color-text-2'>
              {formatUSD(row.real_cost_usd)}
            </div>
          )}
        </div>
      ),
    },
    {
      title: t('现金 / 券'),
      dataIndex: 'cash_pay_cny',
      align: 'right',
      render: (v, row) => (
        <div className='tabular-nums text-xs'>
          <div className='font-medium text-semi-color-text-0'>{formatCNY(v)}</div>
          {Number(row.voucher_pay_cny || 0) > 0 && (
            <div className='text-semi-color-text-2'>
              {t('券')} {formatCNY(row.voucher_pay_cny)}
            </div>
          )}
        </div>
      ),
    },
  ];

  const contractColumns = [
    {
      title: t('供应商 / 产品线'),
      dataIndex: 'provider',
      width: 120,
      render: (_, row) => (
        <div>
          <Tag
            size='small'
            color={row.provider === '腾讯云' ? 'blue' : 'purple'}
          >
            {row.provider || '—'}
          </Tag>
          {row.product_line && (
            <div className='mt-1 text-xs text-semi-color-text-2'>
              {row.product_line}
            </div>
          )}
        </div>
      ),
    },
    {
      title: t('模型 / 上游标识'),
      dataIndex: 'model_or_feature',
      width: 165,
      render: (v, row) => (
        <div className='min-w-0'>
          <div className='font-medium break-all'>{v || '—'}</div>
          {row.upstream_code && (
            <div className='font-mono text-xs break-all text-semi-color-text-2'>
              {row.upstream_code}
            </div>
          )}
        </div>
      ),
    },
    {
      title: t('合同折扣'),
      dataIndex: 'contract_discount',
      width: 105,
      render: (v) => (
        <span className='font-medium tabular-nums text-xs'>
          {formatDiscountFactor(v)}
        </span>
      ),
    },
    {
      title: t('采购价 / 合同价说明'),
      dataIndex: 'price_note',
      width: 260,
      render: (v) => (
        <span className='block whitespace-normal break-words text-xs leading-relaxed text-semi-color-text-1'>
          {v || '—'}
        </span>
      ),
    },
    {
      title: t('并发'),
      dataIndex: 'concurrency_limit',
      width: 72,
      render: (v) => <span className='tabular-nums text-xs'>{v || '—'}</span>,
    },
    {
      title: t('核对状态'),
      dataIndex: 'audit_status',
      width: 92,
      render: (v) => {
        if (!v) return <Text type='tertiary'>—</Text>;
        const color = v.includes('漏挂')
          ? 'red'
          : v.includes('已挂')
            ? 'green'
            : v.includes('待')
              ? 'amber'
              : 'grey';
        return (
          <Tag size='small' color={color}>
            {v}
          </Tag>
        );
      },
    },
    {
      title: t('对接 / 备注'),
      dataIndex: 'contact',
      width: 160,
      render: (v, row) => (
        <div className='whitespace-normal text-xs text-semi-color-text-2'>
          {v && <div className='font-medium text-semi-color-text-1'>{v}</div>}
          {row.remark && <div className='mt-0.5 line-clamp-2'>{row.remark}</div>}
        </div>
      ),
    },
  ];

  const renderExpandedModel = (row) => {
    const subItems = row.sub_items || [];
    const reasons = row.anomaly_reasons || [];
    const rawModels = row.raw_models || [];
    return (
      <div
        className='sticky left-0 space-y-3 whitespace-normal break-words rounded-md bg-semi-color-fill-0 p-3'
        style={{ maxWidth: 'min(100%, calc(100vw - 64px))' }}
      >
        <div className='flex flex-wrap items-center gap-x-5 gap-y-1 text-xs'>
          <span className='tabular-nums'>
            <Text type='secondary'>{t('客户净消耗')}：</Text>
            <b>{formatCNY(row.customer_net_cny)}</b>
          </span>
          <span className='tabular-nums'>
            <Text type='secondary'>{t('内部测试消耗')}：</Text>
            <b>{formatCNY(row.internal_net_cny)}</b>
          </span>
          <span className='tabular-nums'>
            <Text type='secondary'>{t('现金实付 / 券抵扣')}：</Text>
            <b>
              {isRowBillAvailable(row.provider)
                ? `${formatCNY(row.cash_pay_cny)} / ${formatCNY(row.voucher_pay_cny)}`
                : '—'}
            </b>
          </span>
          {row.settlement_mode === 'contract' && isRowBillAvailable(row.provider) && (
            <span className='tabular-nums'>
              <Text type='secondary'>{t('API 原始折后 / 人工复核调账')}：</Text>
              <b>
                {formatCNY(row.billed_real_cost_cny)} /{' '}
                {formatCNY(-Number(row.contract_adjustment_cny || 0), { signed: true })}
              </b>
              {Math.abs(Number(row.contract_adjustment_usd || 0)) >= 0.01 && (
                <span className='ml-1 text-semi-color-text-2'>
                  ({formatUSD(-Number(row.contract_adjustment_usd), { signed: true })})
                </span>
              )}
            </span>
          )}
          {rawModels.length > 0 && (
            <span className='break-all'>
              <Text type='secondary'>{t('聚合模型键')}：</Text>
              <span className='font-mono'>{rawModels.join(', ')}</span>
            </span>
          )}
        </div>
        {row.contract_note && (
          <div className='text-xs leading-relaxed break-words'>
            <Text type='secondary'>{t('采购价说明')}：</Text>
            <span>{row.contract_note}</span>
          </div>
        )}
        {reasons.length > 0 && (
          <div className='flex flex-wrap gap-1.5'>
            {reasons.map((reason) => (
              <Tag
                key={reason}
                color={isUpstreamAnomalyRow(row) ? 'red' : 'amber'}
                size='small'
              >
                {reason}
              </Tag>
            ))}
          </div>
        )}
        {subItems.length > 0 && (
          <Table
            size='small'
            pagination={false}
            scroll={{ x: 'max-content' }}
            rowKey={(item, idx) =>
              `${item.label || ''}|${item.item_code_name || ''}|${item.resource_id || ''}|${item.discount ?? 'na'}|${idx}`
            }
            dataSource={subItems}
            columns={[
              {
                title: t('上游计费子项 / 分辨率'),
                dataIndex: 'label',
                render: (label, item) => {
                  const primary =
                    label || item.resource_id || item.item_code_name || '—';
                  const meta = [
                    item.item_code_name && item.item_code_name !== primary
                      ? item.item_code_name
                      : '',
                    item.resource_id && item.resource_id !== primary
                      ? item.resource_id
                      : '',
                    Number(item.row_count || 0) > 1
                      ? `${item.row_count} ${t('条')}`
                      : '',
                  ]
                    .filter(Boolean)
                    .join(' · ');
                  return (
                    <div className='text-xs'>
                      <div className='font-mono text-semi-color-text-0'>
                        {primary}
                      </div>
                      {meta && (
                        <div className='text-semi-color-text-2'>{meta}</div>
                      )}
                    </div>
                  );
                },
              },
              {
                title: t('刊例原价'),
                dataIndex: 'list_cost_cny',
                align: 'right',
                render: (v) => (
                  <span className='tabular-nums text-xs'>{formatCNY(v)}</span>
                ),
              },
              {
                title:
                  row.settlement_mode === 'contract'
                    ? t('API 折后成本')
                    : t('折后成本'),
                dataIndex: 'real_cost_cny',
                align: 'right',
                render: (v, item) => (
                  <div className='tabular-nums text-xs'>
                    <div className='font-medium'>{formatCNY(v)}</div>
                    {Number(item.real_cost_usd || 0) > 0 && (
                      <div className='text-semi-color-text-2'>
                        {formatUSD(item.real_cost_usd)}
                      </div>
                    )}
                  </div>
                ),
              },
              {
                title: t('实收折扣'),
                dataIndex: 'discount',
                align: 'right',
                render: (v) => (
                  <span className='tabular-nums text-xs'>
                    {formatDiscountFactor(v)}
                  </span>
                ),
              },
            ]}
          />
        )}
      </div>
    );
  };

  return (
    <div data-testid='business-upstream-margin'>
      {/* 顶部控制条 */}
      <div className='mb-4 flex flex-col gap-3 xl:flex-row xl:items-center xl:justify-between'>
        <div>
          <div className='flex flex-wrap items-center gap-2'>
            <Title heading={5} style={{ margin: 0 }}>
              {t('上游毛利与账单对账')}
            </Title>
            {provider === 'all' && providerStatuses.length > 0 ? (
              providerStatuses.map((ps) => (
                <Tag
                  key={ps.provider}
                  color={
                    ps.bill_status?.available
                      ? ps.provider === 'tencent'
                        ? 'blue'
                        : 'purple'
                      : 'grey'
                  }
                  size='small'
                >
                  {ps.provider_name} ·{' '}
                  {ps.bill_status?.ready_label ||
                    (ps.bill_status?.available ? t('已拉取') : t('未就绪'))}
                </Tag>
              ))
            ) : (
              <>
                <Tag
                  color={provider === 'byteplus' ? 'purple' : 'blue'}
                  size='small'
                >
                  {providerDisplayLabel(provider)}
                </Tag>
                {billStatus.available ? (
                  <Tag color={billStatus.ready ? 'green' : 'amber'} size='small'>
                    {billStatus.ready_label ||
                      (billStatus.ready ? t('已正式出账') : t('月中出账中'))}
                  </Tag>
                ) : (
                  <Tag color='grey' size='small'>
                    {billStatus.configured
                      ? t('账单拉取降级')
                      : t('未配置账单凭据')}
                  </Tag>
                )}
              </>
            )}
            {provider !== 'tencent' && Number(activeData?.exchange_rate || 0) > 0 && (
              <Tag color='grey' size='small'>
                1 USD = ¥{Number(activeData.exchange_rate).toFixed(4)}
              </Tag>
            )}
            {activeData?.cached && (
              <Tag color='grey' size='small'>
                {t('15 分钟缓存')}
              </Tag>
            )}
          </div>
          <Text type='secondary' size='small' className='mt-1 block tabular-nums'>
            {t('逐模型核对 BeefTV 净消耗（已扣退费）与腾讯云 / BytePlus 真实折后账单；固定 GPU 租机与套餐订阅独立核算。')}
            {activeData?.generated_at
              ? ` · ${t('更新于')} ${formatUpdatedAt(activeData.generated_at)}`
              : ''}
          </Text>
        </div>

        <Space wrap>
          <div className='rounded-lg bg-semi-color-fill-0 p-1'>
            <RadioGroup
              type='button'
              value={provider}
              onChange={(e) => handleProviderChange(e.target.value)}
            >
              <Radio value='all'>{t('全部两云')}</Radio>
              <Radio value='tencent'>{t('腾讯云')}</Radio>
              <Radio value='byteplus'>BytePlus</Radio>
            </RadioGroup>
          </div>
          <div className='rounded-lg bg-semi-color-fill-0 p-1'>
            <RadioGroup
              type='button'
              value={
                month === prevMonth
                  ? 'prev'
                  : month === currMonth
                    ? 'curr'
                    : 'other'
              }
              onChange={(e) => {
                if (e.target.value === 'prev') handleMonthChange(prevMonth);
                if (e.target.value === 'curr') handleMonthChange(currMonth);
              }}
            >
              <Radio value='prev'>{t('上个月')} ({prevMonth})</Radio>
              <Radio value='curr'>{t('本月')} ({currMonth})</Radio>
            </RadioGroup>
          </div>
          <Select
            aria-label={t('选择账期月份')}
            value={month}
            optionList={monthOptions}
            onChange={(value) => handleMonthChange(value)}
            style={{ width: 124 }}
          />
          <Button
            icon={<RefreshCw size={15} />}
            loading={refreshing}
            onClick={() =>
              fetchReport({
                targetProvider: provider,
                targetMonth: month,
                forceRefresh: true,
              })
            }
          >
            {t('同步最新账单')}
          </Button>
          {contracts.source_url && (
            <Button
              theme='light'
              icon={<ExternalLink size={14} />}
              onClick={() =>
                window.open(contracts.source_url, '_blank', 'noopener,noreferrer')
              }
            >
              {t('飞书合同底价表')}
            </Button>
          )}
        </Space>
      </div>

      {errorMessage && (
        <Banner
          className='mb-4'
          type='danger'
          closeIcon={null}
          description={errorMessage}
        />
      )}

      {!loading &&
        activeData &&
        (!billStatus.available || billStatus.detail_partial) && (
          <Banner
            className='mb-4'
            type={billStatus.configured ? 'warning' : 'info'}
            closeIcon={null}
            description={
              billStatus.error ||
              (billStatus.detail_partial
                ? t('部分云产品账单明细分页截断或单云降级，建议点击「同步最新账单」重试。')
                : provider === 'byteplus'
                  ? t(
                      '当前环境未配置 BytePlus 账单查询凭据（BYTEPLUS_BILLING_ACCESS_KEY_FILE / BYTEPLUS_BILLING_SECRET_KEY_FILE），下方仅展示 BeefTV 净消耗侧数据。',
                    )
                  : t(
                      '当前环境未配置上游账单查询凭据（TENCENT_BILLING_SECRET_*_FILE / BYTEPLUS_BILLING_*_FILE），下方仅展示 BeefTV 净消耗侧数据。',
                    ))
            }
          />
        )}

      <Spin spinning={loading && !activeData}>
        {!activeData && !loading ? (
          <Card>
            <Empty description={t('暂无上游毛利数据')} />
          </Card>
        ) : (
          <>
            {/* 核心 4 指标 */}
            <div className='mb-4 min-w-0'>
              <Card bodyStyle={{ padding: 0 }}>
                <div className='grid grid-cols-1 sm:grid-cols-2 xl:grid-cols-4'>
                  {heroCards.map((item, index) => (
                    <div
                      key={item.title}
                      className={`min-w-0 px-5 py-4 ${
                        index > 0
                          ? 'border-t border-semi-color-border sm:border-t-0 xl:border-l'
                          : ''
                      } ${
                        index === 2
                          ? 'sm:border-t xl:border-t-0'
                          : index === 1 || index === 3
                            ? 'sm:border-l'
                            : ''
                      }`}
                    >
                      <div className='flex items-start justify-between gap-3'>
                        <div className='min-w-0'>
                          <Text type='secondary' size='small'>
                            {item.title}
                          </Text>
                          <div className='mt-2 flex flex-wrap items-center gap-2'>
                            <span
                              className={`truncate text-2xl font-semibold tabular-nums ${
                                item.valueClass || ''
                              }`}
                            >
                              {item.value}
                            </span>
                            {item.badge && (
                              <Tag color={item.badgeColor} size='small'>
                                {item.badge}
                              </Tag>
                            )}
                          </div>
                          <div className='mt-2'>
                            <Text
                              type='tertiary'
                              size='small'
                              className='tabular-nums'
                            >
                              {item.sub}
                            </Text>
                          </div>
                        </div>
                        <Tag color={item.color} shape='circle'>
                          {item.icon}
                        </Tag>
                      </div>
                    </div>
                  ))}
                </div>
              </Card>
            </div>

            {/* 产品线汇总条（可点击筛选） */}
            {productLines.length > 0 && (
              <div className='mb-4 grid grid-cols-1 gap-3 md:grid-cols-3'>
                {productLines.map((line) => {
                  const selected = modelScope === line.code;
                  const lineAvail = isRowBillAvailable(line.provider);
                  return (
                    <button
                      type='button'
                      key={`${line.provider || provider}-${line.code}`}
                      onClick={() =>
                        setModelScope(selected ? 'all' : line.code)
                      }
                      className={`w-full rounded-lg border px-4 py-3 text-left transition-colors ${
                        selected
                          ? 'border-semi-color-primary bg-semi-color-primary-light-default'
                          : 'border-semi-color-border bg-semi-color-bg-2 hover:bg-semi-color-fill-0'
                      }`}
                    >
                      <div className='flex items-center justify-between gap-2'>
                        <div className='flex min-w-0 items-center gap-1.5'>
                          {provider === 'all' && line.provider && (
                            <Tag
                              size='small'
                              className='shrink-0'
                              color={line.provider === 'tencent' ? 'blue' : 'purple'}
                            >
                              {line.provider_name || providerDisplayLabel(line.provider)}
                            </Tag>
                          )}
                          <span className='truncate font-medium text-semi-color-text-0'>
                            {line.name}
                          </span>
                        </div>
                        <Tag size='small' color='grey' className='shrink-0'>
                          {formatCount(line.model_count)} {t('模型')}
                        </Tag>
                      </div>
                      <div className='mt-2 flex items-baseline justify-between gap-2 tabular-nums'>
                        <div className='text-xs text-semi-color-text-2'>
                          {t('净消耗')} {formatCNY(line.net_cny)} · {t('成本')}{' '}
                          {lineAvail ? formatCNY(line.real_cost_cny) : '—'}
                        </div>
                        {lineAvail && (
                          <div
                            className={`text-sm font-semibold ${marginToneClass(
                              line.gross_margin_rate,
                              line.gross_profit_cny,
                            )}`}
                          >
                            {formatCNY(line.gross_profit_cny, { signed: true })} (
                            {line.gross_margin_rate !== null &&
                            line.gross_margin_rate !== undefined
                              ? formatMarginRate(line.gross_margin_rate)
                              : Number(line.net_cny || 0) <= 0 &&
                                  Number(line.real_cost_cny || 0) > 0
                                ? t('无收入')
                                : '—'}
                            )
                          </div>
                        )}
                      </div>
                    </button>
                  );
                })}
              </div>
            )}

            {/* 逐模型毛利与折扣核对表 */}
            <Card className='mb-4'>
              <div className='mb-3 flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between'>
                <div className='font-semibold text-semi-color-text-0'>
                  {t('逐模型毛利与折扣核对')}
                </div>
                <div className='flex flex-wrap items-center gap-2'>
                  <div className='max-w-full overflow-x-auto'>
                    <RadioGroup
                      type='button'
                      buttonSize='small'
                      value={modelScope}
                      onChange={(e) => setModelScope(e.target.value)}
                    >
                      <Radio value='all'>
                        {t('全部')} ({allModels.length})
                      </Radio>
                      <Radio value='anomalies'>
                        {t('仅看异常')} ({apiSummary.anomaly_count || 0})
                      </Radio>
                      {productLines.map((line) => (
                        <Radio
                          key={`${line.provider || provider}-${line.code}`}
                          value={line.code}
                        >
                          {line.name}
                        </Radio>
                      ))}
                    </RadioGroup>
                  </div>
                  <Input
                    prefix={<Search size={14} />}
                    placeholder={t('搜索模型 / 上游标识 / 采购价')}
                    value={modelSearch}
                    onChange={setModelSearch}
                    showClear
                    style={{ width: 210, maxWidth: '100%' }}
                  />
                </div>
              </div>
              <Table
                size='small'
                rowKey='key'
                columns={modelColumns}
                dataSource={filteredModels}
                pagination={false}
                scroll={{ x: 'max-content' }}
                expandedRowRender={renderExpandedModel}
                rowExpandable={(row) =>
                  row.settlement_mode === 'contract' ||
                  (row.sub_items && row.sub_items.length > 0) ||
                  (row.anomaly_reasons && row.anomaly_reasons.length > 0) ||
                  Boolean(row.contract_note) ||
                  (row.raw_models && row.raw_models.length > 0)
                }
                empty={<Empty description={t('当前筛选条件下暂无模型记录')} />}
              />
            </Card>

            {/* 固定基础设施与全账号总账单 */}
            <div className='mb-4 grid grid-cols-1 gap-4 xl:grid-cols-[minmax(0,7fr)_minmax(0,5fr)]'>
              <Card>
                <div className='mb-3 flex flex-col gap-1 sm:flex-row sm:items-center sm:justify-between'>
                  <div className='inline-flex items-center gap-2 font-semibold text-semi-color-text-0'>
                    <Server size={15} className='shrink-0' />
                    <span>{t('固定基础设施与套餐订阅')}</span>
                  </div>
                  <Text type='secondary' size='small' className='tabular-nums'>
                    {billStatus.available ? (
                      <>
                        {t('独立核算 · 折后')}{' '}
                        {formatCNY(infra.total_real_cost_cny)} · {t('实付')}{' '}
                        {formatCNY(infra.total_cash_pay_cny)}
                      </>
                    ) : (
                      t('账单暂不可用')
                    )}
                  </Text>
                </div>
                <Table
                  size='small'
                  rowKey='business_code'
                  columns={infraColumns}
                  dataSource={billStatus.available ? infra.items || [] : []}
                  pagination={false}
                  scroll={{ x: 'max-content' }}
                  empty={
                    <Empty
                      description={
                        billStatus.available
                          ? t('本月无固定基础设施或套餐订阅账单')
                          : t('上游账单未就绪或拉取失败，暂无法展示固定设施账单')
                      }
                    />
                  }
                />
              </Card>

              <Card title={t('全账号账单总览与口径说明')}>
                <div className='space-y-2.5 text-sm'>
                  <div className='flex items-start justify-between gap-3 border-b border-semi-color-border pb-2 tabular-nums'>
                    <Text type='secondary' className='shrink-0'>
                      {provider === 'tencent'
                        ? t('腾讯云全账号刊例原价')
                        : provider === 'byteplus'
                          ? t('BytePlus 全账号刊例原价')
                          : t('两云全账号刊例原价')}
                    </Text>
                    <div className='text-right'>
                      {billStatus.available ? (
                        <>
                          <div>{formatCNY(totalBill.list_cost_cny)}</div>
                          {Number(totalBill.list_cost_usd || 0) > 0 && (
                            <div className='text-xs text-semi-color-text-2'>
                              {provider === 'all' ? `${t('含 BytePlus')} ` : ''}
                              {formatUSD(totalBill.list_cost_usd)}
                            </div>
                          )}
                        </>
                      ) : (
                        '—'
                      )}
                    </div>
                  </div>
                  <div className='flex items-start justify-between gap-3 border-b border-semi-color-border pb-2 tabular-nums'>
                    <Text type='secondary' className='shrink-0'>
                      {t('全账号折后总账单')}
                    </Text>
                    <div className='text-right font-semibold'>
                      {billStatus.available ? (
                        <>
                          <div>{formatCNY(totalBill.real_cost_cny)}</div>
                          {Number(totalBill.real_cost_usd || 0) > 0 && (
                            <div className='text-xs font-normal text-semi-color-text-2'>
                              {provider === 'all' ? `${t('含 BytePlus')} ` : ''}
                              {formatUSD(totalBill.real_cost_usd)}
                            </div>
                          )}
                        </>
                      ) : (
                        '—'
                      )}
                    </div>
                  </div>
                  {billStatus.available && hasContractAdj && (
                    <div className='flex items-start justify-between gap-3 border-b border-semi-color-border pb-2 tabular-nums'>
                      <Text type='secondary' className='shrink-0'>
                        {t('人工复核待调账（合同价）')}
                      </Text>
                      <div className='text-right'>
                        <div
                          className={
                            Number(apiSummary.contract_adjustment_cny) > 0
                              ? 'font-medium text-emerald-600 dark:text-emerald-400'
                              : 'font-medium text-amber-600 dark:text-amber-400'
                          }
                        >
                          {formatCNY(-Number(apiSummary.contract_adjustment_cny), {
                            signed: true,
                          })}
                        </div>
                        {Math.abs(Number(apiSummary.contract_adjustment_usd || 0)) >= 0.01 && (
                          <div className='text-xs text-semi-color-text-2'>
                            {provider === 'all' ? `${t('含 BytePlus')} ` : ''}
                            {formatUSD(-Number(apiSummary.contract_adjustment_usd), {
                              signed: true,
                            })}
                          </div>
                        )}
                      </div>
                    </div>
                  )}
                  <div className='flex items-start justify-between gap-3 border-b border-semi-color-border pb-2 tabular-nums'>
                    <Text type='secondary' className='shrink-0'>
                      {t('代金券抵扣 / 实付')}
                    </Text>
                    <div className='text-right'>
                      {billStatus.available ? (
                        <>
                          <div>
                            {formatCNY(totalBill.voucher_pay_cny)} /{' '}
                            <b>{formatCNY(totalBill.cash_pay_cny)}</b>
                          </div>
                          {(Number(totalBill.cash_pay_usd || 0) > 0 ||
                            Number(totalBill.voucher_pay_usd || 0) > 0) && (
                            <div className='text-xs text-semi-color-text-2'>
                              {provider === 'all' ? `${t('含 BytePlus 券/实付')} ` : `${t('原币券/实付')} `}
                              {formatUSD(totalBill.voucher_pay_usd)} / {formatUSD(totalBill.cash_pay_usd)}
                            </div>
                          )}
                        </>
                      ) : (
                        '—'
                      )}
                    </div>
                  </div>
                  {(provider !== 'byteplus' || Number(infra.self_hosted_net_cny || 0) > 0) && (
                    <div className='flex items-center justify-between border-b border-semi-color-border pb-2 tabular-nums'>
                      <Text type='secondary'>
                        {t('自建 GPU 模型净消耗')}
                        {(infra.self_hosted_models || []).length > 0
                          ? ` (${infra.self_hosted_models.join(', ')})`
                          : ''}
                      </Text>
                      <span>{formatCNY(infra.self_hosted_net_cny)}</span>
                    </div>
                  )}
                </div>
                {notes.length > 0 && (
                  <ul className='mt-3 list-disc space-y-1.5 pl-4 text-xs leading-relaxed text-semi-color-text-2'>
                    {notes.map((note) => (
                      <li key={note}>{note}</li>
                    ))}
                  </ul>
                )}
              </Card>
            </div>

            {/* 飞书上游合同与底价总表 */}
            <Card>
              <div className='mb-3 flex flex-col gap-3 lg:flex-row lg:items-center lg:justify-between'>
                <div className='font-semibold text-semi-color-text-0'>
                  {t('上游合同与底价参考（飞书实时同步）')}
                </div>
                <div className='flex flex-wrap items-center gap-2'>
                  {contractProviders.length > 0 && (
                    <div className='max-w-full overflow-x-auto'>
                      <RadioGroup
                        type='button'
                        buttonSize='small'
                        value={effectiveContractProvider}
                        onChange={(e) => setContractProvider(e.target.value)}
                      >
                        <Radio value='all'>{t('全部')}</Radio>
                        {contractProviders.map((contractProv) => (
                          <Radio key={contractProv} value={contractProv}>
                            {contractProv}
                          </Radio>
                        ))}
                      </RadioGroup>
                    </div>
                  )}
                  <Input
                    prefix={<Search size={14} />}
                    placeholder={t('搜索供应商 / 模型 / 采购价')}
                    value={contractSearch}
                    onChange={setContractSearch}
                    showClear
                    style={{ width: 200, maxWidth: '100%' }}
                  />
                  {contracts.source_url && (
                    <Button
                      size='small'
                      theme='borderless'
                      icon={<ExternalLink size={14} />}
                      onClick={() =>
                        window.open(
                          contracts.source_url,
                          '_blank',
                          'noopener,noreferrer',
                        )
                      }
                    >
                      {t('在飞书维护')}
                    </Button>
                  )}
                </div>
              </div>
              {!contracts.available && (
                <Banner
                  className='mb-3'
                  type='info'
                  closeIcon={null}
                  description={
                    contracts.error ||
                    t(
                      '当前服务器尚未配置飞书应用凭据（BUSINESS_LARK_APP_ID / BUSINESS_LARK_APP_SECRET），配置后将自动同步「上游合同与底价」表中的合同折扣与并发上限。',
                    )
                  }
                />
              )}
              {contracts.available && contracts.truncated && (
                <Banner
                  className='mb-3'
                  type='warning'
                  closeIcon={null}
                  description={t(
                    '飞书「上游合同与底价」表记录超过单次分页上限，当前仅展示前部分记录。',
                  )}
                />
              )}
              <Table
                size='small'
                rowKey='record_key'
                columns={contractColumns}
                dataSource={filteredContracts}
                pagination={{ pageSize: 12, hideOnSinglePage: true }}
                scroll={{ x: 960 }}
                empty={<Empty description={t('暂无已同步的合同底价记录')} />}
              />
            </Card>
          </>
        )}
      </Spin>
    </div>
  );
}
