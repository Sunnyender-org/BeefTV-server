import React from 'react';
import { describe, expect, test } from 'bun:test';
import { renderToStaticMarkup } from 'react-dom/server';
import { JSDOM } from 'jsdom';
import {
  GlobalPricingView,
  exactPriceText,
  formatOfficialComparison,
  formatVideoModelDiscount,
  splitPricingRows,
  videoPriceItems,
  videoPricingResolutions,
} from './GlobalPricing.jsx';
import { buildModelParameterSpecs, summarizeModelCapabilities } from './model-parameters.mjs';

const PREVIEW_IMAGE_PRICES = [
  {
    model_name: 'dola-seedream-5-5-261028',
    display_kind: 'image',
    mode: 'per_request',
    unit: 'image',
    official_price_ratios: { 每张图像: 0.1 },
    pricing_note: '普通图像和每张图层同价，按实际像素分档：不超过260.11万像素为低档，超过为高档。默认2K为高档。参考图自第一张起按张计费。',
    image_price_table: {
      currency: 'CNY',
      default_quality: 'standard',
      default_size: '2K',
      reference: 0.00542512,
      free_reference_images: 0,
      low_tier_max_pixels: 2601123,
      output: {
        standard: { '1K': 0.0135628, '2K': 0.0237349 },
        layers: { '1K': 0.0135628, '2K': 0.0237349 },
      },
    },
  },
  {
    model_name: 'dola-seedream-5-0-pro-260628',
    display_kind: 'image',
    mode: 'per_request',
    unit: 'image',
    official_price_ratios: { 每张图像: 0.3 },
    pricing_note: '普通图像和每张图层按实际像素分档：不超过261万像素为低档，超过为高档。默认2K为高档。参考图首张免费，从第二张起按张计费。',
    image_price_table: {
      currency: 'CNY',
      default_quality: 'standard',
      default_size: '2K',
      reference: 0.00610326,
      output: {
        standard: { '1K': 0.0915489, '2K': 0.1830978 },
        layers: { '1K': 0.04577445, '2K': 0.0915489 },
      },
    },
  },
  {
    model_name: 'dola-seedream-5-0-flash-260915',
    display_kind: 'image',
    mode: 'per_request',
    unit: 'image',
    official_price_ratios: { 每张图像: 0.3 },
    pricing_note: '支持1K、1.5K、2K及自定义尺寸；普通图像和每张图层按相同单价计费。参考图免费。',
    image_price_table: {
      currency: 'CNY',
      default_quality: 'standard',
      default_size: '2K',
      reference: 0,
      output: {
        standard: { '1K': 0.03661956, '2K': 0.03661956 },
        layers: { '1K': 0.03661956, '2K': 0.03661956 },
      },
    },
  },
  {
    model_name: 'seedream-5-0-260128',
    display_kind: 'image',
    mode: 'per_request',
    unit: 'image',
    official_price_ratios: { 每张图像: 0.3 },
    pricing_note: '支持2K、3K、4K；组图按成功生成张数计费。参考图免费。',
    image_price_table: {
      currency: 'CNY',
      default_quality: 'standard',
      default_size: '2K',
      reference: 0,
      output: {
        standard: { '1K': 0.0712047, '2K': 0.0712047 },
      },
    },
  },
  {
    model_name: 'gpt-image-2.5',
    display_kind: 'image',
    mode: 'per_request',
    unit: 'image',
    per_request_cny: 0.4,
    pricing_note: '虚拟演示价格',
    image_price_table: {
      currency: 'CNY',
      default_quality: 'auto',
      auto_quality: 'medium',
      default_size: '1K',
      reference: 0.15,
      output: {
        low: { '1K': 0.4, '2K': 0.4, '4K': 0.4 },
        medium: { '1K': 0.4, '2K': 0.4, '4K': 0.4 },
        high: { '1K': 0.5, '2K': 1, '4K': 1.3 },
        xhigh: { '1K': 0.8, '2K': 1.8, '4K': 2.2 },
        max: { '1K': 1.7, '2K': 3.9, '4K': 4.9 },
      },
    },
  },
];

describe('GlobalPricing', () => {
  const imageTable = (row) => new JSDOM(renderToStaticMarkup(
    <GlobalPricingView loading={false} error={false} rows={[{
      model_name: 'gpt-image-2', display_kind: 'image', mode: 'per_request',
      per_request_cny: 99, ...row,
    }]} />,
  )).window.document.querySelector('[aria-label="图像模型价格"]');

  test('shows the configured image default, full tier matrix and separate reference fee', () => {
    const table = imageTable({ image_price_table: {
      currency: 'CNY', default_quality: 'low', default_size: '1K', reference: 0.15,
      output: { high: { '1K': 2.2, '2K': 4.4, '4K': 7.3 },
        low: { '1K': 0.35, '2K': 0.35, '4K': 0.35 },
        medium: { '1K': 0.6, '2K': 1.1, '4K': 1.9 } },
    } });
    expect(table.querySelector('tbody > tr').textContent).toContain('¥0.35张默认 low · 1K图像生成');
    expect(table.textContent).not.toContain('¥99');
    expect(table.textContent).toContain('¥0.15张每张另计参考图或蒙版');
    const details = table.querySelector('details');
    expect(details.querySelector('summary').getAttribute('aria-label')).toBe('gpt-image-2 质量与尺寸价格');
    expect([...details.querySelectorAll('.workspace-image-tier-table > tbody > tr > th')].map(node => node.textContent)).toEqual(['低 low', '中 medium', '高 high']);
    expect(details.textContent).toContain('¥7.3');
  });

  test('resolves auto to the configured medium tier and keeps zero prices valid', () => {
    const table = imageTable({ model_name: 'gpt-image-2.5', image_price_table: {
      default_quality: 'auto', auto_quality: 'medium', default_size: '2K', reference: 0,
      output: { low: { '2K': 9 }, medium: { '2K': 0 } },
    } });
    expect(table.querySelector('tbody > tr').textContent).toContain('¥0张默认 auto · 2K按 medium 计费图像生成');
    expect(table.textContent).toContain('¥0张每张另计参考图或蒙版');
    expect(table.textContent).not.toContain('¥99');
  });

  test('does not replace an unavailable image default with the legacy flat price', () => {
    const table = imageTable({ image_price_table: {
      default_quality: 'high', default_size: '4K', output: { high: { '1K': 2.2 } },
    } });
    expect(table.querySelector('tbody > tr').textContent).toContain('未开放张默认 high · 4K图像生成');
    expect(table.textContent).not.toContain('¥99');
    expect(table.querySelector('.workspace-pricing-table').tBodies[0].rows).toHaveLength(2);
    expect(table.querySelector('.workspace-image-tier-table').tBodies[0].rows[0].cells[3].textContent).toBe('未开放');
  });

  test('keeps non-tiered image request units and prices unchanged', () => {
    const table = imageTable({ model_name: 'fixed-image-request', unit: 'request', per_request_cny: 1.62 });
    expect(table.textContent).toContain('¥1.62次图像生成');
    expect(table.querySelector('.workspace-image-pricing-details')).toBeNull();
  });

  test('shows Midjourney as one fixed four-image batch using the unrounded catalog price', () => {
    const table = imageTable({ model_name: 'midjourney-v8.2', per_request_cny: .405 });
    expect(table.querySelector('.workspace-pricing-model').textContent).toBe('midjourney-v8.2');
    expect(table.textContent).toContain('¥1.62次图像生成（4 张）');
    expect(table.textContent).not.toContain('¥0.41');
    expect(table.textContent).not.toContain('张起');
    expect(imageTable({ model_name: 'midjourney-v8.2', per_request_cny: .5 }).textContent).toContain('¥2次图像生成（4 张）');
    expect(imageTable({ model_name: 'midjourney-v8.2', per_request_cny: null }).textContent).toContain('—次图像生成（4 张）');
    const tieredMj = imageTable({
      model_name: 'midjourney-v8.2',
      per_request_cny: .405,
      pricing_note: '按次出 4 张，参考图免费。',
      image_price_table: { default_quality: 'standard', default_size: '1K', output: { standard: { '1K': .405, '2K': .81 } } },
    });
    expect(tieredMj.textContent).toContain('1K');
    expect(tieredMj.textContent).toContain('¥1.62');
    expect(tieredMj.textContent).toContain('2K (--hd)');
    expect(tieredMj.textContent).toContain('¥3.24');
    expect(tieredMj.querySelector('.workspace-image-tier-table')).toBeNull();
    expect(tieredMj.textContent).not.toContain('参考图或蒙版另计');
  });

  test('renders the preview catalog complete 2.5 matrix and spans the actual header including comparison', () => {
    const row = PREVIEW_IMAGE_PRICES.find(row => row.model_name === 'gpt-image-2.5');
    const table = imageTable({ ...row, pricing_note: '保留目录计费说明', official_price_ratios: { 每张图像: .8 } });
    const details = table.querySelector('.workspace-image-pricing-details');
    expect(details.closest('td').colSpan).toBe(table.querySelector('.workspace-pricing-table > thead > tr').cells.length);
    expect([...details.querySelectorAll('.workspace-image-tier-table > tbody > tr > th')].map(node => node.textContent)).toEqual(['低 low', '中 medium', '高 high', '超高 xhigh', '极致 max']);
    expect([...details.querySelectorAll('.workspace-image-tier-table > tbody > tr > td')].map(node => node.textContent)).toEqual([
      '¥0.4', '¥0.4', '¥0.4', '¥0.4', '¥0.4', '¥0.4', '¥0.5', '¥1', '¥1.3', '¥0.8', '¥1.8', '¥2.2', '¥1.7', '¥3.9', '¥4.9',
    ]);
    expect(details.textContent).toContain('保留目录计费说明');
    expect(table.textContent).toContain('官方 8 折');
  });

  const seedreamRows = () => PREVIEW_IMAGE_PRICES.filter(row => row.model_name.includes('seedream'));
  const itemCells = table => [...table.querySelector('.workspace-pricing-table').tBodies[0].rows].map(row =>
    [...row.cells].filter(cell => cell.tagName === 'TD' && !cell.classList.contains('workspace-pricing-comparison-cell')).map(cell => cell.textContent),
  );

  test('shows 5.5 pixel tiers, equal layer pricing, and per-image reference charge from the first image', () => {
    const row = seedreamRows().find(row => row.model_name === 'dola-seedream-5-5-261028');
    const table = imageTable(row);
    expect(table.querySelector('.workspace-pricing-model strong').textContent).toBe('Seedream 5.5');
    const idButton = table.querySelector('.workspace-pricing-model-id');
    expect(idButton).toBeTruthy();
    expect(idButton.textContent).toBe('dola-seedream-5-5-261028');
    expect(idButton.getAttribute('aria-label')).toBe('复制模型 ID dola-seedream-5-5-261028');
    const moneyCells = [...table.querySelectorAll('.workspace-pricing-money')];
    expect(moneyCells[0].getAttribute('title')).toBe('精确单价：¥0.0135628（实际按精确小数结算）');
    expect(moneyCells[1].getAttribute('title')).toBe('精确单价：¥0.0237349（实际按精确小数结算）');
    expect(moneyCells[4].getAttribute('title')).toBe('精确单价：¥0.00542512（实际按精确小数结算）');
    expect(itemCells(table)).toEqual([
      ['¥0.01', '张', '≤260.11万像素', '图像生成'],
      ['¥0.02', '张', '超过260.11万像素默认 2K', '图像生成'],
      ['¥0.01', '张', '≤260.11万像素', '图层输出'],
      ['¥0.02', '张', '超过260.11万像素', '图层输出'],
      ['<¥0.01', '张', '每张', '参考图'],
    ]);
    expect(table.textContent).toContain('官方 1 折');
    expect(table.textContent).not.toContain('首张免费');
    expect(table.textContent).not.toContain('蒙版');
    expect(table.querySelector('.workspace-image-tier-table')).toBeNull();
    const { image } = splitPricingRows(seedreamRows());
    expect(image.map(item => item.model_name)).toEqual([
      'dola-seedream-5-5-261028',
      'dola-seedream-5-0-flash-260915',
      'dola-seedream-5-0-pro-260628',
      'seedream-5-0-260128',
    ]);

    const base55 = seedreamRows().find(item => item.model_name === 'dola-seedream-5-5-261028');
    const rowFallback = { ...base55, free_reference_images: 2, image_price_table: { ...base55.image_price_table, free_reference_images: undefined } };
    expect(itemCells(imageTable(rowFallback)).at(-1)).toEqual(['<¥0.01', '张', '前2张免费，第3张起', '参考图']);
    const tablePrecedence = { ...base55, free_reference_images: 1, image_price_table: { ...base55.image_price_table, free_reference_images: 0 } };
    expect(itemCells(imageTable(tablePrecedence)).at(-1)).toEqual(['<¥0.01', '张', '每张', '参考图']);
  });

  test('shows Pro pixel tiers and per-layer prices with only extra reference images charged', () => {
    const row = seedreamRows().find(row => row.model_name.includes('-pro-'));
    const table = imageTable(row);
    expect(table.querySelector('.workspace-pricing-model strong').textContent).toBe('Seedream 5.0 Pro');
    expect(table.querySelector('.workspace-pricing-model-id')?.textContent).toBe('dola-seedream-5-0-pro-260628');
    expect(itemCells(table)).toEqual([
      ['¥0.09', '张', '≤261万像素', '图像生成'],
      ['¥0.18', '张', '超过261万像素默认 2K', '图像生成'],
      ['¥0.05', '张', '≤261万像素', '图层输出'],
      ['¥0.09', '张', '超过261万像素', '图层输出'],
      ['<¥0.01', '张', '首张免费，第2张起', '参考图'],
    ]);
    expect(table.textContent).toContain('官方 3 折');
    expect(table.textContent).not.toContain('蒙版');
    expect(table.querySelector('.workspace-image-tier-table')).toBeNull();
  });

  test('shows Flash and Lite with their real sizes and free reference input', () => {
    const cases = [
      ['dola-seedream-5-0-flash-260915', 'Seedream 5.0 Flash', '1K / 1.5K / 2K', '¥0.04', true],
      ['seedream-5-0-260128', 'Seedream 5.0 Lite', '2K / 3K / 4K', '¥0.07', false],
    ];
    for (const [id, name, sizes, price, layers] of cases) {
      const row = seedreamRows().find(row => row.model_name === id);
      const table = imageTable(row);
      expect(table.querySelector('.workspace-pricing-model strong').textContent).toBe(name);
      expect(table.querySelector('.workspace-pricing-model-id')?.textContent).toBe(id);
      expect(itemCells(table)).toEqual([
        [price, '张', sizes, '图像生成'],
        ...(layers ? [[price, '张', sizes, '图层输出']] : []),
        ['免费', '张', '每张', '参考图'],
      ]);
      expect(table.textContent).toContain('官方 3 折');
      expect(table.textContent).not.toContain('蒙版');
      expect(table.textContent).not.toContain('另计');
      expect(table.querySelector('.workspace-image-tier-table')).toBeNull();
    }
  });

  test('reads Seedream prices and official comparisons from the catalog without replacing them with fixture prices', () => {
    const row = seedreamRows().find(row => row.model_name === 'seedream-5-0-260128');
    const table = imageTable({ ...row, per_request_cny: 99,
      official_price_ratios: { 每张图像: .4 }, official_source: 'https://example.com/official-pricing',
      image_price_table: { ...row.image_price_table, reference: .12, output: { standard: { '1K': 15, '2K': .27 } } },
    });
    expect(itemCells(table)).toEqual([
      ['¥0.27', '张', '2K / 3K / 4K', '图像生成'],
      ['¥0.12', '张', '每张', '参考图'],
    ]);
    expect(table.textContent).not.toContain('¥99');
    expect(table.textContent).not.toContain('¥15');
    const comparison = table.querySelector('.workspace-pricing-comparison a');
    expect(comparison.textContent).toBe('官方 4 折');
    expect(comparison.href).toBe('https://example.com/official-pricing');
  });

  test('does not present missing or invalid Seedream tiers as free or fall back to a flat price', () => {
    for (const invalid of [undefined, null, '', -1, 'invalid']) {
      const table = imageTable({ model_name: 'dola-seedream-5-0-pro-260628',
        image_price_table: { output: { standard: { '1K': 0, '2K': invalid }, layers: {} } },
      });
      expect(itemCells(table).map(cells => cells[0])).toEqual(['免费', '未开放', '未开放', '未开放']);
      expect(table.textContent).not.toContain('参考图');
      expect(table.textContent).not.toContain('¥99');
    }
    const missingTable = imageTable({ model_name: 'seedream-5-0-260128' });
    expect(itemCells(missingTable)).toEqual([['未开放', '张', '2K / 3K / 4K', '图像生成']]);
    expect(missingTable.textContent).not.toContain('免费');
    expect(missingTable.textContent).not.toContain('官方 3 折');
  });

  test('uses 官方 n 折 below list price and does not turn 1x into 1 折', () => {
    expect(
      formatOfficialComparison({ official_price_ratios: { 输入: 0.8 } }).text,
    ).toBe('官方 8 折');
    expect(
      formatOfficialComparison({
        official_price_ratios: { 输入: 0.65, 输出: 0.8 },
      }).text,
    ).toBe('官方 6.5–8 折');
    expect(
      formatOfficialComparison({ official_price_ratios: { 输入: 1 } }).text,
    ).toBe('约官方价 1x');
    expect(
      formatVideoModelDiscount({
        video_official: [{ resolution: '720p', output_ratio: 1, input_ratio: 1 }],
      }),
    ).toBe('约官方价 1x');
  });

  test('orders video models with MiniMax H3 BeefTV, HappyWan, Wan3, Kling, then Seedance', () => {
    const { video } = splitPricingRows([
      { model_name: 'wan3.0-video', display_kind: 'video' },
      { model_name: 'wan3.0-video-prime', display_kind: 'video' },
      { model_name: 'kling-4.5-preview', display_kind: 'video' },
      { model_name: 'kling-video-v3', display_kind: 'video' },
      { model_name: 'minimax-h3-max-turbo', display_kind: 'video' },
      { model_name: 'seedance-2.5', display_kind: 'video' },
      { model_name: 'seedance-2.0', display_kind: 'video' },
      { model_name: 'seedance-2.0-mini', display_kind: 'video' },
      { model_name: 'minimax-h3', display_kind: 'video' },
      { model_name: 'happywan-prime', display_kind: 'video' },
      { model_name: 'happywan', display_kind: 'video' },
      { model_name: 'seedance-2.0-fast', display_kind: 'video' },
      { model_name: 'minimax-h3-beeftv', display_kind: 'video' },
      { model_name: 'minimax-h3-max', display_kind: 'video' },
    ]);

    expect(video.map((row) => row.model_name)).toEqual([
      'minimax-h3-beeftv',
      'happywan',
      'happywan-prime',
      'wan3.0-video',
      'wan3.0-video-prime',
      'kling-4.5-preview',
      'kling-video-v3',
      'seedance-2.5',
      'seedance-2.0-fast',
      'seedance-2.0-mini',
      'seedance-2.0',
      'minimax-h3',
      'minimax-h3-max',
      'minimax-h3-max-turbo',
    ]);
  });

  test('hides zero-valued video reference and audio token fields from backend catalog', () => {
    expect(
      videoPricingResolutions([
        {
          per_second_cny: { '720p': 0.9 },
          video_input_per_second_cny: { '720p': 0, '1080p': 0 },
        },
      ]),
    ).toEqual(['720p']);

    const html = renderToStaticMarkup(
      <GlobalPricingView
        loading={false}
        error={false}
        rows={[
          {
            model_name: 'kling-video-v3',
            mode: 'per_request',
            per_second_cny: { '720p': 0.9 },
            video_input_per_second_cny: { '720p': 0 },
            reference_image_cny: 0,
            display_kind: 'video',
          },
          {
            model_name: 'minimax-h3',
            mode: 'per_request',
            per_second_cny: { '480p': 0.508605 },
            video_input_per_second_cny: { '480p': 0 },
            reference_image_cny: 0.813768,
            display_kind: 'video',
          },
          {
            model_name: 'hy-asr-3.0-preview',
            mode: 'tokens',
            input_cny: 13.2,
            output_cny: 0,
            cache_read_cny: 0,
            cache_write_cny: 0,
            display_kind: 'audio',
          },
        ]}
      />,
    );

    expect(html).toContain('workspace-pricing-page beeftv-workspace');
    expect(html).not.toContain('免费');
    expect(html).not.toContain('参考视频输入');
    expect(html).not.toContain('workspace-pricing-section-note');
    const dom = new JSDOM(html);
    const videoBodies = [...dom.window.document.querySelectorAll('[aria-label="视频模型价格"] tbody')];
    const h3Body = videoBodies.find((el) => el.textContent.includes('minimax-h3'));
    const klingBody = videoBodies.find((el) => el.textContent.includes('kling-video-v3'));
    expect(h3Body?.textContent).toContain('参考图片');
    expect(h3Body?.textContent).toContain('¥0.81');
    expect(klingBody?.textContent).not.toContain('参考图片');
    const asrSlice = html.slice(html.indexOf('hy-asr-3.0-preview'));
    expect(asrSlice).toContain('输入');
    expect(asrSlice).toContain('¥13.2');
    expect(asrSlice).not.toContain('输出');
    expect(asrSlice).not.toContain('缓存读取');
  });

  test('converts token-billed Seedance video models to exact per-second prices using the shared 16:9 24fps formula', () => {
    const miniRow = {
      model_name: 'seedance-2.0-mini',
      display_kind: 'video',
      mode: 'video_tokens',
      video_token_rates: [
        { resolution: '480p', output_cny: 11.5, input_cny: 8 },
        { resolution: '720p', output_cny: 12, input_cny: 8 },
      ],
      video_official: [
        { resolution: '480p', output_ratio: 0.5, input_ratio: 0.57 },
      ],
    };
    const items = videoPriceItems(miniRow);
    expect(items.map(({ spec, project, unit }) => [spec, project, unit])).toEqual([
      ['480p', '无参考视频', '秒'],
      ['480p', '有参考视频', '秒'],
      ['720p', '无参考视频', '秒'],
      ['720p', '有参考视频', '秒'],
    ]);
    expect(items[0].value).toBeCloseTo((11.5 * 10044) / 1_000_000, 10);
    expect(items[1].value).toBeCloseTo((8 * 10044) / 1_000_000, 10);
    expect(items[2].value).toBeCloseTo((12 * 21600) / 1_000_000, 10);
    expect(items[3].value).toBeCloseTo((8 * 21600) / 1_000_000, 10);

    const dom = new JSDOM(
      renderToStaticMarkup(
        <GlobalPricingView
          loading={false}
          error={false}
          rows={[
            miniRow,
            {
              model_name: 'seedance-2.0',
              display_kind: 'video',
              mode: 'video_tokens',
              video_token_rates: [
                { resolution: '720p', output_cny: 46, input_cny: 28 },
                { resolution: '1080p', output_cny: 51, input_cny: 31 },
                { resolution: '4k', output_cny: 26, input_cny: 16 },
              ],
            },
          ]}
        />,
      ),
    );
    const videoTable = dom.window.document.querySelector('[aria-label="视频模型价格"]');
    const rowsText = [...videoTable.querySelectorAll('tbody tr')].map(tr =>
      [...tr.querySelectorAll('td')]
        .filter(td => !td.classList.contains('workspace-pricing-comparison-cell'))
        .map(td => td.textContent),
    );
    expect(rowsText).toEqual([
      ['¥0.12', '秒', '480p', '无参考视频'],
      ['¥0.08', '秒', '480p', '有参考视频'],
      ['¥0.26', '秒', '720p', '无参考视频'],
      ['¥0.17', '秒', '720p', '有参考视频'],
      ['¥0.99', '秒', '720p', '无参考视频'],
      ['¥0.6', '秒', '720p', '有参考视频'],
      ['¥2.48', '秒', '1080p', '无参考视频'],
      ['¥1.51', '秒', '1080p', '有参考视频'],
      ['¥5.05', '秒', '4k', '无参考视频'],
      ['¥3.11', '秒', '4k', '有参考视频'],
    ]);
    expect(videoTable.textContent).not.toContain('百万 Token');
    const moneyCells = [...videoTable.querySelectorAll('.workspace-pricing-money')];
    expect(moneyCells[0].getAttribute('title')).toContain('¥11.5 / 百万 Token');
    expect(moneyCells[1].getAttribute('title')).toContain('¥8 / 百万 Token');
    expect(moneyCells[1].getAttribute('title')).toContain('参考视频较短时按最低时长保底');
    const sectionNote = dom.window.document.querySelector('.workspace-pricing-section-note');
    expect(sectionNote?.textContent).toContain('生成与参考视频合并按实际视频 Token 结算');
    expect(sectionNote?.textContent).toContain('总价不低于无参考视频');

    // Fractional token rates (>2 decimals, e.g. 46.123456) are formatted to at most two decimals in the hover tooltip too
    const fractionalDom = new JSDOM(
      renderToStaticMarkup(
        <GlobalPricingView
          loading={false}
          error={false}
          rows={[
            {
              model_name: 'seedance-2.5-portrait',
              display_kind: 'video',
              mode: 'video_tokens',
              video_token_rates: [{ resolution: '720p', output_cny: 88.022572, input_cny: 54.115572 }],
            },
          ]}
        />,
      ),
    );
    const fractionalTitles = [...fractionalDom.window.document.querySelectorAll('.workspace-pricing-money')].map(el => el.getAttribute('title'));
    expect(fractionalTitles[0]).toContain('¥88.02 / 百万 Token');
    expect(fractionalTitles[0]).not.toContain('88.022');
    expect(fractionalTitles[1]).toContain('¥54.12 / 百万 Token');
    expect(fractionalTitles[1]).not.toContain('54.115');

    // 2k (86400 tok/s) converts cleanly to per-second CNY; truly unconfigured resolution (e.g. 8k) renders "—" + "秒" and never mixes in "百万 Token"
    const twoKDom = new JSDOM(
      renderToStaticMarkup(
        <GlobalPricingView
          loading={false}
          error={false}
          rows={[
            {
              model_name: 'seedance-2.5-flash',
              display_kind: 'video',
              mode: 'video_tokens',
              video_token_rates: [{ resolution: '2k', output_cny: 21, input_cny: 13 }],
            },
          ]}
        />,
      ),
    );
    const twoKTable = twoKDom.window.document.querySelector('[aria-label="视频模型价格"]');
    expect(twoKTable.textContent).not.toContain('百万 Token');
    const twoKCells = [...twoKTable.querySelectorAll('tbody tr')].map(tr =>
      [...tr.querySelectorAll('td')]
        .filter(td => !td.classList.contains('workspace-pricing-comparison-cell'))
        .map(td => td.textContent),
    );
    expect(twoKCells).toEqual([
      ['¥1.81', '秒', '2k', '无参考视频'],
      ['¥1.12', '秒', '2k', '有参考视频'],
    ]);

    const unknownResDom = new JSDOM(
      renderToStaticMarkup(
        <GlobalPricingView
          loading={false}
          error={false}
          rows={[
            {
              model_name: 'seedance-2.0-custom',
              display_kind: 'video',
              mode: 'video_tokens',
              video_token_rates: [{ resolution: '8k', output_cny: 30, input_cny: 18 }],
            },
          ]}
        />,
      ),
    );
    const unknownTable = unknownResDom.window.document.querySelector('[aria-label="视频模型价格"]');
    expect(unknownTable.textContent).not.toContain('百万 Token');
    const unknownCells = [...unknownTable.querySelectorAll('tbody tr')].map(tr =>
      [...tr.querySelectorAll('td')]
        .filter(td => !td.classList.contains('workspace-pricing-comparison-cell'))
        .map(td => td.textContent),
    );
    expect(unknownCells).toEqual([
      ['—', '秒', '8k', '无参考视频'],
      ['—', '秒', '8k', '有参考视频'],
    ]);
  });

  test('moves video erase, privacy blur, and enhancement models out of video models into a bottom media processing section with Chinese feature names only', () => {
    const dom = new JSDOM(
      renderToStaticMarkup(
        <GlobalPricingView
          loading={false}
          error={false}
          rows={[
            {
              model_name: 'seedance-2.0',
              display_kind: 'video',
              mode: 'video_tokens',
              video_token_rates: [{ resolution: '720p', output_cny: 46, input_cny: 28 }],
            },
            {
              model_name: 'deepseek-v4.1-flash',
              display_kind: 'text',
              mode: 'tokens',
              input_cny: 1,
              output_cny: 2,
              cache_read_cny: 0.2,
              cache_write_cny: 0,
            },
            {
              model_name: 'tencent-video-enhance-real',
              display_kind: 'video',
              mode: 'per_request',
              per_second_cny: { '720p': 0.0233166, '1080p': 0.0515833, '2k': 0.0936666, '4k': 0.2073333 },
            },
            {
              model_name: 'tencent-video-enhance-anime',
              display_kind: 'video',
              mode: 'per_request',
              per_second_cny: { '720p': 0.0233166, '1080p': 0.0515833, '2k': 0.0936666, '4k': 0.2073333 },
            },
            {
              model_name: 'tencent-video-enhance-seedance2',
              display_kind: 'video',
              mode: 'per_request',
              per_second_cny: { '720p': 0.0233166, '1080p': 0.0515833, '2k': 0.0936666, '4k': 0.2073333 },
            },
            {
              model_name: 'tencent-video-restore',
              display_kind: 'video',
              mode: 'per_request',
              per_second_cny: { '720p': 0.0433166, '1080p': 0.0965833, '2k': 0.1736666, '4k': 0.3873333 },
            },
            {
              model_name: 'video-subtitle-erase',
              display_kind: 'video',
              mode: 'per_request',
              per_second_cny: { '720p': 0.025, '1080p': 0.05, '2k': 0.1, '4k': 0.1 },
            },
            {
              model_name: 'video-subtitle-erase-mega',
              display_kind: 'video',
              mode: 'per_request',
              per_second_cny: { '720p': 0.5, '1080p': 1.25, '2k': 1.25, '4k': 1.25 },
            },
            {
              model_name: 'video-watermark-erase',
              display_kind: 'video',
              mode: 'per_request',
              per_second_cny: { '720p': 0.025, '1080p': 0.05, '2k': 0.1, '4k': 0.1 },
            },
            {
              model_name: 'video-privacy-protect',
              display_kind: 'video',
              mode: 'per_request',
              per_second_cny: { '720p': 0.0166666, '1080p': 0.0333333, '2k': 0.0666666, '4k': 0.0666666 },
            },
          ]}
        />,
      ),
    );
    const headings = [...dom.window.document.querySelectorAll('.workspace-pricing-heading')].map(el => el.textContent);
    expect(headings).toEqual(['视频模型', '文本模型', '媒体处理']);

    const videoTable = dom.window.document.querySelector('[aria-label="视频模型价格"]');
    expect(videoTable.textContent).toContain('Seedance 2.0');
    expect(videoTable.textContent).not.toContain('subtitle-erase');
    expect(videoTable.textContent).not.toContain('tencent-video');

    const mediaTable = dom.window.document.querySelector('[aria-label="媒体处理价格"]');
    expect([...mediaTable.querySelectorAll('thead th')].map(th => th.textContent)).toEqual([
      '功能',
      '单价',
      '单位',
      '分辨率',
      '计费项目',
      '相对官方价格',
    ]);
    expect([...mediaTable.querySelectorAll('tbody th strong')].map(el => el.textContent)).toEqual([
      '视频去字幕（标准无痕）',
      '视频去字幕（大模型精擦）',
      '视频去水印',
      '隐私打码',
      '视频画质增强',
      '老片画质修复',
    ]);
    expect(mediaTable.innerHTML).not.toContain('tencent-video-');
    expect(mediaTable.innerHTML).not.toContain('video-subtitle-erase');
    expect(mediaTable.innerHTML).not.toContain('video-watermark-erase');
    expect(mediaTable.innerHTML).not.toContain('video-privacy-protect');
    expect(mediaTable.textContent).not.toContain('视频生成');
    expect(mediaTable.textContent).toContain('通用实拍 / 动漫短剧 / AI 生成视频');

    // When enhance variants have differing official discount ratios, they do not merge into a misleading shared discount cell
    const splitEnhanceDom = new JSDOM(
      renderToStaticMarkup(
        <GlobalPricingView
          loading={false}
          error={false}
          rows={[
            {
              model_name: 'tencent-video-enhance-real',
              display_kind: 'video',
              mode: 'per_request',
              per_second_cny: { '720p': 0.0233166 },
              video_official: [{ resolution: '720p', output_ratio: 0.5 }],
            },
            {
              model_name: 'tencent-video-enhance-anime',
              display_kind: 'video',
              mode: 'per_request',
              per_second_cny: { '720p': 0.0233166 },
              video_official: [{ resolution: '720p', output_ratio: 0.8 }],
            },
          ]}
        />,
      ),
    );
    const splitMediaTable = splitEnhanceDom.window.document.querySelector('[aria-label="媒体处理价格"]');
    expect([...splitMediaTable.querySelectorAll('tbody th strong')].map(el => el.textContent)).toEqual([
      '通用实拍增强',
      '动漫短剧增强',
    ]);
    expect([...splitMediaTable.querySelectorAll('.workspace-pricing-comparison')].map(el => el.textContent)).toEqual([
      '官方 5 折',
      '官方 8 折',
    ]);
  });

  test('renders web search and web fetch in a dedicated 联网搜索 section with per-request CNY rates', () => {
    const dom = new JSDOM(
      renderToStaticMarkup(
        <GlobalPricingView
          loading={false}
          error={false}
          rows={[
            {
              model_name: 'deepseek-v4.1-flash',
              display_kind: 'text',
              input_cny: 1,
              output_cny: 4,
            },
            {
              model_name: 'beeftv-web-fetch',
              display_kind: 'web_tools',
              mode: 'per_request',
              unit: 'request',
              per_request_cny: 0.05,
            },
            {
              model_name: 'beeftv-web-search',
              display_kind: 'web_tools',
              mode: 'per_request',
              unit: 'request',
              per_request_cny: 0.2,
            },
          ]}
        />,
      ),
    );
    const headings = [...dom.window.document.querySelectorAll('.workspace-pricing-heading')].map(el => el.textContent);
    expect(headings).toEqual(['文本模型', '联网搜索']);

    const webTable = dom.window.document.querySelector('[aria-label="联网搜索价格"]');
    expect(webTable).toBeTruthy();
    expect([...webTable.querySelectorAll('thead th')].map(th => th.textContent)).toEqual([
      '功能',
      '单价',
      '单位',
      '计费项目',
      '相对官方价格',
    ]);
    expect([...webTable.querySelectorAll('tbody th strong')].map(el => el.textContent)).toEqual([
      '联网搜索',
      '网页读取',
    ]);
    const rows = [...webTable.querySelectorAll('tbody tr')].map(tr => tr.textContent);
    expect(rows[0]).toContain('联网搜索¥0.2次实时网页搜索与摘要—');
    expect(rows[1]).toContain('网页读取¥0.05次公开网页正文提取—');
    expect(webTable.innerHTML).not.toContain('beeftv-web-search');
    expect(webTable.innerHTML).not.toContain('beeftv-web-fetch');
  });

  test('renders inline copy buttons for models matching their ID, distinct copyable ID for Seedance, and exact-decimal hover tooltips only when rounded', () => {
    expect(exactPriceText(0.0237349)).toBe('精确单价：¥0.0237349（实际按精确小数结算）');
    expect(exactPriceText(0.00542512)).toBe('精确单价：¥0.00542512（实际按精确小数结算）');
    expect(exactPriceText(0.35)).toBeNull();
    expect(exactPriceText(1.62)).toBeNull();
    expect(exactPriceText(0)).toBeNull();
    expect(exactPriceText(null)).toBeNull();

    const dom = new JSDOM(
      renderToStaticMarkup(
        <GlobalPricingView
          loading={false}
          error={false}
          rows={[
            {
              model_name: 'seedance-2.0',
              display_kind: 'video',
              mode: 'video_tokens',
              video_token_rates: [{ resolution: '720p', output_cny: 46 }],
            },
            {
              model_name: 'gpt-image-2.5',
              display_kind: 'image',
              mode: 'per_request',
              per_request_cny: 0.4,
            },
            {
              model_name: 'deepseek-v4.1-flash',
              display_kind: 'text',
              mode: 'tokens',
              input_cny: 1,
              output_cny: 2.3456,
              cache_read_cny: 0.2,
              cache_write_cny: 0,
            },
          ]}
        />,
      ),
    );

    const videoTable = dom.window.document.querySelector('[aria-label="视频模型价格"]');
    expect(videoTable.querySelector('.workspace-pricing-model strong').textContent).toBe('Seedance 2.0');
    expect(videoTable.querySelector('.workspace-pricing-model-id').textContent).toBe('seedance-2.0');

    const imgTable = dom.window.document.querySelector('[aria-label="图像模型价格"]');
    expect(imgTable.querySelector('.workspace-pricing-model-id')).toBeNull();
    expect(imgTable.querySelector('.workspace-pricing-copy-btn')?.getAttribute('aria-label')).toBe('复制模型 ID gpt-image-2.5');
    expect(imgTable.querySelector('.workspace-pricing-money').getAttribute('title')).toBeNull();

    const textTable = dom.window.document.querySelector('[aria-label="文本模型价格"]');
    expect(textTable.querySelector('.workspace-pricing-copy-btn')?.getAttribute('aria-label')).toBe('复制模型 ID deepseek-v4.1-flash');
    const textPrices = [...textTable.querySelectorAll('.workspace-pricing-money')];
    expect(textPrices[0].getAttribute('title')).toBeNull();
    expect(textPrices[1].getAttribute('title')).toBe('精确单价：¥2.3456（实际按精确小数结算）');
  });

  test('keeps model prices visible without an API parameters drawer', () => {
    const capabilities = {
      'dola-seedream-5-5-261028': {
        image_capabilities: {
          size: { parameter: 'size', values: ['1K', '1.5K', '2K'], default: '2K', allowCustom: true },
          references: { maxImages: 10, maskSupported: false },
          transparentBackground: { supported: true, default: false },
          outputFormat: { supported: true, values: ['png', 'jpeg'], default: 'png' },
          directDelivery: { supported: true },
          maxOutputs: 1,
          controls: {
            layer_decomposition: { type: 'boolean', default: false },
            'layer_decomposition_options.max_images': {
              type: 'integer',
              min: 2,
              max: 100,
              step: 1,
              default: 30,
              visible_when: { layer_decomposition: true },
            },
            'layer_decomposition_options.text_recognition': {
              type: 'boolean',
              default: true,
              visible_when: { layer_decomposition: true },
            },
            'optimize_prompt_options.mode': { type: 'string', enum: ['standard'], default: 'standard' },
            watermark: { type: 'boolean', default: false },
          },
        },
      },
      'dola-seedream-5-0-pro-260628': {
        image_capabilities: {
          size: { parameter: 'size', values: ['1K', '1.5K', '2K'], default: '2K', allowCustom: true },
          references: { maxImages: 10, maskSupported: false },
          transparentBackground: { supported: true, default: false },
          outputFormat: { supported: true, values: ['png', 'jpeg'], default: 'png' },
          directDelivery: { supported: true },
          maxOutputs: 1,
          controls: {
            layer_decomposition: { type: 'boolean', default: false },
            'optimize_prompt_options.mode': { type: 'string', enum: ['standard', 'fast'], default: 'standard' },
            watermark: { type: 'boolean', default: false },
          },
        },
      },
      'seedance-2.0': {
        video_capabilities: {
          operations: ['text_to_video', 'image_to_video', 'reference_to_video'],
          defaultOperation: 'text_to_video',
          resolutions: ['480p', '720p', '1080p'],
          defaultResolution: '720p',
          ratios: ['16:9', '9:16', 'adaptive'],
          defaultRatio: '16:9',
          duration: { values: [-1, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15], default: 5 },
          references: { maxImages: 9, maxVideos: 3, maxVideoDurationSeconds: 15 },
          generateAudio: { supported: true, default: true },
        },
      },
      'speech-demo-tts': {
        media_capabilities: {
          audio: {
            operations: ['synthesize'],
            prompt_max_chars: 10000,
            output_formats: ['mp3'],
            controls: {
              voice: { type: 'string', required: true },
              speed: { type: 'number', min: 0.5, max: 2, default: 1 },
            },
          },
        },
      },
      'video-watermark-erase': {
        media_capabilities: {
          video: {
            operations: ['watermark_erase'],
            controls: { watermark_model: { type: 'string', enum: ['advanced', 'basic'], default: 'advanced' } },
          },
        },
      },
    };

    const specs55 = buildModelParameterSpecs('dola-seedream-5-5-261028', capabilities['dola-seedream-5-5-261028']);
    expect(specs55.asyncEndpoint).toBe('POST /v1/media/tasks');
    expect(specs55.examples).toHaveLength(3);
    expect(specs55.examples[1].payload.layer_decomposition).toBe(true);
    expect(specs55.examples[1].payload.layer_decomposition_options).toEqual({
      max_images: 10,
      text_recognition: true,
    });
    expect(specs55.examples[2].id).toBe('async');
    expect(specs55.examples[2].payload.media_type).toBe('image');
    expect(specs55.examples[2].payload.async).toBe(true);

    const specsPro = buildModelParameterSpecs('dola-seedream-5-0-pro-260628', capabilities['dola-seedream-5-0-pro-260628']);
    expect(specsPro.examples).toHaveLength(3);
    expect(specsPro.examples[1].payload.layer_decomposition).toBe(true);
    expect(specsPro.examples[1].payload.layer_decomposition_options).toBeUndefined();
    expect(specsPro.examples[2].payload.async).toBe(true);
    const proLayerRow = specsPro.rows.find((r) => r.field === 'layer_decomposition');
    expect(proLayerRow?.note).toContain('不支持传 layer_decomposition_options');

    const specsSeedance20 = buildModelParameterSpecs('seedance-2.0', capabilities['seedance-2.0']);
    expect(specsSeedance20.rows.find((r) => r.field === 'options.delivery / X-Beeftv-Video-Delivery')).toBeUndefined();

    const specsSeedanceFast = buildModelParameterSpecs('seedance-2.0-fast', {
      video_capabilities: {
        ...capabilities['seedance-2.0'].video_capabilities,
        directDelivery: { supported: true },
      },
    });
    expect(specsSeedanceFast.rows.find((r) => r.field === 'options.delivery / X-Beeftv-Video-Delivery')).toBeUndefined();

    const specsImageWithDirect = buildModelParameterSpecs('dola-seedream-5-5-261028', {
      image_capabilities: {
        ...capabilities['dola-seedream-5-5-261028'].image_capabilities,
        directDelivery: { supported: true },
      },
    });
    expect(specsImageWithDirect.rows.find((r) => r.field === 'options.delivery / X-Beeftv-Image-Delivery')).toBeUndefined();

    const dom = new JSDOM(
      renderToStaticMarkup(
        <GlobalPricingView
          loading={false}
          error={false}
          capabilities={capabilities}
          rows={[
            ...PREVIEW_IMAGE_PRICES.filter((r) =>
              ['dola-seedream-5-5-261028', 'dola-seedream-5-0-pro-260628', 'gpt-image-2.5'].includes(r.model_name),
            ),
            {
              model_name: 'seedance-2.0',
              display_kind: 'video',
              mode: 'video_tokens',
              video_token_rates: [{ resolution: '720p', output_cny: 46 }],
            },
            {
              model_name: 'speech-demo-tts',
              display_kind: 'audio',
              mode: 'per_request',
              per_request_cny: 0.2,
            },
            {
              model_name: 'video-watermark-erase',
              display_kind: 'video',
              mode: 'per_request',
              per_second_cny: { '720p': 0.025 },
            },
          ]}
        />,
      ),
    );

    const imgTable = dom.window.document.querySelector('[aria-label="图像模型价格"]');
    expect(imgTable.textContent).toContain('dola-seedream-5-5-261028');
    expect(imgTable.textContent).not.toContain('接口参数');

    const videoTable = dom.window.document.querySelector('[aria-label="视频模型价格"]');
    expect(videoTable.textContent).toContain('seedance-2.0');
    expect(videoTable.querySelector('.workspace-pricing-details-row')).toBeNull();

    const upscaleSpecs = buildModelParameterSpecs('topaz-standard-v2', {
      media_capabilities: {
        upscale: {
          operations: ['upscale'],
          reference_kinds: ['image'],
          output_formats: ['png', 'jpeg'],
          controls: { upscale_factor: { type: 'number', min: 1, max: 4, default: 2 } },
        },
      },
    });
    expect(upscaleSpecs.examples[0].payload.input.references).toEqual([
      { kind: 'image', role: 'source', url: 'https://example.com/input.png' },
    ]);

    const audioRefSpecs = buildModelParameterSpecs('seed-audio-1.0', {
      media_capabilities: {
        audio: {
          operations: ['synthesize'],
          reference_kinds: ['audio'],
          controls: { voice: { type: 'string', required: true } },
        },
      },
    });
    expect(audioRefSpecs.examples[0].payload.input.references).toEqual([
      { kind: 'audio', role: 'reference', url: 'https://example.com/input.mp3' },
    ]);

    const mattingSpecs = buildModelParameterSpecs('birefnet-beeftv', {
      image_capabilities: {
        references: { maxImages: 1, maskSupported: false },
        size: { parameter: 'none', values: [], default: '', allowCustom: false },
        transparentBackground: { supported: true, default: false },
        maxOutputs: 1,
      },
    });
    expect(mattingSpecs.endpoint).toBe('POST /v1/images/edits');
    expect(mattingSpecs.rows.some((r) => r.field === 'background')).toBe(false);
    expect(mattingSpecs.rows.find((r) => r.field === 'image')?.values).toBe('恰好 1 张（必填）');
    expect(mattingSpecs.rows.some((r) => r.field === 'operation（异步任务）')).toBe(true);
    expect(mattingSpecs.examples.find((e) => e.id === 'async')?.payload.operation).toBe('edit');

    const bg55Specs = buildModelParameterSpecs('dola-seedream-5-5-261028', {
      image_capabilities: {
        references: { maxImages: 10, maskSupported: false },
        size: { parameter: 'size', values: ['1K', '1.5K', '2K'], default: '2K', allowCustom: true },
        background: { supported: true, values: ['auto', 'transparent', 'opaque'], default: 'auto' },
        outputFormat: { supported: true, values: ['png', 'jpeg'], default: 'png' },
        maxOutputs: 1,
      },
    });
    expect(bg55Specs.rows.find((r) => r.field === 'background')?.values).toContain('auto / transparent / opaque');
    expect(bg55Specs.examples.find((e) => e.id === 'transparent')?.payload.background).toBe('transparent');

    const audioTable = dom.window.document.querySelector('[aria-label="音频模型价格"]');
    expect(audioTable.textContent).toContain('speech-demo-tts');
    expect(audioTable.querySelector('.workspace-pricing-details-row')).toBeNull();

    // Media processing keeps Chinese feature names only and never exposes internal model IDs or API drawers.
    const mediaTable = dom.window.document.querySelector('[aria-label="媒体处理价格"]');
    expect(mediaTable.querySelector('details.workspace-model-params-details')).toBeNull();
    expect(mediaTable.querySelector('.workspace-pricing-model-caps')).toBeNull();
    expect(mediaTable.innerHTML).not.toContain('video-watermark-erase');
  });

  test('renders scannable capability tags, tier+pixel limits, and filters by capability', () => {
    const capabilities = {
      'dola-seedream-5-5-261028': {
        image_capabilities: {
          size: { parameter: 'size', values: ['1K', '1.5K', '2K'], tiers: ['1K', '1.5K', '2K'], default: '2K', allowCustom: true, minPixels: 921600, maxPixels: 4624220 },
          references: { maxImages: 10, maskSupported: false },
          transparentBackground: { supported: true, default: false },
          maxOutputs: 1,
          controls: { layer_decomposition: { type: 'boolean', default: false } },
        },
      },
      'seedream-5-0-260128': {
        image_capabilities: {
          size: { parameter: 'size', values: ['2K', '3K', '4K'], tiers: ['2K', '3K', '4K'], default: '2K', allowCustom: true, minPixels: 3686400, maxPixels: 16777216 },
          references: { maxImages: 14, maskSupported: false },
          sequentialGeneration: { supported: true, default: false },
          maxOutputs: 15,
        },
      },
      'gpt-image-2.5': {
        image_capabilities: {
          size: {
            parameter: 'size',
            values: ['1024x1024', '1536x864', '864x1536', '2048x2048', '2560x1440', '2880x2880', '3840x2160'],
            tiers: ['1K', '2K', '4K'],
            default: '1024x1024',
            allowCustom: true,
            minPixels: 655360,
            maxPixels: 8294400,
          },
          references: { maxImages: 16, maskSupported: true },
          transparentBackground: { supported: true, default: false },
          maxOutputs: 8,
        },
      },
      'hy-image-v3': {
        image_capabilities: {
          size: {
            parameter: 'size',
            values: ['1024x1024', '1280x720', '720x1280', '1024x768', '768x1024', '1152x768', '768x1152'],
            tiers: ['1K'],
            default: '1024x1024',
            allowCustom: true,
            minPixels: 262144,
            maxPixels: 1048576,
          },
          references: { maxImages: 3, maskSupported: false },
          maxOutputs: 1,
        },
      },
      'seedance-2.0': {
        video_capabilities: {
          resolutions: ['480p', '720p', '1080p'],
          generateAudio: { supported: true, default: true },
          references: { maxVideos: 3 },
        },
      },
    };

    const gpt25Specs = buildModelParameterSpecs('gpt-image-2.5', capabilities['gpt-image-2.5']);
    const gpt25SizeRow = gpt25Specs.rows.find((row) => row.field === 'size');
    expect(gpt25SizeRow?.values).toBe('1K / 2K / 4K（共 7 个预设） · 默认 1024x1024');
    expect(gpt25SizeRow?.note).toContain('65.5万–829.4万像素');

    const hySummary = summarizeModelCapabilities(capabilities['hy-image-v3']);
    expect(hySummary.tags.map((item) => item.label)).toEqual(['最高 1K', '参考图 ≤3']);
    expect(hySummary.flags.image4k).toBe(false);

    // Numeric video resolution ranking handles 768p (e.g. MiniMax H3) and 4k accurately.
    const h3BeefSummary = summarizeModelCapabilities({ video_capabilities: { resolutions: ['480p', '768p'] } });
    expect(h3BeefSummary.tags.map((item) => item.label)).toEqual(['最高 768p']);
    expect(h3BeefSummary.flags.video1080pPlus).toBe(false);

    const h3Only768Summary = summarizeModelCapabilities({ video_capabilities: { resolutions: ['768p'] } });
    expect(h3Only768Summary.tags.map((item) => item.label)).toEqual(['最高 768p']);

    const h34kSummary = summarizeModelCapabilities({ video_capabilities: { resolutions: ['480p', '768p', '2k', '4k'] } });
    expect(h34kSummary.tags.map((item) => item.label)).toEqual(['最高 4K']);
    expect(h34kSummary.flags.video1080pPlus).toBe(true);

    const rows = [
      ...PREVIEW_IMAGE_PRICES.filter((r) => ['dola-seedream-5-5-261028', 'seedream-5-0-260128', 'gpt-image-2.5'].includes(r.model_name)),
      { model_name: 'hy-image-v3', display_kind: 'image', mode: 'per_request', unit: 'image', per_request_cny: 0.25 },
      { model_name: 'seedance-2.0', display_kind: 'video', mode: 'video_tokens', video_token_rates: [{ resolution: '1080p', output_cny: 51 }] },
      { model_name: 'video-watermark-erase', display_kind: 'video', mode: 'per_request', per_second_cny: { '720p': 0.025 } },
    ];

    const allDom = new JSDOM(renderToStaticMarkup(
      <GlobalPricingView loading={false} error={false} rows={rows} capabilities={capabilities} />,
    ));
    const filterButtons = [...allDom.window.document.querySelectorAll('.workspace-pricing-filter-btn')].map((btn) => btn.textContent);
    expect(filterButtons).toEqual(['图像模型4', '视频模型1', '3D 模型0', '音频模型0', '文本模型0', '4K 图像2', '1080P+ 视频1', '超分模型0', '媒体处理模型1']);
    expect(allDom.window.document.querySelector('[aria-label="图像模型价格"]').textContent).toContain('最高 4K');
    expect(allDom.window.document.querySelector('[aria-label="图像模型价格"]').textContent).toContain('最高 2K');
    expect(allDom.window.document.querySelector('[aria-label="图像模型价格"]').textContent).toContain('最高 1K');
    expect(allDom.window.document.querySelector('[aria-label="视频模型价格"]').textContent).toContain('最高 1080p');
    expect(allDom.window.document.querySelector('[aria-label="视频模型价格"]').textContent).toContain('原生配音');

    const filtered4kDom = new JSDOM(renderToStaticMarkup(
      <GlobalPricingView loading={false} error={false} rows={rows} capabilities={capabilities} initialFilter='image4k' />,
    ));
    expect(filtered4kDom.window.document.querySelector('[aria-label="视频模型价格"]')).toBeNull();
    const filteredImgText = filtered4kDom.window.document.querySelector('[aria-label="图像模型价格"]').textContent;
    expect(filteredImgText).toContain('seedream-5-0-260128');
    expect(filteredImgText).toContain('gpt-image-2.5');
    expect(filteredImgText).not.toContain('dola-seedream-5-5-261028');
    expect(filteredImgText).not.toContain('hy-image-v3');
  });

  test('puts minimax-h3-beeftv first in video models, groups upscale models under 超分模型, and moves birefnet-beeftv to 媒体处理', () => {
    const rows = [
      {
        model_name: 'seedance-2.0-fast',
        display_kind: 'video',
        mode: 'video_tokens',
        video_token_rates: [{ resolution: '720p', output_cny: 36 }],
      },
      {
        model_name: 'minimax-h3',
        display_kind: 'video',
        mode: 'per_request',
        per_second_cny: { '480p': 0.508605, '768p': 0.610326 },
        video_official: [
          { resolution: '480p', output_ratio: 1.5 },
          { resolution: '768p', output_ratio: 1.5 },
        ],
        official_source: 'https://fal.ai/models/fal-ai/minimax/hailuo-02/standard/image-to-video',
      },
      {
        model_name: 'minimax-h3-beeftv',
        display_kind: 'video',
        mode: 'per_request',
        per_second_cny: { '480p': 0.05, '768p': 0.08, '1080p': 0.3 },
        video_official: [
          { resolution: '768p', output_ratio: 0.19661 },
          { resolution: '480p', output_ratio: 0.14746 },
        ],
        official_source: 'https://fal.ai/models/fal-ai/minimax/hailuo-02/standard/image-to-video',
      },
      {
        model_name: 'flashvsr-plus-beeftv',
        display_kind: 'upscale',
        mode: 'per_request',
        per_second_cny: { '1080p': 0.05, '2k': 0.08, '4k': 0.15 },
        pricing_note: '自部署视频超分，按输出分辨率档位（1080p / 2K / 4K）与视频时长固定人民币秒价结算，最长 60 秒。',
        video_official: [
          { resolution: '1080p', output_ratio: 0.2963 },
          { resolution: '2k', output_ratio: 0.2666 },
          { resolution: '4k', output_ratio: 0.2222 },
        ],
        official_source: 'https://fal.ai/models/fal-ai/flashvsr/upscale/video',
      },
      {
        model_name: 'seedvr2-beeftv',
        display_kind: 'upscale',
        mode: 'per_request',
        unit: 'image',
        per_request_cny: 0.08,
        pricing_note: '自部署单步扩散图片超分，按张固定人民币计费。',
      },
      {
        model_name: 'topaz-proteus',
        display_kind: 'upscale',
        mode: 'per_request',
        invoice_billing: { media_type: 'video', reservation_cny: 27.13 },
      },
      {
        model_name: 'topaz-standard-v2',
        display_kind: 'upscale',
        mode: 'per_request',
        invoice_billing: { media_type: 'image', reservation_cny: 0.81 },
      },
      {
        model_name: 'birefnet-beeftv',
        display_kind: 'media_processing',
        mode: 'per_request',
        unit: 'image',
        per_request_cny: 0.02,
      },
      {
        model_name: 'video-depth-anything-small-beeftv',
        display_kind: 'media_processing',
        mode: 'per_request',
        unit: 'second',
        per_request_cny: 0.02,
      },
      {
        model_name: 'seed-audio-1.5',
        display_kind: 'audio',
        mode: 'per_request',
        unit: 'minute',
        per_request_cny: 1.01721,
        official_price_ratios: { 每分钟: 1 },
      },
    ];

    const split = splitPricingRows(rows);
    expect(split.video.map((r) => r.model_name)).toEqual([
      'minimax-h3-beeftv',
      'seedance-2.0-fast',
      'minimax-h3',
    ]);
    expect(split.upscale.map((r) => r.model_name)).toEqual([
      'flashvsr-plus-beeftv',
      'seedvr2-beeftv',
      'topaz-proteus',
      'topaz-standard-v2',
    ]);
    expect(split.mediaProcessing.map((e) => e.key)).toEqual([
      'birefnet-beeftv',
      'video-depth-anything-small-beeftv',
    ]);

    const capabilities = {
      'flashvsr-plus-beeftv': {
        media_capabilities: {
          upscale: {
            reference_kinds: ['video'],
            output_formats: ['mp4'],
            controls: { upscale_factor: { type: 'number', min: 1, max: 4, default: 2 } },
          },
        },
      },
      'seedvr2-beeftv': {
        media_capabilities: {
          upscale: {
            reference_kinds: ['image'],
            output_formats: ['png', 'jpeg'],
            controls: { upscale_factor: { type: 'number', min: 1, max: 4, default: 2 } },
          },
        },
      },
    };
    const dom = new JSDOM(renderToStaticMarkup(
      <GlobalPricingView loading={false} error={false} rows={rows} capabilities={capabilities} />,
    ));
    const headings = [...dom.window.document.querySelectorAll('.workspace-pricing-heading')].map((el) => el.textContent);
    expect(headings).toEqual(['视频模型', '音频模型', '超分模型', '媒体处理']);

    const videoTable = dom.window.document.querySelector('[aria-label="视频模型价格"]');
    const videoFirstModel = videoTable.querySelector('tbody th strong').textContent;
    expect(videoFirstModel).toBe('minimax-h3-beeftv');
    const h3BeefSpecs = [...videoTable.querySelectorAll('tbody:first-of-type tr')].map((tr) => tr.querySelectorAll('td')[2]?.textContent);
    expect(h3BeefSpecs).toEqual(['480p', '768p', '1080p']);
    const h3BeefPrices = [...videoTable.querySelectorAll('tbody:first-of-type tr')].map((tr) => tr.querySelectorAll('td')[0]?.textContent);
    expect(h3BeefPrices).toEqual(['¥0.05', '¥0.08', '¥0.3']);
    const h3BeefComparison = videoTable.querySelector('tbody .workspace-pricing-comparison');
    expect(h3BeefComparison.textContent).toBe('官方 1.5–2 折');
    expect(h3BeefComparison.getAttribute('title')).toBe('480p: 官方 1.5 折; 768p: 官方 2 折');
    expect(videoTable.textContent).not.toContain('flashvsr-plus-beeftv');

    const upscaleTable = dom.window.document.querySelector('[aria-label="超分模型价格"]');
    expect([...upscaleTable.querySelectorAll('thead th')].map((th) => th.textContent)).toEqual([
      '模型',
      '单价',
      '单位',
      '规格',
      '计费项目',
      '相对官方价格',
    ]);
    expect(upscaleTable.textContent).toContain('FlashVSR+ 视频超分');
    expect(upscaleTable.textContent).toContain('flashvsr-plus-beeftv');
    expect(upscaleTable.textContent).toContain('官方 2.3–3 折');
    expect(upscaleTable.textContent).toContain('SeedVR2 图片超分');
    expect(upscaleTable.textContent).toContain('¥0.08');
    expect(upscaleTable.textContent).toContain('1–4× 超分');
    expect(upscaleTable.textContent).toContain('视频超分');
    expect(upscaleTable.textContent).toContain('图片超分');
    expect(upscaleTable.textContent).toContain('PNG/JPEG');
    expect(upscaleTable.textContent).toContain('Topaz Proteus');
    expect(upscaleTable.textContent).toContain('按上游实账');
    expect(upscaleTable.textContent).toContain('按实账结算');
    const seedvr2Row = [...upscaleTable.querySelectorAll('tbody')]
      .find((tb) => tb.textContent.includes('seedvr2-beeftv'))
      ?.querySelector('tr');
    expect(seedvr2Row.querySelectorAll('td')[2].textContent).toBe('1–4× 超分');
    const upscaleNotes = [...dom.window.document.querySelectorAll('.workspace-pricing-section-note')].map((el) => el.textContent);
    expect(upscaleNotes).toContain('FlashVSR+ 视频超分：自部署视频超分，按输出分辨率档位（1080p / 2K / 4K）与视频时长固定人民币秒价结算，最长 60 秒。');
    expect(upscaleNotes).toContain('SeedVR2 图片超分：自部署单步扩散图片超分，按张固定人民币计费。');
    const invoiceMoney = [...upscaleTable.querySelectorAll('.workspace-pricing-money')].find((el) => el.textContent === '按实账结算');
    expect(invoiceMoney.getAttribute('title')).toContain('¥27.13');

    const mediaTable = dom.window.document.querySelector('[aria-label="媒体处理价格"]');
    expect(mediaTable.textContent).toContain('BiRefNet 图片抠图');
    expect(mediaTable.textContent).toContain('birefnet-beeftv');
    expect(mediaTable.textContent).toContain('透明底去背景');
    expect(mediaTable.textContent).toContain('Video Depth Anything Small');
    expect(mediaTable.textContent).toContain('video-depth-anything-small-beeftv');
    expect(mediaTable.textContent).toContain('视频深度动作捕捉');

    const audioTable = dom.window.document.querySelector('[aria-label="音频模型价格"]');
    expect(audioTable.textContent).toContain('语音与音效合成');
    expect(audioTable.textContent).toContain('约官方价 1x');
    expect(formatOfficialComparison({ official_price_ratios: { 每分钟: 0.5, 每首: 0.8 } }).title).toBe('每首: 官方 8 折; 每分钟: 官方 5 折');
  });

  test('applies admin display_kind_override, sort_order, display_name, and feature_project overrides', () => {
    const rows = [
      {
        model_name: 'kling-video-v3',
        display_kind: 'video',
        mode: 'per_request',
        per_second_cny: { '720p': 0.9 },
        sort_order: 1,
        display_name: 'Kling V3 精选',
        feature_project: '精选视频生成',
      },
      {
        model_name: 'minimax-h3-beeftv',
        display_kind: 'video',
        mode: 'per_request',
        per_second_cny: { '480p': 0.05 },
        sort_order: 5,
      },
      {
        model_name: 'birefnet-beeftv',
        display_kind: 'image',
        display_kind_override: true,
        mode: 'per_request',
        unit: 'image',
        per_request_cny: 0.02,
        display_name: '自定义抠图',
        feature_project: '透明抠图',
      },
    ];

    const split = splitPricingRows(rows);
    expect(split.video.map((r) => r.model_name)).toEqual(['kling-video-v3', 'minimax-h3-beeftv']);
    expect(split.image.map((r) => r.model_name)).toEqual(['birefnet-beeftv']);
    expect(split.mediaProcessing).toEqual([]);

    const capabilities = {
      'flashvsr-plus-beeftv': {
        media_capabilities: {
          upscale: {
            reference_kinds: ['video'],
            output_formats: ['mp4'],
            controls: { upscale_factor: { type: 'number', min: 1, max: 4, default: 2 } },
          },
        },
      },
      'seedvr2-beeftv': {
        media_capabilities: {
          upscale: {
            reference_kinds: ['image'],
            output_formats: ['png', 'jpeg'],
            controls: { upscale_factor: { type: 'number', min: 1, max: 4, default: 2 } },
          },
        },
      },
    };
    const dom = new JSDOM(renderToStaticMarkup(
      <GlobalPricingView loading={false} error={false} rows={rows} capabilities={capabilities} />,
    ));
    const videoTable = dom.window.document.querySelector('[aria-label="视频模型价格"]');
    expect(videoTable.textContent).toContain('Kling V3 精选');
    expect(videoTable.textContent).toContain('精选视频生成');
    const imageTable = dom.window.document.querySelector('[aria-label="图像模型价格"]');
    expect(imageTable.textContent).toContain('自定义抠图');
    expect(imageTable.textContent).toContain('透明抠图');
  });

  test('renders video depth media-processing row with visible pricing_note and source-role sample', () => {
    const rows = [
      {
        model_name: 'video-depth-anything-small-beeftv',
        display_kind: 'media_processing',
        mode: 'per_request',
        unit: 'second',
        per_request_cny: 0.02,
        pricing_note: '自部署开源深度动作捕捉（最低 ¥0.01），最长 60 秒。',
      },
    ];
    const dom = new JSDOM(
      renderToStaticMarkup(
        <GlobalPricingView loading={false} error={false} rows={rows} />,
      ),
    );
    const mediaTable = dom.window.document.querySelector('[aria-label="媒体处理价格"]');
    expect(mediaTable.textContent).toContain('视频深度动作捕捉');
    expect(mediaTable.textContent).toContain('video-depth-anything-small-beeftv');
    expect(mediaTable.textContent).toContain('¥0.02');
    expect(mediaTable.textContent).toContain('秒');
    const note = dom.window.document.querySelector('.workspace-pricing-section-note');
    expect(note?.textContent).toContain('最低 ¥0.01');
    expect(note?.textContent).toContain('最长 60 秒');

    const depthSpecs = buildModelParameterSpecs('video-depth-anything-small-beeftv', {
      media_capabilities: {
        video: {
          operations: ['depth_capture'],
          options: [],
          reference_kinds: ['video'],
          max_outputs: 1,
          output_formats: ['mp4'],
        },
      },
    });
    expect(depthSpecs.examples[0]?.payload.input?.references?.[0]?.role).toBe('source');
  });

  test('hides admin edit controls for non-root users and renders edit controls across sections when root edit mode is enabled', () => {
    const rows = [
      {
        model_name: 'wan3.0-video',
        display_kind: 'video',
        mode: 'per_request',
        per_second_cny: { '480p': 0.18, '720p': 0.36, '1080p': 0.72 },
        video_official: [{ resolution: '480p', output_ratio: 0.6 }],
      },
      {
        model_name: 'gpt-image-2.5',
        display_kind: 'image',
        mode: 'per_request',
        image_price_table: {
          currency: 'CNY',
          default_quality: 'auto',
          auto_quality: 'medium',
          default_size: '1K',
          output: { medium: { '1K': 0.4 } },
        },
      },
      {
        model_name: 'deepseek-chat',
        display_kind: 'text',
        mode: 'tokens',
        input_cny: 1,
        output_cny: 2,
      },
      {
        model_name: 'tencent-video-enhance-real',
        display_kind: 'media_processing',
        mode: 'per_request',
        per_second_cny: { '720p': 0.01 },
      },
      {
        model_name: 'tencent-video-enhance-anime',
        display_kind: 'media_processing',
        mode: 'per_request',
        per_second_cny: { '720p': 0.01 },
      },
      {
        model_name: 'beeftv-web-search',
        display_kind: 'web_tools',
        mode: 'per_request',
        per_request_cny: 0.02,
      },
    ];

    const normalDom = new JSDOM(
      renderToStaticMarkup(
        <GlobalPricingView loading={false} error={false} rows={rows} canEdit={false} />,
      ),
    );
    expect(normalDom.window.document.querySelector('.workspace-pricing-mode-btn')).toBeNull();
    expect(normalDom.window.document.querySelector('.workspace-pricing-admin-bar')).toBeNull();
    expect(normalDom.window.document.querySelector('.workspace-pricing-edit-btn')).toBeNull();

    const adminIdleDom = new JSDOM(
      renderToStaticMarkup(
        <GlobalPricingView loading={false} error={false} rows={rows} canEdit editMode={false} />,
      ),
    );
    expect(adminIdleDom.window.document.querySelector('.workspace-pricing-mode-btn')?.textContent).toContain('编辑价目表');
    expect(adminIdleDom.window.document.querySelector('.workspace-pricing-admin-bar')).toBeNull();
    expect(adminIdleDom.window.document.querySelector('.workspace-pricing-edit-btn')).toBeNull();

    const adminEditDom = new JSDOM(
      renderToStaticMarkup(
        <GlobalPricingView
          loading={false}
          error={false}
          rows={rows}
          sectionOrder={['image', 'video']}
          canEdit
          editMode
          hasAnyDraftChanges
          stagedModelNames={new Set(['wan3.0-video'])}
          hiddenModels={{
            hiddenPriced: [{ model_name: 'hidden-model', kind: 'single', keyCount: 1 }],
            unpricedItems: [{ model_name: 'new-unpriced', billing: 'tokens' }],
            total: 2,
          }}
          onEditModel={() => {}}
        />,
      ),
    );
    expect(adminEditDom.window.document.querySelector('.workspace-pricing-mode-btn')?.textContent).toContain('退出编辑');
    expect(adminEditDom.window.document.querySelector('.workspace-pricing-admin-bar')?.textContent).toContain('未展示 / 待定价');
    expect(adminEditDom.window.document.querySelector('.workspace-pricing-save-layout-btn')?.textContent).toContain('保存改动');
    expect(adminEditDom.window.document.querySelector('.workspace-pricing-admin-link')?.getAttribute('href')).toBe('/console/setting?tab=ratio');
    const editButtons = [...adminEditDom.window.document.querySelectorAll('.workspace-pricing-edit-btn')];
    expect(editButtons).toHaveLength(5);
    expect(editButtons.every((btn) => !btn.disabled)).toBe(true);
    expect(adminEditDom.window.document.querySelectorAll('.workspace-pricing-staged-badge')).toHaveLength(1);
    expect(adminEditDom.window.document.querySelectorAll('.workspace-pricing-section-controls').length).toBeGreaterThan(0);
    expect(adminEditDom.window.document.querySelectorAll('.workspace-pricing-sort-controls').length).toBe(5);
    expect(adminEditDom.window.document.querySelectorAll('.workspace-pricing-kind-select').length).toBe(5);
    const sectionTitles = [...adminEditDom.window.document.querySelectorAll('.workspace-pricing-heading')].map((el) => el.textContent.trim());
    expect(sectionTitles.slice(0, 2)).toEqual(['图像模型', '视频模型']);
    const imgTable = adminEditDom.window.document.querySelector('[aria-label="图像模型价格"] table');
    const imgDetailsColSpan = imgTable.querySelector('.workspace-pricing-details-row td').colSpan;
    expect(imgDetailsColSpan).toBe(imgTable.querySelector('thead tr').cells.length);
    const split = splitPricingRows(rows);
    expect(split.mediaProcessing[0].modelOptions.map((o) => o.modelName)).toEqual([
      'tencent-video-enhance-real',
      'tencent-video-enhance-anime',
    ]);
  });

  test('renders nano-banana-3 1K/2K/4K/8K tiers and reference fee inline without OG tier details', () => {
    const table = imageTable({
      model_name: 'nano-banana-3',
      image_price_table: {
        currency: 'CNY',
        default_quality: 'standard',
        default_size: '1K',
        reference: 0.0125,
        free_reference_images: 0,
        output: {
          standard: { '1K': 0.314, '2K': 0.44, '4K': 0.912, '8K': 2.681 },
        },
      },
    });
    expect(table.querySelector('details')).toBeNull();
    expect(table.textContent).toContain('¥0.31');
    expect(table.textContent).toContain('¥0.44');
    expect(table.textContent).toContain('¥0.91');
    expect(table.textContent).toContain('¥2.68');
    expect(table.textContent).toContain('¥0.01');
    expect(table.textContent).toContain('1K图像生成');
    expect(table.textContent).toContain('8K图像生成');
    expect(table.textContent).toContain('每张参考图');

    const specs = buildModelParameterSpecs('nano-banana-3', {
      image_capabilities: {
        size: {
          default: '1024x1024',
          tiers: ['1K', '2K', '4K', '8K'],
          values: ['1K', '2K', '4K', '8K', '1024x1024', '8192x8192'],
        },
        transparentBackground: { supported: true },
        outputFormat: { supported: true, values: ['png', 'jpeg', 'svg'], default: 'png' },
        references: { maxImages: 14 },
        controls: {
          aspect_ratio: { type: 'string', enum: ['auto', '1:1', '16:9'], default: 'auto' },
          thinking_level: { type: 'string', enum: ['minimal', 'medium', 'high'], default: 'medium' },
        },
      },
    });
    expect(specs.rows.some((r) => r.field === 'thinking_level' && r.note.includes('思考强度'))).toBe(true);
    expect(specs.rows.some((r) => r.field === 'aspect_ratio' && r.note.includes('画幅比例'))).toBe(true);
    const summary = summarizeModelCapabilities({
      image_capabilities: {
        size: { tiers: ['1K', '2K', '4K', '8K'] },
        transparentBackground: { supported: true },
        references: { maxImages: 14 },
      },
    });
    expect(summary.tags.map((t) => t.label)).toContain('最高 8K');
    expect(summary.tags.map((t) => t.label)).toContain('透明底');
  });

  test('renders Hunyuan 3D and WAND Previs under dedicated 3D section with specs and render rows', () => {
    const dom = new JSDOM(
      renderToStaticMarkup(
        <GlobalPricingView
          loading={false}
          error={false}
          rows={[
            {
              model_name: 'hy-3d-3.6',
              display_name: '混元 3D 3.6',
              display_kind: '3d',
              mode: 'per_request',
              unit: 'credit',
              per_request_cny: 0.12,
              pricing_note: '单次约 25–75 积分（¥3.00–¥9.00）',
            },
            {
              model_name: 'wand-vega-previs-1.0-pro',
              display_name: 'WAND-Vega-Previs 1.0 Pro',
              display_kind: '3d',
              mode: 'tokens',
              input_cny: 70,
              output_cny: 350,
              cache_read_cny: 7,
              cache_write_cny: 87.5,
            },
          ]}
        />,
      ),
    );

    const table3d = dom.window.document.querySelector('[aria-label="3D 模型价格"]');
    expect(table3d).not.toBeNull();
    expect(table3d.textContent).toContain('hy-3d-3.6');
    expect(table3d.textContent).toContain('积分');
    expect(table3d.textContent).toContain('¥0.12');
    expect(table3d.textContent).toContain('3D 模型生成');
    expect(table3d.textContent).toContain('wand-vega-previs-1.0-pro');
    expect(table3d.textContent).toContain('¥70');
    expect(table3d.textContent).toContain('¥350');
    expect(table3d.textContent).toContain('¥0.21');
    expect(table3d.textContent).toContain('云端渲染');
    expect(table3d.textContent).toContain('3D 预演渲染');
    expect(dom.window.document.querySelector('[aria-label="视频模型价格"]')).toBeNull();
  });

  test('renders 4k HDR surcharge row on video pricing table when hdr_per_second_cny is provided', () => {
    const dom = new JSDOM(
      renderToStaticMarkup(
        <GlobalPricingView
          loading={false}
          error={false}
          rows={[
            {
              model_name: 'happywan-prime',
              display_name: 'HappyWan Prime',
              display_kind: 'video',
              mode: 'per_request',
              per_second_cny: { '480p': 0.4, '720p': 0.8, '1080p': 1.6, '4k': 2.95 },
              video_input_per_second_cny: { '480p': 0.24, '720p': 0.48, '1080p': 0.96, '4k': 1.77 },
              hdr_per_second_cny: { '4k': 0.45 },
            },
          ]}
        />,
      ),
    );
    const videoTable = dom.window.document.querySelector('[aria-label="视频模型价格"]');
    expect(videoTable).not.toBeNull();
    expect(videoTable.textContent).toContain('happywan-prime');
    expect(videoTable.textContent).toContain('¥2.95');
    expect(videoTable.textContent).toContain('¥1.77');
    expect(videoTable.textContent).toContain('HDR 附加费');
    expect(videoTable.textContent).toContain('¥0.45');
  });

  test('projects happywan-prime dynamic_range and 4K UHD/DCI ratios in model parameter specs', () => {
    const specs = buildModelParameterSpecs('happywan-prime', {
      video_capabilities: {
        operations: ['text_to_video', 'image_to_video', 'reference_to_video'],
        defaultOperation: 'text_to_video',
        resolutions: ['480p', '720p', '1080p', '4k'],
        defaultResolution: '720p',
        ratios: ['adaptive', '21:9', '16:9', '4:3', '1:1', '3:4', '9:16'],
        defaultRatio: '16:9',
        duration: { selection: 'enum', values: [-1, 2, 5, 45], default: 5 },
        controls: {
          dynamicRange: ['sdr', 'hdr'],
          dynamicRangeResolutions: ['4k'],
          fourKRatios: ['UHD', 'DCI'],
        },
      },
    });
    const ratioRow = specs.rows.find((row) => row.field === 'options.ratio');
    expect(ratioRow).toBeDefined();
    expect(ratioRow.values).toContain('4K 专属 UHD / DCI');
    expect(ratioRow.note).toContain('图生');

    const drRow = specs.rows.find((row) => row.field === 'options.dynamic_range');
    expect(drRow).toBeDefined();
    expect(drRow.values).toContain('sdr / hdr');
    expect(drRow.note).toContain('4k');
  });

  test('meteredVideoPriceRows sorts 4k after 1080p instead of before 480p', async () => {
    const { meteredVideoPriceRows } = await import('../../../helpers/video-second-pricing.js');
    const rows = meteredVideoPriceRows(
      {
        quota_type: 1,
        model_price: 0.4,
        video_second_multipliers: { '4k': 7.375, '480p': 1, '1080p': 4, '720p': 2 },
      },
      1,
      (v) => `¥${Number(v.toFixed(2))}`,
    );
    expect(rows.map((r) => r.resolution)).toEqual(['480p', '720p', '1080p', '4k']);
    expect(rows.map((r) => r.outputPrice)).toEqual(['¥0.4', '¥0.8', '¥1.6', '¥2.95']);
  });

  test('data-driven single standard image_price_table expands unknown future models inline with 8K and reference fee', () => {
    const table = imageTable({
      model_name: 'future-image-v2',
      image_price_table: {
        currency: 'CNY',
        default_quality: 'standard',
        default_size: '2K',
        reference: 0.05,
        free_reference_images: 1,
        output: {
          standard: { '8K': 3.2, '1K': 0.2, '4K': 1.1, '2K': 0.45 },
        },
      },
    });
    expect(table.querySelector('details')).toBeNull();
    expect(table.textContent).toContain('1K图像生成');
    expect(table.textContent).toContain('2K图像生成');
    expect(table.textContent).toContain('4K图像生成');
    expect(table.textContent).toContain('8K图像生成');
    expect(table.textContent).toContain('首张免费，第2张起');
    expect(table.textContent).toContain('¥0.05');
    expect(table.textContent.indexOf('1K图像生成')).toBeLessThan(table.textContent.indexOf('2K图像生成'));
    expect(table.textContent.indexOf('4K图像生成')).toBeLessThan(table.textContent.indexOf('8K图像生成'));
  });

  test('ImageBillingDetails dynamically expands 8K columns and custom quality rows', () => {
    const table = imageTable({
      model_name: 'future-matrix-v1',
      image_price_table: {
        default_quality: 'ultra',
        default_size: '4K',
        output: {
          low: { '1K': 0.1 },
          ultra: { '4K': 1.5, '8K': 2.8 },
        },
      },
    });
    const details = table.querySelector('.workspace-image-pricing-details');
    expect(details).not.toBeNull();
    const headers = [...details.querySelectorAll('thead th')].map((th) => th.textContent);
    expect(headers).toEqual(['质量', '1K', '2K', '4K', '8K']);
    const rowHeads = [...details.querySelectorAll('.workspace-image-tier-table > tbody > tr > th')].map((th) => th.textContent);
    expect(rowHeads).toEqual(['低 low', 'ultra ultra']);
    expect(details.textContent).toContain('¥2.8');
  });

  test('flat image model falls back to image_capabilities.size in spec column and all sections render pricing_note', () => {
    const dom = new JSDOM(
      renderToStaticMarkup(
        <GlobalPricingView
          loading={false}
          error={false}
          rows={[
            {
              model_name: 'new-flat-image',
              display_kind: 'image',
              mode: 'per_request',
              unit: 'image',
              per_request_cny: 0.12,
              pricing_note: '普通新图模说明',
            },
            {
              model_name: 'happywan-prime',
              display_kind: 'video',
              mode: 'per_request',
              per_second_cny: { '1080p': 0.6 },
              pricing_note: '视频计费说明',
            },
            {
              model_name: 'new-audio-tts',
              display_kind: 'audio',
              mode: 'per_request',
              unit: 'request',
              per_request_cny: 0.05,
              pricing_note: '音频计费说明',
            },
            {
              model_name: 'new-text-llm',
              display_kind: 'text',
              mode: 'tokens',
              input_cny: 1,
              output_cny: 2,
              pricing_note: '文本长上下文说明',
            },
            {
              model_name: 'beeftv-web-search',
              display_kind: 'web_tools',
              mode: 'per_request',
              unit: 'request',
              per_request_cny: 0.01,
              pricing_note: '联网搜索失败不计费',
            },
          ]}
          capabilities={{
            'new-flat-image': {
              image_capabilities: {
                size: { tiers: ['1K', '2K'], default: '2K' },
              },
            },
            'new-audio-tts': {
              media_capabilities: {
                audio: { operations: ['stem_separation'], reference_kinds: ['audio'], output_formats: ['mp3', 'wav'] },
              },
            },
          }}
        />,
      ),
    );
    const doc = dom.window.document;
    expect(doc.querySelector('[aria-label="图像模型价格"]').textContent).toContain('1K / 2K · 默认 2K');
    expect(doc.body.textContent).toContain('new-flat-image：普通新图模说明');
    expect(doc.body.textContent).toContain('happywan-prime：视频计费说明');
    expect(doc.body.textContent).toContain('new-audio-tts：音频计费说明');
    expect(doc.body.textContent).toContain('new-text-llm：文本长上下文说明');
    expect(doc.body.textContent).toContain('联网搜索：联网搜索失败不计费');
    expect(doc.querySelector('[aria-label="音频模型价格"]').textContent).toContain('音频分轨');
    expect(doc.querySelector('[aria-label="音频模型价格"]').textContent).toContain('MP3/WAV');
  });

  test('renders required_when condition notes for conditional controls', () => {
    const specs = buildModelParameterSpecs('mureka-music-v9.5', {
      media_capabilities: {
        audio: {
          operations: ['generate'],
          reference_kinds: ['audio', 'image', 'video'],
          prompt_max_chars: 2000,
          output_formats: ['mp3'],
          controls: {
            lyrics: { type: 'string', max_chars: 5000, required_when: { reference_kind: 'audio' } },
          },
        },
      },
    });
    const lyricsRow = specs.rows.find((row) => row.field.endsWith('options.lyrics'));
    expect(lyricsRow).toBeTruthy();
    expect(lyricsRow.note).toContain('仅当 reference_kind = audio 时必填');
  });
});
