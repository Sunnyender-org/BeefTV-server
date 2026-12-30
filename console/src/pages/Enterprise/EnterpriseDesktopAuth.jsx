import React, { useContext, useEffect, useMemo, useRef, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { Button } from '@douyinfe/semi-ui';
import { useTranslation } from 'react-i18next';
import { UserContext } from '../../context/User';
import { enterpriseFetch } from './enterprise-api';
import GlobalAuthFrame from './Overseas/GlobalAuthFrame.jsx';
import {
  canProbeServerSession,
  expireUserSession,
  probeServerUserSession,
  readCachedUser,
} from '../../helpers/user-session';
import { clearAuthReturnTo, saveAuthReturnTo } from '../../helpers/auth-return-to';
import { isBeefTVGlobalHost, isBeefTVSite, accountLabel } from '../../helpers/site-brand';
import {
  desktopAuthReturnLocation,
  resolveDesktopAuthLoad,
} from './enterprise-consent';

const COPY = {
  progress: {
    title: '正在确认连接',
    lead: '请稍候，正在核对这次 BeefTV 连接请求。',
  },
  confirm: {
    title: '连接 BeefTV',
    lead: '确认后，BeefTV 将使用当前企业账号调用模型。',
  },
  success: {
    title: '已允许连接',
    lead: '可以回到 BeefTV 继续使用。',
  },
  denied: {
    title: '已拒绝连接',
    lead: '这次没有开通。可在 BeefTV 里重新发起。',
  },
  expired: {
    title: '连接请求已过期',
    lead: '请在 BeefTV 里重新发起连接。',
  },
  error: {
    title: '无法完成连接',
    lead: '请回到 BeefTV 再试一次。',
  },
  auth: {
    title: '先登录企业账号',
    lead: '登录或注册后，再确认这次 BeefTV 连接。',
  },
};

export function AccountLines({ account }) {
  const cached = account ? {} : readCachedUser() || {};
  if (isBeefTVSite()) return <span>{accountLabel(account || cached)}</span>;
  const displayName =
    account?.display_name || cached.display_name || cached.username || '';
  const email = account?.email || cached.email || '';
  if (displayName && email && displayName !== email) {
    return (
      <>
        <span>{displayName}</span>
        <span>{email}</span>
      </>
    );
  }
  return <span>{displayName || email || '已登录的企业账号'}</span>;
}

export function EnterpriseAuthGuidance({ from, t }) {
  const isEn = isBeefTVGlobalHost();
  return (
    <div className='enterprise-consent-actions'>
      <Link className='global-button' to='/login' state={{ from }}>
        {isEn ? 'Sign in' : t('登录')}
      </Link>
      <Link className='global-button secondary' to='/register' state={{ from }}>
        {isEn ? 'Sign up' : t('注册')}
      </Link>
    </div>
  );
}

export function EnterpriseConsentBody({
  status,
  hostname,
  account,
  approving,
  denying,
  onApprove,
  onDeny,
  from,
  t,
}) {
  if (status === 'auth') {
    return <EnterpriseAuthGuidance from={from} t={t} />;
  }
  if (status !== 'confirm') {
    return null;
  }
  return (
    <>
      <dl className='enterprise-consent-facts'>
        <div>
          <dt>{t('当前账号')}</dt>
          <dd>
            <AccountLines account={account} />
          </dd>
        </div>
        <div>
          <dt>{t('应用')}</dt>
          <dd>{hostname ? `BeefTV · ${hostname}` : 'BeefTV'}</dd>
        </div>
        <div>
          <dt>{t('费用')}</dt>
          <dd>
            {t(
              isBeefTVSite()
                ? '生成费用从账号余额扣除。没有余额也可以先连接。'
                : '调用从企业余额扣费。没有余额也可以先连接。',
            )}
          </dd>
        </div>
      </dl>
      <div className='enterprise-consent-actions'>
        <Button
          theme='solid'
          type='primary'
          size='large'
          loading={approving}
          disabled={denying}
          onClick={onApprove}
        >
          {t('允许连接')}
        </Button>
        <Button
          theme='outline'
          type='tertiary'
          size='large'
          loading={denying}
          disabled={approving}
          onClick={onDeny}
        >
          {t('拒绝')}
        </Button>
      </div>
    </>
  );
}

export default function EnterpriseDesktopAuth() {
  const { t } = useTranslation();
  const context = useContext(UserContext);
  const userDispatch = Array.isArray(context) ? context[1] : context?.dispatch;
  const dispatchRef = useRef(userDispatch);
  dispatchRef.current = userDispatch;
  const [searchParams] = useSearchParams();
  const userCode = useMemo(
    () => (searchParams.get('code') || '').trim(),
    [searchParams],
  );
  const from = useMemo(() => desktopAuthReturnLocation(userCode), [userCode]);
  const [status, setStatus] = useState(() => {
    const cachedUser = readCachedUser();
    if (!userCode) return 'error';
    if (!cachedUser && canProbeServerSession()) return 'progress';
    return resolveDesktopAuthLoad({
      userCode,
      cachedUser,
    }).status;
  });
  const [hostname, setHostname] = useState('');
  const [account, setAccount] = useState(null);
  const [approving, setApproving] = useState(false);
  const [denying, setDenying] = useState(false);

  const applyAuthView = (view, httpStatus, confirmedUser = null) => {
    if (view.status === 'auth') {
      if (httpStatus === 401) {
        expireUserSession({ skipRedirect: true });
        dispatchRef.current?.({ type: 'logout', skipNavigate: true });
      }
      saveAuthReturnTo(
        globalThis.window?.sessionStorage,
        `${from.pathname}${from.search}`,
      );
    } else {
      clearAuthReturnTo(globalThis.window?.sessionStorage);
      if (confirmedUser) {
        dispatchRef.current?.({ type: 'login', payload: confirmedUser });
      }
    }
    setHostname(view.hostname);
    setAccount(view.account);
    setStatus(view.status);
  };

  useEffect(() => {
    if (!userCode) {
      clearAuthReturnTo(globalThis.window?.sessionStorage);
      setStatus('error');
      return undefined;
    }
    let cancelled = false;
    (async () => {
      let activeUser = readCachedUser();
      let recoveredFromCookie = false;
      if (!activeUser) {
        const result = await probeServerUserSession();
        if (cancelled) return;
        if (result.status === 'error') {
          clearAuthReturnTo(globalThis.window?.sessionStorage);
          setStatus('error');
          return;
        }
        if (result.status === 'authenticated' && result.user) {
          activeUser = result.user;
          recoveredFromCookie = true;
        }
      }
      if (!activeUser) {
        saveAuthReturnTo(
          globalThis.window?.sessionStorage,
          `${from.pathname}${from.search}`,
        );
        setStatus('auth');
        return;
      }
      const response = await enterpriseFetch(
        `/api/oauth/device/session?user_code=${encodeURIComponent(userCode)}`,
        { expireOnUnauthorized: false },
      );
      const payload = await response.json().catch(() => ({}));
      if (cancelled) return;
      applyAuthView(
        resolveDesktopAuthLoad({
          userCode,
          cachedUser: activeUser,
          httpStatus: response.status,
          responseOk: response.ok,
          errorCode: payload.error,
          payload,
        }),
        response.status,
        recoveredFromCookie ? activeUser : null,
      );
    })().catch(() => {
      if (!cancelled) {
        clearAuthReturnTo(globalThis.window?.sessionStorage);
        setStatus('error');
      }
    });
    return () => {
      cancelled = true;
    };
  }, [userCode, from.pathname, from.search]);

  const postSession = async (path, nextStatus) => {
    const response = await enterpriseFetch(path, {
      method: 'POST',
      body: JSON.stringify({ user_code: userCode }),
      expireOnUnauthorized: false,
    });
    const payload = await response.json().catch(() => ({}));
    if (response.status === 401) {
      applyAuthView(
        resolveDesktopAuthLoad({
          userCode,
          cachedUser: readCachedUser(),
          httpStatus: 401,
        }),
        401,
      );
      return;
    }
    clearAuthReturnTo(globalThis.window?.sessionStorage);
    if (!response.ok) {
      setStatus(payload.error === 'expired_token' ? 'expired' : 'error');
      return;
    }
    setStatus(nextStatus);
  };

  const approve = async () => {
    setApproving(true);
    try {
      await postSession('/api/oauth/device/session', 'success');
    } catch {
      clearAuthReturnTo(globalThis.window?.sessionStorage);
      setStatus('error');
    } finally {
      setApproving(false);
    }
  };

  const deny = async () => {
    setDenying(true);
    try {
      await postSession('/api/oauth/device/session/deny', 'denied');
    } catch {
      clearAuthReturnTo(globalThis.window?.sessionStorage);
      setStatus('error');
    } finally {
      setDenying(false);
    }
  };

  const copy = COPY[status] || COPY.error;

  return (
    <GlobalAuthFrame
      mode={status === 'auth' ? 'auth' : 'consent'}
      title={t(
        isBeefTVSite() && status === 'auth' ? '先登录 BeefTV' : copy.title,
      )}
      body={t(
        isBeefTVSite() && status === 'confirm'
          ? '确认后即可在 BeefTV 桌面端使用当前账号创作。'
          : copy.lead,
      )}
    >
      <EnterpriseConsentBody
        status={status}
        hostname={hostname}
        account={account}
        approving={approving}
        denying={denying}
        onApprove={approve}
        onDeny={deny}
        from={from}
        t={t}
      />
    </GlobalAuthFrame>
  );
}
