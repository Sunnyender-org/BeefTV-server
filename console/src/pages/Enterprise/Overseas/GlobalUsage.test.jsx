import React from 'react';
import { beforeAll, test, expect, mock } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';

mock.module('../../../helpers/utils.jsx', () => ({
  showError: mock(),
  showSuccess: mock(),
  copy: mock(),
}));

mock.module('react-i18next', () => ({
  useTranslation: () => ({ t: (s) => s }),
}));

globalThis.sessionStorage = globalThis.sessionStorage || {
  getItem: () => '500000',
};

let GlobalUsageView;
beforeAll(async () => {
  ({ GlobalUsageView } = await import('./GlobalUsage'));
});

test('usage view renders summary strip for filtered totals, count, and scope', () => {
  const html = renderToStaticMarkup(
    <GlobalUsageView
      loading={false}
      logs={[]}
      total={45}
      pageSize={30}
      summary={{ quota: 15740000 }}
      appliedFilters={{
        model: 'seedance-2.5',
        start: '2026-12-01',
        end: '2026-12-11',
      }}
    />,
  );
  expect(html).toContain('消耗总额');
  expect(html).toContain('¥31.48');
  expect(html).toContain('记录条数');
  expect(html).toContain('45 条');
  expect(html).toContain('共 2 页');
  expect(html).toContain('统计范围');
  expect(html).toContain('2026-12-01 至 2026-12-11');
  expect(html).toContain('模型 seedance-2.5');
});

test('usage view keeps loading placeholder and surfaces summary error without fake zero', () => {
  const loadingHtml = renderToStaticMarkup(
    <GlobalUsageView loading logs={[]} total={0} summary={null} />,
  );
  expect(loadingHtml).toContain('消耗总额');
  expect(loadingHtml).not.toContain('¥0');

  const errorHtml = renderToStaticMarkup(
    <GlobalUsageView
      loading={false}
      logs={[]}
      total={3}
      summary={null}
      summaryError
    />,
  );
  expect(errorHtml).toContain('汇总暂不可用');
  expect(errorHtml).not.toContain('¥0');

  const fullErrHtml = renderToStaticMarkup(
    <GlobalUsageView
      loading={false}
      logs={[]}
      total={0}
      summary={null}
      recordsError='boom'
    />,
  );
  expect(fullErrHtml).not.toContain('workspace-record-summary');

  const independentLoadingHtml = renderToStaticMarkup(
    <GlobalUsageView
      loading={false}
      summaryLoading={true}
      logs={[
        {
          id: 1,
          created_at: 1700000000,
          request_id: 'req_independent',
          model_name: 'gpt-image-1',
          type: 2,
          quota: 500000,
          other: '{}',
        },
      ]}
      total={1}
      summary={null}
      appliedFilters={{ end: '2026-11-15' }}
    />,
  );
  expect(independentLoadingHtml).toContain('req_independent');
  expect(independentLoadingHtml).toContain('截至 2026-11-15（前 30 天）');
  const summaryHtml = independentLoadingHtml.match(
    /<section class="workspace-record-summary"[\s\S]*?<\/section>/,
  )?.[0];
  expect(summaryHtml).toContain('—');
  expect(summaryHtml).not.toContain('¥0');
});
