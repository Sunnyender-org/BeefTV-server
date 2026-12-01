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
  output_format: '输出格式',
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

function formatImageSizes(size) {
  if (!size || typeof size !== 'object') return null;
  const values = Array.isArray(size.values) ? size.values.filter(Boolean) : [];
  if (values.length === 0 && !size.default && !size.allowCustom) return null;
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
    notes.push(cap.size?.allowCustom ? '支持自定义 宽x高' : '仅限预设尺寸');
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

  if (cap.references?.maxImages > 0) {
    const notes = [cap.references.maskSupported ? '支持参考图编辑与 mask 蒙版' : '支持参考图编辑（不支持 mask 蒙版）'];
    if (hasLayerControl) {
      notes.push('开启拆层时须恰好传入 1 张');
    }
    rows.push({
      field: 'image',
      values: `最多 ${cap.references.maxImages} 张`,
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

  if (cap.outputFormat?.supported && Array.isArray(cap.outputFormat.values) && cap.outputFormat.values.length > 0) {
    rows.push({
      field: 'output_format',
      values: `${cap.outputFormat.values.join(' / ')}${cap.outputFormat.default ? ` · 默认 ${cap.outputFormat.default}` : ''}`,
      note: '输出图片格式',
    });
  }

  if (cap.transparentBackground?.supported) {
    rows.push({
      field: 'background',
      values: '支持透明底（transparent）',
      note: hasLayerControl
        ? '透明底须配合 PNG 输出；拆层模式下不可传入'
        : '透明底须配合 PNG 输出',
    });
  }

  if (cap.directDelivery?.supported) {
    rows.push({
      field: 'X-Beeftv-Image-Delivery',
      values: 'managed（默认）/ direct',
      note: '可选请求头；传 direct 跳过 COS 转存直出上游临时链接',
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
    rows.push({
      field: key,
      values: formatControlValues(ctrl),
      note: notes.join('；') || '型号专属可选参数',
    });
  }

  const defaultPayload = {
    model: modelId,
    prompt: '雨夜江南木茶馆远景，暖黄灯笼倒映在湿润木廊上',
  };
  if (cap.size?.default) defaultPayload[sizeParam] = cap.size.default;
  if (cap.quality?.supported && cap.quality.default) defaultPayload.quality = cap.quality.default;

  const examples = [
    { id: 'default', label: '复制最小请求 JSON', payload: defaultPayload },
  ];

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

  return {
    endpoint: 'POST /v1/images/generations',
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
    rows.push({
      field: 'options.ratio',
      values: `${cap.ratios.join(' / ')}${cap.defaultRatio ? ` · 默认 ${cap.defaultRatio}` : ''}`,
      note: '画幅比例',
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
    const role = primaryKind === 'upscale' ? 'source' : 'reference';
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
