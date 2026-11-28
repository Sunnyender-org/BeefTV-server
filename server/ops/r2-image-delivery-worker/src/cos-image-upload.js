import { decodeBase64Url } from './token.js';
import { authorizeTransferMetadata } from './video-transfer.js';
import { validCOSTarget } from './cos-video-transfer.js';
import { streamCOSUpload } from './cos-stream-upload.js';

const json = (status, value) => Response.json(value, { status, headers: { 'cache-control': 'no-store' } });
// Inline references must not be rejected merely because video transfers are busy.
const activeImageUploads = new Map();
// The CF ingress enforces its account-plan body limit. Do not impose another
// product cap below COS single-PUT capability on compatibility uploads.
const MAX_PUT_BYTES = 5 * 1024 * 1024 * 1024;

// No credentials, R2 staging, or whole-image buffer. The HMAC binds all metadata;
// the presigned Content-MD5 and FixedLengthStream bind the actual upload bytes.
export async function handleCOSImageUpload(request, env, fetchImpl = fetch) {
  if (!env.COS_VIDEO_UPLOAD_HOST && !env.COS_OBJECT_UPLOAD_HOST) return json(404, { error: 'not_found' });
  if (request.method !== 'POST') return json(405, { error: 'method_not_allowed' });
  let raw;
  try {
    const encoded = request.headers.get('x-transfer-metadata') || '';
    if (encoded.length > 22000) throw new Error('metadata');
    raw = new TextDecoder('utf-8', { fatal: true }).decode(decodeBase64Url(encoded));
  } catch { return json(403, { error: 'invalid_authorization' }); }
  const authorized = await authorizeTransferMetadata(request, env, 'cos-image-upload-v1', raw);
  if (authorized.error) return authorized.error;
  const job = authorized.job, now = Math.floor(Date.now() / 1000);
  const targetHost = /^transient\/video\/v1\/image-reference\/[0-9a-f]{32}$/.test(job.object_key) ? env.COS_VIDEO_UPLOAD_HOST :
    /^transient\/image(?:-job)?\/v1\/cos-object\/[0-9a-f]{32}$/.test(job.object_key) ? env.COS_OBJECT_UPLOAD_HOST : '';
  if (!Number.isInteger(job.expires_at) || job.expires_at <= now || job.expires_at > now + 120 ||
      !Number.isSafeInteger(job.size) || job.size <= 0 || job.size > MAX_PUT_BYTES ||
      !/^image\/[a-z0-9.+-]+$/.test(job.content_type) || !/^[A-Za-z0-9+/]{22}==$/.test(job.content_md5) ||
      Number(request.headers.get('content-length')) !== job.size || request.headers.get('content-type') !== job.content_type || !request.body ||
      !targetHost || !validCOSTarget(job, targetHost, ['content-md5', 'x-cos-forbid-overwrite'])) return json(400, { error: 'invalid_transfer' });
  if (activeImageUploads.has(job.object_key)) return json(409, { error: 'transfer_in_progress' });
  activeImageUploads.set(job.object_key, true);
  try {
    return await streamCOSUpload(request, job, fetchImpl, {
      ready: 'cos_image_reference_ready', failed: 'cos_image_reference_failed', streamError: 'image_stream_failed',
    });
  } finally { activeImageUploads.delete(job.object_key); }
}
