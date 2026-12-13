import { test, expect } from 'bun:test';
import {
  renderTopupPaymentMoney,
  getPaymentQuotaTooltip,
} from './usage-logs-actions-format';
import {
  resolveBeefTVLogTypeBadge,
  formatBeefTVMembershipPurchaseAmount,
  buildBeefTVLogExpandItems,
} from './usage-logs-beeftv-format';

test('renderTopupPaymentMoney formats CNY, USD, combined, and zero states', () => {
  expect(renderTopupPaymentMoney({ topup_money_cny: 1200, topup_money_usd: 50 })).toBe(
    '¥1200.00 · $50.00',
  );
  expect(renderTopupPaymentMoney({ topup_money_cny: 300, topup_money_usd: 0 })).toBe(
    '¥300.00',
  );
  expect(renderTopupPaymentMoney({ topup_money_cny: 0, topup_money_usd: 12.5 })).toBe(
    '$12.50',
  );
  expect(renderTopupPaymentMoney({})).toBe('¥0.00');
  expect(renderTopupPaymentMoney({ topup_error: true, topup_money_cny: 100 })).toBe('—');
});

test('getPaymentQuotaTooltip distinguishes user-scoped, platform-wide, and error states', () => {
  expect(getPaymentQuotaTooltip('')).toContain('全平台成功支付金额');
  expect(getPaymentQuotaTooltip('  studio_lin  ')).toBe(
    'studio_lin 在当前时间范围与市场内的成功支付金额（不含兑换码）',
  );
  expect(getPaymentQuotaTooltip('studio_lin', (s) => s, true)).toContain('支付统计暂时不可用');
});

test('resolveBeefTVLogTypeBadge maps membership, team, and cloud-sync categories', () => {
  expect(
    resolveBeefTVLogTypeBadge(1, { category: 'beeftv_membership_purchase' }),
  ).toEqual({ color: 'blue', label: '会员购买' });
  expect(
    resolveBeefTVLogTypeBadge(3, { category: 'beeftv_cloud_sync' }),
  ).toEqual({ color: 'indigo', label: '云空间' });
  expect(
    resolveBeefTVLogTypeBadge(3, { category: 'beeftv_cloud_sync_limit' }),
  ).toEqual({ color: 'amber', label: '云空间限额' });
  expect(
    resolveBeefTVLogTypeBadge(3, { category: 'beeftv_team' }),
  ).toEqual({ color: 'orange', label: '团队管理' });
  expect(
    resolveBeefTVLogTypeBadge(3, { category: 'beeftv_membership' }),
  ).toEqual({ color: 'purple', label: '会员管理' });
  // Ordinary top-ups and consumption fall back to default renderer
  expect(resolveBeefTVLogTypeBadge(1, {})).toBeNull();
  expect(resolveBeefTVLogTypeBadge(2, { category: 'beeftv_cloud_sync' })).toBeNull();
});

test('formatBeefTVMembershipPurchaseAmount formats fen to CNY only for membership purchase logs', () => {
  expect(
    formatBeefTVMembershipPurchaseAmount(
      { type: 1 },
      { category: 'beeftv_membership_purchase', amount_fen: 2990 },
    ),
  ).toBe('¥29.90');
  expect(
    formatBeefTVMembershipPurchaseAmount(
      { type: 1 },
      { category: 'beeftv_membership_purchase', amount_fen: 0 },
    ),
  ).toBeNull();
  expect(
    formatBeefTVMembershipPurchaseAmount(
      { type: 3 },
      { category: 'beeftv_membership_purchase', amount_fen: 2990 },
    ),
  ).toBeNull();
});

test('buildBeefTVLogExpandItems builds structured details for purchase and cloud-sync logs', () => {
  const purchaseItems = buildBeefTVLogExpandItems(
    { type: 1 },
    {
      category: 'beeftv_membership_purchase',
      trade_no: 'BTM20261213001',
      plan_name: 'Studio 团队版',
      payment_method: 'wechat_native',
      amount_fen: 29900,
      team_public_id: 'team_1',
      team_name: '剪辑组',
      add_seats: 2,
    },
  );
  expect(purchaseItems).toEqual([
    { key: '订单号', value: 'BTM20261213001' },
    { key: '套餐', value: 'Studio 团队版' },
    { key: '支付方式', value: '微信支付' },
    { key: '实付金额', value: '¥299.00' },
    { key: '归属空间', value: '剪辑组（team_1）' },
    { key: '增购席位', value: '2 席' },
  ]);

  const limitItems = buildBeefTVLogExpandItems(
    { type: 3 },
    {
      category: 'beeftv_cloud_sync_limit',
      space_type: 'personal',
      error_code: 'sync_download_quota_exceeded',
      monthly_limit_bytes: 500 * 1024 * 1024 * 1024,
      used_bytes: 500 * 1024 * 1024 * 1024,
      requested_bytes: 50 * 1024 * 1024,
    },
  );
  expect(limitItems).toEqual([
    { key: '归属空间', value: '个人空间' },
    { key: '拦截原因', value: '本月下载流量已用尽（429）' },
    { key: '限额用量', value: '500 GB / 500 GB（本次请求 50 MB）' },
  ]);

  // Real AdminSetUserCloudSyncOverride payload
  const overrideItems = buildBeefTVLogExpandItems(
    { type: 3 },
    {
      category: 'beeftv_cloud_sync',
      action: 'admin_override_personal_space',
      space_type: 'personal',
      target_user_id: 42,
      custom_storage_limit_bytes: 200 * 1024 * 1024 * 1024,
    },
  );
  expect(overrideItems).toEqual([
    { key: '归属空间', value: '个人空间' },
    { key: '目标用户 ID', value: '#42' },
    { key: '个人空间覆盖', value: '200 GB' },
  ]);

  // Real AdminRunCloudSyncGC payload
  const gcItems = buildBeefTVLogExpandItems(
    { type: 3 },
    {
      category: 'beeftv_cloud_sync',
      action: 'admin_gc',
      purged_canvases: 4,
      freed_blobs: 12,
      freed_bytes: 2.5 * 1024 * 1024 * 1024,
    },
  );
  expect(gcItems).toEqual([
    { key: '清理明细', value: '4 个画布 / 12 个素材，释放 2.5 GB' },
  ]);

  // Real team member update payload
  const teamItems = buildBeefTVLogExpandItems(
    { type: 3 },
    {
      category: 'beeftv_team',
      action: 'update_member',
      team_public_id: 'team_starlight',
      team_name: '星图短剧制作组',
      target_user_id: 7,
      role: 'admin',
      status: 'active',
      storage_limit_bytes: 50 * 1024 * 1024 * 1024,
    },
  );
  expect(teamItems).toEqual([
    { key: '归属空间', value: '星图短剧制作组（team_starlight）' },
    { key: '目标用户 ID', value: '#7' },
    { key: '角色', value: 'admin' },
    { key: '状态', value: 'active' },
    { key: '成员空间上限', value: '50 GB' },
  ]);
});
