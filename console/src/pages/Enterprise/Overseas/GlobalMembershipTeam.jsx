import React, { useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react';
import { Link, useLocation, useNavigate } from 'react-router-dom';
import { Plus, RefreshCw, Ticket, Trash2, Users } from 'lucide-react';
import { UserContext } from '../../../context/User';
import { StatusContext } from '../../../context/Status';
import { API, getQuotaPerUnit } from './runtime';
import { showSuccess } from '../../../helpers/utils.jsx';
import FeedbackState from '../../../components/workspace/FeedbackState';
import {
  resolveAllowedAlipayGatewayURL,
  validateAlipayEmbedForm,
} from '../../../components/topup/AlipayEmbedQRCode';
import {
  openPaymentWindow,
  submitPaymentWindow,
} from '../../../components/topup/paymentWindow';
import { quotaUnitsToCNYInput } from './api-key-list.mjs';
import MembershipPlansTab from './MembershipPlansTab';
import TeamControlTab from './TeamControlTab';
import MembershipModals from './MembershipModals';
import {
  bytesToGBInput,
  computeSubscribeCostFen,
  estimateSeatExpansionFen,
  formatBytes,
  formatDateShort,
  makeClientRequestId,
  parseGBInputToBytes,
  percentUsed,
  validateCNYInput,
} from './membership-team-helpers.mjs';
import './enterprise-membership.css';

const LEDGER_PAGE_SIZE = 10;
const ORDER_STATUS_POLL_MS = 5000;
const AUTO_RECONCILE_INITIAL_DELAY_MS = 20000;
const AUTO_RECONCILE_DEFAULT_RETRY_SEC = 20;

function isMobileWalletViewport() {
  if (typeof window === 'undefined') return false;
  if (typeof window.matchMedia === 'function' && window.matchMedia('(pointer: coarse)').matches) {
    return true;
  }
  return typeof window.innerWidth === 'number' && window.innerWidth > 0 && window.innerWidth <= 767;
}

export default function GlobalMembershipTeam({ initialData, pageMode = '' } = {}) {
  const location = useLocation();
  const navigate = useNavigate();
  const userContext = useContext(UserContext);
  const userState = Array.isArray(userContext) ? userContext[0] : userContext?.state;
  const currentUserId = Number(userState?.user?.id || 0);
  const statusContext = useContext(StatusContext);
  const statusState = Array.isArray(statusContext) ? statusContext[0] : statusContext?.state;

  const isDedicatedCloudSpace = pageMode === 'cloud_space';
  const isDedicatedTeam = pageMode === 'team';

  const [overview, setOverview] = useState(() => initialData ?? null);
  const [loading, setLoading] = useState(() => initialData === undefined);
  const [loadError, setLoadError] = useState('');
  const [busy, setBusy] = useState(false);
  const [inlineError, setInlineError] = useState('');

  const queryTab = useMemo(() => {
    const param = new URLSearchParams(location.search).get('tab');
    return param === 'plans' || param === 'team' ? param : null;
  }, [location.search]);

  const queryTeamId = useMemo(
    () => (new URLSearchParams(location.search).get('team') || '').trim(),
    [location.search],
  );

  const [activeTab, setActiveTab] = useState(() => {
    if (isDedicatedCloudSpace) return 'plans';
    if (isDedicatedTeam) return 'team';
    if (queryTab) return queryTab;
    if (initialData?.teams?.length > 0) return 'team';
    return 'plans';
  });
  const tabPinnedRef = useRef(Boolean(queryTab || isDedicatedCloudSpace || isDedicatedTeam));

  const [billingCycle, setBillingCycle] = useState('monthly');
  const [selectedTeamId, setSelectedTeamId] = useState(
    () => queryTeamId || initialData?.teams?.[0]?.team?.id || '',
  );
  const [teamDetail, setTeamDetail] = useState(null);
  const [teamLoading, setTeamLoading] = useState(false);
  const [teamError, setTeamError] = useState('');
  const [ledgerPage, setLedgerPage] = useState(1);
  const [ledgerData, setLedgerData] = useState({ items: [], total: 0 });
  const [ledgerLoading, setLedgerLoading] = useState(false);
  const [ledgerError, setLedgerError] = useState('');

  // Modals state
  const [subscribeModal, setSubscribeModal] = useState(null);
  const [createTeamModalOpen, setCreateTeamModalOpen] = useState(false);
  const [createTeamName, setCreateTeamName] = useState('');
  const [joinModalOpen, setJoinModalOpen] = useState(false);
  const [joinCode, setJoinCode] = useState('');
  const [transferModal, setTransferModal] = useState(null);
  const [seatsModal, setSeatsModal] = useState(null);
  const [renameModal, setRenameModal] = useState(null);
  const [inviteModal, setInviteModal] = useState(null);
  const [createdInvite, setCreatedInvite] = useState(null);
  const [memberModal, setMemberModal] = useState(null);
  const [removeTarget, setRemoveTarget] = useState(null);
  const [modalError, setModalError] = useState('');
  const [checkoutOrder, setCheckoutOrder] = useState(null);
  const [checkoutCountdownSec, setCheckoutCountdownSec] = useState(0);
  const [checkoutReconciling, setCheckoutReconciling] = useState(false);
  const [reconcilingTradeNo, setReconcilingTradeNo] = useState('');

  const generationRef = useRef(0);
  const teamGenRef = useRef(0);
  const manualReconcileBusyRef = useRef(false);
  const autoReconcileBusyRef = useRef(false);
  const handledReturnOrderRef = useRef('');
  const settledToastRef = useRef(new Set());

  const quotaPerUnit =
    Number(overview?.quota_per_unit) > 0
      ? Number(overview.quota_per_unit)
      : Number(statusState?.status?.quota_per_unit) > 0
        ? Number(statusState.status.quota_per_unit)
        : getQuotaPerUnit();

  const fmtQuota = useCallback(
    (q) => {
      const yuan = Number(q || 0) / quotaPerUnit;
      return new Intl.NumberFormat('zh-CN', {
        style: 'currency',
        currency: 'CNY',
        minimumFractionDigits: 2,
        maximumFractionDigits: 2,
      }).format(yuan);
    },
    [quotaPerUnit],
  );

  const plans = overview?.plans || [];
  const personalMembership = overview?.personal_membership || null;
  const personalCloudSync = overview?.cloud_sync || null;
  const teams = overview?.teams || [];
  const walletQuota = Number(overview?.wallet_quota || 0);
  const billingMonth = overview?.billing_month || '';
  const paymentMethods = useMemo(
    () => (Array.isArray(overview?.payment_methods) ? overview.payment_methods : []),
    [overview],
  );
  const membershipOrders = useMemo(
    () => (Array.isArray(overview?.membership_orders) ? overview.membership_orders : []),
    [overview],
  );
  const defaultPaymentMethod = paymentMethods[0]?.type || '';

  const ownedTeams = useMemo(() => teams.filter((t) => t?.my_role === 'owner'), [teams]);
  const selectedTeamSummary = useMemo(
    () => teams.find((t) => t?.team?.id === selectedTeamId) || teams[0] || null,
    [teams, selectedTeamId],
  );
  const effectiveTeamId = selectedTeamSummary?.team?.id || '';

  useEffect(() => {
    if (isDedicatedCloudSpace) {
      setActiveTab('plans');
      tabPinnedRef.current = true;
      return;
    }
    if (isDedicatedTeam) {
      setActiveTab('team');
      tabPinnedRef.current = true;
      return;
    }
    if (queryTab) {
      setActiveTab(queryTab);
      tabPinnedRef.current = true;
    }
  }, [isDedicatedCloudSpace, isDedicatedTeam, queryTab]);

  useEffect(() => {
    if (queryTeamId) {
      setSelectedTeamId(queryTeamId);
    }
  }, [queryTeamId]);

  const loadOverview = useCallback(async ({ silent = false } = {}) => {
    const reqId = ++generationRef.current;
    if (!silent) setLoading(true);
    setLoadError('');
    setInlineError('');
    try {
      const res = await API.get('/api/beeftv/membership', { forceRefresh: true });
      if (reqId !== generationRef.current) return null;
      const data = res?.data?.data || null;
      setOverview(data);
      const nextTeams = data?.teams || [];
      if (!tabPinnedRef.current && nextTeams.length > 0) {
        setActiveTab('team');
      }
      setSelectedTeamId((prev) => {
        if (prev && nextTeams.some((t) => t?.team?.id === prev)) return prev;
        return nextTeams[0]?.team?.id || '';
      });
      return data;
    } catch (err) {
      if (reqId === generationRef.current) {
        setLoadError(err.message || '无法加载会员与团队信息，请稍后重试。');
      }
      return null;
    } finally {
      if (reqId === generationRef.current) setLoading(false);
    }
  }, []);

  const loadTeamDetail = useCallback(async (teamId) => {
    if (!teamId) {
      setTeamDetail(null);
      setLedgerData({ items: [], total: 0 });
      return;
    }
    const reqId = ++teamGenRef.current;
    setTeamLoading(true);
    setTeamError('');
    try {
      const res = await API.get(`/api/beeftv/teams/${encodeURIComponent(teamId)}`, {
        forceRefresh: true,
      });
      if (reqId !== teamGenRef.current) return;
      setTeamDetail(res?.data?.data || null);
      setLedgerPage(1);
    } catch (err) {
      if (reqId === teamGenRef.current) {
        setTeamError(err.message || '无法加载团队详情，请稍后重试。');
      }
    } finally {
      if (reqId === teamGenRef.current) setTeamLoading(false);
    }
  }, []);

  const loadTeamLedger = useCallback(async (teamId, page) => {
    if (!teamId) return;
    setLedgerLoading(true);
    setLedgerError('');
    try {
      const res = await API.get(
        `/api/beeftv/teams/${encodeURIComponent(teamId)}/ledger?p=${page}&page_size=${LEDGER_PAGE_SIZE}`,
        { forceRefresh: true },
      );
      const d = res?.data?.data || {};
      setLedgerData({
        items: Array.isArray(d.items) ? d.items : [],
        total: Number(d.total || 0),
      });
    } catch (err) {
      setLedgerError(err.message || '无法加载团队资金流水，请重试。');
    } finally {
      setLedgerLoading(false);
    }
  }, []);

  useEffect(() => {
    if (initialData !== undefined) return undefined;
    loadOverview();
    return () => {
      generationRef.current += 1;
    };
  }, [initialData, loadOverview]);

  useEffect(() => {
    if (initialData !== undefined) return;
    if (activeTab === 'team' && effectiveTeamId) {
      setLedgerData({ items: [], total: 0 });
      setLedgerError('');
      setLedgerPage(1);
      loadTeamDetail(effectiveTeamId);
    }
  }, [activeTab, effectiveTeamId, initialData, loadTeamDetail]);

  const activeTeamDetail = teamDetail?.team?.id === effectiveTeamId ? teamDetail : null;
  const isTeamManager =
    activeTeamDetail?.my_member?.status === 'active' &&
    (activeTeamDetail?.my_role === 'owner' || activeTeamDetail?.my_role === 'admin');
  const isTeamOwner =
    activeTeamDetail?.my_member?.status === 'active' &&
    activeTeamDetail?.my_role === 'owner';

  useEffect(() => {
    if (initialData !== undefined) return;
    if (activeTab === 'team' && effectiveTeamId && isTeamManager) {
      loadTeamLedger(effectiveTeamId, ledgerPage);
    }
  }, [activeTab, effectiveTeamId, isTeamManager, ledgerPage, initialData, loadTeamLedger]);

  const refreshAll = async () => {
    const data = await loadOverview({ silent: true });
    const targetId = effectiveTeamId || data?.teams?.[0]?.team?.id || '';
    if (activeTab === 'team' && targetId) {
      await loadTeamDetail(targetId);
      if (isTeamManager && targetId === effectiveTeamId) {
        await loadTeamLedger(targetId, ledgerPage);
      }
    }
  };

  // --- Modal Openers ---
  const findOwnedTeamExtraSeats = (teamId) => {
    const found = ownedTeams.find((t) => t?.team?.id === teamId);
    return Math.max(0, Number(found?.membership?.extra_seats || 0));
  };

  const openSubscribe = (plan, presetTeamId = '') => {
    setModalError('');
    setCheckoutOrder(null);
    const defaultTeamId =
      plan.scope === 'team' ? presetTeamId || ownedTeams[0]?.team?.id || '__new__' : '';
    const isExisting = plan.scope === 'team' && defaultTeamId !== '__new__' && !!defaultTeamId;
    setSubscribeModal({
      plan,
      billingCycle,
      teamMode: isExisting ? 'existing' : 'new',
      teamPublicId: isExisting ? defaultTeamId : '',
      teamName: '',
      extraSeats: isExisting ? findOwnedTeamExtraSeats(defaultTeamId) : 0,
      paymentMethod: defaultPaymentMethod,
    });
  };

  const openTransfer = (direction) => {
    setModalError('');
    setTransferModal({
      direction,
      amountCNY: '',
      note: '',
      requestId: makeClientRequestId('tx'),
    });
  };

  const openSeatsModal = () => {
    setModalError('');
    setCheckoutOrder(null);
    setSeatsModal({
      addSeats: 1,
      paymentMethod: defaultPaymentMethod,
    });
  };

  const closeCheckoutModal = (kind) => {
    setCheckoutOrder(null);
    setCheckoutCountdownSec(0);
    setModalError('');
    if (kind === 'subscribe') setSubscribeModal(null);
    if (kind === 'seats') setSeatsModal(null);
  };

  const handleSettledMembershipOrder = useCallback(
    async (tradeNo, { modalKind = '', teamIdHint = '' } = {}) => {
      setCheckoutOrder((prev) =>
        prev && prev.trade_no === tradeNo
          ? { ...prev, status: 'success' }
          : prev,
      );
      if (!settledToastRef.current.has(tradeNo)) {
        settledToastRef.current.add(tradeNo);
        showSuccess(
          modalKind === 'seats'
            ? '支付成功，云同步席位已扩容'
            : '支付成功，云空间套餐已开通并生效',
        );
      }
      const nextData = await loadOverview({ silent: true });
      if (teamIdHint) {
        setSelectedTeamId(teamIdHint);
        if (!isDedicatedCloudSpace) {
          tabPinnedRef.current = true;
          setActiveTab('team');
          await loadTeamDetail(teamIdHint);
          if (isTeamManager) await loadTeamLedger(teamIdHint, 1);
        }
      } else if (activeTab === 'team' && effectiveTeamId) {
        await loadTeamDetail(effectiveTeamId);
        if (isTeamManager) await loadTeamLedger(effectiveTeamId, 1);
      } else if (nextData?.teams?.length > 0 && modalKind === 'seats' && !isDedicatedCloudSpace) {
        await loadTeamDetail(effectiveTeamId || nextData.teams[0].team.id);
      }
    },
    [activeTab, effectiveTeamId, isDedicatedCloudSpace, isTeamManager, loadOverview, loadTeamDetail, loadTeamLedger],
  );

  const reconcileOrderByTradeNo = useCallback(
    async (tradeNo, { silent = false, modalKind = '' } = {}) => {
      if (!tradeNo) return null;
      const inModal = Boolean(modalKind);
      if (silent) {
        if (autoReconcileBusyRef.current || manualReconcileBusyRef.current) return null;
        autoReconcileBusyRef.current = true;
      } else {
        if (manualReconcileBusyRef.current) return null;
        manualReconcileBusyRef.current = true;
        setReconcilingTradeNo(tradeNo);
        if (inModal) {
          setCheckoutReconciling(true);
          setModalError('');
        } else {
          setInlineError('');
        }
      }
      const reportVisibleError = (msg) => {
        if (silent) return;
        if (inModal) setModalError(msg);
        else setInlineError(msg);
      };
      try {
        const res = await API.post('/api/beeftv/membership/orders/reconcile', {
          trade_no: tradeNo,
        });
        const d = res?.data?.data || {};
        if (d.settled || d.status === 'success') {
          const teamIdHint =
            d?.team?.id || d?.order?.created_team_public_id || d?.order?.team_public_id || '';
          const resolvedKind = modalKind || (d?.order?.action === 'add_seats' ? 'seats' : '');
          await handleSettledMembershipOrder(tradeNo, {
            modalKind: resolvedKind,
            teamIdHint,
          });
          return d;
        }
        if (d.status === 'expired') {
          setCheckoutOrder((prev) =>
            prev && prev.trade_no === tradeNo
              ? { ...prev, status: 'expired' }
              : prev,
          );
          reportVisibleError('该订单已过期关闭，请重新生成付款码。');
          await loadOverview({ silent: true });
          return d;
        }
        reportVisibleError(d.message || '暂未收到支付确认，请完成扫码后稍等几秒再点查单。');
        return d;
      } catch (err) {
        reportVisibleError(err?.message || '查单失败，请稍后重试。');
        return { _error: err };
      } finally {
        if (silent) {
          autoReconcileBusyRef.current = false;
        } else {
          manualReconcileBusyRef.current = false;
          setReconcilingTradeNo('');
          if (inModal) setCheckoutReconciling(false);
        }
      }
    },
    [handleSettledMembershipOrder, loadOverview],
  );

  // Ref for stable access inside timers and one-shot return handler without re-triggering effects.
  const reconcileRef = useRef(reconcileOrderByTradeNo);
  const handleSettledRef = useRef(handleSettledMembershipOrder);
  const loadOverviewRef = useRef(loadOverview);
  useEffect(() => {
    reconcileRef.current = reconcileOrderByTradeNo;
    handleSettledRef.current = handleSettledMembershipOrder;
    loadOverviewRef.current = loadOverview;
  }, [reconcileOrderByTradeNo, handleSettledMembershipOrder, loadOverview]);

  // Countdown + two-tier order observation while a pending checkout order is open:
  // 1) Lightweight read-only GET /api/beeftv/membership/orders every 5s detects instant webhook settlement
  //    without consuming the 1 req / 20s EpayReconcileRateLimit window.
  // 2) Fallback POST /reconcile waits 20s initially (leaving window open for manual "我已付款，立即查单"),
  //    respects retry_after + 1s, pauses when tab is hidden, and stops cleanly on expiry or settlement.
  const pendingCheckoutTradeNo =
    checkoutOrder?.status === 'pending' ? checkoutOrder.trade_no : '';
  const pendingCheckoutExpiresAt =
    checkoutOrder?.status === 'pending' ? checkoutOrder.expires_at || '' : '';
  const pendingCheckoutModal =
    checkoutOrder?.status === 'pending' ? checkoutOrder.modal || '' : '';

  useEffect(() => {
    if (!pendingCheckoutTradeNo) return undefined;
    let cancelled = false;
    const parsedExpires = pendingCheckoutExpiresAt ? Date.parse(pendingCheckoutExpiresAt) : NaN;
    const deadlineMs =
      Number.isFinite(parsedExpires) && parsedExpires > 0
        ? parsedExpires
        : Date.now() + 3 * 60 * 1000;

    const tickCountdown = () => {
      const rem = Math.max(0, Math.ceil((deadlineMs - Date.now()) / 1000));
      setCheckoutCountdownSec(rem);
      if (rem <= 0) {
        setCheckoutOrder((prev) =>
          prev && prev.trade_no === pendingCheckoutTradeNo && prev.status === 'pending'
            ? { ...prev, status: 'expired' }
            : prev,
        );
      }
    };
    tickCountdown();
    const countdownTimer = window.setInterval(tickCountdown, 1000);

    // Lightweight DB order status poll (webhook detector, zero upstream payment cost).
    const statusPollTimer = window.setInterval(async () => {
      if (cancelled || document.visibilityState === 'hidden' || Date.now() >= deadlineMs + 5000) {
        return;
      }
      try {
        const res = await API.get('/api/beeftv/membership/orders', { forceRefresh: true });
        if (cancelled) return;
        const list = Array.isArray(res?.data?.data?.orders) ? res.data.data.orders : [];
        const matched = list.find((item) => item?.trade_no === pendingCheckoutTradeNo);
        if (!matched) return;
        if (matched.status === 'success') {
          const teamIdHint = matched.created_team_public_id || matched.team_public_id || '';
          await handleSettledRef.current(pendingCheckoutTradeNo, {
            modalKind: pendingCheckoutModal,
            teamIdHint,
          });
        } else if (matched.status === 'expired' || matched.status === 'failed') {
          setCheckoutOrder((prev) =>
            prev && prev.trade_no === pendingCheckoutTradeNo
              ? { ...prev, status: 'expired' }
              : prev,
          );
          await loadOverviewRef.current({ silent: true });
        }
      } catch {
        // Ignore transient background read errors.
      }
    }, ORDER_STATUS_POLL_MS);

    // Fallback upstream reconcile delayed 20s so manual clicks never hit 429.
    let reconcileTimer = null;
    const scheduleFallbackReconcile = async () => {
      if (cancelled) return;
      if (document.visibilityState === 'hidden') {
        if (Date.now() < deadlineMs) {
          reconcileTimer = window.setTimeout(scheduleFallbackReconcile, ORDER_STATUS_POLL_MS);
        }
        return;
      }
      const expiredBeforeCall = Date.now() >= deadlineMs;
      let retrySec = AUTO_RECONCILE_DEFAULT_RETRY_SEC;
      const result = await reconcileRef.current(pendingCheckoutTradeNo, {
        silent: true,
        modalKind: pendingCheckoutModal,
      });
      if (cancelled) return;
      if (result?.settled || result?.status === 'success' || result?.status === 'expired') {
        return;
      }
      const serverRetry = Number(result?.retry_after || result?._error?.retryAfter);
      if (Number.isFinite(serverRetry) && serverRetry > 0) {
        retrySec = Math.max(AUTO_RECONCILE_DEFAULT_RETRY_SEC, serverRetry);
      }
      if (expiredBeforeCall || Date.now() >= deadlineMs + 15000) return;
      reconcileTimer = window.setTimeout(scheduleFallbackReconcile, (retrySec + 1) * 1000);
    };
    reconcileTimer = window.setTimeout(scheduleFallbackReconcile, AUTO_RECONCILE_INITIAL_DELAY_MS);

    return () => {
      cancelled = true;
      window.clearInterval(countdownTimer);
      window.clearInterval(statusPollTimer);
      if (reconcileTimer) window.clearTimeout(reconcileTimer);
    };
  }, [pendingCheckoutTradeNo, pendingCheckoutExpiresAt, pendingCheckoutModal]);

  // If redirected back from Alipay full-page return (?payment_return=1&order_id=ALM...),
  // reconcile strictly once and strip the query parameters from the URL.
  useEffect(() => {
    if (initialData !== undefined) return;
    const params = new URLSearchParams(location.search);
    const returnedOrderId = (params.get('order_id') || '').trim();
    if (params.get('payment_return') !== '1' || !returnedOrderId) return;
    if (handledReturnOrderRef.current === returnedOrderId) return;
    handledReturnOrderRef.current = returnedOrderId;
    params.delete('payment_return');
    params.delete('order_id');
    const cleanSearch = params.toString();
    navigate(
      { pathname: location.pathname, search: cleanSearch ? `?${cleanSearch}` : '' },
      { replace: true },
    );
    reconcileRef.current(returnedOrderId, { silent: false });
  }, [location.pathname, location.search, initialData, navigate]);

  const openRenameModal = () => {
    setModalError('');
    setRenameModal({ name: teamDetail?.team?.name || '' });
  };

  const openInviteModal = () => {
    setModalError('');
    setCreatedInvite(null);
    setInviteModal({
      role: 'member',
      limitMode: 'unlimited',
      spendLimitCNY: '',
      storageLimitGB: '',
      cloudSyncEnabled: false,
      maxUses: 1,
      expiresInDays: 7,
      note: '',
    });
  };

  const openEditMember = (member) => {
    setModalError('');
    setMemberModal({
      member,
      role: member.role,
      status: member.status,
      limitMode: member.limit_mode || 'unlimited',
      spendLimitCNY:
        member.limit_mode === 'unlimited'
          ? ''
          : quotaUnitsToCNYInput(member.spend_limit_quota || 0, quotaPerUnit),
      storageLimitGB: bytesToGBInput(member.storage_limit_bytes || 0),
      cloudSyncEnabled: Boolean(member.cloud_sync_enabled),
    });
  };

  const openCreateTeamModal = () => {
    setModalError('');
    setCreateTeamName('');
    setCreateTeamModalOpen(true);
  };

  // --- Actions ---
  const runModalAction = async (fn) => {
    if (busy) return;
    setBusy(true);
    setModalError('');
    try {
      await fn();
    } catch (err) {
      setModalError(err.message || '操作失败，请重试。');
    } finally {
      setBusy(false);
    }
  };

  const handlePurgeTrash = async (teamId = '') => {
    if (busy) return;
    setBusy(true);
    setInlineError('');
    try {
      const res = await API.post(
        '/api/beeftv/cloud-sync/trash/purge',
        teamId ? { team_id: teamId } : {},
      );
      const d = res?.data?.data || {};
      const freed = Number(d.freed_bytes || 0);
      showSuccess(
        freed > 0
          ? `回收站已清理，释放 ${formatBytes(freed)}`
          : '回收站已清空',
      );
      await refreshAll();
    } catch (err) {
      setInlineError(err.message || '清理回收站失败，请重试。');
    } finally {
      setBusy(false);
    }
  };

  const beginMembershipCheckout = async ({ modal, payload, fallbackDesc, paymentMethod }) => {
    const useMobileAlipayPage =
      paymentMethod === 'alipay_direct' && isMobileWalletViewport();
    const popup = useMobileAlipayPage ? openPaymentWindow() : null;
    try {
      const res = await API.post('/api/beeftv/membership/orders/checkout', payload);
      const d = res?.data?.data || {};
      const resolvedMethod = d.payment_method || paymentMethod;
      if (resolvedMethod === 'alipay_direct') {
        if (useMobileAlipayPage) {
          const targetHref = resolveAllowedAlipayGatewayURL(d.action_url);
          if (!targetHref || !d.fields || typeof d.fields !== 'object') {
            popup?.close();
            throw new Error('支付宝付款链接无效，请稍后重试。');
          }
          submitPaymentWindow(popup, { url: targetHref, data: d.fields });
          setCheckoutOrder({
            modal,
            status: 'pending',
            trade_no: d.trade_no,
            payment_method: resolvedMethod,
            amount_cny: d.amount_cny,
            description: d.description || fallbackDesc,
            code_url: '',
            qr_embed: null,
            qr_embed_validated: null,
            opened_external: true,
            expires_at: d.expires_at || '',
          });
          return;
        }
        const validatedEmbed = validateAlipayEmbedForm(d.qr_embed);
        if (!validatedEmbed) {
          throw new Error('支付宝付款二维码信息异常，请稍后重试。');
        }
        setCheckoutOrder({
          modal,
          status: 'pending',
          trade_no: d.trade_no,
          payment_method: resolvedMethod,
          amount_cny: d.amount_cny,
          description: d.description || fallbackDesc,
          code_url: '',
          qr_embed: d.qr_embed,
          qr_embed_validated: validatedEmbed,
          opened_external: false,
          expires_at: d.expires_at || '',
        });
        return;
      }
      setCheckoutOrder({
        modal,
        status: 'pending',
        trade_no: d.trade_no,
        payment_method: resolvedMethod,
        amount_cny: d.amount_cny,
        description: d.description || fallbackDesc,
        code_url: d.code_url || '',
        qr_embed: null,
        qr_embed_validated: null,
        opened_external: false,
        expires_at: d.expires_at || '',
      });
    } catch (err) {
      popup?.close();
      throw err;
    }
  };

  const submitSubscribe = async (e) => {
    e.preventDefault();
    if (!subscribeModal) return;
    const {
      plan,
      billingCycle: cycle,
      teamMode,
      teamPublicId,
      teamName,
      extraSeats,
      paymentMethod,
    } = subscribeModal;
    if (plan.scope === 'team' && teamMode === 'new' && !teamName.trim()) {
      setModalError('请输入团队名称。');
      return;
    }
    if (!paymentMethod) {
      setModalError('请选择微信支付或支付宝。');
      return;
    }
    await runModalAction(async () => {
      const payload = {
        action: 'subscribe',
        plan_code: plan.code,
        billing_cycle: cycle,
        payment_method: paymentMethod,
      };
      if (plan.scope === 'team') {
        payload.extra_seats = Math.max(0, Number(extraSeats) || 0);
        if (teamMode === 'existing' && teamPublicId) {
          payload.team_public_id = teamPublicId;
        } else {
          payload.team_name = teamName.trim();
        }
      }
      await beginMembershipCheckout({
        modal: 'subscribe',
        payload,
        fallbackDesc: plan.name,
        paymentMethod,
      });
    });
  };

  const submitCreateTeam = async (e) => {
    e.preventDefault();
    const name = createTeamName.trim();
    if (!name) {
      setModalError('请输入团队名称。');
      return;
    }
    await runModalAction(async () => {
      const res = await API.post('/api/beeftv/teams', { name });
      const createdId = res?.data?.data?.team?.id || '';
      setCreateTeamModalOpen(false);
      setCreateTeamName('');
      showSuccess('免费团队已创建，可立即转入算力余额并邀请成员');
      await loadOverview({ silent: true });
      if (isDedicatedCloudSpace) {
        navigate(createdId ? `/console/team?team=${encodeURIComponent(createdId)}` : '/console/team');
        return;
      }
      tabPinnedRef.current = true;
      setActiveTab('team');
      if (createdId) {
        setSelectedTeamId(createdId);
        await loadTeamDetail(createdId);
      }
    });
  };

  const submitJoinTeam = async (e) => {
    e.preventDefault();
    const code = joinCode.trim();
    if (!code) {
      setModalError('请输入团队邀请码。');
      return;
    }
    await runModalAction(async () => {
      const res = await API.post('/api/beeftv/teams/invites/accept', { invite_code: code });
      const joinedTeamId = res?.data?.data?.team?.id || '';
      setJoinModalOpen(false);
      setJoinCode('');
      showSuccess('已成功加入团队');
      await loadOverview({ silent: true });
      if (isDedicatedCloudSpace) {
        navigate(joinedTeamId ? `/console/team?team=${encodeURIComponent(joinedTeamId)}` : '/console/team');
        return;
      }
      tabPinnedRef.current = true;
      setActiveTab('team');
      if (joinedTeamId) {
        setSelectedTeamId(joinedTeamId);
        await loadTeamDetail(joinedTeamId);
      }
    });
  };

  const submitTransfer = async (e) => {
    e.preventDefault();
    if (!transferModal || !effectiveTeamId) return;
    const err = validateCNYInput(transferModal.amountCNY, { allowZero: false });
    if (err) {
      setModalError(err);
      return;
    }
    await runModalAction(async () => {
      await API.post(`/api/beeftv/teams/${encodeURIComponent(effectiveTeamId)}/wallet/transfer`, {
        direction: transferModal.direction,
        amount_cny: transferModal.amountCNY.trim(),
        note: transferModal.note.trim(),
        request_id: transferModal.requestId,
      });
      setTransferModal(null);
      showSuccess(
        transferModal.direction === 'to_team' ? '已转入团队共享余额池' : '已退回至个人账户余额',
      );
      await loadOverview({ silent: true });
      await loadTeamDetail(effectiveTeamId);
      await loadTeamLedger(effectiveTeamId, 1);
    });
  };

  const submitAddSeats = async (e) => {
    e.preventDefault();
    if (!seatsModal || !effectiveTeamId) return;
    const count = Math.floor(Number(seatsModal.addSeats) || 0);
    if (count <= 0) {
      setModalError('增购席位数必须大于 0。');
      return;
    }
    if (!seatsModal.paymentMethod) {
      setModalError('请选择微信支付或支付宝。');
      return;
    }
    await runModalAction(async () => {
      await beginMembershipCheckout({
        modal: 'seats',
        payload: {
          action: 'add_seats',
          team_public_id: effectiveTeamId,
          add_seats: count,
          payment_method: seatsModal.paymentMethod,
        },
        fallbackDesc: `增购 ${count} 个团队席位`,
        paymentMethod: seatsModal.paymentMethod,
      });
    });
  };

  const submitRenameTeam = async (e) => {
    e.preventDefault();
    if (!renameModal || !effectiveTeamId) return;
    const nextName = renameModal.name.trim();
    if (!nextName) {
      setModalError('请输入新的团队名称。');
      return;
    }
    await runModalAction(async () => {
      await API.put(`/api/beeftv/teams/${encodeURIComponent(effectiveTeamId)}`, { name: nextName });
      setRenameModal(null);
      showSuccess('团队名称已更新');
      await loadOverview({ silent: true });
      await loadTeamDetail(effectiveTeamId);
    });
  };

  const submitCreateInvite = async (e) => {
    e.preventDefault();
    if (!inviteModal || !effectiveTeamId) return;
    if (inviteModal.limitMode !== 'unlimited') {
      const err = validateCNYInput(inviteModal.spendLimitCNY, { allowZero: true });
      if (err) {
        setModalError(err);
        return;
      }
      if (!inviteModal.spendLimitCNY.trim()) {
        setModalError('请输入预设额度上限（元）。');
        return;
      }
    }
    const parsedStorage = parseGBInputToBytes(inviteModal.storageLimitGB, { allowZero: true });
    if (parsedStorage.error) {
      setModalError(parsedStorage.error);
      return;
    }
    const maxUsesNum = Math.floor(Number(inviteModal.maxUses));
    if (!Number.isFinite(maxUsesNum) || maxUsesNum < 1 || maxUsesNum > 50) {
      setModalError('最多可使用人数须在 1 到 50 人之间。');
      return;
    }
    const expiresDaysNum = Math.floor(Number(inviteModal.expiresInDays));
    if (!Number.isFinite(expiresDaysNum) || expiresDaysNum < 1 || expiresDaysNum > 30) {
      setModalError('有效天数须在 1 到 30 天之间。');
      return;
    }
    await runModalAction(async () => {
      const payload = {
        role: isTeamOwner ? inviteModal.role : 'member',
        limit_mode: inviteModal.limitMode,
        storage_limit_bytes: parsedStorage.bytes,
        cloud_sync_enabled: Boolean(inviteModal.cloudSyncEnabled),
        max_uses: maxUsesNum,
        expires_hours: expiresDaysNum * 24,
        note: inviteModal.note.trim(),
      };
      if (inviteModal.limitMode !== 'unlimited') {
        payload.spend_limit_cny = inviteModal.spendLimitCNY.trim();
      }
      const res = await API.post(
        `/api/beeftv/teams/${encodeURIComponent(effectiveTeamId)}/invites`,
        payload,
      );
      const data = res?.data?.data || {};
      setCreatedInvite({ code: data.invite_code || '', invite: data.invite || null });
      showSuccess('邀请码已生成，请及时复制分享给成员');
      await loadTeamDetail(effectiveTeamId);
    });
  };

  const revokeInvite = async (inviteId) => {
    if (!effectiveTeamId || busy) return;
    setBusy(true);
    setInlineError('');
    try {
      await API.delete(
        `/api/beeftv/teams/${encodeURIComponent(effectiveTeamId)}/invites/${inviteId}`,
      );
      showSuccess('邀请码已撤销');
      await loadTeamDetail(effectiveTeamId);
    } catch (err) {
      setInlineError(err.message || '撤销失败，请重试。');
    } finally {
      setBusy(false);
    }
  };

  const toggleMemberCloudSyncSeat = async (member) => {
    if (!effectiveTeamId || !member || busy) return;
    const nextEnabled = !member.cloud_sync_enabled;
    setBusy(true);
    setInlineError('');
    try {
      await API.put(
        `/api/beeftv/teams/${encodeURIComponent(effectiveTeamId)}/members/${member.user_id}`,
        { cloud_sync_enabled: nextEnabled },
      );
      showSuccess(nextEnabled ? '已为该成员分配云同步席位' : '已回收该成员的云同步席位');
      await Promise.all([loadOverview({ silent: true }), loadTeamDetail(effectiveTeamId)]);
    } catch (err) {
      setInlineError(err?.message || '调整云同步席位失败，请重试。');
    } finally {
      setBusy(false);
    }
  };

  const submitEditMember = async (e) => {
    e.preventDefault();
    if (!memberModal || !effectiveTeamId) return;
    if (memberModal.limitMode !== 'unlimited') {
      const err = validateCNYInput(memberModal.spendLimitCNY, { allowZero: true });
      if (err) {
        setModalError(err);
        return;
      }
      if (!memberModal.spendLimitCNY.trim()) {
        setModalError('请输入额度上限（元）。');
        return;
      }
    }
    const parsedStorage = parseGBInputToBytes(memberModal.storageLimitGB, { allowZero: true });
    if (parsedStorage.error) {
      setModalError(parsedStorage.error);
      return;
    }
    await runModalAction(async () => {
      const payload = {
        status: memberModal.status,
        limit_mode: memberModal.limitMode,
        storage_limit_bytes: parsedStorage.bytes,
        cloud_sync_enabled: Boolean(memberModal.cloudSyncEnabled),
      };
      if (isTeamOwner && memberModal.member?.role !== 'owner') {
        payload.role = memberModal.role;
      }
      if (memberModal.member?.role === 'owner') {
        delete payload.status;
      }
      if (memberModal.limitMode !== 'unlimited') {
        payload.spend_limit_cny = memberModal.spendLimitCNY.trim();
      } else {
        payload.spend_limit_quota = 0;
      }
      await API.put(
        `/api/beeftv/teams/${encodeURIComponent(effectiveTeamId)}/members/${memberModal.member.user_id}`,
        payload,
      );
      setMemberModal(null);
      showSuccess('成员设置已保存');
      await Promise.all([loadOverview({ silent: true }), loadTeamDetail(effectiveTeamId)]);
    });
  };

  const confirmRemoveMember = async () => {
    if (!removeTarget || !effectiveTeamId) return;
    await runModalAction(async () => {
      await API.delete(
        `/api/beeftv/teams/${encodeURIComponent(effectiveTeamId)}/members/${removeTarget.user_id}`,
      );
      const wasSelf = removeTarget.isSelf;
      setRemoveTarget(null);
      showSuccess(wasSelf ? '已退出团队' : '已移除该成员');
      await loadOverview({ silent: true });
      if (!wasSelf) {
        await loadTeamDetail(effectiveTeamId);
      } else {
        setTeamDetail(null);
      }
    });
  };

  const studioPlan = useMemo(() => plans.find((p) => p.code === 'studio') || null, [plans]);
  const subscribeCostFen = subscribeModal
    ? computeSubscribeCostFen(
        subscribeModal.plan,
        subscribeModal.billingCycle,
        subscribeModal.extraSeats,
      )
    : 0;
  const nowSeconds = Math.floor(Date.now() / 1000);
  const selectedRenewTeam =
    subscribeModal?.plan?.scope === 'team' && subscribeModal.teamMode === 'existing'
      ? ownedTeams.find((t) => t?.team?.id === subscribeModal.teamPublicId) || null
      : null;
  const subscribeSeatsLocked = Boolean(
    selectedRenewTeam &&
      Number(selectedRenewTeam.membership?.current_period_end || 0) > nowSeconds,
  );
  const seatExpansionMaxAdd = useMemo(() => {
    const maxSeats = Number(studioPlan?.max_seats || 200);
    const currentLimit = Number(activeTeamDetail?.membership?.seat_limit || 5);
    return Math.max(1, Math.min(100, maxSeats - currentLimit));
  }, [studioPlan, activeTeamDetail]);
  const seatExpansionCostFen = seatsModal
    ? estimateSeatExpansionFen(
        studioPlan,
        activeTeamDetail?.membership?.billing_cycle || 'monthly',
        seatsModal.addSeats,
        activeTeamDetail?.membership?.current_period_end || 0,
        nowSeconds,
      )
    : 0;

  const personalStorageLimit = Number(
    personalCloudSync?.storage_limit_bytes || personalMembership?.storage_limit_bytes || 0,
  );
  const personalStorageUsed = Number(personalCloudSync?.storage_used_bytes || 0);
  const personalStoragePct = percentUsed(personalStorageUsed, personalStorageLimit);
  const personalDownloadLimit = Number(
    personalCloudSync?.monthly_download_limit_bytes || personalMembership?.monthly_download_bytes || 0,
  );
  const personalDownloadUsed = Number(personalCloudSync?.monthly_download_used_bytes || 0);
  const personalTrashCount = Number(personalCloudSync?.trash_canvas_count || 0);
  const personalCanvasCount = Number(personalCloudSync?.canvas_count || 0);

  const studioActivatedTeams = useMemo(
    () =>
      teams.filter(
        (t) =>
          t?.membership?.status === 'active' || t?.membership?.status === 'grace',
      ),
    [teams],
  );
  const studioExpiredTeams = useMemo(
    () => teams.filter((t) => t?.membership?.status === 'expired'),
    [teams],
  );

  const pageHeading = isDedicatedCloudSpace
    ? '云空间'
    : isDedicatedTeam
      ? '团队'
      : '会员与团队';
  const pageSubtitle = isDedicatedCloudSpace
    ? '管理个人与团队云同步空间、套餐订阅与独立支付记录；基础团队协作与算力共享池免费开放。'
    : isDedicatedTeam
      ? '免费创建团队共享算力池、分配成员消费限额与查看消耗明细，按需分配云同步席位。'
      : '管理个人云同步会员与空间用量，或通过团队共享池统一调配成员算力与云空间。';

  return (
    <main className='global-console-page enterprise-membership-page'>
      <div className='global-console-shell'>
        <section className='global-workspace' aria-labelledby='membership-page-title'>
          <header className='global-workspace-header'>
            <div className='global-workspace-title'>
              <h1 id='membership-page-title'>{pageHeading}</h1>
              <p className='enterprise-membership-subtitle'>{pageSubtitle}</p>
            </div>
            <div className='enterprise-membership-header-actions'>
              {isDedicatedTeam && (
                <button
                  type='button'
                  className='global-button'
                  disabled={busy}
                  onClick={openCreateTeamModal}
                >
                  <Plus aria-hidden='true' />
                  免费创建团队
                </button>
              )}
              {isDedicatedCloudSpace ? (
                <Link className='global-button secondary' to='/console/team'>
                  <Users aria-hidden='true' />
                  管理团队
                </Link>
              ) : (
                <button
                  type='button'
                  className='global-button secondary'
                  disabled={busy}
                  onClick={() => {
                    setModalError('');
                    setJoinCode('');
                    setJoinModalOpen(true);
                  }}
                >
                  <Ticket aria-hidden='true' />
                  输入邀请码加入团队
                </button>
              )}
              <button
                type='button'
                className='global-row-action'
                disabled={loading || busy}
                onClick={refreshAll}
              >
                <RefreshCw aria-hidden='true' />
                刷新
              </button>
            </div>
          </header>

          <div className='global-workspace-content'>
            {loading ? (
              <FeedbackState
                kind='loading'
                title={
                  isDedicatedCloudSpace
                    ? '正在读取云空间信息…'
                    : isDedicatedTeam
                      ? '正在读取团队信息…'
                      : '正在读取会员与团队信息…'
                }
              />
            ) : loadError ? (
              <FeedbackState kind='error' title={loadError} onRetry={() => loadOverview()} />
            ) : (
              <>
                {inlineError && <FeedbackState kind='error' inline title={inlineError} />}

                {/* Top Summary Strip: shown on Cloud Space page and legacy combined view */}
                {!isDedicatedTeam && (
                  <div className='enterprise-membership-summary'>
                    <div className='enterprise-membership-metric'>
                      <span className='enterprise-membership-metric-label'>个人云空间</span>
                      <div className='enterprise-membership-metric-value'>
                        <span>{personalMembership?.plan_name || '免费版'}</span>
                        {personalMembership?.plan_code !== 'free' &&
                          personalMembership?.status === 'active' && (
                            <span className='enterprise-pill enterprise-pill--success'>生效中</span>
                          )}
                        {personalMembership?.plan_code !== 'free' &&
                          personalMembership?.status === 'grace' && (
                            <span className='enterprise-pill enterprise-pill--warn'>宽限期</span>
                          )}
                      </div>
                      {personalStorageLimit > 0 && (
                        <div className='enterprise-meter-block'>
                          <div className='enterprise-meter-track' aria-hidden='true'>
                            <div
                              className='enterprise-meter-fill'
                              style={{ width: `${personalStoragePct}%` }}
                            />
                          </div>
                          <div className='enterprise-membership-metric-meta'>
                            <span className='tabular-nums'>
                              已用 {formatBytes(personalStorageUsed)} / {formatBytes(personalStorageLimit)}
                              {personalCloudSync ? ` · ${personalCanvasCount} 个画布` : ''}
                            </span>
                            {personalTrashCount > 0 && (
                              <button
                                type='button'
                                className='enterprise-inline-action'
                                disabled={busy}
                                onClick={() => handlePurgeTrash('')}
                              >
                                <Trash2 size={12} aria-hidden='true' />
                                清理回收站（{personalTrashCount}）
                              </button>
                            )}
                          </div>
                        </div>
                      )}
                      <div className='enterprise-membership-metric-meta'>
                        <span className='tabular-nums'>
                          {personalDownloadLimit > 0
                            ? `本月下载 ${formatBytes(personalDownloadUsed)} / ${formatBytes(personalDownloadLimit)}`
                            : ''}
                          {personalDownloadLimit > 0 ? ' · ' : ''}
                          {personalMembership?.current_period_end
                            ? `${formatDateShort(personalMembership.current_period_end)} 到期`
                            : '基础版长期有效'}
                        </span>
                      </div>
                    </div>

                    <div className='enterprise-membership-metric'>
                      <span className='enterprise-membership-metric-label'>个人算力余额</span>
                      <div className='enterprise-membership-metric-value'>
                        <span>{fmtQuota(walletQuota)}</span>
                      </div>
                      <div className='enterprise-membership-metric-meta'>
                        <span>仅用于模型算力消耗及转入团队池（云空间独立扫码结算）</span>
                        <Link className='enterprise-membership-inline-link' to='/console/topup'>
                          去充值
                        </Link>
                      </div>
                    </div>

                    <div className='enterprise-membership-metric'>
                      <span className='enterprise-membership-metric-label'>团队云空间</span>
                      <div className='enterprise-membership-metric-value'>
                        <span>
                          {studioActivatedTeams.length > 0
                            ? `${studioActivatedTeams.length} 个团队已开通`
                            : studioExpiredTeams.length > 0
                              ? `${studioExpiredTeams.length} 个团队已到期`
                              : teams.length > 0
                                ? `${teams.length} 个免费团队`
                                : '按需开通'}
                        </span>
                      </div>
                      <div className='enterprise-membership-metric-meta'>
                        <span>
                          {teams.length > 0
                            ? `个人与团队云空间严格隔离 · 账期 ${billingMonth || '本月'}`
                            : '可先免费创建团队共享算力池，需要云同步时再开通 Studio'}
                        </span>
                        <Link className='enterprise-membership-inline-link' to='/console/team'>
                          前往团队管理
                        </Link>
                      </div>
                    </div>
                  </div>
                )}

                {/* Section Switcher / Billing Cycle Bar */}
                {(!isDedicatedTeam || (!isDedicatedCloudSpace && !isDedicatedTeam)) && (
                  <div className='enterprise-membership-tabs-bar'>
                    {!isDedicatedCloudSpace && !isDedicatedTeam ? (
                      <div className='enterprise-membership-segmented' role='tablist' aria-label='会员与团队视图'>
                        <button
                          type='button'
                          role='tab'
                          aria-selected={activeTab === 'plans'}
                          className={activeTab === 'plans' ? 'is-selected' : ''}
                          onClick={() => {
                            tabPinnedRef.current = true;
                            setActiveTab('plans');
                          }}
                        >
                          云空间方案
                        </button>
                        <button
                          type='button'
                          role='tab'
                          aria-selected={activeTab === 'team'}
                          className={activeTab === 'team' ? 'is-selected' : ''}
                          onClick={() => {
                            tabPinnedRef.current = true;
                            setActiveTab('team');
                          }}
                        >
                          团队与余额调控
                          {teams.length > 0 && (
                            <span className='enterprise-membership-tab-badge'>{teams.length}</span>
                          )}
                        </button>
                      </div>
                    ) : (
                      <h2 className='enterprise-plans-section-title'>云空间套餐方案</h2>
                    )}

                    {activeTab === 'plans' && (
                      <div className='enterprise-membership-segmented' role='group' aria-label='计费周期'>
                        <button
                          type='button'
                          aria-pressed={billingCycle === 'monthly'}
                          className={billingCycle === 'monthly' ? 'is-selected' : ''}
                          onClick={() => setBillingCycle('monthly')}
                        >
                          按月付
                        </button>
                        <button
                          type='button'
                          aria-pressed={billingCycle === 'yearly'}
                          className={billingCycle === 'yearly' ? 'is-selected' : ''}
                          onClick={() => setBillingCycle('yearly')}
                        >
                          按年付
                        </button>
                      </div>
                    )}
                  </div>
                )}

                {activeTab === 'plans' && (
                  <MembershipPlansTab
                    plans={plans}
                    billingCycle={billingCycle}
                    personalMembership={personalMembership}
                    ownedTeams={ownedTeams}
                    membershipOrders={membershipOrders}
                    busy={busy}
                    reconcilingTradeNo={reconcilingTradeNo}
                    onSubscribe={(plan) => openSubscribe(plan)}
                    onRecheckOrder={(tradeNo) =>
                      reconcileOrderByTradeNo(tradeNo, { silent: false })
                    }
                  />
                )}

                {activeTab === 'team' && (
                  <TeamControlTab
                    teams={teams}
                    effectiveTeamId={effectiveTeamId}
                    onSelectTeam={setSelectedTeamId}
                    activeTeamDetail={activeTeamDetail}
                    teamLoading={teamLoading}
                    teamError={teamError}
                    onRetryTeamDetail={() => loadTeamDetail(effectiveTeamId)}
                    isTeamManager={isTeamManager}
                    isTeamOwner={isTeamOwner}
                    currentUserId={currentUserId}
                    billingMonth={billingMonth}
                    studioPlan={studioPlan}
                    busy={busy}
                    fmtQuota={fmtQuota}
                    ledgerData={ledgerData}
                    ledgerPage={ledgerPage}
                    ledgerLoading={ledgerLoading}
                    ledgerError={ledgerError}
                    onLedgerPageChange={setLedgerPage}
                    onRetryLedger={() => loadTeamLedger(effectiveTeamId, ledgerPage)}
                    onOpenCreateTeam={openCreateTeamModal}
                    onOpenSubscribe={openSubscribe}
                    onOpenJoinModal={() => {
                      setModalError('');
                      setJoinCode('');
                      setJoinModalOpen(true);
                    }}
                    onOpenTransfer={openTransfer}
                    onOpenSeatsModal={openSeatsModal}
                    onOpenRenameModal={openRenameModal}
                    onOpenInviteModal={openInviteModal}
                    onRevokeInvite={revokeInvite}
                    onOpenEditMember={openEditMember}
                    onToggleMemberCloudSyncSeat={toggleMemberCloudSyncSeat}
                    onRequestRemoveMember={(target) => {
                      setModalError('');
                      setRemoveTarget(target);
                    }}
                    onPurgeTeamTrash={(tid) => handlePurgeTrash(tid)}
                    onSwitchToPlans={() => {
                      if (isDedicatedTeam) {
                        navigate('/console/cloud-space');
                        return;
                      }
                      tabPinnedRef.current = true;
                      setActiveTab('plans');
                    }}
                  />
                )}
              </>
            )}
          </div>
        </section>
      </div>

      <MembershipModals
        busy={busy}
        modalError={modalError}
        setModalError={setModalError}
        walletQuota={walletQuota}
        fmtQuota={fmtQuota}
        ownedTeams={ownedTeams}
        findOwnedTeamExtraSeats={findOwnedTeamExtraSeats}
        isTeamOwner={isTeamOwner}
        teamDetail={activeTeamDetail}
        paymentMethods={paymentMethods}
        checkoutOrder={checkoutOrder}
        checkoutCountdownSec={checkoutCountdownSec}
        checkoutReconciling={checkoutReconciling}
        onManualReconcileOrder={() =>
          checkoutOrder?.trade_no &&
          reconcileOrderByTradeNo(checkoutOrder.trade_no, {
            silent: false,
            modalKind: checkoutOrder.modal,
          })
        }
        onResetCheckoutOrder={() => {
          setCheckoutOrder(null);
          setCheckoutCountdownSec(0);
          setModalError('');
        }}
        onCloseCheckoutModal={closeCheckoutModal}
        subscribeModal={subscribeModal}
        setSubscribeModal={setSubscribeModal}
        subscribeCostFen={subscribeCostFen}
        subscribeSeatsLocked={subscribeSeatsLocked}
        onSubmitSubscribe={submitSubscribe}
        createTeamModalOpen={createTeamModalOpen}
        setCreateTeamModalOpen={setCreateTeamModalOpen}
        createTeamName={createTeamName}
        setCreateTeamName={setCreateTeamName}
        onSubmitCreateTeam={submitCreateTeam}
        joinModalOpen={joinModalOpen}
        setJoinModalOpen={setJoinModalOpen}
        joinCode={joinCode}
        setJoinCode={setJoinCode}
        onSubmitJoinTeam={submitJoinTeam}
        transferModal={transferModal}
        setTransferModal={setTransferModal}
        onSubmitTransfer={submitTransfer}
        seatsModal={seatsModal}
        setSeatsModal={setSeatsModal}
        seatExpansionMaxAdd={seatExpansionMaxAdd}
        seatExpansionCostFen={seatExpansionCostFen}
        onSubmitAddSeats={submitAddSeats}
        renameModal={renameModal}
        setRenameModal={setRenameModal}
        onSubmitRenameTeam={submitRenameTeam}
        inviteModal={inviteModal}
        setInviteModal={setInviteModal}
        createdInvite={createdInvite}
        setCreatedInvite={setCreatedInvite}
        onSubmitCreateInvite={submitCreateInvite}
        memberModal={memberModal}
        setMemberModal={setMemberModal}
        onSubmitEditMember={submitEditMember}
        removeTarget={removeTarget}
        setRemoveTarget={setRemoveTarget}
        onConfirmRemoveMember={confirmRemoveMember}
      />
    </main>
  );
}
