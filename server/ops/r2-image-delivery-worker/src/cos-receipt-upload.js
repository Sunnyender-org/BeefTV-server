import { decodeBase64Url } from './token.js';
import { authorizeTransferMetadata } from './video-transfer.js';
import { validCOSTarget } from './cos-video-transfer.js';
import { streamCOSUpload } from './cos-stream-upload.js';

const json = (status, value) => Response.json(value, { status, headers: { 'cache-control': 'no-store' } });
const activeReceiptUploads = new Map();
const MAX_RECEIPT_BYTES = 64 * 1024 * 1024;

// A receipt capability never authorizes an image/video key, or the video bucket.
// The API owns submission identity, retention and independent COS HEAD checks.
export async function handleCOSReceiptUpload(request, env, fetchImpl = fetch) {
  if (!env.COS_OBJECT_UPLOAD_HOST) return json(404, { error: 'not_found' });
  if (request.method !== 'POST') return json(405, { error: 'method_not_allowed' });
  let raw;
  try {
    const encoded = request.headers.get('x-transfer-metadata') || '';
    if (encoded.length > 22000) throw new Error('metadata');
    raw = new TextDecoder('utf-8', { fatal: true }).decode(decodeBase64Url(encoded));
  } catch { return json(403, { error: 'invalid_authorization' }); }
  const authorized = await authorizeTransferMetadata(request, env, 'cos-receipt-upload-v1', raw);
  if (authorized.error) return authorized.error;
  const job = authorized.job, now = Math.floor(Date.now() / 1000);
  if (!Number.isInteger(job.expires_at) || job.expires_at <= now || job.expires_at > now + 120 ||
      !/^receipt\/image\/v1\/cos-object\/[0-9a-f]{32}$/.test(job.object_key) ||
      !Number.isSafeInteger(job.size) || job.size <= 0 || job.size > MAX_RECEIPT_BYTES ||
      job.content_type !== 'application/octet-stream' || !/^[A-Za-z0-9+/]{22}==$/.test(job.content_md5) ||
      request.headers.get('content-length') !== String(job.size) || request.headers.get('content-type') !== job.content_type || !request.body ||
      !validCOSTarget(job, env.COS_OBJECT_UPLOAD_HOST, ['content-md5', 'x-cos-forbid-overwrite'])) return json(400, { error: 'invalid_transfer' });
  if (activeReceiptUploads.has(job.object_key)) return json(409, { error: 'transfer_in_progress' });
  activeReceiptUploads.set(job.object_key, true);
  try {
    return await streamCOSUpload(request, job, fetchImpl, {
      ready: 'cos_receipt_ready', failed: 'cos_receipt_failed', streamError: 'receipt_stream_failed',
    });
  } finally { activeReceiptUploads.delete(job.object_key); }
}
