import React, { useMemo } from 'react';
import { Modal } from '@douyinfe/semi-ui';
import { CheckCircle2, Copy } from 'lucide-react';
import { RiAlipayFill, RiBankCardLine, RiWechatPayFill } from 'react-icons/ri';
import { QRCodeSVG } from 'qrcode.react';
import { showSuccess } from '../../../helpers/utils.jsx';
import AlipayEmbedQRCode, {
  validateAlipayEmbedForm,
} from '../../../components/topup/AlipayEmbedQRCode';
import {
  formatBytes,
  formatMinorCurrency,
} from './membership-team-helpers.mjs';

function safeHttpsCheckoutURL(raw) {
  try {
    const parsed = new URL(String(raw || ''));
    return parsed.protocol === 'https:' ? parsed.toString() : '';
  } catch {
    return '';
  }
}

async function copyText(text) {
  if (globalThis.navigator?.clipboard?.writeText) {
    try {
      await globalThis.navigator.clipboard.writeText(text);
      return true;
    } catch {
      // Fallback below.
    }
  }
  const doc = globalThis.document;
  if (!doc?.createElement || !doc?.body) return false;
  let textarea;
  try {
    textarea = doc.createElement('textarea');
    textarea.value = text;
    textarea.setAttribute('readonly', '');
    textarea.style.position = 'fixed';
    textarea.style.left = '-9999px';
    doc.body.appendChild(textarea);
    textarea.select();
    return doc.execCommand?.('copy') === true;
  } catch {
    return false;
  } finally {
    if (textarea?.parentNode) textarea.parentNode.removeChild(textarea);
  }
}

function formatCountdown(sec) {
  const s = Math.max(0, Math.floor(Number(sec) || 0));
  const mm = String(Math.floor(s / 60)).padStart(2, '0');
  const ss = String(s % 60).padStart(2, '0');
  return `${mm}:${ss}`;
}

function PaymentMethodPicker({ paymentMethods, value, disabled, onChange, currency = 'CNY' }) {
  const isUSD = String(currency || 'CNY').toUpperCase() === 'USD';
  if (!paymentMethods || paymentMethods.length === 0) {
    return (
      <p className='enterprise-membership-field-error' role='alert'>
        {isUSD
          ? 'Card checkout is temporarily unavailable. Please try again later or contact support.'
          : '当前暂未开放微信支付或支付宝通道，请稍后再试或联系客服。'}
      </p>
    );
  }
  return (
    <div className='enterprise-membership-field'>
      <span className='enterprise-membership-field-label'>{isUSD ? 'Payment method' : '支付方式'}</span>
      <div className='enterprise-pay-method-grid' role='radiogroup' aria-label={isUSD ? 'Select payment method' : '选择支付方式'}>
        {paymentMethods.map((m) => {
          const selected = value === m.type;
          const isWeChat = m.type === 'wechat_native';
          const isCard = m.type === 'anyway_card';
          return (
            <button
              key={m.type}
              type='button'
              role='radio'
              aria-checked={selected}
              disabled={disabled}
              className={`enterprise-pay-method-btn${selected ? ' is-selected' : ''}`}
              onClick={() => onChange(m.type)}
            >
              {isWeChat ? (
                <RiWechatPayFill className='enterprise-pay-icon enterprise-pay-icon--wx' aria-hidden='true' />
              ) : isCard ? (
                <RiBankCardLine className='enterprise-pay-icon' aria-hidden='true' />
              ) : (
                <RiAlipayFill className='enterprise-pay-icon enterprise-pay-icon--ali' aria-hidden='true' />
              )}
              <span>{m.name}</span>
            </button>
          );
        })}
      </div>
    </div>
  );
}

export function MembershipCheckoutQRPanel({
  checkoutOrder,
  countdownSec,
  reconciling,
  modalError,
  onManualReconcile,
  onResetOrder,
  onClose,
}) {
  const alipayEmbed = useMemo(() => {
    if (!checkoutOrder || checkoutOrder.payment_method === 'wechat_native' || checkoutOrder.payment_method === 'anyway_card') return null;
    if (checkoutOrder.qr_embed_validated) return checkoutOrder.qr_embed_validated;
    return validateAlipayEmbedForm(checkoutOrder.qr_embed);
  }, [checkoutOrder?.payment_method, checkoutOrder?.qr_embed_validated, checkoutOrder?.qr_embed]);

  if (!checkoutOrder) return null;
  const isWeChat = checkoutOrder.payment_method === 'wechat_native';
  const isCard = checkoutOrder.payment_method === 'anyway_card';
  const isUSD = String(checkoutOrder.currency || '').toUpperCase() === 'USD' || isCard;
  const displayAmount = isUSD ? `$${checkoutOrder.amount_usd || '0.00'}` : `¥${checkoutOrder.amount_cny || '0.00'}`;
  const cardCheckoutHref = isCard ? safeHttpsCheckoutURL(checkoutOrder.checkout_url) : '';
  const isSuccess = checkoutOrder.status === 'success';
  const isExpired = checkoutOrder.status === 'expired';
  const isClosed = isExpired || checkoutOrder.status === 'failed';
  const qrExpired = checkoutOrder.status === 'qr_expired';
  const canPay = !isClosed && !qrExpired;
  const isSeats = checkoutOrder.modal === 'seats';

  if (isSuccess) {
    return (
      <div className='enterprise-checkout-result'>
        <CheckCircle2 className='enterprise-checkout-result-icon' aria-hidden='true' />
        <h4>
          {isCard
            ? (isSeats ? 'Payment complete. Team seats added.' : 'Payment complete. Membership active.')
            : (isSeats ? '支付成功，团队席位已扩容' : '支付成功，会员已生效')}
        </h4>
        <p>
          {checkoutOrder.description} · {isCard ? 'Paid' : '实付'} {displayAmount}
        </p>
        <div className='enterprise-modal-actions'>
          <button type='button' className='global-button' onClick={onClose}>
            {isCard ? 'Done' : '完成'}
          </button>
        </div>
      </div>
    );
  }

  return (
    <div className='enterprise-checkout-qr-panel'>
      <div className='enterprise-checkout-qr-head'>
        <span className='enterprise-checkout-qr-desc'>{checkoutOrder.description}</span>
        <strong className='enterprise-checkout-qr-amount tabular-nums'>
          {displayAmount}
        </strong>
      </div>

      <div className='enterprise-checkout-qr-stage'>
        {!canPay ? (
          <div className='enterprise-checkout-qr-expired'>
            {qrExpired
              ? (isCard ? 'Checkout link expired. If you already paid, please check the order status first.' : '付款码已到期。如已支付，请先查询订单。')
              : isExpired
                ? (isCard ? 'This order has expired.' : '订单已过期。')
                : (isCard ? 'Payment failed. Please try again.' : '订单支付失败。')}
          </div>
        ) : isCard ? (
          <div className='enterprise-checkout-qr-expired'>
            <p>A secure card checkout page has been opened in a new window.</p>
            {cardCheckoutHref && (
              <a
                className='global-button'
                href={cardCheckoutHref}
                target='_blank'
                rel='noopener noreferrer'
              >
                Open checkout page
              </a>
            )}
          </div>
        ) : checkoutOrder.opened_external ? (
          <div className='enterprise-checkout-qr-expired'>
            已在新窗口打开支付宝收银台，完成支付后返回此页即可自动同步。
          </div>
        ) : isWeChat && checkoutOrder.code_url ? (
          <div className='enterprise-checkout-wechat-box'>
            <QRCodeSVG value={checkoutOrder.code_url} size={192} includeMargin />
          </div>
        ) : alipayEmbed ? (
          <AlipayEmbedQRCode
            key={checkoutOrder.trade_no}
            embed={alipayEmbed}
            tradeNo={checkoutOrder.trade_no}
            loadingLabel='正在加载支付宝付款码…'
            title='支付宝会员付款码'
          />
        ) : (
          <div className='enterprise-checkout-qr-expired'>
            无法展示内嵌二维码，请返回重新生成付款码。
          </div>
        )}
      </div>

      {canPay && <p className='enterprise-checkout-qr-hint'>
        {isCard
          ? 'Complete payment in the checkout window, then status will sync automatically'
          : checkoutOrder.opened_external
            ? '请在新打开的支付宝页面完成支付'
            : isWeChat
              ? '请使用微信扫一扫完成支付'
              : '请使用支付宝扫一扫完成支付'}
        {countdownSec > 0 ? (isCard ? ` · ${formatCountdown(countdownSec)} left` : ` · 剩余 ${formatCountdown(countdownSec)}`) : ''}
      </p>}
      <p className='enterprise-checkout-qr-meta'>
        {isCard ? `Order ID: ${checkoutOrder.trade_no}` : `订单号：${checkoutOrder.trade_no}`}
        <br />
        {isCard
          ? 'Activates automatically after payment. Your credit wallet will not be charged.'
          : '支付成功后自动开通，不扣减个人算力余额'}
      </p>

      {modalError && (
        <p className='enterprise-membership-field-error' role='alert'>
          {modalError}
        </p>
      )}

      <div className='enterprise-modal-actions'>
        <button
          type='button'
          className='global-button secondary'
          disabled={reconciling}
          onClick={onResetOrder}
        >
          {isCard
            ? (canPay ? 'Close' : 'Start a new order')
            : (canPay ? '更换支付方式' : '返回重新下单')}
        </button>
        {!isClosed && (
          <button
            type='button'
            className='global-button'
            disabled={reconciling}
            onClick={onManualReconcile}
          >
            {isCard
              ? (reconciling ? 'Checking…' : 'I have paid — check status')
              : (reconciling ? '正在查询…' : '我已付款，立即查单')}
          </button>
        )}
      </div>
    </div>
  );
}

export default function MembershipModals({
  busy,
  modalError,
  setModalError,
  walletQuota,
  fmtQuota,
  ownedTeams,
  findOwnedTeamExtraSeats,
  isTeamOwner,
  teamDetail,
  paymentMethods = [],
  currency = 'CNY',
  checkoutOrder = null,
  checkoutCountdownSec = 0,
  checkoutReconciling = false,
  onManualReconcileOrder,
  onResetCheckoutOrder,
  onCloseCheckoutModal,
  // Subscribe modal
  subscribeModal,
  setSubscribeModal,
  subscribeCostFen,
  subscribeSeatsLocked,
  onSubmitSubscribe,
  // Create free team modal
  createTeamModalOpen = false,
  setCreateTeamModalOpen,
  createTeamName = '',
  setCreateTeamName,
  onSubmitCreateTeam,
  // Join modal
  joinModalOpen,
  setJoinModalOpen,
  joinCode,
  setJoinCode,
  onSubmitJoinTeam,
  // Transfer modal
  transferModal,
  setTransferModal,
  onSubmitTransfer,
  // Seats modal
  seatsModal,
  setSeatsModal,
  seatExpansionMaxAdd,
  seatExpansionCostFen,
  onSubmitAddSeats,
  // Rename modal
  renameModal,
  setRenameModal,
  onSubmitRenameTeam,
  // Invite modal
  inviteModal,
  setInviteModal,
  createdInvite,
  setCreatedInvite,
  onSubmitCreateInvite,
  // Member edit modal
  memberModal,
  setMemberModal,
  onClearMemberLimit,
  onSubmitEditMember,
  // Remove / leave modal
  removeTarget,
  setRemoveTarget,
  onConfirmRemoveMember,
}) {
  const statusTrigger = React.useRef(null);
  const cancelRemoval = () => {
    if (busy) return;
    if (removeTarget?.revoke) {
      statusTrigger.current = document.getElementById(`member-status-${removeTarget.user_id}`);
    }
    setRemoveTarget(null);
  };
  const hasPayMethod = paymentMethods.length > 0;
  const isUSD = String(currency || 'CNY').trim().toUpperCase() === 'USD';
  const payMethodLabel = (method) => {
    if (method === 'anyway_card') return isUSD ? 'Card' : '银行卡';
    return method === 'alipay_direct' ? '支付宝' : '微信';
  };
  const teamStudioStatus = teamDetail?.membership?.status || 'none';
  const editingLimit = memberModal?.section === 'limit';
  const teamStudioActive = teamStudioStatus === 'active';
  const teamStudioExpired = teamStudioStatus === 'expired' || teamStudioStatus === 'grace';
  const teamSeatLimit = Number(teamDetail?.membership?.seat_limit || 0);
  const teamSeatUsed = Number(
    teamDetail?.team?.cloud_sync_seat_used ?? teamDetail?.team?.seat_used ?? 0,
  );
  const teamHasFreeSeat = teamStudioActive && teamSeatUsed < teamSeatLimit;
  const ownedTeamCapReached = ownedTeams.length >= 5;

  return (
    <>
      {/* Modal 1: Subscribe / Renew Membership (Direct WeChat / Alipay QR Checkout) */}
      <Modal
        centered
        className='enterprise-membership-dialog'
        title={
          isUSD
            ? (subscribeModal?.plan?.scope === 'team' ? 'Subscribe or renew Studio' : `Subscribe or renew ${subscribeModal?.plan?.name || 'plan'}`)
            : (subscribeModal?.plan?.scope === 'team'
              ? '开通或续费 Studio'
              : `开通 / 续费 ${subscribeModal?.plan?.name || '会员'}`)
        }
        visible={!!subscribeModal}
        onCancel={() => !busy && onCloseCheckoutModal('subscribe')}
        footer={null}
        width={480}
        style={{ maxWidth: 'calc(100vw - 32px)' }}
      >
        {subscribeModal && checkoutOrder?.modal === 'subscribe' ? (
          <MembershipCheckoutQRPanel
            checkoutOrder={checkoutOrder}
            countdownSec={checkoutCountdownSec}
            reconciling={checkoutReconciling}
            modalError={modalError}
            onManualReconcile={onManualReconcileOrder}
            onResetOrder={onResetCheckoutOrder}
            onClose={() => onCloseCheckoutModal('subscribe')}
          />
        ) : subscribeModal ? (
          <form className='enterprise-membership-form' onSubmit={onSubmitSubscribe}>
            <div className='enterprise-membership-field'>
              <span className='enterprise-membership-field-label'>{isUSD ? 'Billing cycle' : '计费周期'}</span>
              <div className='enterprise-membership-segmented' role='group' aria-label={isUSD ? 'Select billing cycle' : '选择计费周期'}>
                <button
                  type='button'
                  aria-pressed={subscribeModal.billingCycle === 'monthly'}
                  className={subscribeModal.billingCycle === 'monthly' ? 'is-selected' : ''}
                  disabled={busy}
                  onClick={() =>
                    setSubscribeModal((prev) => ({ ...prev, billingCycle: 'monthly' }))
                  }
                >
                  {isUSD
                    ? `Monthly (${formatMinorCurrency(subscribeModal.plan.monthly_price_usd_cents, currency)}/mo)`
                    : `按月付（${formatMinorCurrency(subscribeModal.plan.monthly_price_fen, currency)}/月）`}
                </button>
                <button
                  type='button'
                  aria-pressed={subscribeModal.billingCycle === 'yearly'}
                  className={subscribeModal.billingCycle === 'yearly' ? 'is-selected' : ''}
                  disabled={busy}
                  onClick={() =>
                    setSubscribeModal((prev) => ({ ...prev, billingCycle: 'yearly' }))
                  }
                >
                  {isUSD
                    ? `Yearly (${formatMinorCurrency(subscribeModal.plan.yearly_price_usd_cents, currency)}/yr)`
                    : `按年付（${formatMinorCurrency(subscribeModal.plan.yearly_price_fen, currency)}/年）`}
                </button>
              </div>
            </div>

            {subscribeModal.plan.scope === 'team' && (
              <>
                {ownedTeams.length > 0 && (
                  <div className='enterprise-membership-field'>
                    <label htmlFor='sub-team-target'>开通对象</label>
                    <select
                      id='sub-team-target'
                      value={subscribeModal.teamMode === 'new' ? '__new__' : subscribeModal.teamPublicId}
                      disabled={busy}
                      onChange={(e) => {
                        const val = e.target.value;
                        setSubscribeModal((prev) => ({
                          ...prev,
                          teamMode: val === '__new__' ? 'new' : 'existing',
                          teamPublicId: val === '__new__' ? '' : val,
                          extraSeats: val === '__new__' ? 0 : findOwnedTeamExtraSeats(val),
                        }));
                      }}
                    >
                      {ownedTeams.map((t) => {
                        const isFreeTeam = !t.membership || t.membership.status === 'none';
                        return (
                          <option key={t.team.id} value={t.team.id}>
                            {isFreeTeam
                              ? `开通：${t.team.name}`
                              : `续费：${t.team.name}`}
                          </option>
                        );
                      })}
                      <option value='__new__' disabled={ownedTeamCapReached}>
                        {ownedTeamCapReached
                          ? '新建团队并开通云空间（已达 5 个上限）'
                          : '新建团队并开通云空间'}
                      </option>
                    </select>
                  </div>
                )}

                {subscribeModal.teamMode === 'new' && (
                  <div className='enterprise-membership-field'>
                    <label htmlFor='sub-team-name'>团队名称</label>
                    <input
                      id='sub-team-name'
                      maxLength={60}
                      required
                      value={subscribeModal.teamName}
                      placeholder='例如：某某影视后期工作室'
                      disabled={busy}
                      onChange={(e) =>
                        setSubscribeModal((prev) => ({ ...prev, teamName: e.target.value }))
                      }
                    />
                  </div>
                )}

                <div className='enterprise-membership-field'>
                  <label htmlFor='sub-extra-seats'>额外增购席位（基础含 {subscribeModal.plan.included_seats} 席）</label>
                  <input
                    id='sub-extra-seats'
                    type='number'
                    min={0}
                    max={Math.max(0, Number(subscribeModal.plan.max_seats || 200) - Number(subscribeModal.plan.included_seats || 5))}
                    value={subscribeModal.extraSeats}
                    disabled={busy || subscribeSeatsLocked}
                    onChange={(e) =>
                      setSubscribeModal((prev) => ({
                        ...prev,
                        extraSeats: Math.max(0, Math.floor(Number(e.target.value) || 0)),
                      }))
                    }
                  />
                  <p className='enterprise-membership-field-hint'>
                    本次生效总席位：{Number(subscribeModal.plan.included_seats || 5) + Number(subscribeModal.extraSeats || 0)} 人
                    {subscribeSeatsLocked
                      ? '（当前套餐仍在有效期内，续费自动保持现有额外席位；如需新增请使用「增购席位」）'
                      : ''}
                  </p>
                </div>
              </>
            )}

            <PaymentMethodPicker
              paymentMethods={paymentMethods}
              value={subscribeModal.paymentMethod}
              disabled={busy}
              currency={currency}
              onChange={(method) =>
                setSubscribeModal((prev) => ({ ...prev, paymentMethod: method }))
              }
            />

            <div className='enterprise-membership-price-box'>
              <div className='enterprise-membership-price-row is-total'>
                <span>{isUSD ? 'Amount due' : '本次独立应付金额'}</span>
                <span className='tabular-nums'>{formatMinorCurrency(subscribeCostFen, currency)}</span>
              </div>
              <div className='enterprise-membership-price-row'>
                <span>{isUSD ? 'Billing' : '扣费方式'}</span>
                <span>{isUSD ? 'One-time card payment; does not deduct compute credit' : '单次扫码支付，不扣算力余额、无自动续费'}</span>
              </div>
            </div>

            {modalError && (
              <p className='enterprise-membership-field-error' role='alert'>
                {modalError}
              </p>
            )}

            <div className='enterprise-modal-actions'>
              <button
                type='button'
                className='global-button secondary'
                disabled={busy}
                onClick={() => onCloseCheckoutModal('subscribe')}
              >
                {isUSD ? 'Cancel' : '取消'}
              </button>
              <button
                type='submit'
                className='global-button'
                disabled={busy || !hasPayMethod || !subscribeModal.paymentMethod}
              >
                {busy
                  ? (subscribeModal.paymentMethod === 'anyway_card' ? 'Opening checkout…' : '正在生成付款码…')
                  : subscribeModal.paymentMethod === 'anyway_card'
                    ? `Pay ${formatMinorCurrency(subscribeCostFen, currency)} by Card`
                    : `生成${payMethodLabel(subscribeModal.paymentMethod)}付款码 ${formatMinorCurrency(subscribeCostFen, currency)}`}
              </button>
            </div>
          </form>
        ) : null}
      </Modal>

      {/* Modal 1b: Create Free Team */}
      <Modal
        centered
        className='enterprise-membership-dialog'
        title='免费创建团队'
        visible={Boolean(createTeamModalOpen)}
        onCancel={() => !busy && setCreateTeamModalOpen?.(false)}
        footer={null}
        width={440}
        style={{ maxWidth: 'calc(100vw - 32px)' }}
      >
        <form className='enterprise-membership-form' onSubmit={onSubmitCreateTeam}>
          <div className='enterprise-membership-field'>
            <label htmlFor='team-create-name'>团队名称</label>
            <input
              id='team-create-name'
              autoFocus
              maxLength={60}
              required
              value={createTeamName}
              placeholder='例如：某某影视后期工作室'
              disabled={busy}
              onChange={(e) => {
                setCreateTeamName?.(e.target.value);
                setModalError('');
              }}
            />
            <p className='enterprise-membership-field-hint'>
              创建团队与共享算力池完全免费（单账号最多创建 5 个团队，单团队最多 100 名成员）。需要云端同步画布时，可随时按需开通 Studio 云空间并分配席位。
            </p>
          </div>
          {modalError && (
            <p className='enterprise-membership-field-error' role='alert'>
              {modalError}
            </p>
          )}
          <div className='enterprise-modal-actions'>
            <button
              type='button'
              className='global-button secondary'
              disabled={busy}
              onClick={() => setCreateTeamModalOpen?.(false)}
            >
              取消
            </button>
            <button type='submit' className='global-button' disabled={busy || !createTeamName.trim()}>
              {busy ? '创建中…' : '立即创建'}
            </button>
          </div>
        </form>
      </Modal>

      {/* Modal 2: Join Team via Invite Code */}
      <Modal
        centered
        className='enterprise-membership-dialog'
        title='加入团队'
        visible={joinModalOpen}
        onCancel={() => !busy && setJoinModalOpen(false)}
        footer={null}
        width={440}
        style={{ maxWidth: 'calc(100vw - 32px)' }}
      >
        <form className='enterprise-membership-form' onSubmit={onSubmitJoinTeam}>
          <div className='enterprise-membership-field'>
            <label htmlFor='team-join-code'>团队邀请码</label>
            <input
              id='team-join-code'
              autoFocus
              required
              value={joinCode}
              placeholder='粘贴管理员发给你的邀请码，例如 btv_inv_...'
              disabled={busy}
              onChange={(e) => {
                setJoinCode(e.target.value);
                setModalError('');
              }}
            />
            <p className='enterprise-membership-field-hint'>
              加入团队后，可创建团队专属 API Key，并在客户端云同步弹窗切换进入团队空间。
            </p>
          </div>
          {modalError && (
            <p className='enterprise-membership-field-error' role='alert'>
              {modalError}
            </p>
          )}
          <div className='enterprise-modal-actions'>
            <button
              type='button'
              className='global-button secondary'
              disabled={busy}
              onClick={() => setJoinModalOpen(false)}
            >
              取消
            </button>
            <button type='submit' className='global-button' disabled={busy || !joinCode.trim()}>
              {busy ? '正在加入…' : '加入团队'}
            </button>
          </div>
        </form>
      </Modal>

      {/* Modal 3: Wallet Transfer */}
      <Modal
        centered
        className='enterprise-membership-dialog'
        title={transferModal?.direction === 'to_team' ? '转入团队共享余额池' : '退回至个人账户余额'}
        visible={!!transferModal}
        onCancel={() => !busy && setTransferModal(null)}
        footer={null}
        width={440}
        style={{ maxWidth: 'calc(100vw - 32px)' }}
      >
        {transferModal && (
          <form className='enterprise-membership-form' onSubmit={onSubmitTransfer}>
            <div className='enterprise-membership-price-box'>
              <div className='enterprise-membership-price-row'>
                <span>个人账户余额</span>
                <span>{fmtQuota(walletQuota)}</span>
              </div>
              <div className='enterprise-membership-price-row'>
                <span>团队共享余额</span>
                <span>{fmtQuota(teamDetail?.team?.quota)}</span>
              </div>
            </div>
            <div className='enterprise-membership-field'>
              <label htmlFor='team-transfer-amount'>
                {transferModal.direction === 'to_team' ? '转入金额（人民币）' : '退回金额（人民币）'}
              </label>
              <input
                id='team-transfer-amount'
                inputMode='decimal'
                autoFocus
                required
                value={transferModal.amountCNY}
                placeholder='例如：500'
                disabled={busy}
                onChange={(e) => {
                  setTransferModal((prev) => ({ ...prev, amountCNY: e.target.value }));
                  setModalError('');
                }}
              />
            </div>
            <div className='enterprise-membership-field'>
              <label htmlFor='team-transfer-note'>备注（可选）</label>
              <input
                id='team-transfer-note'
                maxLength={120}
                value={transferModal.note}
                placeholder='例如：12 月项目预算'
                disabled={busy}
                onChange={(e) =>
                  setTransferModal((prev) => ({ ...prev, note: e.target.value }))
                }
              />
            </div>
            {modalError && (
              <p className='enterprise-membership-field-error' role='alert'>
                {modalError}
              </p>
            )}
            <div className='enterprise-modal-actions'>
              <button
                type='button'
                className='global-button secondary'
                disabled={busy}
                onClick={() => setTransferModal(null)}
              >
                取消
              </button>
              <button type='submit' className='global-button' disabled={busy}>
                {busy ? '处理中…' : transferModal.direction === 'to_team' ? '确认转入' : '确认退回'}
              </button>
            </div>
          </form>
        )}
      </Modal>

      {/* Modal 4: Add Seats (Direct WeChat / Alipay QR Checkout) */}
      <Modal
        centered
        className='enterprise-membership-dialog'
        title={isUSD ? 'Add team seats' : '增购团队席位'}
        visible={!!seatsModal}
        onCancel={() => !busy && onCloseCheckoutModal('seats')}
        footer={null}
        width={460}
        style={{ maxWidth: 'calc(100vw - 32px)' }}
      >
        {seatsModal && checkoutOrder?.modal === 'seats' ? (
          <MembershipCheckoutQRPanel
            checkoutOrder={checkoutOrder}
            countdownSec={checkoutCountdownSec}
            reconciling={checkoutReconciling}
            modalError={modalError}
            onManualReconcile={onManualReconcileOrder}
            onResetOrder={onResetCheckoutOrder}
            onClose={() => onCloseCheckoutModal('seats')}
          />
        ) : seatsModal ? (
          <form className='enterprise-membership-form' onSubmit={onSubmitAddSeats}>
            <div className='enterprise-membership-field'>
              <label htmlFor='team-add-seats'>{isUSD ? 'Additional seats' : '新增席位数量'}</label>
              <input
                id='team-add-seats'
                type='number'
                min={1}
                max={seatExpansionMaxAdd}
                value={seatsModal.addSeats}
                disabled={busy}
                onChange={(e) => {
                  setSeatsModal((prev) => ({
                    ...prev,
                    addSeats: Math.max(
                      1,
                      Math.min(seatExpansionMaxAdd, Math.floor(Number(e.target.value) || 1)),
                    ),
                  }));
                  setModalError('');
                }}
              />
              <p className='enterprise-membership-field-hint'>
                {isUSD
                  ? 'Prorated for the remaining billing cycle (every 30 days counts as 1 month, capped at the annual seat rate).'
                  : '按当前套餐剩余周期计费（每 30 天为一个月，年付套餐不超过单席位年付价格）。'}
              </p>
            </div>

            <PaymentMethodPicker
              paymentMethods={paymentMethods}
              value={seatsModal.paymentMethod}
              disabled={busy}
              currency={currency}
              onChange={(method) =>
                setSeatsModal((prev) => ({ ...prev, paymentMethod: method }))
              }
            />

            <div className='enterprise-membership-price-box'>
              <div className='enterprise-membership-price-row is-total'>
                <span>{isUSD ? 'Amount due' : '本次独立应付金额'}</span>
                <span className='tabular-nums'>{formatMinorCurrency(seatExpansionCostFen, currency)}</span>
              </div>
              <div className='enterprise-membership-price-row'>
                <span>{isUSD ? 'Billing' : '扣费方式'}</span>
                <span>{isUSD ? 'One-time card payment; does not deduct compute credit' : '单次扫码支付，不扣算力余额'}</span>
              </div>
            </div>
            {modalError && (
              <p className='enterprise-membership-field-error' role='alert'>
                {modalError}
              </p>
            )}
            <div className='enterprise-modal-actions'>
              <button
                type='button'
                className='global-button secondary'
                disabled={busy}
                onClick={() => onCloseCheckoutModal('seats')}
              >
                {isUSD ? 'Cancel' : '取消'}
              </button>
              <button
                type='submit'
                className='global-button'
                disabled={busy || !hasPayMethod || !seatsModal.paymentMethod}
              >
                {busy
                  ? (seatsModal.paymentMethod === 'anyway_card' ? 'Opening checkout…' : '正在生成付款码…')
                  : seatsModal.paymentMethod === 'anyway_card'
                    ? `Pay ${formatMinorCurrency(seatExpansionCostFen, currency)} by Card`
                    : `生成${payMethodLabel(seatsModal.paymentMethod)}付款码 ${formatMinorCurrency(seatExpansionCostFen, currency)}`}
              </button>
            </div>
          </form>
        ) : null}
      </Modal>

      {/* Modal 5: Rename Team */}
      <Modal
        centered
        className='enterprise-membership-dialog'
        title='修改团队名称'
        visible={!!renameModal}
        onCancel={() => !busy && setRenameModal(null)}
        footer={null}
        width={420}
        style={{ maxWidth: 'calc(100vw - 32px)' }}
      >
        {renameModal && (
          <form className='enterprise-membership-form' onSubmit={onSubmitRenameTeam}>
            <div className='enterprise-membership-field'>
              <label htmlFor='team-rename-input'>新团队名称</label>
              <input
                id='team-rename-input'
                autoFocus
                maxLength={60}
                required
                value={renameModal.name}
                disabled={busy}
                onChange={(e) => {
                  setRenameModal({ name: e.target.value });
                  setModalError('');
                }}
              />
            </div>
            {modalError && (
              <p className='enterprise-membership-field-error' role='alert'>
                {modalError}
              </p>
            )}
            <div className='enterprise-modal-actions'>
              <button
                type='button'
                className='global-button secondary'
                disabled={busy}
                onClick={() => setRenameModal(null)}
              >
                取消
              </button>
              <button type='submit' className='global-button' disabled={busy}>
                {busy ? '保存中…' : '保存'}
              </button>
            </div>
          </form>
        )}
      </Modal>

      {/* Modal 6: Create Invite */}
      <Modal
        centered
        className='enterprise-membership-dialog'
        title={createdInvite ? '邀请码已生成' : '生成团队邀请码'}
        visible={!!inviteModal}
        onCancel={() => {
          if (busy) return;
          setInviteModal(null);
          setCreatedInvite(null);
        }}
        footer={null}
        width={480}
        style={{ maxWidth: 'calc(100vw - 32px)' }}
      >
        {createdInvite ? (
          <div className='enterprise-membership-form'>
            <p className='enterprise-membership-field-hint'>
              请立即复制并发送给需要加入的成员。出于安全保护，关闭此窗口后将无法再次查看完整邀请码。
            </p>
            <div className='enterprise-invite-code-box'>
              <code>{createdInvite.code}</code>
              <button
                type='button'
                className='global-row-action'
                onClick={async () => {
                  if (await copyText(createdInvite.code)) {
                    showSuccess('邀请码已复制');
                  }
                }}
              >
                <Copy aria-hidden='true' />
                复制
              </button>
            </div>
            <div className='enterprise-modal-actions'>
              <button
                type='button'
                className='global-button'
                onClick={() => {
                  setInviteModal(null);
                  setCreatedInvite(null);
                }}
              >
                我已复制，关闭
              </button>
            </div>
          </div>
        ) : inviteModal ? (
          <form className='enterprise-membership-form' onSubmit={onSubmitCreateInvite}>
            {isTeamOwner && (
              <div className='enterprise-membership-field'>
                <label htmlFor='invite-role'>成员默认角色</label>
                <select
                  id='invite-role'
                  value={inviteModal.role}
                  disabled={busy}
                  onChange={(e) =>
                    setInviteModal((prev) => ({ ...prev, role: e.target.value }))
                  }
                >
                  <option value='member'>成员（仅使用团队算力池与云空间）</option>
                  <option value='admin'>管理员（可管理普通成员与邀请）</option>
                </select>
              </div>
            )}
            <div className='enterprise-membership-field'>
              <label htmlFor='invite-limit-mode'>成员预设算力消费上限</label>
              <select
                id='invite-limit-mode'
                value={inviteModal.limitMode}
                disabled={busy}
                onChange={(e) => {
                  setInviteModal((prev) => ({ ...prev, limitMode: e.target.value }));
                  setModalError('');
                }}
              >
                <option value='unlimited'>不限额（直接使用团队共享池）</option>
                <option value='monthly'>按月限额（每月 1 日重置）</option>
                <option value='total'>累计总上限</option>
              </select>
            </div>
            {inviteModal.limitMode !== 'unlimited' && (
              <div className='enterprise-membership-field'>
                <label htmlFor='invite-limit-cny'>算力上限金额（人民币）</label>
                <input
                  id='invite-limit-cny'
                  inputMode='decimal'
                  required
                  value={inviteModal.spendLimitCNY}
                  placeholder='例如：200'
                  disabled={busy}
                  onChange={(e) => {
                    setInviteModal((prev) => ({ ...prev, spendLimitCNY: e.target.value }));
                    setModalError('');
                  }}
                />
              </div>
            )}
            <div className='enterprise-membership-field'>
              <label className='enterprise-checkbox-row' htmlFor='invite-cloud-sync'>
                <input
                  id='invite-cloud-sync'
                  type='checkbox'
                  checked={Boolean(inviteModal.cloudSyncEnabled)}
                  disabled={busy || !teamHasFreeSeat}
                  onChange={(e) => {
                    setInviteModal((prev) => ({ ...prev, cloudSyncEnabled: e.target.checked }));
                    setModalError('');
                  }}
                />
                <span>成员加入时自动分配 1 个云同步席位</span>
              </label>
              <p className='enterprise-membership-field-hint'>
                {teamStudioExpired
                  ? '当前团队云空间已进入宽限期或已到期，续费生效后才能为新邀请自动分配云同步席位；成员加入后仍可正常使用共享算力池。'
                  : !teamStudioActive
                    ? '当前团队尚未开通 Studio 云空间，成员加入后可正常使用团队共享算力池。'
                    : teamHasFreeSeat
                      ? `当前可用云同步席位：${teamSeatLimit - teamSeatUsed} / ${teamSeatLimit}（勾选后若接受时席位已满，成员仍可正常加入算力池）`
                      : `当前云同步席位已用完（${teamSeatUsed} / ${teamSeatLimit}），成员仍可免费加入共享算力池，稍后可回收或增购席位。`}
              </p>
            </div>
            {inviteModal.cloudSyncEnabled && (
              <div className='enterprise-membership-field'>
                <label htmlFor='invite-storage-gb'>成员预设云空间上限（GB，留空表示共用团队池）</label>
                <input
                  id='invite-storage-gb'
                  inputMode='decimal'
                  value={inviteModal.storageLimitGB}
                  placeholder='留空 = 不设单独上限，共用团队云空间'
                  disabled={busy}
                  onChange={(e) => {
                    setInviteModal((prev) => ({ ...prev, storageLimitGB: e.target.value }));
                    setModalError('');
                  }}
                />
              </div>
            )}
            <div className='enterprise-membership-field-row'>
              <div className='enterprise-membership-field'>
                <label htmlFor='invite-max-uses'>最多可用人数（1–50）</label>
                <input
                  id='invite-max-uses'
                  type='number'
                  min={1}
                  max={50}
                  value={inviteModal.maxUses}
                  disabled={busy}
                  onChange={(e) =>
                    setInviteModal((prev) => ({ ...prev, maxUses: e.target.value }))
                  }
                />
              </div>
              <div className='enterprise-membership-field'>
                <label htmlFor='invite-expires-days'>有效天数（1–30 天）</label>
                <input
                  id='invite-expires-days'
                  type='number'
                  min={1}
                  max={30}
                  value={inviteModal.expiresInDays}
                  disabled={busy}
                  onChange={(e) =>
                    setInviteModal((prev) => ({ ...prev, expiresInDays: e.target.value }))
                  }
                />
              </div>
            </div>
            <div className='enterprise-membership-field'>
              <label htmlFor='invite-note'>备注（可选）</label>
              <input
                id='invite-note'
                maxLength={100}
                value={inviteModal.note}
                placeholder='例如：剪辑组新同事'
                disabled={busy}
                onChange={(e) =>
                  setInviteModal((prev) => ({ ...prev, note: e.target.value }))
                }
              />
            </div>
            {modalError && (
              <p className='enterprise-membership-field-error' role='alert'>
                {modalError}
              </p>
            )}
            <div className='enterprise-modal-actions'>
              <button
                type='button'
                className='global-button secondary'
                disabled={busy}
                onClick={() => setInviteModal(null)}
              >
                取消
              </button>
              <button type='submit' className='global-button' disabled={busy}>
                {busy ? '生成中…' : '生成邀请码'}
              </button>
            </div>
          </form>
        ) : null}
      </Modal>

      {/* Modal 7: Edit Member (Role / Freeze / Spend Limit / Storage Cap) */}
      <Modal
        centered
        className='enterprise-membership-dialog'
        title={`${editingLimit ? '调整消费上限' : '编辑成员权限'}：${memberModal?.member?.display_name || memberModal?.member?.username || ''}`}
        visible={!!memberModal}
        onCancel={() => !busy && setMemberModal(null)}
        footer={null}
        width={480}
        style={{ maxWidth: 'calc(100vw - 32px)' }}
      >
        {memberModal && (
          <form className='enterprise-membership-form' onSubmit={onSubmitEditMember}>
            {editingLimit ? (
              <>
                <div className='enterprise-membership-field'>
                  <label htmlFor='member-edit-limit-mode'>算力消费上限模式</label>
                  <select
                    id='member-edit-limit-mode'
                    value={memberModal.limitMode}
                    disabled={busy}
                    onChange={(e) => {
                      if (e.target.value === 'unlimited') {
                        onClearMemberLimit(memberModal.member);
                        return;
                      }
                      setMemberModal((prev) => ({ ...prev, limitMode: e.target.value }));
                      setModalError('');
                    }}
                  >
                    <option value='unlimited'>不限额（直接使用团队共享池）</option>
                    <option value='monthly'>按月限额（每月 1 日自动重置）</option>
                    <option value='total'>累计总上限</option>
                  </select>
                </div>
                <div className='enterprise-membership-field'>
                  <label htmlFor='member-edit-limit-cny'>算力上限金额（人民币）</label>
                  <input
                    id='member-edit-limit-cny'
                    inputMode='decimal'
                    required
                    value={memberModal.spendLimitCNY}
                    placeholder='例如：300'
                    disabled={busy}
                    onChange={(e) => {
                      setMemberModal((prev) => ({ ...prev, spendLimitCNY: e.target.value }));
                      setModalError('');
                    }}
                  />
                </div>
                <p className='enterprise-membership-field-hint'>
                  本月已用 {memberModal.member.month_used_quota == null ? '—' : fmtQuota(memberModal.member.month_used_quota)}
                  {' · '}累计已用 {memberModal.member.total_used_quota == null ? '—' : fmtQuota(memberModal.member.total_used_quota)}
                </p>
              </>
            ) : (
              <>
                {isTeamOwner && (
                  <div className='enterprise-membership-field'>
                    <label htmlFor='member-edit-role'>角色</label>
                    <select
                      id='member-edit-role'
                      value={memberModal.role}
                      disabled={busy}
                      onChange={(e) =>
                        setMemberModal((prev) => ({ ...prev, role: e.target.value }))
                      }
                    >
                      <option value='member'>成员</option>
                      <option value='admin'>管理员</option>
                    </select>
                  </div>
                )}
                {teamStudioActive && (
                  <div className='enterprise-membership-field'>
                    <label htmlFor='member-edit-storage-gb'>云空间个人上限（GB，留空或填 0 表示共用团队池）</label>
                    <input
                      id='member-edit-storage-gb'
                      inputMode='decimal'
                      value={memberModal.storageLimitGB}
                      placeholder='留空 = 不设单独上限，共用团队云空间'
                      disabled={busy}
                      onChange={(e) => {
                        setMemberModal((prev) => ({ ...prev, storageLimitGB: e.target.value }));
                        setModalError('');
                      }}
                    />
                    <p className='enterprise-membership-field-hint'>
                      该成员当前在团队云空间已上传：{formatBytes(memberModal.member?.storage_used_bytes || 0)}
                    </p>
                  </div>
                )}
              </>
            )}
            {modalError && (
              <p className='enterprise-membership-field-error' role='alert'>
                {modalError}
              </p>
            )}
            <div className='enterprise-modal-actions'>
              <button
                type='button'
                className='global-button secondary'
                disabled={busy}
                onClick={() => setMemberModal(null)}
              >
                取消
              </button>
              <button type='submit' className='global-button' disabled={busy}>
                {busy ? '保存中…' : '保存设置'}
              </button>
            </div>
          </form>
        )}
      </Modal>

      {/* Modal 8: Confirm Remove / Leave Member */}
      <Modal
        centered
        className='enterprise-membership-dialog'
        title={removeTarget?.revoke ? '注销团队成员资格？' : removeTarget?.isSelf ? '确认退出团队' : '确认移除成员'}
        visible={!!removeTarget}
        onCancel={cancelRemoval}
        afterClose={() => {
          statusTrigger.current?.focus({ preventScroll: true });
          statusTrigger.current = null;
        }}
        footer={null}
        width={420}
        style={{ maxWidth: 'calc(100vw - 32px)' }}
      >
        {removeTarget && (
          <div className='enterprise-membership-form'>
            <p>
              {removeTarget.revoke
                ? `「${removeTarget.name}」将立即失去「${removeTarget.teamName}」的算力和云空间访问权限。`
                : removeTarget.isSelf
                ? `退出「${removeTarget.name}」后，你的团队 API Key 与团队云空间访问权将立即停止，个人云空间和本地文件不受影响。`
                : `移除「${removeTarget.name}」后，该成员将立即失去团队算力池与团队云空间访问权，之后可重新邀请。`}
              {!removeTarget.isSelf && removeTarget.hasSeat && '同时释放 1 个云同步席位。'}
            </p>
            {removeTarget.revoke && (
              <p><strong>注销后无法恢复，该账号也无法重新加入此团队。</strong>如需临时暂停访问，请选择「停用」。</p>
            )}
            {modalError && (
              <p className='enterprise-membership-field-error' role='alert'>
                {modalError}
              </p>
            )}
            <div className='enterprise-modal-actions'>
              <button
                type='button'
                className='global-button secondary'
                disabled={busy}
                onClick={cancelRemoval}
              >
                取消
              </button>
              <button
                type='button'
                className='global-button danger'
                disabled={busy}
                onClick={onConfirmRemoveMember}
              >
                {busy ? '处理中…' : removeTarget.revoke ? '确认注销' : removeTarget.isSelf ? '确认退出' : '确认移除'}
              </button>
            </div>
          </div>
        )}
      </Modal>
    </>
  );
}
