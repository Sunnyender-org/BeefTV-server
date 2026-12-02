const PREFIXES = {
  1: "transient/image/v1/",
  2: "transient/image-job/v1/",
  3: "artifact/image/v1/",
  4: "artifact/source/v1/",
  5: "artifact/file/v1/",
  6: "transient/video/v1/",
};

export function decodeBase64Url(value) {
  const padded = value.replace(/-/g, "+").replace(/_/g, "/") + "===".slice((value.length + 3) % 4);
  const binary = atob(padded);
  const out = new Uint8Array(binary.length);
  for (let i = 0; i < binary.length; i += 1) {
    out[i] = binary.charCodeAt(i);
  }
  return out;
}

export function encodeBase64Url(bytes) {
  let binary = "";
  for (const byte of bytes) {
    binary += String.fromCharCode(byte);
  }
  return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/g, "");
}

export function parseKeyring(content) {
  const keys = new Map();
  let currentId = "";
  const lines = String(content || "").trim().split(/\r?\n/);
  for (const raw of lines) {
    const line = raw.trim();
    if (!line || line.startsWith("#")) continue;
    const eq = line.indexOf("=");
    if (eq > 0) {
      const kid = line.slice(0, eq);
      const material = decodeKeyMaterial(line.slice(eq + 1));
      if (!kid || material.length < 32) {
        throw new Error("invalid keyring");
      }
      if (!currentId) currentId = kid;
      keys.set(kid, material);
    } else {
      if (keys.size > 0) throw new Error("invalid keyring");
      const material = decodeKeyMaterial(line);
      if (material.length < 32) throw new Error("invalid keyring");
      currentId = "k1";
      keys.set("k1", material);
    }
    if (keys.size > 2) throw new Error("invalid keyring");
  }
  if (!currentId) throw new Error("invalid keyring");
  return { currentId, keys };
}

function decodeKeyMaterial(raw) {
  const value = String(raw || "").trim();
  try {
    const decoded = decodeBase64Url(value);
    if (decoded.length >= 32) return decoded;
  } catch {
    // fall through to raw bytes
  }
  const encoder = new TextEncoder();
  return encoder.encode(value);
}

export async function hmacSha256(keyBytes, dataBytes) {
  const key = await crypto.subtle.importKey(
    "raw",
    keyBytes,
    { name: "HMAC", hash: "SHA-256" },
    false,
    ["sign"],
  );
  const sig = await crypto.subtle.sign("HMAC", key, dataBytes);
  return new Uint8Array(sig);
}

export function timingSafeEqual(a, b) {
  if (a.length !== b.length) return false;
  let diff = 0;
  for (let i = 0; i < a.length; i += 1) {
    diff |= a[i] ^ b[i];
  }
  return diff === 0;
}

function concatBytes(parts) {
  const length = parts.reduce((sum, part) => sum + part.length, 0);
  const out = new Uint8Array(length);
  let offset = 0;
  for (const part of parts) {
    out.set(part, offset);
    offset += part.length;
  }
  return out;
}

function readUint64BE(bytes, offset) {
  const high = bytes[offset] * 2 ** 24 + (bytes[offset + 1] << 16) + (bytes[offset + 2] << 8) + bytes[offset + 3];
  const low = (bytes[offset + 4] << 24 >>> 0) + (bytes[offset + 5] << 16) + (bytes[offset + 6] << 8) + bytes[offset + 7];
  return high * 2 ** 32 + low;
}

function toHex(bytes) {
  return Array.from(bytes, (byte) => byte.toString(16).padStart(2, "0")).join("");
}

export function objectKey(kind, objectId) {
  const prefix = PREFIXES[kind];
  if (!prefix || objectId.length !== 16) return "";
  return prefix + toHex(objectId);
}

export async function decodeWorkerToken(token, keyring, nowSeconds) {
  const parts = String(token || "").trim().split(".");
  if (parts.length !== 3) return { error: "invalid" };
  let payload;
  let mac;
  try {
    payload = decodeBase64Url(parts[0]);
    mac = decodeBase64Url(parts[2]);
  } catch {
    return { error: "invalid" };
  }
  if (payload.length !== 27 || payload[0] !== 0x01) return { error: "invalid" };
  const kid = parts[1];
  const key = keyring.keys.get(kid);
  if (!key) return { error: "unknown_kid" };
  const encoder = new TextEncoder();
  const signed = concatBytes([encoder.encode("w1|"), encoder.encode(kid), encoder.encode("|"), payload]);
  const want = await hmacSha256(key, signed);
  if (!timingSafeEqual(mac, want)) return { error: "signature" };
  const kind = payload[1];
  const objectId = payload.slice(2, 18);
  const expiry = readUint64BE(payload, 18);
  const disposition = payload[26];
  if (!PREFIXES[kind] || (disposition !== 0 && disposition !== 1)) return { error: "invalid" };
  if (expiry <= nowSeconds) return { error: "expired" };
  return {
    kind,
    objectId,
    expiry,
    disposition,
    keyId: kid,
    objectKey: objectKey(kind, objectId),
    remainingSeconds: Math.max(0, expiry - nowSeconds),
  };
}

export function filenameForContentType(contentType) {
  switch (String(contentType || "").split(";")[0].trim()) {
    case "image/png":
      return "file.png";
    case "image/jpeg":
      return "file.jpg";
    case "image/webp":
      return "file.webp";
    case "image/gif":
      return "file.gif";
    case "image/bmp":
      return "file.bmp";
    case "image/tiff":
      return "file.tiff";
    case "audio/mpeg":
      return "audio.mp3";
    case "audio/wav":
      return "audio.wav";
    case "video/quicktime":
      return "video.mov";
    case "text/html":
      return "file.html";
    case "text/plain":
      return "subtitle.srt";
    case "application/vnd.openxmlformats-officedocument.presentationml.presentation":
      return "file.pptx";
    case "video/mp4":
      return "video.mp4";
    default:
      return "file.bin";
  }
}
