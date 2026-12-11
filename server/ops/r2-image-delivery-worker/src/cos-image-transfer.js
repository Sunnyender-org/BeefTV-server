import { allowedVideoSource, authorizeVideoTransfer } from './video-transfer.js';
import { validCOSTarget } from './cos-video-transfer.js';

// COS PUT Object supports up to 5 GiB. This is storage capability, not an
// image product limit. Old signed jobs retain their smaller declared limit.
const MAX_PUT_BYTES = 5 * 1024 * 1024 * 1024;
const activeImageTransfers = new Set();
const json = (status, value) => Response.json(value, { status, headers: { 'cache-control': 'no-store' } });
const redirects = new Set([301, 302, 303, 307, 308]);

function cancelBody(body) {
  // Cancellation is advisory and may never settle on a broken source.
  if (body && !body.locked) body.cancel().catch(() => {});
}

async function storageFailure(response) {
  const detail = { storage_status: response.status };
  const safeID = value => /^(?:[A-Za-z0-9_.-]{1,128}|[A-Za-z0-9+/]{16,158}={0,2})$/.test(value || '') ? value : undefined;
  const id = safeID(response.headers.get('x-cos-request-id'));
  if (id) detail.storage_request_id = id;
  const reader = response.body?.getReader();
  if (!reader) return detail;
  let timer;
  const deadline = new Promise(resolve => { timer = setTimeout(() => resolve({ done: true }), 1000); });
  try {
    const parts = []; let size = 0;
    while (size < 4096) {
      const { value, done } = await Promise.race([reader.read(), deadline]);
      if (done) break;
      const part = value.subarray(0, 4096 - size);
      parts.push(part); size += part.byteLength;
    }
    const bytes = new Uint8Array(size); let offset = 0;
    for (const part of parts) { bytes.set(part, offset); offset += part.byteLength; }
    const text = new TextDecoder().decode(bytes);
    const code = text.match(/<Code>([^<]*)<\/Code>/)?.[1];
    if (/^[A-Za-z0-9_.-]{1,128}$/.test(code || '')) detail.storage_code = code;
    const bodyID = safeID(text.match(/<RequestId>([^<]*)<\/RequestId>/)?.[1]);
    if (!detail.storage_request_id && bodyID) detail.storage_request_id = bodyID;
  } catch { /* Preserve status even when the bounded diagnostic body fails. */ }
  finally { clearTimeout(timer); reader.cancel().catch(() => {}); }
  return detail;
}

// This receipt confirms the PUT only. The API independently HEAD-checks size and
// the validator decodes/hashes the stored image before publication. No R2 or
// whole-image buffer is involved, including sources without Content-Length.
export async function handleCOSImageTransfer(request, env, fetchImpl = fetch) {
  if (!env.COS_OBJECT_UPLOAD_HOST) return json(404, { error: 'not_found' });
  if (request.method !== 'POST') return json(405, { error: 'method_not_allowed' });
  const authorized = await authorizeVideoTransfer(request, env, 'cos-image-transfer-v1');
  if (authorized.error) return authorized.error;
  const job = authorized.job, now = Math.floor(Date.now() / 1000);
  if (!Number.isInteger(job.expires_at) || job.expires_at <= now || job.expires_at > now + 120 ||
      typeof job.object_key !== 'string' || typeof job.source_url !== 'string' || typeof job.target_url !== 'string' ||
      !/^transient\/image\/v1\/cos-object\/[0-9a-f]{32}$/.test(job.object_key) ||
      (job.max_bytes !== undefined && (!Number.isSafeInteger(job.max_bytes) || job.max_bytes <= 0 || job.max_bytes > MAX_PUT_BYTES)) ||
      !allowedVideoSource(job.source_url) || !validCOSTarget(job, env.COS_OBJECT_UPLOAD_HOST, ['x-cos-forbid-overwrite'], 600, true)) {
    return json(400, { error: 'invalid_transfer' });
  }
  if (activeImageTransfers.has(job.object_key)) return json(409, { error: 'transfer_in_progress' });
  activeImageTransfers.add(job.object_key);
  const maxBytes = job.max_bytes ?? MAX_PUT_BYTES;
  const controller = new AbortController(), started = Date.now();
  const abort = () => controller.abort();
  let rejectAborted;
  const aborted = new Promise((_, reject) => { rejectAborted = () => reject(new Error('transfer_aborted')); });
  aborted.catch(() => {});
  controller.signal.addEventListener('abort', rejectAborted, { once: true });
  request.signal.addEventListener('abort', abort, { once: true });
  // Credential expiry authorizes when work may start. Once started, streaming
  // follows the incoming request lifetime and the actual CF/COS platform limits.
  const bounded = promise => Promise.race([promise, aborted]);
  let stage = 'source_fetch', source, uploaded, stream, pipe, bytes = 0, redirectCount = 0;
  const diagnostic = extra => ({ stage, bytes, duration_ms: Date.now() - started, redirects: redirectCount, ...extra });
  const fail = (status, error, extra = {}) => {
    const detail = diagnostic(extra);
    console.warn(JSON.stringify({ event: 'cos_image_transfer_failed', error, ...detail }));
    return json(status, { error, ...detail });
  };
  try {
    if (request.signal.aborted) controller.abort();
    controller.signal.throwIfAborted();
    let sourceURL = job.source_url;
    const visited = new Set();
    for (;;) {
      // Revalidate every Location. Neither caller headers nor target storage
      // authorization is forwarded to an origin or a redirected source.
      if (!allowedVideoSource(sourceURL) || visited.has(sourceURL) || redirectCount > 20) {
        return fail(422, 'source_redirect_invalid');
      }
      visited.add(sourceURL);
      source = await bounded(fetchImpl(sourceURL, {
        redirect: 'manual', signal: controller.signal,
        headers: { Accept: 'image/png, image/jpeg, image/webp, image/gif, image/svg+xml', 'Accept-Encoding': 'identity' },
      }));
      if (!redirects.has(source.status)) break;
      const location = source.headers.get('location');
      cancelBody(source.body);
      if (!location) return fail(422, 'source_redirect_invalid', { source_status: source.status });
      try { sourceURL = new URL(location, sourceURL).href; }
      catch { return fail(422, 'source_redirect_invalid', { source_status: source.status }); }
      redirectCount++;
    }
    const length = source.headers.get('content-length');
    const size = length === null ? null : Number(length);
    const mime = (source.headers.get('content-type') || '').split(';')[0].trim().toLowerCase();
    const encoding = (source.headers.get('content-encoding') || '').trim().toLowerCase();
    if (source.status !== 200 || !source.body ||
        (length !== null && (!/^[1-9][0-9]*$/.test(length) || !Number.isSafeInteger(size) || size > maxBytes)) ||
        !['image/png', 'image/jpeg', 'image/webp', 'image/gif', 'image/svg+xml'].includes(mime) || (encoding && encoding !== 'identity')) {
      return fail(422, 'source_invalid', { source_status: source.status });
    }
    const sourceHeadersMS = Date.now() - started;
    // Known-length bodies stay in workerd's native stream pipeline. A JS
    // transform for every source chunk can exhaust runtime resources on large
    // images even though no full image is buffered. FixedLengthStream already
    // rejects short/long bodies; the API independently verifies COS HEAD.
    const counter = size === null ? new TransformStream({
      transform(chunk, output) {
        bytes += chunk.byteLength;
        if (bytes > maxBytes) throw new Error('source_too_large');
        output.enqueue(chunk);
      },
      flush() { if (bytes === 0) throw new Error('empty_source'); },
    }) : null;
    // FixedLengthStream lets workerd emit Content-Length and rejects truncation
    // and overflow. An unknown length is counted while workerd streams chunked
    // to COS; never invent a length or expected-bytes metadata for that case.
    stream = size === null ? counter : new FixedLengthStream(size);
    if (size !== null) bytes = null; // Progress is unavailable inside the native pipe.
    pipe = source.body.pipeTo(stream.writable, { signal: controller.signal });
    pipe.catch(() => {});
    stage = 'cos_put';
    const headers = { 'Content-Type': mime, 'x-cos-forbid-overwrite': 'true' };
    if (size !== null) headers['x-cos-meta-expected-bytes'] = String(size);
    uploaded = await bounded(fetchImpl(job.target_url, {
      method: 'PUT', redirect: 'manual', signal: controller.signal, headers, body: stream.readable,
    }));
    if (!uploaded.ok) {
      const detail = await storageFailure(uploaded);
      return fail(uploaded.status === 409 ? 409 : 502, uploaded.status === 409 ? 'cos_object_exists' : 'cos_put_failed', detail);
    }
    cancelBody(uploaded.body);
    await bounded(pipe);
    if (size !== null) bytes = size; // Native pipe completion proves exact length.
    const receipt = { size: bytes, content_type: mime, transfer_ms: Date.now() - started, source_headers_ms: sourceHeadersMS, redirects: redirectCount };
    console.log(JSON.stringify({ event: 'cos_image_transfer_ready', ...diagnostic(), ...receipt }));
    return json(200, receipt);
  } catch {
    return fail(502, stage === 'source_fetch' ? 'source_fetch_failed' : 'cos_stream_failed');
  } finally {
    controller.abort();
    cancelBody(source?.body);
    cancelBody(uploaded?.body);
    cancelBody(stream?.readable);
    pipe?.catch(() => {});
    request.signal.removeEventListener('abort', abort);
    controller.signal.removeEventListener('abort', rejectAborted);
    activeImageTransfers.delete(job.object_key);
  }
}
