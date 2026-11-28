const encoder = new TextEncoder();
const decoder = new TextDecoder("utf-8", { fatal: true });
const packageError = () => new Error("ZIP 文件结构不一致，请重新打包后上传。");
const MAX_UPLOAD_BYTES = 100 * 1024 * 1024;
const MAX_PACKAGE_BYTES = 200 * 1024 * 1024;
const MAX_PACKAGE_PATH_LENGTH = 512;
const secretFilePattern =
  /(^|\/)(credentials?|tokens?|secrets?|auth)\.json$|\.(?:env|pem|key|p12|pfx|jks|keystore)$/i;
const credentialLiteralPattern =
  /-----BEGIN (?:[A-Z0-9]+ )?PRIVATE KEY-----|\b(?:sk-[A-Za-z0-9_-]{20,}|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}|AKIA[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{35}|xox[baprs]-[0-9A-Za-z-]{10,})\b/;

export function isIgnoredPackageEntry(name) {
  if (!name) return false;
  const trimmed = name.endsWith("/") ? name.slice(0, -1) : name;
  if (!trimmed) return false;
  const parts = trimmed.split("/");
  return parts.some(
    (part) =>
      part === "__MACOSX" ||
      part === "node_modules" ||
      part === ".git" ||
      part === ".DS_Store" ||
      (part.startsWith(".") && part !== "." && part !== ".."),
  );
}

export function isSecretPackagePath(name) {
  const parts = name.split("/");
  return (
    secretFilePattern.test(name) ||
    parts.some((part) => /^\.env(?:\..+)?$/i.test(part) || /^id_(?:rsa|dsa|ecdsa|ed25519)$/i.test(part))
  );
}

export function hasCredentialLiteral(bytes) {
  const text = new TextDecoder("utf-8", { fatal: false }).decode(bytes);
  return credentialLiteralPattern.test(text);
}

export function hasScriptFiles(files = []) {
  return files.some((file) => {
    const p = typeof file === "string" ? file : file?.path || "";
    return /(^|\/)scripts?\//i.test(p);
  });
}

export function safePackagePath(name) {
  const parts = name.split("/");
  return (
    name.length > 0 &&
    name.length <= MAX_PACKAGE_PATH_LENGTH &&
    !name.startsWith("/") &&
    !/[:\\\x00-\x1f\x7f]/.test(name) &&
    !name.includes("//") &&
    !parts.some((part) => part === "." || part === ".." || part.startsWith(".")) &&
    !isIgnoredPackageEntry(name) &&
    !isSecretPackagePath(name)
  );
}

export function crc32(bytes) {
  let crc = 0xffffffff;
  for (const value of bytes) {
    crc ^= value;
    for (let bit = 0; bit < 8; bit++)
      crc = (crc >>> 1) ^ (crc & 1 ? 0xedb88320 : 0);
  }
  return (crc ^ 0xffffffff) >>> 0;
}

function validExtra(bytes, start, length) {
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength),
    end = start + length;
  for (let at = start; at < end; ) {
    if (at + 4 > end) throw packageError();
    const tag = view.getUint16(at, true),
      size = view.getUint16(at + 2, true);
    if (tag === 1 || at + 4 + size > end) throw packageError();
    at += 4 + size;
  }
}

function zipRecords(bytes) {
  if (bytes.length > MAX_UPLOAD_BYTES)
    throw new Error("上传文件不能超过 100 MB。");
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
  let end = -1;
  for (
    let at = bytes.length - 22;
    at >= Math.max(0, bytes.length - 65557);
    at--
  ) {
    if (
      view.getUint32(at, true) === 0x06054b50 &&
      at + 22 + view.getUint16(at + 20, true) === bytes.length
    ) {
      end = at;
      break;
    }
  }
  if (end < 0) throw packageError();
  const count = view.getUint16(end + 10, true),
    directoryOffset = view.getUint32(end + 16, true),
    directorySize = view.getUint32(end + 12, true);
  if (!count) throw new Error("包内需要包含 SKILL.md。");
  if (
    view.getUint16(end + 4, true) ||
    view.getUint16(end + 6, true) ||
    view.getUint16(end + 8, true) !== count ||
    directoryOffset + directorySize !== end
  )
    throw packageError();
  let at = directoryOffset,
    expandedBytes = 0;
  const records = [],
    names = new Set();
  for (let i = 0; i < count; i++) {
    if (at + 46 > end || view.getUint32(at, true) !== 0x02014b50)
      throw packageError();
    const flags = view.getUint16(at + 8, true),
      method = view.getUint16(at + 10, true),
      crc = view.getUint32(at + 16, true);
    const compressedSize = view.getUint32(at + 20, true),
      size = view.getUint32(at + 24, true);
    const nameLength = view.getUint16(at + 28, true),
      extraLength = view.getUint16(at + 30, true),
      commentLength = view.getUint16(at + 32, true);
    const next = at + 46 + nameLength + extraLength + commentLength;
    if (next > end || !nameLength || view.getUint16(at + 34, true) !== 0)
      throw packageError();
    let path;
    try {
      path = decoder.decode(bytes.subarray(at + 46, at + 46 + nameLength));
    } catch {
      throw new Error("ZIP 中的文件名需要使用 UTF-8。");
    }
    const trimmedPath = path.endsWith("/") ? path.slice(0, -1) : path;
    const parts = trimmedPath.split("/");
    if (
      !trimmedPath ||
      path.length > MAX_PACKAGE_PATH_LENGTH ||
      path.startsWith("/") ||
      /[:\\\x00-\x1f\x7f]/.test(path) ||
      path.includes("//") ||
      parts.some((part) => !part || part === "." || part === "..")
    )
      throw new Error("ZIP 含有不安全的路径，请移除后重新打包。");
    if (isSecretPackagePath(trimmedPath))
      throw new Error("请移除密钥或敏感配置文件后重新打包。");
    const ignored = isIgnoredPackageEntry(path);
    if (!ignored) {
      if (names.has(path.toLowerCase()))
        throw new Error("包内不能包含重名文件。");
      names.add(path.toLowerCase());
    }
    if (flags & 1) throw new Error("请上传未加密的 ZIP。");
    if (![0, 8].includes(method) || flags & ~(method === 8 ? 0x80e : 0x808))
      throw new Error("ZIP 压缩格式不受支持，请使用普通 ZIP。");
    const mode = view.getUint32(at + 38, true) >>> 16;
    const fileType = mode & 0xf000;
    if (fileType === 0xa000) throw new Error("包内不能包含软链接。");
    if (
      fileType !== 0 &&
      fileType !== 0x8000 &&
      !(path.endsWith("/") && fileType === 0x4000)
    )
      throw new Error("包内不能包含特殊文件。");
    if (!ignored) {
      expandedBytes += size;
      if (expandedBytes > MAX_PACKAGE_BYTES)
        throw new Error("解压后文件总大小不能超过 200 MB。");
    }
    validExtra(bytes, at + 46 + nameLength, extraLength);
    const local = view.getUint32(at + 42, true);
    if (
      local + 30 > directoryOffset ||
      view.getUint32(local, true) !== 0x04034b50 ||
      view.getUint16(local + 6, true) !== flags ||
      view.getUint16(local + 8, true) !== method
    )
      throw packageError();
    const localNameLength = view.getUint16(local + 26, true),
      localExtraLength = view.getUint16(local + 28, true),
      dataStart = local + 30 + localNameLength + localExtraLength;
    if (localNameLength !== nameLength || dataStart > directoryOffset)
      throw packageError();
    for (let j = 0; j < nameLength; j++)
      if (bytes[local + 30 + j] !== bytes[at + 46 + j]) throw packageError();
    validExtra(bytes, local + 30 + localNameLength, localExtraLength);
    for (const [offset, expected] of [
      [14, crc],
      [18, compressedSize],
      [22, size],
    ]) {
      const actual = view.getUint32(local + offset, true);
      if (actual !== expected && (!(flags & 8) || actual !== 0))
        throw packageError();
    }
    let dataEnd = dataStart + compressedSize;
    if (dataEnd > directoryOffset) throw packageError();
    if (flags & 8) {
      const matches = (start) =>
        start + 12 <= directoryOffset &&
        view.getUint32(start, true) === crc &&
        view.getUint32(start + 4, true) === compressedSize &&
        view.getUint32(start + 8, true) === size;
      if (
        dataEnd + 4 <= directoryOffset &&
        view.getUint32(dataEnd, true) === 0x08074b50 &&
        matches(dataEnd + 4)
      )
        dataEnd += 16;
      else if (matches(dataEnd)) dataEnd += 12;
      else throw packageError();
    }
    if (path.endsWith("/") && size !== 0) throw packageError();
    const compressed = bytes.subarray(dataStart, dataStart + compressedSize);
    if (method === 0 && (compressedSize !== size || crc32(compressed) !== crc))
      throw packageError();
    if (method === 0 && !ignored && !path.endsWith("/") && hasCredentialLiteral(compressed))
      throw new Error("包内文件含有疑似密钥或凭据，请移除后重新打包。");
    records.push({ path, size, method, crc, compressed, local, dataEnd, ignored });
    at = next;
  }
  if (at !== end) throw packageError();
  let boundary = 0;
  for (const record of [...records].sort((a, b) => a.local - b.local)) {
    if (record.local !== boundary) throw packageError();
    boundary = record.dataEnd;
  }
  if (boundary !== directoryOffset) throw packageError();
  const kept = records.filter((file) => !file.ignored);
  if (!kept.some((file) => /(^|\/)SKILL\.md$/.test(file.path)))
    throw new Error("包内需要包含 SKILL.md。");
  return kept;
}

export function inspectZip(bytes) {
  return zipRecords(bytes)
    .filter((file) => !file.path.endsWith("/"))
    .map(({ path, size }) => ({ path, size }));
}

// Rebuild without archive comments, extra fields, descriptors, directories or unlisted bytes.
export function zipPackage(files) {
  const parts = [],
    centralParts = [];
  let localBytes = 0;
  for (const file of files) {
    const name = encoder.encode(file.path),
      compressed = file.compressed || file.bytes,
      size = file.size ?? file.bytes.length,
      crc = file.crc ?? crc32(file.bytes),
      method = file.method || 0;
    const local = new Uint8Array(30 + name.length + compressed.length),
      a = new DataView(local.buffer);
    a.setUint32(0, 0x04034b50, true);
    a.setUint16(4, 20, true);
    a.setUint16(6, 0x800, true);
    a.setUint16(8, method, true);
    a.setUint32(14, crc, true);
    a.setUint32(18, compressed.length, true);
    a.setUint32(22, size, true);
    a.setUint16(26, name.length, true);
    local.set(name, 30);
    local.set(compressed, 30 + name.length);
    const central = new Uint8Array(46 + name.length),
      b = new DataView(central.buffer);
    b.setUint32(0, 0x02014b50, true);
    b.setUint16(4, 20, true);
    b.setUint16(6, 20, true);
    b.setUint16(8, 0x800, true);
    b.setUint16(10, method, true);
    b.setUint32(16, crc, true);
    b.setUint32(20, compressed.length, true);
    b.setUint32(24, size, true);
    b.setUint16(28, name.length, true);
    b.setUint32(42, localBytes, true);
    central.set(name, 46);
    parts.push(local);
    centralParts.push(central);
    localBytes += local.length;
  }
  const directorySize = centralParts.reduce(
      (sum, bytes) => sum + bytes.length,
      0,
    ),
    output = new Uint8Array(localBytes + directorySize + 22);
  let at = 0;
  for (const bytes of [...parts, ...centralParts]) {
    output.set(bytes, at);
    at += bytes.length;
  }
  const end = new DataView(output.buffer, at);
  end.setUint32(0, 0x06054b50, true);
  end.setUint16(8, files.length, true);
  end.setUint16(10, files.length, true);
  end.setUint32(12, directorySize, true);
  end.setUint32(16, localBytes, true);
  return output;
}

async function readDeflate(record, remainingBudget = MAX_PACKAGE_BYTES) {
  let stream;
  try {
    stream = new DecompressionStream("deflate-raw");
  } catch {
    throw new Error(
      "浏览器暂不能读取这个 ZIP，请改用 Markdown 或支持此格式的浏览器。",
    );
  }
  const reader = new Blob([record.compressed])
      .stream()
      .pipeThrough(stream)
      .getReader(),
    chunks = [];
  let size = 0;
  try {
    for (;;) {
      const result = await reader.read();
      if (result.done) break;
      size += result.value.length;
      if (size > record.size || size > remainingBudget) {
        await reader.cancel();
        throw packageError();
      }
      chunks.push(result.value);
    }
  } catch {
    throw new Error("ZIP 的压缩内容不完整、超出大小或含有多余数据。");
  }
  const data = new Uint8Array(size);
  let offset = 0;
  for (const chunk of chunks) {
    data.set(chunk, offset);
    offset += chunk.length;
  }
  if (size !== record.size || crc32(data) !== record.crc) throw packageError();
  return data;
}

export async function normalizeZip(bytes) {
  const records = zipRecords(bytes);
  const files = [];
  let totalDecompressed = 0;
  for (const record of records) {
    if (record.path.endsWith("/")) continue;
    const remainingBudget = MAX_PACKAGE_BYTES - totalDecompressed;
    const data =
      record.method === 8
        ? await readDeflate(record, remainingBudget)
        : record.compressed;
    totalDecompressed += data.length;
    if (totalDecompressed > MAX_PACKAGE_BYTES)
      throw new Error("解压后文件总大小不能超过 200 MB。");
    if (hasCredentialLiteral(data))
      throw new Error("包内文件含有疑似密钥或凭据，请移除后重新打包。");
    let compressed = data,
      method = 0;
    if (record.method === 8) {
      let compressor;
      try {
        compressor = new CompressionStream("deflate-raw");
      } catch {
        /* Stored ZIP is an exact, safe fallback. */
      }
      if (compressor) {
        compressed = new Uint8Array(
          await new Response(
            new Blob([data]).stream().pipeThrough(compressor),
          ).arrayBuffer(),
        );
        method = 8;
      }
    }
    files.push({ path: record.path, bytes: data, compressed, method });
  }
  const normalized = zipPackage(files);
  if (normalized.length > MAX_UPLOAD_BYTES)
    throw new Error("重新打包后超过 100 MB，请减少资源文件。");
  return {
    bytes: normalized,
    files: files.map((file) => ({ path: file.path, size: file.bytes.length })),
  };
}

export function markdownZip(text) {
  return zipPackage([{ path: "SKILL.md", bytes: encoder.encode(text) }]);
}

export async function prepareUpload(file) {
  if (file.size > MAX_UPLOAD_BYTES) throw new Error("上传文件不能超过 100 MB。");
  if (/\.md$/i.test(file.name)) {
    const text = await file.text(),
      data = encoder.encode(text);
    if (data.length > MAX_PACKAGE_BYTES)
      throw new Error("解压后文件总大小不能超过 200 MB。");
    if (hasCredentialLiteral(data))
      throw new Error("包内文件含有疑似密钥或凭据，请移除后重新打包。");
    const bytes = markdownZip(text);
    if (bytes.length > MAX_UPLOAD_BYTES)
      throw new Error("上传文件不能超过 100 MB。");
    return {
      file: new File([bytes], "skill.zip", { type: "application/zip" }),
      files: [{ path: "SKILL.md", size: data.length }],
    };
  }
  if (!/\.zip$/i.test(file.name))
    throw new Error("请选择 Markdown 或 ZIP 文件。");
  const normalized = await normalizeZip(
    new Uint8Array(await file.arrayBuffer()),
  );
  return {
    file: new File([normalized.bytes], "skill.zip", {
      type: "application/zip",
    }),
    files: normalized.files,
  };
}
