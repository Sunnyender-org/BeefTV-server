import { test, expect } from 'bun:test';
import { handleCOSVideoTransfer, validCOSTarget } from './cos-video-transfer.js';
import { activeVideoTransfers } from './video-transfer.js';
import { encodeBase64Url, hmacSha256 } from './token.js';

// Bun does not provide workerd's native fixed-length stream. Keep the same
// truncation/overflow behavior here; the native primitive is tested on CF.
globalThis.FixedLengthStream ??= class extends TransformStream {
  constructor(size) {
    let count = 0;
    super({ transform(chunk, controller) { count += chunk.byteLength; if (count > size) throw Error('overflow'); controller.enqueue(chunk); },
      flush() { if (count !== size) throw Error('truncated'); } });
  }
};
const key = new Uint8Array(32).fill(41), objectKey = 'transient/video/v1/cos/' + '7'.repeat(32);
const host = 'video-1234567890.cos.ap-guangzhou.myqcloud.com';
function target(object = objectKey) {
  return `https://${host}/${object}?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=fixture&X-Amz-Expires=600&X-Amz-SignedHeaders=host%3Bx-cos-forbid-overwrite`;
}
async function request(change = {}, domain = 'cos-video-transfer-v1', tamper = false, signal) {
  const body = JSON.stringify({ object_key: objectKey, source_url: 'https://video.example/original.mp4', target_url: target(),
    expires_at: Math.floor(Date.now() / 1000) + 90, max_bytes: 256 * 1024 * 1024, ...change });
  const signature = encodeBase64Url(await hmacSha256(key, new TextEncoder().encode(domain + '\n' + body)));
  return new Request('https://delivery.example/internal/cos-video-transfer', { method: 'POST', body: body + (tamper ? ' ' : ''), signal,
    headers: { 'x-transfer-key-id': 'k1', 'x-transfer-signature': signature } });
}
function setup() {
  const env = { DELIVERY_SIGNING_KEYS: 'k1=' + encodeBase64Url(key), COS_VIDEO_UPLOAD_HOST: host };
  const calls = [];
  const fetcher = async (url, options) => {
    calls.push({ url, options });
    if (!options.method) return new Response('original-video', { headers: { 'content-type': 'video/mp4', 'content-length': '14' } });
    expect(options.headers['x-cos-forbid-overwrite']).toBe('true');
    expect(options.headers['x-cos-meta-expected-bytes']).toBe('14');
    expect(options.redirect).toBe('manual');
    expect(await new Response(options.body).text()).toBe('original-video');
    return new Response(null, { status: 200 });
  };
  return { env, calls, fetcher };
}
test('source flows straight into COS with no R2 binding or credential forwarding', async () => {
  const s = setup(), r = await handleCOSVideoTransfer(await request(), s.env, s.fetcher);
  expect(r.status).toBe(200); expect((await r.json()).size).toBe(14); expect(s.calls.length).toBe(2);
  expect(s.calls[0].options.headers.Authorization).toBeUndefined();
  expect(s.calls[0].options.redirect).toBe('manual');
  expect(s.calls[1].url).toBe(target());
});
test('legacy COS replicas use the same off-origin transfer', async () => {
  const s = setup(), legacy = 'transient/video/v1/' + '8'.repeat(32);
  const r = await handleCOSVideoTransfer(await request({ object_key: legacy, target_url: target(legacy) }), s.env, s.fetcher);
  expect(r.status).toBe(200);
});
test('tampering, cross-protocol replay, expiry and arbitrary upload targets never fetch', async () => {
  const s = setup();
  expect((await handleCOSVideoTransfer(await request({}, undefined, true), s.env, s.fetcher)).status).toBe(403);
  expect((await handleCOSVideoTransfer(await request({}, 'video-transfer-v1'), s.env, s.fetcher)).status).toBe(403);
  for (const change of [{ expires_at: 0 }, { source_url: 'https://127.0.0.1/x' }, { object_key: 'artifact/file/v1/123' },
    { max_bytes: 0 }, { max_bytes: -1 }, { max_bytes: 2 * 1024 * 1024 * 1024 + 1 },
    { target_url: target().replace(host, 'evil.example') }, { target_url: target().replace('https:', 'http:') },
    { target_url: target().replace(objectKey, 'other') }, { target_url: target().replace('600', '1201') }, { target_url: target().replace('600', '3600') },
    { target_url: target().replace('x-cos-forbid-overwrite', 'other') }]) {
    expect((await handleCOSVideoTransfer(await request(change), s.env, s.fetcher)).status).toBe(400);
  }
  expect(s.calls.length).toBe(0);
  expect((await handleCOSVideoTransfer(await request(), { ...s.env, COS_VIDEO_UPLOAD_HOST: '' }, s.fetcher)).status).toBe(404);
});
test('2 GiB video transfer accepts 900s COS presigned PUT and enforces requested max_bytes', async () => {
  const s = setup();
  const r = await handleCOSVideoTransfer(await request({ max_bytes: 2 * 1024 * 1024 * 1024, target_url: target().replace('600', '900') }), s.env, s.fetcher);
  expect(r.status).toBe(200);
  const s2 = setup();
  const over = await handleCOSVideoTransfer(await request({ max_bytes: 2 * 1024 * 1024 * 1024, target_url: target().replace('600', '900') }), s2.env,
    async () => new Response('x', { headers: { 'content-type': 'video/mp4', 'content-length': String(2 * 1024 * 1024 * 1024 + 1) } }));
  expect(over.status).toBe(422);
});
test('HTML, redirects, unknown length and overflow sources never reach COS', async () => {
  for (const response of [new Response('x', { headers: { 'content-type': 'text/html', 'content-length': '1' } }),
    new Response(null, { status: 302, headers: { location: 'https://evil.example' } }),
    new Response('x', { headers: { 'content-type': 'video/mp4' } }),
    new Response('x', { headers: { 'content-type': 'video/mp4', 'content-length': String(257 * 1024 * 1024) } })]) {
    const s = setup(); let calls = 0;
    const r = await handleCOSVideoTransfer(await request(), s.env, async () => { calls++; return response; });
    expect(r.status).toBe(422); expect(calls).toBe(1);
  }
});
test('truncated body cannot produce a successful receipt', async () => {
  const s = setup();
  const r = await handleCOSVideoTransfer(await request(), s.env, async (url, options) => {
    if (!options.method) return new Response('short', { headers: { 'content-type': 'video/mp4', 'content-length': '14' } });
    await new Response(options.body).arrayBuffer(); return new Response(null, { status: 200 });
  });
  expect(r.status).toBe(502); expect(activeVideoTransfers.size).toBe(0);
});
test('existing object conflict cancels upstream and never deletes or overwrites', async () => {
  const s = setup();
  const r = await handleCOSVideoTransfer(await request(), s.env, async (url, options) => {
    if (!options.method) return s.fetcher(url, options);
    await new Response(options.body).arrayBuffer(); return new Response(null, { status: 409 });
  });
  expect(r.status).toBe(409); expect((await r.json()).error).toBe('cos_object_exists'); expect(activeVideoTransfers.size).toBe(0);
});
test('COS rejection before consuming the upload releases backpressure and the transfer slot', async () => {
  const s = setup();
  const r = await handleCOSVideoTransfer(await request(), s.env, async (url, options) => {
    if (!options.method) return s.fetcher(url, options);
    return new Response(null, { status: 409 });
  });
  expect(r.status).toBe(409); expect(activeVideoTransfers.size).toBe(0);
});
test('shared concurrency ceiling and request cancellation leave a retryable slot', async () => {
  const s = setup();
  for (let n = 0; n < 8; n++) activeVideoTransfers.set('busy-' + n, true);
  try { expect((await handleCOSVideoTransfer(await request(), s.env, s.fetcher)).status).toBe(429); }
  finally { activeVideoTransfers.clear(); }
  const c = new AbortController(); c.abort();
  const r = await handleCOSVideoTransfer(await request({}, undefined, false, c.signal), s.env, async (url, options) => {
    expect(options.signal.aborted).toBe(true); throw Error('cancelled');
  });
  expect(r.status).toBe(502); expect(activeVideoTransfers.size).toBe(0);
  expect((await handleCOSVideoTransfer(await request(), s.env, s.fetcher)).status).toBe(200);
});
test('signed audio control streams to existing COS prefix with a separate MIME and size budget', async () => {
 const s = setup(); let reads = 0, writes = 0;
 const r = await handleCOSVideoTransfer(await request({media_type:'audio',max_bytes:64*1024*1024,target_url:target()}),s.env,async (url,options)=>{
  if (!options.method) { reads++; expect(options.headers.Accept).toBe('audio/*'); return new Response('audio',{headers:{'content-type':'audio/mpeg','content-length':'5'}}); }
  writes++; expect(options.headers['Content-Type']).toBe('audio/mpeg');expect(await new Response(options.body).text()).toBe('audio');return new Response(null,{status:200});
 });
 expect(r.status).toBe(200);expect((await r.json()).size).toBe(5);expect(reads).toBe(1);expect(writes).toBe(1);
 const sOver = setup();
 expect((await handleCOSVideoTransfer(await request({media_type:'audio',max_bytes:64*1024*1024,target_url:target().replace('600','601')}),sOver.env,sOver.fetcher)).status).toBe(400);
});
test('audio wrong MIME, oversized source and forged media type cannot create a COS object', async () => {
 for (const [mime,size] of [['video/mp4',5],['text/html',5],['audio/mpeg',65*1024*1024]]) {
  const s=setup();let calls=0;
  const r=await handleCOSVideoTransfer(await request({media_type:'audio',max_bytes:64*1024*1024}),s.env,async ()=>{calls++;return new Response('audio',{headers:{'content-type':mime,'content-length':String(size)}});});
  expect(r.status).toBe(422);expect(calls).toBe(1);
 }
 const s=setup();
 expect((await handleCOSVideoTransfer(await request({media_type:'arbitrary'}),s.env,s.fetcher)).status).toBe(400);
 expect((await handleCOSVideoTransfer(await request({media_type:'audio'}),s.env,s.fetcher)).status).toBe(400);
 expect(s.calls.length).toBe(0);
});
test('global acceleration target is allowed only for the configured bucket', async () => {
  const accelHost = 'video-1234567890.cos.accelerate.myqcloud.com';
  const accelTarget = target().replace(host, accelHost);
  const s = setup();
  const ok = await handleCOSVideoTransfer(await request({ target_url: accelTarget }), s.env, s.fetcher);
  expect(ok.status).toBe(200);
  expect(s.calls.length).toBe(2);
  expect(s.calls[1].url).toBe(accelTarget);

  const sBad = setup();
  for (const badHost of [
    'other-1234567890.cos.accelerate.myqcloud.com',
    accelHost + '.',
    'evil.' + accelHost,
  ]) {
    expect((await handleCOSVideoTransfer(await request({ target_url: target().replace(host, badHost) }), sBad.env, sBad.fetcher)).status).toBe(400);
  }
  expect((await handleCOSVideoTransfer(await request({ target_url: accelTarget }), { ...sBad.env, COS_VIDEO_UPLOAD_HOST: accelHost }, sBad.fetcher)).status).toBe(400);
  expect(validCOSTarget({ object_key: objectKey, target_url: accelTarget }, host)).toBe(false);
  expect(validCOSTarget({ object_key: objectKey, target_url: accelTarget }, host, ['x-cos-forbid-overwrite'], 600, true)).toBe(true);
  expect(sBad.calls.length).toBe(0);
});
