import {
  appendCaptchaQuery,
  executeWithCaptchaFallback,
} from '../../../helpers/tencent-captcha.js';
import { extractAuthErrorMessage } from '../../../helpers/auth-error.js';

export function extractRegisterErrorMessage(error, fallback) {
  return extractAuthErrorMessage(error, { fallback });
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
