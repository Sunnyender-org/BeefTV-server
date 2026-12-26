import { RiWechatPayFill, RiAlipayFill, RiBankCardLine } from 'react-icons/ri';
import { QRCodeSVG } from 'qrcode.react';
import FeedbackState from '../../../components/workspace/FeedbackState';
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

import React, { useEffect, useRef, useState } from 'react';
import { API, renderQuota } from './runtime';
import { isBeefTVSite } from '../../../helpers/site-brand';
import { normalizePageItems } from './global-console-state';
import {
  enterpriseRequest,
  enterpriseFetch,
  parseJsonResponse,
} from '../enterprise-api';
import '../../GlobalConsole/global-console.css';
import {
  openPaymentWindow,
  submitPaymentWindow,
} from '../../../components/topup/paymentWindow';
import {
  getTopupAutoReconcileDelayMs,
  resolveTopupReconcileResponse,
} from '../../../components/topup/paymentReconcile';
import AlipayEmbedQRCode, {
  resolveAllowedAlipayGatewayURL,
  validateAlipayEmbedForm,
} from '../../../components/topup/AlipayEmbedQRCode';
import './enterprise-wallet.css';
import EnterpriseContact from '../EnterpriseContact';
import { useTranslation } from 'react-i18next';

const INLINE_QR_RECONCILE_INITIAL_DELAY_MS = 20000;
const INLINE_QR_RECONCILE_DEFAULT_RETRY_SEC = 20;
const INLINE_QR_MAX_POLL_MS = 30 * 60 * 1000;
const ANYWAY_AUTO_RECONCILE_MAX_ATTEMPTS = 45;
const ANYWAY_RECONCILE_MIN_GAP_MS = 21000;

function isMobileWalletViewport() {
  if (typeof window === 'undefined') return false;
  if (typeof window.matchMedia === 'function' && window.matchMedia('(pointer: coarse)').matches) {
    return true;
  }
  return typeof window.innerWidth === 'number' && window.innerWidth > 0 && window.innerWidth <= 767;
}

// The gateway's domestic Epay API returns its legacy signed form envelope.
async function epay(path, body) {
  const response = await enterpriseFetch(path, {
    method: 'POST',
    body: JSON.stringify(body),
  });
  const result = await parseJsonResponse(response, {
    fallbackMessage: '付款请求未完成，请稍后重试。',
  });
  if (!response.ok || result.message !== 'success') {
    const error = new Error(
      typeof result.data === 'string'
        ? result.data
        : result.message || '付款请求未完成',
    );
    error.status = response.status;
    throw error;
  }
  return result;
}
export default function EnterpriseWallet() {
  const { t } = useTranslation();
  const [user, setUser] = useState(null),
    [info, setInfo] = useState(null),
    [infoLoading, setInfoLoading] = useState(true),
    [infoError, setInfoError] = useState(''),
    [orders, setOrders] = useState([]),
    [ordersLoading, setOrdersLoading] = useState(true),
    [ordersLoaded, setOrdersLoaded] = useState(false),
    [ordersError, setOrdersError] = useState(''),
    [amount, setAmount] = useState('50'),
    [cardAmount, setCardAmount] = useState('10'),
    [method, setMethod] = useState(''),
    [quote, setQuote] = useState(''),
    [busy, setBusy] = useState(false),
    [error, setError] = useState(''),
    [notice, setNotice] = useState('');
  const mounted = useRef(false),
    refreshing = useRef(null),
    paying = useRef(false),
    infoLoadSeq = useRef(0),
    ordersLoadedRef = useRef(false);
  const [activeMethod, setActiveMethod] = useState('');
  const [cardRetry, setCardRetry] = useState(null);
  const [checkoutAttempt, setCheckoutAttempt] = useState(0);
  const [activeOrder, setActiveOrder] = useState('');
  const [inlineQr, setInlineQr] = useState(null);
  const [qrReconciling, setQrReconciling] = useState(false);
  const [cardReconcilingTradeNo, setCardReconcilingTradeNo] = useState('');
  const [cardFeedback, setCardFeedback] = useState(null);
  const [copiedTradeNo, setCopiedTradeNo] = useState('');
  const inlineQrExpiryRef = useRef(0);
  const lastCardReconcileAtRef = useRef(0);
  const cardReconcileInFlightRef = useRef(false);
  const cardAutoTimerRef = useRef(null);
  const paySectionRef = useRef(null);
  const returnOrder = useRef(new URLSearchParams(location.search).get('order_id') || '');
  async function loadInfo({ forceRefresh = false } = {}) {
    const seq = ++infoLoadSeq.current;
    setInfoLoading(true);
    setInfoError('');
    try {
      const { data } = await API.get(
        '/api/user/topup/info',
        forceRefresh ? { forceRefresh: true } : undefined,
      );
      if (!mounted.current || seq !== infoLoadSeq.current) return;
      const walletInfo = data?.data;
      if (!walletInfo || typeof walletInfo !== 'object') {
        throw new Error('读取钱包失败，请稍后重试。');
      }
      setInfo(walletInfo);
      setMethod(
        (prev) =>
          prev ||
          (walletInfo.enable_online_topup && walletInfo.pay_methods?.[0]?.type) ||
          (walletInfo.enable_anyway_topup ? 'card' : ''),
      );
    } catch (e) {
      if (!mounted.current || seq !== infoLoadSeq.current) return;
      setInfoError(e?.message || '读取钱包失败，请稍后重试。');
    } finally {
      if (mounted.current && seq === infoLoadSeq.current) {
        setInfoLoading(false);
      }
    }
  }
  async function refresh() {
    if (refreshing.current) return refreshing.current;
    if (!ordersLoadedRef.current) {
      setOrdersLoading(true);
      setOrdersError('');
    }
    refreshing.current = (async () => {
      // Read the committed order before reading its resulting wallet balance.
      const o = await API.get('/api/user/topup/self?p=1&page_size=30', {
        forceRefresh: true,
      });
      const u = await API.get('/api/user/self', { forceRefresh: true });
      if (!mounted.current) return;
      const freshOrders = normalizePageItems(o.data.data);
      setOrders(freshOrders);
      ordersLoadedRef.current = true;
      setOrdersLoaded(true);
      setOrdersError('');
      if (returnOrder.current) {
        const returned = freshOrders.find(order => order.trade_no === returnOrder.current);
        if (returned) {
          if (returned.status === 'pending') {
            setActiveOrder(returned.trade_no);
            setActiveMethod(returned.payment_method);
          }
          returnOrder.current = '';
        }
      }
      setUser(u.data.data);
    })()
      .catch((e) => {
        if (mounted.current && !ordersLoadedRef.current) {
          setOrdersError(e?.message || '读取订单明细失败，请稍后重试。');
        }
        throw e;
      })
      .finally(() => {
        refreshing.current = null;
        if (mounted.current) setOrdersLoading(false);
      });
    return refreshing.current;
  }
  function reloadWallet() {
    setError('');
    loadInfo({ forceRefresh: true });
    refresh().catch(() => {});
  }
  useEffect(() => {
    mounted.current = true;
    refresh().catch(() => {});
    loadInfo();
    return () => {
      mounted.current = false;
    };
  }, []);
  const card = method === 'card';
  const wechatNative = method === 'wechat_native';
  const alipayDirect = method === 'alipay_direct';
  const methods = [
    ...(info?.enable_online_topup ? info.pay_methods || [] : []),
    ...(info?.enable_anyway_topup ? [{ type: 'card', name: '国际银行卡' }] : []),
  ];
  const selectedMethodInfo = methods.find((item) => item.type === method);
  const directMethodMinTopUp =
    wechatNative || alipayDirect ? Number(selectedMethodInfo?.min_topup) : NaN;
  const hasPending = orders.some((o) => o.status === 'pending');

  function applyCardReconcileResult(tradeNo, data) {
    if (data?.status === 'success') {
      setActiveOrder((prev) => (prev === tradeNo ? '' : prev));
      setCardRetry((prev) => (prev?.tradeNo === tradeNo ? null : prev));
      setCardFeedback({ tradeNo, kind: 'success', message: '充值已到账，余额已更新。' });
      setError('');
      setNotice('充值已到账');
      return 'success';
    }
    if (data?.status === 'expired' || data?.status === 'failed') {
      setActiveOrder((prev) => (prev === tradeNo ? '' : prev));
      setCardRetry((prev) => (prev?.tradeNo === tradeNo ? null : prev));
      const msg = '该笔国际银行卡订单已过期或未完成，如未扣款请重新发起充值。';
      setCardFeedback({ tradeNo, kind: 'error', message: msg });
      setNotice('');
      setError(msg);
      return 'terminal';
    }
    return 'pending';
  }

  function applyInlineQrOrderTerminalState(tradeNo, status, qrMethod) {
    if (!tradeNo) return false;
    if (status === 'success') {
      setInlineQr((prev) => (prev?.tradeNo === tradeNo ? null : prev));
      setActiveOrder((prev) => (prev === tradeNo ? '' : prev));
      inlineQrExpiryRef.current = 0;
      setError('');
      setNotice('充值已到账');
      return true;
    }
    if (status === 'expired' || status === 'failed') {
      setInlineQr((prev) => (prev?.tradeNo === tradeNo ? null : prev));
      setActiveOrder((prev) => (prev === tradeNo ? '' : prev));
      inlineQrExpiryRef.current = 0;
      setNotice('');
      setError(
        qrMethod === 'alipay_direct'
          ? '支付宝订单已过期或已关闭，请重新发起充值。'
          : '微信支付订单已过期或已关闭，请重新发起充值。',
      );
      return true;
    }
    return false;
  }

  function closeInlineQr() {
    const closedTradeNo = inlineQr?.tradeNo;
    setInlineQr(null);
    inlineQrExpiryRef.current = 0;
    if (closedTradeNo) {
      setActiveOrder((prev) => (prev === closedTradeNo ? '' : prev));
    }
  }

  useEffect(() => {
    if (!inlineQr?.tradeNo) return;
    const matched = orders.find((o) => o.trade_no === inlineQr.tradeNo);
    if (!matched) return;
    applyInlineQrOrderTerminalState(inlineQr.tradeNo, matched.status, inlineQr.method);
  }, [orders, inlineQr]);
  useEffect(() => {
    let attempts = 0;
    const check = () => {
      if (document.visibilityState === 'hidden') return;
      refresh().catch((e) => {
        if (mounted.current && ordersLoadedRef.current) setError(e.message);
      });
    };
    const resume = () => {
      attempts = 0;
      check();
    };
    const timer = hasPending
      ? setInterval(() => {
          if (document.visibilityState !== 'hidden' && attempts++ < 60) check();
        }, 5000)
      : null;
    window.addEventListener('focus', resume);
    document.addEventListener('visibilitychange', resume);
    return () => {
      clearInterval(timer);
      window.removeEventListener('focus', resume);
      document.removeEventListener('visibilitychange', resume);
    };
  }, [hasPending, activeOrder, checkoutAttempt]);
  useEffect(() => {
    if (!activeOrder) return;
    let cancelled = false,
      timer,
      attempts = 0;
    if (
      activeMethod === 'wechat_native' ||
      (activeMethod === 'alipay_direct' && inlineQr?.tradeNo === activeOrder)
    ) {
      const reconcilePath =
        activeMethod === 'alipay_direct'
          ? '/api/payments/enterprise/alipay/reconcile'
          : '/api/payments/enterprise/wechat/reconcile';
      const deadlineMs =
        inlineQrExpiryRef.current > Date.now()
          ? inlineQrExpiryRef.current
          : Date.now() + INLINE_QR_MAX_POLL_MS;
      const reconcileInlineQr = async () => {
        if (document.visibilityState === 'hidden') {
          if (Date.now() < deadlineMs) {
            timer = setTimeout(reconcileInlineQr, 5000);
          }
          return;
        }
        const expiredBeforeCall = Date.now() >= deadlineMs;
        let retrySec = INLINE_QR_RECONCILE_DEFAULT_RETRY_SEC;
        try {
          const data = await enterpriseRequest(reconcilePath, {
            method: 'POST',
            body: JSON.stringify({ trade_no: activeOrder }),
          });
          if (cancelled) return;
          if (applyInlineQrOrderTerminalState(activeOrder, data?.status, activeMethod)) {
            refresh().catch(() => {});
            return;
          }
          retrySec = Math.max(
            INLINE_QR_RECONCILE_DEFAULT_RETRY_SEC,
            Number(data?.retry_after) || INLINE_QR_RECONCILE_DEFAULT_RETRY_SEC,
          );
          refresh().catch(() => {});
        } catch (err) {
          if (cancelled) return;
          const headerRetry = Number.parseInt(err?.retryAfter, 10);
          retrySec = Math.max(
            INLINE_QR_RECONCILE_DEFAULT_RETRY_SEC,
            Number.isFinite(headerRetry) ? headerRetry : INLINE_QR_RECONCILE_DEFAULT_RETRY_SEC,
          );
        }
        if (cancelled || expiredBeforeCall) return;
        timer = setTimeout(reconcileInlineQr, (retrySec + 1) * 1000);
      };
      // Leave the initial 20s EpayReconcileRateLimit window free for manual
      // "我已付款，立即查单" clicks; normal webhook settlement is already caught
      // every 5s by the hasPending refresh loop.
      timer = setTimeout(reconcileInlineQr, INLINE_QR_RECONCILE_INITIAL_DELAY_MS);
      return () => {
        cancelled = true;
        clearTimeout(timer);
      };
    }
    const isAnywayOrder = activeMethod === 'anyway';
    const maxAttempts = isAnywayOrder ? ANYWAY_AUTO_RECONCILE_MAX_ATTEMPTS : 3;
    const scheduleTimer = (fn, ms) => {
      timer = setTimeout(fn, ms);
      if (isAnywayOrder) cardAutoTimerRef.current = timer;
    };
    const reconcile = async () => {
      if (document.visibilityState === 'hidden') {
        scheduleTimer(reconcile, 5000);
        return;
      }
      if (isAnywayOrder) {
        if (cardReconcileInFlightRef.current) {
          scheduleTimer(reconcile, 5000);
          return;
        }
        const elapsed = Date.now() - lastCardReconcileAtRef.current;
        if (lastCardReconcileAtRef.current > 0 && elapsed < ANYWAY_RECONCILE_MIN_GAP_MS) {
          scheduleTimer(reconcile, ANYWAY_RECONCILE_MIN_GAP_MS - elapsed);
          return;
        }
        cardReconcileInFlightRef.current = true;
        lastCardReconcileAtRef.current = Date.now();
      }
      let outcome;
      let rawData = null;
      try {
        const data = await enterpriseRequest(
          isAnywayOrder
            ? '/api/payments/enterprise/reconcile'
            : activeMethod === 'alipay_direct'
              ? '/api/payments/enterprise/alipay/reconcile'
              : '/api/user/topup/reconcile',
          {
            method: 'POST',
            body: JSON.stringify({ trade_no: activeOrder }),
          },
        );
        rawData = data;
        outcome = resolveTopupReconcileResponse({ success: true, data });
      } catch {
        outcome = resolveTopupReconcileResponse(null);
      } finally {
        if (isAnywayOrder) {
          cardReconcileInFlightRef.current = false;
        }
      }
      refresh().catch(() => {});
      if (cancelled) return;
      if (isAnywayOrder && (outcome?.kind === 'success' || outcome?.kind === 'terminal')) {
        applyCardReconcileResult(activeOrder, rawData);
        return;
      }
      const delay = getTopupAutoReconcileDelayMs(outcome, ++attempts, maxAttempts);
      if (delay !== null) scheduleTimer(reconcile, delay);
    };
    const onCardResume = () => {
      if (!isAnywayOrder || cancelled || document.visibilityState === 'hidden') return;
      if (cardReconcileInFlightRef.current) return;
      if (Date.now() - lastCardReconcileAtRef.current < ANYWAY_RECONCILE_MIN_GAP_MS) return;
      clearTimeout(timer);
      reconcile();
    };
    if (isAnywayOrder) {
      window.addEventListener('focus', onCardResume);
      document.addEventListener('visibilitychange', onCardResume);
    }
    // Leave the initial 20s EpayReconcileRateLimit window free for manual clicks on Anyway card orders.
    scheduleTimer(reconcile, isAnywayOrder ? ANYWAY_RECONCILE_MIN_GAP_MS : 1000);
    return () => {
      cancelled = true;
      clearTimeout(timer);
      if (isAnywayOrder) {
        cardAutoTimerRef.current = null;
        window.removeEventListener('focus', onCardResume);
        document.removeEventListener('visibilitychange', onCardResume);
      }
    };
  }, [activeOrder, activeMethod, checkoutAttempt, inlineQr?.tradeNo]);
  const min = card
      ? Number(info?.anyway_card?.min_amount || 5)
      : (wechatNative || alipayDirect) &&
          Number.isFinite(directMethodMinTopUp) &&
          directMethodMinTopUp > 0
        ? directMethodMinTopUp
        : Number(info?.min_topup || 20),
    max = card ? Number(info?.anyway_card?.max_amount || 10000) : 100000,
    selectedAmount = card ? cardAmount : amount,
    setSelectedAmount = card ? setCardAmount : setAmount,
    symbol = card ? '$' : '¥',
    valid = /^(?:0|[1-9]\d*)(?:\.\d{1,2})?$/.test(selectedAmount) &&
      (card || Number.isInteger(Number(selectedAmount))) &&
      Number(selectedAmount) >= min && Number(selectedAmount) <= max;
  const cardRate = Number(info?.anyway_card?.usd_cny_rate);
  const hasCardRate = Number.isFinite(cardRate) && cardRate > 0;
  const computeCardCNY = (usdValue) => {
    const num = Number(usdValue);
    if (!Number.isFinite(num) || num <= 0 || !hasCardRate) return 0;
    return Number((num * cardRate).toPrecision(12));
  };
  const cardCredit = valid && hasCardRate
    ? computeCardCNY(cardAmount).toFixed(2) : '';
  const readyQuote = card ? cardCredit : quote;
  const bonusTiers =
    info?.topup_bonus?.enabled && Array.isArray(info.topup_bonus.tiers)
      ? info.topup_bonus.tiers
          .map((tier) => ({
            threshold: Number(tier.threshold || 0),
            bonus: Number(tier.bonus || 0),
          }))
          .filter((tier) => tier.threshold > 0 && tier.bonus > 0)
          .sort((a, b) => a.threshold - b.threshold)
      : [];
  const computeBonusForCNY = (cnyValue) => {
    const num = Number(cnyValue);
    if (!Number.isFinite(num) || num <= 0 || !bonusTiers.length) return 0;
    let matched = 0;
    for (const tier of bonusTiers) {
      if (num >= tier.threshold) matched = tier.bonus;
      else break;
    }
    return matched;
  };
  const effectiveCNY = valid
    ? card
      ? computeCardCNY(cardAmount)
      : Number(amount || 0)
    : 0;
  const summaryBaseCNY = valid
    ? card
      ? Number(cardCredit || 0)
      : Number(amount || 0)
    : 0;
  const matchedBonus = computeBonusForCNY(effectiveCNY);
  useEffect(() => {
    let active = true;
    setQuote('');
    if (!info || !valid || card || !method) return;
    const timer = setTimeout(
      () =>
        epay('/api/user/amount', { amount: Number(amount), payment_method: method })
          .then((r) => active && setQuote(r.data))
          .catch((e) => active && setError(e.message)),
      250,
    );
    return () => {
      active = false;
      clearTimeout(timer);
    };
  }, [amount, info, valid, card, method]);
  async function copyTradeNo(tradeNo) {
    if (!tradeNo) return;
    try {
      await navigator.clipboard?.writeText(tradeNo);
      if (!mounted.current) return;
      setCopiedTradeNo(tradeNo);
      setTimeout(() => {
        if (mounted.current) setCopiedTradeNo((prev) => (prev === tradeNo ? '' : prev));
      }, 2000);
    } catch {
      if (!mounted.current) return;
      setCardFeedback({
        tradeNo,
        kind: 'info',
        message: '未能自动复制，请长按或手动选中订单号复制。',
      });
    }
  }
  async function checkEnterpriseCardOrderNow(tradeNo) {
    if (!tradeNo || cardReconcilingTradeNo || cardReconcileInFlightRef.current) return;
    if (cardAutoTimerRef.current) {
      clearTimeout(cardAutoTimerRef.current);
      cardAutoTimerRef.current = null;
    }
    const elapsed = Date.now() - lastCardReconcileAtRef.current;
    if (lastCardReconcileAtRef.current > 0 && elapsed < ANYWAY_RECONCILE_MIN_GAP_MS) {
      const waitSec = Math.max(1, Math.ceil((ANYWAY_RECONCILE_MIN_GAP_MS - elapsed) / 1000));
      const msg = `刚刚已为您查询过，请等待约 ${waitSec} 秒后再试。如已扣款，请勿重复付款。`;
      setCardFeedback({ tradeNo, kind: 'info', message: msg });
      setNotice(msg);
      return;
    }
    setCardReconcilingTradeNo(tradeNo);
    cardReconcileInFlightRef.current = true;
    lastCardReconcileAtRef.current = Date.now();
    setError('');
    setNotice('');
    setCardFeedback(null);
    try {
      const data = await enterpriseRequest('/api/payments/enterprise/reconcile', {
        method: 'POST',
        body: JSON.stringify({ trade_no: tradeNo }),
      });
      if (!mounted.current) return;
      const state = applyCardReconcileResult(tradeNo, data);
      if (state === 'pending') {
        const msg =
          typeof data?.message === 'string' && data.message.trim()
            ? data.message.trim()
            : '等待银行卡支付确认（一般 1–3 分钟内自动到账，可稍后再点查询）。如已扣款，请勿重复付款，可凭订单号联系支持。';
        setCardFeedback({ tradeNo, kind: 'info', message: msg });
        setNotice(msg);
      }
      refresh().catch(() => {});
    } catch (e) {
      if (!mounted.current) return;
      const msg =
        e?.status === 429
          ? '查询过于频繁，请稍候约 20 秒后再试。'
          : e?.message || '查询支付状态失败，请稍后重试。';
      setCardFeedback({ tradeNo, kind: 'error', message: msg });
      setError(msg);
    } finally {
      cardReconcileInFlightRef.current = false;
      if (mounted.current) setCardReconcilingTradeNo('');
    }
  }
  async function checkInlineQrPaymentNow() {
    if (!inlineQr?.tradeNo || qrReconciling) return;
    const targetTradeNo = inlineQr.tradeNo;
    const targetMethod = inlineQr.method;
    const reconcilePath =
      targetMethod === 'alipay_direct'
        ? '/api/payments/enterprise/alipay/reconcile'
        : '/api/payments/enterprise/wechat/reconcile';
    setQrReconciling(true);
    setError('');
    try {
      const data = await enterpriseRequest(reconcilePath, {
        method: 'POST',
        body: JSON.stringify({ trade_no: targetTradeNo }),
      });
      if (!mounted.current) return;
      if (applyInlineQrOrderTerminalState(targetTradeNo, data?.status, targetMethod)) {
        refresh().catch(() => {});
        return;
      }
      setNotice(
        typeof data?.message === 'string' && data.message.trim()
          ? data.message.trim()
          : '暂未查询到付款完成记录，若刚完成支付请稍后再试。',
      );
      refresh().catch(() => {});
    } catch (e) {
      if (mounted.current) setError(e?.message || '查询支付状态失败，请稍后重试。');
    } finally {
      if (mounted.current) setQrReconciling(false);
    }
  }
  async function pay() {
    if (paying.current) return;
    paying.current = true;
    closeInlineQr();
    setBusy(true);
    setError('');
    setNotice('');
    let popup;
    try {
      if (wechatNative) {
        const res = await enterpriseRequest('/api/payments/enterprise/wechat/native', {
          method: 'POST',
          body: JSON.stringify({ amount: Number(amount) }),
        });
        const serverAmountCny =
          typeof res?.amount_cny === 'string' ? res.amount_cny.trim() : '';
        if (
          typeof res?.trade_no !== 'string' ||
          !res.trade_no ||
          typeof res?.code_url !== 'string' ||
          !res.code_url.startsWith('weixin://wxpay/') ||
          !/^\d+\.\d{2}$/.test(serverAmountCny) ||
          (quote && serverAmountCny !== String(quote).trim())
        ) {
          throw new Error('微信支付二维码获取失败，请稍后重试');
        }
        const parsedExpiry = res.expires_at ? Date.parse(res.expires_at) : NaN;
        inlineQrExpiryRef.current = Number.isFinite(parsedExpiry)
          ? parsedExpiry
          : Date.now() + INLINE_QR_MAX_POLL_MS;
        setInlineQr({
          method: 'wechat_native',
          tradeNo: res.trade_no,
          codeUrl: res.code_url,
          amountCny: serverAmountCny,
          expiresAt: typeof res.expires_at === 'string' ? res.expires_at : '',
        });
        setActiveMethod('wechat_native');
        setActiveOrder(res.trade_no);
        setCheckoutAttempt((value) => value + 1);
        return;
      }
      if (alipayDirect) {
        const preferInlineAlipayQR =
          selectedMethodInfo?.inline_qr === 'true' && !isMobileWalletViewport();
        if (!preferInlineAlipayQR) {
          // Reserve the tab synchronously during the click when using redirect/popup
          // checkout (older server without inline_qr capability or mobile browsers).
          popup = openPaymentWindow();
        }
        const res = await enterpriseRequest('/api/payments/enterprise/alipay/checkout', {
          method: 'POST',
          body: JSON.stringify({ amount: Number(amount) }),
        });
        if (!mounted.current) {
          popup?.close();
          return;
        }
        const serverAmountCny =
          typeof res?.amount_cny === 'string' ? res.amount_cny.trim() : '';
        if (
          typeof res?.trade_no !== 'string' ||
          !res.trade_no ||
          typeof res?.url !== 'string' ||
          !res.url ||
          !res?.data ||
          typeof res.data !== 'object' ||
          Array.isArray(res.data) ||
          !/^\d+\.\d{2}$/.test(serverAmountCny)
        ) {
          throw new Error('支付宝付款信息不完整，请稍后重试');
        }
        const targetHref = resolveAllowedAlipayGatewayURL(res.url);
        if (!targetHref) {
          throw new Error('支付宝付款地址无效');
        }
        if (preferInlineAlipayQR && res.qr_embed !== undefined && res.qr_embed !== null) {
          const qrEmbed = validateAlipayEmbedForm(res.qr_embed);
          if (!qrEmbed) {
            throw new Error('支付宝付款地址无效');
          }
          const parsedExpiry = res.expires_at ? Date.parse(res.expires_at) : NaN;
          inlineQrExpiryRef.current = Number.isFinite(parsedExpiry)
            ? parsedExpiry
            : Date.now() + INLINE_QR_MAX_POLL_MS;
          setInlineQr({
            method: 'alipay_direct',
            tradeNo: res.trade_no,
            amountCny: serverAmountCny,
            expiresAt: typeof res.expires_at === 'string' ? res.expires_at : '',
            qrEmbed,
          });
          setActiveMethod('alipay_direct');
          setActiveOrder(res.trade_no);
          setCheckoutAttempt((value) => value + 1);
          return;
        }
        if (!popup) {
          popup = openPaymentWindow();
        }
        submitPaymentWindow(popup, { url: targetHref, data: res.data });
        setActiveMethod('alipay_direct');
        setActiveOrder(res.trade_no);
        setCheckoutAttempt((value) => value + 1);
        setNotice(`本次付款 ¥${serverAmountCny}，请在新打开的支付宝页面完成付款，完成后余额将自动到账。`);
        return;
      }
      // Reserve the tab during the click, before awaiting the signed checkout.
      popup = openPaymentWindow();
      if (card) {
        const checkout = await enterpriseRequest('/api/payments/enterprise/checkout', {
          method: 'POST', body: JSON.stringify(cardRetry && cardRetry.amount === cardAmount
            ? { trade_no: cardRetry.tradeNo } : { amount_usd: cardAmount }),
        });
        if (typeof checkout.trade_no !== 'string' || !checkout.trade_no ||
          checkout.amount?.currency !== 'USD' || checkout.credit?.currency !== 'CNY' ||
          Math.round(Number(checkout.amount.value) * 100) !== Math.round(Number(cardAmount) * 100) ||
          !(Number(checkout.credit.value) > 0)) throw Error('付款信息不完整，请稍后重试');
        const target = new URL(checkout.checkout_url, location.origin);
        const localPreview = import.meta.env.DEV && ['127.0.0.1', 'localhost'].includes(location.hostname) && target.origin === location.origin && target.pathname === '/api/preview/checkout';
        if (!localPreview && (target.protocol !== 'https:' || !['app.anyway.sh', 'pay.anyway.sh', 'checkout.anyway.sh'].includes(target.hostname)))
          throw Error('付款地址无效');
        popup.location.href = target.href;
        setCardRetry(null);
        setActiveMethod('anyway');
        setActiveOrder(checkout.trade_no);
        setCheckoutAttempt(value => value + 1);
        setNotice(`本次付款 $${Number(checkout.amount.value).toFixed(2)} USD，到账 ¥${Number(checkout.credit.value).toFixed(2)}。请在新窗口完成付款，然后返回本页查看到账。`);
        return;
      }
      const r = await epay('/api/user/pay', {
        amount: Number(amount), payment_method: method,
      });
      setActiveMethod(method);
      setActiveOrder(r.data.out_trade_no);
      setCheckoutAttempt((value) => value + 1);
      submitPaymentWindow(popup, r);
    } catch (e) {
      if (card && e.data?.recoverable && typeof e.data.trade_no === 'string') {
        setCardRetry({ tradeNo: e.data.trade_no, amount: cardAmount });
        setActiveOrder(e.data.trade_no);
        setActiveMethod('anyway');
      }
      popup?.close();
      if (mounted.current) setError(e.message);
    } finally {
      paying.current = false;
      if (mounted.current) {
        setBusy(false);
        refresh().catch((e) => {
          if (mounted.current && ordersLoadedRef.current) setError(e.message);
        });
      }
    }
  }
  return (
    <main className='global-console-page workspace-wallet-page'>
      <div className='global-console-shell global-console-shell--compact'>
        <section className='global-workspace'>
          <header className='global-workspace-header'>
            <div className='global-workspace-title'>
              <h1 id='billing-title'>{t('余额充值')}</h1>
            </div>
          </header>
          <div className='global-workspace-content'>
            <section
              className='global-receipt-strip global-billing-balance'
              aria-label={t(isBeefTVSite() ? 'BeefTV 余额' : '企业钱包')}
            >
              <span className='global-receipt-eyebrow'>{t('可用余额')}</span>
              <strong className='global-receipt-balance'>
                {user ? renderQuota(user.quota) : '—'}
              </strong>
            </section>
            {notice && (
              <p role='status' className='enterprise-payment-notice'>
                {notice}
              </p>
            )}
            {error && !(!info && infoError && error === infoError) && (
              <FeedbackState kind='error' title={error} inline />
            )}
            {methods.length ? (
              <section
                ref={paySectionRef}
                className='global-pay'
                aria-label={t('充值')}
              >
                <div className='global-pay-grid'>
                  <div className='global-pay-main'>
                    <div
                      className='global-pay-methods'
                      role='radiogroup'
                      aria-label={t('付款方式')}
                    >
                      {methods.map((m) => (
                        <button
                          key={m.type}
                          type='button'
                          role='radio'
                          aria-checked={method === m.type}
                          className={
                            'global-pay-method' +
                            (method === m.type ? ' selected' : '')
                          }
                          onClick={() => {
                            if (m.type !== method) {
                              closeInlineQr();
                            }
                            setMethod(m.type);
                          }}
                        >
                          {m.type === 'wxpay' || m.type === 'wechat_native' ? (
                            <RiWechatPayFill className='workspace-payment-icon workspace-payment-icon--wechat' aria-hidden='true' focusable='false' />
                          ) : m.type === 'alipay' || m.type === 'alipay_direct' ? (
                            <RiAlipayFill className='workspace-payment-icon workspace-payment-icon--alipay' aria-hidden='true' focusable='false' />
                          ) : m.type === 'card' ? (
                            <RiBankCardLine className='workspace-payment-icon' aria-hidden='true' focusable='false' />
                          ) : null}
                          <strong>{m.name}</strong>



                        </button>
                      ))}
                    </div>
                    <div className='global-pay-amountpicker'>
                      <div
                        className='global-pay-chips'
                        role='group'
                        aria-label={t('充值金额')}
                      >
                        {(card ? [5, 10, 20, 50, 100] : [50, 100, 200, 500, 1000])
                          .filter((preset) => preset >= min)
                          .map((preset) => {
                            const presetBonus = computeBonusForCNY(
                              card ? computeCardCNY(preset) : preset,
                            );
                            return (
                              <button
                                className={
                                  'global-pay-chip' +
                                  (Number(selectedAmount) === preset ? ' selected' : '')
                                }
                                type='button'
                                key={preset}
                                aria-pressed={Number(selectedAmount) === preset}
                                onClick={() => {
                                  setSelectedAmount(String(preset));
                                  setError('');
                                }}
                              >
                                <span>
                                  {symbol}
                                  {preset}
                                </span>
                                {presetBonus > 0 && (
                                  <span className='global-pay-chip-bonus'>
                                    赠 ¥{presetBonus}
                                  </span>
                                )}
                              </button>
                            );
                          })}
                      </div>
                      <label className='global-pay-custom'>
                        <span aria-hidden='true'>{symbol}</span>
                        <input
                          aria-label={t(card ? '付款金额（美元）' : '充值金额（元）')}
                          placeholder={card ? `最低 ${min} 美元` : `最低 ${min} 元，须为整数`}
                          aria-invalid={selectedAmount !== '' && !valid}
                          title={card ? `付款金额：${min}–${max} 美元，最多两位小数` : `充值金额：最低 ${min} 元，最高 ${max} 元，须为整数`}
                          inputMode={card ? 'decimal' : 'numeric'}
                          autoComplete='off'
                          value={selectedAmount}
                          onChange={(e) => {
                            setSelectedAmount(e.target.value.replace(card ? /[^\d.]/g : /[^\d]/g, ''));
                            setError('');
                          }}
                        />
                      </label>
                    </div>
                  </div>
                  <aside className='global-pay-summary' aria-live='polite'>
                    <div className='global-pay-summary-head'>
                      <strong>{t('订单摘要')}</strong>
                    </div>
                    <dl>

                      <div>
                        <dt>{t('应付金额')}</dt>
                        <dd>{card ? (valid ? `$${Number(cardAmount).toFixed(2)} USD` : '—') : quote ? `¥${quote}` : '—'}</dd>
                      </div>
                      {card && <div><dt>预计到账</dt><dd>{cardCredit ? `¥${cardCredit}` : '—'}</dd></div>}
                      {matchedBonus > 0 && (
                        <>
                          <div>
                            <dt>{t('活动赠送')}</dt>
                            <dd className='workspace-summary-bonus'>+¥{matchedBonus.toFixed(2)}</dd>
                          </div>
                          <div>
                            <dt>{t('合计到账')}</dt>
                            <dd>¥{(summaryBaseCNY + matchedBonus).toFixed(2)}</dd>
                          </div>
                        </>
                      )}
                      <div>
                        <dt>{t('付款方式')}</dt>
                        <dd>
                          {methods.find((item) => item.type === method)
                            ?.name || '—'}
                        </dd>
                      </div>

                    </dl>
                    {card && cardRetry?.amount === cardAmount && (
                      <p className='enterprise-payment-warning'>
                        正在继续订单 <span className='workspace-order-inline-id'>{cardRetry.tradeNo}</span>，如已扣款请勿重复付款。
                      </p>
                    )}
                    {card && <p className='enterprise-payment-notice'>美元付款，按下单汇率折合人民币到账。</p>}
                    <button
                      className='global-button global-pay-cta'
                      disabled={busy || !valid || !method || !readyQuote}
                      onClick={() => pay()}
                    >
                      {busy
                        ? wechatNative || alipayDirect
                          ? '正在生成二维码…'
                          : '正在打开…'
                        : card && cardRetry?.amount === cardAmount
                          ? '重新打开付款页'
                          : '前往付款'}
                    </button>

                  </aside>
                </div>
              </section>
            ) : infoLoading ? (
              <FeedbackState kind='loading' title='正在读取钱包…' />
            ) : !info && infoError ? (
              <FeedbackState
                kind='error'
                title={infoError}
                onRetry={reloadWallet}
              />
            ) : (
              <FeedbackState
                kind='empty'
                title='充值暂未开放，请联系客户支持。'
              />
            )}
            {inlineQr && (() => {
              const isAlipayQr = inlineQr.method === 'alipay_direct';
              const expiryDate = inlineQr.expiresAt ? new Date(inlineQr.expiresAt) : null;
              const expiryValid =
                expiryDate instanceof Date && !Number.isNaN(expiryDate.getTime());
              return (
              <section
                className='enterprise-wechat-qr'
                aria-label={t(isAlipayQr ? '支付宝扫码支付' : '微信扫码支付')}
              >
                <div className='enterprise-wechat-qr-inner'>
                  <div className='enterprise-wechat-qr-code'>
                    {isAlipayQr && inlineQr.qrEmbed ? (
                      <AlipayEmbedQRCode
                        key={inlineQr.tradeNo}
                        embed={inlineQr.qrEmbed}
                        tradeNo={inlineQr.tradeNo}
                        loadingLabel={t('正在加载二维码…')}
                        title={t('支付宝支付二维码')}
                      />
                    ) : (
                      <QRCodeSVG
                        value={inlineQr.codeUrl}
                        size={192}
                        bgColor='#ffffff'
                        fgColor='#111111'
                        level='M'
                      />
                    )}
                  </div>
                  <div className='enterprise-wechat-qr-body'>
                    <div className='enterprise-wechat-qr-head'>
                      {isAlipayQr ? (
                        <RiAlipayFill
                          className='workspace-payment-icon workspace-payment-icon--alipay'
                          aria-hidden='true'
                          focusable='false'
                        />
                      ) : (
                        <RiWechatPayFill
                          className='workspace-payment-icon workspace-payment-icon--wechat'
                          aria-hidden='true'
                          focusable='false'
                        />
                      )}
                      <h2>{t(isAlipayQr ? '支付宝扫码支付' : '微信扫码支付')}</h2>
                    </div>
                    <p className='enterprise-wechat-qr-amount'>
                      ¥{inlineQr.amountCny}
                    </p>
                    <p className='enterprise-wechat-qr-guide'>
                      {t(
                        isAlipayQr
                          ? '请使用支付宝扫一扫完成付款，付款成功后余额将自动到账。'
                          : '请使用微信扫一扫完成付款，付款成功后余额将自动到账。',
                      )}
                    </p>
                    <dl className='enterprise-wechat-qr-meta'>
                      <div>
                        <dt>{t('订单号')}</dt>
                        <dd className='enterprise-wechat-qr-trade-no'>
                          {inlineQr.tradeNo}
                        </dd>
                      </div>
                      {expiryValid && (
                        <div>
                          <dt>{t('有效期至')}</dt>
                          <dd>
                            <time dateTime={expiryDate.toISOString()}>
                              {expiryDate.toLocaleTimeString('zh-CN', {
                                hour: '2-digit',
                                minute: '2-digit',
                                hour12: false,
                              })}
                            </time>
                          </dd>
                        </div>
                      )}
                    </dl>
                    <div className='enterprise-wechat-qr-actions'>
                      <button
                        type='button'
                        className='global-button enterprise-wechat-qr-check'
                        disabled={qrReconciling}
                        onClick={() => checkInlineQrPaymentNow()}
                      >
                        {qrReconciling ? t('正在查单…') : t('我已付款，立即查单')}
                      </button>
                      <button
                        type='button'
                        className='enterprise-wechat-qr-close'
                        onClick={() => closeInlineQr()}
                      >
                        {t('关闭二维码')}
                      </button>
                    </div>
                  </div>
                </div>
              </section>
              );
            })()}
            {(!info && infoError && !orders.length && !ordersLoaded) ? null : (
            <section className='global-data-surface'>
              <div className='global-section-head global-section-head--padded'>
                <h2>{t('订单明细')}</h2>
              </div>
              {orders.length ? (
                <div className='workspace-order-table-scroll' role='region'
                  aria-label={t('订单明细表格')} tabIndex={0}>
                  <table className='workspace-order-table'>
                    <colgroup>
                      <col className='workspace-order-col-money' />
                      <col className='workspace-order-col-time' />
                      <col className='workspace-order-col-channel' />
                      <col />
                      <col className='workspace-order-col-status' />
                    </colgroup>
                    <thead><tr>
                      <th scope='col'>{t('金额')}</th>
                      <th scope='col'>{t('时间')}</th>
                      <th scope='col'>{t('支付方式')}</th>
                      <th scope='col'>{t('订单号')}</th>
                      <th scope='col'>{t('订单状态')}</th>
                    </tr></thead>
                    <tbody>{[...orders].sort((a, b) => Number(b.create_time) - Number(a.create_time)).map((order) => {
                      const date = new Date(Number(order.create_time) * 1000);
                      const validDate = !Number.isNaN(date.getTime());
                      return (
                        <tr key={order.id} className={order.status === 'pending' && order.payment_method === 'anyway' ? 'workspace-order-row--card-pending' : undefined}>
                          <td className='workspace-order-money' data-label={t('金额')}>
                            <span>{order.payment_currency === 'USD' ? '$' : '¥'}{Number(order.money).toFixed(2)}</span>
                            {order.payment_currency === 'USD' && ['pending', 'success'].includes(order.status) && order.credit_amount > 0 && (
                              <span className='workspace-order-credit'>{order.status === 'success' ? '到账' : '预计到账'} ¥{Number(order.credit_amount).toFixed(2)}</span>
                            )}
                          </td>
                          <td data-label={t('时间')}><time dateTime={validDate ? date.toISOString() : undefined}>
                            {validDate ? date.toLocaleString('zh-CN', { hour12: false }) : '—'}
                          </time></td>
                          <td data-label={t('支付方式')}>{{ alipay: t('支付宝'), alipay_direct: t('支付宝'), wxpay: t('微信支付'), wechat_native: t('微信支付'), anyway: t('国际银行卡') }[order.payment_method] || order.payment_method || '—'}</td>
                          <td className='workspace-order-number' data-label={t('订单号')}>
                            <div className='workspace-order-number-line'>
                              <span>{order.trade_no || '—'}</span>
                              {order.status === 'pending' && order.payment_method === 'anyway' && order.trade_no && (
                                <button
                                  type='button'
                                  className='workspace-order-copy'
                                  onClick={() => copyTradeNo(order.trade_no)}
                                >
                                  {copiedTradeNo === order.trade_no ? '已复制' : '复制'}
                                </button>
                              )}
                            </div>
                            {order.status === 'pending' && order.payment_method === 'anyway' && (
                              <div className='workspace-order-actions'>
                                <button
                                  type='button'
                                  className='workspace-order-check-btn'
                                  disabled={busy || Boolean(cardReconcilingTradeNo)}
                                  onClick={() => checkEnterpriseCardOrderNow(order.trade_no)}
                                >
                                  {cardReconcilingTradeNo === order.trade_no ? '正在查单…' : '已付款？查询到账'}
                                </button>
                                <button
                                  type='button'
                                  className='workspace-order-resume'
                                  disabled={busy || Boolean(cardReconcilingTradeNo)}
                                  onClick={() => {
                                    closeInlineQr();
                                    setMethod('card');
                                    setCardAmount(String(order.money));
                                    setCardRetry({ tradeNo: order.trade_no, amount: String(order.money) });
                                    setCardFeedback({
                                      tradeNo: order.trade_no,
                                      kind: 'info',
                                      message: '已选中此订单，请点上方「重新打开付款页」；如已扣款请勿重复付款。',
                                    });
                                    setNotice(`已选中订单 ${order.trade_no}，请点击“重新打开付款页”继续；如已扣款请勿重复付款。`);
                                    setError('');
                                    paySectionRef.current?.scrollIntoView?.({ behavior: 'smooth', block: 'nearest' });
                                  }}
                                >
                                  继续付款
                                </button>
                              </div>
                            )}
                            {cardFeedback?.tradeNo === order.trade_no && (
                              <div
                                role={cardFeedback.kind === 'error' ? 'alert' : 'status'}
                                className={`workspace-order-feedback workspace-order-feedback--${cardFeedback.kind}`}
                              >
                                <span>{cardFeedback.message}</span>
                                {cardFeedback.kind !== 'success' && (
                                  <EnterpriseContact className='workspace-order-contact' />
                                )}
                              </div>
                            )}
                          </td>
                          <td data-label={t('订单状态')}><span className={`workspace-order-status workspace-order-status--${order.status === 'success' ? 'success' : 'failed'}`}>
                            {order.status === 'success' ? '已到账' : '未完成'}
                          </span></td>
                        </tr>
                      );
                    })}</tbody>
                  </table>
                </div>
              ) : ordersLoading && !ordersLoaded ? (
                <FeedbackState kind='loading' title={t('正在读取订单…')} />
              ) : ordersError ? (
                <FeedbackState
                  kind='error'
                  title={ordersError}
                  onRetry={() => refresh().catch(() => {})}
                />
              ) : (
                <FeedbackState title={t('暂无充值记录')}>{t('付款确认后，订单会显示在这里。')}</FeedbackState>
              )}
            </section>
            )}
          </div>
        </section>
      </div>
    </main>
  );
}
