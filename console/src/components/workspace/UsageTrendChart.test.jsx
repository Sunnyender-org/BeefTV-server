import React from 'react';
import { describe, expect, test } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';
import UsageTrendChart from './UsageTrendChart.jsx';

describe('UsageTrendChart', () => {
  test('returns empty markup when series or days is empty', () => {
    expect(renderToStaticMarkup(<UsageTrendChart series={null} />)).toBe('');
    expect(renderToStaticMarkup(<UsageTrendChart series={{ days: [] }} />)).toBe('');
  });

  test('renders separate sub-cent ticks and plots net refunds below zero', () => {
    const html = renderToStaticMarkup(
      <UsageTrendChart series={{ days: [
        { key: '2026-10-14', quota: -1, count: 0 },
        { key: '2026-10-15', quota: 1, count: 1 },
      ] }} />,
    );
    expect(html).toContain('¥-0.000001');
    expect(html).toContain('¥0.000002');
    expect(html).toContain('M 0 188');
    expect(html).toContain('L 1000 100 L 0 100 Z');
  });

  test('renders call count in tooltip without duplicating suffix', () => {
    const html = renderToStaticMarkup(
      <UsageTrendChart
        initialActive={0}
        quotaPerUnit={500000}
        formatSpend={(quota) => `¥${(quota / 500000).toFixed(2)}`}
        countLabel={(count) => `${count} 次调用`}
        series={{
          days: [
            {
              key: '2026-10-14',
              quota: 625000,
              count: 5,
            },
          ],
        }}
      />,
    );

    expect(html).toContain('调用 <b>5 次</b>');
    expect(html).not.toContain('5 次调用</b>');
    expect(html).toContain('aria-label="2026-10-14，¥1.25，5 次调用"');
  });
});
