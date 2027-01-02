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

import React from 'react';
import { describe, expect, test } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';
import {
  GlobalComputeView,
  extractSelfHostedCatalog,
  formatComputeEta,
  formatComputeResolution,
  formatComputeTaskMode,
} from './GlobalCompute';

const samplePublicData = {
  configured: true,
  available: true,
  cluster: {
    name: 'MiniMax H3',
    model: 'MiniMax-H3',
    gpu_model: 'RTX PRO 5000 72GB',
    gpu_count: 4,
    healthy_gpu_count: 4,
    topology: 'hybrid',
    status: 'running',
  },
  queue: {
    depth: 0,
    max_depth: 20,
    active_jobs: 2,
    eta_seconds: 0,
  },
  gpus: [
    {
      index: 0,
      slot_label: 'GPU 01',
      healthy: true,
      running: true,
      task_mode: 'ref2va',
      resolution: '768p',
      duration_s: 5,
      progress_pct: 72,
      eta_seconds: 21,
    },
    {
      index: 1,
      slot_label: 'GPU 02',
      healthy: true,
      running: true,
      task_mode: 'fl2va',
      resolution: '768p',
      duration_s: 5,
      progress_pct: 41,
      eta_seconds: 38,
    },
    {
      index: 2,
      slot_label: 'GPU 03',
      healthy: true,
      running: false,
      task_mode: '',
      resolution: '',
      duration_s: 0,
      progress_pct: 0,
      eta_seconds: 0,
    },
    {
      index: 3,
      slot_label: 'GPU 04',
      healthy: true,
      running: false,
      task_mode: '',
      resolution: '',
      duration_s: 0,
      progress_pct: 0,
      eta_seconds: 0,
    },
  ],
  updated_at: 1795823400,
};

describe('GlobalComputeView', () => {
  test('formats craft labels, utility task modes, resolution, and ETA cleanly', () => {
    expect(formatComputeTaskMode('ref2va')).toBe('全能参考');
    expect(formatComputeTaskMode('fl2va')).toBe('首尾帧');
    expect(formatComputeTaskMode('i2v')).toBe('首帧图生');
    expect(formatComputeTaskMode('t2va')).toBe('文生音画');
    expect(formatComputeTaskMode('upscale')).toBe('视频超分');
    expect(formatComputeTaskMode('image_upscale')).toBe('图片超分');
    expect(formatComputeTaskMode('video_depth')).toBe('深度动作捕捉');
    expect(formatComputeTaskMode('video_edit')).toBe('视频局部精修');
    expect(formatComputeTaskMode('matting')).toBe('图片抠图');
    expect(formatComputeTaskMode('tts')).toBe('语音合成');
    expect(formatComputeTaskMode('')).toBe('集群任务');
    expect(formatComputeResolution('source')).toBe('原画幅');
    expect(formatComputeResolution('2k')).toBe('2K');
    expect(formatComputeResolution('768p')).toBe('768p');
    expect(formatComputeResolution('')).toBe('');
    expect(formatComputeEta(21)).toBe('21s');
    expect(formatComputeEta(60)).toBe('1 分');
    expect(formatComputeEta(95)).toBe('1 分 35 秒');
  });

  test('renders BeefTV self-hosted GPU slots without filler copy or internal admin totals', () => {
    const html = renderToStaticMarkup(
      <GlobalComputeView data={samplePublicData} />,
    );
    expect(html).toContain('GPU 实况');
    expect(html).toContain('BeefTV 自建集群');
    expect(html).toContain('MiniMax H3');
    expect(html).toContain('RTX PRO 5000 72GB');
    expect(html).toContain('0 排队');
    expect(html).toContain('运行中 · 并发 2 个任务');
    expect(html).toContain('4 张 RTX PRO 5000 72GB');
    expect(html).toContain('GPU 01');
    expect(html).toContain('全能参考');
    expect(html).toContain('768p · 5s');
    expect(html).toContain('72%');
    expect(html).toContain('剩 21s');
    expect(html).toContain('GPU 02');
    expect(html).toContain('首尾帧');
    expect(html).toContain('GPU 03');
    expect(html).toContain('空闲');

    // Explicitly banned filler phrases and internal operator metrics must never appear.
    for (const banned of [
      '随时接管',
      '均已预热',
      '已就绪',
      '冷启动',
      '管理员',
      '今日估算营收',
      '宿主机内存',
    ]) {
      expect(html).not.toContain(banned);
    }
  });

  test('uses catalog rates and model limits independently of the GPU snapshot', () => {
    const modelCatalog = {
      price: { per_second_cny: { '1080p': 0.3, '480p': 0.05, '768p': 0.08 } },
      capability: {
        resolutions: ['768p', '480p', '1080p'],
        duration: { min: 5, max: 15 },
        references: { maxImages: 9, maxVideos: 3, maxAudios: 3 },
      },
    };
    const html = renderToStaticMarkup(<GlobalComputeView modelCatalog={modelCatalog} />);
    expect(html).toContain('minimax-h3-beeftv');
    expect(html.indexOf('¥0.05')).toBeLessThan(html.indexOf('¥0.08'));
    expect(html.indexOf('¥0.08')).toBeLessThan(html.indexOf('¥0.3'));
    expect(html).toContain('最高分辨率</dt><dd>1080p');
    expect(html).toContain('最长生成时长</dt><dd>15 秒');
    expect(html).toContain('最多 9 张图 / 3 段视频 / 3 段音频');

    const empty = renderToStaticMarkup(<GlobalComputeView data={samplePublicData} modelCatalog={{}} />);
    expect(empty).toContain('暂无可用秒价');
    expect(empty).toContain('暂无可用规格');
    expect(empty).toContain('72%');

    const failedCatalog = renderToStaticMarkup(<GlobalComputeView data={samplePublicData} modelCatalog={{ error: true }} />);
    expect(failedCatalog).toContain('模型价格与规格读取失败');
    expect(failedCatalog).not.toContain('暂无可用秒价');
    expect(failedCatalog).toContain('72%');
  });

  test('renders admin daily summary only when admin payload is provided', () => {
    const html = renderToStaticMarkup(
      <GlobalComputeView
        data={{
          ...samplePublicData,
          admin: {
            today: {
              date: '2026-11-28',
              jobs: 19,
              succeeded: 18,
              failed: 1,
              seconds: 126,
              est_revenue_cny: 10.08,
              est_cost_cny: 100.0,
              gpu_utilization_pct: 7.4,
            },
            yesterday: {
              date: '2026-11-27',
              jobs: 22,
              succeeded: 21,
              failed: 1,
              seconds: 140,
              est_revenue_cny: 11.2,
              est_cost_cny: 100.0,
              gpu_utilization_pct: 8.9,
            },
            host_ram_used_gb: 108.4,
            host_ram_total_gb: 192.0,
            rejected_429: 2,
          },
        }}
      />,
    );
    expect(html).toContain('管理员 · 今日运行');
    expect(html).toContain('18 条');
    expect(html).toContain('¥10.08');
    expect(html).toContain('¥100.00');
    expect(html).toContain('7.4%');
    expect(html).toContain('108 / 192 GB');
    expect(html).toContain('429 限流 2 次');
    expect(html).not.toContain('compute-admin-pools');

    const htmlWithPools = renderToStaticMarkup(
      <GlobalComputeView
        data={{
          ...samplePublicData,
          admin: {
            today: {
              date: '2026-12-23',
              jobs: 19,
              succeeded: 18,
              failed: 1,
              seconds: 126,
              est_revenue_cny: 10.08,
              est_cost_cny: 193.19,
              gpu_utilization_pct: 7.4,
              pools: [
                {
                  pool: 'pro5000',
                  label: 'Pro 5000',
                  gpu_count: 2,
                  succeeded: 11,
                  failed: 1,
                  est_revenue_cny: 6.88,
                  est_cost_cny: 193.19,
                  gpu_utilization_pct: 9.2,
                },
                {
                  pool: 'b70',
                  label: 'B70',
                  gpu_count: 2,
                  succeeded: 7,
                  failed: 0,
                  est_revenue_cny: 3.2,
                  est_cost_cny: 0,
                  gpu_utilization_pct: 5.6,
                },
              ],
            },
            yesterday: {
              date: '2026-12-22',
              jobs: 22,
              succeeded: 21,
              failed: 1,
              seconds: 140,
              est_revenue_cny: 11.2,
              est_cost_cny: 193.19,
              gpu_utilization_pct: 8.9,
              pools: [
                {
                  pool: 'pro5000',
                  label: 'Pro 5000',
                  gpu_count: 2,
                  succeeded: 16,
                  failed: 1,
                  est_revenue_cny: 8.0,
                  est_cost_cny: 193.19,
                  gpu_utilization_pct: 12.1,
                },
                {
                  pool: 'b70',
                  label: 'B70',
                  gpu_count: 2,
                  succeeded: 5,
                  failed: 0,
                  est_revenue_cny: 3.2,
                  est_cost_cny: 0,
                  gpu_utilization_pct: 3.5,
                },
              ],
            },
            host_ram_used_gb: 108.4,
            host_ram_total_gb: 192.0,
            rejected_429: 2,
            low_rejected_429: 3,
          },
        }}
      />,
    );
    expect(htmlWithPools).toContain('Pro 5000');
    expect(htmlWithPools).toContain('B70');
    expect(htmlWithPools).toContain('11 条');
    expect(htmlWithPools).toContain('7 条');
    expect(htmlWithPools).toContain('低优限流 3 次');
    expect(htmlWithPools).toContain('成本 ¥193.19');

    const pubHtml = renderToStaticMarkup(<GlobalComputeView data={samplePublicData} />);
    expect(pubHtml).not.toContain('Pro 5000');
    expect(pubHtml).not.toContain('B70');
    expect(pubHtml).not.toContain('compute-admin-pools');
  });

  test('renders unconfigured and error states cleanly without faking idle', () => {
    const unconfiguredHtml = renderToStaticMarkup(
      <GlobalComputeView data={{ configured: false, available: false }} />,
    );
    expect(unconfiguredHtml).toContain('GPU 实况暂未接入');
    expect(unconfiguredHtml).not.toContain('GPU 01');

    const errorHtml = renderToStaticMarkup(
      <GlobalComputeView error='暂无法连接算力集群状态，请稍后重试。' />,
    );
    expect(errorHtml).toContain('暂无法连接算力集群状态，请稍后重试。');
    expect(errorHtml).not.toContain('GPU 01');
  });

  test('switches between all live -beeftv models showing only the selected model details and utility GPU modes', () => {
    const rawCatalog = {
      models: [
        { model_name: 'gpt-4.1', input_cny: 12, output_cny: 48 },
        { model_name: 'qwen3-tts-beeftv', display_kind: 'audio', mode: 'tokens', input_cny: 20, output_cny: 0 },
        { model_name: 'birefnet-beeftv', display_kind: 'media_processing', mode: 'per_request', unit: 'image', per_request_cny: 0.02 },
        { model_name: 'video-depth-anything-small-beeftv', display_kind: 'media_processing', mode: 'per_request', unit: 'second', per_request_cny: 0.02 },
        { model_name: 'seedvr2-beeftv', display_kind: 'upscale', mode: 'per_request', unit: 'image', per_request_cny: 0.08 },
        { model_name: 'flashvsr-plus-beeftv', display_kind: 'upscale', mode: 'per_request', per_second_cny: { '4k': 0.15, '1080p': 0.05, '2k': 0.08 } },
        { model_name: 'minimax-h3-beeftv', display_kind: 'video', mode: 'per_request', per_second_cny: { '480p': 0.05, '768p': 0.08, '1080p': 0.3 } },
      ],
      capabilities: {
        'minimax-h3-beeftv': {
          video_capabilities: {
            resolutions: ['480p', '768p', '1080p'],
            duration: { min: 5, max: 15 },
            references: { maxImages: 9, maxVideos: 3, maxAudios: 3 },
          },
        },
        'flashvsr-plus-beeftv': {
          media_capabilities: {
            upscale: {
              reference_kinds: ['video'],
              output_formats: ['mp4'],
              controls: { upscale_factor: { min: 1, max: 4 }, H264_output: { default: true } },
            },
          },
        },
        'seedvr2-beeftv': {
          media_capabilities: {
            upscale: {
              reference_kinds: ['image'],
              output_formats: ['png', 'jpeg'],
              controls: { upscale_factor: { min: 1, max: 4 } },
            },
          },
        },
        'video-depth-anything-small-beeftv': {
          media_capabilities: {
            video: {
              operations: ['depth_capture'],
              reference_kinds: ['video'],
              output_formats: ['mp4'],
            },
          },
        },
        'birefnet-beeftv': {
          image_capabilities: {
            size: { parameter: 'none' },
            references: { maxImages: 1 },
            transparentBackground: { supported: true },
          },
        },
        'qwen3-tts-beeftv': {
          media_capabilities: {
            audio: {
              reference_kinds: ['audio'],
              prompt_max_chars: 4000,
              output_formats: ['mp3'],
              controls: {
                voice: {
                  enum: ['auto', 'vivian', 'serena', 'uncle_fu', 'dylan', 'eric', 'ryan', 'aiden', 'ono_anna', 'sohee'],
                  labels: { auto: '自动（三秒零样本克隆 / 默认）' },
                },
              },
            },
          },
        },
      },
    };

    const extracted = extractSelfHostedCatalog(rawCatalog);
    expect(extracted.models.map((m) => m.id)).toEqual([
      'minimax-h3-beeftv',
      'flashvsr-plus-beeftv',
      'video-depth-anything-small-beeftv',
      'seedvr2-beeftv',
      'birefnet-beeftv',
      'qwen3-tts-beeftv',
    ]);

    const h3Html = renderToStaticMarkup(
      <GlobalComputeView
        modelCatalog={extracted}
        data={{
          ...samplePublicData,
          gpus: [
            { index: 0, slot_label: 'GPU 01', healthy: true, running: true, task_mode: 'video_depth', resolution: 'source', duration_s: 12, progress_pct: 58, eta_seconds: 14 },
            { index: 1, slot_label: 'GPU 02', healthy: true, running: true, task_mode: 'tts', resolution: '', duration_s: 0, progress_pct: 33, eta_seconds: 2 },
          ],
        }}
      />,
    );
    expect(h3Html).toContain('role="tablist"');
    expect(h3Html).not.toContain('gpt-4.1');
    expect(h3Html).toContain('BeefTV 自部署 MiniMax H3');
    expect(h3Html).toContain('¥0.05');
    expect(h3Html).not.toContain('¥20');
    expect(h3Html).toContain('深度动作捕捉');
    expect(h3Html).toContain('原画幅 · 12s');
    expect(h3Html).not.toContain('source · 12s');
    expect(h3Html).toContain('语音合成');
    expect(h3Html).toContain('API 接入文档');
    expect(h3Html).toContain('https://docs.beeftv.cn/docs/api/self-hosted-models?model=minimax-h3-beeftv#model-explorer');

    const depthHtml = renderToStaticMarkup(
      <GlobalComputeView modelCatalog={extracted} initialModelId='video-depth-anything-small-beeftv' />,
    );
    expect(depthHtml).toContain('video-depth-anything-small-beeftv');
    expect(depthHtml).toContain('https://docs.beeftv.cn/docs/api/self-hosted-models?model=video-depth-anything-small-beeftv#model-explorer');
    expect(depthHtml).toContain('¥0.02');
    expect(depthHtml).toContain('灰度深度参考');
    expect(depthHtml).not.toContain('最多 9 张图');

    const ttsHtml = renderToStaticMarkup(
      <GlobalComputeView modelCatalog={extracted} initialModelId='qwen3-tts-beeftv' />,
    );
    expect(ttsHtml).toContain('qwen3-tts-beeftv');
    expect(ttsHtml).toContain('https://docs.beeftv.cn/docs/api/self-hosted-models?model=qwen3-tts-beeftv#model-explorer');
    expect(ttsHtml).toContain('¥20');
    expect(ttsHtml).toContain('/ 百万字符');
    expect(ttsHtml).toContain('9 种音色 + 3 秒克隆');
    expect(ttsHtml).toContain('≤ 4,000 字');
  });
});
