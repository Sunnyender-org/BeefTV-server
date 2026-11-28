import { decodeBase64Url, hmacSha256, parseKeyring, timingSafeEqual } from './token.js';

export const MAX_VIDEO_BYTES = 2 * 1024 * 1024 * 1024;
const MAX_BYTES = MAX_VIDEO_BYTES;
export const activeVideoTransfers = new Map();
const active = activeVideoTransfers;
const json = (status, value) => new Response(JSON.stringify(value), { status, headers: { 'content-type': 'application/json', 'cache-control': 'no-store' } });

export function allowedVideoSource(raw) {
  try {
    const u = new URL(raw);
    // URLs come from persisted provider responses via an authenticated control
    // message. Provider CDN domains may change without operator configuration.
    const host = u.hostname.toLowerCase().replace(/\.$/, '');
    return u.protocol === 'https:' && !u.username && !u.password && !u.port &&
      /^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(host) &&
      !['.localhost', '.local', '.internal', '.lan', '.home'].some(suffix => host.endsWith(suffix)) &&
      !decodeURIComponent(u.pathname).startsWith('/v1/videos/') && !u.hash;
  } catch { return false; }
}

export async function handleVideoTransfer(request, env, fetchImpl = fetch) {
  return transferVideo(request, env, fetchImpl, 'video-transfer-v1', /^transient\/video\/v1\/[0-9a-f]{32}$/, MAX_BYTES);
}

export async function handleVideoArchive(request, env, fetchImpl = fetch) {
  return transferVideo(request, env, fetchImpl, 'video-archive-v1', /^artifact\/file\/v1\/[0-9a-f]{32}$/, 100 * 1024 * 1024);
}

async function transferVideo(request, env, fetchImpl, domain, keyPattern, maxBytes) {
  if (env.VIDEO_TRANSFER_ENABLED !== 'true') return json(404, { error: 'not_found' });
  if (request.method !== 'POST') return json(405, { error: 'method_not_allowed' });
  const authorized = await authorizeVideoTransfer(request, env, domain);
  if (authorized.error) return authorized.error;
  const job = authorized.job;
  const now = Math.floor(Date.now() / 1000);
  if (!Number.isInteger(job.expires_at) || job.expires_at <= now || job.expires_at > now + 120 ||
      !keyPattern.test(job.object_key) ||
      !Number.isSafeInteger(job.max_bytes) || job.max_bytes <= 0 || job.max_bytes > maxBytes ||
      !allowedVideoSource(job.source_url)) return json(400, { error: 'invalid_transfer' });
  const effectiveMax = job.max_bytes;
  if (!env.DELIVERY_BUCKET) return json(503, { error: 'storage_unavailable' });
  if (active.has(job.object_key)) return json(409, { error: 'transfer_in_progress' });
  if (active.size >= 8) return json(429, { error: 'transfer_busy' });
  active.set(job.object_key, true);
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), 840000);
  const began = Date.now();
  try {
    const prior = await env.DELIVERY_BUCKET.head(job.object_key);
    if (prior) return prior.size > 0 && prior.size <= effectiveMax && Number(prior.customMetadata?.expected_bytes) === prior.size ? json(200, { size: prior.size, reused: true }) : json(409, { error: 'invalid_existing_object' });
    const media = await fetchImpl(job.source_url, { redirect: 'manual', signal: controller.signal, headers: { Accept: 'video/*', 'Accept-Encoding': 'identity' } });
    const length = Number(media.headers.get('content-length'));
    const mime = (media.headers.get('content-type') || '').split(';')[0].trim();
    if (!media.ok || media.status !== 200 || !media.body || !Number.isSafeInteger(length) || length <= 0 || length > effectiveMax || !['video/mp4', 'video/quicktime', 'application/octet-stream'].includes(mime)) {
      await media.body?.cancel(); return json(422, { error: 'invalid_source_response' });
    }
    // Native fetch body retains a known length for R2 streaming. No full video
    // buffer, and a retry cannot overwrite an already committed object.
    const object = await env.DELIVERY_BUCKET.put(job.object_key, media.body, {
      onlyIf: new Headers({ 'If-None-Match': '*' }), httpMetadata: { contentType: mime === 'application/octet-stream' ? 'video/mp4' : mime },
      customMetadata: { expected_bytes: String(length) },
    });
    const stored = object || await env.DELIVERY_BUCKET.head(job.object_key);
    if (!stored || stored.size !== length) {
      if (object) await env.DELIVERY_BUCKET.delete(job.object_key);
      return json(502, { error: 'object_size_mismatch' });
    }
    console.log(JSON.stringify({ event: 'video_transfer_ready', bytes: stored.size, duration_ms: Date.now() - began }));
    return json(200, { size: stored.size, transfer_ms: Date.now() - began });
  } catch { return json(502, { error: 'transfer_failed' }); }
  finally { clearTimeout(timer); controller.abort(); active.delete(job.object_key); }
}

export async function authorizeVideoTransfer(request, env, domain) {
  let raw = '';
  try {
    const reader = request.body?.getReader();
    if (!reader) return { error: json(400, { error: 'body_required' }) };
    const chunks = []; let length = 0;
    for (;;) {
      const { value, done } = await reader.read(); if (done) break;
      length += value.byteLength;
      if (length > 16384) { await reader.cancel(); return { error: json(413, { error: 'body_too_large' }) }; }
      chunks.push(value);
    }
    const bytes = new Uint8Array(length); let offset = 0;
    for (const c of chunks) { bytes.set(c, offset); offset += c.length; }
    raw = new TextDecoder('utf-8', { fatal: true }).decode(bytes);
  } catch { return { error: json(403, { error: 'invalid_authorization' }) }; }
  return authorizeTransferMetadata(request, env, domain, raw);
}

// Inline uploads authenticate bounded metadata rather than buffering their body.
// The signed storage capability binds the body's digest and declared length.
export async function authorizeTransferMetadata(request, env, domain, raw) {
  try {
    if (!raw || raw.length > 16384) throw new Error('metadata');
    const keyring = parseKeyring(env.DELIVERY_SIGNING_KEYS);
    const key = keyring.keys.get(request.headers.get('x-transfer-key-id'));
    if (!key) throw new Error('key');
    const expected = await hmacSha256(key, new TextEncoder().encode(domain + '\n' + raw));
    if (!timingSafeEqual(expected, decodeBase64Url(request.headers.get('x-transfer-signature') || ''))) throw new Error('signature');
  } catch { return { error: json(403, { error: 'invalid_authorization' }) }; }
  let job;
  try { job = JSON.parse(raw); } catch { return { error: json(400, { error: 'invalid_body' }) }; }
  if (!job || typeof job !== 'object' || Array.isArray(job)) return { error: json(400, { error: 'invalid_body' }) };
  return { job };
}
