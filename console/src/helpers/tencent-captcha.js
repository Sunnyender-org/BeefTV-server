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

import { useCallback, useEffect, useRef, useState } from 'react';

const TENCENT_CAPTCHA_SDK_URLS = [
  'https://turing.captcha.qcloud.com/TCaptcha.js',
  'https://ssl.captcha.qq.com/TCaptcha.js',
];

const DEFAULT_CAPTCHA_TIMEOUT_MS = 15000;
export const TURNSTILE_DEGRADE_TIMEOUT_MS = 10000;
export const TURNSTILE_SUBMIT_WAIT_MS = 5000;

let sdkLoadPromise = null;

function resolveCaptchaLanguage(lang) {
  const normalized = String(lang || '').toLowerCase();
  if (normalized.startsWith('zh-tw') || normalized.startsWith('zh-hk')) {
    return 'zh-tw';
  }
  if (normalized.startsWith('zh')) {
    return 'zh-cn';
  }
  return 'en';
}

function hasStatusFields(obj) {
  return Boolean(obj && typeof obj === 'object' && Object.keys(obj).length > 0);
}

export function resolveEffectiveStatus(contextStatus) {
  if (hasStatusFields(contextStatus)) {
    return contextStatus;
  }
  if (typeof localStorage === 'undefined') {
    return {};
  }
  const savedStatus = localStorage.getItem('status');
  if (!savedStatus) {
    return {};
  }
  try {
    const parsed = JSON.parse(savedStatus);
    return hasStatusFields(parsed) ? parsed : {};
  } catch (_err) {
    return {};
  }
}

async function ensureFreshStatusIfEmpty(status, fetchImpl) {
  if (hasStatusFields(status)) {
    return status;
  }
  const cached = resolveEffectiveStatus(null);
  if (hasStatusFields(cached)) {
    return cached;
  }
  const fetcher =
    fetchImpl || (typeof fetch === 'function' ? fetch.bind(globalThis) : null);
  if (!fetcher) {
    return {};
  }
  try {
    const res = await fetcher('/api/status', {
      credentials: 'same-origin',
      headers: { Accept: 'application/json' },
    });
    if (!res.ok) return {};
    const json = await res.json();
    if (json?.success && hasStatusFields(json?.data)) {
      if (typeof localStorage !== 'undefined') {
        try {
          localStorage.setItem('status', JSON.stringify(json.data));
        } catch (_err) {
          // Ignore storage quota failures.
        }
      }
      return json.data;
    }
  } catch (_err) {
    // Fall back to empty status; server remains authoritative.
  }
  return {};
}

function loadScriptFromUrl(url) {
  return new Promise((resolve, reject) => {
    if (typeof document === 'undefined') {
      reject(new Error('document unavailable'));
      return;
    }
    const script = document.createElement('script');
    script.src = url;
    script.async = true;
    script.onload = () => resolve();
    script.onerror = () => {
      script.remove();
      reject(new Error(`failed to load ${url}`));
    };
    document.head.appendChild(script);
  });
}

export function preloadTencentCaptchaSdk() {
  if (typeof window === 'undefined') {
    return Promise.resolve(false);
  }
  if (typeof window.TencentCaptcha === 'function') {
    return Promise.resolve(true);
  }
  if (sdkLoadPromise) {
    return sdkLoadPromise;
  }
  sdkLoadPromise = (async () => {
    for (const url of TENCENT_CAPTCHA_SDK_URLS) {
      try {
        await loadScriptFromUrl(url);
        if (typeof window.TencentCaptcha === 'function') {
          return true;
        }
      } catch (_err) {
        // Fall through to backup official Tencent CDN domain.
      }
    }
    sdkLoadPromise = null;
    throw new Error('人机验证加载失败，请检查网络后重试');
  })();
  return sdkLoadPromise;
}

export async function requestTencentCaptchaTicket(appId, options = {}) {
  const normalizedAppId = String(appId || '').trim();
  if (!normalizedAppId) {
    throw new Error('人机验证配置缺失，请刷新页面后重试');
  }
  await preloadTencentCaptchaSdk();
  const timeoutMs =
    typeof options.timeoutMs === 'number' && options.timeoutMs > 0
      ? options.timeoutMs
      : DEFAULT_CAPTCHA_TIMEOUT_MS;

  return new Promise((resolve, reject) => {
    let settled = false;
    let captchaInstance = null;
    let timer = null;

    const cleanup = () => {
      if (timer) {
        clearTimeout(timer);
        timer = null;
      }
      try {
        captchaInstance?.destroy?.();
      } catch (_err) {
        // Ignore SDK cleanup errors.
      }
    };

    timer = setTimeout(() => {
      if (settled) return;
      settled = true;
      cleanup();
      reject(new Error('人机验证响应超时，请重试'));
    }, timeoutMs);

    try {
      captchaInstance = new window.TencentCaptcha(
        normalizedAppId,
        (res) => {
          if (settled) return;
          settled = true;
          cleanup();
          if (res && res.ret === 2) {
            resolve({ status: 'cancelled' });
            return;
          }
          if (
            res &&
            res.ret === 0 &&
            res.ticket &&
            res.randstr &&
            !res.errorCode &&
            !String(res.ticket).startsWith('trerror_')
          ) {
            resolve({
              status: 'ok',
              ticket: String(res.ticket),
              randstr: String(res.randstr),
            });
            return;
          }
          if (
            res &&
            (res.errorCode || String(res.ticket || '').startsWith('trerror_'))
          ) {
            reject(new Error('人机验证服务暂不可用，请刷新重试'));
            return;
          }
          reject(
            new Error((res && res.errorMessage) || '人机验证未通过，请重试'),
          );
        },
        {
          userLanguage: resolveCaptchaLanguage(options.lang),
        },
      );
      captchaInstance.show();
    } catch (_err) {
      if (!settled) {
        settled = true;
        cleanup();
        reject(new Error('人机验证唤起失败，请刷新页面后重试'));
      }
    }
  });
}

export function isTencentCaptchaEnabled(status) {
  return Boolean(
    status?.tencent_captcha_check &&
    String(status?.tencent_captcha_app_id || '').trim(),
  );
}

export function appendCaptchaQuery(url, query) {
  const trimmed = String(query || '').trim();
  if (!trimmed) return url;
  return `${url}${url.includes('?') ? '&' : '?'}${trimmed}`;
}

export function shouldResetTurnstileOnFailure(code, message) {
  if (code === 'captcha_required' || code === 'turnstile_failed') return true;
  return typeof message === 'string' && message.includes('Turnstile');
}

export function createTurnstileTokenWaiter() {
  const waiters = new Set();
  const settleAll = (value) => {
    if (waiters.size === 0) return;
    const pending = Array.from(waiters);
    waiters.clear();
    for (const finish of pending) {
      finish(value);
    }
  };
  const wait = (waitMs, readImmediate) => {
    const immediate = readImmediate();
    if (immediate !== undefined) {
      return Promise.resolve(immediate);
    }
    if (!Number.isFinite(waitMs) || waitMs <= 0) {
      return Promise.resolve('');
    }
    return new Promise((resolve) => {
      let settled = false;
      let timer = null;
      const finish = (value) => {
        if (settled) return;
        settled = true;
        if (timer !== null) {
          clearTimeout(timer);
          timer = null;
        }
        waiters.delete(finish);
        resolve(value === null ? null : value || '');
      };
      waiters.add(finish);
      timer = setTimeout(() => finish(''), waitMs);
    });
  };
  return { wait, settleAll };
}

export function useCaptchaWidgetState(status) {
  const [turnstileEnabled, setTurnstileEnabled] = useState(false);
  const [turnstileSiteKey, setTurnstileSiteKey] = useState('');
  const [turnstileToken, setTurnstileToken] = useState('');
  const [turnstileDegraded, setTurnstileDegraded] = useState(false);
  const [turnstileWidgetKey, setTurnstileWidgetKey] = useState(0);

  const turnstileEnabledRef = useRef(false);
  const turnstileTokenRef = useRef('');
  const turnstileDegradedRef = useRef(false);
  const unmountedRef = useRef(false);
  const tokenWaiterRef = useRef(null);
  if (!tokenWaiterRef.current) {
    tokenWaiterRef.current = createTurnstileTokenWaiter();
  }

  const tencentFallbackAvailable = isTencentCaptchaEnabled(status);

  useEffect(() => {
    if (status?.turnstile_check && status?.turnstile_site_key) {
      turnstileEnabledRef.current = true;
      setTurnstileEnabled(true);
      setTurnstileSiteKey(status.turnstile_site_key);
      if (!tencentFallbackAvailable) {
        turnstileDegradedRef.current = false;
        setTurnstileDegraded(false);
      }
    } else {
      turnstileEnabledRef.current = false;
      turnstileTokenRef.current = '';
      turnstileDegradedRef.current = false;
      setTurnstileEnabled(false);
      setTurnstileSiteKey('');
      setTurnstileToken('');
      setTurnstileDegraded(false);
      tokenWaiterRef.current.settleAll('');
      if (tencentFallbackAvailable) {
        preloadTencentCaptchaSdk().catch(() => {});
      }
    }
  }, [
    status?.turnstile_check,
    status?.turnstile_site_key,
    tencentFallbackAvailable,
  ]);

  useEffect(() => {
    unmountedRef.current = false;
    return () => {
      unmountedRef.current = true;
      tokenWaiterRef.current.settleAll(null);
    };
  }, []);

  const onTurnstileVerify = useCallback((token) => {
    const nextToken = token || '';
    turnstileTokenRef.current = nextToken;
    setTurnstileToken(nextToken);
    if (nextToken) {
      turnstileDegradedRef.current = false;
      setTurnstileDegraded(false);
      tokenWaiterRef.current.settleAll(nextToken);
    }
  }, []);

  const onTurnstileBeforeInteractive = useCallback(() => {}, []);

  const degradeTurnstile = useCallback(() => {
    turnstileTokenRef.current = '';
    setTurnstileToken('');
    if (tencentFallbackAvailable) {
      turnstileDegradedRef.current = true;
      setTurnstileDegraded(true);
      preloadTencentCaptchaSdk().catch(() => {});
    }
    tokenWaiterRef.current.settleAll('');
  }, [tencentFallbackAvailable]);

  const onTurnstileExpire = useCallback(() => {
    turnstileTokenRef.current = '';
    setTurnstileToken('');
    setTurnstileWidgetKey((v) => v + 1);
  }, []);

  const resetTurnstile = useCallback(() => {
    turnstileTokenRef.current = '';
    setTurnstileToken('');
    setTurnstileWidgetKey((v) => v + 1);
  }, []);

  const waitForTurnstileToken = useCallback(
    (waitMs = TURNSTILE_SUBMIT_WAIT_MS) =>
      tokenWaiterRef.current.wait(waitMs, () => {
        if (unmountedRef.current) return null;
        if (turnstileDegradedRef.current || !turnstileEnabledRef.current) {
          return '';
        }
        if (turnstileTokenRef.current) return turnstileTokenRef.current;
        return undefined;
      }),
    [],
  );

  return {
    turnstileEnabled,
    turnstileSiteKey,
    turnstileToken,
    turnstileDegraded,
    turnstileWidgetKey,
    turnstileRetry: tencentFallbackAvailable ? 'never' : 'auto',
    showTurnstile: turnstileEnabled && !turnstileDegraded,
    onTurnstileVerify,
    onTurnstileBeforeInteractive,
    onTurnstileError: degradeTurnstile,
    onTurnstileExpire,
    degradeTurnstile,
    resetTurnstile,
    waitForTurnstileToken,
  };
}

// obtainCaptchaParams prioritizes Cloudflare Turnstile when a valid token is
// available (or arrives within the bounded submit wait window), and falls back
// to Tencent Cloud Captcha when Turnstile errored, degraded, or timed out.
export async function obtainCaptchaParams({
  status,
  turnstileEnabled,
  turnstileToken,
  turnstileDegraded = false,
  waitForTurnstileToken,
  turnstileWaitMs = TURNSTILE_SUBMIT_WAIT_MS,
  lang,
  timeoutMs,
  fetchImpl,
}) {
  const effectiveStatus = await ensureFreshStatusIfEmpty(status, fetchImpl);
  const shouldUseTurnstile =
    turnstileEnabled || Boolean(effectiveStatus?.turnstile_check);

  let resolvedTurnstileToken = turnstileToken;
  if (
    shouldUseTurnstile &&
    !turnstileDegraded &&
    !resolvedTurnstileToken &&
    typeof waitForTurnstileToken === 'function'
  ) {
    resolvedTurnstileToken = await waitForTurnstileToken(turnstileWaitMs);
    if (resolvedTurnstileToken === null) {
      return { ok: false, cancelled: true };
    }
  }

  if (shouldUseTurnstile && !turnstileDegraded && resolvedTurnstileToken) {
    return {
      ok: true,
      provider: 'turnstile',
      query: `turnstile=${encodeURIComponent(resolvedTurnstileToken)}`,
    };
  }

  if (isTencentCaptchaEnabled(effectiveStatus)) {
    try {
      const result = await requestTencentCaptchaTicket(
        effectiveStatus.tencent_captcha_app_id,
        { lang, timeoutMs },
      );
      if (result.status === 'cancelled') {
        return { ok: false, cancelled: true };
      }
      return {
        ok: true,
        provider: 'tencent',
        query: `captcha_ticket=${encodeURIComponent(result.ticket)}&captcha_randstr=${encodeURIComponent(result.randstr)}`,
      };
    } catch (err) {
      return {
        ok: false,
        cancelled: false,
        message: err?.message || '人机验证加载失败，请检查网络后重试',
      };
    }
  }

  if (shouldUseTurnstile) {
    return {
      ok: false,
      cancelled: false,
      info: true,
      message: '请稍后几秒重试，Turnstile 正在检查用户环境！',
    };
  }

  return { ok: true, provider: 'none', query: '' };
}

export async function executeWithCaptchaFallback({
  status,
  captchaState,
  turnstileWaitMs = TURNSTILE_SUBMIT_WAIT_MS,
  lang,
  timeoutMs,
  fetchImpl,
  sendRequest,
}) {
  const captcha = await obtainCaptchaParams({
    status,
    turnstileEnabled: captchaState?.turnstileEnabled,
    turnstileToken: captchaState?.turnstileToken,
    turnstileDegraded: captchaState?.turnstileDegraded,
    waitForTurnstileToken: captchaState?.waitForTurnstileToken,
    turnstileWaitMs,
    lang,
    timeoutMs,
    fetchImpl,
  });
  if (!captcha.ok) {
    return { captchaFailed: true, captcha };
  }
  if (
    captcha.provider === 'tencent' &&
    captchaState?.turnstileEnabled &&
    !captchaState?.turnstileDegraded
  ) {
    captchaState?.degradeTurnstile?.();
  }

  const res = await sendRequest(captcha.query);
  const code = res?.data?.code;
  const message = res?.data?.message;

  if (
    captcha.provider === 'turnstile' &&
    res?.data?.success === false &&
    shouldResetTurnstileOnFailure(code, message)
  ) {
    const effectiveStatus = await ensureFreshStatusIfEmpty(status, fetchImpl);
    if (isTencentCaptchaEnabled(effectiveStatus)) {
      captchaState?.degradeTurnstile?.();
      const fallback = await obtainCaptchaParams({
        status: effectiveStatus,
        turnstileEnabled: true,
        turnstileToken: '',
        turnstileDegraded: true,
        lang,
        timeoutMs,
        fetchImpl,
      });
      if (!fallback.ok) {
        return { captchaFailed: true, captcha: fallback };
      }
      const retryRes = await sendRequest(fallback.query);
      return { captchaFailed: false, res: retryRes, provider: 'tencent' };
    }
    captchaState?.resetTurnstile?.();
  }

  return { captchaFailed: false, res, provider: captcha.provider };
}

export function resetTencentCaptchaSdkForTests() {
  sdkLoadPromise = null;
}
