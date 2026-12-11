// The API is paginated; the management view presents one complete list.
export async function loadAllApiKeys(getPage, isCurrent = () => true) {
  const items = [];
  const ids = new Set();
  let expectedTotal;
  for (let page = 1; ; page++) {
    if (!isCurrent()) return null;
    const response = await getPage(`/api/token/?p=${page}&page_size=100`);
    if (!isCurrent()) return null;
    const data = response?.data?.data;
    if (!Array.isArray(data?.items) || !Number.isSafeInteger(data.total) || data.total < 0) {
      throw new Error('密钥列表格式异常，请重试。');
    }
    if (expectedTotal === undefined) expectedTotal = data.total;
    if (data.total !== expectedTotal) throw new Error('密钥列表发生变化，请刷新重试。');
    for (const item of data.items) {
      if (!item.id || ids.has(item.id)) throw new Error('密钥列表发生变化，请刷新重试。');
      ids.add(item.id);
      items.push(item);
    }
    if (items.length > expectedTotal) throw new Error('密钥列表格式异常，请重试。');
    if (items.length === expectedTotal) return items;
    if (!data.items.length) throw new Error('密钥列表读取不完整，请重试。');
  }
}

export const DEFAULT_QUOTA_PER_UNIT = 500000;
export const MAX_API_KEY_QUOTA_CNY = 1_000_000_000;

export function validateApiKeyName(value) {
  const name = String(value ?? '').trim();
  if (!name) return '请输入名称。';
  return new TextEncoder().encode(name).length > 50 ? '名称过长，请缩短后重试。' : '';
}

const IPV4_SEGMENT = '(?:25[0-5]|2[0-4]\\d|1\\d\\d|[1-9]?\\d)';
const IPV4_REGEX = new RegExp(`^${IPV4_SEGMENT}(?:\\.${IPV4_SEGMENT}){3}$`);

function isValidIPv4(value) {
  return IPV4_REGEX.test(value);
}

function isValidIPv6(value) {
  if (!value || !value.includes(':') || value.includes('%') || value.includes('/')) return false;
  try {
    const parsed = new URL(`http://[${value}]/`);
    return parsed.hostname.startsWith('[') && parsed.hostname.endsWith(']');
  } catch {
    return false;
  }
}

export function isValidIpOrCidr(entry) {
  const text = String(entry ?? '').trim();
  if (!text || /\s/.test(text)) return false;
  if (text.includes('/')) {
    const parts = text.split('/');
    if (parts.length !== 2 || !/^\d+$/.test(parts[1])) return false;
    const [addr, prefixText] = parts;
    if (prefixText.length > 1 && prefixText.startsWith('0')) return false;
    const prefix = Number(prefixText);
    if (isValidIPv4(addr)) return prefix >= 0 && prefix <= 32;
    if (isValidIPv6(addr)) return prefix >= 0 && prefix <= 128;
    return false;
  }
  return isValidIPv4(text) || isValidIPv6(text);
}

export function parseApiKeyAllowIps(raw) {
  if (typeof raw !== 'string' || !raw.trim()) return [];
  const seen = new Set();
  const entries = [];
  for (const part of raw.split(/[\r\n,，]+/)) {
    const trimmed = part.trim();
    if (trimmed && !seen.has(trimmed)) {
      seen.add(trimmed);
      entries.push(trimmed);
    }
  }
  return entries;
}

export function resolveRawApiKeyAllowIps(item) {
  for (const candidate of [item?.allow_ips, item?.subnet]) {
    if (typeof candidate === 'string' && candidate.trim()) return candidate;
  }
  return '';
}

export function getApiKeyAllowIps(item) {
  return parseApiKeyAllowIps(resolveRawApiKeyAllowIps(item));
}

export function normalizeApiKeyAllowIps(raw) {
  return parseApiKeyAllowIps(raw).join('\n');
}

export function validateApiKeyAllowIps(raw) {
  const entries = parseApiKeyAllowIps(raw);
  if (!entries.length) return '';
  if (entries.length > 100) return 'IP 白名单最多支持 100 条规则。';
  const invalid = entries.find(entry => !isValidIpOrCidr(entry));
  if (invalid) {
    return `IP 或网段格式不正确：${invalid}（示例：203.0.113.5 或 10.0.0.0/24）。`;
  }
  return '';
}

export function quotaUnitsToCNYInput(remainQuota, quotaPerUnit = DEFAULT_QUOTA_PER_UNIT) {
  const unit = Number(quotaPerUnit) > 0 ? Number(quotaPerUnit) : DEFAULT_QUOTA_PER_UNIT;
  const quota = Number(remainQuota ?? 0);
  if (!Number.isFinite(quota) || quota === 0) return '0';
  const amount = Math.round((quota / unit) * 10000) / 10000;
  if (Object.is(amount, -0)) return '0';
  return String(amount);
}

export function cnyToQuotaUnits(raw, quotaPerUnit = DEFAULT_QUOTA_PER_UNIT) {
  const unit = Number(quotaPerUnit) > 0 ? Number(quotaPerUnit) : DEFAULT_QUOTA_PER_UNIT;
  return Math.round(Number(String(raw ?? '').trim()) * unit);
}

export function validateApiKeyQuotaCNY(raw, unlimitedQuota = true) {
  if (unlimitedQuota) return '';
  const text = String(raw ?? '').trim();
  if (!text) return '请输入额度金额（元）。';
  if (!/^\d+(\.\d{1,4})?$/.test(text)) return '额度须为正数，最多保留 4 位小数。';
  const amount = Number(text);
  if (!Number.isFinite(amount) || amount <= 0) return '额度金额须大于 0 元。';
  if (amount > MAX_API_KEY_QUOTA_CNY) return '额度金额超出允许范围。';
  return '';
}

export function formatLocalDateTimeInput(epochSeconds) {
  const date = new Date(Number(epochSeconds) * 1000);
  if (Number.isNaN(date.getTime())) return '';
  const pad = value => String(value).padStart(2, '0');
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

export function applyExpiryPreset(preset, nowSeconds = Math.floor(Date.now() / 1000), currentCustom = '') {
  if (preset === 'never') {
    return { expiryMode: 'never', customExpiry: '' };
  }
  const presetDays = { '7d': 7, '30d': 30, '90d': 90 }[preset];
  if (presetDays) {
    return {
      expiryMode: preset,
      customExpiry: formatLocalDateTimeInput(nowSeconds + presetDays * 86400),
    };
  }
  return {
    expiryMode: 'custom',
    customExpiry: currentCustom || formatLocalDateTimeInput(nowSeconds + 30 * 86400),
  };
}

export function resolveApiKeyExpiredTime({
  expiryMode = 'never',
  customExpiry = '',
  nowSeconds = Math.floor(Date.now() / 1000),
  existingExpiredTime = null,
  initialCustomExpiry = '',
} = {}) {
  if (expiryMode === 'never') return { expiredTime: -1, error: '' };
  const text = String(customExpiry ?? '').trim();
  // Allow editing non-expiry metadata (name, IP allowlist, quota) on an
  // already-expired key without forcing the user to alter its expiration time.
  const existingSeconds = Number(existingExpiredTime);
  if (
    Number.isFinite(existingSeconds) &&
    existingSeconds > 0 &&
    text !== '' &&
    text === String(initialCustomExpiry ?? '').trim()
  ) {
    return { expiredTime: existingSeconds, error: '' };
  }
  if (!text) return { expiredTime: null, error: '请选择到期时间。' };
  const parsedMs = new Date(text).getTime();
  if (!Number.isFinite(parsedMs)) return { expiredTime: null, error: '到期时间格式不正确。' };
  const expiredTime = Math.floor(parsedMs / 1000);
  if (expiredTime <= nowSeconds) return { expiredTime: null, error: '到期时间须晚于当前时间。' };
  return { expiredTime, error: '' };
}

export function createInitialApiKeyForm(item = null, quotaPerUnit = DEFAULT_QUOTA_PER_UNIT) {
  if (!item) {
    return {
      name: '',
      unlimitedQuota: true,
      quotaCNY: '',
      initialUnlimitedQuota: true,
      initialQuotaCNY: '',
      expiryMode: 'never',
      customExpiry: '',
      initialCustomExpiry: '',
      allowIps: '',
      teamPublicId: '',
    };
  }
  const unlimitedQuota = item.unlimited_quota !== false;
  const quotaCNY = unlimitedQuota ? '' : quotaUnitsToCNYInput(item.remain_quota, quotaPerUnit);
  const expiredSeconds = Number(item.expired_time ?? -1);
  const hasExpiry = Number.isFinite(expiredSeconds) && expiredSeconds !== -1 && expiredSeconds > 0;
  const formattedExpiry = hasExpiry ? formatLocalDateTimeInput(expiredSeconds) : '';
  return {
    name: item.name || '',
    unlimitedQuota,
    quotaCNY,
    initialUnlimitedQuota: unlimitedQuota,
    initialQuotaCNY: quotaCNY,
    expiryMode: hasExpiry ? 'custom' : 'never',
    customExpiry: formattedExpiry,
    initialCustomExpiry: formattedExpiry,
    allowIps: getApiKeyAllowIps(item).join('\n'),
    teamPublicId: item.team_public_id || '',
  };
}

export function hasApiKeyQuotaChanged(
  form,
  existing = null,
  quotaPerUnit = DEFAULT_QUOTA_PER_UNIT,
) {
  if (!existing?.id) return true;
  const initialUnlimited =
    typeof form?.initialUnlimitedQuota === 'boolean'
      ? form.initialUnlimitedQuota
      : existing.unlimited_quota !== false;
  const initialQuotaCNY =
    typeof form?.initialQuotaCNY === 'string'
      ? form.initialQuotaCNY
      : initialUnlimited
        ? ''
        : quotaUnitsToCNYInput(existing.remain_quota, quotaPerUnit);
  const nextUnlimited = Boolean(form?.unlimitedQuota);
  if (nextUnlimited !== initialUnlimited) return true;
  if (!nextUnlimited && String(form?.quotaCNY ?? '').trim() !== initialQuotaCNY) return true;
  return false;
}

export function buildApiKeyPayload(
  form,
  {
    quotaPerUnit = DEFAULT_QUOTA_PER_UNIT,
    existing = null,
    nowSeconds = Math.floor(Date.now() / 1000),
  } = {},
) {
  const isEdit = Boolean(existing?.id);
  const quotaChanged = hasApiKeyQuotaChanged(form, existing, quotaPerUnit);
  const nameError = validateApiKeyName(form?.name);
  const quotaError =
    !isEdit || quotaChanged
      ? validateApiKeyQuotaCNY(form?.quotaCNY, Boolean(form?.unlimitedQuota))
      : '';
  const existingExpiredTime = isEdit ? Number(existing?.expired_time ?? -1) : null;
  const initialCustomExpiry =
    typeof form?.initialCustomExpiry === 'string'
      ? form.initialCustomExpiry
      : isEdit && Number.isFinite(existingExpiredTime) && existingExpiredTime > 0
        ? formatLocalDateTimeInput(existingExpiredTime)
        : '';
  const { expiredTime, error: expiryError } = resolveApiKeyExpiredTime({
    expiryMode: form?.expiryMode,
    customExpiry: form?.customExpiry,
    nowSeconds,
    existingExpiredTime,
    initialCustomExpiry,
  });
  const allowIpsError = validateApiKeyAllowIps(form?.allowIps);
  const errors = {
    name: nameError,
    quota: quotaError,
    expiry: expiryError,
    allowIps: allowIpsError,
  };
  const firstError = nameError || quotaError || expiryError || allowIpsError || '';
  if (firstError) {
    return { payload: null, errors, firstError };
  }
  const unlimitedQuota = Boolean(form?.unlimitedQuota);
  const quotaFields = !isEdit
    ? {
        unlimited_quota: unlimitedQuota,
        remain_quota: unlimitedQuota ? 0 : cnyToQuotaUnits(form.quotaCNY, quotaPerUnit),
      }
    : !quotaChanged
      ? {
          unlimited_quota: existing.unlimited_quota !== false,
          remain_quota: Number(existing.remain_quota ?? 0),
          update_remain_quota: false,
        }
      : {
          unlimited_quota: unlimitedQuota,
          remain_quota: unlimitedQuota ? 0 : cnyToQuotaUnits(form.quotaCNY, quotaPerUnit),
          update_remain_quota: true,
          ...(!unlimitedQuota &&
          existing.unlimited_quota === false &&
          Number.isSafeInteger(Number(existing.remain_quota))
            ? { expected_remain_quota: Number(existing.remain_quota) }
            : {}),
        };
  const teamPublicId = !isEdit ? String(form?.teamPublicId ?? '').trim() : '';
  const payload = {
    ...(isEdit ? { id: existing.id } : {}),
    name: String(form.name).trim(),
    expired_time: expiredTime,
    ...quotaFields,
    allow_ips: normalizeApiKeyAllowIps(form?.allowIps),
    model_limits_enabled: Boolean(existing?.model_limits_enabled),
    model_limits: existing?.model_limits || '',
    group: existing?.group || '',
    cross_group_retry: Boolean(existing?.cross_group_retry),
    ...(teamPublicId ? { team_public_id: teamPublicId } : {}),
  };
  return { payload, errors, firstError: '' };
}

export function effectiveApiKeyStatus(item, nowSeconds = Math.floor(Date.now() / 1000)) {
  const status = Number(item?.status) || 0;
  if (status !== 1) return status;
  const expiredTime = Number(item?.expired_time ?? -1);
  if (expiredTime !== -1 && expiredTime <= nowSeconds) return 3;
  if (item?.unlimited_quota === false && Number(item?.remain_quota ?? 0) <= 0) return 4;
  return status;
}

export function canToggleApiKeyStatus(item, nowSeconds = Math.floor(Date.now() / 1000)) {
  if (item?.managed) return false;
  const effective = effectiveApiKeyStatus(item, nowSeconds);
  if (effective === 1) return true;
  if (effective !== 2) return false;
  if (typeof item?.can_enable === 'boolean') return item.can_enable;
  const expiredTime = Number(item?.expired_time ?? -1);
  if (expiredTime !== -1 && expiredTime <= nowSeconds) return false;
  if (item?.unlimited_quota === false && Number(item?.remain_quota ?? 0) <= 0) return false;
  return true;
}

export function resolveApiKeyEndpoints(siteContext) {
  const rawApiBase = typeof siteContext?.api_base === 'string' ? siteContext.api_base.trim().replace(/\/+$/, '') : '';
  const rawOrigin = typeof siteContext?.public_origin === 'string' ? siteContext.public_origin.trim().replace(/\/+$/, '') : '';
  const apiBase = rawApiBase || (rawOrigin ? `${rawOrigin}/v1` : 'https://beeftv.cn/v1');
  const originUrl = rawOrigin || apiBase.replace(/\/v1$/, '');
  return { apiBase, originUrl };
}
