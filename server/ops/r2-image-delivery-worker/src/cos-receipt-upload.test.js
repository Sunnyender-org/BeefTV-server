import { test, expect } from 'bun:test';
import { createHash } from 'node:crypto';
import { handleCOSReceiptUpload } from './cos-receipt-upload.js';
import { handleCOSImageUpload } from './cos-image-upload.js';
import { handleCOSImageTransfer } from './cos-image-transfer.js';
import { handleCOSVideoTransfer } from './cos-video-transfer.js';
import { handleDeliveryRequest } from './index.js';
import { encodeBase64Url, hmacSha256 } from './token.js';

globalThis.FixedLengthStream ??= class extends TransformStream {
  constructor(size) {
    let n = 0;
    super({ transform(chunk, c) { n += chunk.byteLength; if (n > size) throw Error('overflow'); c.enqueue(chunk); }, flush() { if (n !== size) throw Error('truncated'); } });
  }
};
const key = new Uint8Array(32).fill(59);
const host = 'objects-1234567890.cos.ap-guangzhou.myqcloud.com';
const objectKey = 'receipt/image/v1/cos-object/' + 'a'.repeat(32);
const target = `https://${host}/${objectKey}?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=fixture&X-Amz-Expires=600&X-Amz-SignedHeaders=host%3Bcontent-md5%3Bx-cos-forbid-overwrite`;
const env = { COS_OBJECT_UPLOAD_HOST: host, COS_VIDEO_UPLOAD_HOST: 'video-1234567890.cos.ap-guangzhou.myqcloud.com', DELIVERY_SIGNING_KEYS: 'k1=' + encodeBase64Url(key) };
const md5 = data => createHash('md5').update(data).digest('base64');
const defaults = () => ({ object_key: objectKey, target_url: target, size: 7, content_type: 'application/octet-stream', content_md5: md5('receipt'), expires_at: Math.floor(Date.now() / 1000) + 90 });
async function request(change = {}, body = 'receipt', domain = 'cos-receipt-upload-v1') {
  const job = { ...defaults(), ...change }, raw = JSON.stringify(job);
  const signature = encodeBase64Url(await hmacSha256(key, new TextEncoder().encode(domain + '\n' + raw)));
  return new Request('https://delivery.example/internal/cos-receipt-upload', { method: 'POST', body, headers: {
    'content-type': job.content_type, 'content-length': String(job.size), 'x-transfer-metadata': encodeBase64Url(new TextEncoder().encode(raw)),
    'x-transfer-key-id': 'k1', 'x-transfer-signature': signature,
  }});
}
const consume = async (url, options) => { await new Response(options.body).arrayBuffer(); return new Response(null, { status: 200 }); };

test('receipt streams original bytes once into exact COS key with signed digest and no overwrite', async () => {
  let calls = 0;
  const result = await handleCOSReceiptUpload(await request(), env, async (url, options) => {
    calls++;
    expect(url).toBe(target); expect(options.method).toBe('PUT'); expect(options.redirect).toBe('manual');
    expect(options.headers).toEqual({ 'Content-Type': 'application/octet-stream', 'Content-MD5': md5('receipt'), 'x-cos-forbid-overwrite': 'true' });
    expect(await new Response(options.body).text()).toBe('receipt');
    return new Response(null, { status: 200 });
  });
  expect(result.status).toBe(200); expect((await result.json()).size).toBe(7); expect(calls).toBe(1);
});

test('receipt route requires configured object bucket and POST', async () => {
  expect((await handleDeliveryRequest(await request(), {})).status).toBe(404);
  expect((await handleCOSReceiptUpload(await request(), { ...env, COS_OBJECT_UPLOAD_HOST: '' })).status).toBe(404);
  expect((await handleCOSReceiptUpload(new Request('https://delivery.example/internal/cos-receipt-upload'), env)).status).toBe(405);
});

test('receipt HMAC cannot be replayed into images or videos, and their HMAC cannot authorize receipts', async () => {
  let writes = 0;
  const forbidden = async () => { writes++; throw Error('must not write'); };
  for (const domain of ['cos-image-upload-v1', 'cos-image-transfer-v1', 'cos-video-transfer-v1', 'video-transfer-v1']) {
    expect((await handleCOSReceiptUpload(await request({}, 'receipt', domain), env, forbidden)).status).toBe(403);
  }
  expect((await handleCOSImageUpload(await request(), env, forbidden)).status).toBe(403);
  for (const [handler, domain] of [[handleCOSImageTransfer, 'cos-image-transfer-v1'], [handleCOSVideoTransfer, 'cos-video-transfer-v1']]) {
    const raw = JSON.stringify(defaults());
    for (const signingDomain of ['cos-receipt-upload-v1', domain]) {
      const signature = encodeBase64Url(await hmacSha256(key, new TextEncoder().encode(signingDomain + '\n' + raw)));
      const req = new Request('https://delivery.example/internal/test', { method: 'POST', body: raw, headers: { 'x-transfer-key-id': 'k1', 'x-transfer-signature': signature } });
      expect((await handler(req, env, forbidden)).status).toBe(signingDomain === domain ? 400 : 403);
    }
  }
  expect((await handleCOSImageUpload(await request({}, 'receipt', 'cos-image-upload-v1'), env, forbidden)).status).toBe(400);
  expect(writes).toBe(0);
});

test('tampered metadata, missing or unknown signing key, and oversized metadata never write', async () => {
  let writes = 0;
  const forbidden = async () => { writes++; throw Error('must not write'); };
  for (const mutate of [
    r => r.headers.set('x-transfer-metadata', encodeBase64Url(new TextEncoder().encode(JSON.stringify({ ...defaults(), size: 8 })))),
    r => r.headers.delete('x-transfer-signature'), r => r.headers.set('x-transfer-key-id', 'unknown'),
    r => r.headers.set('x-transfer-metadata', 'x'.repeat(22001)), r => r.headers.set('x-transfer-metadata', '***'),
  ]) {
    const req = await request(); mutate(req);
    expect((await handleCOSReceiptUpload(req, env, forbidden)).status).toBe(403);
  }
  expect(writes).toBe(0);
});

test('noncanonical key, wrong host, MIME, expiry, size and unsigned constraints fail before COS PUT', async () => {
  let writes = 0;
  const forbidden = async () => { writes++; throw Error('must not write'); };
  const now = Math.floor(Date.now() / 1000);
  const invalidKeys = [objectKey.toUpperCase(), objectKey + '/x', objectKey + ' ', 'receipt/image/v1/' + 'a'.repeat(32),
    'transient/image/v1/cos-object/' + 'a'.repeat(32), 'transient/video/v1/' + 'a'.repeat(32), objectKey.replace('cos-object/', '../cos-object/')];
  const invalidURLs = [target.replace(host, env.COS_VIDEO_UPLOAD_HOST), target.replace(host, 'evil.example'), target.replace('https:', 'http:'),
    target.replace(host, host + ':444'), target.replace(host, 'user@' + host), target + '#fragment',
    target.replace(objectKey, objectKey.replace('cos-object/', '%63os-object/')), target.replace('content-md5', 'other'),
    target.replace('x-cos-forbid-overwrite', 'other'), target.replace('X-Amz-Signature=fixture', 'X-Amz-Signature='),
    target.replace('X-Amz-Expires=600', 'X-Amz-Expires=601')];
  for (const change of [
    ...invalidKeys.map(object_key => ({ object_key })), ...invalidURLs.map(target_url => ({ target_url })),
    { content_type: 'application/json' }, { content_type: 'image/png' }, { content_md5: 'invalid' },
    { expires_at: now }, { expires_at: now + 121 }, { size: 0 }, { size: 64 * 1024 * 1024 + 1 }, { size: 7.1 },
  ]) expect((await handleCOSReceiptUpload(await request(change), env, forbidden)).status).toBe(400);
  for (const [name, value] of [['content-length', '8'], ['content-length', '07'], ['content-type', 'application/json']]) {
    const req = await request(); req.headers.set(name, value);
    expect((await handleCOSReceiptUpload(req, env, forbidden)).status).toBe(400);
  }
  expect(writes).toBe(0);
});

test('truncated and overlength bodies abort PUT and cannot commit an object', async () => {
  for (const body of ['short', 'receipt-too-long']) {
    let committed = false, signal;
    const response = await handleCOSReceiptUpload(await request({}, body), env, async (url, options) => {
      signal = options.signal;
      await new Response(options.body).arrayBuffer();
      committed = true;
      return new Response(null, { status: 200 });
    });
    expect(response.status).toBe(502); expect((await response.json()).error).toBe('receipt_stream_failed');
    expect(committed).toBe(false); expect(signal.aborted).toBe(true);
  }
  expect((await handleCOSReceiptUpload(await request(), env, consume)).status).toBe(200);
});

test('COS rejects digest mismatch and existing object without an overwrite or raw diagnostic leak', async () => {
  for (const status of [400, 409]) {
    const req = await request(status === 400 ? { content_md5: md5('another') } : {});
    const response = await handleCOSReceiptUpload(req, env, async (url, options) => {
      const body = await new Response(options.body).text();
      expect(options.headers['x-cos-forbid-overwrite']).toBe('true');
      if (status === 400) expect(options.headers['Content-MD5']).not.toBe(md5(body));
      return new Response('<Error><Code>' + (status === 400 ? 'BadDigest' : 'ObjectAlreadyExists') + '</Code><Message>signed-url=SECRET</Message></Error>', { status });
    });
    expect(response.status).toBe(502);
    const receipt = await response.json();
    expect(receipt.storage_status).toBe(status); expect(receipt.error).toBe('cos_put_failed'); expect(JSON.stringify(receipt)).not.toContain('SECRET');
  }
});

test('7,440,161 bytes use streaming backpressure without reading the entire receipt at ingress', async () => {
  const size = 7_440_161, chunk = new Uint8Array(65536);
  let produced = 0, received = 0, began = false;
  const body = new ReadableStream({ pull(c) {
    if (produced === size) { c.close(); return; }
    if (produced > 3 * chunk.length) expect(began).toBe(true);
    const next = chunk.subarray(0, Math.min(chunk.length, size - produced));
    produced += next.length; c.enqueue(next);
  }});
  const req = await request({ size }, body);
  for (const name of ['text', 'json', 'arrayBuffer', 'blob', 'formData', 'clone']) req[name] = () => { throw Error('whole receipt buffering'); };
  const response = await handleCOSReceiptUpload(req, env, async (url, options) => {
    began = true; expect(produced).toBeLessThan(size);
    const reader = options.body.getReader();
    for (;;) { const { value, done } = await reader.read(); if (done) break; received += value.length; }
    return new Response(null, { status: 200 });
  });
  expect(response.status).toBe(200); expect(received).toBe(size); expect((await response.json()).size).toBe(size);
});

test('duplicate key is rejected during one upload and abort releases the key even if fetch stalls', async () => {
  let started;
  const entered = new Promise(resolve => { started = resolve; });
  const controller = new AbortController();
  const req = new Request(await request(), { signal: controller.signal });
  const pending = handleCOSReceiptUpload(req, env, async () => { started(); return new Promise(() => {}); });
  await entered;
  expect((await handleCOSReceiptUpload(await request(), env, consume)).status).toBe(409);
  controller.abort();
  expect((await pending).status).toBe(502);
  expect((await handleCOSReceiptUpload(await request(), env, consume)).status).toBe(200);
}, 1000);
