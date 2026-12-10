import { describe, expect, mock, test } from 'bun:test';
import React from 'react';

const passthrough =
  (name) =>
  ({ children, ...props }) =>
    React.createElement(name, props, children);

mock.module('@douyinfe/semi-ui', () => ({
  Button: passthrough('Button'),
  Space: passthrough('Space'),
  Tag: passthrough('Tag'),
  Tooltip: passthrough('Tooltip'),
  Popover: passthrough('Popover'),
  Dropdown: passthrough('Dropdown'),
  Typography: {
    Text: passthrough('Text'),
    Title: passthrough('Title'),
  },
}));

mock.module('@douyinfe/semi-icons', () => ({
  IconMore: passthrough('IconMore'),
}));

mock.module('../src/helpers', () => ({
  renderNumber: (value) => String(value ?? 0),
}));

const { getUsersColumns } = await import(
  '../src/components/table/users/UsersColumnDefs.jsx'
);
const { USER_MARKETS } = await import(
  '../src/components/table/users/user-market.js'
);

const identityT = (value) => value;

function extractDropdownMenuNames(element) {
  if (!element || typeof element !== 'object') return [];
  if (Array.isArray(element.props?.menu)) {
    return element.props.menu
      .filter((item) => item && item.node === 'item')
      .map((item) => item.name);
  }
  const children = element.props?.children;
  if (!children) return [];
  return (Array.isArray(children) ? children : [children]).flatMap(
    extractDropdownMenuNames,
  );
}

describe('UsersColumnDefs dedicated BeefTV single-market isolation', () => {
  test('omits domestic/global wallets, market identity, and overseas trial menu in dedicated mode while preserving multi-tenant mode', () => {
    const baseArgs = {
      t: identityT,
      setEditingUser: () => {},
      setShowEditUser: () => {},
      showPromoteModal: () => {},
      showDemoteModal: () => {},
      showEnableDisableModal: () => {},
      showDeleteModal: () => {},
      showResetPasskeyModal: () => {},
      showResetTwoFAModal: () => {},
      showUserSubscriptionsModal: () => {},
      showAffiliateWithdrawalModal: () => {},
      showNewUserQuotaGrantModal: () => {},
      showGrantRechargeDiscount: () => {},
    };
    const sampleUser = {
      id: 42,
      username: 'creator',
      status: 1,
      DeletedAt: null,
    };

    const dedicatedCols = getUsersColumns({
      ...baseArgs,
      market: USER_MARKETS.all,
      dedicatedBeefTV: true,
    });
    const dedicatedKeys = dedicatedCols.map((col) => col.key || col.dataIndex);
    expect(dedicatedKeys).toEqual(['user', 'enterprise_wallet', 'operate']);
    expect(dedicatedKeys).not.toContain('domestic_wallet');
    expect(dedicatedKeys).not.toContain('global_wallet');
    expect(dedicatedKeys).not.toContain('market_identity');

    const dedicatedOps = dedicatedCols[dedicatedCols.length - 1].render(
      null,
      sampleUser,
    );
    const dedicatedMenuNames = extractDropdownMenuNames(dedicatedOps);
    expect(dedicatedMenuNames).toContain('新用户送额度');
    expect(dedicatedMenuNames).not.toContain('海外测试额度');
    expect(dedicatedMenuNames).not.toContain('发放永久 8 折');

    const sharedCols = getUsersColumns({
      ...baseArgs,
      market: USER_MARKETS.all,
      dedicatedBeefTV: false,
    });
    const sharedKeys = sharedCols.map((col) => col.key || col.dataIndex);
    expect(sharedKeys).toEqual([
      'user',
      'market_identity',
      'domestic_wallet',
      'enterprise_wallet',
      'global_wallet',
      'operate',
    ]);

    const sharedOps = sharedCols[sharedCols.length - 1].render(null, sampleUser);
    const sharedMenuNames = extractDropdownMenuNames(sharedOps);
    expect(sharedMenuNames).toContain('海外测试额度');
    expect(sharedMenuNames).toContain('发放永久 8 折');
  });
});
