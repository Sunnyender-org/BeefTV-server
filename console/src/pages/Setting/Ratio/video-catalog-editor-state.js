export function videoCatalogSaveModels(storedModels, draft) {
  const next = { ...(storedModels || {}) };
  if (draft?.id) {
    next[draft.id] = draft;
  }
  return next;
}
