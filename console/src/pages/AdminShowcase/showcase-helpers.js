export const SHOWCASE_CATEGORIES = ['模型直出', '爆款复刻', '漫剧短剧', '电商带货', '口播剪辑'];

export const SHOWCASE_FILTER_CATEGORIES = ['全部', ...SHOWCASE_CATEGORIES];

export const SHOWCASE_EXECUTION_MODES = [
  { value: '', label: '标准模式' },
  { value: 'prompt_direct', label: '零素材直出 (prompt_direct)' },
  { value: 'reference_media', label: '参考素材创作 (reference_media)' },
  { value: 'video_clone', label: '原片复刻 (video_clone)' },
  { value: 'multi_step', label: '多阶段编排 (multi_step)' },
];

export const SHOWCASE_ASPECTS = ['9:16', '16:9', '1:1'];

export const SHOWCASE_SLOT_MEDIA_KINDS = [
  { value: 'image', label: '图片素材 (image)' },
  { value: 'video', label: '视频素材 (video)' },
  { value: 'audio', label: '音频素材 (audio)' },
  { value: 'image_or_audio', label: '图片或音频 (image_or_audio)' },
  { value: 'none', label: '无素材槽 (none)' },
];

export const SHOWCASE_COVER_VARIANTS = [
  'viral-swap',
  'viral-style',
  'drama-hook',
  'drama-wuxia',
  'ugc-3beat',
  'ugc-skincare',
  'talk-broll',
  'talk-pitch',
];

const SLUG_RE = /^[a-z0-9-]+$/;
const VARIANT_RE = /^[a-zA-Z0-9_-]+$/;

export function validateShowcaseUrl(raw, { allowEmpty = false } = {}) {
  const value = String(raw ?? '').trim();
  if (!value) {
    return allowEmpty ? '' : 'URL 不能为空';
  }
  if (value.length > 512) {
    return 'URL 长度不能超过 512 字符';
  }
  if (/[\r\n\t\s]/.test(value)) {
    return 'URL 不能包含空白或换行字符';
  }
  if (value.startsWith('/')) {
    if (value.startsWith('//')) {
      return '不允许使用协议相对路径 URL';
    }
    if (!value.startsWith('/showcase/') || value.length <= '/showcase/'.length) {
      return '相对路径必须以 /showcase/ 开头';
    }
    if (value.includes('..') || value.includes('\\')) {
      return 'URL 包含非法路径片段';
    }
    return '';
  }

  let parsed;
  try {
    parsed = new URL(value);
  } catch {
    return 'URL 格式不合法';
  }
  const protocol = parsed.protocol.toLowerCase();
  if (protocol === 'https:') {
    if (!parsed.hostname) {
      return 'HTTPS URL 缺少主机名';
    }
    return '';
  }
  if (protocol === 'http:') {
    const host = parsed.hostname.toLowerCase();
    if (host === 'localhost' || host === '127.0.0.1') {
      return '';
    }
    return '仅允许 https:// 或 /showcase/ 路径（本地仅限 localhost）';
  }
  return `不支持的 URL 协议（${protocol.replace(':', '')}）`;
}

export function createEmptyShowcaseDraft(nextSortOrder = 10) {
  return {
    id: '',
    category: SHOWCASE_CATEGORIES[0],
    mode: '',
    badge: '',
    title: '',
    subtitle: '',
    durationLabel: '8s',
    aspect: '9:16',
    coverVariant: 'viral-style',
    posterUrl: '/showcase/',
    previewVideoUrl: '',
    referenceVideoUrl: '',
    templateBundleUrl: '',
    defaultImageModel: 'gpt-image-2.6',
    defaultVideoModel: 'minimax-h3-beeftv',
    featuredModelsText: 'minimax-h3-beeftv',
    seedReferenceVideo: false,
    hasAudio: true,
    workflowSummary: '',
    starterAssets: [],
    skillId: '',
    slotPlaceholder: '',
    slotMediaKind: 'image',
    slotLabel: '',
    promptTemplate: '',
    replacementHints: [],
    sortOrder: nextSortOrder,
    enabled: true,
  };
}

export function draftFromShowcaseCase(item) {
  return {
    id: item?.id || '',
    category: item?.category || SHOWCASE_CATEGORIES[0],
    mode: item?.mode || '',
    badge: item?.badge || '',
    title: item?.title || '',
    subtitle: item?.subtitle || '',
    durationLabel: item?.durationLabel || '',
    aspect: item?.aspect || '9:16',
    coverVariant: item?.coverVariant || 'viral-style',
    posterUrl: item?.posterUrl || '',
    previewVideoUrl: item?.previewVideoUrl || '',
    referenceVideoUrl: item?.referenceVideoUrl || '',
    templateBundleUrl: item?.templateBundleUrl || '',
    defaultImageModel: item?.defaultImageModel || '',
    defaultVideoModel: item?.defaultVideoModel || '',
    featuredModelsText: Array.isArray(item?.featuredModels)
      ? item.featuredModels.join(', ')
      : '',
    seedReferenceVideo: Boolean(item?.seedReferenceVideo),
    hasAudio: typeof item?.hasAudio === 'boolean' ? item.hasAudio : null,
    workflowSummary: item?.workflowSummary || '',
    starterAssets: Array.isArray(item?.starterAssets) ? item.starterAssets : [],
    skillId: item?.skillId || '',
    slotPlaceholder: item?.slotPlaceholder || '',
    slotMediaKind: item?.slotMediaKind || 'image',
    slotLabel: item?.slotLabel || '',
    promptTemplate: item?.promptTemplate || '',
    replacementHints: Array.isArray(item?.replacementHints)
      ? item.replacementHints.map((h) => ({
          id: h?.id || '',
          label: h?.label || '',
          value: h?.value || '',
        }))
      : [],
    sortOrder: Number.isFinite(Number(item?.sortOrder)) ? Number(item.sortOrder) : 0,
    enabled: item?.enabled !== false,
  };
}

export function validateShowcaseForm(draft) {
  const errors = {};
  const id = String(draft?.id ?? '').trim();
  if (!id || id.length > 64 || !SLUG_RE.test(id)) {
    errors.id = '案例 ID 须为 1-64 位小写字母、数字或连字符 [a-z0-9-]';
  }

  const category = String(draft?.category ?? '').trim();
  if (!SHOWCASE_CATEGORIES.includes(category)) {
    errors.category = '请选择有效分类';
  }

  const execMode = String(draft?.mode ?? '').trim();
  if (
    execMode &&
    !['prompt_direct', 'reference_media', 'video_clone', 'multi_step'].includes(execMode)
  ) {
    errors.mode = '执行模式不合法';
  }

  const badge = String(draft?.badge ?? '').trim();
  if ([...badge].length > 64) {
    errors.badge = '角标文案不能超过 64 字';
  }

  const workflowSummary = String(draft?.workflowSummary ?? '').trim();
  if ([...workflowSummary].length > 500) {
    errors.workflowSummary = '流程说明不能超过 500 字';
  }

  const title = String(draft?.title ?? '').trim();
  if (!title) {
    errors.title = '请输入案例标题';
  } else if ([...title].length > 120) {
    errors.title = '标题长度不能超过 120 字';
  }

  const subtitle = String(draft?.subtitle ?? '').trim();
  if ([...subtitle].length > 255) {
    errors.subtitle = '副标题长度不能超过 255 字';
  }

  const durationLabel = String(draft?.durationLabel ?? '').trim();
  if ([...durationLabel].length > 32) {
    errors.durationLabel = '时长标签不能超过 32 字';
  }

  const aspect = String(draft?.aspect ?? '').trim();
  if (!SHOWCASE_ASPECTS.includes(aspect)) {
    errors.aspect = '画幅仅支持 9:16、16:9 或 1:1';
  }

  const coverVariant = String(draft?.coverVariant ?? '').trim();
  if (!coverVariant || coverVariant.length > 48 || !VARIANT_RE.test(coverVariant)) {
    errors.coverVariant = '封面样式标识仅支持字母、数字、下划线与连字符';
  }

  const posterErr = validateShowcaseUrl(draft?.posterUrl, { allowEmpty: false });
  if (posterErr) errors.posterUrl = posterErr;

  const videoErr = validateShowcaseUrl(draft?.previewVideoUrl, { allowEmpty: false });
  if (videoErr) errors.previewVideoUrl = videoErr;

  const refErr = validateShowcaseUrl(draft?.referenceVideoUrl, { allowEmpty: true });
  if (refErr) errors.referenceVideoUrl = refErr;

  const bundleErr = validateShowcaseUrl(draft?.templateBundleUrl, { allowEmpty: true });
  if (bundleErr) errors.templateBundleUrl = bundleErr;

  const slotMediaKind = String(draft?.slotMediaKind ?? '').trim();
  if (!['image', 'video', 'audio', 'image_or_audio', 'none'].includes(slotMediaKind)) {
    errors.slotMediaKind = '槽位类型仅支持 image、video、audio、image_or_audio 或 none';
  }

  const hints = Array.isArray(draft?.replacementHints) ? draft.replacementHints : [];
  if (hints.length > 20) {
    errors.replacementHints = '替换提示最多支持 20 条';
  } else {
    const seen = new Set();
    for (let i = 0; i < hints.length; i += 1) {
      const h = hints[i] || {};
      const hid = String(h.id ?? '').trim();
      const label = String(h.label ?? '').trim();
      const val = String(h.value ?? '').trim();
      if (!hid || !label || !val) {
        errors.replacementHints = `第 ${i + 1} 条替换提示的 id、标签与替换文案均不能为空`;
        break;
      }
      if (!VARIANT_RE.test(hid) || hid.length > 64) {
        errors.replacementHints = `第 ${i + 1} 条替换提示 id「${hid}」格式不合法`;
        break;
      }
      if (seen.has(hid)) {
        errors.replacementHints = `替换提示 id「${hid}」重复`;
        break;
      }
      seen.add(hid);
    }
  }

  return {
    valid: Object.keys(errors).length === 0,
    errors,
  };
}

export function buildShowcasePayload(draft, { isEdit = false } = {}) {
  const hints = Array.isArray(draft?.replacementHints)
    ? draft.replacementHints.map((h) => ({
        id: String(h?.id ?? '').trim(),
        label: String(h?.label ?? '').trim(),
        value: String(h?.value ?? '').trim(),
      }))
    : [];

  const featuredModels = String(draft?.featuredModelsText ?? '')
    .split(/[,，\n]+/)
    .map((m) => m.trim())
    .filter(Boolean);

  const payload = {
    category: String(draft?.category ?? '').trim(),
    mode: String(draft?.mode ?? '').trim(),
    badge: String(draft?.badge ?? '').trim(),
    title: String(draft?.title ?? '').trim(),
    subtitle: String(draft?.subtitle ?? '').trim(),
    durationLabel: String(draft?.durationLabel ?? '').trim(),
    aspect: String(draft?.aspect ?? '9:16').trim() || '9:16',
    coverVariant: String(draft?.coverVariant ?? 'viral-swap').trim() || 'viral-swap',
    posterUrl: String(draft?.posterUrl ?? '').trim(),
    previewVideoUrl: String(draft?.previewVideoUrl ?? '').trim(),
    referenceVideoUrl: String(draft?.referenceVideoUrl ?? '').trim(),
    templateBundleUrl: String(draft?.templateBundleUrl ?? '').trim(),
    defaultImageModel: String(draft?.defaultImageModel ?? '').trim(),
    defaultVideoModel: String(draft?.defaultVideoModel ?? '').trim(),
    featuredModels,
    seedReferenceVideo: Boolean(draft?.seedReferenceVideo),
    hasAudio: typeof draft?.hasAudio === 'boolean' ? draft.hasAudio : null,
    workflowSummary: String(draft?.workflowSummary ?? '').trim(),
    starterAssets: Array.isArray(draft?.starterAssets) ? draft.starterAssets : [],
    skillId: String(draft?.skillId ?? '').trim(),
    slotPlaceholder: String(draft?.slotPlaceholder ?? '').trim(),
    slotMediaKind: String(draft?.slotMediaKind ?? 'image').trim() || 'image',
    slotLabel: String(draft?.slotLabel ?? '').trim(),
    promptTemplate: String(draft?.promptTemplate ?? '').trim(),
    replacementHints: hints,
    sortOrder: Number.isFinite(Number(draft?.sortOrder)) ? Math.trunc(Number(draft.sortOrder)) : 0,
    enabled: Boolean(draft?.enabled),
  };
  if (!isEdit) {
    payload.id = String(draft?.id ?? '').trim();
  }
  return payload;
}

export function filterAdminShowcaseCases(
  cases,
  { category = '全部', status = 'all', query = '' } = {},
) {
  const list = Array.isArray(cases) ? cases : [];
  const q = String(query ?? '').trim().toLowerCase();
  return list.filter((item) => {
    if (category && category !== '全部' && item.category !== category) {
      return false;
    }
    if (status === 'enabled' && !item.enabled) {
      return false;
    }
    if (status === 'disabled' && item.enabled) {
      return false;
    }
    if (q) {
      const hay = [
        item.id,
        item.title,
        item.subtitle,
        item.category,
        item.badge,
        item.mode,
        item.skillId,
        item.defaultImageModel,
        item.defaultVideoModel,
        ...(Array.isArray(item.featuredModels) ? item.featuredModels : []),
      ]
        .filter(Boolean)
        .join(' ')
        .toLowerCase();
      if (!hay.includes(q)) return false;
    }
    return true;
  });
}

export function moveShowcaseCaseOrder(cases, targetId, direction) {
  const list = Array.isArray(cases) ? cases : [];
  const index = list.findIndex((item) => item.id === targetId);
  if (index < 0) return null;
  const swapIndex = direction === 'up' ? index - 1 : direction === 'down' ? index + 1 : -1;
  if (swapIndex < 0 || swapIndex >= list.length) return null;
  const next = list.map((item) => item.id);
  const tmp = next[index];
  next[index] = next[swapIndex];
  next[swapIndex] = tmp;
  return next;
}
