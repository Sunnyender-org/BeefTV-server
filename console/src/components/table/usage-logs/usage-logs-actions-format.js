const formatMoney = (value) => {
  const n = Number(value || 0);
  if (!Number.isFinite(n)) return '0.00';
  return n.toFixed(2);
};

export const renderTopupPaymentMoney = (stat) => {
  if (stat?.topup_error) return '—';
  const moneyCny = Number(stat?.topup_money_cny || 0);
  const moneyUsd = Number(stat?.topup_money_usd || 0);
  const parts = [];
  if (moneyCny > 0) parts.push(`¥${formatMoney(moneyCny)}`);
  if (moneyUsd > 0) parts.push(`$${formatMoney(moneyUsd)}`);
  return parts.length > 0 ? parts.join(' · ') : '¥0.00';
};

export const getPaymentQuotaTooltip = (
  statUsername,
  t = (s) => s,
  topupError = false,
) => {
  if (topupError) {
    return t('支付统计暂时不可用，请稍后重试');
  }
  const trimmed = String(statUsername || '').trim();
  return trimmed
    ? `${trimmed} ${t('在当前时间范围与市场内的成功支付金额（不含兑换码）')}`
    : t('当前时间范围与市场内全平台成功支付金额（不含兑换码）');
};
