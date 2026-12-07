import { sortVideoResolutions } from './enterprise-cny-pricebook-state';

export function videoCatalogSaveModels(storedModels, draft) {
  const next = { ...(storedModels || {}) };
  if (draft?.id) {
    next[draft.id] = draft;
  }
  return next;
}

// Disambiguate models that share the same human label (e.g. multiple
// "Seedance 2.0" or "Seedance 2.5" entries) by appending the canonical model ID.
export function formatVideoCatalogNavItems(models = {}) {
  const list = Object.values(models || {}).filter((m) => m && m.id);
  const labelCounts = new Map();
  for (const m of list) {
    const key = String(m.label || m.id).trim();
    labelCounts.set(key, (labelCounts.get(key) || 0) + 1);
  }
  return list
    .map((m) => {
      const label = String(m.label || m.id).trim();
      const duplicate = (labelCounts.get(label) || 0) > 1;
      return {
        ...m,
        displayLabel: duplicate ? `${label} (${m.id})` : label,
      };
    })
    .sort((a, b) => {
      const labelA = String(a.label || a.id).trim();
      const labelB = String(b.label || b.id).trim();
      const cmp = labelA.localeCompare(labelB);
      return cmp !== 0 ? cmp : a.id.localeCompare(b.id);
    });
}

export function sortVideoCatalogRateEntries(rates = {}) {
  return sortVideoResolutions(Object.keys(rates || {})).map((resolution) => [
    resolution,
    rates[resolution],
  ]);
}
