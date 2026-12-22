/*
Copyright (C) 2025 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/

export const ENTERPRISE_PRICING_DISPLAY_OPTION_KEY = 'EnterprisePricingDisplay';
export const ENTERPRISE_PRICING_SECTION_ORDER_OPTION_KEY = 'EnterprisePricingSectionOrder';

export const ENTERPRISE_PRICING_PREVIEW_URL = '/api/option/enterprise_pricing_preview';

export const DEFAULT_ENTERPRISE_SECTION_ORDER = [
  'video',
  'image',
  '3d',
  'audio',
  'text',
  'upscale',
  'media_processing',
  'web_tools',
];

export const ENTERPRISE_DISPLAY_KIND_OPTIONS = [
  { value: 'video', label: '视频模型' },
  { value: 'image', label: '图像模型' },
  { value: 'audio', label: '音频模型' },
  { value: 'text', label: '文本模型' },
  { value: '3d', label: '3D 模型' },
  { value: 'upscale', label: '超分模型' },
  { value: 'media_processing', label: '媒体处理' },
  { value: 'web_tools', label: '联网搜索' },
];

export const ENTERPRISE_DISPLAY_KIND_LABELS = Object.fromEntries(
  ENTERPRISE_DISPLAY_KIND_OPTIONS.map((item) => [item.value, item.label]),
);

const VALID_DISPLAY_KINDS = new Set(
  ENTERPRISE_DISPLAY_KIND_OPTIONS.map((item) => item.value),
);

const MAX_DISPLAY_NAME_RUNES = 80;
const MAX_FEATURE_PROJECT_RUNES = 80;
const MIN_SORT_ORDER = -10000;
const MAX_SORT_ORDER = 10000;

export const normalizeDisplayModelKey = (modelName) =>
  String(modelName || '')
    .trim()
    .toLowerCase();

const hasControlChars = (value) => /[\x00-\x1f\x7f]/.test(String(value || ''));

const parseSortOrder = (value) => {
  if (value === '' || value === null || value === undefined) return null;
  const n = Number(value);
  if (!Number.isFinite(n) || !Number.isInteger(n)) return NaN;
  return n;
};

export const normalizeDisplayOverrideRow = (raw = {}) => {
  if (!raw || typeof raw !== 'object') {
    return {
      display_kind: '',
      sort_order: '',
      display_name: '',
      feature_project: '',
    };
  }
  const kind = String(raw.display_kind || '')
    .trim()
    .toLowerCase();
  const sortOrder =
    raw.sort_order === '' ||
    raw.sort_order === null ||
    raw.sort_order === undefined
      ? ''
      : Number(raw.sort_order);
  return {
    display_kind: VALID_DISPLAY_KINDS.has(kind) ? kind : '',
    sort_order: Number.isFinite(sortOrder) ? sortOrder : '',
    display_name:
      typeof raw.display_name === 'string' ? raw.display_name : '',
    feature_project:
      typeof raw.feature_project === 'string' ? raw.feature_project : '',
  };
};

export const parseEnterprisePricingDisplayValue = (raw) => {
  if (!raw) return {};
  let parsed = raw;
  if (typeof raw === 'string') {
    const trimmed = raw.trim();
    if (!trimmed) return {};
    try {
      parsed = JSON.parse(trimmed);
    } catch {
      return {};
    }
  }
  if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
    return {};
  }
  const result = {};
  Object.entries(parsed).forEach(([key, value]) => {
    const normalized = normalizeDisplayModelKey(key);
    if (!normalized) return;
    result[normalized] = normalizeDisplayOverrideRow(value);
  });
  return result;
};

export const hasCustomDisplayOverride = (entry = {}) => {
  if (!entry || typeof entry !== 'object') return false;
  if (String(entry.display_kind || '').trim()) return true;
  if (
    entry.sort_order !== '' &&
    entry.sort_order !== null &&
    entry.sort_order !== undefined
  ) {
    return true;
  }
  if (String(entry.display_name || '').trim()) return true;
  if (String(entry.feature_project || '').trim()) return true;
  return false;
};

export const validateEnterprisePricingDisplayDraft = (draft = {}) => {
  if (!draft || typeof draft !== 'object') return '';
  for (const [modelName, entry] of Object.entries(draft)) {
    const key = normalizeDisplayModelKey(modelName);
    if (!key) continue;
    if (!hasCustomDisplayOverride(entry)) continue;

    const kind = String(entry.display_kind || '')
      .trim()
      .toLowerCase();
    if (kind && !VALID_DISPLAY_KINDS.has(kind)) {
      return `${key}：展示分类无效（${kind}）`;
    }

    const order = parseSortOrder(entry.sort_order);
    if (Number.isNaN(order)) {
      return `${key}：排序权重必须是整数`;
    }
    if (order !== null && (order < MIN_SORT_ORDER || order > MAX_SORT_ORDER)) {
      return `${key}：排序权重超出范围（${MIN_SORT_ORDER} 到 ${MAX_SORT_ORDER}）`;
    }

    const displayName = String(entry.display_name || '').trim();
    if (hasControlChars(displayName)) {
      return `${key}：展示名称不能包含换行或控制字符`;
    }
    if (Array.from(displayName).length > MAX_DISPLAY_NAME_RUNES) {
      return `${key}：展示名称过长（最多 ${MAX_DISPLAY_NAME_RUNES} 字）`;
    }

    const featureProject = String(entry.feature_project || '').trim();
    if (hasControlChars(featureProject)) {
      return `${key}：计费项目文案不能包含换行或控制字符`;
    }
    if (Array.from(featureProject).length > MAX_FEATURE_PROJECT_RUNES) {
      return `${key}：计费项目文案过长（最多 ${MAX_FEATURE_PROJECT_RUNES} 字）`;
    }
  }
  return '';
};

export const buildEnterprisePricingDisplayValue = (draft = {}) => {
  const output = {};
  Object.keys(draft || {})
    .map(normalizeDisplayModelKey)
    .filter(Boolean)
    .sort()
    .forEach((key) => {
      const entry = draft[key];
      if (!hasCustomDisplayOverride(entry)) return;
      const item = {};
      const kind = String(entry.display_kind || '')
        .trim()
        .toLowerCase();
      if (kind && VALID_DISPLAY_KINDS.has(kind)) {
        item.display_kind = kind;
      }
      const order = parseSortOrder(entry.sort_order);
      if (order !== null && !Number.isNaN(order)) {
        item.sort_order = order;
      }
      const displayName = String(entry.display_name || '').trim();
      if (displayName) {
        item.display_name = displayName;
      }
      const featureProject = String(entry.feature_project || '').trim();
      if (featureProject) {
        item.feature_project = featureProject;
      }
      if (Object.keys(item).length > 0) {
        output[key] = item;
      }
    });
  return JSON.stringify(output, null, 2);
};

export const parseEnterprisePricingSectionOrder = (raw) => {
  if (!raw) return [];
  let parsed = raw;
  if (typeof raw === 'string') {
    const trimmed = raw.trim();
    if (!trimmed) return [];
    try {
      parsed = JSON.parse(trimmed);
    } catch {
      return [];
    }
  }
  if (!Array.isArray(parsed)) return [];
  const out = [];
  const seen = new Set();
  for (const item of parsed) {
    const kind = String(item || '')
      .trim()
      .toLowerCase();
    if (!kind || !VALID_DISPLAY_KINDS.has(kind) || seen.has(kind)) continue;
    seen.add(kind);
    out.push(kind);
  }
  return out;
};

export const resolveOrderedDisplayKinds = (customOrder = []) => {
  const normalized = parseEnterprisePricingSectionOrder(customOrder);
  const seen = new Set(normalized);
  const out = [...normalized];
  for (const kind of DEFAULT_ENTERPRISE_SECTION_ORDER) {
    if (!seen.has(kind)) {
      seen.add(kind);
      out.push(kind);
    }
  }
  return out;
};

export const buildEnterprisePricingSectionOrderValue = (order = []) => {
  const normalized = parseEnterprisePricingSectionOrder(order);
  if (normalized.length === 0) return '';
  const resolved = resolveOrderedDisplayKinds(normalized);
  const matchesDefault =
    resolved.length === DEFAULT_ENTERPRISE_SECTION_ORDER.length &&
    resolved.every((kind, index) => kind === DEFAULT_ENTERPRISE_SECTION_ORDER[index]);
  if (matchesDefault) return '';
  return JSON.stringify(resolved);
};
