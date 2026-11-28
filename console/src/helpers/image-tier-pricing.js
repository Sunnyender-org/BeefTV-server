export function getDefaultImageTier(table) {
  if (!table?.output || !Object.keys(table.output).length) return null;
  const quality = table.default_quality;
  const effectiveQuality = quality === 'auto' ? table.auto_quality : quality;
  return {
    quality,
    size: table.default_size,
    price: table.output[effectiveQuality]?.[table.default_size],
  };
}

export function getDefaultImagePriceItems(table, displayPrice, t) {
  const tier = getDefaultImageTier(table);
  if (!tier) return null;
  return [
    {
      key: 'image-default',
      label: t('默认 {{quality}} · {{size}}', tier),
      value:
        typeof tier.price === 'number'
          ? t('{{price}} / 张', {
              price: formatImageTierPrice(table, tier.price, displayPrice),
            })
          : t('未开放'),
      suffix: t('按质量和分辨率计费，参考图或蒙版另计。'),
    },
  ];
}

// Legacy USD is the gateway's nominal quota unit, so keep its existing display
// conversion. Market pricebooks carry actual CNY/USD and show their own currency.
export function fixedImageRequestPrice(record, groupRatio = 1) {
  const count = Math.max(1, Number(record.image_count_per_request) || 1);
  return parseFloat(record.model_price || 0) * groupRatio * count;
}

export function formatImageTierPrice(table, amount, displayPrice) {
  if (!table.pricebook_id && table.currency === 'USD') {
    return displayPrice(amount);
  }
  return new Intl.NumberFormat(undefined, {
    style: 'currency',
    currency: table.currency,
    maximumFractionDigits: 4,
  }).format(amount);
}
