// Pure formatter for GET /v1/models & /api/enterprise/catalog model capabilities.
// Never hardcodes model IDs: every parameter row and example payload is derived
// directly from the live capability payload so console UI cannot drift from API.

const CONTROL_LABELS = {
  layer_decomposition: '开启图层拆解',
  'layer_decomposition_options.max_images': '最大拆出图层数（含基底）',
  'layer_decomposition_options.text_recognition': '对文字图层输出 OCR 结构',
  'optimize_prompt_options.mode': '提示词优化模式',
  watermark: '是否添加水印',
  revise: '是否自动改写提示词',
  footnote: '自定义右下角水印文字',
  seed: '随机种子',
  complexity: '生成复杂度档位',
  thinking_level: '思考强度档位',
  aspect_ratio: '画幅比例',
  frame_count: 'GIF 动图帧数',
  frame_duration_ms: 'GIF 每帧时长（毫秒）',
  'svg.reasoning.effort': 'SVG 推理深度',
  voice: '音色标识',
  speed: '语速倍率',
  pitch: '音调偏移',
  volume: '音量大小',
  emotion: '语气情绪',
  lyrics: '歌词文本',
  is_instrumental: '纯音乐模式',
  lyrics_optimizer: '自动优化歌词',
  upscale_factor: '超分倍率',
  face_enhancement: '人像细节增强',
  enhancement_strength: '增强强度',
  H264_output: '输出 H.264 编码 MP4',
  output_format: '输出格式',
  background: '背景模式',
  sample_rate: '输出采样率（Hz）',
  bitrate: '输出码率（bps）',
  instructions: '声音风格/朗读指令',
  target_language: '目标翻译语种',
  dialogue_enhancement: '对白人声增强',
  glossaries: '术语翻译词表',
  subtitle_url: '外挂字幕文件链接',
  erase_method: '擦除检测方式',
  subtitle_model: '去字幕算法模型',
  watermark_model: '去水印算法模型',
  privacy_model: '隐私打码方式',
  privacy_targets: '隐私打码目标（face / plate）',
  ocr_extract: '提取原文字幕（OCR）',
  subtitle_lang: 'OCR 识别语种',
  subtitle_format: '导出字幕格式',
  translate: '开启字幕翻译',
  translate_dst_lang: '字幕翻译目标语种',
};

const VIDEO_FLAG_FIELDS = [
  ['generateAudio', 'generate_audio', '生成原生配音'],
  ['watermark', 'watermark', '是否添加水印'],
  ['returnLastFrame', 'return_last_frame', '返回尾帧图像'],
  ['draft', 'draft', '先生成预览草稿'],
  ['webSearch', 'web_search', '启用联网检索辅助'],
];

function formatPrimitive(value) {
  if (typeof value === 'boolean') return value ? 'true' : 'false';
  if (typeof value === 'number') return String(value);
  return String(value);
}

function formatVisibleWhen(visibleWhen) {
  if (!visibleWhen || typeof visibleWhen !== 'object') return '';
  const pairs = Object.entries(visibleWhen);
  if (pairs.length === 0) return '';
  const text = pairs.map(([k, v]) => `${k} = ${formatPrimitive(v)}`).join(' 且 ');
  return `仅当 ${text} 时生效`;
}

function formatRequiredWhen(requiredWhen) {
  if (!requiredWhen || typeof requiredWhen !== 'object') return '';
  const pairs = Object.entries(requiredWhen);
  if (pairs.length === 0) return '';
  const text = pairs.map(([k, v]) => `${k} = ${formatPrimitive(v)}`).join(' 且 ');
  return `仅当 ${text} 时必填`;
}

function formatControlValues(control) {
  if (!control || typeof control !== 'object') return '—';
  const parts = [];
  if (Array.isArray(control.enum) && control.enum.length > 0) {
    parts.push(control.enum.map(formatPrimitive).join(' / '));
  } else if (control.type === 'boolean') {
    parts.push('true / false');
  } else if (control.min != null || control.max != null) {
    const typeLabel = control.type === 'integer' ? '整数' : '数值';
    const range = `${control.min ?? '—'}–${control.max ?? '—'}`;
    parts.push(`${range}（${typeLabel}）`);
  } else if (control.type === 'string') {
    parts.push(control.max_chars > 0 ? `字符串（≤ ${control.max_chars} 字符）` : '字符串');
  } else if (control.type === 'integer') {
    parts.push('整数');
  } else if (control.type === 'number') {
    parts.push('数值');
  }
  if (control.default !== undefined && control.default !== null && control.default !== '') {
    parts.push(`默认 ${formatPrimitive(control.default)}`);
  }
  if (control.required) {
    parts.push('必填');
  }
  return parts.join(' · ') || '—';
}

export function parseVideoResolution(raw) {
  const trimmed = String(raw || '').trim();
  const pMatch = trimmed.match(/^(\d+)p$/i);
  if (pMatch) {
    const rank = Number(pMatch[1]);
    if (Number.isFinite(rank) && rank > 0) {
      return { label: `${rank}p`, rank };
    }
  }
  const kMatch = trimmed.match(/^(\d+(?:\.\d+)?)k$/i);
  if (kMatch) {
    const kVal = Number(kMatch[1]);
    if (Number.isFinite(kVal) && kVal > 0) {
      return { label: `${kMatch[1]}K`, rank: kVal * 1000 };
    }
  }
  return null;
}

function parseImageTier(raw) {
  const normalized = String(raw || '').trim().toUpperCase();
  const match = normalized.match(/^(\d+(?:\.\d+)?)K$/);
  if (!match) return null;
  const rank = Number(match[1]);
  if (!Number.isFinite(rank) || rank <= 0) return null;
  return { label: normalized, rank };
}

function inferImageTiersFromSize(size) {
  if (!size || typeof size !== 'object') return [];
  const byLabel = new Map();
  const addTier = (raw) => {
    const parsed = parseImageTier(raw);
    if (parsed && !byLabel.has(parsed.label)) {
      byLabel.set(parsed.label, parsed);
    }
  };
  if (Array.isArray(size.tiers) && size.tiers.length > 0) {
    for (const tier of size.tiers) addTier(tier);
  }
  if (byLabel.size === 0 && Array.isArray(size.values)) {
    for (const value of size.values) {
      const parsedTier = parseImageTier(value);
      if (parsedTier) {
        addTier(parsedTier.label);
        continue;
      }
      const match = String(value || '').trim().toLowerCase().match(/^(\d+)x(\d+)$/);
      if (!match) continue;
      const w = Number(match[1]);
      const h = Number(match[2]);
      if (w <= 0 || h <= 0) continue;
      const minSide = Math.min(w, h);
      const maxSide = Math.max(w, h);
      if (minSide > 2048 || maxSide >= 3840) addTier('4K');
      else if (maxSide >= 2048) addTier('2K');
      else if (maxSide >= 512) addTier('1K');
    }
  }
  return [...byLabel.values()]
    .sort((a, b) => a.rank - b.rank || a.label.localeCompare(b.label))
    .map((entry) => entry.label);
}

function formatWanPixels(pixels) {
  const n = Number(pixels);
  if (!Number.isFinite(n) || n <= 0) return '';
  return `${Number((n / 10000).toFixed(1))}万`;
}

function formatPixelLimitRange(minPixels, maxPixels) {
  const minText = formatWanPixels(minPixels);
  const maxText = formatWanPixels(maxPixels);
  if (minText && maxText) return `${minText}–${maxText}像素`;
  if (maxText) return `最高 ${maxText}像素`;
  if (minText) return `不低于 ${minText}像素`;
  return '';
}

function formatImageSizes(size) {
  if (!size || typeof size !== 'object') return null;
  const values = Array.isArray(size.values) ? size.values.filter(Boolean) : [];
  const tiers = inferImageTiersFromSize(size);
  if (values.length === 0 && tiers.length === 0 && !size.default && !size.allowCustom) return null;

  if (tiers.length > 0) {
    const tierText = tiers.join(' / ');
    const tierSet = new Set(tiers.map((item) => item.toUpperCase()));
    const valuesOnlyTiers =
      values.length > 0 && values.every((item) => tierSet.has(String(item).trim().toUpperCase()));
    let summary = tierText;
    if (!valuesOnlyTiers && values.length > 6) {
      summary = `${tierText}（共 ${values.length} 个预设）`;
    } else if (!valuesOnlyTiers && values.length > 0) {
      summary = `${tierText}（${values.join(' / ')}）`;
    }
    return size.default ? `${summary} · 默认 ${size.default}` : summary;
  }

  if (values.length <= 6 && values.length > 0) {
    const main = values.join(' / ');
    return size.default ? `${main} · 默认 ${size.default}` : main;
  }
  if (values.length > 6) {
    const preview = values.slice(0, 3).join(' / ');
    const summary = `${preview} 等 ${values.length} 档`;
    return size.default ? `${summary} · 默认 ${size.default}` : summary;
  }
  return size.default ? `默认 ${size.default}` : '自定义尺寸';
}

export function sortImageTierKeys(keys = []) {
  const unique = [...new Set(keys.map((k) => String(k || '').trim()).filter(Boolean))];
  return unique.sort((a, b) => {
    const rankA = parseImageTier(a)?.rank ?? Infinity;
    const rankB = parseImageTier(b)?.rank ?? Infinity;
    if (rankA !== rankB) return rankA - rankB;
    return a.localeCompare(b, undefined, { numeric: true });
  });
}

export function formatImageSizeSummary(size) {
  return formatImageSizes(size) || '';
}

export function formatUpscaleFactorLabel(factor) {
  if (!factor || typeof factor !== 'object') return '';
  const min = Number(factor.min);
  const max = Number(factor.max);
  if (!Number.isFinite(min) || !Number.isFinite(max) || min <= 0 || max <= 0) return '';
  return min === max ? `${min}× 超分` : `${min}–${max}× 超分`;
}

export function summarizeModelCapabilities(capability) {
  const flags = {
    image4k: false,
    imageLayers: false,
    imageTransparent: false,
    video1080pPlus: false,
    videoRefVideo: false,
    videoAudio: false,
  };
  const tags = [];
  if (!capability || typeof capability !== 'object') {
    return { tags, flags };
  }

  if (capability.image_capabilities && typeof capability.image_capabilities === 'object') {
    const cap = capability.image_capabilities;
    const controls = cap.controls && typeof cap.controls === 'object' ? cap.controls : {};
    const tiers = inferImageTiersFromSize(cap.size);
    const maxTier = tiers.at(-1) || '';
    const maxTierParsed = parseImageTier(maxTier);
    if (maxTierParsed) {
      tags.push({ label: `最高 ${maxTierParsed.label}`, primary: true });
      if (maxTierParsed.rank >= 4) flags.image4k = true;
    }
    if (Object.prototype.hasOwnProperty.call(controls, 'layer_decomposition')) {
      flags.imageLayers = true;
      tags.push({ label: '图层拆解', primary: false });
    }
    if (cap.transparentBackground?.supported) {
      flags.imageTransparent = true;
      tags.push({ label: '透明底', primary: false });
    }
    const formats = Array.isArray(cap.outputFormat?.values)
      ? cap.outputFormat.values.map((v) => String(v).trim().toLowerCase())
      : [];
    const specialFormats = ['gif', 'svg'].filter((fmt) => formats.includes(fmt));
    if (specialFormats.length > 0 && tags.length < 4) {
      tags.push({ label: specialFormats.map((fmt) => fmt.toUpperCase()).join('/'), primary: false });
    }
    if (cap.fixedOutputs > 0 && tags.length < 4) {
      tags.push({ label: `每次 ${cap.fixedOutputs} 张`, primary: false });
    } else if (cap.sequentialGeneration?.supported && tags.length < 4) {
      tags.push({ label: '支持组图', primary: false });
    }
    if (cap.references?.maxImages > 0 && tags.length < 4) {
      tags.push({ label: `参考图 ≤${cap.references.maxImages}`, primary: false });
    }
    return { tags, flags };
  }

  if (capability.video_capabilities && typeof capability.video_capabilities === 'object') {
    const cap = capability.video_capabilities;
    const resolutions = Array.isArray(cap.resolutions) ? cap.resolutions.filter(Boolean) : [];
    const ranked = resolutions
      .map(parseVideoResolution)
      .filter(Boolean)
      .sort((a, b) => a.rank - b.rank || a.label.localeCompare(b.label));
    const highest = ranked.at(-1);
    if (highest) {
      tags.push({ label: `最高 ${highest.label}`, primary: true });
      if (highest.rank >= 1080) flags.video1080pPlus = true;
    }
    if (cap.generateAudio?.supported) {
      flags.videoAudio = true;
      tags.push({ label: '原生配音', primary: false });
    }
    if (cap.references?.maxVideos > 0) {
      flags.videoRefVideo = true;
      tags.push({ label: '参考视频', primary: false });
    }
    return { tags, flags };
  }

  const upscale = capability.media_capabilities?.upscale;
  if (upscale && typeof upscale === 'object') {
    const factorLabel = formatUpscaleFactorLabel(upscale.controls?.upscale_factor);
    if (factorLabel) {
      tags.push({ label: factorLabel, primary: true });
    }
    const refKinds = Array.isArray(upscale.reference_kinds)
      ? upscale.reference_kinds.map((k) => String(k).trim().toLowerCase())
      : [];
    if (refKinds.includes('video')) {
      tags.push({ label: '视频超分', primary: false });
    }
    if (refKinds.includes('image') && tags.length < 4) {
      tags.push({ label: '图片超分', primary: false });
    }
    const formats = Array.isArray(upscale.output_formats)
      ? upscale.output_formats.map((fmt) => String(fmt).trim().toUpperCase()).filter(Boolean)
      : [];
    if (formats.length > 0 && tags.length < 4) {
      tags.push({ label: formats.slice(0, 2).join('/'), primary: false });
    }
    return { tags, flags };
  }

  const mediaCap = capability.media_capabilities;
  if (mediaCap && typeof mediaCap === 'object') {
    const taskCap = mediaCap.video || mediaCap.audio || mediaCap.image || Object.values(mediaCap).find((v) => v && typeof v === 'object');
    if (taskCap) {
      const ops = Array.isArray(taskCap.operations)
        ? taskCap.operations.map((op) => String(op).trim().toLowerCase()).filter(Boolean)
        : [];
      const refKinds = Array.isArray(taskCap.reference_kinds)
        ? taskCap.reference_kinds.map((k) => String(k).trim().toLowerCase()).filter(Boolean)
        : [];
      const formats = Array.isArray(taskCap.output_formats)
        ? taskCap.output_formats.map((fmt) => String(fmt).trim().toUpperCase()).filter(Boolean)
        : [];
      const opLabels = {
        depth_capture: '深度捕捉',
        subtitle_erase: '字幕擦除',
        watermark_erase: '水印擦除',
        privacy_protect: '隐私打码',
        enhance: '画质增强',
        restore: '画质修复',
        remove_background: '抠图去背景',
        stem_separation: '音频分轨',
        video_dubbing: '视频配音',
        video_translation: '视频翻译',
      };
      const matchedOp = ops.map((op) => opLabels[op]).find(Boolean);
      if (matchedOp) {
        tags.push({ label: matchedOp, primary: true });
      }
      if (refKinds.includes('video') && tags.length < 4) tags.push({ label: '视频输入', primary: false });
      if (refKinds.includes('image') && tags.length < 4) tags.push({ label: '图片输入', primary: false });
      if (refKinds.includes('audio') && tags.length < 4) tags.push({ label: '音频输入', primary: false });
      if (formats.length > 0 && tags.length < 4) {
        tags.push({ label: formats.slice(0, 2).join('/'), primary: false });
      }
      return { tags, flags };
    }
  }

  const audioOrThreeDCap =
    (capability.audio_capabilities && typeof capability.audio_capabilities === 'object' && capability.audio_capabilities) ||
    (capability.three_d_capabilities && typeof capability.three_d_capabilities === 'object' && capability.three_d_capabilities) ||
    (capability['3d_capabilities'] && typeof capability['3d_capabilities'] === 'object' && capability['3d_capabilities']) ||
    null;
  if (audioOrThreeDCap) {
    const formats = Array.isArray(audioOrThreeDCap.output_formats || audioOrThreeDCap.outputFormat?.values)
      ? (audioOrThreeDCap.output_formats || audioOrThreeDCap.outputFormat.values).map((fmt) => String(fmt).trim().toUpperCase()).filter(Boolean)
      : [];
    if (formats.length > 0) {
      tags.push({ label: formats.slice(0, 2).join('/'), primary: false });
    }
    return { tags, flags };
  }

  return { tags, flags };
}

function formatDurationValues(duration) {
  if (!duration || typeof duration !== 'object') return null;
  const parts = [];
  if (Array.isArray(duration.values) && duration.values.length > 0) {
    const nums = duration.values.map(Number).filter(Number.isFinite);
    const hasAuto = nums.includes(-1);
    const positive = [...new Set(nums.filter((n) => n > 0))].sort((a, b) => a - b);
    const contiguous =
      positive.length > 3 &&
      positive.every((val, idx) => idx === 0 || val === positive[idx - 1] + 1);
    if (contiguous) {
      parts.push(`${positive[0]}–${positive[positive.length - 1]} 秒`);
    } else if (positive.length > 0) {
      parts.push(`${positive.join(' / ')} 秒`);
    }
    if (hasAuto) {
      parts.push('-1（自动）');
    }
  } else if (duration.min != null || duration.max != null) {
    parts.push(`${duration.min ?? '—'}–${duration.max ?? '—'} 秒`);
  }
  if (duration.default != null) {
    parts.push(`默认 ${duration.default === -1 ? '自动' : `${duration.default} 秒`}`);
  }
  return parts.join(' · ') || null;
}

function formatVideoReferences(refs) {
  if (!refs || typeof refs !== 'object') return null;
  const parts = [];
  if (refs.maxImages > 0) parts.push(`最多 ${refs.maxImages} 图`);
  if (refs.maxVideos > 0) {
    const dur = refs.maxVideoDurationSeconds > 0 ? `（单段 ≤${refs.maxVideoDurationSeconds}s）` : '';
    parts.push(`最多 ${refs.maxVideos} 视频${dur}`);
  }
  if (refs.maxAudios > 0) {
    const dur = refs.maxAudioDurationSeconds > 0 ? `（单段 ≤${refs.maxAudioDurationSeconds}s）` : '';
    parts.push(`最多 ${refs.maxAudios} 音频${dur}`);
  }
  return parts.join(' · ') || null;
}

function sortControlEntries(controls) {
  return Object.entries(controls || {}).sort(([a], [b]) => {
    const rank = (key) => {
      if (key === 'layer_decomposition') return 0;
      if (key.startsWith('layer_decomposition_options.')) return 1;
      return 2;
    };
    return rank(a) - rank(b) || a.localeCompare(b);
  });
}

function buildImageSpecs(modelId, cap) {
  const rows = [];
  const controls = cap.controls && typeof cap.controls === 'object' ? cap.controls : {};
  const hasLayerControl = Object.prototype.hasOwnProperty.call(controls, 'layer_decomposition');
  const hasLayerOptions = Object.keys(controls).some((key) =>
    key.startsWith('layer_decomposition_options.'),
  );

  const sizeParam =
    typeof cap.size?.parameter === 'string' && cap.size.parameter.trim() && cap.size.parameter !== 'none'
      ? cap.size.parameter.trim()
      : 'size';
  const sizeValue = formatImageSizes(cap.size);
  if (sizeValue) {
    const notes = [];
    if (cap.size?.allowCustom) {
      const pixelRange = formatPixelLimitRange(cap.size.minPixels, cap.size.maxPixels);
      notes.push(pixelRange ? `支持自定义 宽x高（总像素 ${pixelRange}）` : '支持自定义 宽x高');
    } else {
      notes.push('仅限预设尺寸');
    }
    if (hasLayerControl) {
      notes.push('拆层模式仅支持省略（默认 auto）或 auto / 1K / 1.5K / 2K，不支持自定义 宽x高');
    }
    rows.push({ field: sizeParam, values: sizeValue, note: notes.join('；') });
  }

  if (cap.fixedOutputs > 0) {
    rows.push({
      field: 'n',
      values: `固定 ${cap.fixedOutputs}（可省略）`,
      note: `单次请求固定返回 ${cap.fixedOutputs} 张，传其他值会报 400`,
    });
  } else if (cap.maxOutputs > 0) {
    const note = cap.sequentialGeneration?.supported
      ? '单次组图请配合 sequential_image_generation="auto" 控制张数'
      : cap.maxOutputs === 1
        ? '单次传 1 或省略'
        : `单次最多 ${cap.maxOutputs} 张`;
    rows.push({
      field: 'n',
      values: cap.maxOutputs === 1 ? '1（可省略）' : `1–${cap.maxOutputs}`,
      note,
    });
  }

  const isMattingOnly = cap.size?.parameter === 'none' && cap.references?.maxImages === 1;

  if (cap.references?.maxImages > 0) {
    const notes = isMattingOnly
      ? ['待抠图原图；同步 /v1/images/edits 传 image，异步 /v1/media/tasks 传 input.references']
      : [cap.references.maskSupported ? '支持参考图编辑与 mask 蒙版' : '支持参考图编辑（不支持 mask 蒙版）'];
    if (hasLayerControl) {
      notes.push('开启拆层时须恰好传入 1 张');
    }
    rows.push({
      field: 'image',
      values: isMattingOnly ? '恰好 1 张（必填）' : `最多 ${cap.references.maxImages} 张`,
      note: notes.join('；'),
    });
  }

  if (cap.quality?.supported && Array.isArray(cap.quality.values) && cap.quality.values.length > 0) {
    rows.push({
      field: 'quality',
      values: `${cap.quality.values.join(' / ')}${cap.quality.default ? ` · 默认 ${cap.quality.default}` : ''}`,
      note: '画质档位',
    });
  }

  if (isMattingOnly) {
    rows.push({
      field: 'operation（异步任务）',
      values: 'edit（必填）',
      note: '仅 POST /v1/media/tasks 需填 edit（同步 /v1/images/edits 省略）；固定输出透明底 RGBA PNG，保留原图尺寸（勿传 size / background）',
    });
  }

  if (cap.outputFormat?.supported && Array.isArray(cap.outputFormat.values) && cap.outputFormat.values.length > 0) {
    rows.push({
      field: 'output_format',
      values: `${cap.outputFormat.values.join(' / ')}${cap.outputFormat.default ? ` · 默认 ${cap.outputFormat.default}` : ''}`,
      note: '输出图片格式',
    });
  }

  if (!isMattingOnly && (cap.background?.supported || cap.transparentBackground?.supported)) {
    const bgValues =
      Array.isArray(cap.background?.values) && cap.background.values.length > 0
        ? `${cap.background.values.join(' / ')}${cap.background.default ? ` · 默认 ${cap.background.default}` : ''}`
        : '支持透明底（transparent）';
    const bgNotes = [];
    if (cap.background?.requiresAlphaInputImage) {
      bgNotes.push('transparent 须传入 1 张带透明通道的原图并输出 PNG');
    } else {
      bgNotes.push('transparent 须配合 PNG 输出（勿传 jpeg）');
    }
    if (hasLayerControl) {
      bgNotes.push('拆层模式下不可传入');
    }
    rows.push({
      field: 'background',
      values: bgValues,
      note: bgNotes.join('；'),
    });
  }

  if (cap.sequentialGeneration?.supported) {
    rows.push({
      field: 'sequential_image_generation',
      values: 'disabled（默认）/ auto',
      note: '设为 auto 时可配合 sequential_image_generation_options.max_images（1–15）连续生成组图',
    });
  }

  for (const [key, ctrl] of sortControlEntries(controls)) {
    const notes = [];
    if (key === 'layer_decomposition') {
      notes.push('须传恰好 1 张 image，prompt 可省略');
      notes.push(
        hasLayerOptions
          ? '可配合 layer_decomposition_options 细调层数与 OCR'
          : '该型号不支持传 layer_decomposition_options（传入会报错）',
      );
    } else if (CONTROL_LABELS[key]) {
      notes.push(CONTROL_LABELS[key]);
    }
    const condition = formatVisibleWhen(ctrl?.visible_when);
    if (condition) notes.push(condition);
    const requiredCondition = formatRequiredWhen(ctrl?.required_when);
    if (requiredCondition) notes.push(requiredCondition);
    rows.push({
      field: key,
      values: formatControlValues(ctrl),
      note: notes.join('；') || '型号专属可选参数',
    });
  }

  const defaultPayload = isMattingOnly
    ? {
        model: modelId,
        image: ['https://example.com/subject.png'],
      }
    : {
        model: modelId,
        prompt: '雨夜江南木茶馆远景，暖黄灯笼倒映在湿润木廊上',
      };
  const hasSizeParam = cap.size?.parameter !== 'none';
  if (!isMattingOnly && hasSizeParam && cap.size?.default) defaultPayload[sizeParam] = cap.size.default;
  if (!isMattingOnly && cap.quality?.supported && cap.quality.default) defaultPayload.quality = cap.quality.default;

  const examples = [
    { id: 'default', label: '复制最小请求 JSON', payload: defaultPayload },
  ];

  if (!isMattingOnly && cap.background?.supported && !cap.background.requiresAlphaInputImage) {
    const transparentPayload = {
      ...defaultPayload,
      output_format: 'png',
      background: 'transparent',
    };
    examples.push({
      id: 'transparent',
      label: '复制透明底 PNG JSON',
      payload: transparentPayload,
    });
  }

  if (hasLayerControl) {
    const layerPayload = {
      model: modelId,
      image: ['https://example.com/poster.png'],
      size: '1K',
      layer_decomposition: true,
    };
    if (hasLayerOptions) {
      const opts = {};
      if (controls['layer_decomposition_options.max_images']) {
        opts.max_images = 10;
      }
      if (controls['layer_decomposition_options.text_recognition']) {
        opts.text_recognition = true;
      }
      if (Object.keys(opts).length > 0) {
        layerPayload.layer_decomposition_options = opts;
      }
    }
    examples.push({
      id: 'layers',
      label: hasLayerOptions ? '复制拆层 JSON（含 options）' : '复制拆层 JSON',
      payload: layerPayload,
    });
  }

  const asyncOptions = {};
  if (!isMattingOnly && hasSizeParam && sizeParam === 'size' && cap.size?.default) asyncOptions.size = cap.size.default;
  if (!isMattingOnly && cap.quality?.supported && cap.quality.default) asyncOptions.quality = cap.quality.default;
  examples.push({
    id: 'async',
    label: '复制异步任务 JSON',
    payload: {
      task_ref: `${modelId}-demo-01`,
      media_type: 'image',
      model: modelId,
      operation: isMattingOnly ? 'edit' : 'generate',
      async: true,
      input: isMattingOnly
        ? {
            references: [
              { kind: 'image', role: 'reference', url: 'https://example.com/subject.png' },
            ],
          }
        : {
            prompt: '雨夜江南木茶馆远景，暖黄灯笼倒映在湿润木廊上',
          },
      ...(Object.keys(asyncOptions).length > 0 ? { options: asyncOptions } : {}),
    },
  });

  return {
    endpoint: isMattingOnly ? 'POST /v1/images/edits' : 'POST /v1/images/generations',
    asyncEndpoint: 'POST /v1/media/tasks',
    rows,
    examples,
  };
}

function buildVideoSpecs(modelId, cap) {
  const rows = [];
  if (Array.isArray(cap.operations) && cap.operations.length > 0) {
    rows.push({
      field: 'operation',
      values: `${cap.operations.join(' / ')}${cap.defaultOperation ? ` · 默认 ${cap.defaultOperation}` : ''}`,
      note: '支持的生成模式',
    });
  }
  if (Array.isArray(cap.resolutions) && cap.resolutions.length > 0) {
    rows.push({
      field: 'options.resolution',
      values: `${cap.resolutions.join(' / ')}${cap.defaultResolution ? ` · 默认 ${cap.defaultResolution}` : ''}`,
      note: '输出分辨率档位',
    });
  }
  if (Array.isArray(cap.ratios) && cap.ratios.length > 0) {
    const fourKRatios = Array.isArray(cap.controls?.fourKRatios) ? cap.controls.fourKRatios.filter(Boolean) : [];
    const ratioValues = fourKRatios.length > 0
      ? `${cap.ratios.join(' / ')}；4K 专属 ${fourKRatios.join(' / ')}`
      : cap.ratios.join(' / ');
    rows.push({
      field: 'options.ratio',
      values: `${ratioValues}${cap.defaultRatio ? ` · 默认 ${cap.defaultRatio}` : ''}`,
      note: fourKRatios.length > 0 ? '画幅比例（4K 专属画幅仅限文生与全能参考，图生与编辑/延长不可用）' : '画幅比例',
    });
  }
  if (Array.isArray(cap.controls?.dynamicRange) && cap.controls.dynamicRange.length > 0) {
    const hdrResolutions = Array.isArray(cap.controls?.dynamicRangeResolutions)
      ? cap.controls.dynamicRangeResolutions.filter(Boolean)
      : [];
    const hdrScope = hdrResolutions.length > 0 ? `（HDR 仅支持 ${hdrResolutions.join(' / ')}）` : '';
    rows.push({
      field: 'options.dynamic_range',
      values: `${cap.controls.dynamicRange.join(' / ')} · 默认 ${cap.controls.dynamicRange[0]}`,
      note: `动态范围${hdrScope}`,
    });
  }
  const durationText = formatDurationValues(cap.duration);
  if (durationText) {
    rows.push({ field: 'options.duration', values: durationText, note: '生成视频时长' });
  }
  const refsText = formatVideoReferences(cap.references);
  if (refsText) {
    rows.push({ field: 'input.references', values: refsText, note: '参考素材数量与时长上限' });
  }
  for (const [capKey, apiField, label] of VIDEO_FLAG_FIELDS) {
    const flag = cap[capKey];
    if (flag?.supported) {
      const def = flag.default !== undefined ? ` · 默认 ${formatPrimitive(flag.default)}` : '';
      rows.push({
        field: `options.${apiField}`,
        values: `true / false${def}`,
        note: label,
      });
    }
  }
  if (Array.isArray(cap.controls?.promptExpansionModes) && cap.controls.promptExpansionModes.length > 0) {
    rows.push({
      field: 'options.prompt_expansion_mode',
      values: cap.controls.promptExpansionModes.join(' / '),
      note: '提示词扩写模式',
    });
  }
  if (cap.controls?.seed) {
    rows.push({
      field: 'options.seed',
      values: '整数',
      note: '随机种子（用于复现构图与运镜）',
    });
  }

  const options = {};
  if (cap.defaultResolution) options.resolution = cap.defaultResolution;
  if (cap.defaultRatio) options.ratio = cap.defaultRatio;
  if (cap.duration?.default != null) options.duration = cap.duration.default;

  const payload = {
    task_ref: `${modelId}-demo-01`,
    media_type: 'video',
    model: modelId,
    operation: cap.defaultOperation || cap.operations?.[0] || 'text_to_video',
    input: { prompt: '镜头平稳推进，雨丝落在大理石水池上泛起涟漪' },
    ...(Object.keys(options).length > 0 ? { options } : {}),
  };

  return {
    endpoint: 'POST /v1/media/tasks',
    rows,
    examples: [{ id: 'default', label: '复制最小请求 JSON', payload }],
  };
}

function buildMediaSpecs(modelId, mediaCapabilities) {
  const entries = Object.entries(mediaCapabilities || {}).filter(
    ([, spec]) => spec && typeof spec === 'object',
  );
  if (entries.length === 0) return { endpoint: 'POST /v1/media/tasks', rows: [], examples: [] };

  const [primaryKind, primarySpec] = entries[0];
  const rows = [];
  for (const [kind, spec] of entries) {
    const prefix = entries.length > 1 ? `[${kind}] ` : '';
    if (Array.isArray(spec.operations) && spec.operations.length > 0) {
      rows.push({
        field: `${prefix}operation`,
        values: spec.operations.join(' / '),
        note: '支持的操作类型',
      });
    }
    if (Array.isArray(spec.reference_kinds) && spec.reference_kinds.length > 0) {
      rows.push({
        field: `${prefix}input.references`,
        values: spec.reference_kinds.join(' / '),
        note: '支持的输入素材类型',
      });
    }
    if (Array.isArray(spec.output_formats) && spec.output_formats.length > 0) {
      rows.push({
        field: `${prefix}output_format`,
        values: spec.output_formats.join(' / '),
        note: '输出文件格式',
      });
    }
    if (spec.prompt_max_chars > 0) {
      rows.push({
        field: `${prefix}input.prompt`,
        values: `≤ ${spec.prompt_max_chars} 字符`,
        note: '文本内容长度上限',
      });
    }
    for (const [key, ctrl] of sortControlEntries(spec.controls)) {
      const notes = [];
      if (CONTROL_LABELS[key]) notes.push(CONTROL_LABELS[key]);
      const condition = formatVisibleWhen(ctrl?.visible_when);
      if (condition) notes.push(condition);
      const requiredCondition = formatRequiredWhen(ctrl?.required_when);
      if (requiredCondition) notes.push(requiredCondition);
      rows.push({
        field: `${prefix}options.${key}`,
        values: formatControlValues(ctrl),
        note: notes.join('；') || '型号专属参数',
      });
    }
  }

  const options = {};
  for (const [key, ctrl] of sortControlEntries(primarySpec.controls)) {
    if (ctrl?.required) {
      options[key] = ctrl.default ?? (Array.isArray(ctrl.enum) && ctrl.enum[0]) ?? `<${key}>`;
    }
  }
  const input = {};
  if (primarySpec.prompt_max_chars > 0 || !primarySpec.reference_kinds?.length) {
    input.prompt = '示例文本内容';
  }
  if (Array.isArray(primarySpec.reference_kinds) && primarySpec.reference_kinds.length > 0) {
    const refKind = primarySpec.reference_kinds[0];
    const ext = refKind === 'video' ? 'mp4' : refKind === 'audio' ? 'mp3' : 'png';
    const primaryOp = primarySpec.operations?.[0] || '';
    const usesSourceRole =
      primaryKind === 'upscale' ||
      ['subtitle_erase', 'watermark_erase', 'privacy_protect', 'stem_separation', 'video_dubbing', 'video_translation', 'depth_capture'].includes(primaryOp);
    const role = usesSourceRole ? 'source' : 'reference';
    input.references = [
      { kind: refKind, role, url: `https://example.com/input.${ext}` },
    ];
  }

  const payload = {
    task_ref: `${modelId}-demo-01`,
    media_type: primaryKind,
    model: modelId,
    operation: primarySpec.operations?.[0] || 'generate',
    input,
    ...(Object.keys(options).length > 0 ? { options } : {}),
  };

  return {
    endpoint: 'POST /v1/media/tasks',
    rows,
    examples: [{ id: 'default', label: '复制最小请求 JSON', payload }],
  };
}

export function buildModelParameterSpecs(modelId, capability) {
  if (!modelId || !capability || typeof capability !== 'object') {
    return { endpoint: '', rows: [], examples: [] };
  }
  if (capability.image_capabilities && typeof capability.image_capabilities === 'object') {
    return buildImageSpecs(modelId, capability.image_capabilities);
  }
  if (capability.video_capabilities && typeof capability.video_capabilities === 'object') {
    return buildVideoSpecs(modelId, capability.video_capabilities);
  }
  if (capability.media_capabilities && typeof capability.media_capabilities === 'object') {
    return buildMediaSpecs(modelId, capability.media_capabilities);
  }
  return { endpoint: '', rows: [], examples: [] };
}

export function hasModelParameters(modelId, capability) {
  return buildModelParameterSpecs(modelId, capability).rows.length > 0;
}
