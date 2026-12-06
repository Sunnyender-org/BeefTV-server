import { activeVideoTransfers, allowedVideoSource, authorizeVideoTransfer, MAX_VIDEO_BYTES } from './video-transfer.js';

const json = (status, value) => Response.json(value, { status, headers: { 'cache-control': 'no-store' } });

const cosMainlandHostRe = /^([a-z0-9][a-z0-9-]*-[0-9]+)\.cos\.ap-(beijing|beijing-1|shanghai|guangzhou|chengdu|chongqing|nanjing)\.myqcloud\.com$/;

export function validCOSTarget(job, host, requiredHeaders = ['x-cos-forbid-overwrite'], maxExpires = 600, allowAccelerate = false) {
  try {
    if (typeof host !== 'string') return false;
    const match = cosMainlandHostRe.exec(host);
    if (!match) return false;
    const u = new URL(job.target_url);
    const allowedHost = u.hostname === host || (allowAccelerate && u.hostname === `${match[1]}.cos.accelerate.myqcloud.com`);
    return allowedHost &&
      u.protocol === 'https:' && !u.port && !u.username && !u.password && !u.hash &&
      u.pathname === '/' + job.object_key && u.searchParams.get('X-Amz-Algorithm') === 'AWS4-HMAC-SHA256' &&
      !!u.searchParams.get('X-Amz-Signature') && Number(u.searchParams.get('X-Amz-Expires')) <= maxExpires &&
      Number(u.searchParams.get('X-Amz-Expires')) >= 300 &&
      requiredHeaders.every(header => u.searchParams.get('X-Amz-SignedHeaders')?.split(';').includes(header));
  } catch { return false; }
}

// COS credentials remain at the API server. This endpoint receives one short-lived
// upload capability and streams the media without touching R2 or buffering it.
export async function handleCOSVideoTransfer(request, env, fetchImpl = fetch) {
  if (!env.COS_VIDEO_UPLOAD_HOST) return json(404, { error: 'not_found' });
  if (request.method !== 'POST') return json(405, { error: 'method_not_allowed' });
  const authorized = await authorizeVideoTransfer(request, env, 'cos-video-transfer-v1');
  if (authorized.error) return authorized.error;
  const job = authorized.job, now = Math.floor(Date.now() / 1000);
  const audio = job.media_type === 'audio';
  const maxBytes = audio ? 64 * 1024 * 1024 : MAX_VIDEO_BYTES;
  const allowedMimes = audio ? [
    'audio/mpeg', 'audio/mp3', 'audio/wav', 'audio/x-wav', 'audio/wave', 'audio/vnd.wave',
    'audio/flac', 'audio/x-flac', 'audio/ogg', 'audio/opus', 'audio/aac', 'audio/x-aac',
    'audio/mp4', 'audio/x-m4a', 'audio/m4a', 'audio/webm',
  ] : ['video/mp4', 'video/quicktime', 'application/octet-stream'];
  const validMaxBytes = audio
    ? job.max_bytes === maxBytes
    : (Number.isSafeInteger(job.max_bytes) && job.max_bytes > 0 && job.max_bytes <= maxBytes);
  if (!Number.isInteger(job.expires_at) || job.expires_at <= now || job.expires_at > now + 120 ||
      !/^transient\/video\/v1\/(?:cos\/)?[0-9a-f]{32}$/.test(job.object_key) || !validMaxBytes || (job.media_type !== undefined && !audio) ||
      !allowedVideoSource(job.source_url) || !validCOSTarget(job, env.COS_VIDEO_UPLOAD_HOST, ['x-cos-forbid-overwrite'], audio ? 600 : 1200, true)) return json(400, { error: 'invalid_transfer' });
  const effectiveMax = job.max_bytes;
  if (activeVideoTransfers.has(job.object_key)) return json(409, { error: 'transfer_in_progress' });
  if (activeVideoTransfers.size >= 8) return json(429, { error: 'transfer_busy' });
  activeVideoTransfers.set(job.object_key, true);
  const controller = new AbortController(), started = Date.now();
  const abort = () => controller.abort();
  request.signal.addEventListener('abort', abort, { once: true });
  const timer = setTimeout(abort, 840000);
  let stage = 'source_fetch', pipe, fixed;
  try {
    if (request.signal.aborted) controller.abort();
    const source = await fetchImpl(job.source_url, { redirect: 'manual', signal: controller.signal, headers: { Accept: audio ? 'audio/*' : 'video/*', 'Accept-Encoding': 'identity' } });
    const size = Number(source.headers.get('content-length'));
    let mime = (source.headers.get('content-type') || '').split(';')[0].trim().toLowerCase();
    if (source.status !== 200 || !source.body || !Number.isSafeInteger(size) || size <= 0 || size > effectiveMax ||
        !allowedMimes.includes(mime)) {
      await source.body?.cancel();
      return json(422, { error: 'source_invalid', source_status: source.status });
    }
    if (mime === 'application/octet-stream') mime = 'video/mp4';
    const sourceHeadersMS = Date.now()-started;
    stage = 'cos_put';
    fixed = new FixedLengthStream(size);
    pipe = source.body.pipeTo(fixed.writable, { signal: controller.signal });
    pipe.catch(() => {});
    const uploaded = await fetchImpl(job.target_url, { method: 'PUT', redirect: 'manual', signal: controller.signal,
      headers: { 'Content-Type': mime, 'x-cos-forbid-overwrite': 'true', 'x-cos-meta-expected-bytes': String(size) }, body: fixed.readable });
    if (!uploaded.ok) {
      await uploaded.body?.cancel();
      return json(uploaded.status === 409 ? 409 : 502, { error: uploaded.status === 409 ? 'cos_object_exists' : 'cos_put_failed', storage_status: uploaded.status, size });
    }
    await uploaded.body?.cancel();
    await pipe;
    console.log(JSON.stringify({ event: 'cos_video_transfer_ready', bytes: size, duration_ms: Date.now() - started }));
    return json(200, { size, transfer_ms: Date.now() - started, source_headers_ms:sourceHeadersMS, colo: request.cf?.colo });
  } catch {
    return json(502, { error: stage === 'source_fetch' ? 'source_fetch_failed' : 'cos_stream_failed' });
  } finally {
    clearTimeout(timer);
    controller.abort();
    if (fixed && !fixed.readable.locked) await fixed.readable.cancel().catch(() => {});
    await pipe?.catch(() => {});
    request.signal.removeEventListener('abort', abort);
    activeVideoTransfers.delete(job.object_key);
  }
}
