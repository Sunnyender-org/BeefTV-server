import React, { lazy, Suspense, useCallback, useContext, useEffect, useState } from 'react';
import {
  Routes,
  Route,
  Navigate,
  Link,
  useLocation,
  useNavigate,
} from 'react-router-dom';
import { LocaleProvider } from '@douyinfe/semi-ui';
import zh_CN from '@douyinfe/semi-ui/lib/es/locale/source/zh_CN';
import en_US from '@douyinfe/semi-ui/lib/es/locale/source/en_US';
import { ToastContainer } from 'react-toastify';
import { Menu, X } from 'lucide-react';
import { UserContext } from '../../context/User';
import { StatusContext } from '../../context/Status';
import i18n from '../../i18n/i18n';
import GlobalBrandMark, { BrandHomeLink } from './EnterpriseBrandMark';
import {
  isBeefTVGlobalHost,
  isBeefTVSite,
  siteBrand,
  beefTVDocsUrl,
  beefTVRouteRedirect,
} from '../../helpers/site-brand';
import { seoPolicyForPath } from '../../helpers/seo-policy';
import PublicHeader from './Overseas/GlobalPublicHeader';
import PublicFooter from './Overseas/GlobalPublicFooter';
import CampaignBanner from './CampaignBanner';
import Sidebar from './Overseas/SiderBar';
import RouteErrorBoundary from './RouteErrorBoundary';
import { API } from './Overseas/runtime';
import {
  AdminRoute,
  AuthRedirect,
  PrivateRoute,
  RootRoute,
} from '../../helpers/auth';
import {
  clearLocalSessionUser,
  readCachedUser,
} from '../../helpers/user-session';
import { setStatusData } from '../../helpers/data';
import '../../styles/global-site.css';
import '../GlobalConsole/global-console.css';
import './enterprise-shell.css';
import './workspace-typography.css';
import './workspace-components.css';
import { useTranslation } from 'react-i18next';

const Dashboard = lazy(() => import('./Overseas/index'));
const Keys = lazy(() => import('./Overseas/GlobalApiKeys'));
const Usage = lazy(() => import('./Overseas/GlobalUsage'));
const Billing = lazy(() => import('./Overseas/GlobalTopUp'));
const Membership = lazy(() => import('./Overseas/GlobalMembershipTeam'));

function LegacyMembershipRedirect() {
  const location = useLocation();
  const params = new URLSearchParams(location.search || '');
  const tab = params.get('tab');
  params.delete('tab');
  const nextSearch = params.toString();
  const targetPath = tab === 'team' ? '/console/team' : '/console/cloud-space';
  return <Navigate to={{ pathname: targetPath, search: nextSearch ? `?${nextSearch}` : '' }} replace />;
}
const Invitation = lazy(() => import('./Overseas/GlobalInvitation'));
const Pricing = lazy(() => import('./Overseas/GlobalPricing'));
const Task = lazy(() => import('./Overseas/GlobalTask'));
const Compute = lazy(() => import('./Overseas/GlobalCompute'));
const Channel = lazy(() => import('../Channel'));
const Concurrency = lazy(() => import('../Concurrency'));
const User = lazy(() => import('../User'));
const Model = lazy(() => import('../Model'));
const ModelDeployment = lazy(() => import('../ModelDeployment'));
const Redemption = lazy(() => import('../Redemption'));
const Business = lazy(() => import('../Business'));
const RiskControl = lazy(() => import('../RiskControl'));
const Subscription = lazy(() => import('../Subscription'));
const Setting = lazy(() => import('../Setting'));
const AdminData = lazy(() => import('../AdminData'));
const AdminShowcase = lazy(() => import('../AdminShowcase'));
const AdminLog = lazy(() => import('../Log'));
const AdminTask = lazy(() => import('../Task'));
const AdminTopUp = lazy(() => import('../TopUp'));
const Login = lazy(() => import('./Overseas/LoginForm'));
const Register = lazy(() => import('./Overseas/RegisterForm'));
const Reset = lazy(() => import('./Overseas/PasswordResetForm'));
const ResetConfirm = lazy(() => import('./Overseas/PasswordResetConfirm'));
const OAuthCallback = lazy(() => import('./Overseas/OAuth2Callback'));
const UserAgreement = lazy(() => import('../UserAgreement'));
const PrivacyPolicy = lazy(() => import('../PrivacyPolicy'));
const Account = lazy(() => import('./Overseas/PersonalSetting'));
const EnterpriseDesktopAuth = lazy(() => import('./EnterpriseDesktopAuth'));
const EnterpriseWebAuth = lazy(() => import('./EnterpriseWebAuth'));
const SkillHub = lazy(() => import('../SkillHub/SkillHub'));

function PageLoading() {
  const { t } = useTranslation();
  return (
    <p role='status' className='enterprise-page-loading'>
      <span className='workspace-loading-spinner' aria-hidden='true' />
      {t('加载中...')}
    </p>
  );
}

export function Brand() {
  const { t } = useTranslation();
  return (
    <BrandHomeLink className='global-public-header-brand'>
      <GlobalBrandMark />
      <span>{siteBrand().name}</span>
    </BrandHomeLink>
  );
}
function Shell({ children }) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const location = useLocation();
  useEffect(() => {
    document.body.classList.add('beeftv-workspace-active');
    return () => document.body.classList.remove('beeftv-workspace-active');
  }, []);
  useEffect(() => {
    setOpen(false);
    window.scrollTo(0, 0);
  }, [location.pathname]);
  return (
    <div className='enterprise-shell beeftv-workspace'>
      <header className='enterprise-mobile'>
        <Brand />
        <button aria-label={t('展开导航')} onClick={() => setOpen(!open)}>
          {open ? <X /> : <Menu />}
        </button>
      </header>
      {open && (
        <button
          className='enterprise-nav-backdrop'
          aria-label={t('关闭导航')}
          onClick={() => setOpen(false)}
        />
      )}
      <aside className={'enterprise-rail ' + (open ? 'is-open' : '')}>
        <Sidebar onNavigate={() => setOpen(false)} />
      </aside>
      <div className='enterprise-main'>
        <div className='workspace-page-transition' key={location.pathname}>
          <RouteErrorBoundary resetKey={location.pathname}>
            {children}
          </RouteErrorBoundary>
        </div>
      </div>
    </div>
  );
}
function EnterpriseNotice({ title, copy, children }) {
  return (
    <main className='enterprise-notice'>
      <h1>{title}</h1>
      <p>{copy}</p>
      <div className='enterprise-notice-actions'>{children}</div>
    </main>
  );
}
function PublicPage({ children }) {
  const location = useLocation();
  return (
    <>
      <PublicHeader pathname={location.pathname} />
      {children}
      <PublicFooter />
    </>
  );
}
function BrandRedirect({ to }) {
  useEffect(() => {
    if (to === '/help') window.location.replace(to);
  }, [to]);
  return to === '/help' ? null : <Navigate to={to} replace />;
}
function ModelsGate() {
  const [userState] = useContext(UserContext);
  const role = userState?.user?.role;
  return typeof role === 'number' && role >= 10 ? <Model /> : <Pricing />;
}

export default function EnterpriseApp() {
  const { t } = useTranslation();
  const [userState, setUserState] = useState(() => ({
    user: readCachedUser(),
  }));
  const [statusState, setStatusState] = useState({ status: {} });
  const [error, setError] = useState('');
  const navigate = useNavigate();
  const location = useLocation();
  const brandRedirect = beefTVRouteRedirect(location.pathname);
  useEffect(() => {
    if (
      isBeefTVSite() ||
      document.title === 'BeefAPI' ||
      document.title === ''
    ) {
      document.title = siteBrand().title;
    }
    if (isBeefTVSite()) {
      document.body.classList.add('beeftv-site-app');
      document
        .querySelectorAll('link[rel="icon"], link[rel="apple-touch-icon"]')
        .forEach((icon) => {
          icon.href = siteBrand().logo;
          icon.type = 'image/svg+xml';
        });
    }
    document.body.classList.add('global-site-app', 'enterprise-site-app');
    const isGlobal = isBeefTVGlobalHost();
    i18n.changeLanguage(isGlobal ? 'en' : 'zh');
    document.documentElement.lang = isGlobal ? 'en' : 'zh-CN';
    API.get('/api/status')
      .then((r) => {
        const statusData = r.data?.data;
        // Older mock sessions cached the literal string "undefined" as chats.
        if (statusData?.local_ui_preview && localStorage.getItem('chats') === 'undefined') {
          localStorage.setItem('chats', '[]');
        }
        if (statusData && typeof statusData === 'object') {
          try {
            setStatusData({
              ...statusData,
              chats: Array.isArray(statusData.chats) ? statusData.chats : [],
            });
          } catch {
            // Ignore storage errors in restricted browser contexts.
          }
        }
        setStatusState({ status: statusData || {} });
      })
      .catch((e) => setError(e.message));
    return () =>
      document.body.classList.remove(
        'global-site-app',
        'enterprise-site-app',
        'beeftv-site-app',
      );
  }, []);
  useEffect(() => {
    if (!isBeefTVSite()) return undefined;
    const policy = seoPolicyForPath(location.pathname);
    let canonicalEl = document.head.querySelector('link[rel="canonical"]');
    if (policy.canonical) {
      if (!canonicalEl) {
        canonicalEl = document.createElement('link');
        canonicalEl.setAttribute('rel', 'canonical');
        document.head.appendChild(canonicalEl);
      }
      canonicalEl.setAttribute('href', policy.canonical);
    } else if (canonicalEl) {
      canonicalEl.remove();
    }

    let robotsEl = document.head.querySelector('meta[name="robots"]');
    if (policy.robots) {
      if (!robotsEl) {
        robotsEl = document.createElement('meta');
        robotsEl.setAttribute('name', 'robots');
        document.head.appendChild(robotsEl);
      }
      robotsEl.setAttribute('content', policy.robots);
    } else if (robotsEl) {
      robotsEl.remove();
    }

    if (policy.title) {
      document.title = policy.title;
      return () => {
        document.title = siteBrand().title;
      };
    }
    return undefined;
  }, [location.pathname]);
  useEffect(() => {
    // Another tab can switch the shared cookie. Discard the old account's page state too.
    const syncIdentity = () => {
      if (readCachedUser()?.id !== userState.user?.id) window.location.reload();
    };
    const onStorage = (event) => {
      if (event.key === 'user' || event.key === null) syncIdentity();
    };
    window.addEventListener('storage', onStorage);
    window.addEventListener('focus', syncIdentity);
    return () => {
      window.removeEventListener('storage', onStorage);
      window.removeEventListener('focus', syncIdentity);
    };
  }, [userState.user?.id]);
  const userDispatch = useCallback(
    (action) => {
      if (action.type === 'logout') {
        clearLocalSessionUser();
        setUserState({ user: null });
        if (!action.skipNavigate) {
          navigate('/login', { replace: true });
        }
      } else if (action.type === 'login') {
        setUserState({ user: action.payload });
      }
    },
    [navigate],
  );
  const statusDispatch = (action) => setStatusState({ status: action.payload });
  const gated = (page) => (
    <PrivateRoute>
      <Shell>
        <Suspense fallback={<PageLoading />}>{page}</Suspense>
      </Shell>
    </PrivateRoute>
  );
  const adminGated = (page) => (
    <AdminRoute>
      <Shell>
        <Suspense fallback={<PageLoading />}>{page}</Suspense>
      </Shell>
    </AdminRoute>
  );
  const rootGated = (page) => (
    <RootRoute>
      <Shell>
        <Suspense fallback={<PageLoading />}>{page}</Suspense>
      </Shell>
    </RootRoute>
  );
  const hideCampaignBanner =
    location.pathname === '/oauth/web/authorize' ||
    location.pathname === '/desktop-auth';
  return (
    <LocaleProvider locale={isBeefTVGlobalHost() ? en_US : zh_CN}>
      <UserContext.Provider value={[userState, userDispatch]}>
        <StatusContext.Provider value={[statusState, statusDispatch]}>
          <div className='enterprise-app'>
            {isBeefTVSite() && !hideCampaignBanner && <CampaignBanner />}
            {error && !userState.user && !location.pathname.startsWith('/skills') && <p role='alert'>{error}</p>}
            {brandRedirect ? (
              <BrandRedirect to={brandRedirect} />
            ) : (
              <RouteErrorBoundary resetKey={location.pathname}>
                <Suspense fallback={<PageLoading />}>
                  <Routes>
                  <Route
                    path='/'
                    element={
                      isBeefTVSite() ? (
                        <Navigate to='/console' replace />
                      ) : (
                        <Navigate to='/console' replace />
                      )
                    }
                  />
                  <Route
                    path='/login'
                    element={
                      <AuthRedirect fallback='/console'>
                        <Login />
                      </AuthRedirect>
                    }
                  />
                  <Route path='/skills/*' element={<SkillHub />} />
                  <Route
                    path='/desktop-auth'
                    element={<EnterpriseDesktopAuth />}
                  />
                  <Route
                    path='/oauth/web/authorize'
                    element={<EnterpriseWebAuth />}
                  />
                  <Route
                    path='/oauth/google'
                    element={<OAuthCallback type='google' />}
                  />
                  <Route
                    path='/register'
                    element={
                      <AuthRedirect fallback='/console'>
                        <Register />
                      </AuthRedirect>
                    }
                  />
                  <Route path='/reset' element={<Reset />} />
                  <Route path='/user/reset' element={<ResetConfirm />} />
                  <Route path='/console' element={gated(<Dashboard />)} />
                  <Route path='/console/token' element={gated(<Keys requestedTeamId={new URLSearchParams(location.search).get('createForTeam')} />)} />
                  <Route
                    path='/token'
                    element={<Navigate to='/console/token' replace />}
                  />
                  <Route path='/console/log' element={gated(<Usage />)} />
                  <Route path='/console/task' element={gated(<Task />)} />
                  <Route path='/task' element={gated(<Task />)} />
                  <Route path='/console/compute' element={gated(<Compute />)} />
                  <Route
                    path='/compute'
                    element={<Navigate to='/console/compute' replace />}
                  />
                  <Route path='/console/topup' element={gated(<Billing />)} />
                  <Route path='/console/cloud-space' element={gated(<Membership pageMode='cloud_space' />)} />
                  <Route path='/cloud-space' element={gated(<Membership pageMode='cloud_space' />)} />
                  <Route path='/console/team' element={gated(<Membership pageMode='team' />)} />
                  <Route path='/team' element={gated(<Membership pageMode='team' />)} />
                  <Route path='/console/membership' element={gated(<LegacyMembershipRedirect />)} />
                  <Route path='/membership' element={gated(<LegacyMembershipRedirect />)} />
                  <Route
                    path='/console/invitation'
                    element={gated(<Invitation />)}
                  />
                  <Route
                    path='/invitation'
                    element={gated(<Invitation />)}
                  />
                  <Route path='/console/pricing' element={gated(<Pricing allowAdminEdit />)} />
                  <Route
                    path='/console/models'
                    element={gated(<ModelsGate />)}
                  />
                  <Route path='/models' element={gated(<ModelsGate />)} />
                  <Route
                    path='/console/channel'
                    element={adminGated(<Channel />)}
                  />
                  <Route path='/channel' element={adminGated(<Channel />)} />
                  <Route
                    path='/console/concurrency'
                    element={adminGated(<Concurrency />)}
                  />
                  <Route path='/concurrency' element={adminGated(<Concurrency />)} />
                  <Route path='/console/user' element={adminGated(<User />)} />
                  <Route path='/user' element={adminGated(<User />)} />
                  <Route
                    path='/console/deployment'
                    element={adminGated(<ModelDeployment />)}
                  />
                  <Route
                    path='/deployment'
                    element={adminGated(<ModelDeployment />)}
                  />
                  <Route
                    path='/console/redemption'
                    element={adminGated(<Redemption />)}
                  />
                  <Route
                    path='/redemption'
                    element={adminGated(<Redemption />)}
                  />
                  <Route
                    path='/console/business/*'
                    element={adminGated(<Business />)}
                  />
                  <Route
                    path='/business/*'
                    element={adminGated(<Business />)}
                  />
                  <Route
                    path='/console/risk/*'
                    element={adminGated(<RiskControl />)}
                  />
                  <Route
                    path='/risk/*'
                    element={adminGated(<RiskControl />)}
                  />
                  <Route
                    path='/console/subscription'
                    element={adminGated(<Subscription />)}
                  />
                  <Route
                    path='/subscription'
                    element={adminGated(<Subscription />)}
                  />
                  <Route
                    path='/console/admin/data'
                    element={adminGated(<AdminData />)}
                  />
                  <Route
                    path='/console/admin/showcase'
                    element={adminGated(<AdminShowcase />)}
                  />
                  <Route
                    path='/console/admin/log'
                    element={adminGated(<AdminLog />)}
                  />
                  <Route
                    path='/console/admin/task'
                    element={adminGated(<AdminTask />)}
                  />
                  <Route
                    path='/console/admin/topup'
                    element={adminGated(<AdminTopUp />)}
                  />
                  <Route
                    path='/console/setting'
                    element={rootGated(<Setting />)}
                  />
                  <Route path='/setting' element={rootGated(<Setting />)} />
                  <Route
                    path='/forbidden'
                    element={<Navigate to='/console' replace />}
                  />
                  <Route
                    path='/pricing'
                    element={
                      <PublicPage>
                        <Pricing />
                      </PublicPage>
                    }
                  />
                  <Route path='/console/account' element={gated(<Account />)} />
                  <Route
                    path='/console/personal'
                    element={gated(<Account />)}
                  />
                  <Route path='/console/docs/*' element={<BrandRedirect to='/help' />} />
                  <Route path='/docs/*' element={<BrandRedirect to='/help' />} />
                  <Route
                    path='/terms'
                    element={
                      isBeefTVSite() ? (
                        <Navigate to='/user-agreement' replace />
                      ) : (
                        <PublicPage>
                          <UserAgreement />
                        </PublicPage>
                      )
                    }
                  />
                  <Route
                    path='/user-agreement'
                    element={
                      <PublicPage>
                        <UserAgreement />
                      </PublicPage>
                    }
                  />
                  <Route
                    path='/privacy'
                    element={
                      isBeefTVSite() ? (
                        <Navigate to='/privacy-policy' replace />
                      ) : (
                        <PublicPage>
                          <PrivacyPolicy />
                        </PublicPage>
                      )
                    }
                  />
                  <Route
                    path='/privacy-policy'
                    element={
                      <PublicPage>
                        <PrivacyPolicy />
                      </PublicPage>
                    }
                  />
                  <Route
                    path='/status'
                    element={
                      <PublicPage>
                        <Navigate to='/console' replace />
                      </PublicPage>
                    }
                  />
                  <Route
                    path='/console/status'
                    element={gated(<Navigate to='/console' replace />)}
                  />
                  <Route
                    path='*'
                    element={
                      <PublicPage>
                        <EnterpriseNotice
                          title={t('页面不存在')}
                          copy={t('地址可能输错了，或者页面已经移动。')}
                        >
                          <Link className='global-button' to='/'>
                            {t('返回首页')}
                          </Link>
                          {isBeefTVSite() ? (
                            isBeefTVGlobalHost() ? (
                              <a
                                className='global-button secondary'
                                href={beefTVDocsUrl()}
                                target='_blank'
                                rel='noopener noreferrer'
                              >
                                {t('用户使用指南')}
                              </a>
                            ) : (
                              <a className='global-button secondary' href='/help'>
                                {t('使用帮助')}
                              </a>
                            )
                          ) : (
                            <Link
                              className='global-button secondary'
                              to='/docs'
                            >
                              {t('开发文档')}
                            </Link>
                          )}
                        </EnterpriseNotice>
                      </PublicPage>
                    }
                  />
                </Routes>
                </Suspense>
              </RouteErrorBoundary>
            )}
            <ToastContainer position='top-center' />
          </div>
        </StatusContext.Provider>
      </UserContext.Provider>
    </LocaleProvider>
  );
}
