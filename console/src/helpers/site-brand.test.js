import { describe, expect, test } from 'bun:test';
import {
  beefTVDocsOrigin,
  beefTVRouteRedirect,
  beefTVSiteOrigin,
  isBeefTVCNHost,
  isBeefTVSite,
  siteBrand,
  visibleBrandNavigation,
} from './site-brand.js';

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
    expect(beefTVSiteOrigin('beeftv.cn')).toBe('https://beeftv.cn');
    expect(beefTVSiteOrigin('beeftv.app')).toBe('https://beeftv.app');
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
});
