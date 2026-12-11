import React from 'react';
import { describe, expect, it, mock } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';

if (typeof globalThis.localStorage === 'undefined') {
  const store = new Map();
  globalThis.localStorage = {
    getItem: (k) => (store.has(k) ? store.get(k) : null),
    setItem: (k, v) => store.set(k, String(v)),
    removeItem: (k) => store.delete(k),
    clear: () => store.clear(),
  };
}

mock.module('../src/helpers/index.js', () => ({
  API: {
    get: mock(),
    post: mock(),
    put: mock(),
    delete: mock(),
  },
  isRoot: () => true,
  showError: mock(),
  showSuccess: mock(),
  renderNumber: (n) => String(n ?? 0),
}));

const { default: UserBeefTVTeamModal } = await import(
  '../src/components/table/users/modals/UserBeefTVTeamModal'
);
const { getUsersColumns } = await import(
  '../src/components/table/users/UsersColumnDefs'
);

describe('UserBeefTVTeamModal & UsersColumnDefs integration', () => {
  it('mounts UserBeefTVTeamModal cleanly without runtime errors', () => {
    const html = renderToStaticMarkup(
      <UserBeefTVTeamModal
        visible={false}
        onCancel={() => {}}
        user={{ id: 42, username: 'creator_lin', display_name: '林剪辑' }}
        onSuccess={() => {}}
        t={(s) => s}
      />,
    );
    expect(typeof html).toBe('string');
  });

  it('wires BeefTV 团队与会员 action into the Users table row dropdown', () => {
    const showUserBeefTVTeamModal = mock();
    const cols = getUsersColumns({
      t: (s) => s,
      setEditingUser: mock(),
      setShowEditUser: mock(),
      showPromoteModal: mock(),
      showDemoteModal: mock(),
      showEnableDisableModal: mock(),
      showDeleteModal: mock(),
      showResetPasskeyModal: mock(),
      showResetTwoFAModal: mock(),
      showUserSubscriptionsModal: mock(),
      showUserBeefTVTeamModal,
      showAffiliateWithdrawalModal: mock(),
      showNewUserQuotaGrantModal: mock(),
      showGrantRechargeDiscount: mock(),
      discountByUserId: {},
      setUserRiskControlWhitelist: mock(),
      riskWhitelistTogglingUserId: null,
      market: 'all',
      isMobile: false,
    });
    const opCol = cols.find((c) => c.dataIndex === 'operate');
    expect(opCol).toBeTruthy();
    const sampleUser = {
      id: 731201,
      username: 'editor_lin',
      status: 1,
      DeletedAt: null,
    };
    const rendered = opCol.render(null, sampleUser);
    const children = Array.isArray(rendered.props.children)
      ? rendered.props.children
      : [rendered.props.children];
    const dropdown = children.find((el) => el?.props?.menu);
    expect(dropdown).toBeTruthy();
    const beeftvMenuItem = dropdown.props.menu.find(
      (item) => item?.name === 'BeefTV 团队与会员',
    );
    expect(beeftvMenuItem).toBeTruthy();
    beeftvMenuItem.onClick();
    expect(showUserBeefTVTeamModal).toHaveBeenCalledWith(sampleUser);
  });
});
