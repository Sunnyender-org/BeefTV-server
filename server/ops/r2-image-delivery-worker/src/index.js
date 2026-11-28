import {
  decodeWorkerToken,
  filenameForContentType,
  parseKeyring,
} from "./token.js";
import { handleCOSVideoTransfer } from "./cos-video-transfer.js";
import { handleVideoTransfer, handleVideoArchive } from "./video-transfer.js";
import { handleCOSReceiptUpload } from "./cos-receipt-upload.js";
import { handleCOSImageUpload } from "./cos-image-upload.js";
import { handleCOSImageTransfer } from "./cos-image-transfer.js";
import { handleR2ReferenceBridge } from "./r2-reference-bridge.js";

function jsonError(status, message) {
  return new Response(JSON.stringify({ error: { message, type: "invalid_request_error" } }), {
    status,
    headers: {
      "content-type": "application/json; charset=utf-8",
      "cache-control": "no-store",
      "x-content-type-options": "nosniff",
    },
  });
}

function parseRange(header, size) {
  if (!header) return null;
  const match = /^bytes=(\d*)-(\d*)$/.exec(String(header).trim());
  if (!match) return { error: true };
  const startRaw = match[1];
  const endRaw = match[2];
  if (startRaw === "" && endRaw === "") return { error: true };
  let start;
  let end;
  if (startRaw === "") {
    const suffix = Number(endRaw);
    if (!Number.isFinite(suffix) || suffix <= 0) return { error: true };
    start = Math.max(0, size - suffix);
    end = size - 1;
  } else {
    start = Number(startRaw);
    end = endRaw === "" ? size - 1 : Number(endRaw);
  }
  if (!Number.isInteger(start) || !Number.isInteger(end) || start < 0 || end < start || start >= size) {
    return { error: true };
  }
  if (end >= size) end = size - 1;
  return { offset: start, length: end - start + 1, start, end };
}

function safeLog(event) {
  console.log(JSON.stringify(event));
}

export async function handleDeliveryRequest(request, env, ctx) {
	if (new URL(request.url).pathname === '/internal/r2-reference-bridge') return handleR2ReferenceBridge(request, env);
	if (new URL(request.url).pathname === '/internal/cos-image-transfer') return handleCOSImageTransfer(request, env);
	if (new URL(request.url).pathname === '/internal/video-archive') return handleVideoArchive(request, env);
	if (new URL(request.url).pathname === '/internal/cos-receipt-upload') return handleCOSReceiptUpload(request, env);
	if (new URL(request.url).pathname === '/internal/cos-image-upload') return handleCOSImageUpload(request, env);
	if (new URL(request.url).pathname === '/internal/cos-video-transfer') return handleCOSVideoTransfer(request, env);
	if (new URL(request.url).pathname === '/internal/video-transfer') return handleVideoTransfer(request, env);
  const started = Date.now();
  const method = request.method.toUpperCase();
  if (method !== "GET" && method !== "HEAD") {
    safeLog({ method, status: 405, result: "method_not_allowed", duration_ms: Date.now() - started });
    return new Response(null, { status: 405, headers: { allow: "GET, HEAD" } });
  }

  const url = new URL(request.url);
  const parts = url.pathname.split("/").filter(Boolean);
  if ((parts.length !== 2 && parts.length !== 3) || parts[0] !== "o") {
    safeLog({ method, status: 404, result: "not_found", duration_ms: Date.now() - started });
    return jsonError(404, "not found");
  }

  let keyring;
  try {
    keyring = parseKeyring(env.DELIVERY_SIGNING_KEYS);
  } catch {
    safeLog({ method, status: 502, result: "keyring", duration_ms: Date.now() - started });
    return jsonError(502, "delivery unavailable");
  }

  const nowSeconds = Math.floor((env.nowMs || Date.now()) / 1000);
  const claims = await decodeWorkerToken(parts[1], keyring, nowSeconds);
  if (claims.error) {
    safeLog({ method, status: 404, result: claims.error, duration_ms: Date.now() - started });
    return jsonError(404, "invalid token");
  }

  const bucket = env.DELIVERY_BUCKET;
  if (!bucket) {
    safeLog({ method, status: 502, result: "bucket", duration_ms: Date.now() - started });
    return jsonError(502, "delivery unavailable");
  }

  const rangeHeader = request.headers.get("range");
  const isTransientMedia = claims.kind === 1 || claims.kind === 6;
  const cacheControl = isTransientMedia
    ? `public, max-age=${Math.min(3600, claims.remainingSeconds)}, immutable`
    : `private, max-age=${Math.min(300, claims.remainingSeconds)}`;
  const disposition = claims.disposition === 1 ? "attachment" : "inline";
  const edgeCache = env.EDGE_CACHE ?? globalThis.caches?.default;
  const cacheRequest =
    isTransientMedia && !rangeHeader && edgeCache && claims.remainingSeconds > 0
      ? new Request(`${url.origin}/__edge_cache/${claims.objectKey}`, { method: "GET" })
      : null;

  if (cacheRequest) {
    try {
      const cached = await edgeCache.match(cacheRequest);
      if (cached) {
        const cachedContentType = cached.headers.get("content-type") || "application/octet-stream";
        const cachedFilename = filenameForContentType(cachedContentType);
        if (parts.length === 3 && parts[2] !== cachedFilename) {
          return jsonError(404, "not found");
        }
        const headers = {
          "content-type": cachedContentType,
          "x-content-type-options": "nosniff",
          "x-robots-tag": "noindex",
          "accept-ranges": "bytes",
          "cache-control": cacheControl,
          "content-disposition": `${disposition}; filename="${cachedFilename}"`,
          "content-length": cached.headers.get("content-length") || "0",
        };
        if (env.ALLOWED_ORIGIN) {
          headers["access-control-allow-origin"] = env.ALLOWED_ORIGIN;
          headers.vary = "origin";
        }
        safeLog({ method, status: 200, result: "ok", duration_ms: Date.now() - started });
        return new Response(method === "HEAD" ? null : cached.body, { status: 200, headers });
      }
    } catch {
      // Fall back to R2 bucket read on any edge cache error.
    }
  }

  let range = null;
  if (rangeHeader) {
    const head = await bucket.head(claims.objectKey);
    if (!head) {
      safeLog({ method, status: 404, result: "object_missing", duration_ms: Date.now() - started });
      return jsonError(404, "not found");
    }
    range = parseRange(rangeHeader, head.size);
    if (range?.error) {
      safeLog({ method, status: 416, result: "range", duration_ms: Date.now() - started });
      return new Response(null, {
        status: 416,
        headers: {
          "content-range": `bytes */${head.size}`,
          "x-content-type-options": "nosniff",
        },
      });
    }
    range.total = head.size;
  }

  const object = await bucket.get(
    claims.objectKey,
    range ? { range: { offset: range.offset, length: range.length } } : undefined,
  );
  if (!object) {
    safeLog({ method, status: 404, result: "object_missing", duration_ms: Date.now() - started });
    return jsonError(404, "not found");
  }

  let contentType = object.httpMetadata?.contentType || "application/octet-stream";
  if (claims.kind === 6 && contentType === "application/octet-stream") {
    contentType = "video/mp4";
  }
  const filename = filenameForContentType(contentType);
  // Providers may identify formats from the URL path before downloading.
  // The decorative filename never selects an object or overrides stored MIME.
  if (parts.length === 3 && parts[2] !== filename) {
    return jsonError(404, "not found");
  }
  const headers = {
    "content-type": contentType,
    "x-content-type-options": "nosniff",
    "x-robots-tag": "noindex",
    "accept-ranges": "bytes",
    "cache-control": cacheControl,
    "content-disposition": `${disposition}; filename="${filename}"`,
  };
  if (env.ALLOWED_ORIGIN) {
    headers["access-control-allow-origin"] = env.ALLOWED_ORIGIN;
    headers.vary = "origin";
  }

  if (range) {
    headers["content-range"] = `bytes ${range.start}-${range.end}/${range.total}`;
    headers["content-length"] = String(range.length);
    safeLog({ method, status: 206, result: "ok", duration_ms: Date.now() - started });
    return new Response(method === "HEAD" ? null : object.body, { status: 206, headers });
  }

  headers["content-length"] = String(object.size);
  const response = new Response(method === "HEAD" ? null : object.body, { status: 200, headers });
  if (cacheRequest && (method === "GET" || method === "HEAD") && object.body != null) {
    const populate = (async () => {
      try {
        if (method === "HEAD" || !(object.body instanceof ReadableStream)) {
          await edgeCache.put(cacheRequest, new Response(object.body, { status: 200, headers }));
          return;
        }
        // Never tee/clone a live R2 ReadableStream on the client response path:
        // teeing replaces workerd's native FixedLengthStream and can stall multi-MB reads.
        const cacheObject = await bucket.get(claims.objectKey);
        if (cacheObject?.body != null) {
          await edgeCache.put(cacheRequest, new Response(cacheObject.body, { status: 200, headers }));
        }
      } catch {
        // Ignore edge cache population failures.
      }
    })();
    if (ctx && typeof ctx.waitUntil === "function") {
      ctx.waitUntil(populate);
    }
  }
  safeLog({ method, status: 200, result: "ok", duration_ms: Date.now() - started });
  return response;
}

export default {
  async fetch(request, env, ctx) {
    return handleDeliveryRequest(request, env, ctx);
  },
};
