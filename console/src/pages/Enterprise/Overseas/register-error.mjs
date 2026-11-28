import {
  appendCaptchaQuery,
  executeWithCaptchaFallback,
} from '../../../helpers/tencent-captcha.js';

const GENERIC_PLACEHOLDERS = new Set(['请求未完成，请重试']);
const CJK_CHAR_REGEX = /[\u4e00-\u9fff]/;
const JS_RUNTIME_ERROR_PREFIX = /^(TypeError|ReferenceError|SyntaxError|RangeError|URIError|EvalError|Error):/i;

export function extractRegisterErrorMessage(error, fallback) {
  const responseMessage = error?.response?.data?.message;
  const candidate =
    typeof responseMessage === 'string' && responseMessage.trim()
      ? responseMessage.trim()
      : typeof error?.message === 'string'
        ? error.message.trim()
        : '';
  if (
    candidate &&
    !GENERIC_PLACEHOLDERS.has(candidate) &&
    CJK_CHAR_REGEX.test(candidate) &&
    !JS_RUNTIME_ERROR_PREFIX.test(candidate)
  ) {
    return candidate;
  }
  return fallback;
}

export function requestRegisterVerificationCode({
  email,
  status,
  captchaState,
  lang,
  apiGet,
  executeCaptcha = executeWithCaptchaFallback,
}) {
  return executeCaptcha({
    status,
    captchaState,
    lang,
    sendRequest: (query) =>
      apiGet(
        appendCaptchaQuery(
          `/api/verification?email=${encodeURIComponent(email)}`,
          query,
        ),
        { disableDuplicate: true },
      ),
  });
}
