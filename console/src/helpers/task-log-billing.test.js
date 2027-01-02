import { describe, expect, test } from 'bun:test';
import {
  buildTaskLogExpandItems,
  parseVideoSecondBilling,
  taskLogIsVideo,
  taskLogTypeLabel,
  usesTaskBillingProcess,
  videoSecondBillingLabel,
} from './task-log-billing';

describe('task-log-billing video billing helpers', () => {
  test('parses Wan 3 reference split billing with calculation formula in CNY and USD', () => {
    const cny = parseVideoSecondBilling({
      billing_mode: 'video_seconds',
      resolution: '720p',
      output_seconds: 10,
      input_video_seconds: 11,
      total_seconds: 21,
      currency: 'CNY',
      output_price_cny: 0.81,
    });
    expect(cny).toEqual({
      mode: 'video_seconds',
      resolution: '720p',
      currency: 'CNY',
      symbol: '¥',
      rate: 0.81,
      rateText: '¥0.81/s',
      outputSeconds: 10,
      inputSeconds: 11,
      totalSeconds: 21,
      outputSecondsText: '10 s',
      inputSecondsText: '11 s',
      totalSecondsText: '21 s',
      totalTokens: null,
      totalTokensText: '',
      amountText: '¥17.01',
      formulaOperator: '=',
      formulaText: '(10 + 11) s × ¥0.81/s = ¥17.01',
      hasSplit: true,
    });
    expect(
      videoSecondBillingLabel({
        billing_mode: 'video_seconds',
        resolution: '720p',
        output_seconds: 10,
        input_video_seconds: 11,
        total_seconds: 21,
        currency: 'CNY',
        output_price_cny: 0.81,
      }),
    ).toBe(
      '按秒计费 · 720p · 生成视频 10 s + 参考视频 11 s = 21 s × ¥0.81/s = ¥17.01',
    );

    expect(
      videoSecondBillingLabel({
        billing_mode: 'video_seconds',
        resolution: '480p',
        output_seconds: 5,
        input_video_seconds: 3.5,
        total_seconds: 8.5,
        currency: 'USD',
        output_price_usd: 0.059722,
        settled_amount_usd: 0.507638,
      }),
    ).toBe(
      '按秒计费 · 480p · 生成视频 5 s + 参考视频 3.5 s = 8.5 s × $0.059722/s ≈ $0.507638',
    );

    const happyPrime = parseVideoSecondBilling({
      billing_mode: 'video_seconds',
      resolution: '720p',
      output_seconds: 5,
      input_video_seconds: 10,
      total_seconds: 15,
      currency: 'CNY',
      output_price_cny: 0.9,
      video_input_price_cny: 0.54,
      settled_amount_cny: 9.9,
    });
    expect(happyPrime).toMatchObject({
      mode: 'video_seconds',
      resolution: '720p',
      rate: 0.9,
      rateText: '¥0.9/s',
      inputRate: 0.54,
      inputRateText: '¥0.54/s',
      amountText: '¥9.9',
      formulaOperator: '=',
      formulaText: '5 s × ¥0.9/s + 10 s × ¥0.54/s = ¥9.9',
      hasSplit: true,
    });
    expect(
      videoSecondBillingLabel({
        billing_mode: 'video_seconds',
        resolution: '720p',
        output_seconds: 5,
        input_video_seconds: 10,
        total_seconds: 15,
        currency: 'CNY',
        output_price_cny: 0.9,
        video_input_price_cny: 0.54,
        settled_amount_cny: 9.9,
      }),
    ).toBe(
      '按秒计费 · 720p · 生成视频 5 s × ¥0.9/s + 参考视频 10 s × ¥0.54/s = ¥9.9',
    );
  });

  test('supports per_second_cny, total-only, and channel-agnostic video_tokens receipts', () => {
    expect(
      videoSecondBillingLabel({
        billing_mode: 'video_seconds',
        resolution: '720p',
        output_seconds: 5,
        currency: 'CNY',
        per_second_cny: 1.2,
      }),
    ).toBe('按秒计费 · 720p · 5 s × ¥1.2/s = ¥6');

    expect(
      videoSecondBillingLabel({
        billing_mode: 'video_seconds',
        resolution: '720p',
        total_seconds: 21,
        currency: 'CNY',
        output_price_cny: 0.81,
      }),
    ).toBe('按秒计费 · 720p · 21 s × ¥0.81/s = ¥17.01');

    const tokenParsed = parseVideoSecondBilling({
      billing_mode: 'video_tokens',
      resolution: '480p',
      output_seconds: 5,
      total_tokens: 120946,
      currency: 'CNY',
      price_per_million_cny: 22.2,
      settled_amount_cny: 2.685,
    });
    expect(tokenParsed).toMatchObject({
      mode: 'video_tokens',
      resolution: '480p',
      rateText: '¥22.2/百万 tokens',
      outputSecondsText: '5 s',
      totalTokensText: '120,946',
      amountText: '¥2.685',
      formulaOperator: '≈',
      formulaText: '120,946 ÷ 1,000,000 × ¥22.2 ≈ ¥2.685',
    });
    expect(
      videoSecondBillingLabel({
        billing_mode: 'video_tokens',
        resolution: '720p',
        output_seconds: 5,
        input_video_seconds: 4,
        total_tokens: 243000,
        currency: 'CNY',
        price_per_million_cny: 42,
        settled_amount_cny: 10.206,
      }),
    ).toBe(
      '按 Token 计费 · 720p · 生成视频 5 s + 参考视频 4 s · 243,000 ÷ 1,000,000 × ¥42 = ¥10.206',
    );
    // Quotient rate (>6 decimals) and MPS derived rate render exact settled charge with ≈.
    expect(
      parseVideoSecondBilling({
        billing_mode: 'video_seconds',
        resolution: '720p',
        output_seconds: 3,
        currency: 'CNY',
        per_second_cny: 0.4882608,
        settled_amount_cny: 1.464782,
      })?.formulaText,
    ).toBe('3 s × ¥0.488261/s ≈ ¥1.464782');
    expect(
      parseVideoSecondBilling({
        billing_mode: 'video_seconds',
        output_seconds: 120.5,
        total_seconds: 120.5,
        currency: 'CNY',
        output_price_cny: 0.026071,
        settled_amount_cny: 3.141592,
      })?.formulaText,
    ).toBe('120.5 s × ¥0.026071/s ≈ ¥3.141592');
    // Custom quotaPerUnit honors chargedQuota / quotaPerUnit.
    expect(
      parseVideoSecondBilling(
        {
          billing_mode: 'video_seconds',
          output_seconds: 10,
          currency: 'USD',
          output_price_usd: 0.119444,
        },
        { chargedQuota: 119445, quotaPerUnit: 100000, usageState: 'completed' },
      )?.formulaText,
    ).toBe('10 s × $0.119444/s ≈ $1.19445');
    // Pending/failed states suppress positive formula results.
    expect(
      parseVideoSecondBilling(
        {
          billing_mode: 'video_seconds',
          output_seconds: 5,
          output_price_cny: 0.81,
        },
        { usageState: 'pending' },
      )?.formulaText,
    ).toBe('');
    expect(
      parseVideoSecondBilling(
        {
          billing_mode: 'video_seconds',
          output_seconds: 5,
          output_price_cny: 0.81,
        },
        { usageState: 'failed' },
      )?.formulaText,
    ).toBe('');
    // Minimum billed reference floor displays measured duration and billed floor explicitly.
    const floorParsed = parseVideoSecondBilling({
      billing_mode: 'video_seconds',
      resolution: '720p',
      output_seconds: 5,
      input_video_seconds: 2,
      billable_input_seconds: 4,
      total_seconds: 9,
      currency: 'CNY',
      output_price_cny: 0.36,
      settled_amount_cny: 3.24,
    });
    expect(floorParsed?.inputSecondsText).toBe('2 s（最低按 4 s 计费）');
    expect(floorParsed?.formulaText).toBe('(5 + 4) s × ¥0.36/s = ¥3.24');
  });

  test('rejects invalid, inconsistent, or non-public receipts', () => {
    expect(
      parseVideoSecondBilling({
        billing_mode: 'video_seconds',
        output_seconds: 10,
        input_video_seconds: 11,
        total_seconds: 25,
        output_price_cny: 0.81,
      }),
    ).toBeNull();
    expect(
      parseVideoSecondBilling({
        billing_mode: 'video_seconds',
        output_seconds: 10,
        input_video_seconds: -1,
        output_price_cny: 0.81,
      }),
    ).toBeNull();
    expect(
      parseVideoSecondBilling({
        billing_mode: 'video_tokens',
        total_tokens: 0,
        price_per_million_cny: 22.2,
      }),
    ).toBeNull();
    expect(
      parseVideoSecondBilling({
        billing_mode: 'fal_invoice',
        output_seconds: 5,
        output_price_cny: 0.81,
      }),
    ).toBeNull();
    expect(videoSecondBillingLabel(undefined)).toBe('');
  });

  test('maps video, erase, and audio task labels accurately', () => {
    expect(taskLogTypeLabel({ action: 'referenceGenerate' })).toBe('参考生视频');
    expect(taskLogTypeLabel({ action: 'firstTailGenerate' })).toBe('首尾生视频');
    expect(taskLogTypeLabel({ action: 'subtitle_erase' })).toBe('视频擦除');
    expect(
      taskLogTypeLabel({
        model_name: 'video-subtitle-erase',
        action: 'subtitle_erase',
      }),
    ).toBe('字幕擦除');
    expect(
      taskLogTypeLabel({
        model_name: 'video-subtitle-erase-mega',
        action: 'subtitle_erase',
      }),
    ).toBe('字幕擦除');
    expect(
      taskLogTypeLabel({
        model_name: 'video-watermark-erase',
        action: 'subtitle_erase',
      }),
    ).toBe('水印擦除');
    expect(
      taskLogTypeLabel({
        model_name: 'video-privacy-protect',
        action: 'subtitle_erase',
      }),
    ).toBe('隐私打码');
    for (const enhanceModel of [
      'tencent-video-enhance-real',
      'tencent-video-enhance-anime',
      'tencent-video-enhance-seedance2',
    ]) {
      expect(
        taskLogTypeLabel({ model_name: enhanceModel, action: 'upscale_video' }),
      ).toBe('画质增强');
      expect(taskLogIsVideo({ model_name: enhanceModel })).toBe(true);
    }
    expect(
      taskLogTypeLabel({
        model_name: 'tencent-video-restore',
        action: 'upscale_video',
      }),
    ).toBe('画质修复');
    expect(
      taskLogTypeLabel({
        model_name: 'video-depth-anything-small-beeftv',
        action: 'depth_capture',
      }),
    ).toBe('视频深度动作捕捉');
    expect(
      taskLogIsVideo({
        model_name: 'video-depth-anything-small-beeftv',
        action: 'depth_capture',
      }),
    ).toBe(true);
    expect(
      videoSecondBillingLabel({
        billing_mode: 'video_seconds',
        output_seconds: 0.2,
        total_seconds: 0.2,
        currency: 'CNY',
        output_price_cny: 0.02,
        minimum_charge_cny: 0.01,
        settled_amount_cny: 0.01,
      }),
    ).toBe('按秒计费 · 0.2 s × ¥0.02/s（最低 ¥0.01） = ¥0.01');
    expect(taskLogTypeLabel({ action: 'upscale_video' })).toBe('视频超分');
    expect(taskLogTypeLabel({ action: 'upscale_image' })).toBe('图像超分');
    expect(
      taskLogTypeLabel({ platform: 'managed_audio', action: 'audio_synthesize' }),
    ).toBe('语音合成');
    expect(
      taskLogIsVideo({ platform: 'managed_audio', action: 'audio_synthesize' }),
    ).toBe(false);
    expect(
      taskLogTypeLabel({ platform: 'managed_audio', action: 'audio_generate' }),
    ).toBe('生成音乐');
    expect(taskLogIsVideo({ action: 'referenceGenerate' })).toBe(true);
    expect(
      usesTaskBillingProcess({
        is_task: true,
        task_id: 'task_seedance',
        model_price: -1,
        video_second_billing: {
          billing_mode: 'video_tokens',
          total_tokens: 120946,
          price_per_million_cny: 22.2,
        },
      }),
    ).toBe(true);
  });

  test('buildTaskLogExpandItems shows official_task_id only for admin users', () => {
    const record = {
      task_id: 'task_mps_restore_demo',
      official_task_id: '2600010949-WorkflowTask-example0001',
      platform: 'mps_upscale',
      status: 'FAILURE',
      usage_state: 'failed',
      reserved_quota: 69000,
      charged_quota: 0,
      adjustment_quota: -69000,
    };
    const userItems = buildTaskLogExpandItems({
      record,
      formatQuota: (q) => `¥${(q / 100000).toFixed(2)}`,
    });
    expect(userItems.some((item) => item.key === '官方任务号')).toBe(false);

    const adminItems = buildTaskLogExpandItems({
      record,
      formatQuota: (q) => `¥${(q / 100000).toFixed(2)}`,
      isAdminUser: true,
    });
    expect(adminItems.find((item) => item.key === '官方任务号')?.value).toBe(
      '2600010949-WorkflowTask-example0001',
    );
  });

  test('parses Kling 4.0 kling_v4_seconds receipts with HDR and reference video formula', () => {
    expect(
      videoSecondBillingLabel({
        billing_mode: 'kling_v4_seconds',
        resolution: '4k',
        dynamic_range: 'hdr',
        output_seconds: 5,
        output_price_cny: 3.5,
        hdr_price_cny: 0.5,
        settled_amount_cny: 20,
        currency: 'CNY',
      }),
    ).toBe('按秒计费 · 4k HDR · 5 s × ¥3.5/s + 5 s × ¥0.5/s (HDR) = ¥20');

    expect(
      videoSecondBillingLabel({
        billing_mode: 'kling_v4_seconds',
        resolution: '1080p',
        dynamic_range: 'hdr',
        output_seconds: 5,
        input_video_seconds: 3,
        output_price_cny: 1.5,
        video_input_price_cny: 0.9,
        hdr_price_cny: 0.3,
        settled_amount_cny: 10.5,
        currency: 'CNY',
      }),
    ).toBe(
      '按秒计费 · 1080p HDR · max(5×2, 3+5) = 10 s × ¥0.9/s + 5 s × ¥0.3/s (HDR) = ¥10.5',
    );
  });

  test('renders 4k HDR label for video_seconds receipts (HappyWan Prime)', () => {
    expect(
      videoSecondBillingLabel({
        billing_mode: 'video_seconds',
        resolution: '4k',
        dynamic_range: 'hdr',
        output_seconds: 2,
        total_seconds: 2,
        output_price_cny: 3.4,
        settled_amount_cny: 6.8,
        currency: 'CNY',
      }),
    ).toBe('按秒计费 · 4k HDR · 2 s × ¥3.4/s = ¥6.8');

    expect(
      videoSecondBillingLabel({
        billing_mode: 'video_seconds',
        resolution: '4k',
        dynamic_range: 'hdr',
        output_seconds: 5,
        input_video_seconds: 5,
        total_seconds: 10,
        output_price_cny: 3.4,
        video_input_price_cny: 1.77,
        settled_amount_cny: 25.85,
        currency: 'CNY',
      }),
    ).toBe(
      '按秒计费 · 4k HDR · 生成视频 5 s × ¥3.4/s + 参考视频 5 s × ¥1.77/s = ¥25.85',
    );
  });

  test('recognizes video_edit action as video with localized task-log labels', () => {
    const rec = { action: 'video_edit', model_name: 'minimax-h3-beeftv', platform: '66' };
    expect(taskLogIsVideo(rec)).toBe(true);
    expect(taskLogTypeLabel(rec)).toBe('视频局部精修');
    expect(taskLogTypeLabel(rec, { en: true })).toBe('Video edit');
  });
});
