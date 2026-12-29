export function formatBytes(bytes) {
  const n = Number(bytes || 0);
  if (!Number.isFinite(n) || n <= 0) return '0 B';
  const tb = 1024 ** 4;
  const gb = 1024 ** 3;
  const mb = 1024 ** 2;
  const kb = 1024;
  if (n >= tb) {
    const val = n / tb;
    return `${Number.isInteger(val) ? val : val.toFixed(1)} TB`;
  }
  if (n >= gb) {
    const val = n / gb;
    return `${Number.isInteger(val) ? val : val.toFixed(1)} GB`;
  }
  if (n >= mb) {
    const val = n / mb;
    return `${val >= 10 || Number.isInteger(val) ? Math.round(val) : val.toFixed(1)} MB`;
  }
  if (n >= kb) {
    return `${Math.round(n / kb)} KB`;
  }
  return `${Math.round(n)} B`;
}

export function percentUsed(used, limit) {
  const u = Number(used || 0);
  const l = Number(limit || 0);
  if (!Number.isFinite(u) || !Number.isFinite(l) || l <= 0 || u <= 0) return 0;
  return Math.min(100, Math.max(1, Math.round((u / l) * 100)));
}

export function formatMemberStorageSummary(member) {
  if (!member) return '—';
  const used = Number(member.storage_used_bytes || 0);
  const limit = Number(member.storage_limit_bytes || 0);
  if (limit > 0) {
    return `${formatBytes(used)} / ${formatBytes(limit)}`;
  }
  return used > 0 ? `${formatBytes(used)} · 共用池` : '共用团队池';
}

export function bytesToGBInput(bytes) {
  const n = Number(bytes || 0);
  if (!Number.isFinite(n) || n <= 0) return '';
  const gb = n / 1024 ** 3;
  return Number.isInteger(gb) ? String(gb) : gb.toFixed(2).replace(/\.?0+$/, '');
}

export function parseGBInputToBytes(raw, { allowZero = true, maxGB = 102400 } = {}) {
  const text = String(raw ?? '').trim();
  if (!text) return { bytes: 0, error: allowZero ? '' : '请输入容量（GB）。' };
  if (!/^\d+(\.\d{1,2})?$/.test(text)) {
    return { bytes: 0, error: '容量须为有效数字，最多保留 2 位小数。' };
  }
  const num = Number(text);
  if (!Number.isFinite(num) || num < 0) {
    return { bytes: 0, error: '容量不能为负数。' };
  }
  if (!allowZero && num <= 0) {
    return { bytes: 0, error: '容量必须大于 0 GB。' };
  }
  if (num > maxGB) {
    return { bytes: 0, error: `容量不能超过 ${maxGB} GB。` };
  }
  return { bytes: Math.round(num * 1024 ** 3), error: '' };
}

export function formatFenCNY(fen) {
  const value = Number(fen || 0);
  if (!Number.isFinite(value)) return '¥0';
  const yuan = value / 100;
  const isWhole = value % 100 === 0;
  return new Intl.NumberFormat('zh-CN', {
    style: 'currency',
    currency: 'CNY',
    minimumFractionDigits: isWhole ? 0 : 2,
    maximumFractionDigits: 2,
  }).format(yuan);
}

export function formatMinorCurrency(minor, currency = 'CNY') {
  const norm = String(currency || 'CNY').trim().toUpperCase();
  if (norm !== 'USD') {
    return formatFenCNY(minor);
  }
  const value = Number(minor || 0);
  if (!Number.isFinite(value)) return '$0';
  const dollars = value / 100;
  const isWhole = value % 100 === 0;
  return new Intl.NumberFormat('en-US', {
    style: 'currency',
    currency: 'USD',
    minimumFractionDigits: isWhole ? 0 : 2,
    maximumFractionDigits: 2,
  }).format(dollars);
}

export function computeSubscribeCostMinor(plan, billingCycle = 'monthly', extraSeats = 0, currency = 'CNY') {
  if (!plan) return 0;
  const isUSD = String(currency || 'CNY').trim().toUpperCase() === 'USD';
  const cycle = billingCycle === 'yearly' ? 'yearly' : 'monthly';
  const baseMinor = isUSD
    ? (cycle === 'yearly' ? Number(plan.yearly_price_usd_cents || 0) : Number(plan.monthly_price_usd_cents || 0))
    : (cycle === 'yearly' ? Number(plan.yearly_price_fen || 0) : Number(plan.monthly_price_fen || 0));
  if (plan.scope !== 'team') return baseMinor;
  const seats = Math.max(0, Math.floor(Number(extraSeats) || 0));
  const monthlySeatMinor = isUSD ? Number(plan.extra_seat_monthly_usd_cents || 0) : Number(plan.extra_seat_monthly_fen || 0);
  const rawYearlySeatMinor = isUSD ? Number(plan.extra_seat_yearly_usd_cents || 0) : Number(plan.extra_seat_yearly_fen || 0);
  const seatUnitMinor = cycle === 'yearly'
    ? (rawYearlySeatMinor > 0 ? rawYearlySeatMinor : monthlySeatMinor * 12)
    : monthlySeatMinor;
  return baseMinor + seats * seatUnitMinor;
}

export function computeSubscribeCostFen(plan, billingCycle = 'monthly', extraSeats = 0) {
  return computeSubscribeCostMinor(plan, billingCycle, extraSeats, 'CNY');
}

export function estimateSeatExpansionMinor(
  plan,
  billingCycle = 'monthly',
  addSeats = 1,
  periodEndUnix = 0,
  nowUnix = Math.floor(Date.now() / 1000),
  currency = 'CNY',
) {
  const isUSD = String(currency || 'CNY').trim().toUpperCase() === 'USD';
  const count = Math.max(0, Math.floor(Number(addSeats) || 0));
  if (!plan || count <= 0) return 0;
  const monthlySeatMinor = isUSD ? Number(plan.extra_seat_monthly_usd_cents || 0) : Number(plan.extra_seat_monthly_fen || 0);
  const rawYearlySeatMinor = isUSD ? Number(plan.extra_seat_yearly_usd_cents || 0) : Number(plan.extra_seat_yearly_fen || 0);
  const yearlySeatMinor = rawYearlySeatMinor > 0 ? rawYearlySeatMinor : monthlySeatMinor * 12;
  const remainingSec = Math.max(0, Number(periodEndUnix || 0) - Number(nowUnix || 0));
  let months = 1;
  if (remainingSec > 0) {
    months = Math.min(12, Math.max(1, Math.ceil(remainingSec / (30 * 86400))));
  }
  let perSeatMinor = monthlySeatMinor * months;
  if (billingCycle === 'yearly' && yearlySeatMinor > 0) {
    if (remainingSec >= 335 * 86400 || perSeatMinor > yearlySeatMinor) {
      perSeatMinor = yearlySeatMinor;
    }
  }
  return count * perSeatMinor;
}

export function estimateSeatExpansionFen(
  plan,
  billingCycle = 'monthly',
  addSeats = 1,
  periodEndUnix = 0,
  nowUnix = Math.floor(Date.now() / 1000),
) {
  return estimateSeatExpansionMinor(plan, billingCycle, addSeats, periodEndUnix, nowUnix, 'CNY');
}

export function validateCNYInput(raw, { allowZero = false, max = 1000000 } = {}) {
  const text = String(raw ?? '').trim();
  if (!text) return allowZero ? '' : '请输入金额（元）。';
  if (!/^\d+(\.\d{1,4})?$/.test(text)) {
    return '金额须为有效数字，最多保留 4 位小数。';
  }
  const num = Number(text);
  if (!Number.isFinite(num) || num < 0) return '金额不能为负数。';
  if (!allowZero && num <= 0) return '金额必须大于 0 元。';
  if (num > max) return '金额超出允许范围。';
  return '';
}

export function roleLabel(role) {
  switch (role) {
    case 'owner':
      return '所有者';
    case 'admin':
      return '管理员';
    case 'member':
      return '成员';
    default:
      return role || '成员';
  }
}

export function memberStatusLabel(status) {
  switch (status) {
    case 'active':
      return '正常';
    case 'frozen':
      return '停用';
    case 'revoked':
      return '已注销';
    case 'removed':
      return '已移除';
    default:
      return status || '未知';
  }
}

export function formatMemberLimitSummary(member, renderQuotaFn) {
  if (!member) return '—';
  switch (member.limit_mode) {
    case 'total':
      return `总上限 ${renderQuotaFn(member.spend_limit_quota || 0)}`;
    case 'monthly':
      return `每月 ${renderQuotaFn(member.spend_limit_quota || 0)}`;
    case 'unlimited':
    default:
      return '不限额';
  }
}

export function ledgerKindLabel(kind) {
  switch (kind) {
    case 'transfer_in':
      return '转入团队池';
    case 'transfer_out':
      return '退回个人余额';
    case 'seat_upgrade':
      return '增购席位';
    case 'admin_adjust':
      return '管理员调整';
    default:
      return kind || '余额变动';
  }
}

export function inviteStatusInfo(invite, nowSeconds = Math.floor(Date.now() / 1000)) {
  if (!invite) return { key: 'invalid', label: '无效' };
  if (invite.status === 'revoked') return { key: 'revoked', label: '已撤销' };
  if (invite.max_uses > 0 && invite.used_count >= invite.max_uses) {
    return { key: 'exhausted', label: '已用完' };
  }
  if (invite.expires_at > 0 && invite.expires_at <= nowSeconds) {
    return { key: 'expired', label: '已过期' };
  }
  if (invite.status === 'active') return { key: 'active', label: '有效' };
  return { key: 'expired', label: '已失效' };
}

export function canManageTeamMember(myRole, myUserId, target) {
  if (!target) return { canEdit: false, canRemove: false, canLeave: false };
  const isSelf = Number(myUserId) > 0 && Number(myUserId) === Number(target.user_id);
  if (target.role === 'owner') {
    return { canEdit: false, canRemove: false, canLeave: false };
  }
  if (isSelf) {
    return { canEdit: false, canRemove: false, canLeave: true };
  }
  if (myRole === 'owner') {
    return { canEdit: true, canRemove: true, canLeave: false };
  }
  if (myRole === 'admin' && target.role === 'member') {
    return { canEdit: true, canRemove: true, canLeave: false };
  }
  return { canEdit: false, canRemove: false, canLeave: false };
}

export function formatDateShort(unixSeconds) {
  const ts = Number(unixSeconds || 0);
  if (!Number.isFinite(ts) || ts <= 0) return '长期有效';
  return new Date(ts * 1000).toLocaleDateString('zh-CN', {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
  });
}

export function formatDateTimeShort(unixSeconds) {
  const ts = Number(unixSeconds || 0);
  if (!Number.isFinite(ts) || ts <= 0) return '—';
  return new Date(ts * 1000).toLocaleString('zh-CN', {
    hour12: false,
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
  });
}

export function makeClientRequestId(prefix = 'req') {
  const rand = Math.random().toString(36).slice(2, 10);
  return `${prefix}_${Date.now()}_${rand}`;
}
