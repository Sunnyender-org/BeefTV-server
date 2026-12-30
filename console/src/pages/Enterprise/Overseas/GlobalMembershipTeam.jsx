import React, { useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react';
import { useLocation, useNavigate } from 'react-router-dom';
import { Plus, RefreshCw, Ticket } from 'lucide-react';
import { UserContext } from '../../../context/User';
import { StatusContext } from '../../../context/Status';
import { API, getQuotaPerUnit } from './runtime';
import { showError, showSuccess } from '../../../helpers/utils.jsx';
import { isGlobalSiteHost } from '../../../helpers/site-context';
import { isBeefTVGlobalHost } from '../../../helpers/site-brand';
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
import PersonalCloudSummary from './PersonalCloudSummary';
import MembershipPlansTab from './MembershipPlansTab';
import TeamControlTab from './TeamControlTab';
import MembershipModals from './MembershipModals';
import {
  bytesToGBInput,
  computeSubscribeCostMinor,
  estimateSeatExpansionMinor,
  formatBytes,
  makeClientRequestId,
  parseGBInputToBytes,
  validateCNYInput,
} from './membership-team-helpers.mjs';
import './enterprise-membership.css';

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

  const currency = String(overview?.currency || 'CNY').trim().toUpperCase() === 'USD' ? 'USD' : 'CNY';

  const fmtQuota = useCallback(
    (q) => {
      const val = Number(q || 0) / quotaPerUnit;
      return new Intl.NumberFormat(currency === 'USD' ? 'en-US' : 'zh-CN', {
        style: 'currency',
        currency,
        minimumFractionDigits: 2,
        maximumFractionDigits: 2,
      }).format(val);
    },
    [quotaPerUnit, currency],
  );

  const plans = overview?.plans || [];
  const personalMembership = overview?.personal_membership || null;
  const personalCloudSync = overview?.cloud_sync || null;
  const teams = overview?.teams || [];
  const walletQuota = Number(overview?.wallet_quota || 0);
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
        setLoadError(err.message || (isGlobalSiteHost() ? 'Unable to load membership and team details. Please try again.' : '无法加载会员与团队信息，请稍后重试。'));
      }
      return null;
    } finally {
      if (reqId === generationRef.current) setLoading(false);
    }
  }, []);

  const loadTeamDetail = useCallback(async (teamId) => {
    if (!teamId) {
      setTeamDetail(null);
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
    } catch (err) {
      if (reqId === teamGenRef.current) {
        setTeamError(err.message || (isGlobalSiteHost() ? 'Unable to load team details. Please try again.' : '无法加载团队详情，请稍后重试。'));
      }
    } finally {
      if (reqId === teamGenRef.current) setTeamLoading(false);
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

  const refreshAll = async () => {
    const data = await loadOverview({ silent: true });
    const targetId = effectiveTeamId || data?.teams?.[0]?.team?.id || '';
    if (activeTab === 'team' && targetId) {
      await loadTeamDetail(targetId);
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
        }
      } else if (activeTab === 'team' && effectiveTeamId) {
        await loadTeamDetail(effectiveTeamId);
      } else if (nextData?.teams?.length > 0 && modalKind === 'seats' && !isDedicatedCloudSpace) {
        await loadTeamDetail(effectiveTeamId || nextData.teams[0].team.id);
      }
    },
    [activeTab, effectiveTeamId, isDedicatedCloudSpace, loadOverview, loadTeamDetail],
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
        if (d.status === 'expired' || d.status === 'failed') {
          setCheckoutOrder((prev) =>
            prev && prev.trade_no === tradeNo
              ? { ...prev, status: d.status }
              : prev,
          );
          await loadOverview({ silent: true });
          if (!inModal) reportVisibleError(d.status === 'expired' ? (currency === 'USD' ? 'This order has expired.' : '订单已过期。') : (currency === 'USD' ? 'Payment failed. Please try again.' : '订单支付失败。'));
          return d;
        }
        reportVisibleError(d.message || (currency === 'USD' ? 'Payment is not confirmed yet. Please wait a few seconds after paying and check again.' : '暂未收到支付确认，请完成扫码后稍等几秒再点查单。'));
        return d;
      } catch (err) {
        reportVisibleError(err?.message || (currency === 'USD' ? 'Unable to check order status. Please try again shortly.' : '查单失败，请稍后重试。'));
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
    [currency, handleSettledMembershipOrder, loadOverview],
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
            ? { ...prev, status: 'qr_expired' }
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
              ? { ...prev, status: matched.status }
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
      if (result?.settled || result?.status === 'success' || result?.status === 'expired' || result?.status === 'failed') {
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

  const changeMemberStatus = async (member, status) => {
    if (busy || !effectiveTeamId || member.status === status) return;
    setBusy(true);
    try {
      const res = await API.put(
        `/api/beeftv/teams/${encodeURIComponent(effectiveTeamId)}/members/${member.user_id}`,
        { status },
      );
      if (res?.data?.data?.member?.status !== status) throw new Error('未能确认成员状态，请刷新后重试。');
      setTeamDetail(detail => {
        if (detail?.team?.id !== effectiveTeamId) return detail;
        return {
          ...detail,
          members: detail.members.map(row => row.user_id === member.user_id ? { ...row, status } : row),
        };
      });
      showSuccess(status === 'active' ? '已恢复该成员的团队权限' : '已暂停该成员的团队算力和云空间访问，可随时恢复');
    } catch (err) {
      showError(err.message || (currency === 'USD' ? 'Failed to update member status. Please try again.' : '修改成员状态失败，请重试。'));
    } finally {
      setBusy(false);
      requestAnimationFrame(() => document.getElementById(`member-status-${member.user_id}`)?.focus({ preventScroll: true }));
    }
  };

  const saveMemberModels = async (member, excludedModels) => {
    setBusy(true);
    try {
      const res = await API.put(
        `/api/beeftv/teams/${encodeURIComponent(effectiveTeamId)}/members/${member.user_id}`,
        { excluded_models: excludedModels },
      );
      const saved = res?.data?.data?.member?.excluded_models;
      if (!Array.isArray(saved)) throw new Error('未能确认模型权限，请刷新后重试。');
      setTeamDetail(detail => {
        if (detail?.team?.id !== effectiveTeamId) return detail;
        return {
          ...detail,
          members: detail.members.map(row => row.user_id === member.user_id
            ? { ...row, excluded_models: saved }
            : row),
        };
      });
      showSuccess(saved.length ? `已排除 ${saved.length} 个模型` : '已恢复全模型');
    } finally {
      setBusy(false);
    }
  };

  const clearMemberLimit = async (member) => {
    if (!effectiveTeamId || busy) return;
    if (member.limit_mode === 'unlimited') {
      setMemberModal(null);
      return;
    }
    setBusy(true);
    setModalError('');
    try {
      const limit = { limit_mode: 'unlimited', spend_limit_quota: 0 };
      await API.put(
        `/api/beeftv/teams/${encodeURIComponent(effectiveTeamId)}/members/${member.user_id}`,
        limit,
      );
      setTeamDetail(detail => {
        if (detail?.team?.id !== effectiveTeamId) return detail;
        return {
          ...detail,
          members: detail.members.map(row => row.user_id === member.user_id
            ? { ...row, ...limit, has_limit: false, remaining_limit_quota: 0 }
            : row),
        };
      });
      setMemberModal(null);
      showSuccess('消耗上限已设为不限额');
    } catch (err) {
      const message = err.message || (currency === 'USD' ? 'Failed to remove spend limit. Please try again.' : '取消限额失败，请重试。');
      if (memberModal) setModalError(message);
      else showError(message);
    } finally {
      setBusy(false);
    }
  };

  const openEditMember = (member, section = 'permissions', limitMode = member.limit_mode || 'unlimited') => {
    if (section === 'limit' && limitMode === 'unlimited') {
      return clearMemberLimit(member);
    }
    setModalError('');
    setMemberModal({
      member,
      section,
      role: member.role,
      limitMode,
      spendLimitCNY:
        !member.limit_mode || member.limit_mode === 'unlimited'
          ? ''
          : quotaUnitsToCNYInput(member.spend_limit_quota || 0, quotaPerUnit),
      storageLimitGB: bytesToGBInput(member.storage_limit_bytes || 0),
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
      setModalError(err.message || (currency === 'USD' ? 'Action failed. Please try again.' : '操作失败，请重试。'));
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
      setInlineError(err.message || (currency === 'USD' ? 'Failed to clear trash. Please try again.' : '清理回收站失败，请重试。'));
    } finally {
      setBusy(false);
    }
  };

  const beginMembershipCheckout = async ({ modal, payload, fallbackDesc, paymentMethod }) => {
    const useMobileAlipayPage =
      paymentMethod === 'alipay_direct' && isMobileWalletViewport();
    const useCardExternalPage = paymentMethod === 'anyway_card';
    const popup = useMobileAlipayPage || useCardExternalPage ? openPaymentWindow() : null;
    try {
      const res = await API.post('/api/beeftv/membership/orders/checkout', payload);
      const d = res?.data?.data || {};
      const resolvedMethod = d.payment_method || paymentMethod;
      if (resolvedMethod === 'anyway_card') {
        let targetHref = '';
        try {
          const parsed = new URL(String(d.checkout_url || ''));
          if (parsed.protocol === 'https:') targetHref = parsed.toString();
        } catch {
          targetHref = '';
        }
        if (!targetHref) {
          popup?.close();
          throw new Error('Card checkout link is invalid. Please try again.');
        }
        if (popup && !popup.closed) {
          popup.location.replace(targetHref);
        }
        setCheckoutOrder({
          modal,
          status: 'pending',
          trade_no: d.trade_no,
          payment_method: resolvedMethod,
          currency: 'USD',
          amount_usd: d.amount_usd,
          amount_cny: '',
          checkout_url: targetHref,
          description: d.description || fallbackDesc,
          code_url: '',
          qr_embed: null,
          qr_embed_validated: null,
          opened_external: true,
          expires_at: d.expires_at || '',
        });
        return;
      }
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
      setModalError(currency === 'USD' ? 'Please enter a team name.' : '请输入团队名称。');
      return;
    }
    if (!paymentMethod) {
      setModalError(currency === 'USD' ? 'Please choose card checkout.' : '请选择微信支付或支付宝。');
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
      setModalError(currency === 'USD' ? 'Please enter a team name.' : '请输入团队名称。');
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
      setModalError(currency === 'USD' ? 'Please enter an invite code.' : '请输入团队邀请码。');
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
    });
  };

  const submitAddSeats = async (e) => {
    e.preventDefault();
    if (!seatsModal || !effectiveTeamId) return;
    const count = Math.floor(Number(seatsModal.addSeats) || 0);
    if (count <= 0) {
      setModalError(currency === 'USD' ? 'Number of seats to add must be greater than 0.' : '增购席位数必须大于 0。');
      return;
    }
    if (count > seatExpansionMaxAdd) {
      setModalError(currency === 'USD' ? `You can add up to ${seatExpansionMaxAdd} seats at a time.` : `本次最多可增购 ${seatExpansionMaxAdd} 个席位。`);
      return;
    }
    if (!seatsModal.paymentMethod) {
      setModalError(currency === 'USD' ? 'Please choose card checkout.' : '请选择微信支付或支付宝。');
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
      setModalError(currency === 'USD' ? 'Please enter a new team name.' : '请输入新的团队名称。');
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
      setModalError(currency === 'USD' ? 'Max uses must be between 1 and 50.' : '最多可使用人数须在 1 到 50 人之间。');
      return;
    }
    const expiresDaysNum = Math.floor(Number(inviteModal.expiresInDays));
    if (!Number.isFinite(expiresDaysNum) || expiresDaysNum < 1 || expiresDaysNum > 30) {
      setModalError(currency === 'USD' ? 'Validity must be between 1 and 30 days.' : '有效天数须在 1 到 30 天之间。');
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
      setInlineError(err.message || (currency === 'USD' ? 'Failed to revoke invite. Please try again.' : '撤销失败，请重试。'));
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
      setInlineError(err?.message || (currency === 'USD' ? 'Failed to update cloud sync seat. Please try again.' : '调整云同步席位失败，请重试。'));
    } finally {
      setBusy(false);
    }
  };

  const submitEditMember = async (e) => {
    e.preventDefault();
    if (!memberModal || !effectiveTeamId) return;
    const payload = {};
    if (memberModal.section === 'limit') {
      payload.limit_mode = memberModal.limitMode;
      const amount = memberModal.spendLimitCNY.trim();
      const err = validateCNYInput(amount, { allowZero: true });
      if (err || !amount) {
        setModalError(err || '请输入额度上限（元）。');
        return;
      }
      payload.spend_limit_cny = amount;
    } else {
      if (memberModal.member.role !== 'owner' && isTeamOwner && memberModal.role !== memberModal.member.role) {
        payload.role = memberModal.role;
      }
      if (memberModal.storageLimitGB !== bytesToGBInput(memberModal.member.storage_limit_bytes)) {
        const storage = parseGBInputToBytes(memberModal.storageLimitGB, { allowZero: true });
        if (storage.error) {
          setModalError(storage.error);
          return;
        }
        payload.storage_limit_bytes = storage.bytes;
      }
      if (Object.keys(payload).length === 0) {
        setMemberModal(null);
        return;
      }
    }
    await runModalAction(async () => {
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
      const path = `/api/beeftv/teams/${encodeURIComponent(effectiveTeamId)}/members/${removeTarget.user_id}`;
      if (removeTarget.revoke) {
        if (removeTarget.teamId !== effectiveTeamId) throw new Error('当前团队已切换，请重新选择成员。');
        const res = await API.put(path, { status: 'revoked', confirm_revocation: true });
        if (res?.data?.data?.member?.status !== 'revoked') throw new Error('未能确认注销结果，请刷新成员列表。');
      } else {
        await API.delete(path);
      }
      const wasSelf = removeTarget.isSelf;
      setRemoveTarget(null);
      showSuccess(removeTarget.revoke ? '已注销该成员的团队资格' : wasSelf ? '已退出团队' : '已移除该成员');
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
    ? computeSubscribeCostMinor(
        subscribeModal.plan,
        subscribeModal.billingCycle,
        subscribeModal.extraSeats,
        currency,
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
    return Math.max(0, Math.min(100, maxSeats - currentLimit));
  }, [studioPlan, activeTeamDetail]);
  const seatExpansionCostFen = seatsModal
    ? estimateSeatExpansionMinor(
        studioPlan,
        activeTeamDetail?.membership?.billing_cycle || 'monthly',
        seatsModal.addSeats,
        activeTeamDetail?.membership?.current_period_end || 0,
        nowSeconds,
        currency,
      )
    : 0;

  const isEn = currency === 'USD' || isBeefTVGlobalHost();
  const showTeamActions = isDedicatedTeam && (loading || Boolean(loadError) || teams.length > 0);
  const pageClass = isDedicatedCloudSpace ? 'enterprise-cloud-page' : isDedicatedTeam ? 'enterprise-team-page' : '';
  const pageHeading = isDedicatedCloudSpace
    ? (isEn ? 'Cloud Space' : '云空间同步')
    : isDedicatedTeam
      ? (isEn ? 'Team' : '团队协作')
      : (isEn ? 'Membership & Team' : '会员与团队');

  const billingCycleSelector = (
    <div className='enterprise-membership-segmented' role='group' aria-label={isEn ? 'Billing cycle' : '计费周期'}>
      <button
        type='button'
        aria-pressed={billingCycle === 'monthly'}
        className={billingCycle === 'monthly' ? 'is-selected' : ''}
        onClick={() => setBillingCycle('monthly')}
      >
        {isEn ? 'Monthly' : '按月付'}
      </button>
      <button
        type='button'
        aria-pressed={billingCycle === 'yearly'}
        className={billingCycle === 'yearly' ? 'is-selected' : ''}
        onClick={() => setBillingCycle('yearly')}
      >
        {isEn ? 'Yearly' : '按年付'}
      </button>
    </div>
  );

  return (
    <main className={`global-console-page enterprise-membership-page ${pageClass}`}>
      <div className='global-console-shell'>
        <section className='global-workspace' aria-labelledby='membership-page-title'>
          <header className={`global-workspace-header${showTeamActions ? ' enterprise-team-header' : ''}`}>
            <div className='global-workspace-title'>
              <h1 id='membership-page-title'>{pageHeading}</h1>
            </div>
            <div className='enterprise-membership-header-actions'>
              {isDedicatedCloudSpace && !loadError && billingCycleSelector}
              {showTeamActions && (
                <button
                  type='button'
                  className='global-button secondary'
                  title={isEn ? 'Create team for free' : '免费创建团队'}
                  disabled={busy}
                  onClick={openCreateTeamModal}
                >
                  <Plus aria-hidden='true' />
                  {isEn ? 'Create Team' : '创建团队'}
                </button>
              )}
              {!isDedicatedCloudSpace && (!isDedicatedTeam || showTeamActions) && (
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
                  {isDedicatedTeam
                    ? (isEn ? 'Join Team' : '加入团队')
                    : (isEn ? 'Join with Invite Code' : '输入邀请码加入')}
                </button>
              )}
              <button
                type='button'
                className='global-button secondary enterprise-membership-refresh'
                aria-label={isEn ? 'Refresh' : '刷新'}
                disabled={loading || busy}
                onClick={refreshAll}
              >
                <RefreshCw aria-hidden='true' />
                <span>{isEn ? 'Refresh' : '刷新'}</span>
              </button>
            </div>
          </header>

          <div className='global-workspace-content'>
            {loading ? (
              <FeedbackState
                kind='loading'
                title={
                  isDedicatedCloudSpace
                    ? (isEn ? 'Loading cloud space…' : '正在读取云空间信息…')
                    : isDedicatedTeam
                      ? (isEn ? 'Loading team…' : '正在读取团队信息…')
                      : (isEn ? 'Loading membership & team…' : '正在读取会员与团队信息…')
                }
              />
            ) : loadError ? (
              <FeedbackState kind='error' title={loadError} onRetry={() => loadOverview()} />
            ) : (
              <>
                {inlineError && <FeedbackState kind='error' inline title={inlineError} />}

                {activeTab === 'plans' && (
                  <PersonalCloudSummary
                    membership={personalMembership}
                    usage={personalCloudSync}
                    busy={busy}
                    onPurgeTrash={() => handlePurgeTrash('')}
                  />
                )}

                {!isDedicatedTeam && !isDedicatedCloudSpace && (
                  <div className='enterprise-membership-tabs-bar'>
                    <div className='enterprise-membership-segmented' role='tablist' aria-label={isEn ? 'Membership & Team views' : '会员与团队视图'}>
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
                        {isEn ? 'Cloud Plans' : '云空间方案'}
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
                        {isEn ? 'Team & Credits' : '团队与余额调控'}
                        {teams.length > 0 && (
                          <span className='enterprise-membership-tab-badge'>{teams.length}</span>
                        )}
                      </button>
                    </div>
                    {activeTab === 'plans' && billingCycleSelector}
                  </div>
                )}

                {activeTab === 'plans' && (
                  <MembershipPlansTab
                    plans={plans}
                    billingCycle={billingCycle}
                    currency={currency}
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
                    key={effectiveTeamId}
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
                    studioPlan={studioPlan}
                    seatExpansionMaxAdd={seatExpansionMaxAdd}
                    busy={busy}
                    fmtQuota={fmtQuota}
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
                    onSaveMemberModels={saveMemberModels}
                    onChangeMemberStatus={changeMemberStatus}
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
        currency={currency}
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
        onClearMemberLimit={clearMemberLimit}
        onSubmitEditMember={submitEditMember}
        removeTarget={removeTarget}
        setRemoveTarget={setRemoveTarget}
        onConfirmRemoveMember={confirmRemoveMember}
      />
    </main>
  );
}
