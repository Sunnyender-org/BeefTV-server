import { rateLimitMessage } from './rate-limit-toast.js';

const GENERIC_PLACEHOLDERS = new Set(['请求未完成，请重试']);
const CJK_CHAR_REGEX = /[\u4e00-\u9fff]/;
const JS_RUNTIME_ERROR_PREFIX =
  /^(TypeError|ReferenceError|SyntaxError|RangeError|URIError|EvalError|Error):/i;
const EN_CREDENTIAL_ERROR_REGEX = /username or password is incorrect/i;
const EN_BANNED_ERROR_REGEX = /^user has been banned$/i;

function isUsableChineseMessage(candidate) {
  return Boolean(
    candidate &&
      !GENERIC_PLACEHOLDERS.has(candidate) &&
      CJK_CHAR_REGEX.test(candidate) &&
      !JS_RUNTIME_ERROR_PREFIX.test(candidate),
  );
}

function readErrorStatus(error) {
  const status = error?.status ?? error?.response?.status;
  return typeof status === 'number' && Number.isFinite(status) ? status : null;
}

function readRetryAfter(error) {
  return (
    error?.retryAfter ??
    error?.response?.headers?.get?.('Retry-After') ??
    error?.response?.headers?.['retry-after'] ??
    error?.response?.headers?.['Retry-After'] ??
    null
  );
}

export function extractAuthErrorMessage(
  error,
  { fallback, credentialFallback, bannedFallback, nowMs } = {},
) {
  const status = readErrorStatus(error);
  const responseMessage = error?.response?.data?.message;
  const candidate =
    typeof responseMessage === 'string' && responseMessage.trim()
      ? responseMessage.trim()
      : typeof error?.message === 'string'
        ? error.message.trim()
        : '';
  if (status === 429) {
    return isUsableChineseMessage(candidate)
      ? candidate
      : rateLimitMessage(readRetryAfter(error), false, nowMs);
  }
  if (isUsableChineseMessage(candidate)) {
    return candidate;
  }
  if (
    bannedFallback &&
    status === 200 &&
    EN_BANNED_ERROR_REGEX.test(candidate)
  ) {
    return bannedFallback;
  }
  if (
    credentialFallback &&
    status === 200 &&
    EN_CREDENTIAL_ERROR_REGEX.test(candidate)
  ) {
    return credentialFallback;
  }
  return fallback;
}
