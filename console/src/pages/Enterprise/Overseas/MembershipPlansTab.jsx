import React from 'react';
import { Check } from 'lucide-react';
import { formatBytes, formatDateTimeShort, formatMinorCurrency } from './membership-team-helpers.mjs';

function formatPaymentMethodLabel(method, currency = 'CNY') {
  if (method === 'wechat_native') return '微信支付';
  if (method === 'alipay_direct') return '支付宝';
  if (method === 'anyway_card') {
    return String(currency || 'CNY').toUpperCase() === 'USD' ? 'Card (Visa / Mastercard)' : '银行卡支付';
  }
  return method || '在线支付';
}

function formatOrderStatus(status) {
  switch (status) {
    case 'success':
      return { text: '已开通', tone: 'success' };
    case 'pending':
      return { text: '待支付', tone: 'warn' };
    case 'expired':
      return { text: '已过期', tone: 'muted' };
    case 'failed':
      return { text: '支付失败', tone: 'danger' };
    default:
      return { text: status || '处理中', tone: 'muted' };
  }
}

export default function MembershipPlansTab({
  plans,
  billingCycle,
  currency = 'CNY',
  personalMembership,
  ownedTeams,
  membershipOrders = [],
  busy,
  reconcilingTradeNo = '',
  onSubscribe,
  onRecheckOrder,
}) {
  const isUSD = String(currency || 'CNY').trim().toUpperCase() === 'USD';
  return (
    <section aria-label='会员方案'>
      <div className='enterprise-plans-grid'>
        {plans.map((plan) => {
          const isFree = plan.code === 'free';
          const isStudio = plan.scope === 'team';
          const isCurrentPersonal =
            !isStudio && personalMembership?.plan_code === plan.code;
          const monthlyMinor = isUSD ? Number(plan.monthly_price_usd_cents || 0) : Number(plan.monthly_price_fen || 0);
          const yearlyMinor = isUSD ? Number(plan.yearly_price_usd_cents || 0) : Number(plan.yearly_price_fen || 0);
          const priceMinor = billingCycle === 'yearly' ? yearlyMinor : monthlyMinor;
          const seatMinor = isUSD
            ? (billingCycle === 'yearly' ? Number(plan.extra_seat_yearly_usd_cents || 0) : Number(plan.extra_seat_monthly_usd_cents || 0))
            : (billingCycle === 'yearly' ? Number(plan.extra_seat_yearly_fen || 0) : Number(plan.extra_seat_monthly_fen || 0));
          const cycleUnit = billingCycle === 'yearly' ? '/ 年' : '/ 月';
          const yearlySaveMinor =
            !isFree && monthlyMinor > 0 && yearlyMinor > 0
              ? Math.max(0, monthlyMinor * 12 - yearlyMinor)
              : 0;

          return (
            <article
              key={plan.code}
              className={`enterprise-plan-card${isCurrentPersonal ? ' is-current' : ''}`}
            >
              <div className='enterprise-plan-card-head'>
                <div className='enterprise-plan-title'>
                  <h3>{plan.name}</h3>
                  {isCurrentPersonal && (
                    <span className='enterprise-pill enterprise-pill--success'>当前方案</span>
                  )}
                </div>
                {plan.description && (
                  <p className='enterprise-plan-desc'>{plan.description}</p>
                )}
              </div>

              <div className='enterprise-plan-price'>
                <strong>{isFree ? formatMinorCurrency(0, currency) : formatMinorCurrency(priceMinor, currency)}</strong>
                {!isFree && <span>{cycleUnit}</span>}
                {billingCycle === 'yearly' && yearlySaveMinor > 0 && (
                  <span className='enterprise-pill enterprise-pill--success'>
                    省 {formatMinorCurrency(yearlySaveMinor, currency)}
                  </span>
                )}
              </div>

              <ul className='enterprise-plan-features'>
                <li>
                  <Check aria-hidden='true' />
                  <span>{formatBytes(plan.storage_limit_bytes)} 云端存储</span>
                </li>
                <li>
                  <Check aria-hidden='true' />
                  <span>每月 {formatBytes(plan.monthly_download_bytes)} 云端下载流量</span>
                </li>
                <li>
                  <Check aria-hidden='true' />
                  <span>历史版本保留 {plan.version_history_days} 天</span>
                </li>
                <li>
                  <Check aria-hidden='true' />
                  <span>
                    {isStudio
                      ? `含 ${plan.included_seats} 个可分配云同步席位，最多 ${plan.max_seats} 席`
                      : '个人独立云空间'}
                  </span>
                </li>
                {plan.web_access_enabled && (
                  <li>
                    <Check aria-hidden='true' />
                    <span>
                      {isStudio
                        ? '有席位的成员可使用 BeefTV 网页版'
                        : '支持 BeefTV 网页版'}
                    </span>
                  </li>
                )}
                {Number(plan.monthly_cloud_export_minutes) > 0 && (
                  <li>
                    <Check aria-hidden='true' />
                    <span>
                      每月赠送 {plan.monthly_cloud_export_minutes} 分钟云端影音处理
                    </span>
                  </li>
                )}
                {isStudio && seatMinor > 0 && (
                  <li>
                    <Check aria-hidden='true' />
                    <span>增购席位 {formatMinorCurrency(seatMinor, currency)} / 人 {cycleUnit}</span>
                  </li>
                )}
              </ul>

              <div className='enterprise-plan-action'>
                {isFree ? (
                  <button type='button' className='global-button secondary' disabled>
                    {isCurrentPersonal ? '当前使用中' : '默认包含'}
                  </button>
                ) : (
                  <button
                    type='button'
                    className={`global-button${isStudio ? ' secondary' : ''}`}
                    disabled={busy}
                    onClick={() => onSubscribe(plan)}
                  >
                    {isStudio
                      ? ownedTeams.length > 0
                        ? '开通或续费 Studio'
                        : '开通 Studio 团队云空间'
                      : isCurrentPersonal
                        ? '续费 Pro 个人云空间'
                        : '开通 Pro 个人云空间'}
                  </button>
                )}
              </div>
            </article>
          );
        })}
      </div>

      {membershipOrders.length > 0 && (
        <div className='enterprise-membership-orders-card'>
          <div className='enterprise-membership-orders-head'>
            <h3>云空间订单</h3>
          </div>
          <div className='enterprise-membership-orders-table-wrap' tabIndex={0} role='region' aria-label='云空间订单'>
            <table className='enterprise-membership-orders-table'>
              <thead>
                <tr>
                  <th>内容</th>
                  <th>支付方式</th>
                  <th>金额</th>
                  <th>状态</th>
                  <th>时间</th>
                  <th>操作</th>
                </tr>
              </thead>
              <tbody>
                {membershipOrders.map((o) => {
                  const st = formatOrderStatus(o.status);
                  const title =
                    o.action === 'add_seats'
                      ? `${o.plan_name || 'Studio'} 增购 ${o.add_seats} 席位`
                      : `${o.plan_name || o.plan_code}（${o.billing_cycle === 'yearly' ? '按年' : '按月'}）`;
                  return (
                    <tr key={o.trade_no}>
                      <td>
                        <div className='enterprise-order-title'>{title}</div>
                        <div className='enterprise-order-sub'>{o.trade_no}</div>
                      </td>
                      <td>{formatPaymentMethodLabel(o.payment_method, o.currency || currency)}</td>
                      <td className='tabular-nums'>
                        {String(o.currency || '').toUpperCase() === 'USD'
                          ? (o.amount_usd ? `$${o.amount_usd}` : formatMinorCurrency(o.amount_minor ?? o.amount_fen, 'USD'))
                          : (o.amount_cny ? `¥${o.amount_cny}` : formatMinorCurrency(o.amount_fen, 'CNY'))}
                      </td>
                      <td>
                        <span className={`enterprise-pill enterprise-pill--${st.tone}`}>
                          {st.text}
                        </span>
                      </td>
                      <td className='tabular-nums'>
                        {formatDateTimeShort(o.complete_time || o.create_time)}
                      </td>
                      <td>
                        {o.status === 'pending' && onRecheckOrder ? (
                          <button
                            type='button'
                            className='enterprise-inline-action'
                            disabled={busy || reconcilingTradeNo === o.trade_no}
                            onClick={() => onRecheckOrder(o.trade_no)}
                          >
                            {reconcilingTradeNo === o.trade_no ? '查询中…' : '刷新状态'}
                          </button>
                        ) : (
                          <span className='enterprise-order-muted'>—</span>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        </div>
      )}
    </section>
  );
}
