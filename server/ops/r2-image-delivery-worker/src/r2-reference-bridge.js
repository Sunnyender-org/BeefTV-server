import { authorizeVideoTransfer } from './video-transfer.js';

const MAX_IMAGE_BYTES = 30 * 1024 * 1024;
const MAX_VIDEO_BYTES = 200 * 1024 * 1024;
const BRIDGE_TIMEOUT_MS = 28000;
const COS_HOST_RE = /^([a-z0-9][a-z0-9-]*-[0-9]+)\.cos\.ap-(beijing|beijing-1|shanghai|guangzhou|chengdu|chongqing|nanjing)\.myqcloud\.com$/;
const OBJECT_KEY_RE = /^transient\/(image|video)\/v1\/([0-9a-f]{32})$/;
const ALLOWED_MIMES = new Set([
  'image/png',
  'image/jpeg',
  'image/webp',
  'image/gif',
  'image/bmp',
  'image/tiff',
  'video/mp4',
  'video/quicktime',
  'audio/mpeg',
  'audio/wav',
  'text/plain',
]);

export const activeReferenceBridges = new Set();

const json = (status, value) => Response.json(value, { status, headers: { 'cache-control': 'no-store' } });

function cancelBody(body) {
  if (body && !body.locked) body.cancel().catch(() => {});
}

function allowedBridgeCOSHosts(env) {
  const hosts = new Set();
  for (const raw of [env?.COS_OBJECT_UPLOAD_HOST, env?.COS_VIDEO_UPLOAD_HOST]) {
    const host = String(raw || '').trim().toLowerCase();
    const match = COS_HOST_RE.exec(host);
    if (!match) continue;
    hosts.add(host);
    hosts.add(`${match[1]}.cos.accelerate.myqcloud.com`);
  }
  return hosts;
}

export function validBridgeCOSSource(job, env) {
  const match = OBJECT_KEY_RE.exec(String(job?.object_key || ''));
  if (!match) return null;
  const [, kind, objectID] = match;
  const maxAllowed = kind === 'image' ? MAX_IMAGE_BYTES : MAX_VIDEO_BYTES;
  if (!Number.isSafeInteger(job.max_bytes) || job.max_bytes <= 0 || job.max_bytes > maxAllowed) {
    return null;
  }
  const allowedHosts = allowedBridgeCOSHosts(env);
  if (allowedHosts.size === 0) return null;
  try {
    const u = new URL(String(job.source_url || ''));
    const hasSignature = !!(u.searchParams.get('X-Amz-Signature') || u.searchParams.get('q-signature'));
    if (
      u.protocol !== 'https:' ||
      !allowedHosts.has(u.hostname.toLowerCase()) ||
      u.port ||
      u.username ||
      u.password ||
      u.hash ||
      !hasSignature ||
      u.pathname !== `/transient/${kind}/v1/cos-object/${objectID}`
    ) {
      return null;
    }
    return { kind, objectID, maxBytes: job.max_bytes };
  } catch {
    return null;
  }
}

// Mirrors one private signed COS transient reference object into the local R2
// DELIVERY_BUCKET at the Cloudflare edge so overseas model providers can pull
// it via /o/<token>/<filename> without routing media bytes through the API host.
export async function handleR2ReferenceBridge(request, env, fetchImpl = fetch) {
  if (allowedBridgeCOSHosts(env).size === 0) return json(404, { error: 'not_found' });
  if (request.method !== 'POST') return json(405, { error: 'method_not_allowed' });
  const authorized = await authorizeVideoTransfer(request, env, 'r2-reference-bridge-v1');
  if (authorized.error) return authorized.error;
  if (!env.DELIVERY_BUCKET) return json(503, { error: 'storage_unavailable' });

  const job = authorized.job;
  const now = Math.floor((env.nowMs || Date.now()) / 1000);
  const spec = validBridgeCOSSource(job, env);
  if (
    !Number.isInteger(job.expires_at) ||
    job.expires_at <= now ||
    job.expires_at > now + 120 ||
    !spec
  ) {
    return json(400, { error: 'invalid_transfer' });
  }

  if (activeReferenceBridges.has(job.object_key)) return json(409, { error: 'transfer_in_progress' });
  if (activeReferenceBridges.size >= 16) return json(429, { error: 'transfer_busy' });
  activeReferenceBridges.add(job.object_key);

  const controller = new AbortController();
  const abort = () => controller.abort();
  request.signal?.addEventListener('abort', abort, { once: true });
  const timer = setTimeout(abort, BRIDGE_TIMEOUT_MS);
  const started = Date.now();
  let source;
  try {
    if (request.signal?.aborted) controller.abort();
    const prior = await env.DELIVERY_BUCKET.head(job.object_key);
    if (prior) {
      const priorMime = String(prior.httpMetadata?.contentType || '').split(';')[0].trim().toLowerCase();
      const expectedRaw = prior.customMetadata?.expected_bytes;
      const expectedOK = expectedRaw === undefined || Number(expectedRaw) === prior.size;
      if (prior.size > 0 && prior.size <= spec.maxBytes && ALLOWED_MIMES.has(priorMime) && expectedOK) {
        return json(200, { size: prior.size, content_type: priorMime, reused: true });
      }
      return json(409, { error: 'invalid_existing_object' });
    }

    source = await fetchImpl(job.source_url, {
      redirect: 'manual',
      signal: controller.signal,
      headers: { 'Accept-Encoding': 'identity' },
    });
    const rawLength = source.headers.get('content-length');
    const length = Number(rawLength);
    const mime = String(source.headers.get('content-type') || '').split(';')[0].trim().toLowerCase();
    const encoding = String(source.headers.get('content-encoding') || '').trim().toLowerCase();
    if (
      source.status !== 200 ||
      !source.body ||
      !/^[1-9][0-9]*$/.test(String(rawLength || '')) ||
      !Number.isSafeInteger(length) ||
      length <= 0 ||
      length > spec.maxBytes ||
      !ALLOWED_MIMES.has(mime) ||
      (encoding && encoding !== 'identity')
    ) {
      cancelBody(source.body);
      return json(422, { error: 'source_invalid', source_status: source.status });
    }

    const written = await env.DELIVERY_BUCKET.put(job.object_key, source.body, {
      onlyIf: new Headers({ 'If-None-Match': '*' }),
      httpMetadata: { contentType: mime },
      customMetadata: { expected_bytes: String(length) },
    });
    const stored = written || (await env.DELIVERY_BUCKET.head(job.object_key));
    if (!stored || stored.size !== length) {
      if (written) await env.DELIVERY_BUCKET.delete(job.object_key);
      return json(502, { error: 'object_size_mismatch' });
    }
    const transferMS = Date.now() - started;
    console.log(
      JSON.stringify({
        event: 'r2_reference_bridge_ready',
        bytes: stored.size,
        content_type: mime,
        duration_ms: transferMS,
        colo: request.cf?.colo,
      }),
    );
    return json(200, { size: stored.size, content_type: mime, transfer_ms: transferMS });
  } catch {
    console.warn(JSON.stringify({ event: 'r2_reference_bridge_failed', duration_ms: Date.now() - started, colo: request.cf?.colo }));
    return json(502, { error: 'transfer_failed' });
  } finally {
    clearTimeout(timer);
    controller.abort();
    cancelBody(source?.body);
    request.signal?.removeEventListener('abort', abort);
    activeReferenceBridges.delete(job.object_key);
  }
}
