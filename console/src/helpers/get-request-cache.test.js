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

import { describe, expect, test } from 'bun:test';

import { createGetRequestCache } from './get-request-cache';

describe('GET request cache', () => {
  test('deduplicates an in-flight request for the same user, URL, and stable params', async () => {
    let resolveRequest;
    let requestCount = 0;
    const response = { data: { success: true, data: 'ok' } };
    const requests = createGetRequestCache({
      request: () => {
        requestCount += 1;
        return new Promise((resolve) => {
          resolveRequest = resolve;
        });
      },
      getUserScope: () => 'user-1',
    });

    const first = requests.get('/api/example', {
      params: { page: 1, filters: { status: 'active', type: 'paid' } },
    });
    const second = requests.get('/api/example', {
      params: { filters: { type: 'paid', status: 'active' }, page: 1 },
    });

    expect(requestCount).toBe(1);
    resolveRequest(response);
    expect(await first).toBe(response);
    expect(await second).toBe(response);
  });

  test('reuses a successful response until its TTL expires', async () => {
    let now = 1000;
    let requestCount = 0;
    const requests = createGetRequestCache({
      request: async () => ({
        data: { success: true, data: ++requestCount },
      }),
      getUserScope: () => 'user-1',
      now: () => now,
    });

    const first = await requests.get('/api/example', { cacheTtlMs: 15000 });
    now = 15999;
    const cached = await requests.get('/api/example', { cacheTtlMs: 15000 });
    now = 16001;
    const refreshed = await requests.get('/api/example', {
      cacheTtlMs: 15000,
    });

    expect(first.data.data).toBe(1);
    expect(cached.data.data).toBe(1);
    expect(refreshed.data.data).toBe(2);
  });

  test('does not cache a response whose business result failed', async () => {
    let requestCount = 0;
    const requests = createGetRequestCache({
      request: async () => {
        requestCount += 1;
        return { data: { success: false, message: 'not ready' } };
      },
      getUserScope: () => 'user-1',
    });

    await requests.get('/api/example', { cacheTtlMs: 15000 });
    await requests.get('/api/example', { cacheTtlMs: 15000 });

    expect(requestCount).toBe(2);
  });

  test('force refresh bypasses an existing cached response', async () => {
    let requestCount = 0;
    const requests = createGetRequestCache({
      request: async () => ({
        data: { success: true, data: ++requestCount },
      }),
      getUserScope: () => 'user-1',
    });

    await requests.get('/api/example', { cacheTtlMs: 15000 });
    const refreshed = await requests.get('/api/example', {
      cacheTtlMs: 15000,
      forceRefresh: true,
    });

    expect(refreshed.data.data).toBe(2);
  });

  test('invalidates every cached param variant for one user and URL', async () => {
    let requestCount = 0;
    const requests = createGetRequestCache({
      request: async () => ({
        data: { success: true, data: ++requestCount },
      }),
      getUserScope: () => 'user-1',
    });

    await requests.get('/api/example', {
      params: { page: 1 },
      cacheTtlMs: 15000,
    });
    await requests.get('/api/example', {
      params: { page: 2 },
      cacheTtlMs: 15000,
    });
    requests.invalidate('/api/example');
    await requests.get('/api/example', {
      params: { page: 1 },
      cacheTtlMs: 15000,
    });
    await requests.get('/api/example', {
      params: { page: 2 },
      cacheTtlMs: 15000,
    });

    expect(requestCount).toBe(4);
  });

  test('never shares a cached response across users', async () => {
    let currentUser = 'user-1';
    let requestCount = 0;
    const requests = createGetRequestCache({
      request: async () => ({
        data: { success: true, data: `${currentUser}-${++requestCount}` },
      }),
      getUserScope: () => currentUser,
    });

    const firstUser = await requests.get('/api/example', {
      cacheTtlMs: 15000,
    });
    currentUser = 'user-2';
    const secondUser = await requests.get('/api/example', {
      cacheTtlMs: 15000,
    });

    expect(firstUser.data.data).toBe('user-1-1');
    expect(secondUser.data.data).toBe('user-2-2');
  });

  test('does not cache a rejected request', async () => {
    let requestCount = 0;
    const requests = createGetRequestCache({
      request: async () => {
        requestCount += 1;
        if (requestCount === 1) throw new Error('offline');
        return { data: { success: true, data: 'recovered' } };
      },
      getUserScope: () => 'user-1',
    });

    await expect(
      requests.get('/api/example', { cacheTtlMs: 15000 }),
    ).rejects.toThrow('offline');
    const recovered = await requests.get('/api/example', {
      cacheTtlMs: 15000,
    });

    expect(recovered.data.data).toBe('recovered');
    expect(requestCount).toBe(2);
  });

  test('does not let an invalidated in-flight response repopulate the cache', async () => {
    let resolveFirst;
    let requestCount = 0;
    const requests = createGetRequestCache({
      request: async () => {
        requestCount += 1;
        if (requestCount === 1) {
          return new Promise((resolve) => {
            resolveFirst = resolve;
          });
        }
        return { data: { success: true, data: 'fresh' } };
      },
      getUserScope: () => 'user-1',
    });

    const stale = requests.get('/api/example', { cacheTtlMs: 15000 });
    requests.invalidate('/api/example');
    resolveFirst({ data: { success: true, data: 'stale' } });
    await stale;
    const fresh = await requests.get('/api/example', {
      cacheTtlMs: 15000,
    });

    expect(fresh.data.data).toBe('fresh');
    expect(requestCount).toBe(2);
  });
});
