import { describe, expect, test } from "bun:test";
import { handleDeliveryRequest } from "./index.js";
import { handleR2ReferenceBridge } from "./r2-reference-bridge.js";
import { encodeBase64Url, hmacSha256 } from "./token.js";

const KEY = new Uint8Array(32).fill(0x2c);
const COS_HOST = "example-objects-prod-1250000002.cos.ap-guangzhou.myqcloud.com";
const OBJECT_ID = "22222222222222222222222222222222";
const OBJECT_KEY = `transient/image/v1/${OBJECT_ID}`;
const COS_SOURCE_URL = `https://${COS_HOST}/transient/image/v1/cos-object/${OBJECT_ID}?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=deadbeef`;
const PAYLOAD_BYTES = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);

class BridgeMemoryBucket {
  constructor(initial = new Map()) {
    this.objects = initial;
    this.puts = 0;
  }

  async head(key) {
    const obj = this.objects.get(key);
    if (!obj) return null;
    return {
      size: obj.body.byteLength,
      httpMetadata: { contentType: obj.contentType },
      customMetadata: obj.customMetadata || {},
    };
  }

  async get(key) {
    const obj = this.objects.get(key);
    if (!obj) return null;
    return {
      body: obj.body,
      size: obj.body.byteLength,
      httpMetadata: { contentType: obj.contentType },
    };
  }

  async put(key, body, opts = {}) {
    if (opts.onlyIf?.get?.("If-None-Match") === "*" && this.objects.has(key)) {
      return null;
    }
    const bytes = new Uint8Array(await new Response(body).arrayBuffer());
    this.puts += 1;
    this.objects.set(key, {
      body: bytes,
      contentType: opts.httpMetadata?.contentType || "application/octet-stream",
      customMetadata: opts.customMetadata || {},
    });
    return this.head(key);
  }

  async delete(key) {
    this.objects.delete(key);
  }
}

async function signedBridgeRequest(payload, keyBytes = KEY) {
  const raw = JSON.stringify(payload);
  const sig = await hmacSha256(keyBytes, new TextEncoder().encode("r2-reference-bridge-v1\n" + raw));
  return new Request("https://images.example.invalid/internal/r2-reference-bridge", {
    method: "POST",
    headers: {
      "content-type": "application/json",
      "x-transfer-key-id": "k1",
      "x-transfer-signature": encodeBase64Url(sig),
    },
    body: raw,
  });
}

function makeEnv(bucket = new BridgeMemoryBucket()) {
  return {
    DELIVERY_BUCKET: bucket,
    DELIVERY_SIGNING_KEYS: `k1=${encodeBase64Url(KEY)}`,
    COS_OBJECT_UPLOAD_HOST: COS_HOST,
    COS_VIDEO_UPLOAD_HOST: COS_HOST,
    nowMs: 1_900_000_000 * 1000,
  };
}

describe("r2 reference bridge", () => {
  test("mirrors trusted signed COS reference into DELIVERY_BUCKET and reuses on repeat", async () => {
    const bucket = new BridgeMemoryBucket();
    const env = makeEnv(bucket);
    let fetchCalls = 0;
    const fakeFetch = async (url, init) => {
      fetchCalls += 1;
      expect(url).toBe(COS_SOURCE_URL);
      expect(init.redirect).toBe("manual");
      return new Response(PAYLOAD_BYTES, {
        status: 200,
        headers: {
          "content-type": "image/png",
          "content-length": String(PAYLOAD_BYTES.byteLength),
        },
      });
    };

    const payload = {
      object_key: OBJECT_KEY,
      source_url: COS_SOURCE_URL,
      expires_at: 1_900_000_060,
      max_bytes: 30 * 1024 * 1024,
    };
    const res1 = await handleR2ReferenceBridge(await signedBridgeRequest(payload), env, fakeFetch);
    expect(res1.status).toBe(200);
    const body1 = await res1.json();
    expect(body1.size).toBe(PAYLOAD_BYTES.byteLength);
    expect(body1.content_type).toBe("image/png");
    expect(bucket.puts).toBe(1);
    expect(fetchCalls).toBe(1);

    // Second call reuses existing R2 object via HEAD without re-fetching COS.
    const res2 = await handleR2ReferenceBridge(await signedBridgeRequest(payload), env, fakeFetch);
    expect(res2.status).toBe(200);
    const body2 = await res2.json();
    expect(body2.reused).toBe(true);
    expect(body2.size).toBe(PAYLOAD_BYTES.byteLength);
    expect(bucket.puts).toBe(1);
    expect(fetchCalls).toBe(1);
  });

  test("fails closed with 503 when DELIVERY_BUCKET binding is missing", async () => {
    const env = { ...makeEnv(undefined), DELIVERY_BUCKET: undefined };
    const req = await signedBridgeRequest({
      object_key: OBJECT_KEY,
      source_url: COS_SOURCE_URL,
      expires_at: 1_900_000_060,
      max_bytes: 1024,
    });
    const res = await handleDeliveryRequest(req, env);
    expect(res.status).toBe(503);
    expect((await res.json()).error).toBe("storage_unavailable");
  });

  test("rejects untrusted host, unsigned COS URL, mismatched object ID, and bad signature", async () => {
    const env = makeEnv();
    const cases = [
      {
        object_key: OBJECT_KEY,
        source_url: `https://evil.example.com/transient/image/v1/cos-object/${OBJECT_ID}?X-Amz-Signature=1`,
        expires_at: 1_900_000_060,
        max_bytes: 1024,
      },
      {
        object_key: OBJECT_KEY,
        source_url: `https://${COS_HOST}/transient/image/v1/cos-object/${OBJECT_ID}`,
        expires_at: 1_900_000_060,
        max_bytes: 1024,
      },
      {
        object_key: OBJECT_KEY,
        source_url: `https://${COS_HOST}/transient/image/v1/cos-object/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa?X-Amz-Signature=1`,
        expires_at: 1_900_000_060,
        max_bytes: 1024,
      },
      {
        object_key: "artifact/image/v1/" + OBJECT_ID,
        source_url: COS_SOURCE_URL,
        expires_at: 1_900_000_060,
        max_bytes: 1024,
      },
    ];
    for (const bad of cases) {
      const res = await handleR2ReferenceBridge(await signedBridgeRequest(bad), env);
      expect(res.status).toBe(400);
    }

    const wrongKey = new Uint8Array(32).fill(0x99);
    const badSigRes = await handleR2ReferenceBridge(
      await signedBridgeRequest(
        {
          object_key: OBJECT_KEY,
          source_url: COS_SOURCE_URL,
          expires_at: 1_900_000_060,
          max_bytes: 1024,
        },
        wrongKey,
      ),
      env,
    );
    expect(badSigRes.status).toBe(403);
  });

  test("returns 404 feature-disabled when no trusted COS upload host is configured", async () => {
    const disabledEnvs = [
      { ...makeEnv(), COS_OBJECT_UPLOAD_HOST: "", COS_VIDEO_UPLOAD_HOST: "" },
      {
        ...makeEnv(),
        COS_OBJECT_UPLOAD_HOST: "example-objects-prod-1250000002.cos.accelerate.myqcloud.com",
        COS_VIDEO_UPLOAD_HOST: "example-objects-prod-1250000002.cos.accelerate.myqcloud.com",
      },
    ];
    for (const env of disabledEnvs) {
      const req = await signedBridgeRequest({
        object_key: OBJECT_KEY,
        source_url: COS_SOURCE_URL,
        expires_at: 1_900_000_060,
        max_bytes: 1024,
      });
      const res = await handleDeliveryRequest(req, env);
      expect(res.status).toBe(404);
      expect((await res.json()).error).toBe("not_found");
    }
  });

  test("accepts same-bucket cos.accelerate source URL and rejects other-bucket accelerate URL", async () => {
    const bucket = new BridgeMemoryBucket();
    const env = makeEnv(bucket);
    const sameBucketAccelURL = `https://example-objects-prod-1250000002.cos.accelerate.myqcloud.com/transient/video/v1/cos-object/${OBJECT_ID}?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=deadbeef`;
    const otherBucketAccelURL = `https://other-bucket-9999999999.cos.accelerate.myqcloud.com/transient/video/v1/cos-object/${OBJECT_ID}?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Signature=deadbeef`;
    const videoKey = `transient/video/v1/${OBJECT_ID}`;
    const videoBytes = new Uint8Array([0x00, 0x00, 0x00, 0x18, 0x66, 0x74, 0x79, 0x70]);

    let fetchedURL = "";
    const fakeFetch = async (url, init) => {
      fetchedURL = url;
      expect(init.redirect).toBe("manual");
      return new Response(videoBytes, {
        status: 200,
        headers: {
          "content-type": "video/mp4",
          "content-length": String(videoBytes.byteLength),
        },
      });
    };

    const okRes = await handleR2ReferenceBridge(
      await signedBridgeRequest({
        object_key: videoKey,
        source_url: sameBucketAccelURL,
        expires_at: 1_900_000_060,
        max_bytes: 200 * 1024 * 1024,
      }),
      env,
      fakeFetch,
    );
    expect(okRes.status).toBe(200);
    expect(fetchedURL).toBe(sameBucketAccelURL);
    expect((await okRes.json()).size).toBe(videoBytes.byteLength);

    const badRes = await handleR2ReferenceBridge(
      await signedBridgeRequest({
        object_key: videoKey,
        source_url: otherBucketAccelURL,
        expires_at: 1_900_000_060,
        max_bytes: 200 * 1024 * 1024,
      }),
      env,
      fakeFetch,
    );
    expect(badRes.status).toBe(400);
    expect((await badRes.json()).error).toBe("invalid_transfer");
  });

  test("rejects disallowed MIME type or oversized source with 422", async () => {
    const env = makeEnv();
    const badMimeFetch = async () =>
      new Response("<html>oops</html>", {
        status: 200,
        headers: { "content-type": "text/html", "content-length": "17" },
      });
    const res = await handleR2ReferenceBridge(
      await signedBridgeRequest({
        object_key: OBJECT_KEY,
        source_url: COS_SOURCE_URL,
        expires_at: 1_900_000_060,
        max_bytes: 1024,
      }),
      env,
      badMimeFetch,
    );
    expect(res.status).toBe(422);
    expect((await res.json()).error).toBe("source_invalid");

    const oversizedFetch = async () =>
      new Response(new Uint8Array(2048), {
        status: 200,
        headers: { "content-type": "image/png", "content-length": "2048" },
      });
    const resOversized = await handleR2ReferenceBridge(
      await signedBridgeRequest({
        object_key: OBJECT_KEY,
        source_url: COS_SOURCE_URL,
        expires_at: 1_900_000_060,
        max_bytes: 1024,
      }),
      env,
      oversizedFetch,
    );
    expect(resOversized.status).toBe(422);
    expect((await resOversized.json()).error).toBe("source_invalid");
  });
});
