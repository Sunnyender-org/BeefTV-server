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
  parseImageTierKey,
  inferImageTierFamily,
  groupImageTierKeys,
  resolveImageTierGrid,
  matchesImageTierGroup,
  shouldAutoExpandImageTierGroup,
  summarizeImageTierGroup,
  formatCompactPrice,
} from './image-tier-pricing';

describe('image tier key parsing and grouping', () => {
  test('parses GPT/Tencent quality and Seedream tier keys without misclassifying vendor/model names', () => {
    expect(parseImageTierKey('gpt-image-2/low/2K')).toEqual({
      base: 'gpt-image-2',
      kind: 'tier',
      family: 'quality',
      quality: 'low',
      resolution: '2K',
    });
    expect(parseImageTierKey('gpt-image-2.5-flare/xhigh/4K')).toEqual({
      base: 'gpt-image-2.5-flare',
      kind: 'tier',
      family: 'quality',
      quality: 'xhigh',
      resolution: '4K',
    });
    expect(parseImageTierKey('dola-seedream-5-5-261028/layers/2K')).toEqual({
      base: 'dola-seedream-5-5-261028',
      kind: 'tier',
      family: 'seedream',
      quality: 'layers',
      resolution: '2K',
    });
    expect(parseImageTierKey('gpt-image-2/reference')).toEqual({
      base: 'gpt-image-2',
      kind: 'reference',
    });

    // Must not misclassify ordinary slash names or unknown tiers.
    expect(parseImageTierKey('black-forest-labs/flux-1.1-pro')).toBeNull();
    expect(parseImageTierKey('tencent-og-image2/invalid/1K')).toBeNull();
    expect(
      parseImageTierKey('dola-seedream-5-5-261028/standard/4K'),
    ).toBeNull();
    expect(parseImageTierKey('/reference')).toBeNull();
    expect(parseImageTierKey('gpt-image-2')).toBeNull();
  });

  test('groups tiered image keys losslessly while preserving orphan keys and non-image models', () => {
    const keys = [
      'claude-opus-5',
      'black-forest-labs/flux-1.1-pro',
      'orphan-model/reference',
      'tencent-og-image2/invalid/1K',
      'gpt-image-2',
      'gpt-image-2/high/4K',
      'gpt-image-2/low/1K',
      'gpt-image-2/low/2K',
      'gpt-image-2/medium/1K',
      'gpt-image-2/reference',
      'dola-seedream-5-5-261028/layers/2K',
      'dola-seedream-5-5-261028/standard/1K',
      'dola-seedream-5-5-261028/standard/2K',
      'dola-seedream-5-5-261028/reference',
    ];

    const { groups, items } = groupImageTierKeys(keys);

    // Bijection invariant: every input key appears in exactly one item.
    const flattened = items.flatMap((item) =>
      item.kind === 'image-matrix' ? item.group.allKeys : [item.key],
    );
    expect([...flattened].sort()).toEqual([...keys].sort());
    expect(flattened).toHaveLength(keys.length);

    expect(groups.size).toBe(2);
    const gpt2 = groups.get('gpt-image-2');
    expect(gpt2.family).toBe('quality');
    expect(gpt2.qualities).toEqual(['low', 'medium', 'high']);
    expect(gpt2.resolutions).toEqual(['1K', '2K', '4K']);
    expect(gpt2.baseKey).toBe('gpt-image-2');
    expect(gpt2.referenceKey).toBe('gpt-image-2/reference');
    expect(gpt2.tierKeys.low['2K']).toBe('gpt-image-2/low/2K');
    expect(gpt2.tierKeys.medium['4K']).toBeUndefined();

    const seedream = groups.get('dola-seedream-5-5-261028');
    expect(seedream.family).toBe('seedream');
    expect(seedream.qualities).toEqual(['standard', 'layers']);
    expect(seedream.resolutions).toEqual(['1K', '2K']);
    expect(seedream.baseKey).toBeNull();
    expect(seedream.referenceKey).toBe('dola-seedream-5-5-261028/reference');

    const singleNames = items
      .filter((item) => item.kind === 'single')
      .map((item) => item.key);
    expect(singleNames).toEqual([
      'black-forest-labs/flux-1.1-pro',
      'claude-opus-5',
      'orphan-model/reference',
      'tencent-og-image2/invalid/1K',
    ]);
  });

  test('respects canAttachBase and does not swallow non-fixed base models or mixed families', () => {
    const keys = [
      'hybrid-model',
      'hybrid-model/low/1K',
      'hybrid-model/standard/1K',
    ];
    const { groups, items } = groupImageTierKeys(keys, {
      canAttachBase: (name) => name !== 'hybrid-model',
    });
    expect(groups.get('hybrid-model').baseKey).toBeNull();
    expect(groups.get('hybrid-model').tierKeyList).toEqual([
      'hybrid-model/low/1K',
    ]);
    const singles = items
      .filter((item) => item.kind === 'single')
      .map((item) => item.key);
    expect(singles).toEqual(['hybrid-model', 'hybrid-model/standard/1K']);
  });

  test('matches search queries across base names and sub-keys and auto-expands specific sub-key searches', () => {
    const { groups } = groupImageTierKeys([
      'gpt-image-2',
      'gpt-image-2/low/2K',
      'gpt-image-2/high/4K',
      'gpt-image-2/reference',
    ]);
    const group = groups.get('gpt-image-2');

    expect(matchesImageTierGroup(group, 'gpt-image-2')).toBe(true);
    expect(matchesImageTierGroup(group, 'low/2k')).toBe(true);
    expect(matchesImageTierGroup(group, 'reference')).toBe(true);
    expect(matchesImageTierGroup(group, 'claude')).toBe(false);

    expect(shouldAutoExpandImageTierGroup(group, 'gpt-image-2')).toBe(false);
    expect(shouldAutoExpandImageTierGroup(group, 'gpt-image-2/low/2K')).toBe(
      true,
    );
    expect(shouldAutoExpandImageTierGroup(group, 'low/2k')).toBe(true);
    expect(shouldAutoExpandImageTierGroup(group, 'reference')).toBe(true);
    expect(shouldAutoExpandImageTierGroup(group, '')).toBe(false);
  });

  test('groups generic DashScope 1K/2K standard tier keys cleanly', () => {
    const keys = [
      'dashscope-image-sample/standard/1K',
      'dashscope-image-sample/standard/2K',
      'dashscope-image-sample/reference',
    ];
    const { groups, items } = groupImageTierKeys(keys);
    expect(items).toHaveLength(1);
    const group = groups.get('dashscope-image-sample');
    expect(group).toBeDefined();
    expect(group.qualities).toEqual(['standard']);
    expect(group.resolutions).toEqual(['1K', '2K']);
    expect(group.referenceKey).toBe('dashscope-image-sample/reference');
  });

  test('summarizes price range, reference, and fallback prices cleanly', () => {
    const { groups } = groupImageTierKeys([
      'gpt-image-2',
      'gpt-image-2/low/1K',
      'gpt-image-2/high/4K',
      'gpt-image-2/reference',
    ]);
    const prices = {
      'gpt-image-2': 0.35,
      'gpt-image-2/low/1K': 0.35,
      'gpt-image-2/high/4K': 7.3,
      'gpt-image-2/reference': 0.15,
    };
    const summary = summarizeImageTierGroup(
      groups.get('gpt-image-2'),
      (key) => prices[key],
    );
    expect(summary).toEqual({
      tierCount: 2,
      minPrice: 0.35,
      maxPrice: 7.3,
      referencePrice: 0.15,
      basePrice: 0.35,
    });
    expect(formatCompactPrice(0.35, '¥')).toBe('¥0.35');
    expect(formatCompactPrice(0.0237349, '¥')).toBe('¥0.023735');
    expect(formatCompactPrice('', '¥')).toBe('—');
  });

  test('assigns distinct ids when a non-attachable base coexists with a tier group and resolves full grids by model family', () => {
    const { items, groups } = groupImageTierKeys(
      ['gpt-image-2', 'gpt-image-2/low/1K'],
      { canAttachBase: () => false },
    );
    expect(items.map((item) => item.id)).toEqual([
      'matrix:gpt-image-2',
      'single:gpt-image-2',
    ]);

    const grid2 = resolveImageTierGrid(groups.get('gpt-image-2'), true);
    expect(grid2.qualities).toEqual(['low', 'medium', 'high']);
    expect(grid2.resolutions).toEqual(['1K', '2K', '4K']);

    const { groups: g25 } = groupImageTierKeys(['gpt-image-2.5/medium/1K']);
    const grid25 = resolveImageTierGrid(g25.get('gpt-image-2.5'), true);
    expect(grid25.qualities).toEqual(['low', 'medium', 'high', 'xhigh', 'max']);
    expect(grid25.resolutions).toEqual(['1K', '2K', '4K']);

    const { groups: gSeed } = groupImageTierKeys([
      'dola-seedream-5-5-261028/standard/2K',
    ]);
    const gridSeed = resolveImageTierGrid(
      gSeed.get('dola-seedream-5-5-261028'),
      true,
    );
    expect(gridSeed.qualities).toEqual(['standard', 'layers']);
    expect(gridSeed.resolutions).toEqual(['1K', '2K']);
  });

  test('bootstraps an empty tier matrix for known image base keys when includeEmptyKnownBases is enabled', () => {
    expect(inferImageTierFamily('gpt-image-2.5')).toBe('quality');
    expect(inferImageTierFamily('tencent-og-image2')).toBe('quality');
    expect(inferImageTierFamily('dola-seedream-5-5-261028')).toBe('seedream');
    expect(inferImageTierFamily('kling-image-4.0')).toBe('kling');
    expect(inferImageTierFamily('kling-long-image-4.0')).toBe('kling_long');
    expect(inferImageTierFamily('nano-banana-3')).toBe('nano_banana_3');
    expect(inferImageTierFamily('black-forest-labs/flux-1.1-pro')).toBeNull();
    expect(inferImageTierFamily('gpt-5.5')).toBeNull();

    const { groups: klingLongGroups } = groupImageTierKeys([
      'kling-long-image-4.0/webpage/1K',
      'kling-long-image-4.0/webpage/2K',
      'kling-long-image-4.0/ecommerce_short/1K',
      'kling-long-image-4.0/ecommerce_medium/2K',
      'kling-long-image-4.0/ecommerce_long/2K',
      'kling-long-image-4.0/reference',
    ]);
    const klingLong = klingLongGroups.get('kling-long-image-4.0');
    expect(klingLong.family).toBe('kling_long');
    expect(klingLong.qualities).toEqual(['webpage', 'ecommerce_short', 'ecommerce_medium', 'ecommerce_long']);
    expect(klingLong.resolutions).toEqual(['1K', '2K']);
    expect(klingLong.referenceKey).toBe('kling-long-image-4.0/reference');
    expect(parseImageTierKey('kling-long-image-4.0/webpage/4K')).toBeNull();

    const { groups: klingGroups } = groupImageTierKeys([
      'kling-image-4.0/standard/2K',
      'kling-image-4.0/standard/4K',
      'kling-image-4.0/standard/8K',
      'kling-image-4.0/reference',
    ]);
    const kling = klingGroups.get('kling-image-4.0');
    expect(kling.family).toBe('kling');
    expect(kling.qualities).toEqual(['standard']);
    expect(kling.resolutions).toEqual(['2K', '4K', '8K']);
    expect(kling.referenceKey).toBe('kling-image-4.0/reference');
    expect(resolveImageTierGrid(kling)).toEqual({
      qualities: ['standard'],
      resolutions: ['2K', '4K', '8K'],
    });
    expect(parseImageTierKey('kling-image-4.0/standard/1K')).toBeNull();

    const { groups: nb3Groups } = groupImageTierKeys([
      'nano-banana-3/standard/1K',
      'nano-banana-3/standard/2K',
      'nano-banana-3/standard/4K',
      'nano-banana-3/standard/8K',
      'nano-banana-3/reference',
    ]);
    const nb3 = nb3Groups.get('nano-banana-3');
    expect(nb3.family).toBe('nano_banana_3');
    expect(nb3.qualities).toEqual(['standard']);
    expect(nb3.resolutions).toEqual(['1K', '2K', '4K', '8K']);
    expect(nb3.referenceKey).toBe('nano-banana-3/reference');
    expect(resolveImageTierGrid(nb3)).toEqual({
      qualities: ['standard'],
      resolutions: ['1K', '2K', '4K', '8K'],
    });
    expect(parseImageTierKey('custom-model/standard/1K')).toEqual({
      base: 'custom-model',
      kind: 'tier',
      family: 'seedream',
      quality: 'standard',
      resolution: '1K',
    });

    const { groups, items } = groupImageTierKeys(['gpt-image-2.5', 'gpt-5.5'], {
      includeEmptyKnownBases: true,
    });
    expect(groups.has('gpt-image-2.5')).toBe(true);
    expect(groups.get('gpt-image-2.5').baseKey).toBe('gpt-image-2.5');
    expect(groups.get('gpt-image-2.5').tierKeyList).toEqual([]);
    expect(resolveImageTierGrid(groups.get('gpt-image-2.5')).qualities).toEqual(
      ['low', 'medium', 'high', 'xhigh', 'max'],
    );
    expect(items.map((item) => item.kind)).toEqual(['single', 'image-matrix']);
  });
});
