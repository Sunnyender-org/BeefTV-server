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
import { describe, expect, test } from 'bun:test';
import {
  buildGroupedEditorModels,
  buildImageTierPreviewRows,
  buildImageTierSummaryText,
  computeImageTierBatchUpdates,
  getImageTierWarnings,
} from './model-pricing-editor-tiers';

const t = (str, params) => {
  if (!params) return str;
  return str.replace(/\{\{(\w+)\}\}/g, (_, k) => String(params[k] ?? ''));
};

const makeFixedModel = (name, fixedPrice) => ({
  name,
  billingMode: 'per-request',
  fixedPrice: String(fixedPrice),
  inputPrice: '',
  completionPrice: '',
  lockedCompletionRatio: '',
  completionRatioLocked: false,
  cachePrice: '',
  createCachePrice: '',
  imagePrice: '',
  audioInputPrice: '',
  audioOutputPrice: '',
  rawRatios: {
    modelRatio: '',
    completionRatio: '',
    cacheRatio: '',
    createCacheRatio: '',
    imageRatio: '',
    audioRatio: '',
    audioCompletionRatio: '',
  },
  hasConflict: false,
});

const makeUnsetModel = (name) => ({
  ...makeFixedModel(name, ''),
  billingMode: 'per-token',
});

describe('ModelPricingEditor tiered image grouping', () => {
  test('collapses GPT Image and Seedream tiers into single grouped rows while preserving ordinary slash models', () => {
    const models = [
      makeFixedModel('black-forest-labs/flux-1.1-pro', '0.04'),
      makeFixedModel('gpt-image-2', '0.6'),
      makeFixedModel('gpt-image-2/low/1K', '0.6'),
      makeFixedModel('gpt-image-2/low/2K', '1.2'),
      makeFixedModel('gpt-image-2/high/4K', '14.6'),
      makeFixedModel('gpt-image-2/reference', '0.3'),
      makeUnsetModel('dola-seedream-5-5-261028'),
      makeFixedModel('dola-seedream-5-5-261028/standard/1K', '0.02'),
      makeFixedModel('dola-seedream-5-5-261028/standard/2K', '0.04'),
      makeFixedModel('dola-seedream-5-5-261028/layers/2K', '0.04'),
    ];
    const initialFixed = new Set(
      models.filter((m) => m.fixedPrice !== '').map((m) => m.name),
    );

    const grouped = buildGroupedEditorModels(models, initialFixed);
    expect(grouped.map((m) => m.name)).toEqual([
      'black-forest-labs/flux-1.1-pro',
      'dola-seedream-5-5-261028',
      'gpt-image-2',
    ]);

    const flux = grouped[0];
    expect(flux.isImageTierGroup).toBe(false);

    const seedream = grouped[1];
    expect(seedream.isImageTierGroup).toBe(true);
    expect(seedream.imageTierGroup.baseKey).toBeNull();
    expect(seedream.imageTierGroup.qualities).toEqual(['standard', 'layers']);
    expect(seedream.imageTierGroup.resolutions).toEqual(['1K', '2K']);
    expect(buildImageTierSummaryText(seedream, t)).toBe('3 档 · $0.02–$0.04');

    const gpt2 = grouped[2];
    expect(gpt2.isImageTierGroup).toBe(true);
    expect(gpt2.imageTierGroup.baseKey).toBe('gpt-image-2');
    expect(gpt2.imageTierGroup.referenceKey).toBe('gpt-image-2/reference');
    expect(buildImageTierSummaryText(gpt2, t)).toBe(
      '3 档 · $0.6–$14.6 · 参考图 $0.3',
    );
    expect(buildImageTierPreviewRows(gpt2, t)).toHaveLength(5);
    expect(getImageTierWarnings(gpt2, t)).toEqual([]);
  });

  test('keeps cleared cells inside the group and reports a warning before save', () => {
    const models = [
      makeFixedModel('gpt-image-2', ''),
      makeFixedModel('gpt-image-2/low/1K', ''),
      makeFixedModel('gpt-image-2/low/2K', '1.2'),
    ];
    const grouped = buildGroupedEditorModels(
      models,
      new Set(['gpt-image-2', 'gpt-image-2/low/1K', 'gpt-image-2/low/2K']),
    );
    expect(grouped).toHaveLength(1);
    expect(grouped[0].imageTierGroup.baseKey).toBe('gpt-image-2');
    expect(getImageTierWarnings(grouped[0], t)).toEqual([
      '有 2 个档位为空，保存时会从 ModelPrice 中移除空档位。',
    ]);
  });

  test('batch-applies matching tiers across same-family image models and rejects mismatched types', () => {
    const models = [
      makeFixedModel('gpt-image-2.5', '0.6'),
      makeFixedModel('gpt-image-2.5/low/1K', '0.6'),
      makeFixedModel('gpt-image-2.5/high/4K', '2.6'),
      makeFixedModel('gpt-image-2.5/reference', '0.3'),
      makeFixedModel('gpt-image-2.5-flare', '0.5'),
      makeFixedModel('gpt-image-2.5-flare/low/1K', '0.5'),
      makeFixedModel('gpt-image-2.5-flare/high/4K', '2.0'),
      makeFixedModel('gpt-image-2.5-flare/reference', '0.2'),
      makeFixedModel('dola-seedream-5-5-261028/standard/2K', '0.04'),
      makeFixedModel('plain-model', '0.1'),
    ];
    const grouped = buildGroupedEditorModels(
      models,
      new Set(models.map((m) => m.name)),
    );
    const byName = Object.fromEntries(grouped.map((g) => [g.name, g]));

    const okResult = computeImageTierBatchUpdates(byName['gpt-image-2.5'], [
      byName['gpt-image-2.5-flare'],
    ]);
    expect(okResult.ok).toBe(true);
    expect(Object.fromEntries(okResult.updates)).toEqual({
      'gpt-image-2.5-flare': '0.6',
      'gpt-image-2.5-flare/low/1K': '0.6',
      'gpt-image-2.5-flare/high/4K': '2.6',
      'gpt-image-2.5-flare/reference': '0.3',
    });

    expect(
      computeImageTierBatchUpdates(byName['gpt-image-2.5'], [
        byName['dola-seedream-5-5-261028'],
      ]).ok,
    ).toBe(false);
    expect(
      computeImageTierBatchUpdates(byName['gpt-image-2.5'], [
        byName['plain-model'],
      ]).ok,
    ).toBe(false);
  });

  test('disambiguates rowId when a per-token base row coexists with a tiered image group of the same name', () => {
    const tokenBase = {
      ...makeUnsetModel('gpt-image-2'),
      inputPrice: '2',
      completionPrice: '8',
    };
    const models = [
      tokenBase,
      makeFixedModel('gpt-image-2/low/1K', '0.6'),
      makeFixedModel('gpt-image-2/medium/1K', '1.2'),
    ];
    const grouped = buildGroupedEditorModels(
      models,
      new Set(['gpt-image-2/low/1K', 'gpt-image-2/medium/1K']),
    );
    expect(grouped).toHaveLength(2);
    expect(grouped.map((row) => row.rowId)).toEqual([
      'matrix:gpt-image-2',
      'single:gpt-image-2',
    ]);
    expect(new Set(grouped.map((row) => row.rowId)).size).toBe(2);
  });
});
