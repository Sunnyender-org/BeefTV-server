import React from 'react';
import { Check } from 'lucide-react';
import { formatBytes, formatDateTimeShort, formatFenCNY } from './membership-team-helpers.mjs';

function formatPaymentMethodLabel(method) {
  if (method === 'wechat_native') return '微信支付';
  if (method === 'alipay_direct') return '支付宝';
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
      return { text: '已取消', tone: 'muted' };
    default:
      return { text: status || '处理中', tone: 'muted' };
  }
}

export default function MembershipPlansTab({
  plans,
  billingCycle,
  personalMembership,
  ownedTeams,
  membershipOrders = [],
  busy,
  reconcilingTradeNo = '',
  onSubscribe,
  onRecheckOrder,
}) {
  return (
    <section aria-label='会员方案'>
      <div className='enterprise-plans-grid'>
        {plans.map((plan) => {
          const isFree = plan.code === 'free';
          const isStudio = plan.scope === 'team';
          const isCurrentPersonal =
            !isStudio && personalMembership?.plan_code === plan.code;
          const priceFen =
            billingCycle === 'yearly'
              ? plan.yearly_price_fen
              : plan.monthly_price_fen;
          const seatFen =
            billingCycle === 'yearly'
              ? plan.extra_seat_yearly_fen
              : plan.extra_seat_monthly_fen;
          const cycleUnit = billingCycle === 'yearly' ? '/ 年' : '/ 月';
          const yearlySaveFen =
            !isFree && plan.monthly_price_fen > 0 && plan.yearly_price_fen > 0
              ? Math.max(0, plan.monthly_price_fen * 12 - plan.yearly_price_fen)
              : 0;

          return (
            <article
              key={plan.code}
              className={`enterprise-plan-card${isStudio ? ' is-featured' : ''}`}
            >
              <div className='enterprise-plan-card-head'>
                <div>
                  <h3>{plan.name}</h3>
                  {plan.description && (
                    <p className='enterprise-plan-desc'>{plan.description}</p>
                  )}
                </div>
                {isCurrentPersonal && (
                  <span className='enterprise-pill enterprise-pill--success'>当前方案</span>
                )}
                {isStudio && (
                  <span className='enterprise-pill enterprise-pill--accent'>团队云同步席位</span>
                )}
              </div>

              <div className='enterprise-plan-price'>
                <strong>{isFree ? '¥0' : formatFenCNY(priceFen)}</strong>
                {!isFree && <span>{cycleUnit}</span>}
                {billingCycle === 'yearly' && yearlySaveFen > 0 && (
                  <span className='enterprise-pill enterprise-pill--success'>
                    省 {formatFenCNY(yearlySaveFen)}
                  </span>
                )}
              </div>

              {isStudio && seatFen > 0 && (
                <p className='enterprise-plan-extra-seat'>
                  含 {plan.included_seats} 个可分配云同步席位，增购 {formatFenCNY(seatFen)} / 人 {cycleUnit}
                </p>
              )}

              <ul className='enterprise-plan-features'>
                <li>
                  <Check aria-hidden='true' />
                  <span>{formatBytes(plan.storage_limit_bytes)} 云端存储空间</span>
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
                      ? `含 ${plan.included_seats} 个云同步席位（可自由分配给团队成员，最高支持 ${plan.max_seats} 席）`
                      : '个人独立云空间（与团队空间隔离）'}
                  </span>
                </li>
                {plan.web_access_enabled && (
                  <li>
                    <Check aria-hidden='true' />
                    <span>
                      {isStudio
                        ? '已分配云同步席位的成员支持 BeefTV 网页版在线创作'
                        : '支持 BeefTV 网页版在线创作'}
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
                {isStudio && (
                  <li>
                    <Check aria-hidden='true' />
                    <span>团队可免费创建（最多 100 人共享算力池），按需为成员开启云同步</span>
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
                    className={`global-button${isStudio ? '' : ' secondary'}`}
                    disabled={busy}
                    onClick={() => onSubscribe(plan)}
                  >
                    {isStudio
                      ? ownedTeams.length > 0
                        ? '为团队开通或续费 Studio 云空间'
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

      <p className='enterprise-plans-footnote'>
        说明：云空间套餐与增购云同步席位均通过微信支付或支付宝独立扫码结算，与个人算力余额完全分开，不扣减算力余额、不做自动扣费；创建团队与团队共享算力池免费开放，AI 模型生成算力按实际用量独立计费。
      </p>

      {membershipOrders.length > 0 && (
        <div className='enterprise-membership-orders-card'>
          <div className='enterprise-membership-orders-head'>
            <h3>云空间独立订单记录</h3>
            <span>仅展示个人云空间、Studio 团队云空间与增购云同步席位支付记录，与算力充值明细分开</span>
          </div>
          <div className='enterprise-membership-orders-table-wrap'>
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
                      <td>{formatPaymentMethodLabel(o.payment_method)}</td>
                      <td className='tabular-nums'>
                        {o.amount_cny ? `¥${o.amount_cny}` : formatFenCNY(o.amount_fen)}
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
