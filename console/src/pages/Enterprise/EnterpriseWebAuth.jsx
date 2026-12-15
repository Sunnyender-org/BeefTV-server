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
import { isBeefTVSite } from '../../helpers/site-brand';
import { formatBytes, formatFenCNY } from './Overseas/membership-team-helpers.mjs';

export const WEB_OAUTH_CLIENT_ID = 'beeftv-web';
const CODE_CHALLENGE_REGEX = /^[A-Za-z0-9_-]{43,128}$/;

export function parseWebOAuthQuery(searchParams) {
  const clientId = (searchParams.get('client_id') || '').trim();
  const redirectUri = (searchParams.get('redirect_uri') || '').trim();
  const codeChallenge = (searchParams.get('code_challenge') || '').trim();
  const codeChallengeMethod = (searchParams.get('code_challenge_method') || '').trim();
  const state = searchParams.get('state') || '';

  if (clientId !== WEB_OAUTH_CLIENT_ID) {
    return { valid: false, reason: '无效的应用标识（client_id）' };
  }
  if (!redirectUri) {
    return { valid: false, reason: '缺少回调地址（redirect_uri）' };
  }
  let parsedRedirect;
  try {
    parsedRedirect = new URL(redirectUri);
  } catch {
    return { valid: false, reason: '回调地址格式无效' };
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
    return { valid: false, reason: '回调地址不受支持' };
  }
  if (codeChallengeMethod !== 'S256' || !CODE_CHALLENGE_REGEX.test(codeChallenge)) {
    return { valid: false, reason: 'PKCE 校验参数无效' };
  }
  if (state.length > 256 || /[\u0000-\u001f\u007f]/.test(state)) {
    return { valid: false, reason: '授权状态参数无效' };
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

const COPY = {
  progress: {
    title: '正在确认登录状态',
    lead: '请稍候，正在核对这次 BeefTV 网页版授权请求。',
  },
  confirm: {
    title: '授权登录 BeefTV 网页版',
    lead: '确认后，BeefTV 网页版将使用当前账号的会员权限与算力余额进行创作。',
  },
  upgrade: {
    title: '当前套餐暂未开通网页版',
    lead: '升级包含网页版权益的套餐后，即可在浏览器同步云空间画布与云端影音成片；免费版仍可使用本地桌面端。',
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
  if (status === 'auth') {
    return <EnterpriseAuthGuidance from={from} t={t} />;
  }
  if (status === 'upgrade') {
    const planCards = Array.isArray(eligiblePlans) ? eligiblePlans : [];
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
            <dt>{t('可解锁网页版的方案')}</dt>
            <dd>{t('升级后立即生效，个人与团队画布实时互通')}</dd>
          </div>
        </dl>
        <div className='enterprise-web-upgrade-plans'>
          {planCards.length > 0 ? (
            planCards.map((plan) => (
              <div key={plan.code} className='enterprise-web-upgrade-plan-card'>
                <div className='enterprise-web-upgrade-plan-top'>
                  <strong>{plan.name}</strong>
                  <span>
                    {Number(plan.monthly_price_fen || 0) <= 0
                      ? '免费'
                      : `${formatFenCNY(plan.monthly_price_fen)}/月`}
                  </span>
                </div>
                <p>
                  {formatBytes(plan.storage_limit_bytes)} 云空间
                  {Number(plan.monthly_cloud_export_minutes) > 0
                    ? ` · ${plan.monthly_cloud_export_minutes} 分钟/月云处理`
                    : ''}
                </p>
              </div>
            ))
          ) : (
            <div className='enterprise-web-upgrade-plan-card'>
              <p>{eligiblePlans === null ? t('正在读取最新套餐权益…') : t('当前暂未开放可升级的网页版套餐，请联系管理员或使用桌面端。')}</p>
            </div>
          )}
        </div>
        <div className='enterprise-consent-actions'>
          <Link className='global-button' to='/console/cloud-space'>
            {t('前往升级 Pro / Studio 云空间')}
          </Link>
          <Button
            theme='outline'
            type='tertiary'
            size='large'
            onClick={onCancel}
          >
            {t('取消授权')}
          </Button>
          <a className='enterprise-web-desktop-fallback' href='/#download'>
            {t('暂不升级？免费下载桌面端继续本地创作')}
          </a>
        </div>
      </>
    );
  }
  if (status === 'error' && errorDetail) {
    return (
      <dl className='enterprise-consent-facts'>
        <div>
          <dt>{t('原因')}</dt>
          <dd>{t(errorDetail)}</dd>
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
          <dt>{t('当前账号')}</dt>
          <dd>
            <AccountLines account={account} />
          </dd>
        </div>
        <div>
          <dt>{t('应用')}</dt>
          <dd>{redirectHost ? `BeefTV 网页版 · ${redirectHost}` : 'BeefTV 网页版'}</dd>
        </div>
        <div>
          <dt>{t('费用')}</dt>
          <dd>{t('生成与云端剪辑费用从账号余额或会员额度扣除。')}</dd>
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
          {t('授权登录 BeefTV 网页版')}
        </Button>
        <Button
          theme='outline'
          type='tertiary'
          size='large'
          disabled={approving}
          onClick={onCancel}
        >
          {t('取消')}
        </Button>
      </div>
    </>
  );
}

export default function EnterpriseWebAuth({ redirectTo = (url) => window.location.assign(url) }) {
  const { t } = useTranslation();
  const context = useContext(UserContext);
  const userDispatch = Array.isArray(context) ? context[1] : context?.dispatch;
  const dispatchRef = useRef(userDispatch);
  dispatchRef.current = userDispatch;

  const location = useLocation();
  const [searchParams] = useSearchParams();
  const query = useMemo(() => parseWebOAuthQuery(searchParams), [searchParams]);
  const from = useMemo(
    () => ({
      pathname: '/oauth/web/authorize',
      search: location.search || (searchParams.toString() ? `?${searchParams.toString()}` : ''),
      hash: '',
    }),
    [location.search, searchParams],
  );

  const [status, setStatus] = useState(() => {
    if (!query.valid) return 'error';
    const cachedUser = readCachedUser();
    if (!cachedUser && canProbeServerSession()) return 'progress';
    return cachedUser ? 'progress' : 'auth';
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
        setErrorDetail(payload?.message || '无法验证当前登录会话，请重试');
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
  }, [query.valid, query.reason, from.pathname, from.search]);

  useEffect(() => {
    if (status !== 'upgrade') return undefined;
    let cancelled = false;
    setEligiblePlans(null);
    enterpriseFetch('/api/beeftv/membership', { expireOnUnauthorized: false })
      .then((res) => res.json().catch(() => null))
      .then((payload) => {
        if (cancelled) return;
        const plans = payload?.data?.plans;
        if (Array.isArray(plans)) {
          setEligiblePlans(plans.filter((p) => p?.enabled !== false && Boolean(p?.web_access_enabled)));
        } else {
          setEligiblePlans([]);
        }
      })
      .catch(() => {
        if (!cancelled) setEligiblePlans([]);
      });
    return () => {
      cancelled = true;
    };
  }, [status]);

  const approve = async () => {
    if (!query.valid || approving) return;
    setApproving(true);
    try {
      const response = await enterpriseFetch('/api/oauth/web/authorize', {
        method: 'POST',
        body: JSON.stringify({
          client_id: query.clientId,
          redirect_uri: query.redirectUri,
          code_challenge: query.codeChallenge,
          code_challenge_method: query.codeChallengeMethod,
          state: query.state,
        }),
        expireOnUnauthorized: false,
      });
      if (response.status === 401) {
        handleUnauthorized();
        return;
      }
      const payload = await response.json().catch(() => ({}));
      clearAuthReturnTo(globalThis.window?.sessionStorage);
      if (response.status === 403 && (payload?.code === 'web_membership_required' || payload?.error === 'web_membership_required')) {
        setErrorDetail('');
        setStatus('upgrade');
        return;
      }
      if (!response.ok || !payload?.code || !payload?.redirect_uri) {
        setErrorDetail(payload?.message || '');
        setStatus('error');
        return;
      }
      redirectTo(buildWebOAuthCallbackURL(payload));
    } catch {
      clearAuthReturnTo(globalThis.window?.sessionStorage);
      setStatus('error');
    } finally {
      setApproving(false);
    }
  };

  const cancel = () => {
    clearAuthReturnTo(globalThis.window?.sessionStorage);
    setStatus('denied');
  };

  const copy = COPY[status] || COPY.error;

  return (
    <GlobalAuthFrame
      mode={status === 'auth' ? 'auth' : 'consent'}
      heroVariant='web'
      title={t(isBeefTVSite() && status === 'auth' ? '先登录 BeefTV' : copy.title)}
      body={t(copy.lead)}
    >
      <EnterpriseWebConsentBody
        status={status}
        redirectHost={query.valid ? query.redirectHost : ''}
        account={account}
        errorDetail={errorDetail}
        approving={approving}
        onApprove={approve}
        onCancel={cancel}
        eligiblePlans={eligiblePlans}
        from={from}
        t={t}
      />
    </GlobalAuthFrame>
  );
}
