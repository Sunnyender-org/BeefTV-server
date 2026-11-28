const PORTRAIT_VERSIONS = {
  'seedance-2.0': '2.0',
  'seedance-2.5': '2.5',
  'seedance-2.0-portrait': '2.0',
  'seedance-2.5-portrait': '2.5',
};

// Display labels never replace the model ID sent to the API or copied by users.
export function seedanceDisplayName(id) {
  const version = PORTRAIT_VERSIONS[id];
  return version
    ? `Seedance ${version}`
    : id;
}

export function seedanceDescription(id) {
  return PORTRAIT_VERSIONS[id]
    ? '优先使用支持真人参考素材的渠道。可用规格以当前模型设置为准，生成内容仍需通过审核。'
    : '';
}

// Keep legacy IDs callable, but show one choice when the normal ID is available.
export function visibleSeedanceModels(rows, idOf = (row) => row.model_name) {
  const ids = new Set(rows.map(idOf));
  return rows.filter((row) => {
    const id = idOf(row);
    return !id?.endsWith('-portrait') || !PORTRAIT_VERSIONS[id] ||
      !ids.has(id.slice(0, -'-portrait'.length));
  });
}
