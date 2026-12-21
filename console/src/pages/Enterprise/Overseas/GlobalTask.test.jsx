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

import React from 'react';
import { beforeAll, test, expect, mock } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';

mock.module('../../../helpers/utils.jsx', () => ({
  showError: mock(),
  showSuccess: mock(),
  copy: mock(),
}));

globalThis.sessionStorage = globalThis.sessionStorage || {
  getItem: () => '500000',
};

let formatEnterpriseTaskCost, GlobalTaskReceipt, GlobalTaskView;
beforeAll(async () => {
  ({ formatEnterpriseTaskCost, GlobalTaskReceipt, GlobalTaskView } =
    await import('./GlobalTask'));
});

const settled = {
  id: 9,
  task_id: 'task_local',
  official_task_id: 'cgt-20260831144243-q9cdj',
  model_name: 'seedance-1-5-pro',
  platform: 'doubao',
  submit_time: 1726300800,
  finish_time: 1726300860,
  status: 'SUCCESS',
  progress: '100%',
  action: 'textGenerate',
  usage_state: 'completed',
  reserved_quota: 1000,
  charged_quota: 700,
  adjustment_quota: -300,
  result_url: 'https://example.com/video.mp4',
};

test('enterprise task cost trims trailing zeros and keeps small amounts', () => {
  expect(formatEnterpriseTaskCost(420000)).toBe('¥0.84');
  expect(formatEnterpriseTaskCost(1000)).toBe('¥0.002');
  expect(formatEnterpriseTaskCost(0)).toBe('¥0');
  expect(formatEnterpriseTaskCost(2725989)).toBe('¥5.451978');
});

test('enterprise task receipt keeps original reserve after settlement', () => {
  const html = renderToStaticMarkup(
    <GlobalTaskReceipt record={settled} id='receipt' />,
  );
  expect(formatEnterpriseTaskCost(1000)).toContain('0.002');
  expect(html).not.toContain('已结算');
  expect(html).toContain('预扣');
  expect(html).toContain('退回');
  expect(html).toContain('最终费用');
  expect(html).toContain(formatEnterpriseTaskCost(1000));
  expect(html).toContain(formatEnterpriseTaskCost(300));
  expect(html).toContain(formatEnterpriseTaskCost(700));
  expect(html).toContain('task_local');
  expect(html).toContain('任务编号');
  expect(html).not.toContain('cgt-20260831144243-q9cdj');
  expect(html).not.toContain('官方任务号');
  expect(html).not.toContain('platform');
  expect(html).not.toContain('doubao');
  expect(html).toContain('用时');
  expect(html).toContain('1分00秒');
  expect(html).not.toContain('已预扣');
});

test('enterprise task list shows reserve then refunded states', () => {
  const pendingHtml = renderToStaticMarkup(
    <GlobalTaskView
      tasks={[
        {
          id: 1,
          task_id: 'task_pending',
          model_name: 'seedance-1-5-pro',
          submit_time: 1726300800,
          status: 'IN_PROGRESS',
          progress: '20%',
          action: 'generate',
          usage_state: 'pending',
          reserved_quota: 1000,
          charged_quota: 1000,
          adjustment_quota: 0,
        },
      ]}
    />,
  );
  expect(pendingHtml).toContain('任务日志');
  expect(pendingHtml).toContain('已预扣');
  expect(pendingHtml).toContain('生成视频');
  expect(pendingHtml).toContain('进行中');
  expect(pendingHtml).toContain('seedance-1-5-pro');
  expect(pendingHtml).toContain('20%');
  expect(pendingHtml).not.toContain('task_pending');

  const settledHtml = renderToStaticMarkup(
    <GlobalTaskView tasks={[settled]} />,
  );
  expect(settledHtml).toContain('seedance-1-5-pro');
  expect(settledHtml).toContain('查看结果');
  expect(settledHtml).toContain('文生视频');
  expect(settledHtml).not.toContain('100%');
  expect(settledHtml).not.toContain('task_local');

  const failedHtml = renderToStaticMarkup(
    <GlobalTaskReceipt
      record={{
        id: 2,
        task_id: 'task_local',
        usage_state: 'failed',
        reserved_quota: 1000,
        charged_quota: 0,
        adjustment_quota: -1000,
        fail_reason: 'upstream rejected',
      }}
      id='failed'
    />,
  );
  expect(failedHtml).toContain('已退回');
  expect(failedHtml).toContain('upstream rejected');
  expect(failedHtml).not.toContain('官方编号尚未写入');
});

test('enterprise task rows show settled online image receipts and image preview', () => {
  const html = renderToStaticMarkup(
    <GlobalTaskView
      tasks={[
        {
          ...settled,
          platform: 'online_image',
          action: 'generate',
          operation: 'generate',
          model_name: 'gpt-image-2.5-sunburst',
          result_media_type: 'image',
          result_status: 'ready',
          result_url: '/api/artifacts/art_123/download',
          reserved_quota: 240000,
          charged_quota: 240000,
          adjustment_quota: 0,
        },
      ]}
    />,
  );
  expect(html).toContain('生成图片');
  expect(html).toContain('查看图片');
  expect(html).toContain('¥0.48');
  expect(html).not.toContain('图生视频');
  expect(html).not.toContain('待结算');
});

test('both task result actions keep managed videos on the logged-in site', () => {
  const record = { ...settled, result_url: 'https://enterprise.beefapi.com/v1/videos/task_local/content' };
  for (const html of [
    renderToStaticMarkup(<GlobalTaskView tasks={[record]} />),
    renderToStaticMarkup(<GlobalTaskReceipt record={record} id='managed' />),
  ]) {
    expect(html).toContain('href="/v1/videos/task_local/content"');
    expect(html).not.toContain('https://enterprise.beefapi.com');
  }
});

test('wan3 reference task shows reference label and per-second billing breakdown', () => {
  const wanRecord = {
    ...settled,
    task_id: 'task_wan3_ref',
    model_name: 'wan3.0-video',
    action: 'referenceGenerate',
    reserved_quota: 12150000,
    charged_quota: 8505000,
    adjustment_quota: -3645000,
    video_second_billing: {
      billing_mode: 'video_seconds',
      resolution: '720p',
      output_seconds: 10,
      input_video_seconds: 11,
      total_seconds: 21,
      currency: 'CNY',
      output_price_cny: 0.81,
    },
  };
  const listHtml = renderToStaticMarkup(<GlobalTaskView tasks={[wanRecord]} />);
  expect(listHtml).toContain('参考生视频');
  expect(listHtml).toContain('¥17.01');

  const receiptHtml = renderToStaticMarkup(
    <GlobalTaskReceipt record={wanRecord} id='wan3-ref' />,
  );
  expect(receiptHtml).toContain('分辨率');
  expect(receiptHtml).toContain('720p');
  expect(receiptHtml).toContain('计费单价');
  expect(receiptHtml).toContain('¥0.81/s');
  expect(receiptHtml).toContain('生成时长');
  expect(receiptHtml).toContain('10 s');
  expect(receiptHtml).toContain('参考视频');
  expect(receiptHtml).toContain('11 s');
  expect(receiptHtml).toContain('合计计费');
  expect(receiptHtml).toContain('21 s');
  expect(receiptHtml).toContain('计费计算');
  expect(receiptHtml).toContain('(10 + 11) s × ¥0.81/s = ¥17.01');
  expect(receiptHtml).toContain('¥24.3');
  expect(receiptHtml).toContain('¥7.29');
  expect(receiptHtml).toContain('¥17.01');

  const singleDurationHtml = renderToStaticMarkup(
    <GlobalTaskReceipt
      record={{
        ...wanRecord,
        action: 'image2video',
        reserved_quota: 2025000,
        charged_quota: 2025000,
        adjustment_quota: 0,
        video_second_billing: {
          billing_mode: 'video_seconds',
          resolution: '720p',
          output_seconds: 5,
          total_seconds: 5,
          currency: 'CNY',
          output_price_cny: 0.81,
          settled_amount_cny: 4.05,
        },
      }}
      id='wan3-frame'
    />,
  );
  expect(singleDurationHtml).toContain('分辨率');
  expect(singleDurationHtml).toContain('720p');
  expect(singleDurationHtml).toContain('计费单价');
  expect(singleDurationHtml).toContain('¥0.81/s');
  expect(singleDurationHtml).toContain('计费时长');
  expect(singleDurationHtml).toContain('5 s');
  expect(singleDurationHtml).toContain('5 s × ¥0.81/s = ¥4.05');
  expect(singleDurationHtml).not.toContain('参考视频');

  const tokenHtml = renderToStaticMarkup(
    <GlobalTaskReceipt
      record={{
        ...wanRecord,
        task_id: 'task_seedance_fast',
        model_name: 'seedance-2.0-fast',
        action: 'referenceGenerate',
        reserved_quota: 2500000,
        charged_quota: 1342500,
        adjustment_quota: -1157500,
        video_second_billing: {
          billing_mode: 'video_tokens',
          resolution: '480p',
          output_seconds: 5,
          total_tokens: 120946,
          currency: 'CNY',
          price_per_million_cny: 22.2,
          settled_amount_cny: 2.685,
        },
      }}
      id='seedance-tokens'
    />,
  );
  expect(tokenHtml).toContain('分辨率');
  expect(tokenHtml).toContain('480p');
  expect(tokenHtml).toContain('生成时长');
  expect(tokenHtml).toContain('5 s');
  expect(tokenHtml).toContain('计费单价');
  expect(tokenHtml).toContain('¥22.2/百万 tokens');
  expect(tokenHtml).toContain('计费 Tokens');
  expect(tokenHtml).toContain('120,946');
  expect(tokenHtml).toContain('计费计算');
  expect(tokenHtml).toContain('120,946 ÷ 1,000,000 × ¥22.2 ≈ ¥2.685');

  // Failed/refunded tasks must never render a positive charge formula.
  const failedHtml = renderToStaticMarkup(
    <GlobalTaskReceipt
      record={{
        ...wanRecord,
        status: 'FAILURE',
        usage_state: 'failed',
        charged_quota: 0,
        adjustment_quota: -12150000,
      }}
      id='wan3-failed'
    />,
  );
  expect(failedHtml).not.toContain('计费计算');
  expect(failedHtml).not.toContain('¥17.01');
  expect(failedHtml).toContain('已退回');
});

test('enterprise task receipt shows submitting API key name when present and omits it when absent', () => {
  const withKey = renderToStaticMarkup(
    <GlobalTaskReceipt record={{ ...settled, token_name: 'ai' }} id='with-key' />,
  );
  expect(withKey).toContain('API Key');
  expect(withKey).toContain('<dd>ai</dd>');

  const withoutKey = renderToStaticMarkup(
    <GlobalTaskReceipt record={settled} id='without-key' />,
  );
  expect(withoutKey).not.toContain('<dt>API Key</dt>');
});

test('enterprise task view shows summary strip separating settled and pending amounts', () => {
  const html = renderToStaticMarkup(
    <GlobalTaskView
      tasks={[settled]}
      total={12}
      summary={{
        total_count: 12,
        completed_count: 7,
        pending_count: 3,
        failed_count: 2,
        charged_quota: 6200000,
        pending_reserved_quota: 1500000,
      }}
    />,
  );
  expect(html).toContain('实际消耗');
  expect(html).toContain('¥12.4');
  expect(html).toContain('已结算 7 条');
  expect(html).toContain('进行中预扣');
  expect(html).toContain('¥3');
  expect(html).toContain('3 条待结算');
  expect(html).toContain('任务总数');
  expect(html).toContain('12 条');
  expect(html).toContain('近 30 天 · 失败退回 2 条');

  const loadingHtml = renderToStaticMarkup(
    <GlobalTaskView tasks={[]} loading summary={null} />,
  );
  expect(loadingHtml).toContain('实际消耗');
  expect(loadingHtml).not.toContain('¥0');

  const errHtml = renderToStaticMarkup(
    <GlobalTaskView tasks={[settled]} total={1} summary={null} summaryError />,
  );
  const summaryHtml = errHtml.match(
    /<section class="workspace-record-summary"[\s\S]*?<\/section>/,
  )?.[0];
  expect(summaryHtml).toBeTruthy();
  expect(summaryHtml).toContain('汇总暂不可用');
  expect(summaryHtml).toContain('—');
  expect(summaryHtml).not.toContain('¥0');

  // Task rows render immediately even while summary is still loading
  const decoupledHtml = renderToStaticMarkup(
    <GlobalTaskView
      tasks={[settled]}
      total={1}
      loading={false}
      summaryLoading={true}
      summary={null}
    />,
  );
  expect(decoupledHtml).toContain('seedance-1-5-pro');
  const decoupledSummary = decoupledHtml.match(
    /<section class="workspace-record-summary"[\s\S]*?<\/section>/,
  )?.[0];
  expect(decoupledSummary).toContain('—');
  expect(decoupledSummary).not.toContain('¥0');
});

test('enterprise task timing shows queue and run breakdown without fabricating missing queue time', () => {
  const splitHtml = renderToStaticMarkup(
    <GlobalTaskReceipt
      record={{
        ...settled,
        submit_time: 1000,
        start_time: 1200,
        finish_time: 1275,
      }}
      id='split'
      nowUnix={1500}
    />,
  );
  expect(splitHtml).toContain('总用时');
  expect(splitHtml).toContain('4分35秒');
  expect(splitHtml).toContain('排队时长');
  expect(splitHtml).toContain('3分20秒');
  expect(splitHtml).toContain('执行时长');
  expect(splitHtml).toContain('1分15秒');

  const noQueueHtml = renderToStaticMarkup(
    <GlobalTaskReceipt
      record={{
        ...settled,
        submit_time: 1000,
        start_time: 0,
        finish_time: 1045,
      }}
      id='no-queue'
      nowUnix={1500}
    />,
  );
  expect(noQueueHtml).toContain('45秒');
  expect(noQueueHtml).not.toContain('排队时长');
  expect(noQueueHtml).not.toContain('执行时长');

  const queuedRowHtml = renderToStaticMarkup(
    <GlobalTaskView
      tasks={[
        {
          id: 2,
          task_id: 'task_queued',
          model_name: 'flashvsr-plus-beeftv',
          submit_time: Math.floor(Date.now() / 1000) - 135,
          status: 'SUBMITTED',
          action: 'upscale_video',
          usage_state: 'pending',
          reserved_quota: 500000,
        },
      ]}
    />,
  );
  expect(queuedRowHtml).toContain('排队中');
  expect(queuedRowHtml).toContain('已排队');

  const runningRowHtml = renderToStaticMarkup(
    <GlobalTaskView
      tasks={[
        {
          id: 3,
          task_id: 'task_running_queued',
          model_name: 'flashvsr-plus-beeftv',
          submit_time: Math.floor(Date.now() / 1000) - 165,
          start_time: Math.floor(Date.now() / 1000) - 65,
          status: 'IN_PROGRESS',
          progress: '40%',
          action: 'upscale_video',
          usage_state: 'pending',
          reserved_quota: 500000,
        },
      ]}
    />,
  );
  expect(runningRowHtml).toContain('40%');
  expect(runningRowHtml).toContain('曾排队');
  expect(runningRowHtml).toContain('已执行');

  const runningWithQueueHtml = renderToStaticMarkup(
    <GlobalTaskReceipt
      record={{
        id: 3,
        task_id: 'task_running_queued',
        model_name: 'flashvsr-plus-beeftv',
        submit_time: 1000,
        start_time: 1100,
        status: 'IN_PROGRESS',
        action: 'upscale_video',
        usage_state: 'pending',
        reserved_quota: 500000,
      }}
      id='running-queued'
      nowUnix={1165}
    />,
  );
  expect(runningWithQueueHtml).toContain('已用时');
  expect(runningWithQueueHtml).toContain('2分45秒');
  expect(runningWithQueueHtml).toContain('排队时长');
  expect(runningWithQueueHtml).toContain('1分40秒');
  expect(runningWithQueueHtml).toContain('执行时长');
  expect(runningWithQueueHtml).toContain('1分05秒');
});
