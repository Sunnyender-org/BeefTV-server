export const GLOBAL_USD_PRICEBOOK_OPTION_KEY = 'GlobalUSDPricebook';

export const parseGlobalUSDPricebook = (raw) => {
  if (!raw) return {};
  if (typeof raw === 'object') return raw;
  try {
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === 'object' ? parsed : {};
  } catch {
    return {};
  }
};

const positiveNumber = (value) => {
  const number = Number(value);
  return Number.isFinite(number) && number > 0 ? number : null;
};

const nonNegativeNumber = (value) => {
  if (value === '' || value === null || value === undefined) return null;
  const number = Number(value);
  return Number.isFinite(number) && number >= 0 ? number : null;
};

export const buildGlobalUSDPricebookValue = (draft) => {
  const result = {};
  Object.entries(draft || {}).forEach(([modelName, item]) => {
    const name = String(modelName || '').trim();
    if (!name) return;
    if (item?.mode === 'video' && item?.video_pricing && typeof item.video_pricing === 'object') {
      result[name] = { ...item, mode: 'video' };
      return;
    }
    if (item?.mode === 'per_request') {
      const perRequest = positiveNumber(item.per_request_usd);
      if (perRequest === null) return;
      result[name] = { mode: 'per_request', per_request_usd: perRequest };
      // Keep how the price was derived so the editor reopens in the same mode.
      for (const field of ['pricing_mode', 'reference_version', 'reference_key']) {
        if (item[field]) result[name][field] = item[field];
      }
      const multiplier = positiveNumber(item.pricing_multiplier);
      if (multiplier !== null) result[name].pricing_multiplier = multiplier;
      return;
    }
    const input = positiveNumber(item?.input_usd);
    const output = nonNegativeNumber(item?.output_usd);
    if (input === null || output === null) return;
    result[name] = {
      ...item,
      mode: 'token',
      input_usd: input,
      output_usd: output,
    };
    for (const field of ['cache_read_usd', 'cache_write_usd']) {
      const raw = item[field];
      const value = nonNegativeNumber(raw);
      if (value === null) {
        if (raw !== '' && raw !== null && raw !== undefined) {
          throw new Error(`${name}: ${field} must be a non-negative number`);
        }
        delete result[name][field];
      } else {
        result[name][field] = value;
      }
    }
    delete result[name].per_request_usd;
  });
  return JSON.stringify(result, null, 2);
};
