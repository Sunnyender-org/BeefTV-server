import { expect, test } from 'bun:test';
import { taskLogResultUrl } from './task-log-billing';

const ready = (url) => ({ status: 'SUCCESS', result_url: url });

test('managed videos open on the signed-in site after enterprise migration', () => {
  for (const origin of ['https://enterprise.beefapi.com', 'https://beefapi.com',
    'https://global.beefapi.com', 'https://beeftv.app', 'https://www.beeftv.app',
    'https://beeftv.cn', 'https://www.beeftv.cn', '']) {
    expect(taskLogResultUrl(ready(origin + '/v1/videos/task_saved/content')))
      .toBe('/v1/videos/task_saved/content');
  }
  expect(taskLogResultUrl(ready('https://enterprise.beefapi.com/v1/videos/task_saved/content?delivery=proxy')))
    .toBe('/v1/videos/task_saved/content?delivery=proxy');
});

test('external media and artifact links retain their existing destination', () => {
  for (const url of ['https://cdn.example/video.mp4?signature=example',
    '/api/artifacts/art_saved/download',
    'https://enterprise.beefapi.com.example/v1/videos/task_saved/content',
    'https://other.example/v1/videos/task_saved/content',
    'https://enterprise.beefapi.com:444/v1/videos/task_saved/content']) {
    expect(taskLogResultUrl(ready(url))).toBe(url);
  }
});

test('pending or unavailable results never expose a download link', () => {
  const url = 'https://enterprise.beefapi.com/v1/videos/task_saved/content';
  expect(taskLogResultUrl({ ...ready(url), status: 'IN_PROGRESS' })).toBe('');
  expect(taskLogResultUrl({ ...ready(url), result_status: 'deleted' })).toBe('');
  for (const url of ['javascript:alert(1)', '//evil.example/video.mp4',
    '/v1/videos/task_saved/delete', '']) expect(taskLogResultUrl(ready(url))).toBe('');
});
