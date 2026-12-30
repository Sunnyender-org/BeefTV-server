import { afterEach, describe, expect, test } from 'bun:test';
import {
  accountLabel,
  beefTVDocsOrigin,
  beefTVDocsUrl,
  beefTVRouteRedirect,
  beefTVSiteOrigin,
  beefTVWebOrigin,
  isBeefTVCNHost,
  isBeefTVGlobalHost,
  isBeefTVSite,
  isDedicatedBeefTVMode,
  siteBrand,
  visibleBrandNavigation,
} from './site-brand.js';
import { isGlobalSiteHost } from './site-context.js';
import { setStatusData } from './data.js';

function createMemoryStorage() {
  const store = new Map();
  return {
    getItem: (key) => (store.has(key) ? store.get(key) : null),
    setItem: (key, value) => store.set(key, String(value)),
    removeItem: (key) => store.delete(key),
    clear: () => store.clear(),
  };
}

const originalLocalStorage = globalThis.localStorage;

afterEach(() => {
  if (originalLocalStorage === undefined) {
    delete globalThis.localStorage;
  } else {
    globalThis.localStorage = originalLocalStorage;
  }
});

describe('BeefTV site brand and navigation contract', () => {
  test('enables /console/token, normalizes /token, and keeps status and docs redirects', () => {
    expect(isBeefTVSite('beeftv.app')).toBe(true);
    expect(isBeefTVSite('beeftv.cn')).toBe(true);
    expect(isBeefTVCNHost('beeftv.cn')).toBe(true);
    expect(isBeefTVCNHost('www.beeftv.cn')).toBe(true);
    expect(isBeefTVCNHost('beeftv.app')).toBe(false);
    expect(beefTVDocsOrigin('beeftv.cn')).toBe('https://docs.beeftv.cn');
    expect(beefTVDocsOrigin('www.beeftv.cn')).toBe('https://docs.beeftv.cn');
    expect(beefTVDocsOrigin('beeftv.app')).toBe('https://docs.beeftv.app');
    expect(beefTVDocsUrl('beeftv.cn')).toBe('https://docs.beeftv.cn/docs/overview/user-guide');
    expect(beefTVDocsUrl('beeftv.ai')).toBe('https://github.com/glanderness/BeefTV#readme');
    expect(beefTVDocsUrl('app.beeftv.ai')).toBe('https://github.com/glanderness/BeefTV#readme');
    expect(beefTVWebOrigin('beeftv.ai')).toBe('https://app.beeftv.ai');
    expect(beefTVWebOrigin('beeftv.cn')).toBe('https://web.beeftv.cn');
    expect(beefTVSiteOrigin('beeftv.cn')).toBe('https://beeftv.cn');
    expect(beefTVSiteOrigin('beeftv.app')).toBe('https://beeftv.app');
    expect(isBeefTVGlobalHost('beeftv.ai')).toBe(true);
    expect(isBeefTVGlobalHost('www.beeftv.ai')).toBe(true);
    expect(isBeefTVGlobalHost('api.beeftv.ai')).toBe(true);
    expect(isBeefTVGlobalHost('app.beeftv.ai')).toBe(true);
    expect(isBeefTVGlobalHost('beeftv.cn')).toBe(false);
    expect(isGlobalSiteHost('beeftv.ai')).toBe(true);
    expect(isGlobalSiteHost('beeftv.cn')).toBe(false);
    expect(beefTVSiteOrigin('beeftv.ai')).toBe('https://beeftv.ai');
    expect(accountLabel({}, 'beeftv.ai')).toBe('Account');
    expect(accountLabel({}, 'beeftv.cn')).toBe('账号');
    expect(siteBrand('beeftv.cn').name).toBe('BeefTV');
    expect(beefTVRouteRedirect('/console/token', 'beeftv.cn')).toBe(null);
    expect(beefTVRouteRedirect('/token', 'beeftv.cn')).toBe('/console/token');
    expect(beefTVRouteRedirect('/console/status', 'beeftv.cn')).toBe('/console');
    expect(beefTVRouteRedirect('/console/docs', 'beeftv.cn')).toBe('/help');
  });

  test('keeps API Key in BeefTV brand navigation while hiding status', () => {
    const items = [
      { itemKey: 'detail', text: '概览' },
      { itemKey: 'token', text: 'API Key' },
      { itemKey: 'log', text: '用量记录' },
      { itemKey: 'invitation', text: '邀请' },
      { itemKey: 'status', text: '服务状态' },
    ];
    expect(
      visibleBrandNavigation(items, 'beeftv.cn').map((item) => item.itemKey),
    ).toEqual(['detail', 'token', 'log', 'invitation']);
  });

  test('resolves and persists dedicated BeefTV mode while keeping shared mode false', () => {
    globalThis.localStorage = createMemoryStorage();

    expect(isDedicatedBeefTVMode(undefined)).toBe(false);
    expect(isDedicatedBeefTVMode({})).toBe(false);
    expect(isDedicatedBeefTVMode({ dedicated_beeftv: true })).toBe(true);
    expect(isDedicatedBeefTVMode({ dedicated_beeftv: false })).toBe(false);

    setStatusData({
      system_name: 'BeefTV',
      quota_per_unit: 500000,
      dedicated_beeftv: true,
      site_context: { brand: 'beeftv', market: 'enterprise' },
      chats: [],
    });
    expect(globalThis.localStorage.getItem('dedicated_beeftv')).toBe('true');
    expect(isDedicatedBeefTVMode({})).toBe(true);
    expect(isDedicatedBeefTVMode(undefined)).toBe(true);
    expect(isDedicatedBeefTVMode({ dedicated_beeftv: false })).toBe(false);

    setStatusData({
      system_name: 'BeefAPI',
      quota_per_unit: 500000,
      dedicated_beeftv: false,
      site_context: { brand: 'beefapi', market: 'domestic' },
      chats: [],
    });
    expect(globalThis.localStorage.getItem('dedicated_beeftv')).toBe('false');
    expect(isDedicatedBeefTVMode({})).toBe(false);

    globalThis.localStorage.removeItem('dedicated_beeftv');
    globalThis.localStorage.setItem(
      'status',
      JSON.stringify({ dedicated_beeftv: true }),
    );
    expect(isDedicatedBeefTVMode({})).toBe(true);
  });
});
