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
import {
  formatCompactPrice,
  groupImageTierKeys,
  summarizeImageTierGroup,
} from '../image-tier-pricing';

const hasNumericValue = (value) =>
  value !== '' && value !== null && value !== undefined && value !== false;

const isUnsetBase = (model) =>
  !hasNumericValue(model.fixedPrice) && !hasNumericValue(model.inputPrice);

const isTierFixedModel = (model) =>
  Boolean(
    model &&
      model.billingMode === 'per-request' &&
      !model.hasConflict &&
      !Object.values(model.rawRatios || {}).some(hasNumericValue),
  );

export function buildGroupedEditorModels(models, initialFixedKeys = new Set()) {
  const modelByName = new Map(models.map((model) => [model.name, model]));
  const { groups, items } = groupImageTierKeys(
    models.map((model) => model.name),
    {
      canGroupKey: (name) => isTierFixedModel(modelByName.get(name)),
      canAttachBase: (name) => {
        const model = modelByName.get(name);
        return Boolean(
          model &&
            isTierFixedModel(model) &&
            (hasNumericValue(model.fixedPrice) || initialFixedKeys.has(name)),
        );
      },
    },
  );

  const groupedModels = [];
  for (const item of items) {
    if (item.kind === 'image-matrix') {
      const tierModels = Object.fromEntries(
        item.group.allKeys.map((key) => [key, modelByName.get(key)]),
      );
      groupedModels.push({
        rowId: item.id,
        name: item.group.baseName,
        billingMode: 'image-tiers',
        isImageTierGroup: true,
        imageTierGroup: item.group,
        tierModels,
        hasConflict: false,
      });
      continue;
    }
    const model = modelByName.get(item.key);
    if (!model) continue;
    // Do not duplicate an unset candidate base placeholder when that model is
    // already priced via tiered image keys.
    if (groups.has(item.key) && isUnsetBase(model)) {
      continue;
    }
    groupedModels.push({
      ...model,
      rowId: item.id,
      isImageTierGroup: false,
    });
  }
  return groupedModels;
}

export function buildImageTierSummaryText(model, t) {
  const summary = summarizeImageTierGroup(
    model.imageTierGroup,
    (key) => model.tierModels?.[key]?.fixedPrice,
  );
  if (summary.minPrice === null) {
    return t('{{count}} 档 · 未设置价格', { count: summary.tierCount });
  }
  const range =
    summary.minPrice === summary.maxPrice
      ? formatCompactPrice(summary.minPrice, '$')
      : `${formatCompactPrice(summary.minPrice, '$')}–${formatCompactPrice(summary.maxPrice, '$')}`;
  const refPart =
    summary.referencePrice !== null
      ? ` · ${t('参考图')} ${formatCompactPrice(summary.referencePrice, '$')}`
      : '';
  return `${t('{{count}} 档', { count: summary.tierCount })} · ${range}${refPart}`;
}

export function getImageTierWarnings(model, t) {
  const emptyCount = model.imageTierGroup.allKeys.filter(
    (key) => !hasNumericValue(model.tierModels?.[key]?.fixedPrice),
  ).length;
  if (emptyCount > 0) {
    return [
      t('有 {{count}} 个档位为空，保存时会从 ModelPrice 中移除空档位。', {
        count: emptyCount,
      }),
    ];
  }
  return [];
}

export function buildImageTierPreviewRows(model, t) {
  return model.imageTierGroup.allKeys.map((key) => {
    const price = model.tierModels?.[key]?.fixedPrice;
    return {
      key,
      label: key,
      value: hasNumericValue(price) ? price : t('空（将移除）'),
    };
  });
}

export function computeImageTierBatchUpdates(sourceModel, targetModels) {
  const sourceGroup = sourceModel.imageTierGroup;
  const incompatible = targetModels.some(
    (target) =>
      !target.isImageTierGroup ||
      target.imageTierGroup.family !== sourceGroup.family,
  );
  if (incompatible) {
    return { ok: false, updates: null };
  }

  const updates = new Map();
  for (const target of targetModels) {
    const targetGroup = target.imageTierGroup;
    for (const quality of targetGroup.qualities) {
      for (const resolution of targetGroup.resolutions) {
        const targetKey = targetGroup.tierKeys[quality]?.[resolution];
        const sourceKey = sourceGroup.tierKeys[quality]?.[resolution];
        if (targetKey && sourceKey) {
          updates.set(
            targetKey,
            sourceModel.tierModels[sourceKey]?.fixedPrice ?? '',
          );
        }
      }
    }
    if (targetGroup.referenceKey && sourceGroup.referenceKey) {
      updates.set(
        targetGroup.referenceKey,
        sourceModel.tierModels[sourceGroup.referenceKey]?.fixedPrice ?? '',
      );
    }
    if (targetGroup.baseKey && sourceGroup.baseKey) {
      updates.set(
        targetGroup.baseKey,
        sourceModel.tierModels[sourceGroup.baseKey]?.fixedPrice ?? '',
      );
    }
  }
  return { ok: true, updates };
}
