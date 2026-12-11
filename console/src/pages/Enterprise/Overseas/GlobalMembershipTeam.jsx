import React, { useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react';
import { Link, useLocation } from 'react-router-dom';
import { Modal } from '@douyinfe/semi-ui';
import {
  ArrowDownLeft,
  ArrowUpRight,
  Check,
  Copy,
  KeyRound,
  Pencil,
  Plus,
  RefreshCw,
  Ticket,
  UserPlus,
  Users,
} from 'lucide-react';
import { UserContext } from '../../../context/User';
import { StatusContext } from '../../../context/Status';
import { API, getQuotaPerUnit } from './runtime';
import { showSuccess } from '../../../helpers/utils.jsx';
import FeedbackState from '../../../components/workspace/FeedbackState';
import RecordPagination from '../../../components/workspace/RecordPagination';
import { quotaUnitsToCNYInput } from './api-key-list.mjs';
import {
  canManageTeamMember,
  computeSubscribeCostFen,
  estimateSeatExpansionFen,
  formatBytes,
  formatDateShort,
  formatDateTimeShort,
  formatFenCNY,
  formatMemberLimitSummary,
  inviteStatusInfo,
  ledgerKindLabel,
  makeClientRequestId,
  memberStatusLabel,
  roleLabel,
  validateCNYInput,
} from './membership-team-helpers.mjs';
import './enterprise-membership.css';

const LEDGER_PAGE_SIZE = 10;

const LEDGER_PAGINATION_COPY = {
  pagination: '团队资金流水分页',
  previous: '上一页',
  next: '下一页',
  pageLabel: (total, page, pages) => `共 ${total} 条记录 · 第 ${page} / ${pages} 页`,
};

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

export default function GlobalMembershipTeam({ initialData } = {}) {
  const location = useLocation();
  const userContext = useContext(UserContext);
  const userState = Array.isArray(userContext) ? userContext[0] : userContext?.state;
  const currentUserId = Number(userState?.user?.id || 0);
  const statusContext = useContext(StatusContext);
  const statusState = Array.isArray(statusContext) ? statusContext[0] : statusContext?.state;

  const [overview, setOverview] = useState(() => initialData ?? null);
  const [loading, setLoading] = useState(() => initialData === undefined);
  const [loadError, setLoadError] = useState('');
  const [busy, setBusy] = useState(false);
  const [inlineError, setInlineError] = useState('');

  const queryTab = useMemo(() => {
    const param = new URLSearchParams(location.search).get('tab');
    return param === 'plans' || param === 'team' ? param : null;
  }, [location.search]);

  const [activeTab, setActiveTab] = useState(() => {
    if (queryTab) return queryTab;
    if (initialData?.teams?.length > 0) return 'team';
    return 'plans';
  });
  const tabPinnedRef = useRef(Boolean(queryTab));

  const [billingCycle, setBillingCycle] = useState('monthly');
  const [selectedTeamId, setSelectedTeamId] = useState(() => initialData?.teams?.[0]?.team?.id || '');
  const [teamDetail, setTeamDetail] = useState(null);
  const [teamLoading, setTeamLoading] = useState(false);
  const [teamError, setTeamError] = useState('');
  const [ledgerPage, setLedgerPage] = useState(1);
  const [ledgerData, setLedgerData] = useState({ items: [], total: 0 });
  const [ledgerLoading, setLedgerLoading] = useState(false);
  const [ledgerError, setLedgerError] = useState('');

  // Modals state
  const [subscribeModal, setSubscribeModal] = useState(null);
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

  const generationRef = useRef(0);
  const teamGenRef = useRef(0);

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
  const teams = overview?.teams || [];
  const walletQuota = Number(overview?.wallet_quota || 0);
  const billingMonth = overview?.billing_month || '';

  const ownedTeams = useMemo(
    () => teams.filter((t) => t?.my_role === 'owner'),
    [teams],
  );

  const selectedTeamSummary = useMemo(
    () => teams.find((t) => t?.team?.id === selectedTeamId) || teams[0] || null,
    [teams, selectedTeamId],
  );

  const effectiveTeamId = selectedTeamSummary?.team?.id || '';

  useEffect(() => {
    if (queryTab) {
      setActiveTab(queryTab);
      tabPinnedRef.current = true;
    }
  }, [queryTab]);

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
      const detail = res?.data?.data || null;
      setTeamDetail(detail);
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

  // Gate all detail rendering and manager actions on exact match with effectiveTeamId
  // so switching teams never flashes stale manager controls or fires cross-team requests.
  const activeTeamDetail =
    teamDetail?.team?.id === effectiveTeamId ? teamDetail : null;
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
    const defaultTeamId =
      plan.scope === 'team' ? (presetTeamId || ownedTeams[0]?.team?.id || '__new__') : '';
    const isExisting = plan.scope === 'team' && defaultTeamId !== '__new__' && !!defaultTeamId;
    setSubscribeModal({
      plan,
      billingCycle,
      teamMode: isExisting ? 'existing' : 'new',
      teamPublicId: isExisting ? defaultTeamId : '',
      teamName: '',
      extraSeats: isExisting ? findOwnedTeamExtraSeats(defaultTeamId) : 0,
      requestId: makeClientRequestId('sub'),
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
    setSeatsModal({
      addSeats: 1,
      requestId: makeClientRequestId('seat'),
    });
  };

  const openRenameModal = () => {
    setModalError('');
    setRenameModal({
      name: teamDetail?.team?.name || '',
    });
  };

  const openInviteModal = () => {
    setModalError('');
    setCreatedInvite(null);
    setInviteModal({
      role: 'member',
      limitMode: 'unlimited',
      spendLimitCNY: '',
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
    });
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

  const submitSubscribe = async (e) => {
    e.preventDefault();
    if (!subscribeModal) return;
    const { plan, billingCycle: cycle, teamMode, teamPublicId, teamName, extraSeats, requestId } =
      subscribeModal;
    if (plan.scope === 'team' && teamMode === 'new' && !teamName.trim()) {
      setModalError('请输入团队名称。');
      return;
    }
    await runModalAction(async () => {
      const payload = {
        plan_code: plan.code,
        billing_cycle: cycle,
        request_id: requestId,
      };
      if (plan.scope === 'team') {
        payload.extra_seats = Math.max(0, Number(extraSeats) || 0);
        if (teamMode === 'existing' && teamPublicId) {
          payload.team_public_id = teamPublicId;
        } else {
          payload.team_name = teamName.trim();
        }
      }
      const res = await API.post('/api/beeftv/membership/subscribe', payload);
      const createdTeamId = res?.data?.data?.team?.id || '';
      setSubscribeModal(null);
      showSuccess(plan.scope === 'team' ? 'Studio 团队版已开通并生效' : 'Pro 会员已开通并生效');
      await loadOverview({ silent: true });
      if (plan.scope === 'team' && createdTeamId) {
        tabPinnedRef.current = true;
        setActiveTab('team');
        setSelectedTeamId(createdTeamId);
        await loadTeamDetail(createdTeamId);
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
        transferModal.direction === 'to_team'
          ? '已转入团队共享余额池'
          : '已退回至个人账户余额',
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
    await runModalAction(async () => {
      await API.post(`/api/beeftv/teams/${encodeURIComponent(effectiveTeamId)}/seats`, {
        add_seats: count,
        request_id: seatsModal.requestId,
      });
      setSeatsModal(null);
      showSuccess(`已增购 ${count} 个团队席位`);
      await loadOverview({ silent: true });
      await loadTeamDetail(effectiveTeamId);
      await loadTeamLedger(effectiveTeamId, 1);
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
      await API.put(`/api/beeftv/teams/${encodeURIComponent(effectiveTeamId)}`, {
        name: nextName,
      });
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
      setCreatedInvite({
        code: data.invite_code || '',
        invite: data.invite || null,
      });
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
    await runModalAction(async () => {
      const payload = {
        status: memberModal.status,
        limit_mode: memberModal.limitMode,
      };
      if (isTeamOwner) {
        payload.role = memberModal.role;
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
      await loadTeamDetail(effectiveTeamId);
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

  const studioPlan = useMemo(
    () => plans.find((p) => p.code === 'studio') || null,
    [plans],
  );

  // Subscribe modal cost calculation
  const subscribeCostFen = subscribeModal
    ? computeSubscribeCostFen(
        subscribeModal.plan,
        subscribeModal.billingCycle,
        subscribeModal.extraSeats,
      )
    : 0;
  const subscribeCostQuota = Math.round((subscribeCostFen / 100) * quotaPerUnit);
  const subscribeBalanceShort = subscribeCostQuota > walletQuota;

  const nowSeconds = Math.floor(Date.now() / 1000);

  const selectedRenewTeam =
    subscribeModal?.plan?.scope === 'team' && subscribeModal.teamMode === 'existing'
      ? ownedTeams.find((t) => t?.team?.id === subscribeModal.teamPublicId) || null
      : null;
  const subscribeSeatsLocked = Boolean(
    selectedRenewTeam &&
      Number(selectedRenewTeam.membership?.current_period_end || 0) > nowSeconds,
  );

  // Seat expansion modal live price estimate (exact match with backend ComputeSeatExpansionPriceFen)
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
  const seatExpansionCostQuota = Math.round((seatExpansionCostFen / 100) * quotaPerUnit);
  const seatExpansionBalanceShort = seatExpansionCostQuota > walletQuota;

  return (
    <main className='global-console-page enterprise-membership-page'>
      <div className='global-console-shell'>
        <section className='global-workspace' aria-labelledby='membership-page-title'>
          <header className='global-workspace-header'>
            <div className='global-workspace-title'>
              <h1 id='membership-page-title'>会员与团队</h1>
              <p className='enterprise-membership-subtitle'>
                管理个人云同步会员，或通过团队共享余额池统一调配成员算力额度。
              </p>
            </div>
            <div className='enterprise-membership-header-actions'>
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
              <FeedbackState kind='loading' title='正在读取会员与团队信息…' />
            ) : loadError ? (
              <FeedbackState kind='error' title={loadError} onRetry={() => loadOverview()} />
            ) : (
              <>
                {inlineError && <FeedbackState kind='error' inline title={inlineError} />}

                {/* Top Summary Strip */}
                <div className='enterprise-membership-summary'>
                  <div className='enterprise-membership-metric'>
                    <span className='enterprise-membership-metric-label'>个人当前会员</span>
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
                    <div className='enterprise-membership-metric-meta'>
                      <span>
                        云空间 {formatBytes(personalMembership?.storage_limit_bytes)} ·{' '}
                        {personalMembership?.current_period_end
                          ? `${formatDateShort(personalMembership.current_period_end)} 到期`
                          : '基础版长期有效'}
                      </span>
                    </div>
                  </div>

                  <div className='enterprise-membership-metric'>
                    <span className='enterprise-membership-metric-label'>个人账户余额</span>
                    <div className='enterprise-membership-metric-value'>
                      <span>{fmtQuota(walletQuota)}</span>
                    </div>
                    <div className='enterprise-membership-metric-meta'>
                      <span>可用于购买会员、增购席位及转入团队池</span>
                      <Link className='enterprise-membership-inline-link' to='/console/topup'>
                        去充值
                      </Link>
                    </div>
                  </div>

                  <div className='enterprise-membership-metric'>
                    <span className='enterprise-membership-metric-label'>我的团队</span>
                    <div className='enterprise-membership-metric-value'>
                      <span>{teams.length > 0 ? `${teams.length} 个团队` : '暂未加入'}</span>
                    </div>
                    <div className='enterprise-membership-metric-meta'>
                      <span>
                        {teams.length > 0
                          ? `当前账期 ${billingMonth || '本月'}`
                          : '开通 Studio 或输入邀请码加入团队'}
                      </span>
                      <Link className='enterprise-membership-inline-link' to='/console/token'>
                        管理 API Key
                      </Link>
                    </div>
                  </div>
                </div>

                {/* Section Switcher */}
                <div className='enterprise-membership-tabs-bar'>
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
                      会员方案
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

                {/* Tab 1: Membership Plans */}
                {activeTab === 'plans' && (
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
                                <span className='enterprise-pill enterprise-pill--accent'>团队共享池</span>
                              )}
                            </div>

                            <div className='enterprise-plan-price'>
                              <strong>{isFree ? '¥0' : formatFenCNY(priceFen)}</strong>
                              {!isFree && <span>{cycleUnit}</span>}
                            </div>

                            {isStudio && seatFen > 0 && (
                              <p className='enterprise-plan-extra-seat'>
                                含 {plan.included_seats} 个席位，超出按 {formatFenCNY(seatFen)} / 人 {cycleUnit}
                              </p>
                            )}

                            <ul className='enterprise-plan-features'>
                              <li>
                                <Check aria-hidden='true' />
                                <span>{formatBytes(plan.storage_limit_bytes)} 云端存储空间</span>
                              </li>
                              <li>
                                <Check aria-hidden='true' />
                                <span>
                                  每月 {formatBytes(plan.monthly_download_bytes)} 云端下载流量
                                </span>
                              </li>
                              <li>
                                <Check aria-hidden='true' />
                                <span>历史版本保留 {plan.version_history_days} 天</span>
                              </li>
                              <li>
                                <Check aria-hidden='true' />
                                <span>
                                  {isStudio
                                    ? `含 ${plan.included_seats} 个团队席位（最高支持 ${plan.max_seats} 人）`
                                    : '个人创作空间使用'}
                                </span>
                              </li>
                              {isStudio && (
                                <li>
                                  <Check aria-hidden='true' />
                                  <span>团队共享余额池、成员总限额 / 每月 1 号重置、一键冻结</span>
                                </li>
                              )}
                            </ul>

                            <div className='enterprise-plan-action'>
                              {isFree ? (
                                <button
                                  type='button'
                                  className='global-button secondary'
                                  disabled
                                >
                                  {isCurrentPersonal ? '当前使用中' : '默认包含'}
                                </button>
                              ) : (
                                <button
                                  type='button'
                                  className={`global-button${isStudio ? '' : ' secondary'}`}
                                  disabled={busy}
                                  onClick={() => openSubscribe(plan)}
                                >
                                  {isStudio
                                    ? ownedTeams.length > 0
                                      ? '开通新团队或续费'
                                      : '开通 Studio 团队版'
                                    : isCurrentPersonal
                                      ? '续费 Pro 会员'
                                      : '开通 Pro 会员'}
                                </button>
                              )}
                            </div>
                          </article>
                        );
                      })}
                    </div>
                    <p className='enterprise-plans-footnote'>
                      说明：会员费用直接从个人账户余额扣除。AI 模型生成算力按实际用量独立计费，团队版可由管理员统一充值至共享余额池并按成员控制消费上限；团队请求绝不会扣减成员个人余额。
                    </p>
                  </section>
                )}

                {/* Tab 2: Team & Shared Pool Management */}
                {activeTab === 'team' && (
                  <section className='enterprise-team-stack' aria-label='团队与余额调控'>
                    {teams.length === 0 ? (
                      <div className='global-dashboard-panel enterprise-empty-team-card'>
                        <Users size={28} aria-hidden='true' />
                        <h3>还没有加入任何团队</h3>
                        <p>
                          开通 Studio 团队版即可创建团队共享算力池、邀请协作者并设置成员消费上限；或者输入管理员发来的邀请码直接加入现有团队。
                        </p>
                        <div className='enterprise-empty-team-actions'>
                          <button
                            type='button'
                            className='global-button'
                            onClick={() => {
                              if (studioPlan) {
                                openSubscribe(studioPlan);
                              } else {
                                tabPinnedRef.current = true;
                                setActiveTab('plans');
                              }
                            }}
                          >
                            开通 Studio 团队版
                          </button>
                          <button
                            type='button'
                            className='global-button secondary'
                            onClick={() => {
                              setModalError('');
                              setJoinCode('');
                              setJoinModalOpen(true);
                            }}
                          >
                            <Ticket aria-hidden='true' />
                            输入邀请码加入
                          </button>
                        </div>
                      </div>
                    ) : (
                      <>
                        {/* Team Switcher */}
                        {teams.length > 1 && (
                          <div className='enterprise-team-switcher'>
                            <div className='enterprise-team-chips' role='tablist' aria-label='选择团队'>
                              {teams.map((item) => {
                                const id = item.team?.id;
                                const active = id === effectiveTeamId;
                                return (
                                  <button
                                    key={id}
                                    type='button'
                                    role='tab'
                                    aria-selected={active}
                                    className={`enterprise-team-chip${active ? ' is-selected' : ''}`}
                                    onClick={() => setSelectedTeamId(id)}
                                  >
                                    <span>{item.team?.name}</span>
                                    <span className='enterprise-pill'>{roleLabel(item.my_role)}</span>
                                  </button>
                                );
                              })}
                            </div>
                          </div>
                        )}

                        {teamLoading || !activeTeamDetail ? (
                          teamError ? (
                            <FeedbackState
                              kind='error'
                              title={teamError}
                              onRetry={() => loadTeamDetail(effectiveTeamId)}
                            />
                          ) : (
                            <FeedbackState kind='loading' title='正在加载团队详情…' />
                          )
                        ) : teamError ? (
                          <FeedbackState
                            kind='error'
                            title={teamError}
                            onRetry={() => loadTeamDetail(effectiveTeamId)}
                          />
                        ) : activeTeamDetail ? (
                          isTeamManager ? (
                            /* Owner / Admin Full Team Control View */
                            <>
                              <div className='global-dashboard-panel enterprise-team-overview'>
                                <div className='enterprise-team-overview-head'>
                                  <div>
                                    <div className='enterprise-team-title-row'>
                                      <h2>{teamDetail.team?.name}</h2>
                                      <span className='enterprise-pill enterprise-pill--accent'>
                                        {roleLabel(teamDetail.my_role)}
                                      </span>
                                      <span
                                        className={`enterprise-pill ${
                                          teamDetail.team?.status === 'active'
                                            ? 'enterprise-pill--success'
                                            : 'enterprise-pill--danger'
                                        }`}
                                      >
                                        {teamDetail.team?.status === 'active' ? '正常' : '已停用'}
                                      </span>
                                      {isTeamOwner && (
                                        <button
                                          type='button'
                                          className='global-row-action'
                                          aria-label='修改团队名称'
                                          onClick={openRenameModal}
                                        >
                                          <Pencil aria-hidden='true' />
                                          改名
                                        </button>
                                      )}
                                    </div>
                                    <div className='enterprise-team-id-meta'>
                                      <span>团队 ID：<code>{teamDetail.team?.id}</code></span>
                                      <span>
                                        套餐：{teamDetail.membership?.plan_name || 'Studio 团队版'}
                                        {teamDetail.membership?.current_period_end
                                          ? `（${formatDateShort(teamDetail.membership.current_period_end)} 到期）`
                                          : ''}
                                      </span>
                                    </div>
                                  </div>

                                  <div className='enterprise-team-actions'>
                                    {isTeamOwner && (
                                      <>
                                        <button
                                          type='button'
                                          className='global-button'
                                          disabled={busy}
                                          onClick={() => openTransfer('to_team')}
                                        >
                                          <ArrowDownLeft aria-hidden='true' />
                                          转入团队池
                                        </button>
                                        <button
                                          type='button'
                                          className='global-button secondary'
                                          disabled={busy || Number(teamDetail.team?.quota || 0) <= 0}
                                          onClick={() => openTransfer('to_personal')}
                                        >
                                          <ArrowUpRight aria-hidden='true' />
                                          退回个人余额
                                        </button>
                                        <button
                                          type='button'
                                          className='global-button secondary'
                                          disabled={busy}
                                          onClick={openSeatsModal}
                                        >
                                          <Plus aria-hidden='true' />
                                          增购席位
                                        </button>
                                        {studioPlan && (
                                          <button
                                            type='button'
                                            className='global-button secondary'
                                            disabled={busy}
                                            onClick={() => openSubscribe(studioPlan, effectiveTeamId)}
                                          >
                                            续费套餐
                                          </button>
                                        )}
                                      </>
                                    )}
                                    <button
                                      type='button'
                                      className='global-button secondary'
                                      disabled={busy}
                                      onClick={openInviteModal}
                                    >
                                      <UserPlus aria-hidden='true' />
                                      生成邀请码
                                    </button>
                                  </div>
                                </div>

                                <div className='enterprise-team-metrics-grid'>
                                  <div className='enterprise-team-stat'>
                                    <span>团队共享余额</span>
                                    <strong>{fmtQuota(teamDetail.team?.quota)}</strong>
                                    <small>成员调用团队密钥时统一从此池扣费</small>
                                  </div>
                                  <div className='enterprise-team-stat'>
                                    <span>团队累计消耗</span>
                                    <strong>{fmtQuota(teamDetail.team?.used_quota)}</strong>
                                    <small>累计 {Number(teamDetail.team?.request_count || 0)} 次请求</small>
                                  </div>
                                  <div className='enterprise-team-stat'>
                                    <span>已用席位</span>
                                    <strong>
                                      {Number(teamDetail.team?.seat_used || 0)} /{' '}
                                      {Number(teamDetail.membership?.seat_limit || 0)}
                                    </strong>
                                    <small>
                                      云空间 {formatBytes(teamDetail.membership?.storage_limit_bytes)}
                                    </small>
                                  </div>
                                  <div className='enterprise-team-stat'>
                                    <span>本月账期</span>
                                    <strong>{teamDetail.billing_month || billingMonth || '—'}</strong>
                                    <small>按月限额于每月 1 日 00:00 自动重置</small>
                                  </div>
                                </div>
                              </div>

                              {/* Members Panel */}
                              <section className='global-dashboard-panel'>
                                <div className='global-dashboard-panel-head'>
                                  <h2>团队成员与额度分配</h2>
                                  <Link className='global-row-action' to='/console/token'>
                                    <KeyRound aria-hidden='true' />
                                    创建团队 API Key
                                  </Link>
                                </div>
                                <div className='enterprise-membership-panel-body'>
                                  <div className='enterprise-membership-table-wrap'>
                                    <table className='enterprise-membership-table'>
                                      <thead>
                                        <tr>
                                          <th scope='col'>成员</th>
                                          <th scope='col'>角色</th>
                                          <th scope='col'>状态</th>
                                          <th scope='col'>消费上限</th>
                                          <th scope='col'>本月已用</th>
                                          <th scope='col'>累计已用</th>
                                          <th scope='col'>操作</th>
                                        </tr>
                                      </thead>
                                      <tbody>
                                        {(teamDetail.members || []).map((member) => {
                                          const perms = canManageTeamMember(
                                            teamDetail.my_role,
                                            currentUserId || teamDetail.my_member?.user_id,
                                            member,
                                          );
                                          const displayName =
                                            member.display_name || member.username || `用户 #${member.user_id}`;
                                          const isSelf =
                                            Number(member.user_id) ===
                                            Number(teamDetail.my_member?.user_id || currentUserId);
                                          return (
                                            <tr key={member.user_id}>
                                              <td>
                                                <div className='enterprise-member-identity'>
                                                  <strong>
                                                    {displayName}
                                                    {isSelf ? '（我）' : ''}
                                                  </strong>
                                                  <span>{member.email || member.username}</span>
                                                </div>
                                              </td>
                                              <td>
                                                <span
                                                  className={`enterprise-pill${
                                                    member.role === 'owner'
                                                      ? ' enterprise-pill--accent'
                                                      : ''
                                                  }`}
                                                >
                                                  {roleLabel(member.role)}
                                                </span>
                                              </td>
                                              <td>
                                                <span
                                                  className={`enterprise-pill ${
                                                    member.status === 'active'
                                                      ? 'enterprise-pill--success'
                                                      : 'enterprise-pill--danger'
                                                  }`}
                                                >
                                                  {memberStatusLabel(member.status)}
                                                </span>
                                              </td>
                                              <td>{formatMemberLimitSummary(member, fmtQuota)}</td>
                                              <td>{fmtQuota(member.month_used_quota)}</td>
                                              <td>{fmtQuota(member.total_used_quota)}</td>
                                              <td>
                                                <div className='enterprise-table-actions'>
                                                  {perms.canEdit && (
                                                    <button
                                                      type='button'
                                                      className='global-row-action'
                                                      disabled={busy}
                                                      onClick={() => openEditMember(member)}
                                                    >
                                                      调整
                                                    </button>
                                                  )}
                                                  {perms.canRemove && (
                                                    <button
                                                      type='button'
                                                      className='global-row-action danger'
                                                      disabled={busy}
                                                      onClick={() => {
                                                        setModalError('');
                                                        setRemoveTarget({
                                                          user_id: member.user_id,
                                                          name: displayName,
                                                          isSelf: false,
                                                        });
                                                      }}
                                                    >
                                                      移除
                                                    </button>
                                                  )}
                                                  {perms.canLeave && (
                                                    <button
                                                      type='button'
                                                      className='global-row-action danger'
                                                      disabled={busy}
                                                      onClick={() => {
                                                        setModalError('');
                                                        setRemoveTarget({
                                                          user_id: member.user_id,
                                                          name: teamDetail.team?.name || '该团队',
                                                          isSelf: true,
                                                        });
                                                      }}
                                                    >
                                                      退出团队
                                                    </button>
                                                  )}
                                                  {!perms.canEdit && !perms.canRemove && !perms.canLeave && (
                                                    <span className='enterprise-membership-field-hint'>—</span>
                                                  )}
                                                </div>
                                              </td>
                                            </tr>
                                          );
                                        })}
                                      </tbody>
                                    </table>
                                  </div>
                                </div>
                              </section>

                              {/* Invites Panel */}
                              <section className='global-dashboard-panel'>
                                <div className='global-dashboard-panel-head'>
                                  <h2>成员邀请记录</h2>
                                  <button
                                    type='button'
                                    className='global-row-action'
                                    disabled={busy}
                                    onClick={openInviteModal}
                                  >
                                    <Plus aria-hidden='true' />
                                    新建邀请码
                                  </button>
                                </div>
                                <div className='enterprise-membership-panel-body'>
                                  {!(teamDetail.invites || []).length ? (
                                    <FeedbackState title='暂无邀请记录'>
                                      点击右上角「新建邀请码」生成后，发给成员即可加入团队。
                                    </FeedbackState>
                                  ) : (
                                    <div className='enterprise-membership-table-wrap'>
                                      <table className='enterprise-membership-table'>
                                        <thead>
                                          <tr>
                                            <th scope='col'>默认角色</th>
                                            <th scope='col'>预设消费上限</th>
                                            <th scope='col'>已使用</th>
                                            <th scope='col'>到期时间</th>
                                            <th scope='col'>备注</th>
                                            <th scope='col'>状态</th>
                                            <th scope='col'>操作</th>
                                          </tr>
                                        </thead>
                                        <tbody>
                                          {(teamDetail.invites || []).map((inv) => {
                                            const st = inviteStatusInfo(inv, nowSeconds);
                                            return (
                                              <tr key={inv.id}>
                                                <td>{roleLabel(inv.role)}</td>
                                                <td>
                                                  {formatMemberLimitSummary(
                                                    {
                                                      limit_mode: inv.limit_mode,
                                                      spend_limit_quota: inv.spend_limit_quota,
                                                    },
                                                    fmtQuota,
                                                  )}
                                                </td>
                                                <td>
                                                  {inv.used_count} / {inv.max_uses}
                                                </td>
                                                <td>{formatDateTimeShort(inv.expires_at)}</td>
                                                <td>{inv.note || '—'}</td>
                                                <td>
                                                  <span
                                                    className={`enterprise-pill ${
                                                      st.key === 'active'
                                                        ? 'enterprise-pill--success'
                                                        : st.key === 'revoked'
                                                          ? 'enterprise-pill--danger'
                                                          : ''
                                                    }`}
                                                  >
                                                    {st.label}
                                                  </span>
                                                </td>
                                                <td>
                                                  {st.key === 'active' ? (
                                                    <button
                                                      type='button'
                                                      className='global-row-action danger'
                                                      disabled={busy}
                                                      onClick={() => revokeInvite(inv.id)}
                                                    >
                                                      撤销
                                                    </button>
                                                  ) : (
                                                    <span className='enterprise-membership-field-hint'>—</span>
                                                  )}
                                                </td>
                                              </tr>
                                            );
                                          })}
                                        </tbody>
                                      </table>
                                    </div>
                                  )}
                                </div>
                              </section>

                              {/* Team Wallet Ledger Panel */}
                              <section className='global-dashboard-panel'>
                                <div className='global-dashboard-panel-head'>
                                  <h2>团队资金流水</h2>
                                </div>
                                <div className='enterprise-membership-panel-body'>
                                  {ledgerLoading && ledgerData.items.length === 0 ? (
                                    <FeedbackState kind='loading' title='正在读取资金流水…' />
                                  ) : ledgerError ? (
                                    <FeedbackState
                                      kind='error'
                                      title={ledgerError}
                                      onRetry={() => loadTeamLedger(effectiveTeamId, ledgerPage)}
                                    />
                                  ) : ledgerData.items.length === 0 ? (
                                    <FeedbackState title='暂无资金划转记录'>
                                      转入团队池、退回个人余额或增购席位的记录都会保存在这里。
                                    </FeedbackState>
                                  ) : (
                                    <>
                                      <div className='enterprise-membership-table-wrap'>
                                        <table className='enterprise-membership-table'>
                                          <thead>
                                            <tr>
                                              <th scope='col'>时间</th>
                                              <th scope='col'>类型</th>
                                              <th scope='col'>变动金额</th>
                                              <th scope='col'>团队池结余</th>
                                              <th scope='col'>备注</th>
                                            </tr>
                                          </thead>
                                          <tbody>
                                            {ledgerData.items.map((row) => {
                                              const delta = Number(row.delta_quota || 0);
                                              return (
                                                <tr key={row.id}>
                                                  <td>{formatDateTimeShort(row.created_at)}</td>
                                                  <td>{ledgerKindLabel(row.entry_type)}</td>
                                                  <td>
                                                    <span
                                                      className={`enterprise-ledger-amount ${
                                                        delta > 0
                                                          ? 'is-positive'
                                                          : delta < 0
                                                            ? 'is-negative'
                                                            : ''
                                                      }`}
                                                    >
                                                      {delta > 0 ? '+' : ''}
                                                      {delta === 0 ? '—' : fmtQuota(delta)}
                                                    </span>
                                                  </td>
                                                  <td>{fmtQuota(row.balance_after)}</td>
                                                  <td>{row.note || '—'}</td>
                                                </tr>
                                              );
                                            })}
                                          </tbody>
                                        </table>
                                      </div>
                                      <RecordPagination
                                        total={ledgerData.total}
                                        page={ledgerPage}
                                        pageSize={LEDGER_PAGE_SIZE}
                                        loading={ledgerLoading}
                                        onPageChange={(nextPage) => setLedgerPage(nextPage)}
                                        copy={LEDGER_PAGINATION_COPY}
                                      />
                                    </>
                                  )}
                                </div>
                              </section>
                            </>
                          ) : (
                            /* Regular Member Scoped View (Zero Team Cash / Other Members Exposure) */
                            <div className='global-dashboard-panel enterprise-member-self-card'>
                              <div className='enterprise-team-overview-head'>
                                <div>
                                  <div className='enterprise-team-title-row'>
                                    <h2>{teamDetail.team?.name}</h2>
                                    <span className='enterprise-pill'>成员</span>
                                    <span
                                      className={`enterprise-pill ${
                                        teamDetail.my_member?.status === 'active'
                                          ? 'enterprise-pill--success'
                                          : 'enterprise-pill--danger'
                                      }`}
                                    >
                                      {memberStatusLabel(teamDetail.my_member?.status)}
                                    </span>
                                  </div>
                                  <div className='enterprise-team-id-meta'>
                                    <span>团队 ID：<code>{teamDetail.team?.id}</code></span>
                                    <span>
                                      算力池状态：
                                      {teamDetail.team?.pool_has_balance
                                        ? '余额充足'
                                        : '余额不足，请联系团队管理员充值'}
                                    </span>
                                  </div>
                                </div>
                                <div className='enterprise-team-actions'>
                                  <Link className='global-button secondary' to='/console/token'>
                                    <KeyRound aria-hidden='true' />
                                    创建团队 API Key
                                  </Link>
                                  <button
                                    type='button'
                                    className='global-button secondary'
                                    disabled={busy}
                                    onClick={() => {
                                      setModalError('');
                                      setRemoveTarget({
                                        user_id: teamDetail.my_member?.user_id || currentUserId,
                                        name: teamDetail.team?.name || '该团队',
                                        isSelf: true,
                                      });
                                    }}
                                  >
                                    退出团队
                                  </button>
                                </div>
                              </div>

                              <div className='enterprise-team-metrics-grid'>
                                <div className='enterprise-team-stat'>
                                  <span>我的消费上限</span>
                                  <strong>{formatMemberLimitSummary(teamDetail.my_member, fmtQuota)}</strong>
                                  <small>
                                    {teamDetail.my_member?.limit_mode === 'monthly'
                                      ? '每月 1 日 00:00 自动重置'
                                      : '由团队管理员设定'}
                                  </small>
                                </div>
                                <div className='enterprise-team-stat'>
                                  <span>我的剩余可用额度</span>
                                  <strong>
                                    {teamDetail.my_member?.has_limit
                                      ? fmtQuota(teamDetail.my_member?.remaining_limit_quota)
                                      : '不限额'}
                                  </strong>
                                  <small>当前账期 {teamDetail.my_member?.usage_month || billingMonth}</small>
                                </div>
                                <div className='enterprise-team-stat'>
                                  <span>本月已用</span>
                                  <strong>{fmtQuota(teamDetail.my_member?.month_used_quota)}</strong>
                                  <small>仅统计归属本团队的消耗</small>
                                </div>
                                <div className='enterprise-team-stat'>
                                  <span>累计已用</span>
                                  <strong>{fmtQuota(teamDetail.my_member?.total_used_quota)}</strong>
                                  <small>累计 {Number(teamDetail.my_member?.request_count || 0)} 次请求</small>
                                </div>
                              </div>

                              <div className='enterprise-member-self-note'>
                                提示：前往「API Key」创建绑定本团队的密钥后，所有调用均从团队共享余额池扣费，绝不会动用你的个人账户余额。若额度受限或账号被冻结，请联系团队管理员调整。
                              </div>
                            </div>
                          )
                        ) : null}
                      </>
                    )}
                  </section>
                )}
              </>
            )}
          </div>
        </section>
      </div>

      {/* Modal 1: Subscribe / Renew Membership */}
      <Modal
        centered
        title={
          subscribeModal?.plan?.scope === 'team'
            ? '开通 / 续费 Studio 团队版'
            : `开通 / 续费 ${subscribeModal?.plan?.name || '会员'}`
        }
        visible={!!subscribeModal}
        onCancel={() => !busy && setSubscribeModal(null)}
        footer={null}
        width={480}
        style={{ maxWidth: 'calc(100vw - 32px)' }}
      >
        {subscribeModal && (
          <form className='enterprise-membership-form' onSubmit={submitSubscribe}>
            <div className='enterprise-membership-field'>
              <span className='enterprise-membership-field-label'>计费周期</span>
              <div className='enterprise-membership-segmented' role='group' aria-label='选择计费周期'>
                <button
                  type='button'
                  className={subscribeModal.billingCycle === 'monthly' ? 'is-selected' : ''}
                  disabled={busy}
                  onClick={() =>
                    setSubscribeModal((prev) => ({ ...prev, billingCycle: 'monthly' }))
                  }
                >
                  按月付（{formatFenCNY(subscribeModal.plan.monthly_price_fen)}/月）
                </button>
                <button
                  type='button'
                  className={subscribeModal.billingCycle === 'yearly' ? 'is-selected' : ''}
                  disabled={busy}
                  onClick={() =>
                    setSubscribeModal((prev) => ({ ...prev, billingCycle: 'yearly' }))
                  }
                >
                  按年付（{formatFenCNY(subscribeModal.plan.yearly_price_fen)}/年）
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
                      {ownedTeams.map((t) => (
                        <option key={t.team.id} value={t.team.id}>
                          续费已有团队：{t.team.name}
                        </option>
                      ))}
                      <option value='__new__'>创建新团队</option>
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

            <div className='enterprise-membership-price-box'>
              <div className='enterprise-membership-price-row'>
                <span>当前个人余额</span>
                <span>{fmtQuota(walletQuota)}</span>
              </div>
              <div className='enterprise-membership-price-row is-total'>
                <span>本次从余额扣除</span>
                <span>{formatFenCNY(subscribeCostFen)}</span>
              </div>
            </div>

            {subscribeBalanceShort && (
              <p className='enterprise-membership-field-error' role='alert'>
                当前个人余额不足，请先{' '}
                <Link className='enterprise-membership-inline-link' to='/console/topup'>
                  前往充值
                </Link>{' '}
                后再开通。
              </p>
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
                onClick={() => setSubscribeModal(null)}
              >
                取消
              </button>
              <button
                type='submit'
                className='global-button'
                disabled={busy || subscribeBalanceShort}
              >
                {busy ? '正在开通…' : `确认支付 ${formatFenCNY(subscribeCostFen)}`}
              </button>
            </div>
          </form>
        )}
      </Modal>

      {/* Modal 2: Join Team via Invite Code */}
      <Modal
        centered
        title='加入团队'
        visible={joinModalOpen}
        onCancel={() => !busy && setJoinModalOpen(false)}
        footer={null}
        width={440}
        style={{ maxWidth: 'calc(100vw - 32px)' }}
      >
        <form className='enterprise-membership-form' onSubmit={submitJoinTeam}>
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
              加入团队后，可创建团队专属 API Key，使用团队共享算力池。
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

      {/* Modal 3: Wallet Transfer (Owner Only) */}
      <Modal
        centered
        title={transferModal?.direction === 'to_team' ? '转入团队共享余额池' : '退回至个人账户余额'}
        visible={!!transferModal}
        onCancel={() => !busy && setTransferModal(null)}
        footer={null}
        width={440}
        style={{ maxWidth: 'calc(100vw - 32px)' }}
      >
        {transferModal && (
          <form className='enterprise-membership-form' onSubmit={submitTransfer}>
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

      {/* Modal 4: Add Seats (Owner Only) */}
      <Modal
        centered
        title='增购团队席位'
        visible={!!seatsModal}
        onCancel={() => !busy && setSeatsModal(null)}
        footer={null}
        width={440}
        style={{ maxWidth: 'calc(100vw - 32px)' }}
      >
        {seatsModal && (
          <form className='enterprise-membership-form' onSubmit={submitAddSeats}>
            <div className='enterprise-membership-field'>
              <label htmlFor='team-add-seats'>新增席位数量</label>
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
                按当前套餐剩余周期计费（每 30 天为一个月，年付套餐不超过单席位年付价格）。
              </p>
            </div>
            <div className='enterprise-membership-price-box'>
              <div className='enterprise-membership-price-row'>
                <span>当前个人余额</span>
                <span>{fmtQuota(walletQuota)}</span>
              </div>
              <div className='enterprise-membership-price-row is-total'>
                <span>预计从余额扣除</span>
                <span>{formatFenCNY(seatExpansionCostFen)}</span>
              </div>
            </div>
            {seatExpansionBalanceShort && (
              <p className='enterprise-membership-field-error' role='alert'>
                当前个人余额不足，请先{' '}
                <Link className='enterprise-membership-inline-link' to='/console/topup'>
                  前往充值
                </Link>{' '}
                后再增购席位。
              </p>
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
                onClick={() => setSeatsModal(null)}
              >
                取消
              </button>
              <button
                type='submit'
                className='global-button'
                disabled={busy || seatExpansionBalanceShort}
              >
                {busy ? '正在增购…' : `确认增购 ${seatsModal.addSeats} 个席位`}
              </button>
            </div>
          </form>
        )}
      </Modal>

      {/* Modal 5: Rename Team (Owner Only) */}
      <Modal
        centered
        title='修改团队名称'
        visible={!!renameModal}
        onCancel={() => !busy && setRenameModal(null)}
        footer={null}
        width={420}
        style={{ maxWidth: 'calc(100vw - 32px)' }}
      >
        {renameModal && (
          <form className='enterprise-membership-form' onSubmit={submitRenameTeam}>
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
        title={createdInvite ? '邀请码已生成' : '生成团队邀请码'}
        visible={!!inviteModal}
        onCancel={() => {
          if (busy) return;
          setInviteModal(null);
          setCreatedInvite(null);
        }}
        footer={null}
        width={460}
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
          <form className='enterprise-membership-form' onSubmit={submitCreateInvite}>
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
                  <option value='member'>成员（仅使用团队算力池）</option>
                  <option value='admin'>管理员（可管理普通成员与邀请）</option>
                </select>
              </div>
            )}
            <div className='enterprise-membership-field'>
              <label htmlFor='invite-limit-mode'>成员预设消费上限</label>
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
                <label htmlFor='invite-limit-cny'>上限金额（人民币）</label>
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
              <label htmlFor='invite-max-uses'>最多可使用人数（1–50）</label>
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

      {/* Modal 7: Edit Member (Role / Freeze / Limit) */}
      <Modal
        centered
        title={`调整成员：${memberModal?.member?.display_name || memberModal?.member?.username || ''}`}
        visible={!!memberModal}
        onCancel={() => !busy && setMemberModal(null)}
        footer={null}
        width={460}
        style={{ maxWidth: 'calc(100vw - 32px)' }}
      >
        {memberModal && (
          <form className='enterprise-membership-form' onSubmit={submitEditMember}>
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
            <div className='enterprise-membership-field'>
              <label htmlFor='member-edit-status'>状态</label>
              <select
                id='member-edit-status'
                value={memberModal.status}
                disabled={busy}
                onChange={(e) =>
                  setMemberModal((prev) => ({ ...prev, status: e.target.value }))
                }
              >
                <option value='active'>正常（允许使用团队算力池）</option>
                <option value='frozen'>冻结（立即暂停团队扣费）</option>
              </select>
            </div>
            <div className='enterprise-membership-field'>
              <label htmlFor='member-edit-limit-mode'>消费上限模式</label>
              <select
                id='member-edit-limit-mode'
                value={memberModal.limitMode}
                disabled={busy}
                onChange={(e) => {
                  setMemberModal((prev) => ({ ...prev, limitMode: e.target.value }));
                  setModalError('');
                }}
              >
                <option value='unlimited'>不限额（直接使用团队共享池）</option>
                <option value='monthly'>按月限额（每月 1 日自动重置）</option>
                <option value='total'>累计总上限</option>
              </select>
            </div>
            {memberModal.limitMode !== 'unlimited' && (
              <div className='enterprise-membership-field'>
                <label htmlFor='member-edit-limit-cny'>上限金额（人民币）</label>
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
                <p className='enterprise-membership-field-hint'>
                  当前已用：本月 {fmtQuota(memberModal.member?.month_used_quota)} · 累计{' '}
                  {fmtQuota(memberModal.member?.total_used_quota)}
                </p>
              </div>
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
        title={removeTarget?.isSelf ? '确认退出团队' : '确认移除成员'}
        visible={!!removeTarget}
        onCancel={() => !busy && setRemoveTarget(null)}
        footer={null}
        width={420}
        style={{ maxWidth: 'calc(100vw - 32px)' }}
      >
        {removeTarget && (
          <div className='enterprise-membership-form'>
            <p>
              {removeTarget.isSelf
                ? `退出「${removeTarget.name}」后，你绑定该团队的 API Key 将立即无法继续使用团队余额。`
                : `移除「${removeTarget.name}」后，该成员将立即失去团队算力池使用权限，并释放 1 个团队席位。`}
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
                disabled={busy}
                onClick={() => setRemoveTarget(null)}
              >
                取消
              </button>
              <button
                type='button'
                className='global-button danger'
                disabled={busy}
                onClick={confirmRemoveMember}
              >
                {busy ? '处理中…' : removeTarget.isSelf ? '确认退出' : '确认移除'}
              </button>
            </div>
          </div>
        )}
      </Modal>
    </main>
  );
}
