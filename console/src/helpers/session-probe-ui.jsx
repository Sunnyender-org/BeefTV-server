import React from 'react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import {
  authReturnToFromLocation,
  saveAuthReturnTo,
} from './auth-return-to';
import { isGlobalSiteHost } from './site-context';

const PROBE_SPINNER_CSS = `
@keyframes beeftv-probe-spin { to { transform: rotate(360deg); } }
.session-probe-spinner {
  display: inline-block;
  flex: 0 0 18px;
  width: 18px;
  height: 18px;
  box-sizing: border-box;
  border-radius: 50%;
  border: 2px solid currentColor;
  border-right-color: transparent;
  opacity: 0.72;
  animation: beeftv-probe-spin 0.75s linear infinite;
}
@media (prefers-reduced-motion: reduce) {
  .session-probe-spinner { animation: none !important; opacity: 0.55; }
}
`;

function translateWithGlobalFallback(t, zhText, enText) {
  const englishHost = isGlobalSiteHost(
    globalThis.window?.location?.hostname || '',
  );
  const translated = typeof t === 'function' ? t(zhText) : zhText;
  if (englishHost && (!translated || translated === zhText)) {
    return enText;
  }
  return translated || zhText;
}

export function SessionProbeLoading() {
  const { t } = useTranslation();
  const label = translateWithGlobalFallback(t, '加载中...', 'Loading...');
  return (
    <div
      role='status'
      aria-busy='true'
      aria-label={label}
      style={{
        minHeight: '100vh',
        width: '100%',
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'center',
        gap: '10px',
        boxSizing: 'border-box',
        padding: '24px',
      }}
    >
      <style>{PROBE_SPINNER_CSS}</style>
      <span className='session-probe-spinner' aria-hidden='true' />
    </div>
  );
}

export function SessionProbeRetry({ onRetry, from }) {
  const { t } = useTranslation();
  const message = translateWithGlobalFallback(
    t,
    '无法确认当前登录状态，请检查网络后重试。',
    'Unable to verify your sign-in status. Check your connection and try again.',
  );
  const retryLabel = translateWithGlobalFallback(t, '重试', 'Try again');
  const signInLabel = translateWithGlobalFallback(
    t,
    '前往登录页',
    'Go to sign in',
  );
  return (
    <div
      role='alert'
      style={{
        minHeight: '100vh',
        width: '100%',
        display: 'flex',
        flexDirection: 'column',
        alignItems: 'center',
        justifyContent: 'center',
        gap: '12px',
        boxSizing: 'border-box',
        padding: '24px',
        textAlign: 'center',
      }}
    >
      <p style={{ margin: 0, fontSize: '14px' }}>{message}</p>
      <div style={{ display: 'flex', gap: '12px', alignItems: 'center' }}>
        <button
          type='button'
          onClick={onRetry}
          style={{
            padding: '8px 16px',
            borderRadius: '8px',
            border: '1px solid rgba(127, 127, 127, 0.35)',
            background: 'transparent',
            color: 'inherit',
            fontSize: '14px',
            cursor: 'pointer',
          }}
        >
          {retryLabel}
        </button>
        <Link
          to='/login'
          state={from ? { from } : undefined}
          onClick={() => {
            if (from) {
              saveAuthReturnTo(
                globalThis.window?.sessionStorage,
                authReturnToFromLocation(from),
              );
            }
          }}
          style={{ fontSize: '14px', color: 'inherit', opacity: 0.8 }}
        >
          {signInLabel}
        </Link>
      </div>
    </div>
  );
}
