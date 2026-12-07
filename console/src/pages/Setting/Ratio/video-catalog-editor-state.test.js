import { describe, expect, test } from 'bun:test';
import {
  formatVideoCatalogNavItems,
  sortVideoCatalogRateEntries,
  videoCatalogSaveModels,
} from './video-catalog-editor-state';

describe('video-catalog-editor-state', () => {
  test('disambiguates duplicate model labels with their canonical model ID', () => {
    const items = formatVideoCatalogNavItems({
      'doubao-seedance-2-0-260128': {
        id: 'doubao-seedance-2-0-260128',
        label: 'Seedance 2.0',
      },
      'seedance-2.0': { id: 'seedance-2.0', label: 'Seedance 2.0' },
      'seedance-2.0-portrait': {
        id: 'seedance-2.0-portrait',
        label: 'Seedance 2.0',
      },
      'seedance-2.0-fast': {
        id: 'seedance-2.0-fast',
        label: 'Seedance 2.0 Fast',
      },
      'kling-video-v3': { id: 'kling-video-v3', label: 'TokenHub 可灵 V3' },
    });

    expect(items.map((item) => item.displayLabel)).toEqual([
      'Seedance 2.0 (doubao-seedance-2-0-260128)',
      'Seedance 2.0 (seedance-2.0)',
      'Seedance 2.0 (seedance-2.0-portrait)',
      'Seedance 2.0 Fast',
      'TokenHub 可灵 V3',
    ]);
  });

  test('sorts video catalog rate entries in canonical resolution order', () => {
    const sorted = sortVideoCatalogRateEntries({
      '1080p': { output: 1.98, reference_video: 1.2 },
      '720p': { output: 0.79, reference_video: 0.48 },
      '480p': { output: 0.3, reference_video: 0.2 },
    });
    expect(sorted.map(([resolution]) => resolution)).toEqual([
      '480p',
      '720p',
      '1080p',
    ]);
  });

  test('videoCatalogSaveModels updates stored map immutably', () => {
    const original = { a: { id: 'a', label: 'A' } };
    const next = videoCatalogSaveModels(original, { id: 'b', label: 'B' });
    expect(Object.keys(original)).toEqual(['a']);
    expect(Object.keys(next)).toEqual(['a', 'b']);
  });
});
