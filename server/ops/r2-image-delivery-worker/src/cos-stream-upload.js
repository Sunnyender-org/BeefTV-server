const json = (status, value) => Response.json(value, { status, headers: { 'cache-control': 'no-store' } });

function cancelBody(body) {
  if (body && !body.locked) body.cancel().catch(() => {});
}

// COS messages can echo signed URLs or authorization details. Keep only the
// storage status and bounded identifiers, never the raw XML or Message field.
async function cosFailure(uploaded) {
  const result = { storage_status: uploaded.status };
  const safeID = value => /^[A-Za-z0-9_.-]{1,128}$/.test(value || '') ? value : undefined;
  const safeRequestID = value => /^(?:[A-Za-z0-9_.-]{1,128}|[A-Za-z0-9+/]{16,158}={0,2})$/.test(value || '') ? value : undefined;
  result.storage_request_id = safeRequestID(uploaded.headers.get('x-cos-request-id'));
  const reader = uploaded.body?.getReader();
  if (!reader) return result;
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
    result.storage_code = safeID(text.match(/<Code>([^<]*)<\/Code>/)?.[1]);
    result.storage_request_id ||= safeRequestID(text.match(/<RequestId>([^<]*)<\/RequestId>/)?.[1]);
  } catch { /* A truncated error body must not hide the storage status. */ }
  finally {
    clearTimeout(timer);
    // Cancellation is advisory: a stalled response must not retain an upload
    // slot while its underlying source waits to acknowledge cancel().
    reader.cancel().catch(() => {});
  }
  return result;
}

// Both callers authenticate and validate their own purpose before streaming.
export async function streamCOSUpload(request, job, fetchImpl, events) {
  const controller = new AbortController(), began = Date.now();
  const abort = () => controller.abort();
  let rejectAborted;
  const aborted = new Promise((_, reject) => { rejectAborted = () => reject(new Error('upload_aborted')); });
  aborted.catch(() => {});
  controller.signal.addEventListener('abort', rejectAborted, { once: true });
  request.signal.addEventListener('abort', abort, { once: true });
  const bounded = promise => Promise.race([promise, aborted]);
  let pipe, fixed, uploaded;
  try {
    if (request.signal.aborted) controller.abort();
    controller.signal.throwIfAborted();
    fixed = new FixedLengthStream(job.size);
    pipe = request.body.pipeTo(fixed.writable, { signal: controller.signal });
    pipe.catch(() => controller.abort());
    uploaded = await bounded(fetchImpl(job.target_url, { method: 'PUT', redirect: 'manual', signal: controller.signal,
      headers: { 'Content-Type': job.content_type, 'Content-MD5': job.content_md5, 'x-cos-forbid-overwrite': 'true' }, body: fixed.readable }));
    if (!uploaded.ok) {
      const detail = await cosFailure(uploaded);
      console.warn(JSON.stringify({ event: events.failed, bytes: job.size, duration_ms: Date.now()-began, ...detail }));
      return json(502, { error: 'cos_put_failed', ...detail });
    }
    cancelBody(uploaded.body);
    await bounded(pipe);
    console.log(JSON.stringify({ event: events.ready, bytes: job.size, duration_ms: Date.now()-began }));
    return json(200, { size: job.size, transfer_ms: Date.now()-began });
  } catch { return json(502, { error: events.streamError }); }
  finally {
    controller.abort();
    cancelBody(uploaded?.body);
    cancelBody(fixed?.readable);
    pipe?.catch(() => {});
    request.signal.removeEventListener('abort', abort);
    controller.signal.removeEventListener('abort', rejectAborted);
  }
}
