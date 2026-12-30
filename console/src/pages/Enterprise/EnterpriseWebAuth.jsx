import React, { useContext, useEffect, useMemo, useRef, useState } from 'react';
import { Link, useLocation, useSearchParams } from 'react-router-dom';
import { Button } from '@douyinfe/semi-ui';
import { useTranslation } from 'react-i18next';
import { UserContext } from '../../context/User';
import { enterpriseFetch } from './enterprise-api';
import GlobalAuthFrame from './Overseas/GlobalAuthFrame.jsx';
import {
  AccountLines,
  EnterpriseAuthGuidance,
} from './EnterpriseDesktopAuth.jsx';
import {
  canProbeServerSession,
  expireUserSession,
  probeServerUserSession,
  readCachedUser,
} from '../../helpers/user-session';
import { clearAuthReturnTo, saveAuthReturnTo } from '../../helpers/auth-return-to';
import { isBeefTVGlobalHost, isBeefTVSite } from '../../helpers/site-brand';
import { formatBytes, formatMinorCurrency } from './Overseas/membership-team-helpers.mjs';

export const WEB_OAUTH_CLIENT_ID = 'beeftv-web';
const CODE_CHALLENGE_REGEX = /^[A-Za-z0-9_-]{43,128}$/;

export function parseWebOAuthQuery(searchParams) {
  const isEn = isBeefTVGlobalHost();
  const clientId = (searchParams.get('client_id') || '').trim();
  const redirectUri = (searchParams.get('redirect_uri') || '').trim();
  const codeChallenge = (searchParams.get('code_challenge') || '').trim();
  const codeChallengeMethod = (searchParams.get('code_challenge_method') || '').trim();
  const state = searchParams.get('state') || '';

  if (clientId !== WEB_OAUTH_CLIENT_ID) {
    return { valid: false, reason: isEn ? 'Invalid application ID (client_id).' : '无效的应用标识（client_id）' };
  }
  if (!redirectUri) {
    return { valid: false, reason: isEn ? 'Missing callback URL (redirect_uri).' : '缺少回调地址（redirect_uri）' };
  }
  let parsedRedirect;
  try {
    parsedRedirect = new URL(redirectUri);
  } catch {
    return { valid: false, reason: isEn ? 'Invalid callback URL format.' : '回调地址格式无效' };
  }
  const scheme = parsedRedirect.protocol.toLowerCase();
  const host = parsedRedirect.hostname.toLowerCase();
  const isLoopback = host === '127.0.0.1' || host === 'localhost' || host === '::1' || host === '[::1]';
  if (
    parsedRedirect.username ||
    parsedRedirect.password ||
    parsedRedirect.search ||
    parsedRedirect.hash ||
    !(scheme === 'https:' || (scheme === 'http:' && isLoopback))
  ) {
    return { valid: false, reason: isEn ? 'Callback URL is not supported.' : '回调地址不受支持' };
  }
  if (codeChallengeMethod !== 'S256' || !CODE_CHALLENGE_REGEX.test(codeChallenge)) {
    return { valid: false, reason: isEn ? 'Invalid PKCE challenge parameter.' : 'PKCE 校验参数无效' };
  }
  if (state.length > 256 || /[\u0000-\u001f\u007f]/.test(state)) {
    return { valid: false, reason: isEn ? 'Invalid authorization state parameter.' : '授权状态参数无效' };
  }
  return {
    valid: true,
    clientId,
    redirectUri,
    redirectHost: parsedRedirect.host,
    codeChallenge,
    codeChallengeMethod,
    state,
  };
}

export function buildWebOAuthCallbackURL(payload) {
  const target = new URL(payload.redirect_uri);
  target.searchParams.set('code', payload.code);
  if (typeof payload.state === 'string' && payload.state.length > 0) {
    target.searchParams.set('state', payload.state);
  }
  return target.toString();
}

const COPY_ZH = {
  progress: {
    title: '正在确认登录状态',
    lead: '请稍候，正在核对这次 BeefTV 网页版授权请求。',
  },
  confirm: {
    title: '授权登录 BeefTV 网页版',
    lead: '确认后，BeefTV 网页版将使用当前账号的套餐权益与算力余额进行创作。',
  },
  upgrade: {
    title: '当前套餐暂未开通网页版',
    lead: '升级已包含网页版权益的套餐后，即可在浏览器同步云空间画布与云端影音成片。',
  },
  denied: {
    title: '已取消授权',
    lead: '这次没有登录 BeefTV 网页版。可返回网页版重新发起登录。',
  },
  error: {
    title: '授权请求无效',
    lead: '请回到 BeefTV 网页版重新发起登录。',
  },
  auth: {
    title: '先登录 BeefTV',
    lead: '登录或注册后，再确认这次 BeefTV 网页版授权。',
  },
};

const COPY_EN = {
  progress: {
    title: 'Checking sign-in status',
    lead: 'Please wait while we verify this BeefTV Web authorization request.',
  },
  confirm: {
    title: 'Authorize BeefTV Web',
    lead: 'Confirm to let BeefTV Web use your current account plan and credit balance.',
  },
  upgrade: {
    title: 'Web access requires an upgrade',
    lead: 'Upgrade to a Web-enabled plan to sync your cloud canvases and export in the browser.',
  },
  denied: {
    title: 'Authorization cancelled',
    lead: 'You were not signed in to BeefTV Web. Return to the app to try again.',
  },
  error: {
    title: 'Invalid authorization request',
    lead: 'Please return to BeefTV Web and start sign-in again.',
  },
  auth: {
    title: 'Sign in to BeefTV',
    lead: 'Sign in or create an account to continue to BeefTV Web.',
  },
};

export function EnterpriseWebConsentBody({
  status,
  redirectHost,
  account,
  errorDetail,
  approving,
  onApprove,
  onCancel,
  eligiblePlans,
  from,
  t,
}) {
  const isEn = isBeefTVGlobalHost();
  const currency = isEn ? 'USD' : 'CNY';
  if (status === 'auth') {
    return <EnterpriseAuthGuidance from={from} t={t} />;
  }
  if (status === 'upgrade') {
    const planCards = Array.isArray(eligiblePlans) ? eligiblePlans : [];
    return (
      <>
        <dl className='enterprise-consent-facts'>
          <div>
            <dt>{isEn ? 'Current account' : t('当前账号')}</dt>
            <dd>
              <AccountLines account={account} />
            </dd>
          </div>
          <div>
            <dt>{isEn ? 'Plans with Web access' : t('可解锁网页版的方案')}</dt>
            <dd>{isEn ? 'Takes effect immediately across web and desktop.' : t('升级后立即生效，个人与团队画布实时互通')}</dd>
          </div>
        </dl>
        <div className='enterprise-web-upgrade-plans'>
          {planCards.length > 0 ? (
            planCards.map((plan) => {
              const monthlyMinor = isEn ? Number(plan.monthly_price_usd_cents || 0) : Number(plan.monthly_price_fen || 0);
              return (
                <div key={plan.code} className='enterprise-web-upgrade-plan-card'>
                  <div className='enterprise-web-upgrade-plan-top'>
                    <strong>{plan.name}</strong>
                    <span>
                      {monthlyMinor <= 0
                        ? (isEn ? 'Free' : '免费')
                        : `${formatMinorCurrency(monthlyMinor, currency)}${isEn ? '/mo' : '/月'}`}
                    </span>
                  </div>
                  <p>
                    {isEn
                      ? `${formatBytes(plan.storage_limit_bytes)} cloud storage`
                      : `${formatBytes(plan.storage_limit_bytes)} 云空间`}
                    {Number(plan.monthly_cloud_export_minutes) > 0
                      ? (isEn
                        ? ` · ${plan.monthly_cloud_export_minutes} min/mo cloud media`
                        : ` · ${plan.monthly_cloud_export_minutes} 分钟/月云处理`)
                      : ''}
                  </p>
                </div>
              );
            })
          ) : (
            <div className='enterprise-web-upgrade-plan-card'>
              <p>
                {eligiblePlans === null
                  ? (isEn ? 'Loading plan details…' : t('正在读取最新套餐权益…'))
                  : (isEn ? 'No upgradeable Web plans are currently available.' : t('当前暂未开放可升级的网页版套餐，请联系管理员或使用桌面端。'))}
              </p>
            </div>
          )}
        </div>
        <div className='enterprise-consent-actions'>
          <Link className='global-button' to='/console/cloud-space'>
            {isEn ? 'View Cloud Plans' : t('前往查看云空间套餐')}
          </Link>
          <Button
            theme='outline'
            type='tertiary'
            size='large'
            onClick={onCancel}
          >
            {isEn ? 'Cancel' : t('取消授权')}
          </Button>
          <a className='enterprise-web-desktop-fallback' href='/#download'>
            {isEn ? 'Or download BeefTV Desktop for free' : t('暂不升级？免费下载桌面端继续本地创作')}
          </a>
        </div>
      </>
    );
  }
  if (status === 'error' && errorDetail) {
    return (
      <dl className='enterprise-consent-facts'>
        <div>
          <dt>{isEn ? 'Reason' : t('原因')}</dt>
          <dd>{isEn ? errorDetail : t(errorDetail)}</dd>
        </div>
      </dl>
    );
  }
  if (status !== 'confirm') {
    return null;
  }
  return (
    <>
      <dl className='enterprise-consent-facts'>
        <div>
          <dt>{isEn ? 'Current account' : t('当前账号')}</dt>
          <dd>
            <AccountLines account={account} />
          </dd>
        </div>
        <div>
          <dt>{isEn ? 'Application' : t('应用')}</dt>
          <dd>
            {redirectHost
              ? `${isEn ? 'BeefTV Web' : 'BeefTV 网页版'} · ${redirectHost}`
              : (isEn ? 'BeefTV Web' : 'BeefTV 网页版')}
          </dd>
        </div>
        <div>
          <dt>{isEn ? 'Billing' : t('费用')}</dt>
          <dd>
            {isEn
              ? 'Generation and cloud media usage are billed from your account credit balance or plan allowance.'
              : t('生成与云端剪辑费用从账号余额或会员额度扣除。')}
          </dd>
        </div>
      </dl>
      <div className='enterprise-consent-actions'>
        <Button
          theme='solid'
          type='primary'
          size='large'
          loading={approving}
          onClick={onApprove}
        >
          {isEn ? 'Authorize BeefTV Web' : t('授权登录 BeefTV 网页版')}
        </Button>
        <Button
          theme='outline'
          type='tertiary'
          size='large'
          disabled={approving}
          onClick={onCancel}
        >
          {isEn ? 'Cancel' : t('取消')}
        </Button>
      </div>
    </>
  );
}

export default function EnterpriseWebAuth({ redirectTo = (url) => window.location.assign(url) }) {
  const { t } = useTranslation();
  const isEn = isBeefTVGlobalHost();
  const COPY = isEn ? COPY_EN : COPY_ZH;
  const location = useLocation();
  const context = useContext(UserContext);
  const userDispatch = Array.isArray(context) ? context[1] : context?.dispatch;
  const dispatchRef = useRef(userDispatch);
  dispatchRef.current = userDispatch;
  const [searchParams] = useSearchParams();
  const query = useMemo(() => parseWebOAuthQuery(searchParams), [searchParams]);
  const from = useMemo(
    () => ({
      pathname: '/oauth/web/authorize',
      search: location.search || '',
    }),
    [location.search],
  );
  const [status, setStatus] = useState(() => {
    if (!query.valid) return 'error';
    const cachedUser = readCachedUser();
    if (cachedUser) return 'confirm';
    return canProbeServerSession() ? 'progress' : 'auth';
  });
  const [account, setAccount] = useState(() => readCachedUser());
  const [errorDetail, setErrorDetail] = useState(() => (query.valid ? '' : query.reason));
  const [approving, setApproving] = useState(false);
  const [eligiblePlans, setEligiblePlans] = useState(null);

  const handleUnauthorized = () => {
    expireUserSession({ skipRedirect: true });
    dispatchRef.current?.({ type: 'logout', skipNavigate: true });
    saveAuthReturnTo(
      globalThis.window?.sessionStorage,
      `${from.pathname}${from.search}`,
    );
    setAccount(null);
    setStatus('auth');
  };

  useEffect(() => {
    if (!query.valid) {
      clearAuthReturnTo(globalThis.window?.sessionStorage);
      setErrorDetail(query.reason || '');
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
        setAccount(null);
        setStatus('auth');
        return;
      }
      const response = await enterpriseFetch('/api/user/self', {
        expireOnUnauthorized: false,
      });
      if (cancelled) return;
      if (response.status === 401) {
        handleUnauthorized();
        return;
      }
      const payload = await response.json().catch(() => ({}));
      if (cancelled) return;
      if (!response.ok || payload?.success === false) {
        setErrorDetail(payload?.message || (isEn ? 'Unable to verify sign-in status. Please try again.' : '无法验证当前登录会话，请重试'));
        setStatus('error');
        return;
      }
      const freshUser = payload?.data || activeUser;
      clearAuthReturnTo(globalThis.window?.sessionStorage);
      if (recoveredFromCookie) {
        dispatchRef.current?.({ type: 'login', payload: freshUser });
      }
      setAccount(freshUser);
      setErrorDetail('');
      setStatus('confirm');
    })().catch(() => {
      if (!cancelled) {
        clearAuthReturnTo(globalThis.window?.sessionStorage);
        setStatus('error');
      }
    });
    return () => {
      cancelled = true;
    };
  }, [from.pathname, from.search, isEn, query.reason, query.valid]);

  useEffect(() => {
    if (status !== 'upgrade') return undefined;
    let cancelled = false;
    setEligiblePlans(null);
    enterpriseFetch('/api/beeftv/membership', { expireOnUnauthorized: false })
      .then(async (res) => {
        if (!res.ok) return null;
        const payload = await res.json().catch(() => null);
        const plans = payload?.data?.plans;
        if (!Array.isArray(plans)) return [];
        return plans.filter((p) => p && p.web_access_enabled === true && p.enabled !== false);
      })
      .then((filtered) => {
        if (!cancelled) setEligiblePlans(Array.isArray(filtered) ? filtered : []);
      })
      .catch(() => {
        if (!cancelled) setEligiblePlans([]);
      });
    return () => {
      cancelled = true;
    };
  }, [status]);

  const handleApprove = async () => {
    if (!query.valid || approving) return;
    setApproving(true);
    setErrorDetail('');
    try {
      const response = await enterpriseFetch('/api/oauth/web/authorize', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          client_id: query.clientId,
          redirect_uri: query.redirectUri,
          code_challenge: query.codeChallenge,
          code_challenge_method: query.codeChallengeMethod,
          state: query.state,
        }),
        expireOnUnauthorized: false,
      });
      const payload = await response.json().catch(() => null);
      if (response.status === 401) {
        handleUnauthorized();
        return;
      }
      if (response.status === 403 && (payload?.code === 'web_membership_required' || payload?.error === 'web_membership_required')) {
        setStatus('upgrade');
        return;
      }
      if (!response.ok || !payload?.code || !payload?.redirect_uri) {
        setErrorDetail(payload?.message || (isEn ? 'Failed to generate authorization code. Please try again.' : '授权码生成失败，请重试'));
        setStatus('error');
        return;
      }
      clearAuthReturnTo(globalThis.window?.sessionStorage);
      redirectTo(buildWebOAuthCallbackURL(payload));
    } catch {
      setErrorDetail(isEn ? 'Network error. Please try again.' : '网络异常，请重试');
      setStatus('error');
    } finally {
      setApproving(false);
    }
  };

  const handleCancel = () => {
    clearAuthReturnTo(globalThis.window?.sessionStorage);
    setStatus('denied');
  };

  const frameCopy = COPY[status] || COPY.error;

  return (
    <GlobalAuthFrame
      mode={status === 'auth' ? 'auth' : 'consent'}
      title={frameCopy.title}
      body={frameCopy.lead}
      heroVariant='web'
    >
      <div className={`enterprise-consent-body${isBeefTVSite() ? ' is-beeftv' : ''}`}>
        <EnterpriseWebConsentBody
          status={status}
          redirectHost={query.valid ? query.redirectHost : ''}
          account={account}
          errorDetail={errorDetail}
          approving={approving}
          onApprove={handleApprove}
          onCancel={handleCancel}
          eligiblePlans={eligiblePlans}
          from={from}
          t={t}
        />
      </div>
    </GlobalAuthFrame>
  );
}
