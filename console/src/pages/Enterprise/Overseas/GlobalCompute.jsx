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
*/

import React, { useCallback, useContext, useEffect, useRef, useState } from 'react';
import { Check, Copy, RefreshCw } from 'lucide-react';
import FeedbackState from '../../../components/workspace/FeedbackState';
import { UserContext } from '../../../context/User';
import { API, formatCNY } from './runtime';
import { parseVideoResolution } from './model-parameters.mjs';
import '../../GlobalConsole/global-console.css';
import './enterprise-compute.css';

const POLL_INTERVAL_MS = 5000;
const SELF_HOSTED_MODEL_ID = 'minimax-h3-beeftv';
const SELF_HOSTED_SUFFIX = '-beeftv';
const SELF_HOSTED_DOCS_BASE = 'https://docs.beeftv.cn/docs/api/self-hosted-models';

const COPY = {
  title: '自部署模型',
  statusTitle: 'GPU 实况',
  brand: 'BeefTV 自建集群',
  refresh: '刷新状态',
  loading: '正在读取算力状态…',
  unconfiguredTitle: 'GPU 实况暂未接入',
  unconfiguredCopy: '当前环境未配置自建 GPU 集群状态源。',
  loadError: '暂无法连接算力集群状态，请稍后重试。',
  idle: '空闲',
  offline: '离线',
  noQueue: '0 排队',
  adminTitle: '管理员 · 今日运行',
};

const TASK_MODE_LABELS = {
  ref2va: '全能参考',
  fl2va: '首尾帧',
  i2v: '首帧图生',
  t2va: '文生音画',
  video_edit: '视频局部精修',
  upscale: '视频超分',
  image_upscale: '图片超分',
  video_depth: '深度动作捕捉',
  matting: '图片抠图',
  tts: '语音合成',
};

// Presentation order and labels for self-hosted cluster models.
// Prices and capability limits always come from /api/enterprise/prices.
const SELF_HOSTED_MODEL_META = {
  'minimax-h3-beeftv': {
    order: 0,
    tabLabel: 'MiniMax H3',
    name: 'BeefTV 自部署 MiniMax H3',
    priceHeading: '视频价格',
    specsHeading: '生成规格',
  },
  'flashvsr-plus-beeftv': {
    order: 1,
    tabLabel: 'FlashVSR+ 视频超分',
    name: 'FlashVSR+ 视频超分',
    priceHeading: '视频超分价格',
    specsHeading: '能力规格',
  },
  'video-depth-anything-small-beeftv': {
    order: 2,
    tabLabel: 'Video Depth Anything Small',
    name: 'Video Depth Anything Small',
    priceHeading: '深度捕捉价格',
    specsHeading: '能力规格',
  },
  'seedvr2-beeftv': {
    order: 3,
    tabLabel: 'SeedVR2 图片超分',
    name: 'SeedVR2 图片超分',
    priceHeading: '图片超分价格',
    specsHeading: '能力规格',
  },
  'birefnet-beeftv': {
    order: 4,
    tabLabel: 'BiRefNet 图片抠图',
    name: 'BiRefNet 图片抠图',
    priceHeading: '图片抠图价格',
    specsHeading: '能力规格',
  },
  'qwen3-tts-beeftv': {
    order: 5,
    tabLabel: 'Qwen3 TTS',
    name: 'Qwen3 TTS',
    priceHeading: '语音合成价格',
    specsHeading: '能力规格',
    characterBilled: true,
  },
};

const UNIT_SUFFIXES = {
  second: '/ 秒',
  image: '/ 张',
  minute: '/ 分钟',
  song: '/ 首',
  request: '/ 次',
};

function isValidPrice(value) {
  return (
    (typeof value === 'number' || (typeof value === 'string' && value.trim() !== '')) &&
    Number.isFinite(Number(value)) &&
    Number(value) >= 0
  );
}

async function copyModelIdText(text) {
  if (globalThis.navigator?.clipboard?.writeText) {
    try {
      await globalThis.navigator.clipboard.writeText(text);
      return true;
    } catch {
      // Fall through to execCommand copy.
    }
  }
  const doc = globalThis.document;
  if (!doc?.createElement || !doc?.body) return false;
  let textarea;
  try {
    textarea = doc.createElement('textarea');
    textarea.value = text;
    textarea.setAttribute('readonly', '');
    textarea.style.position = 'fixed';
    textarea.style.left = '-9999px';
    textarea.style.top = '-9999px';
    doc.body.appendChild(textarea);
    textarea.select();
    return doc.execCommand?.('copy') === true;
  } catch {
    return false;
  } finally {
    if (textarea?.parentNode) textarea.parentNode.removeChild(textarea);
  }
}

export function formatComputeTaskMode(mode) {
  const key = String(mode || '').trim().toLowerCase();
  return TASK_MODE_LABELS[key] || '集群任务';
}

export function formatComputeResolution(resolution) {
  const trimmed = String(resolution || '').trim();
  if (!trimmed) return '';
  if (trimmed.toLowerCase() === 'source') return '原画幅';
  const parsed = parseVideoResolution(trimmed);
  return parsed ? parsed.label : trimmed;
}

export function extractSelfHostedCatalog(catalog) {
  const rows = Array.isArray(catalog?.models) ? catalog.models : [];
  const capabilities = catalog?.capabilities && typeof catalog.capabilities === 'object'
    ? catalog.capabilities
    : {};

  const models = rows
    .filter((row) => String(row?.model_name || '').trim().toLowerCase().endsWith(SELF_HOSTED_SUFFIX))
    .map((row) => {
      const id = String(row.model_name || '').trim();
      const key = id.toLowerCase();
      const meta = SELF_HOSTED_MODEL_META[key] || {};
      const customName = typeof row.display_name === 'string' ? row.display_name.trim() : '';
      return {
        id,
        order: meta.order ?? 99,
        tabLabel: customName || meta.tabLabel || id,
        name: customName || meta.name || id,
        priceHeading: meta.priceHeading || '模型价格',
        specsHeading: meta.specsHeading || '能力规格',
        row,
        capability: capabilities[id] || capabilities[key] || null,
      };
    })
    .sort((a, b) => a.order - b.order || a.id.localeCompare(b.id));

  const primaryEntry = models.find((m) => m.id.toLowerCase() === SELF_HOSTED_MODEL_ID);
  return {
    price: primaryEntry?.row,
    capability: primaryEntry?.capability?.video_capabilities,
    models,
  };
}

export function formatSelfHostedPrice(row) {
  if (!row || typeof row !== 'object') return null;
  const tiers = Object.entries(row.per_second_cny || {})
    .filter(([, amount]) => isValidPrice(amount))
    .flatMap(([resolution, amount]) => {
      const parsed = parseVideoResolution(resolution);
      return parsed ? [{ ...parsed, amount: Number(amount) }] : [];
    })
    .sort((a, b) => a.rank - b.rank);
  if (tiers.length > 0) {
    return { kind: 'tiers', tiers, unit: '/ 秒' };
  }
  if (row.mode === 'per_request' && isValidPrice(row.per_request_cny)) {
    const unitKey = String(row.unit || '').trim().toLowerCase();
    return {
      kind: 'single',
      label: '单价',
      amount: Number(row.per_request_cny),
      unit: UNIT_SUFFIXES[unitKey] || '/ 次',
    };
  }
  if (row.mode !== 'per_request' && isValidPrice(row.input_cny)) {
    const key = String(row.model_name || '').trim().toLowerCase();
    const isChar = Boolean(SELF_HOSTED_MODEL_META[key]?.characterBilled);
    return {
      kind: 'single',
      label: '输入单价',
      amount: Number(row.input_cny),
      unit: isChar ? '/ 百万字符' : '/ 百万 Token',
    };
  }
  return null;
}

export function buildSelfHostedSpecRows(capability) {
  if (!capability || typeof capability !== 'object') return [];
  const videoCap = capability.video_capabilities || (capability.resolutions || capability.duration || capability.references ? capability : null);
  const upscaleCap = capability.media_capabilities?.upscale;
  const videoMediaCap = capability.media_capabilities?.video;
  const audioMediaCap = capability.media_capabilities?.audio;
  const imageCap = capability.image_capabilities;

  if (videoCap && typeof videoCap === 'object') {
    const resolutions = (videoCap.resolutions || []).map(parseVideoResolution).filter(Boolean);
    const highestResolution = resolutions.sort((a, b) => b.rank - a.rank)[0]?.label;
    const duration = videoCap.duration;
    const maxDuration = Math.max(0, ...[duration?.max, ...(duration?.values || [])].filter(Number.isFinite));
    const referenceParts = [
      [videoCap.references?.maxImages, '张图'],
      [videoCap.references?.maxVideos, '段视频'],
      [videoCap.references?.maxAudios, '段音频'],
    ].filter(([count]) => Number.isInteger(count) && count > 0)
      .map(([count, unit]) => `${count} ${unit}`);
    return [
      ['最长生成时长', maxDuration > 0 ? `${maxDuration} 秒` : ''],
      ['最高分辨率', highestResolution],
      ['全能参考', referenceParts.length > 0 ? `最多 ${referenceParts.join(' / ')}` : ''],
    ].filter(([, value]) => value);
  }

  if (upscaleCap && typeof upscaleCap === 'object') {
    const rows = [];
    const factor = upscaleCap.controls?.upscale_factor;
    if (Number.isFinite(factor?.min) && Number.isFinite(factor?.max)) {
      rows.push(['放大倍率', `${factor.min}–${factor.max}×`]);
    }
    const refKinds = Array.isArray(upscaleCap.reference_kinds) ? upscaleCap.reference_kinds : [];
    if (refKinds.includes('video')) rows.push(['输入类型', '单段视频']);
    else if (refKinds.includes('image')) rows.push(['输入类型', '单张图片']);
    const formats = Array.isArray(upscaleCap.output_formats)
      ? upscaleCap.output_formats.map((f) => String(f || '').trim().toUpperCase()).filter(Boolean)
      : [];
    if (formats.length > 0) {
      rows.push([
        '输出格式',
        upscaleCap.controls?.H264_output && formats.length === 1 && formats[0] === 'MP4'
          ? 'H.264 MP4'
          : formats.join(' / '),
      ]);
    }
    return rows;
  }

  if (videoMediaCap && typeof videoMediaCap === 'object') {
    const rows = [];
    const ops = Array.isArray(videoMediaCap.operations) ? videoMediaCap.operations : [];
    if (ops.includes('depth_capture')) rows.push(['处理类型', '灰度深度参考']);
    const refKinds = Array.isArray(videoMediaCap.reference_kinds) ? videoMediaCap.reference_kinds : [];
    if (refKinds.includes('video')) rows.push(['输入类型', '单段视频']);
    const formats = Array.isArray(videoMediaCap.output_formats)
      ? videoMediaCap.output_formats.map((f) => String(f || '').trim().toUpperCase()).filter(Boolean)
      : [];
    if (formats.length > 0) rows.push(['输出格式', formats.join(' / ')]);
    return rows;
  }

  if (imageCap && typeof imageCap === 'object') {
    const rows = [];
    if (Number(imageCap.references?.maxImages) === 1) rows.push(['输入限制', '单图输入']);
    if (imageCap.size?.parameter === 'none') rows.push(['输出尺寸', '原图尺寸']);
    if (imageCap.transparentBackground?.supported) rows.push(['输出格式', '透明底 RGBA PNG']);
    return rows;
  }

  if (audioMediaCap && typeof audioMediaCap === 'object') {
    const rows = [];
    const voiceEnum = Array.isArray(audioMediaCap.controls?.voice?.enum)
      ? audioMediaCap.controls.voice.enum.map((v) => String(v || '').trim().toLowerCase()).filter(Boolean)
      : [];
    const presetCount = voiceEnum.filter((v) => v !== 'auto').length;
    const supportsClone =
      voiceEnum.includes('auto') &&
      Array.isArray(audioMediaCap.reference_kinds) &&
      audioMediaCap.reference_kinds.includes('audio');
    const autoLabel = String(audioMediaCap.controls?.voice?.labels?.auto || '');
    const cloneLabel = /3\s*秒|三秒/.test(autoLabel) ? '3 秒克隆' : '音色克隆';
    if (presetCount > 0 && supportsClone) {
      rows.push(['音色支持', `${presetCount} 种音色 + ${cloneLabel}`]);
    } else if (presetCount > 0) {
      rows.push(['音色支持', `${presetCount} 种音色`]);
    } else if (supportsClone) {
      rows.push(['音色支持', cloneLabel]);
    }
    const maxChars = Number(audioMediaCap.prompt_max_chars);
    if (Number.isFinite(maxChars) && maxChars > 0) {
      rows.push(['单次字数', `≤ ${maxChars.toLocaleString('zh-CN')} 字`]);
    }
    const formats = Array.isArray(audioMediaCap.output_formats)
      ? audioMediaCap.output_formats.map((f) => String(f || '').trim().toUpperCase()).filter(Boolean)
      : [];
    if (formats.length > 0) rows.push(['输出格式', formats.join(' / ')]);
    return rows;
  }

  return [];
}

function CopyableModelId({ modelId }) {
  const [copied, setCopied] = useState(false);
  const timerRef = useRef(null);

  useEffect(() => () => {
    if (timerRef.current) clearTimeout(timerRef.current);
  }, []);

  const handleCopy = async () => {
    if (!modelId) return;
    const ok = await copyModelIdText(modelId);
    if (!ok) return;
    setCopied(true);
    if (timerRef.current) clearTimeout(timerRef.current);
    timerRef.current = setTimeout(() => setCopied(false), 1600);
  };

  return (
    <button
      type='button'
      className={`compute-model-id-btn${copied ? ' is-copied' : ''}`}
      onClick={handleCopy}
      aria-label={copied ? `已复制模型 ID ${modelId}` : `复制模型 ID ${modelId}`}
      title={copied ? '已复制精确模型 ID' : `点击复制精确模型 ID：${modelId}`}
    >
      <code>{modelId}</code>
      {copied ? (
        <Check size={12} strokeWidth={2} aria-hidden='true' />
      ) : (
        <Copy size={12} strokeWidth={1.75} aria-hidden='true' />
      )}
    </button>
  );
}

export function formatComputeEta(seconds) {
  const total = Math.max(0, Math.round(Number(seconds) || 0));
  if (total <= 0) return '';
  if (total < 60) return `${total}s`;
  const mins = Math.floor(total / 60);
  const secs = total % 60;
  return secs > 0 ? `${mins} 分 ${secs} 秒` : `${mins} 分`;
}

export function formatComputeUpdatedTime(unixSeconds) {
  const ts = Number(unixSeconds || 0);
  if (!ts) return '';
  const date = new Date(ts > 1e12 ? ts : ts * 1000);
  if (Number.isNaN(date.getTime())) return '';
  return date.toLocaleTimeString('zh-CN', {
    hour12: false,
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
  });
}

function clusterStateLabel(cluster, queue) {
  const status = String(cluster?.status || 'idle');
  const active = queue?.active_jobs;
  const running = Number.isInteger(active) && active >= 0 ? ` · 并发 ${active} 个任务` : '';
  switch (status) {
    case 'offline':
      return COPY.offline;
    case 'queuing':
      return `排队中${running}`;
    case 'saturated':
      return `满载${running}`;
    case 'running':
      return `运行中${running}`;
    case 'idle':
      return COPY.idle;
    default:
      return '状态未知';
  }
}

function formatQueueSummary(queue) {
  const depth = Math.max(0, Number(queue?.depth || 0));
  if (depth === 0) return COPY.noQueue;
  const eta = formatComputeEta(queue?.eta_seconds);
  return eta ? `${depth} 排队 · 约 ${eta}` : `${depth} 排队`;
}

function formatMoneyCNY(value) {
  const num = Number(value);
  if (!Number.isFinite(num)) return '¥0.00';
  return `¥${num.toFixed(2)}`;
}

function ComputeModelSummary({ catalog, initialModelId = SELF_HOSTED_MODEL_ID }) {
  const [selectedId, setSelectedId] = useState(initialModelId);

  const catalogModels = Array.isArray(catalog?.models) && catalog.models.length > 0
    ? catalog.models
    : [
        {
          id: SELF_HOSTED_MODEL_ID,
          tabLabel: SELF_HOSTED_MODEL_META[SELF_HOSTED_MODEL_ID].tabLabel,
          name:
            (typeof catalog?.price?.display_name === 'string' && catalog.price.display_name.trim()) ||
            SELF_HOSTED_MODEL_META[SELF_HOSTED_MODEL_ID].name,
          priceHeading: SELF_HOSTED_MODEL_META[SELF_HOSTED_MODEL_ID].priceHeading,
          specsHeading: SELF_HOSTED_MODEL_META[SELF_HOSTED_MODEL_ID].specsHeading,
          row: catalog?.price,
          capability: catalog?.capability,
        },
      ];

  const activeModel =
    catalogModels.find((m) => m.id === selectedId) || catalogModels[0];
  const hasMultiple = Array.isArray(catalog?.models) && catalog.models.length > 1;
  const formattedPrice = formatSelfHostedPrice(activeModel?.row);
  const specs = buildSelfHostedSpecRows(activeModel?.capability);
  const emptyPriceText = activeModel?.id === SELF_HOSTED_MODEL_ID ? '暂无可用秒价' : '暂无可用报价';

  return (
    <section className='compute-panel compute-model-panel' aria-labelledby='compute-model-title'>
      {!catalog?.error && hasMultiple ? (
        <div className='compute-model-switcher' role='tablist' aria-label='切换自部署模型'>
          {catalogModels.map((item) => {
            const isSelected = item.id === activeModel.id;
            return (
              <button
                key={item.id}
                type='button'
                role='tab'
                aria-selected={isSelected}
                className={`compute-model-tab${isSelected ? ' is-active' : ''}`}
                onClick={() => setSelectedId(item.id)}
              >
                {item.tabLabel}
              </button>
            );
          })}
        </div>
      ) : null}

      <div role={hasMultiple ? 'tabpanel' : undefined}>
        <header className='compute-model-head'>
          <div className='compute-model-head-copy'>
            <h2 id='compute-model-title'>{activeModel.name}</h2>
            <CopyableModelId key={activeModel.id} modelId={activeModel.id} />
          </div>
          <div className='compute-model-head-meta'>
            {hasMultiple ? (
              <span className='compute-model-shared-note'>共用下方 GPU 集群</span>
            ) : null}
            <a
              className='compute-model-docs-link'
              href={`${SELF_HOSTED_DOCS_BASE}?model=${encodeURIComponent(activeModel.id)}#model-explorer`}
              target='_blank'
              rel='noopener noreferrer'
            >
              API 接入文档
            </a>
          </div>
        </header>

        {catalog === null ? (
          <p className='compute-model-status' role='status'>正在读取模型信息…</p>
        ) : catalog?.error ? (
          <p className='compute-model-status' role='alert'>模型价格与规格读取失败，请点击右上角刷新重试。</p>
        ) : (
          <div className='compute-model-grid'>
            <div>
              <h3>{activeModel.priceHeading}</h3>
              {formattedPrice?.kind === 'tiers' ? (
                <dl className='compute-model-prices'>
                  {formattedPrice.tiers.map(({ label, amount }) => (
                    <div key={label}>
                      <dt>{label}</dt>
                      <dd>{formatCNY(amount)} <span>{formattedPrice.unit}</span></dd>
                    </div>
                  ))}
                </dl>
              ) : formattedPrice?.kind === 'single' ? (
                <dl className='compute-model-prices'>
                  <div>
                    <dt>{formattedPrice.label}</dt>
                    <dd>{formatCNY(formattedPrice.amount)} <span>{formattedPrice.unit}</span></dd>
                  </div>
                </dl>
              ) : (
                <p className='compute-model-status'>{emptyPriceText}</p>
              )}
            </div>
            <div>
              <h3>{activeModel.specsHeading}</h3>
              {specs.length ? (
                <dl className='compute-model-specs'>
                  {specs.map(([label, value]) => (
                    <div key={label}><dt>{label}</dt><dd>{value}</dd></div>
                  ))}
                </dl>
              ) : <p className='compute-model-status'>暂无可用规格</p>}
            </div>
          </div>
        )}
      </div>
    </section>
  );
}

export const GlobalComputeView = ({
  data = null,
  modelCatalog = null,
  initialModelId = SELF_HOSTED_MODEL_ID,
  loading = false,
  refreshing = false,
  error = '',
  stale = false,
  onRefresh,
}) => {
  const cluster = data?.cluster || null;
  const queue = data?.queue || null;
  const gpus = Array.isArray(data?.gpus) ? data.gpus : [];
  const admin = data?.admin || null;
  const status = String(cluster?.status || 'idle');
  const updatedText = formatComputeUpdatedTime(data?.updated_at);
  const isConfigured = data?.configured !== false;
  const hasSnapshot = Boolean(data && isConfigured && cluster);

  return (
    <main className='global-console-page global-compute-page'>
      <div className='global-console-shell global-console-shell--compact'>
        <section className='global-workspace' aria-labelledby='compute-title'>
          <header className='global-workspace-header'>
            <div className='global-workspace-title'>
              <h1 id='compute-title'>{COPY.title}</h1>
            </div>
            <div className='global-workspace-actions'>
              {hasSnapshot && updatedText ? (
                <span
                  className={`compute-updated-at${stale ? ' is-stale' : ''}`}
                  role={stale ? 'status' : undefined}
                >
                  {stale ? `刷新失败 · 上次 ${updatedText}` : `更新于 ${updatedText}`}
                </span>
              ) : null}
              <button
                className='global-button global-refresh-button'
                type='button'
                aria-label={COPY.refresh}
                title={COPY.refresh}
                onClick={onRefresh}
                disabled={loading || refreshing}
              >
                <RefreshCw
                  aria-hidden='true'
                  className={loading || refreshing ? 'global-refresh-icon--spinning' : ''}
                />
                <span>{loading || refreshing ? '正在刷新…' : '刷新'}</span>
              </button>
            </div>
          </header>

          <div className='global-workspace-content'>
            <ComputeModelSummary catalog={modelCatalog} initialModelId={initialModelId} />
            {loading && !hasSnapshot ? (
              <section className='global-data-surface'>
                <FeedbackState kind='loading' title={COPY.loading} />
              </section>
            ) : error && !hasSnapshot ? (
              <section className='global-data-surface'>
                <FeedbackState
                  kind='error'
                  title={error || COPY.loadError}
                  onRetry={onRefresh}
                />
              </section>
            ) : data && !isConfigured ? (
              <section className='global-data-surface'>
                <FeedbackState title={COPY.unconfiguredTitle}>
                  {COPY.unconfiguredCopy}
                </FeedbackState>
              </section>
            ) : hasSnapshot ? (
              <>
                <section
                  className='compute-panel'
                  aria-label={`${COPY.brand} ${cluster.name || 'MiniMax H3'}`}
                >
                  <div className='compute-panel-head'>
                    <div className='compute-cluster-id'>
                      <span
                        className={`compute-dot is-${status}`}
                        aria-hidden='true'
                      />
                      <h2 className='compute-cluster-brand'>{COPY.statusTitle}</h2>
                      <span className='compute-sep compute-state-sep' aria-hidden='true'>·</span>
                      <span className={`compute-state-label is-${status}`}>
                        {clusterStateLabel(cluster, queue)}
                      </span>
                    </div>

                    <div className='compute-cluster-meta'>
                      {cluster.gpu_model ? (
                        <>
                          <span>{cluster.gpu_count > 0 ? `${cluster.gpu_count} 张 ` : ''}{cluster.gpu_model}</span>
                          <span className='compute-sep compute-meta-sep' aria-hidden='true'>·</span>
                        </>
                      ) : null}
                      <span
                        className={`compute-queue-text${Number(queue?.depth || 0) > 0 ? ' is-queuing' : ''}`}
                      >
                        {formatQueueSummary(queue)}
                      </span>
                    </div>
                  </div>

                  {gpus.length > 0 ? (
                    <div className='compute-gpu-list'>
                      {gpus.map((gpu, idx) => {
                        const healthy = gpu.healthy !== false;
                        const running = healthy && Boolean(gpu.running);
                        const cellState = !healthy
                          ? 'offline'
                          : running
                            ? 'running'
                            : 'idle';
                        const progress = running
                          ? Math.max(0, Math.min(100, Number(gpu.progress_pct || 0)))
                          : 0;
                        const etaText = running ? formatComputeEta(gpu.eta_seconds) : '';
                        const specParts = [];
                        const formattedRes = formatComputeResolution(gpu.resolution);
                        if (formattedRes) specParts.push(formattedRes);
                        if (Number(gpu.duration_s) > 0) specParts.push(`${gpu.duration_s}s`);

                        return (
                          <article
                            key={gpu.slot_label || `gpu-${idx}`}
                            className='compute-gpu-row-item'
                            data-state={cellState}
                          >
                            <div className='compute-gpu-identity'>
                              <span
                                className={`compute-slot-dot is-${cellState}`}
                                aria-hidden='true'
                              />
                              <span className='compute-gpu-id'>
                                {gpu.slot_label || `GPU ${String(idx + 1).padStart(2, '0')}`}
                              </span>
                              {!healthy ? (
                                <span className='compute-gpu-offline'>{COPY.offline}</span>
                              ) : running ? (
                                <>
                                  <span className='compute-gpu-task'>
                                    {formatComputeTaskMode(gpu.task_mode)}
                                  </span>
                                  {specParts.length > 0 ? (
                                    <span className='compute-gpu-spec'>
                                      {specParts.join(' · ')}
                                    </span>
                                  ) : null}
                                </>
                              ) : (
                                <span className='compute-gpu-idle'>{COPY.idle}</span>
                              )}
                            </div>

                            <div className='compute-gpu-bar-wrap'>
                              <div
                                className='compute-gpu-track'
                                role='progressbar'
                                aria-label={`${gpu.slot_label || `GPU ${idx + 1}`} 进度`}
                                aria-valuenow={progress}
                                aria-valuemin={0}
                                aria-valuemax={100}
                              >
                                <div
                                  className='compute-gpu-fill'
                                  style={{ width: `${progress}%` }}
                                />
                              </div>
                            </div>

                            <div className='compute-gpu-progress-meta'>
                              {running ? (
                                <>
                                  <span>{progress}%</span>
                                  {etaText ? (
                                    <span className='compute-gpu-eta'>剩 {etaText}</span>
                                  ) : null}
                                </>
                              ) : (
                                <span className='compute-gpu-eta'>—</span>
                              )}
                            </div>
                          </article>
                        );
                      })}
                    </div>
                  ) : (
                    <FeedbackState title='暂无在线算力卡' />
                  )}
                </section>

                {admin ? (
                  <section
                    className='compute-admin-panel'
                    aria-label={COPY.adminTitle}
                  >
                    <header className='compute-admin-head'>
                      <h2>{COPY.adminTitle}</h2>
                      <div className='compute-admin-meta'>
                        {admin.today?.date ? <span>{admin.today.date}</span> : null}
                        {Number(admin.rejected_429 || 0) > 0 ? (
                          <span>429 限流 {admin.rejected_429} 次</span>
                        ) : null}
                        {Number(admin.low_rejected_429 || 0) > 0 ? (
                          <span>低优限流 {admin.low_rejected_429} 次</span>
                        ) : null}
                      </div>
                    </header>
                    <dl className='compute-admin-grid'>
                      <div className='compute-admin-metric'>
                        <dt>今日完成</dt>
                        <dd>{Number(admin.today?.succeeded || 0)} 条</dd>
                        <small>
                          {Number(admin.today?.seconds || 0)}s
                          {Number(admin.today?.failed || 0) > 0
                            ? ` · ${admin.today.failed} 失败`
                            : ''}
                        </small>
                      </div>
                      <div className='compute-admin-metric'>
                        <dt>今日估算营收</dt>
                        <dd>{formatMoneyCNY(admin.today?.est_revenue_cny)}</dd>
                        <small>
                          {Number(admin.today?.est_cost_cny || 0) > 0
                            ? `日卡费 ${formatMoneyCNY(admin.today.est_cost_cny)}`
                            : '未配置日卡费'}
                        </small>
                      </div>
                      <div className='compute-admin-metric'>
                        <dt>今日卡利用率</dt>
                        <dd>{Number(admin.today?.gpu_utilization_pct || 0).toFixed(1)}%</dd>
                        <small>
                          昨日 {Number(admin.yesterday?.succeeded || 0)} 条 ·{' '}
                          {formatMoneyCNY(admin.yesterday?.est_revenue_cny)}
                        </small>
                      </div>
                      <div className='compute-admin-metric'>
                        <dt>宿主机内存</dt>
                        <dd>
                          {admin.host_ram_used_gb != null && admin.host_ram_total_gb != null
                            ? `${Number(admin.host_ram_used_gb).toFixed(0)} / ${Number(admin.host_ram_total_gb).toFixed(0)} GB`
                            : '—'}
                        </dd>
                      </div>
                    </dl>
                    {(() => {
                      const todayPools = Array.isArray(admin.today?.pools) ? admin.today.pools : [];
                      const yestPools = Array.isArray(admin.yesterday?.pools) ? admin.yesterday.pools : [];
                      if (todayPools.length === 0 && yestPools.length === 0) return null;
                      const byPool = new Map();
                      todayPools.forEach((item) => {
                        if (item?.pool) byPool.set(item.pool, { pool: item.pool, today: item, yesterday: null });
                      });
                      yestPools.forEach((item) => {
                        if (!item?.pool) return;
                        const prev = byPool.get(item.pool) || { pool: item.pool, today: null, yesterday: null };
                        prev.yesterday = item;
                        byPool.set(item.pool, prev);
                      });
                      const rows = Array.from(byPool.values());
                      return (
                        <div className='compute-admin-pools-wrap'>
                          <table className='compute-admin-pools'>
                            <thead>
                              <tr>
                                <th scope='col'>卡池</th>
                                <th scope='col' className='is-num'>今日完成</th>
                                <th scope='col' className='is-num'>今日营收</th>
                                <th scope='col' className='is-num'>今日利用率</th>
                                <th scope='col' className='is-num'>昨日</th>
                              </tr>
                            </thead>
                            <tbody>
                              {rows.map(({ pool, today, yesterday }) => {
                                const label = today?.label || yesterday?.label || pool;
                                const gpuCount = Number(today?.gpu_count || yesterday?.gpu_count || 0);
                                const succeeded = Number(today?.succeeded || 0);
                                const failed = Number(today?.failed || 0);
                                const cost = Number(today?.est_cost_cny || 0);
                                return (
                                  <tr key={pool}>
                                    <td>
                                      <span className='compute-pool-name'>{label}</span>
                                      {gpuCount > 0 ? (
                                        <span className='compute-pool-count'>{gpuCount}卡</span>
                                      ) : null}
                                    </td>
                                    <td className='is-num'>
                                      {succeeded} 条
                                      {failed > 0 ? <small className='compute-pool-sub'>{failed} 失败</small> : null}
                                    </td>
                                    <td className='is-num'>
                                      {formatMoneyCNY(today?.est_revenue_cny)}
                                      <small className='compute-pool-sub'>成本 {formatMoneyCNY(cost)}</small>
                                    </td>
                                    <td className='is-num'>
                                      {Number(today?.gpu_utilization_pct || 0).toFixed(1)}%
                                    </td>
                                    <td className='is-num'>
                                      {yesterday
                                        ? `${Number(yesterday?.succeeded || 0)} 条 · ${formatMoneyCNY(yesterday?.est_revenue_cny)}`
                                        : '—'}
                                    </td>
                                  </tr>
                                );
                              })}
                            </tbody>
                          </table>
                        </div>
                      );
                    })()}
                  </section>
                ) : null}
              </>
            ) : (
              <section className='global-data-surface'>
                <FeedbackState kind='error' title={COPY.loadError} onRetry={onRefresh} />
              </section>
            )}
          </div>
        </section>
      </div>
    </main>
  );
};

const GlobalCompute = () => {
  const [userState] = useContext(UserContext);
  const sessionRole = userState?.user?.role;
  const hasAdminRole = typeof sessionRole === 'number' && sessionRole >= 10;
  const endpoint = hasAdminRole ? '/api/compute/h3/internal' : '/api/compute/h3';

  const [data, setData] = useState(null);
  const [modelCatalog, setModelCatalog] = useState(null);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [error, setError] = useState('');
  const [stale, setStale] = useState(false);
  const reqSeq = useRef(0);
  const dataRef = useRef(null);

  const fetchStatus = useCallback(
    async ({ manual = false, silent = false } = {}) => {
      const seq = ++reqSeq.current;
      if (manual) {
        setRefreshing(true);
      } else if (!silent && !dataRef.current) {
        setLoading(true);
      }

      try {
        const res = await API.get(endpoint);
        if (seq !== reqSeq.current) return;
        const payload = res?.data;
        if (payload?.success === true && payload.data && typeof payload.data === 'object') {
          dataRef.current = payload.data;
          setData(payload.data);
          setError('');
          setStale(false);
        } else {
          const msg = payload?.message || COPY.loadError;
          if (dataRef.current) {
            setStale(true);
          } else {
            setError(msg);
          }
        }
      } catch (err) {
        if (seq !== reqSeq.current) return;
        const msg = err?.message || err?.response?.data?.message || COPY.loadError;
        if (dataRef.current) {
          setStale(true);
        } else {
          setError(msg);
        }
      } finally {
        if (seq === reqSeq.current) {
          setLoading(false);
          setRefreshing(false);
        }
      }
    },
    [endpoint],
  );

  const catalogSeq = useRef(0);

  const fetchModelCatalog = useCallback(async ({ forceRefresh = false } = {}) => {
    const seq = ++catalogSeq.current;
    try {
      const { data: catalog } = await API.get('/api/enterprise/prices', {
        skipErrorHandler: true,
        ...(forceRefresh ? { forceRefresh: true } : {}),
      });
      if (seq !== catalogSeq.current) return;
      setModelCatalog(extractSelfHostedCatalog(catalog));
    } catch {
      if (seq === catalogSeq.current) {
        setModelCatalog(prev => (prev && !prev.error ? prev : { error: true }));
      }
    }
  }, []);

  useEffect(() => {
    fetchModelCatalog();
    return () => { catalogSeq.current += 1; };
  }, [fetchModelCatalog]);

  useEffect(() => {
    dataRef.current = null;
    setData(null);
    setError('');
    setStale(false);
    fetchStatus();

    const timer = window.setInterval(() => {
      if (document.visibilityState === 'visible') {
        fetchStatus({ silent: true });
      }
    }, POLL_INTERVAL_MS);

    const onVisibility = () => {
      if (document.visibilityState === 'visible') {
        fetchStatus({ silent: true });
      }
    };
    document.addEventListener('visibilitychange', onVisibility);

    return () => {
      reqSeq.current += 1;
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', onVisibility);
    };
  }, [fetchStatus]);

  return (
    <GlobalComputeView
      data={data}
      modelCatalog={modelCatalog}
      loading={loading}
      refreshing={refreshing}
      error={error}
      stale={stale}
      onRefresh={() => {
        fetchStatus({ manual: true });
        fetchModelCatalog({ forceRefresh: true });
      }}
    />
  );
};

export default GlobalCompute;
