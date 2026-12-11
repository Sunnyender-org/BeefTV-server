import { test, expect, spyOn } from 'bun:test';
import { handleCOSImageTransfer } from './cos-image-transfer.js';
import { handleCOSImageUpload } from './cos-image-upload.js';
import { handleDeliveryRequest } from './index.js';
import { activeVideoTransfers } from './video-transfer.js';
import { encodeBase64Url, hmacSha256 } from './token.js';

// The deployed Worker uses workerd's native length-enforcing primitive.
globalThis.FixedLengthStream ??= class extends TransformStream {
  constructor(size) {
    let count = 0;
    super({
      transform(chunk, controller) {
        count += chunk.byteLength;
        if (count > size) throw Error('overflow');
        controller.enqueue(chunk);
      },
      flush() { if (count !== size) throw Error('truncated'); },
    });
  }
};

const key = new Uint8Array(32).fill(41);
const host = 'objects-1234567890.cos.ap-guangzhou.myqcloud.com';
const objectKey = 'transient/image/v1/cos-object/' + '3'.repeat(32);
const env = { COS_OBJECT_UPLOAD_HOST: host, DELIVERY_SIGNING_KEYS: 'k1=' + encodeBase64Url(key) };
const maxBytes = 20 * 1024 * 1024;
const sourceURL = 'https://images.provider.example/result.png?signature=SOURCE_SECRET';
function target(object = objectKey) {
  return `https://${host}/${object}?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=TARGET_SECRET&X-Amz-Expires=600&X-Amz-SignedHeaders=host%3Bx-cos-forbid-overwrite`;
}
async function request(change = {}, { domain = 'cos-image-transfer-v1', tamper = false, signal } = {}) {
  const raw = JSON.stringify({ object_key: objectKey, source_url: sourceURL, target_url: target(),
    expires_at: Math.floor(Date.now() / 1000) + 90, max_bytes: maxBytes, ...change });
  const signature = encodeBase64Url(await hmacSha256(key, new TextEncoder().encode(domain + '\n' + raw)));
  return new Request('https://delivery.example/internal/cos-image-transfer', {
    method: 'POST', body: raw + (tamper ? ' ' : ''), signal,
    headers: { 'content-type': 'application/json', 'x-transfer-key-id': 'k1', 'x-transfer-signature': signature },
  });
}
function source(body = 'image-bytes', headers = {}) {
  return new Response(body, { headers: { 'content-type': 'image/png', 'content-length': '11', ...headers } });
}
async function consume(url, options) {
  if (!options.method) return source();
  await new Response(options.body).arrayBuffer();
  return new Response(null, { status: 200 });
}
const deferred = () => {
  let resolve;
  const promise = new Promise(r => { resolve = r; });
  return { promise, resolve };
};

test('provider bytes stream to COS before EOF with MIME, expected size and overwrite protection', async () => {
  let controller, calls = 0;
  const bytes = new Uint8Array([137, 80, 78, 71, 13, 10, 26, 10, 0, 255, 123]);
  const body = new ReadableStream({ start(c) { controller = c; c.enqueue(bytes.subarray(0, 8)); } });
  const response = await handleCOSImageTransfer(await request({ source_headers: { Authorization: 'DO_NOT_FORWARD' } }), env, async (url, options) => {
    calls++;
    expect(options.redirect).toBe('manual');
    expect(options.headers.Authorization).toBeUndefined();
    if (!options.method) {
      expect(url).toBe(sourceURL);
      expect(options.headers).toEqual({ Accept: 'image/png, image/jpeg, image/webp, image/gif, image/svg+xml', 'Accept-Encoding': 'identity' });
      return source(body);
    }
    expect(url).toBe(target());
    expect(options.method).toBe('PUT');
    expect(options.headers).toEqual({ 'Content-Type': 'image/png', 'x-cos-forbid-overwrite': 'true', 'x-cos-meta-expected-bytes': '11' });
    // A whole-image buffer would never reach this fetch until this EOF.
    controller.enqueue(bytes.subarray(8));
    controller.close();
    expect(new Uint8Array(await new Response(options.body).arrayBuffer())).toEqual(bytes);
    return new Response(null, { status: 200 });
  });
  expect(response.status).toBe(200);
  expect(response.headers.get('cache-control')).toBe('no-store');
  expect(await response.json()).toMatchObject({ size: 11, content_type: 'image/png', redirects: 0 });
  expect(calls).toBe(2);
});

test('known-length source uses the native pipe without a per-chunk JS transform', async () => {
  const media = source();
  media.body.pipeThrough = () => { throw new Error('unexpected JS source transform'); };
  const response = await handleCOSImageTransfer(await request(), env, async (url, options) => {
    if (!options.method) return media;
    expect(await new Response(options.body).text()).toBe('image-bytes');
    return new Response(null, { status: 200 });
  });
  expect(response.status).toBe(200);
  expect(await response.json()).toMatchObject({ size: 11 });
});

test('PNG, JPEG, WebP, GIF and SVG retain their normalized MIME', async () => {
  for (const mime of ['image/png', 'image/jpeg', 'image/webp', 'image/gif', 'image/svg+xml']) {
    const r = await handleCOSImageTransfer(await request(), env, async (url, options) => {
      if (!options.method) return source('image-bytes', { 'content-type': mime.toUpperCase() + '; charset=binary', 'content-encoding': 'identity' });
      expect(options.headers['Content-Type']).toBe(mime);
      return consume(url, options);
    });
    expect(await r.json()).toMatchObject({ size: 11, content_type: mime });
  }
});

test('route is disabled without the object bucket, and only accepts POST', async () => {
  const neverFetch = () => { throw Error('must not fetch'); };
  expect((await handleCOSImageTransfer(await request(), {}, neverFetch)).status).toBe(404);
  expect((await handleCOSImageTransfer(await request(), { ...env, COS_OBJECT_UPLOAD_HOST: '', COS_VIDEO_UPLOAD_HOST: host }, neverFetch)).status).toBe(404);
  for (const method of ['GET', 'PUT', 'DELETE']) {
    const r = await handleDeliveryRequest(new Request('https://delivery.example/internal/cos-image-transfer', { method }), env);
    expect(r.status).toBe(405);
    expect(await r.json()).toEqual({ error: 'method_not_allowed' });
  }
  const r = await handleDeliveryRequest(new Request('https://delivery.example/internal/cos-image-transfer', { method: 'POST' }), env);
  expect(r.status).toBe(400);
  expect(await r.json()).toEqual({ error: 'body_required' });
});

test('HMAC tampering, missing keys and cross-protocol replays never fetch', async () => {
  let calls = 0;
  const fetcher = () => { calls++; throw Error('must not fetch'); };
  expect((await handleCOSImageTransfer(await request({}, { tamper: true }), env, fetcher)).status).toBe(403);
  for (const domain of ['cos-image-upload-v1', 'cos-video-transfer-v1', 'video-transfer-v1']) {
    expect((await handleCOSImageTransfer(await request({}, { domain }), env, fetcher)).status).toBe(403);
  }
  expect((await handleCOSImageTransfer(await request(), { ...env, DELIVERY_SIGNING_KEYS: '' }, fetcher)).status).toBe(403);
  expect(calls).toBe(0);
});

test('private, IP, authenticated, non-HTTPS and internal API sources never fetch', async () => {
  let calls = 0;
  for (const source_url of ['http://images.example/x', 'https://127.0.0.1/x', 'https://[::1]/x',
    'https://10.0.0.1/x', 'https://2130706433/x', 'https://localhost/x', 'https://x.internal/x',
    'https://x.local/x', 'https://x.lan/x', 'https://x.home/x', 'https://user:secret@images.example/x',
    'https://images.example:8443/x', 'https://images.example/v1/videos/a', 'https://images.example/%76%31/videos/a',
    'https://images.example/x#fragment']) {
    expect((await handleCOSImageTransfer(await request({ source_url }), env, () => { calls++; })).status).toBe(400);
  }
  expect(calls).toBe(0);
});

test('prefix, target host/path/signature/overwrite binding, expiry and max size fail closed', async () => {
  let calls = 0;
  const now = Math.floor(Date.now() / 1000);
  for (const change of [
    { object_key: 'transient/video/v1/cos/' + '3'.repeat(32) },
    { object_key: 'transient/video/v1/image-reference/' + '3'.repeat(32) },
    { object_key: objectKey + '/extra' }, { object_key: objectKey.replace('cos-object', 'other') },
    { object_key: objectKey.replace('3'.repeat(32), 'A'.repeat(32)) },
    { target_url: target().replace(host, 'evil.example') }, { target_url: target().replace('https:', 'http:') },
    { target_url: target().replace(host, 'user:secret@' + host) }, { target_url: target() + '#fragment' },
    { target_url: target().replace(objectKey, 'another/key') }, { target_url: target().replace('600', '601') },
    { target_url: target().replace('600', '299') }, { target_url: target().replace('AWS4-HMAC-SHA256', 'none') },
    { target_url: target().replace('TARGET_SECRET', '') }, { target_url: target().replace('x-cos-forbid-overwrite', 'host') },
    { expires_at: now }, { expires_at: now + 121 }, { expires_at: String(now + 90) },
    { max_bytes: 5 * 1024 ** 3 + 1 }, { max_bytes: String(maxBytes) }, { max_bytes: null }, { max_bytes: 0 },
    { object_key: [objectKey] }, { source_url: [sourceURL] }, { target_url: [target()] },
  ]) expect((await handleCOSImageTransfer(await request(change), env, () => { calls++; })).status).toBe(400);
  expect((await handleCOSImageTransfer(await request(), { ...env, COS_OBJECT_UPLOAD_HOST: 'evil.example' }, () => { calls++; })).status).toBe(400);
  expect(calls).toBe(0);
});

test('unsafe redirects, invalid/oversize lengths, non-image MIME and encoded responses never PUT', async () => {
  const responses = [
    new Response(null, { status: 302, headers: { location: 'https://127.0.0.1/private' } }),
    new Response(null, { status: 204 }), new Response('x', { status: 403 }),
    source('x', { 'content-type': 'text/html' }), source('x', { 'content-type': 'application/octet-stream' }),
    source('x', { 'content-type': 'application/javascript' }), source('x', { 'content-type': 'text/plain' }),
    ...['', '0', '-1', '1.5', '11junk', '1e1', String(maxBytes + 1)].map(length => source('x', { 'content-length': length })),
    ...['gzip', 'br', 'deflate', 'identity, gzip'].map(encoding => source('x', { 'content-encoding': encoding })),
  ];
  for (const response of responses) {
    let calls = 0;
    const r = await handleCOSImageTransfer(await request(), env, () => { calls++; return Promise.resolve(response); });
    expect(r.status).toBe(422);
    expect(calls).toBe(1);
  }
});

test('exact 20 MiB is allowed without buffering, but truncation and overflow never succeed', async () => {
  let calls = 0;
  const max = await handleCOSImageTransfer(await request(), env, async (url, options) => {
    calls++;
    if (!options.method) return source(new ReadableStream(), { 'content-length': String(maxBytes) });
    return new Response(null, { status: 409 });
  });
  expect(max.status).toBe(409); expect(calls).toBe(2);
  for (const body of ['short', 'longer-than-eleven']) {
    const r = await handleCOSImageTransfer(await request(), env, async (url, options) => {
      if (!options.method) return source(body);
      return consume(url, options);
    });
    expect(r.status).toBe(502);
  }
  expect((await handleCOSImageTransfer(await request(), env, consume)).status).toBe(200);
});

test('COS rejects before consuming the stream without overwriting, deleting or leaking its XML', async () => {
  for (const status of [409, 403, 500, 307]) {
    let calls = 0;
    const cancelled = deferred();
    const r = await handleCOSImageTransfer(await request(), env, async (url, options) => {
      calls++;
      if (!options.method) return source(new ReadableStream({
        start(c) { c.enqueue(new TextEncoder().encode('image-bytes')); },
        cancel() { cancelled.resolve(); return new Promise(() => {}); },
      }));
      expect(options.method).toBe('PUT');
      expect(options.headers['x-cos-forbid-overwrite']).toBe('true');
      return new Response('<Error><Message>https://private.example/?key=DO_NOT_LOG</Message></Error>', {
        status, headers: { 'x-cos-request-id': 'cos-request-123', location: 'https://evil.example' },
      });
    });
    expect(r.status).toBe(status === 409 ? 409 : 502);
    expect(await r.json()).toMatchObject({ error: status === 409 ? 'cos_object_exists' : 'cos_put_failed', storage_status: status, storage_request_id: 'cos-request-123', stage: 'cos_put' });
    expect(calls).toBe(2);
    await cancelled.promise;
    expect((await handleCOSImageTransfer(await request(), env, consume)).status).toBe(200);
  }
}, 2000);

test('storage diagnostics retain safe base64 IDs but discard unsafe and oversized IDs', async () => {
  for (const id of ['NjAxZDExZDdfOTAyNDUzMTVfMTM1YV8xZGMyM2Q=', 'credential=SECRET', 'x'.repeat(200)]) {
    const r = await handleCOSImageTransfer(await request(), env, async (url, options) => {
      if (!options.method) return source();
      return new Response(null, { status: 400, headers: { 'x-cos-request-id': id } });
    });
    const receipt = await r.json();
    expect(receipt.storage_request_id).toBe(id.startsWith('NjAx') ? id : undefined);
  }
});

test('stalled cancellation on an invalid source or success body cannot retain a slot', async () => {
  for (const stage of ['source', 'storage']) {
    let cancelled = false;
    const stalled = () => new ReadableStream({ cancel() { cancelled = true; return new Promise(() => {}); } });
    const r = await handleCOSImageTransfer(await request(), env, async (url, options) => {
      if (!options.method) return stage === 'source' ? source(stalled(), { 'content-type': 'text/html' }) : source();
      await new Response(options.body).arrayBuffer();
      return new Response(stalled(), { status: 200 });
    });
    expect(r.status).toBe(stage === 'source' ? 422 : 200);
    expect(cancelled).toBe(true);
    expect((await handleCOSImageTransfer(await request(), env, consume)).status).toBe(200);
  }
}, 1000);

test('cancellation before fetch, during source fetch, and during upload releases the same-key slot', async () => {
  const before = new AbortController(); before.abort();
  let calls = 0;
  expect((await handleCOSImageTransfer(await request({}, { signal: before.signal }), env, () => { calls++; throw Error('must not fetch'); })).status).toBe(502);
  expect(calls).toBe(0);
  for (const stage of ['source', 'storage']) {
    const controller = new AbortController(), began = deferred();
    let signal;
    const pending = handleCOSImageTransfer(await request({}, { signal: controller.signal }), env, async (url, options) => {
      if (stage === 'storage' && !options.method) return source();
      signal = options.signal; began.resolve();
      return new Promise(() => {});
    });
    await began.promise; controller.abort();
    expect((await pending).status).toBe(502);
    expect(signal.aborted).toBe(true);
    expect((await handleCOSImageTransfer(await request(), env, consume)).status).toBe(200);
  }
}, 1000);

test('started transfers have no artificial timer or signature-expiry deadline', async () => {
  const began = deferred(), finish = deferred();
  const originalNow = Date.now();
  const signedRequest = await request();
  const timer = spyOn(globalThis, 'setTimeout').mockImplementation(() => { throw Error('unexpected transfer deadline'); });
  const clock = spyOn(Date, 'now').mockReturnValue(originalNow);
  try {
    const pending = handleCOSImageTransfer(signedRequest, env, async (url, options) => {
      if (options.method) return consume(url, options);
      began.resolve(); await finish.promise; return source();
    });
    await began.promise;
    clock.mockReturnValue(originalNow + 180000);
    finish.resolve();
    expect((await pending).status).toBe(200);
    expect(timer).not.toHaveBeenCalled();
  } finally { timer.mockRestore(); clock.mockRestore(); }
  expect((await handleCOSImageTransfer(await request(), env, consume)).status).toBe(200);
});

test('more than eight image transfers can stream while duplicate keys remain fenced', async () => {
  const controllers = [], pending = [];
  for (let i = 0; i < 8; i++) activeVideoTransfers.set('busy-image-test-' + i, true);
  try {
    for (let i = 0; i < 12; i++) {
      const object_key = 'transient/image/v1/cos-object/' + i.toString(16).repeat(32);
      const controller = new AbortController(), began = deferred();
      controllers.push(controller);
      pending.push(handleCOSImageTransfer(await request({ object_key, target_url: target(object_key) }, { signal: controller.signal }), env,
        async () => { began.resolve(); return new Promise(() => {}); }));
      await began.promise;
    }
    const duplicate = await handleCOSImageTransfer(await request(), env, consume);
    expect(duplicate.status).toBe(409);
    expect(await duplicate.json()).toEqual({ error: 'transfer_in_progress' });
    const other = 'transient/image/v1/cos-object/' + 'f'.repeat(32);
    expect((await handleCOSImageTransfer(await request({ object_key: other, target_url: target(other) }), env, consume)).status).toBe(200);
    const raw = JSON.stringify({ object_key: other, target_url: target(other).replace('host%3B', 'host%3Bcontent-md5%3B'),
      size: 11, content_type: 'image/png', content_md5: 'nXd/OF09/siBXSD3SWAm3A==', expires_at: Math.floor(Date.now() / 1000) + 90 });
    const inline = new Request('https://delivery.example/internal/cos-image-upload', { method: 'POST', body: 'image-bytes', headers: {
      'content-type': 'image/png', 'content-length': '11', 'x-transfer-metadata': encodeBase64Url(new TextEncoder().encode(raw)),
      'x-transfer-key-id': 'k1', 'x-transfer-signature': encodeBase64Url(await hmacSha256(key, new TextEncoder().encode('cos-image-upload-v1\n' + raw))),
    } });
    expect((await handleCOSImageUpload(inline, env, consume)).status).toBe(200);
  } finally {
    controllers.forEach(c => c.abort());
    await Promise.all(pending);
    for (let i = 0; i < 8; i++) activeVideoTransfers.delete('busy-image-test-' + i);
  }
  expect((await handleCOSImageTransfer(await request(), env, consume)).status).toBe(200);
});

test('safe cross-origin and relative HTTPS redirects are checked one hop at a time', async () => {
  let calls = 0, cancelled = 0;
  const incoming = await request({ max_bytes: undefined, source_headers: { Authorization: 'SOURCE_SECRET' } });
  incoming.headers.set('Authorization', 'Bearer CALLER_SECRET');
  incoming.headers.set('api-key', 'CALLER_API_SECRET');
  incoming.headers.set('Cookie', 'session=CALLER_COOKIE_SECRET');
  const r = await handleCOSImageTransfer(incoming, env, async (url, options) => {
    calls++;
    for (const name of ['authorization', 'api-key', 'cookie', 'x-transfer-signature']) {
      expect(new Headers(options.headers).has(name)).toBe(false);
    }
    if (options.method) return consume(url, options);
    expect(options.redirect).toBe('manual');
    expect(options.headers).toEqual({ Accept: 'image/png, image/jpeg, image/webp, image/gif, image/svg+xml', 'Accept-Encoding': 'identity' });
    const body = () => new ReadableStream({ cancel() { cancelled++; } });
    if (calls === 1) return new Response(body(), { status: 302, headers: { location: 'https://cdn.provider.example/next' } });
    if (calls === 2) return new Response(body(), { status: 307, headers: { location: '/final.png?token=REDIRECT_SECRET' } });
    expect(url).toBe('https://cdn.provider.example/final.png?token=REDIRECT_SECRET');
    return source();
  });
  expect(r.status).toBe(200);
  expect(await r.json()).toMatchObject({ size: 11, redirects: 2 });
  expect(calls).toBe(4);
  expect(cancelled).toBe(2);
});

test('every redirect rejects private, IP, authenticated and non-HTTPS destinations before fetch', async () => {
  for (const location of ['https://127.0.0.1/private', 'https://[::1]/private', 'https://169.254.169.254/latest',
    'https://metadata.google.internal/computeMetadata', 'https://10.0.0.1/private', 'https://2130706433/x',
    'https://secret:password@cdn.example/x', 'http://cdn.example/x', '//cdn.example:8443/x',
    'https://cdn.example/x#secret', 'https://cdn.example/%76%31/videos/private']) {
    let calls = 0;
    const r = await handleCOSImageTransfer(await request(), env, async () => {
      calls++; return new Response(null, { status: 302, headers: { location } });
    });
    expect(r.status).toBe(422); expect(calls).toBe(1);
  }
});

test('redirect loops and redirects without Location stop without PUT or leaking Location', async () => {
  for (const location of [undefined, sourceURL, 'https://next.provider.example/x']) {
    let calls = 0;
    const r = await handleCOSImageTransfer(await request(), env, async () => {
      calls++;
      return new Response(null, { status: 302, headers: location ? { location } : {} });
    });
    expect(r.status).toBe(422);
    expect((await r.text()).includes('provider.example')).toBe(false);
    expect(calls).toBe(location?.startsWith('https://next') ? 2 : 1);
  }
});

test('unknown Content-Length streams before EOF and returns the actual size for HEAD verification', async () => {
  let sourceController, putStarted = false;
  const chunks = new TextEncoder().encode('streamed-image-without-declared-length');
  const body = new ReadableStream({ start(c) { sourceController = c; c.enqueue(chunks.subarray(0, 5)); } });
  const r = await handleCOSImageTransfer(await request({ max_bytes: undefined }), env, async (url, options) => {
    if (!options.method) return new Response(body, { headers: { 'content-type': 'image/png' } });
    putStarted = true;
    expect(options.headers['x-cos-meta-expected-bytes']).toBeUndefined();
    expect(options.headers['Content-Length']).toBeUndefined();
    sourceController.enqueue(chunks.subarray(5)); sourceController.close();
    expect(new Uint8Array(await new Response(options.body).arrayBuffer())).toEqual(chunks);
    return new Response(null, { status: 200 });
  });
  expect(putStarted).toBe(true); expect(r.status).toBe(200);
  expect(await r.json()).toMatchObject({ size: chunks.byteLength, content_type: 'image/png' });
});

test('new jobs transfer more than 20 MiB without assembling an image buffer', async () => {
  const chunk = new Uint8Array(1024 * 1024);
  for (const knownLength of [true, false]) {
    let sent = 0, received = 0;
    const body = new ReadableStream({ pull(c) { if (sent++ < 24) c.enqueue(chunk); else c.close(); } });
    const r = await handleCOSImageTransfer(await request({ max_bytes: undefined }), env, async (url, options) => {
      if (!options.method) return new Response(body, { headers: { 'content-type': 'image/webp', ...(knownLength ? { 'content-length': String(24 * chunk.length) } : {}) } });
      const reader = options.body.getReader();
      for (;;) { const { value, done } = await reader.read(); if (done) break; received += value.length; }
      return new Response(null, { status: 200 });
    });
    expect(r.status).toBe(200);
    expect(received).toBe(24 * chunk.length);
    expect(await r.json()).toMatchObject({ size: received });
  }
});

test('COS single-PUT capability and old signed max_bytes remain enforced', async () => {
  let calls = 0;
  const oversized = await handleCOSImageTransfer(await request({ max_bytes: undefined }), env, async () => {
    calls++; return source('x', { 'content-length': String(5 * 1024 ** 3 + 1) });
  });
  expect(oversized.status).toBe(422); expect(calls).toBe(1);
  const old = await handleCOSImageTransfer(await request(), env, async () => source('x', { 'content-length': String(maxBytes + 1) }));
  expect(old.status).toBe(422);
  const unknown = await handleCOSImageTransfer(await request({ max_bytes: 10 }), env, async (url, options) => {
    if (!options.method) return new Response('image-bytes', { headers: { 'content-type': 'image/png' } });
    return consume(url, options);
  });
  expect(unknown.status).toBe(502);
  expect((await handleCOSImageTransfer(await request(), env, consume)).status).toBe(200);
});

test('empty or interrupted unknown-length sources cannot yield a successful receipt', async () => {
  for (const body of [new Uint8Array(0), new ReadableStream({ pull(c) { c.error(Error('SOURCE_SECRET')); } })]) {
    const r = await handleCOSImageTransfer(await request({ max_bytes: undefined }), env, async (url, options) => {
      if (!options.method) return new Response(body, { headers: { 'content-type': 'image/png' } });
      return consume(url, options);
    });
    expect(r.status).toBe(502);
    expect((await r.text()).includes('SOURCE_SECRET')).toBe(false);
  }
});

test('COS error status and safe Code survive without XML, signed URL or Message leaks', async () => {
  const warnings = [], logs = [];
  const warn = spyOn(console, 'warn').mockImplementation(value => warnings.push(value));
  const log = spyOn(console, 'log').mockImplementation(value => logs.push(value));
  try {
    for (const code of ['AccessDenied', 'SignatureDoesNotMatch', 'SECRET=https://cos.example/']) {
      const r = await handleCOSImageTransfer(await request(), env, async (url, options) => {
        if (!options.method) return source();
        return new Response(`<Error><Code>${code}</Code><RequestId>safe-request-1</RequestId><Message>${sourceURL} ${target()}</Message></Error>`, { status: 403 });
      });
      const receipt = await r.json();
      expect(receipt).toMatchObject({ storage_status: 403, storage_request_id: 'safe-request-1', stage: 'cos_put' });
      expect(receipt.storage_code).toBe(code.startsWith('SECRET') ? undefined : code);
      const exposed = JSON.stringify(receipt) + warnings.join('') + logs.join('');
      for (const secret of ['SOURCE_SECRET', 'TARGET_SECRET', 'REDIRECT_SECRET', 'SECRET=', '<Message>']) expect(exposed.includes(secret)).toBe(false);
    }
  } finally { warn.mockRestore(); log.mockRestore(); }
});

test('cancellation while streaming unknown length aborts storage and releases the same key', async () => {
  const controller = new AbortController(), began = deferred();
  let storageSignal;
  const pending = handleCOSImageTransfer(await request({ max_bytes: undefined }, { signal: controller.signal }), env, async (url, options) => {
    if (!options.method) return new Response(new ReadableStream(), { headers: { 'content-type': 'image/png' } });
    storageSignal = options.signal; began.resolve(); return new Promise(() => {});
  });
  await began.promise; controller.abort();
  const r = await pending;
  expect(r.status).toBe(502); expect(storageSignal.aborted).toBe(true);
  expect((await handleCOSImageTransfer(await request(), env, consume)).status).toBe(200);
});

test('a cancellation that never settles on a redirect body cannot block the next hop', async () => {
  let calls = 0;
  const r = await handleCOSImageTransfer(await request(), env, async (url, options) => {
    calls++;
    if (calls === 1) return new Response(new ReadableStream({ cancel() { return new Promise(() => {}); } }), {
      status: 302, headers: { location: 'https://next.provider.example/final.png' },
    });
    if (!options.method) return source();
    return consume(url, options);
  });
  expect(r.status).toBe(200); expect(calls).toBe(3);
});

test('global acceleration target is allowed only for the configured object bucket', async () => {
  const accelHost = 'objects-1234567890.cos.accelerate.myqcloud.com';
  const accelTarget = target().replace(host, accelHost);
  let putURL = '';
  const ok = await handleCOSImageTransfer(await request({ target_url: accelTarget }), env, async (url, options) => {
    if (!options.method) return source();
    putURL = url;
    return consume(url, options);
  });
  expect(ok.status).toBe(200);
  expect(putURL).toBe(accelTarget);

  let badCalls = 0;
  for (const badHost of [
    'other-1234567890.cos.accelerate.myqcloud.com',
    accelHost + '.',
    'evil.' + accelHost,
  ]) {
    expect((await handleCOSImageTransfer(await request({ target_url: target().replace(host, badHost) }), env, () => { badCalls++; })).status).toBe(400);
  }
  expect((await handleCOSImageTransfer(await request({ target_url: accelTarget }), { ...env, COS_OBJECT_UPLOAD_HOST: accelHost }, () => { badCalls++; })).status).toBe(400);
  // Inline upload endpoints must keep accelerate disabled even for the same configured bucket.
  const inlineRaw = JSON.stringify({
    object_key: objectKey,
    target_url: accelTarget.replace('host%3B', 'host%3Bcontent-md5%3B'),
    size: 11, content_type: 'image/png', content_md5: 'nXd/OF09/siBXSD3SWAm3A==',
    expires_at: Math.floor(Date.now() / 1000) + 90,
  });
  const inlineReq = new Request('https://delivery.example/internal/cos-image-upload', {
    method: 'POST', body: 'image-bytes', headers: {
      'content-type': 'image/png', 'content-length': '11',
      'x-transfer-metadata': encodeBase64Url(new TextEncoder().encode(inlineRaw)),
      'x-transfer-key-id': 'k1',
      'x-transfer-signature': encodeBase64Url(await hmacSha256(key, new TextEncoder().encode('cos-image-upload-v1\n' + inlineRaw))),
    },
  });
  expect((await handleCOSImageUpload(inlineReq, env, () => { badCalls++; })).status).toBe(400);
  expect(badCalls).toBe(0);
});
