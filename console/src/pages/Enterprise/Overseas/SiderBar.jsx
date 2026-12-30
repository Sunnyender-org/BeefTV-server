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

import React, { useContext, useEffect, useMemo, useRef, useState } from 'react';
import Avatar from 'boring-avatars';
import { Link, useLocation, useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { getLucideIcon } from '../../../helpers/navigation-icons.jsx';
import { ChevronLeft } from 'lucide-react';
import { useSidebarCollapsed } from '../../../hooks/common/useSidebarCollapsed.js';
import { useSidebar } from './useSidebar.js';
import { useMinimumLoadingTime } from '../../../hooks/common/useMinimumLoadingTime.js';
import { isAdmin, isRoot, showError } from '../../../helpers/utils.jsx';
import SkeletonWrapper from '../../../components/layout/components/SkeletonWrapper.jsx';
import { ONLINE_EXPERIENCE_PATH } from '../../../constants';
import { isGlobalSiteHost } from './site-context';
import { appendGlobalStatusWorkspaceItem } from '../../../helpers/global-status.js';
import { UserContext } from '../../../context/User';
import GlobalDocsLink from './GlobalDocsLink';
import EnterpriseContact from '../EnterpriseContact';
import GlobalBrandMark, { BrandHomeLink } from '../EnterpriseBrandMark.jsx';
import {
  isBeefTVGlobalHost,
  isBeefTVSite,
  siteBrand,
  accountLabel,
  visibleBrandNavigation,
} from '../../../helpers/site-brand';
import { performServerLogout } from '../../../helpers/user-session';
import { API } from './runtime';

import { Nav, Divider, Button } from '@douyinfe/semi-ui';

const routerMap = {
  home: '/',
  channel: '/console/channel',
  concurrency: '/console/concurrency',
  risk: '/console/risk',
  token: '/console/token',
  redemption: '/console/redemption',
  topup: '/console/topup',
  membership: '/console/membership',
  cloud_space: '/console/cloud-space',
  team: '/console/team',
  user: '/console/user',
  subscription: '/console/subscription',
  business: '/console/business',
  admin_data: '/console/admin/data',
  admin_showcase: '/console/admin/showcase',
  admin_log: '/console/admin/log',
  admin_task: '/console/admin/task',
  admin_topup: '/console/admin/topup',
  log: '/console/log',
  midjourney: '/console/midjourney',
  setting: '/console/setting',
  detail: '/console',
  pricing: '/pricing',
  task: '/console/task',
  compute: '/console/compute',
  models: '/console/models',
  deployment: '/console/deployment',
  // 「在线体验」指向 /chat。/console/playground 仍可达，给调试用。
  playground: ONLINE_EXPERIENCE_PATH,
  personal: '/console/personal',
  invitation: '/console/invitation',
  status: '/console/status',
};

const analyticsEntryMap = {
  detail: 'console_dashboard',
  token: 'api_key',
  log: 'usage_logs',
  topup: 'topup',
  membership: 'membership',
  cloud_space: 'cloud_space',
  team: 'team',
  invitation: 'invitation',
  subscription: 'subscription_admin',
  business: 'business_review',
  admin_data: 'admin_data_overview',
  admin_showcase: 'admin_showcase_catalog',
  admin_log: 'admin_usage_logs',
  admin_task: 'admin_task_logs',
  admin_topup: 'admin_topup_orders',
  concurrency: 'admin_concurrency',
  risk: 'risk_control',
  playground: 'online_experience',
  pricing: 'pricing',
  home: 'home',
  task: 'task_logs',
  compute: 'compute_status',
};

const IS_GLOBAL_HOST = isBeefTVGlobalHost();
const GLOBAL_SIDEBAR_COPY = IS_GLOBAL_HOST
  ? {
      brand: 'BeefAPI',
      dashboard: 'Overview',
      apiKeys: 'API Keys',
      usage: 'Usage',
      account: 'Account',
      accountMenu: 'Account Menu',
      billing: 'Billing',
      membership: 'Membership & Team',
      cloudSpace: 'Cloud Space',
      team: 'Team',
      invite: 'Invites',
      pricing: 'Models & Pricing',
      docs: 'Docs',
      status: 'Status',
      signOut: 'Sign out',
      task: 'Tasks',
      compute: 'Deployments',
    }
  : {
      brand: 'BeefAPI',
      dashboard: '概览',
      apiKeys: 'API Key',
      usage: '用量记录',
      account: '账号设置',
      accountMenu: '账号菜单',
      billing: '余额充值',
      membership: '会员与团队',
      cloudSpace: '云空间同步',
      team: '团队协作',
      invite: '邀请',
      pricing: '模型与价格',
      docs: '开发文档',
      status: '服务状态',
      signOut: '退出登录',
      task: '任务日志',
      compute: '自部署模型',
    };

// Console-hosted copies of the public pages so the sidebar stays in place.
const GLOBAL_CONSOLE_ROUTES = {
  topup: '/console/topup',
  membership: '/console/membership',
  cloudSpace: '/console/cloud-space',
  team: '/console/team',
  invitation: '/console/invitation',
  pricing: '/console/pricing',
  compute: '/console/compute',
  docs: '/console/docs',
};

const BEEFTV_WORKSPACE_ORDER = [
  'detail', 'topup', 'log', 'task', 'pricing', 'compute', 'cloud_space', 'team', 'invitation', 'token',
];

const GLOBAL_AVATAR_COLORS = [
  '#1D2430',
  '#33415C',
  '#3F5FD7',
  '#8FA3C8',
  '#2F7A54',
];

const SiderBar = ({ onNavigate = () => {} }) => {
  const { t } = useTranslation();
  const fixedExpanded = isBeefTVSite();
  const [collapsed, toggleCollapsed] = useSidebarCollapsed({ fixedExpanded });
  const {
    isModuleVisible,
    hasSectionVisibleModules,
    loading: sidebarLoading,
  } = useSidebar();

  const showSkeleton = useMinimumLoadingTime(sidebarLoading, 200);

  const [selectedKeys, setSelectedKeys] = useState(['home']);
  const [chatItems, setChatItems] = useState([]);
  const [openedKeys, setOpenedKeys] = useState([]);
  const location = useLocation();
  const navigate = useNavigate();
  const [userState, userDispatch] = useContext(UserContext);
  const sessionRole = userState?.user?.role;
  const hasAdminRole = typeof sessionRole === 'number' ? sessionRole >= 10 : isAdmin();
  const hasRootRole = typeof sessionRole === 'number' ? sessionRole >= 100 : isRoot();
  const [routerMapState, setRouterMapState] = useState(routerMap);
  const globalAccountDetailsRef = useRef(null);
  const globalSite = isGlobalSiteHost();
  const navigationCollapsed = collapsed;

  const workspaceItems = useMemo(() => {
    const items = [
      {
        text: fixedExpanded ? (IS_GLOBAL_HOST ? GLOBAL_SIDEBAR_COPY.dashboard : '账户概览') : globalSite ? GLOBAL_SIDEBAR_COPY.dashboard : t('数据看板'),
        itemKey: 'detail',
        to: '/detail',
        className:
          globalSite || localStorage.getItem('enable_data_export') === 'true'
            ? ''
            : 'tableHiddle',
      },
      {
        text: globalSite ? GLOBAL_SIDEBAR_COPY.apiKeys : t('令牌管理'),
        itemKey: 'token',
        to: '/console/token',
      },
      ...(globalSite
        ? [
            {
              text: GLOBAL_SIDEBAR_COPY.billing,
              itemKey: 'topup',
              to: GLOBAL_CONSOLE_ROUTES.topup,
            },
            ...(fixedExpanded
              ? [
                  {
                    text: GLOBAL_SIDEBAR_COPY.cloudSpace,
                    itemKey: 'cloud_space',
                    to: GLOBAL_CONSOLE_ROUTES.cloudSpace,
                  },
                  {
                    text: GLOBAL_SIDEBAR_COPY.team,
                    itemKey: 'team',
                    to: GLOBAL_CONSOLE_ROUTES.team,
                  },
                ]
              : [
                  {
                    text: GLOBAL_SIDEBAR_COPY.membership,
                    itemKey: 'membership',
                    to: GLOBAL_CONSOLE_ROUTES.membership,
                  },
                ]),
            {
              text: fixedExpanded ? (IS_GLOBAL_HOST ? GLOBAL_SIDEBAR_COPY.invite : '邀请有礼') : GLOBAL_SIDEBAR_COPY.invite,
              itemKey: 'invitation',
              to: GLOBAL_CONSOLE_ROUTES.invitation,
            },
          ]
        : []),
      {
        text: globalSite ? GLOBAL_SIDEBAR_COPY.usage : t('使用日志'),
        itemKey: 'log',
        to: '/log',
      },
      {
        text: globalSite ? GLOBAL_SIDEBAR_COPY.task : t('任务日志'),
        itemKey: 'task',
        to: '/console/task',
      },
      ...(globalSite
        ? [
            {
              text: GLOBAL_SIDEBAR_COPY.compute,
              itemKey: 'compute',
              to: GLOBAL_CONSOLE_ROUTES.compute,
            },
          ]
        : []),
    ];

    // 根据配置过滤项目
    const filteredItems = items.filter((item) => {
      if (
        globalSite &&
        (item.itemKey === 'token' ||
          item.itemKey === 'topup' ||
          item.itemKey === 'membership' ||
          item.itemKey === 'cloud_space' ||
          item.itemKey === 'team' ||
          item.itemKey === 'invitation' ||
          item.itemKey === 'task' ||
          item.itemKey === 'compute')
      )
        return true;
      const configVisible = isModuleVisible('console', item.itemKey);
      return configVisible;
    });

    if (!globalSite) return filteredItems;
    const globalItems = [
      ...visibleBrandNavigation(
        appendGlobalStatusWorkspaceItem(filteredItems),
      ).map((item) =>
        item.itemKey === 'status'
          ? { ...item, text: GLOBAL_SIDEBAR_COPY.status }
          : item,
      ),
      {
        text: GLOBAL_SIDEBAR_COPY.pricing,
        itemKey: 'pricing',
        to: GLOBAL_CONSOLE_ROUTES.pricing,
      },
    ];
    if (!fixedExpanded) return globalItems;

    return [
      ...BEEFTV_WORKSPACE_ORDER.flatMap(key => globalItems.filter(item => item.itemKey === key)),
      ...globalItems.filter(item => !BEEFTV_WORKSPACE_ORDER.includes(item.itemKey)),
    ];
  }, [
    fixedExpanded,
    localStorage.getItem('enable_data_export'),
    localStorage.getItem('enable_drawing'),
    t,
    globalSite,
    isModuleVisible,
  ]);

  const financeItems = useMemo(() => {
    const items = [
      {
        text: globalSite ? GLOBAL_SIDEBAR_COPY.billing : t('账户充值'),
        itemKey: 'topup',
        to: '/topup',
      },
      {
        text: t('会员订阅'),
        itemKey: 'membership',
        to: '/membership',
      },
      {
        text: t('邀请中心'),
        itemKey: 'invitation',
        to: '/invitation',
      },
    ];

    // 根据配置过滤项目
    const filteredItems = items.filter((item) => {
      if (globalSite && item.itemKey !== 'topup') return false;
      const configVisible = isModuleVisible('personal', item.itemKey);
      return configVisible;
    });

    return globalSite ? [] : filteredItems;
  }, [globalSite, t, isModuleVisible]);

  const adminItems = useMemo(() => {
    const items = [
      {
        text: t('数据概览'),
        itemKey: 'admin_data',
        to: '/console/admin/data',
        className: hasAdminRole ? '' : 'tableHiddle',
      },
      {
        text: t('案例墙管理'),
        itemKey: 'admin_showcase',
        to: '/console/admin/showcase',
        className: hasAdminRole ? '' : 'tableHiddle',
      },
      {
        text: t('渠道管理'),
        itemKey: 'channel',
        to: '/channel',
        className: hasAdminRole ? '' : 'tableHiddle',
      },
      {
        text: t('并发管理'),
        itemKey: 'concurrency',
        to: '/console/concurrency',
        className: hasAdminRole ? '' : 'tableHiddle',
      },
      {
        text: t('风控管理'),
        itemKey: 'risk',
        to: '/risk',
        className: hasAdminRole ? '' : 'tableHiddle',
      },
      {
        text: isBeefTVSite() ? (IS_GLOBAL_HOST ? 'Membership & Cloud Sync' : '会员与云同步') : t('订阅管理'),
        itemKey: 'subscription',
        to: '/subscription',
        className: hasAdminRole ? '' : 'tableHiddle',
      },
      {
        text: t('经营复盘'),
        itemKey: 'business',
        to: '/business',
        className: hasAdminRole ? '' : 'tableHiddle',
      },
      {
        text: t('全站日志'),
        itemKey: 'admin_log',
        to: '/console/admin/log',
        className: hasAdminRole ? '' : 'tableHiddle',
      },
      {
        text: t('全站任务'),
        itemKey: 'admin_task',
        to: '/console/admin/task',
        className: hasAdminRole ? '' : 'tableHiddle',
      },
      {
        text: t('支付订单'),
        itemKey: 'admin_topup',
        to: '/console/admin/topup',
        className: hasAdminRole ? '' : 'tableHiddle',
      },
      {
        text: t('模型管理'),
        itemKey: 'models',
        to: '/console/models',
        className: hasAdminRole ? '' : 'tableHiddle',
      },
      {
        text: t('模型部署'),
        itemKey: 'deployment',
        to: '/deployment',
        className: hasAdminRole ? '' : 'tableHiddle',
      },
      {
        text: t('兑换码管理'),
        itemKey: 'redemption',
        to: '/redemption',
        className: hasAdminRole ? '' : 'tableHiddle',
      },
      {
        text: t('用户管理'),
        itemKey: 'user',
        to: '/user',
        className: hasAdminRole ? '' : 'tableHiddle',
      },
      {
        text: t('系统设置'),
        itemKey: 'setting',
        to: '/setting',
        className: hasRootRole ? '' : 'tableHiddle',
      },
    ];

    // 根据配置过滤项目
    const filteredItems = items.filter((item) => {
      const configVisible = isModuleVisible('admin', item.itemKey);
      return configVisible;
    });

    return filteredItems;
  }, [hasAdminRole, hasRootRole, t, isModuleVisible]);

  const chatMenuItems = useMemo(() => {
    const items = [
      {
        text: t('操练场'),
        itemKey: 'playground',
        // 直接进 /chat，不绕 /console/playground
        to: ONLINE_EXPERIENCE_PATH,
      },
    ];

    // 根据配置过滤项目
    const filteredItems = items.filter((item) => {
      const configVisible = isModuleVisible('chat', item.itemKey);
      return configVisible;
    });

    return filteredItems;
  }, [chatItems, t, isModuleVisible]);

  // 更新路由映射，添加聊天路由
  const updateRouterMapWithChats = (chats) => {
    const newRouterMap = { ...routerMap };

    if (Array.isArray(chats) && chats.length > 0) {
      for (let i = 0; i < chats.length; i++) {
        newRouterMap['chat' + i] = '/console/chat/' + i;
      }
    }

    setRouterMapState(newRouterMap);
    return newRouterMap;
  };

  // 加载聊天项
  useEffect(() => {
    let chats = localStorage.getItem('chats');
    if (chats) {
      try {
        chats = JSON.parse(chats);
        if (Array.isArray(chats)) {
          let chatItems = [];
          for (let i = 0; i < chats.length; i++) {
            let shouldSkip = false;
            let chat = {};
            for (let key in chats[i]) {
              let link = chats[i][key];
              if (typeof link !== 'string') continue; // 确保链接是字符串
              if (link.startsWith('fluent') || link.startsWith('ccswitch')) {
                shouldSkip = true;
                break;
              }
              chat.text = key;
              chat.itemKey = 'chat' + i;
              chat.to = '/console/chat/' + i;
            }
            if (shouldSkip || !chat.text) continue; // 避免推入空项
            chatItems.push(chat);
          }
          setChatItems(chatItems);
          updateRouterMapWithChats(chats);
        }
      } catch (e) {
        showError('聊天数据解析失败');
      }
    }
  }, []);

  // 根据当前路径设置选中的菜单项
  useEffect(() => {
    const rawPath = location.pathname;
    const currentPath = rawPath.length > 1 ? rawPath.replace(/\/+$/, '') : rawPath;
    let matchingKey = Object.keys(routerMapState).find(
      (key) => routerMapState[key] === currentPath,
    );

    if (!matchingKey && currentPath === '/task') {
      matchingKey = 'task';
    }
    if (!matchingKey && (currentPath === '/membership' || currentPath === '/cloud-space')) {
      matchingKey = fixedExpanded ? 'cloud_space' : 'membership';
    }
    if (!matchingKey && currentPath === '/team') {
      matchingKey = 'team';
    }
    if (!matchingKey && currentPath === GLOBAL_CONSOLE_ROUTES.pricing) {
      matchingKey = 'pricing';
    }
    if (!matchingKey && currentPath.startsWith(GLOBAL_CONSOLE_ROUTES.docs)) {
      matchingKey = 'docs';
    }
    if (!matchingKey && currentPath.startsWith('/console/business/')) {
      matchingKey = 'business';
    }
    if (!matchingKey && currentPath.startsWith('/console/risk/')) {
      matchingKey = 'risk';
    }

    // 处理聊天路由
    if (!matchingKey && currentPath.startsWith('/console/chat/')) {
      const chatIndex = currentPath.split('/').pop();
      if (!isNaN(chatIndex)) {
        matchingKey = 'chat' + chatIndex;
      } else {
        matchingKey = 'chat';
      }
    }

    // 如果找到匹配的键，更新选中的键
    if (matchingKey) {
      setSelectedKeys([matchingKey]);
    }
  }, [location.pathname, routerMapState]);

  // 监控折叠状态变化以更新 body class
  useEffect(() => {
    if (collapsed) {
      globalAccountDetailsRef.current?.removeAttribute('open');
    }

    if (collapsed) {
      document.body.classList.add('sidebar-collapsed');
    } else {
      document.body.classList.remove('sidebar-collapsed');
    }
  }, [collapsed]);

  const handleGlobalLogout = () =>
    performServerLogout({
      requestLogout: () => API.get('/api/user/logout'),
      onLoggedOut: () => {
        userDispatch({ type: 'logout' });
        navigate('/login', { replace: true });
      },
      onError: (msg) => showError(msg),
      fallbackMessage: t('退出登录失败，请重试'),
    });

  // 选中高亮颜色（统一）
  const SELECTED_COLOR = globalSite
    ? 'var(--global-accent-deep)'
    : 'var(--semi-color-primary)';

  // 渲染自定义菜单项
  const renderNavItem = (item) => {
    // 跳过隐藏的项目
    if (item.className === 'tableHiddle') return null;

    const isSelected = selectedKeys.includes(item.itemKey);
    const textColor = isSelected ? SELECTED_COLOR : 'inherit';

    return (
      <Nav.Item
        key={item.itemKey}
        itemKey={item.itemKey}
        text={
          <span
            className='truncate font-medium text-sm'
            style={{ color: textColor }}
          >
            {item.text}
          </span>
        }
        icon={
          <div className='sidebar-icon-container flex-shrink-0'>
            {getLucideIcon(item.itemKey, isSelected)}
          </div>
        }
        className={item.className}
      />
    );
  };

  // 渲染子菜单项
  const renderSubItem = (item) => {
    if (item.items && item.items.length > 0) {
      const isSelected = selectedKeys.includes(item.itemKey);
      const textColor = isSelected ? SELECTED_COLOR : 'inherit';

      return (
        <Nav.Sub
          key={item.itemKey}
          itemKey={item.itemKey}
          text={
            <span
              className='truncate font-medium text-sm'
              style={{ color: textColor }}
            >
              {item.text}
            </span>
          }
          icon={
            <div className='sidebar-icon-container flex-shrink-0'>
              {getLucideIcon(item.itemKey, isSelected)}
            </div>
          }
        >
          {item.items.map((subItem) => {
            const isSubSelected = selectedKeys.includes(subItem.itemKey);
            const subTextColor = isSubSelected ? SELECTED_COLOR : 'inherit';

            return (
              <Nav.Item
                key={subItem.itemKey}
                itemKey={subItem.itemKey}
                text={
                  <span
                    className='truncate font-medium text-sm'
                    style={{ color: subTextColor }}
                  >
                    {subItem.text}
                  </span>
                }
              />
            );
          })}
        </Nav.Sub>
      );
    } else {
      return renderNavItem(item);
    }
  };

  return (
    <div
      className='sidebar-container'
      style={{
        width: 'var(--sidebar-current-width)',
      }}
    >
      {globalSite && (
        <div className='global-sidebar-brand'>
          <BrandHomeLink
            className='global-sidebar-brand-link'
            onClick={onNavigate}
          >
            <GlobalBrandMark />
            <span className='global-sidebar-brand-copy'>
              <strong>{siteBrand().name}</strong>
            </span>
          </BrandHomeLink>
          {!fixedExpanded && (
          <button
            type='button'
            className='global-sidebar-collapse-button'
            aria-label={collapsed ? (IS_GLOBAL_HOST ? 'Expand sidebar' : '展开侧栏') : (IS_GLOBAL_HOST ? 'Collapse sidebar' : '收起侧栏')}
            aria-expanded={!collapsed}
            onClick={(event) => {
              event.preventDefault();
              event.stopPropagation();
              toggleCollapsed();
            }}
          >
            <ChevronLeft
              size={17}
              strokeWidth={2.25}
              aria-hidden='true'
              style={{
                transform: collapsed ? 'rotate(180deg)' : 'rotate(0deg)',
              }}
            />
          </button>
          )}
        </div>
      )}
      <SkeletonWrapper
        loading={showSkeleton}
        type='sidebar'
        className=''
        collapsed={navigationCollapsed}
        showAdmin={hasAdminRole}
      >
        <Nav
          className='sidebar-nav'
          defaultIsCollapsed={navigationCollapsed}
          isCollapsed={navigationCollapsed}
          onCollapseChange={fixedExpanded ? undefined : toggleCollapsed}
          selectedKeys={selectedKeys}
          itemStyle='sidebar-nav-item'
          hoverStyle='sidebar-nav-item:hover'
          selectedStyle='sidebar-nav-item-selected'
          renderWrapper={({ itemElement, props }) => {
            const to =
              (globalSite && GLOBAL_CONSOLE_ROUTES[props.itemKey]) ||
              routerMapState[props.itemKey] ||
              routerMap[props.itemKey];

            // 如果没有路由，直接返回元素
            if (!to) return itemElement;

            return (
              <Link
                style={{ textDecoration: 'none' }}
                to={to}
                onClick={onNavigate}
                data-analytics-entry={
                  analyticsEntryMap[props.itemKey] || props.itemKey
                }
                data-analytics-label={
                  typeof props.text === 'string' ? props.text : props.itemKey
                }
              >
                {itemElement}
              </Link>
            );
          }}
          onSelect={(key) => {
            // 如果点击的是已经展开的子菜单的父项，则收起子菜单
            if (openedKeys.includes(key.itemKey)) {
              setOpenedKeys(openedKeys.filter((k) => k !== key.itemKey));
            }

            setSelectedKeys([key.itemKey]);
          }}
          openKeys={openedKeys}
          onOpenChange={(data) => {
            setOpenedKeys(data.openKeys);
          }}
        >
          {/* 聊天区域 */}
          {!globalSite && hasSectionVisibleModules('chat') && (
            <div className='sidebar-section'>
              {!collapsed && (
                <div className='sidebar-group-label'>{t('聊天')}</div>
              )}
              {chatMenuItems.map((item) => renderSubItem(item))}
            </div>
          )}

          {/* 控制台区域 */}
          {hasSectionVisibleModules('console') && (
            <>
              {!globalSite && <Divider className='sidebar-divider' />}
              <div>
                {!globalSite && !navigationCollapsed && (
                  <div className='sidebar-group-label'>{t('控制台')}</div>
                )}
                {workspaceItems.map((item) => renderNavItem(item))}
              </div>
            </>
          )}

          {/* 个人中心区域 */}
          {hasSectionVisibleModules('personal') && financeItems.length > 0 && (
            <>
              {!globalSite && <Divider className='sidebar-divider' />}
              <div>
                {!globalSite && !navigationCollapsed && (
                  <div className='sidebar-group-label'>{t('个人中心')}</div>
                )}
                {financeItems.map((item) => renderNavItem(item))}
              </div>
            </>
          )}

          {/* 管理员区域 - 只在管理员时显示且配置允许时显示 */}
          {hasAdminRole && hasSectionVisibleModules('admin') && (
            <>
              <Divider className='sidebar-divider' />
              <div>
                {!collapsed && (
                  <div className='sidebar-group-label'>{t('管理员')}</div>
                )}
                {adminItems.map((item) => renderNavItem(item))}
              </div>
            </>
          )}
        </Nav>
      </SkeletonWrapper>

      {globalSite && (
        <div className='global-sidebar-account'>
          <div className='global-sidebar-utility-links'>
            <EnterpriseContact className='ent-sidebar-contact' />
            <GlobalDocsLink onNavigate={onNavigate} />
          </div>
          <details ref={globalAccountDetailsRef}>
            <summary>
              <span className='global-sidebar-avatar' aria-hidden='true'>
                <Avatar
                  size={32}
                  name={
                    isBeefTVSite()
                      ? accountLabel(userState?.user)
                      : userState?.user?.username || (IS_GLOBAL_HOST ? 'Account' : '账号')
                  }
                  variant='bauhaus'
                  colors={GLOBAL_AVATAR_COLORS}
                  square
                />
              </span>
              <span className='global-sidebar-account-copy'>
                <strong title={isBeefTVSite()
                  ? accountLabel(userState?.user)
                  : userState?.user?.username || (IS_GLOBAL_HOST ? 'Account' : '账号')}>
                  {isBeefTVSite()
                    ? accountLabel(userState?.user)
                    : userState?.user?.username || (IS_GLOBAL_HOST ? 'Account' : '账号')}
                </strong>
              </span>
              <span
                className='global-sidebar-account-chevron'
                aria-hidden='true'
              >
                ⌃
              </span>
            </summary>
            <nav aria-label={GLOBAL_SIDEBAR_COPY.accountMenu}>
              <Link to='/console/personal' onClick={onNavigate}>
                {GLOBAL_SIDEBAR_COPY.account}
              </Link>
              <Link to='/console/topup' onClick={onNavigate}>
                {GLOBAL_SIDEBAR_COPY.billing}
              </Link>
              <Link to='/console/invitation' onClick={onNavigate}>
                {GLOBAL_SIDEBAR_COPY.invite}
              </Link>
              <button type='button' onClick={handleGlobalLogout}>
                {GLOBAL_SIDEBAR_COPY.signOut}
              </button>
            </nav>
          </details>
          <p className='global-sidebar-source'>
            <a
              href='https://github.com/Sunnyender-org/BeefTV-server'
              target='_blank'
              rel='noopener noreferrer'
            >
              {IS_GLOBAL_HOST ? 'Open Source (AGPL-3.0)' : '开源代码 (AGPL-3.0)'}
            </a>
            {' · '}
            <a
              href='https://github.com/QuantumNous/new-api'
              target='_blank'
              rel='noopener noreferrer'
            >
              New API
            </a>
          </p>
        </div>
      )}

      {/* 底部折叠按钮 */}
      {!globalSite && (
        <div className='sidebar-collapse-button'>
          <SkeletonWrapper
            loading={showSkeleton}
            type='button'
            width={collapsed ? 36 : 156}
            height={24}
            className='w-full'
          >
            <Button
              theme='outline'
              type='tertiary'
              size='small'
              icon={
                <ChevronLeft
                  size={16}
                  strokeWidth={2.5}
                  color='var(--semi-color-text-2)'
                  style={{
                    transform: collapsed ? 'rotate(180deg)' : 'rotate(0deg)',
                  }}
                />
              }
              onClick={toggleCollapsed}
              icononly={collapsed ? true : undefined}
              style={
                collapsed
                  ? { width: 36, height: 24, padding: 0 }
                  : { padding: '4px 12px', width: '100%' }
              }
            >
              {!collapsed ? t('收起侧边栏') : null}
            </Button>
          </SkeletonWrapper>
        </div>
      )}
    </div>
  );
};

export default SiderBar;
