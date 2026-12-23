import { describe, expect, test } from 'bun:test';
import { DEFAULT_ADMIN_CONFIG, mergeAdminConfig } from './sidebar-config.js';

describe('sidebar-config admin modules', () => {
  test('enables admin_data, admin_log, admin_task, admin_topup, and concurrency by default even when merging older saved configs', () => {
    expect(DEFAULT_ADMIN_CONFIG.admin.admin_data).toBe(true);
    expect(DEFAULT_ADMIN_CONFIG.admin.admin_log).toBe(true);
    expect(DEFAULT_ADMIN_CONFIG.admin.admin_task).toBe(true);
    expect(DEFAULT_ADMIN_CONFIG.admin.admin_topup).toBe(true);
    expect(DEFAULT_ADMIN_CONFIG.admin.concurrency).toBe(true);

    const legacySaved = {
      admin: {
        enabled: true,
        channel: true,
        user: true,
        business: true,
        setting: true,
      },
    };
    const merged = mergeAdminConfig(legacySaved);
    expect(merged.admin.admin_data).toBe(true);
    expect(merged.admin.admin_log).toBe(true);
    expect(merged.admin.admin_task).toBe(true);
    expect(merged.admin.admin_topup).toBe(true);
    expect(merged.admin.concurrency).toBe(true);

    const explicitlyDisabled = mergeAdminConfig({
      admin: { enabled: true, admin_topup: false },
    });
    expect(explicitlyDisabled.admin.admin_topup).toBe(false);
    expect(explicitlyDisabled.admin.admin_log).toBe(true);
  });
});
