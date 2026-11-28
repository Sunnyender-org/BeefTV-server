import { describe, expect, test } from "bun:test";
import { handleDeliveryRequest } from "./index.js";
import { encodeBase64Url } from "./token.js";

const KEY = new Uint8Array(32).fill(0x1b);
const FIXED_TOKEN =
  "AQEiIiIiIiIiIiIiIiIiIiIiAAAAAHc1lAAA.k1.ZNYbfV2Vntv5UF2jzN8zR7iiulpzWnL0IhjuF13xG4w";
const OBJECT_KEY = "transient/image/v1/22222222222222222222222222222222";
const VIDEO_TOKEN =
  "AQYzMzMzMzMzMzMzMzMzMzMzAAAAAHc1lAAA.k1.zEU44_qbrh4Ir2n8BhH35XKBT6RynWOO-v5RPXusfVs";
const VIDEO_KEY = "transient/video/v1/33333333333333333333333333333333";
const BODY = new Uint8Array([1, 2, 3, 4, 5, 6, 7, 8]);

class MemoryBucket {
  constructor(objects) {
    this.objects = objects;
  }

  async head(key) {
    const object = this.objects.get(key);
    if (!object) return null;
    return { size: object.body.byteLength, httpMetadata: { contentType: object.contentType } };
  }

  async get(key, opts) {
    const object = this.objects.get(key);
    if (!object) return null;
    const total = object.body.byteLength;
    if (opts?.range) {
      const { offset, length } = opts.range;
      return {
        body: object.body.slice(offset, offset + length),
        // Simulate R2 ranged-get size as the returned part, not the full object.
        size: length,
        httpMetadata: { contentType: object.contentType },
      };
    }
    return {
      body: object.body,
      size: total,
      httpMetadata: { contentType: object.contentType },
    };
  }
}

function envFor(bucket = new MemoryBucket(new Map([[OBJECT_KEY, { body: BODY, contentType: "image/png" }]]))) {
  return {
    DELIVERY_BUCKET: bucket,
    DELIVERY_SIGNING_KEYS: `k1=${encodeBase64Url(KEY)}`,
    nowMs: 1_900_000_000 * 1000,
  };
}

describe("delivery worker", () => {
  test("named media URLs validate the stored MIME and retain signature/range checks", async () => {
    for (const [type, filename] of [["image/png", "file.png"], ["video/mp4", "video.mp4"], ["audio/mpeg", "audio.mp3"], ["audio/wav", "audio.wav"]]) {
      const env = envFor(new MemoryBucket(new Map([[OBJECT_KEY, { body: BODY, contentType: type }]])));
      const base = `https://images.example.invalid/o/${FIXED_TOKEN}`;
      const get = await handleDeliveryRequest(new Request(`${base}/${filename}`), env);
      expect(get.status).toBe(200);
      expect(get.headers.get("content-type")).toBe(type);
      expect(Buffer.from(await get.arrayBuffer())).toEqual(Buffer.from(BODY));
      const range = await handleDeliveryRequest(new Request(`${base}/${filename}`, { headers: { Range: "bytes=2-4" } }), env);
      expect(range.status).toBe(206);
      expect(range.headers.get("content-range")).toBe("bytes 2-4/8");
      expect((await handleDeliveryRequest(new Request(`${base}/wrong.exe`), env)).status).toBe(404);
      expect((await handleDeliveryRequest(new Request(`${base}/${filename}`), { ...env, nowMs: 2_000_000_001 * 1000 })).status).toBe(404);
      expect((await handleDeliveryRequest(new Request(`${base}bad/${filename}`), env)).status).toBe(404);
      expect((await handleDeliveryRequest(new Request(`${base}/extra/${filename}`), env)).status).toBe(404);
    }
  });
  test("GET HEAD Range and token failures", async () => {
    const logs = [];
    const originalLog = console.log;
    console.log = (value) => logs.push(String(value));
    try {
      const env = envFor();
      const get = await handleDeliveryRequest(
        new Request(`https://images.example.invalid/o/${FIXED_TOKEN}`),
        env,
      );
      expect(get.status).toBe(200);
      expect(get.headers.get("content-type")).toBe("image/png");
      expect(get.headers.get("content-disposition")).toContain("inline");
      expect(get.headers.get("x-content-type-options")).toBe("nosniff");
      expect(Buffer.from(await get.arrayBuffer())).toEqual(Buffer.from(BODY));

      const head = await handleDeliveryRequest(
        new Request(`https://images.example.invalid/o/${FIXED_TOKEN}`, { method: "HEAD" }),
        env,
      );
      expect(head.status).toBe(200);
      expect(head.headers.get("content-length")).toBe("8");
      expect(await head.arrayBuffer()).toHaveLength(0);

      const ranged = await handleDeliveryRequest(
        new Request(`https://images.example.invalid/o/${FIXED_TOKEN}`, {
          headers: { Range: "bytes=2-4" },
        }),
        env,
      );
      expect(ranged.status).toBe(206);
      expect(ranged.headers.get("content-range")).toBe("bytes 2-4/8");
      expect(ranged.headers.get("content-length")).toBe("3");
      expect(Buffer.from(await ranged.arrayBuffer())).toEqual(Buffer.from([3, 4, 5]));

      const expired = await handleDeliveryRequest(
        new Request(`https://images.example.invalid/o/${FIXED_TOKEN}`),
        { ...env, nowMs: 2_000_000_001 * 1000 },
      );
      expect(expired.status).toBe(404);

      const missing = await handleDeliveryRequest(
        new Request(`https://images.example.invalid/o/${FIXED_TOKEN}`),
        envFor(new MemoryBucket(new Map())),
      );
      expect(missing.status).toBe(404);

      const joined = logs.join("\n");
      expect(joined).not.toContain(FIXED_TOKEN);
      expect(joined).not.toContain(OBJECT_KEY);
      expect(joined).not.toContain(encodeBase64Url(KEY));
    } finally {
      console.log = originalLog;
    }
  });

  test("serves managed video with mp4 metadata fallback", async () => {
    const bucket = new MemoryBucket(new Map([[VIDEO_KEY, { body: BODY, contentType: "application/octet-stream" }]]));
    const response = await handleDeliveryRequest(
      new Request(`https://images.example.invalid/o/${VIDEO_TOKEN}`),
      envFor(bucket),
    );
    expect(response.status).toBe(200);
    expect(response.headers.get("content-type")).toBe("video/mp4");
    expect(response.headers.get("content-disposition")).toContain("video.mp4");
    expect(response.headers.get("cache-control")).toBe("public, max-age=3600, immutable");
  });

  test("reuses edge cache for verified transient media without bypassing token or filename checks", async () => {
    let gets = 0;
    const baseBucket = new MemoryBucket(new Map([[OBJECT_KEY, { body: BODY, contentType: "image/png" }]]));
    const countingBucket = {
      head: (key) => baseBucket.head(key),
      get: (key, opts) => {
        gets += 1;
        return baseBucket.get(key, opts);
      },
    };
    const cacheStore = new Map();
    const edgeCache = {
      async match(req) {
        const hit = cacheStore.get(req.url);
        return hit ? hit.clone() : undefined;
      },
      async put(req, res) {
        cacheStore.set(req.url, res.clone());
      },
    };
    const env = { ...envFor(countingBucket), EDGE_CACHE: edgeCache };
    const first = await handleDeliveryRequest(
      new Request(`https://images.example.invalid/o/${FIXED_TOKEN}/file.png`),
      env,
    );
    expect(first.status).toBe(200);
    expect(first.headers.get("cache-control")).toBe("public, max-age=3600, immutable");
    expect(Buffer.from(await first.arrayBuffer())).toEqual(Buffer.from(BODY));
    expect(gets).toBe(1);

    const second = await handleDeliveryRequest(
      new Request(`https://images.example.invalid/o/${FIXED_TOKEN}/file.png`),
      env,
    );
    expect(second.status).toBe(200);
    expect(Buffer.from(await second.arrayBuffer())).toEqual(Buffer.from(BODY));
    expect(gets).toBe(1);

    const wrongName = await handleDeliveryRequest(
      new Request(`https://images.example.invalid/o/${FIXED_TOKEN}/wrong.mp4`),
      env,
    );
    expect(wrongName.status).toBe(404);

    const expired = await handleDeliveryRequest(
      new Request(`https://images.example.invalid/o/${FIXED_TOKEN}/file.png`),
      { ...env, nowMs: 2_000_000_001 * 1000 },
    );
    expect(expired.status).toBe(404);
  });

  test("populates edge cache via ctx.waitUntil without blocking cold GET or HEAD responses", async () => {
    let gets = 0;
    const baseBucket = new MemoryBucket(new Map([[OBJECT_KEY, { body: BODY, contentType: "image/png" }]]));
    const countingBucket = {
      head: (key) => baseBucket.head(key),
      get: (key, opts) => {
        gets += 1;
        return baseBucket.get(key, opts);
      },
    };
    const cacheStore = new Map();
    let releasePut;
    const putGate = new Promise((resolve) => {
      releasePut = resolve;
    });
    const edgeCache = {
      async match(req) {
        const hit = cacheStore.get(req.url);
        return hit ? hit.clone() : undefined;
      },
      async put(req, res) {
        await putGate;
        cacheStore.set(req.url, res.clone());
      },
    };
    const waitUntilPromises = [];
    const ctx = {
      waitUntil(promise) {
        waitUntilPromises.push(promise);
      },
    };
    const env = { ...envFor(countingBucket), EDGE_CACHE: edgeCache };

    // Cold HEAD returns immediately with empty body while scheduling cache warm in waitUntil.
    const head = await handleDeliveryRequest(
      new Request(`https://images.example.invalid/o/${FIXED_TOKEN}/file.png`, { method: "HEAD" }),
      env,
      ctx,
    );
    expect(head.status).toBe(200);
    expect(await head.arrayBuffer()).toHaveLength(0);
    expect(waitUntilPromises).toHaveLength(1);
    expect(cacheStore.size).toBe(0);

    releasePut();
    await Promise.all(waitUntilPromises);
    expect(cacheStore.size).toBe(1);
    expect(gets).toBe(1);

    // Subsequent GET hits the warmed edge cache without touching R2 again.
    const get = await handleDeliveryRequest(
      new Request(`https://images.example.invalid/o/${FIXED_TOKEN}/file.png`),
      env,
      ctx,
    );
    expect(get.status).toBe(200);
    expect(Buffer.from(await get.arrayBuffer())).toEqual(Buffer.from(BODY));
    expect(gets).toBe(1);
  });
});
