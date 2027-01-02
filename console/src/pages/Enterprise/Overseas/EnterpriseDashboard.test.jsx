import React from 'react';
import { describe, expect, it, mock } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';
import { MemoryRouter } from 'react-router-dom';
import { UserContext } from '../../../context/User';

mock.module('../../../helpers/utils.jsx', () => ({
  copy: mock(),
  showError: mock(),
  showSuccess: mock(),
}));

const { default: GlobalConsole, EnterpriseSetupStage } = await import(
  './index'
);
const { default: MembershipPlansTab } = await import('./MembershipPlansTab');
const { default: GlobalDocsLink } = await import('./GlobalDocsLink');
const { buildEnterpriseDashboardSnapshot } = await import(
  './global-console-state'
);

describe('enterprise dashboard', () => {
  it('shows BeefTV creation and balance without API key onboarding', () => {
    const previous = Object.getOwnPropertyDescriptor(globalThis, 'window');
    Object.defineProperty(globalThis, 'window', {
      configurable: true,
      writable: true,
      value: { location: { hostname: 'beeftv.app' } },
    });
    try {
      const html = renderToStaticMarkup(
        <MemoryRouter>
          <UserContext.Provider value={[{ user: { quota: 0 } }, () => {}]}>
            <GlobalConsole />
          </UserContext.Provider>
        </MemoryRouter>,
      );
      const sidebarDocs = renderToStaticMarkup(<GlobalDocsLink />);
      expect(html).toContain('连接 BeefTV');
      expect(html).toContain('下载 BeefTV');
      expect(html).toContain('最近生成');
      expect(html).toContain('可用余额');
      expect(html).toContain('用户使用指南');
      expect(html).toContain('https://docs.beeftv.app/docs/overview/user-guide');
      expect(sidebarDocs).toContain('https://docs.beeftv.app/docs/overview/user-guide');
      expect(sidebarDocs).toContain('官方文档');
      expect(sidebarDocs).toContain('使用教程');
      expect(sidebarDocs).toContain('href="/help/videos/"');
      expect(html).toContain('API Key');
      expect(html).toContain('/console/token');
      expect(html).not.toContain('curl');
    } finally {
      if (previous) Object.defineProperty(globalThis, 'window', previous);
      else delete globalThis.window;
    }
  });

  it('routes docs links to docs.beeftv.cn on the China host', () => {
    const previous = Object.getOwnPropertyDescriptor(globalThis, 'window');
    Object.defineProperty(globalThis, 'window', {
      configurable: true,
      writable: true,
      value: { location: { hostname: 'beeftv.cn' } },
    });
    try {
      const html = renderToStaticMarkup(
        <MemoryRouter>
          <UserContext.Provider value={[{ user: { quota: 0 } }, () => {}]}>
            <GlobalConsole />
          </UserContext.Provider>
        </MemoryRouter>,
      );
      const sidebarDocs = renderToStaticMarkup(<GlobalDocsLink />);
      expect(html).toContain('https://docs.beeftv.cn/docs/overview/user-guide');
      expect(html).not.toContain('https://docs.beeftv.app');
      expect(html).not.toContain('打开网页版');
      expect(html).not.toContain('https://app.beeftv.ai');
      expect(html).not.toContain('https://web.beeftv.cn');
      expect(sidebarDocs).toContain('https://docs.beeftv.cn/docs/overview/user-guide');
      expect(sidebarDocs).not.toContain('https://docs.beeftv.app');

      const plansHtml = renderToStaticMarkup(
        <MembershipPlansTab
          plans={[
            {
              code: 'free',
              name: 'Free 免费版',
              scope: 'personal',
              monthly_price_fen: 0,
              storage_limit_bytes: 1024 ** 3,
              monthly_download_bytes: 5 * 1024 ** 3,
              version_history_days: 7,
              included_seats: 1,
              max_seats: 1,
              web_access_enabled: true,
              monthly_cloud_export_minutes: 10,
            },
            {
              code: 'studio',
              name: 'Studio 团队云空间',
              scope: 'team',
              monthly_price_fen: 29900,
              storage_limit_bytes: 200 * 1024 ** 3,
              monthly_download_bytes: 1024 ** 4,
              version_history_days: 90,
              included_seats: 5,
              max_seats: 200,
              web_access_enabled: true,
              monthly_cloud_export_minutes: 300,
            },
          ]}
          billingCycle='monthly'
          currency='CNY'
          personalMembership={{ plan_code: 'free' }}
          ownedTeams={[]}
          busy={false}
          onSubscribe={() => {}}
          onRecheckOrder={() => {}}
        />,
      );
      expect(plansHtml).toContain('1 GB 云端存储');
      expect(plansHtml).toContain('200 GB 云端存储');
      expect(plansHtml).not.toContain('网页版');
      expect(plansHtml).not.toContain('Web Studio');
      expect(plansHtml).not.toContain('云端影音处理');
      expect(plansHtml).not.toContain('cloud media processing');
    } finally {
      if (previous) Object.defineProperty(globalThis, 'window', previous);
      else delete globalThis.window;
    }
  });

  it('routes global beeftv.ai docs links to GitHub README and omits /help/videos/', () => {
    const previous = Object.getOwnPropertyDescriptor(globalThis, 'window');
    Object.defineProperty(globalThis, 'window', {
      configurable: true,
      writable: true,
      value: { location: { hostname: 'beeftv.ai' } },
    });
    try {
      const sidebarDocs = renderToStaticMarkup(<GlobalDocsLink />);
      expect(sidebarDocs).toContain('https://github.com/glanderness/BeefTV#readme');
      expect(sidebarDocs).not.toContain('https://docs.beeftv.app');
      expect(sidebarDocs).not.toContain('/help/videos/');
      const dashboard = renderToStaticMarkup(
        <MemoryRouter>
          <UserContext.Provider value={[{ user: { quota: 500000000 } }, () => {}]}>
            <GlobalConsole />
          </UserContext.Provider>
        </MemoryRouter>,
      );
      expect(dashboard).toContain('https://app.beeftv.ai');
      expect(dashboard).toContain('https://github.com/glanderness/BeefTV#readme');
      expect(dashboard).not.toContain('https://web.beeftv.cn');
      expect(dashboard).not.toContain('https://docs.beeftv.app');
      expect(dashboard).not.toContain('href="/help"');

      const globalPlansHtml = renderToStaticMarkup(
        <MembershipPlansTab
          plans={[
            {
              code: 'free',
              name: 'Free',
              scope: 'personal',
              monthly_price_usd_cents: 0,
              storage_limit_bytes: 1024 ** 3,
              monthly_download_bytes: 5 * 1024 ** 3,
              version_history_days: 7,
              included_seats: 1,
              max_seats: 1,
              web_access_enabled: true,
              monthly_cloud_export_minutes: 10,
            },
            {
              code: 'studio',
              name: 'Studio',
              scope: 'team',
              monthly_price_usd_cents: 5900,
              storage_limit_bytes: 200 * 1024 ** 3,
              monthly_download_bytes: 1024 ** 4,
              version_history_days: 90,
              included_seats: 5,
              max_seats: 200,
              web_access_enabled: true,
              monthly_cloud_export_minutes: 300,
            },
          ]}
          billingCycle='monthly'
          currency='USD'
          personalMembership={{ plan_code: 'free' }}
          ownedTeams={[]}
          busy={false}
          onSubscribe={() => {}}
          onRecheckOrder={() => {}}
        />,
      );
      expect(globalPlansHtml).toContain('Includes BeefTV Web Studio');
      expect(globalPlansHtml).toContain('BeefTV Web Studio access for seated members');
      expect(globalPlansHtml).toContain('10 min/mo cloud media processing');
      expect(globalPlansHtml).toContain('300 min/mo cloud media processing');
    } finally {
      if (previous) Object.defineProperty(globalThis, 'window', previous);
      else delete globalThis.window;
    }
  });
  it('shows the BeefTV summary layout in local previews', () => {
    const html = renderToStaticMarkup(
      <MemoryRouter initialEntries={['/console']}>
        <UserContext.Provider
          value={[{ user: { quota: 0, request_count: 0 } }, () => {}]}
        >
          <GlobalConsole />
        </UserContext.Provider>
      </MemoryRouter>,
    );

    expect(html).toContain('global-dashboard-metrics');
    expect(html).toContain('可用余额');
    expect(html).toContain('近7天消费');
    expect(html).toContain('近7天请求');
    expect(html).toContain('最近生成');
    expect(html).toContain('连接 BeefTV');
    expect(html).toContain('workspace-balance-topup');
    expect(html).not.toContain('global-receipt-strip');
    expect(html).not.toContain('API 接入');
  });

  it('keeps setup navigation inside three steps', () => {
    const first = renderToStaticMarkup(
      <MemoryRouter>
        <EnterpriseSetupStage activeStep={1} completedSteps={0} />
      </MemoryRouter>,
    );
    const last = renderToStaticMarkup(
      <MemoryRouter>
        <EnterpriseSetupStage activeStep={3} completedSteps={2} />
      </MemoryRouter>,
    );
    expect(first).toContain('aria-label="上一步" disabled=""');
    expect(first).toContain('去充值');
    expect(last).toContain('aria-label="下一步" disabled=""');
    expect(last).toContain('发起首次调用');
  });

  it('reads the seven-day total from the server page, not the preview rows', () => {
    expect(
      buildEnterpriseDashboardSnapshot(
        { total: 18, items: [{ id: 1 }, { id: 2 }] },
        { quota: 900 },
      ),
    ).toEqual({
      requestCount: 18,
      spentQuota: 900,
      recent: [{ id: 1 }, { id: 2 }],
    });
  });
});
