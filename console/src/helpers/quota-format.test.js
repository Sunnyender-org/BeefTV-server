import { afterEach, beforeEach, describe, expect, test } from 'bun:test';
import {
  getQuotaPerUnit,
  renderQuota,
  renderQuotaForGroup,
} from './quota-format';

function createMemoryStorage() {
  const store = new Map();
  return {
    getItem: (key) => (store.has(key) ? store.get(key) : null),
    setItem: (key, value) => store.set(key, String(value)),
    removeItem: (key) => store.delete(key),
    clear: () => store.clear(),
  };
}

describe('quota-format clean-session resilience', () => {
  const originalLocal = globalThis.localStorage;
  const originalSession = globalThis.sessionStorage;

  beforeEach(() => {
    globalThis.localStorage = createMemoryStorage();
    globalThis.sessionStorage = createMemoryStorage();
  });

  afterEach(() => {
    globalThis.localStorage = originalLocal;
    globalThis.sessionStorage = originalSession;
  });

  test('falls back safely to sessionStorage or default 500000 instead of NaN', () => {
    expect(getQuotaPerUnit()).toBe(500000);
    expect(renderQuotaForGroup(2500000, 'enterprise')).toBe('¥5.00');
    expect(renderQuotaForGroup(2500000, 'global')).toBe('$5.00');
    expect(renderQuota(2500000)).toBe('$5.00');

    globalThis.sessionStorage.setItem('enterprise-quota-unit', '1000000');
    expect(getQuotaPerUnit()).toBe(1000000);
    expect(renderQuotaForGroup(2500000, 'enterprise')).toBe('¥2.50');

    globalThis.localStorage.setItem('quota_per_unit', '500000');
    expect(getQuotaPerUnit()).toBe(500000);
    expect(renderQuotaForGroup(2500000, 'enterprise')).toBe('¥5.00');
  });
});
