import { describe, expect, test } from "bun:test";
import { decodeWorkerToken, encodeBase64Url, filenameForContentType, objectKey, parseKeyring } from "./token.js";

const KEY = new Uint8Array(32).fill(0x1b);
const FIXED_TOKEN =
  "AQEiIiIiIiIiIiIiIiIiIiIiAAAAAHc1lAAA.k1.ZNYbfV2Vntv5UF2jzN8zR7iiulpzWnL0IhjuF13xG4w";

describe("worker token", () => {
  test("accepts the Go-signed vector and rejects expiry or bad mac", async () => {
    const keyring = parseKeyring(`k1=${encodeBase64Url(KEY)}`);
    const claims = await decodeWorkerToken(FIXED_TOKEN, keyring, 1_900_000_000);
    expect(claims.error).toBeUndefined();
    expect(claims.objectKey).toBe(
      "transient/image/v1/22222222222222222222222222222222",
    );
    expect(claims.disposition).toBe(0);

    const expired = await decodeWorkerToken(FIXED_TOKEN, keyring, 2_000_000_001);
    expect(expired.error).toBe("expired");

    const tampered = FIXED_TOKEN.slice(0, -2) + "aa";
    const bad = await decodeWorkerToken(tampered, keyring, 1_900_000_000);
    expect(bad.error).toBe("signature");

    const other = parseKeyring(`k1=${encodeBase64Url(new Uint8Array(32).fill(0x99))}`);
    const unknown = await decodeWorkerToken(FIXED_TOKEN, other, 1_900_000_000);
    expect(unknown.error).toBe("signature");
  });

  test("maps managed video objects and filenames", () => {
    expect(objectKey(6, new Uint8Array(16).fill(0x33))).toBe(
      "transient/video/v1/33333333333333333333333333333333",
    );
    expect(filenameForContentType("video/mp4")).toBe("video.mp4");
  });
});
