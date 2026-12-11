// Ratios come from the same backend table used for task settlement.
export const videoTokenPriceRows = (record, basePrice, formatPrice) => {
  if (
    record?.quota_type !== 0 ||
    !Array.isArray(record.video_token_price_tiers)
  ) {
    return [];
  }
  return record.video_token_price_tiers.map((tier) => {
    const textCNY = basePrice * tier.text_ratio;
    const videoCNY = basePrice * tier.video_ratio;
    return {
      resolution: tier.resolution,
      textPrice: formatPrice(textCNY),
      videoPrice: formatPrice(videoCNY),
      textCNY,
      videoCNY,
    };
  });
};

// Shared 16:9 / 24fps token-per-second coefficients used by the pricing table
// and admin price editor to convert per-million-token rates into display
// per-second CNY prices. Task billing continues to settle on actual usage.
export const VIDEO_TOKENS_PER_SECOND = Object.freeze({
  '480p': 10044, // 864 x 496
  '720p': 21600, // 1280 x 720
  '1080p': 48600, // 1920 x 1080
  '2k': 86400, // 2560 x 1440
  '4k': 194400, // 3840 x 2160
});

export const videoTokenSecondCNY = (tokenCNY, resolution) => {
  const tokensPerSecond =
    VIDEO_TOKENS_PER_SECOND[String(resolution || '').toLowerCase()];
  const n = Number(tokenCNY);
  if (!tokensPerSecond || !Number.isFinite(n) || n <= 0) return null;
  return (n * tokensPerSecond) / 1_000_000;
};

export const officialVideoTokenRate = (
  officialPrices,
  modelName,
  resolution,
) => {
  const reference =
    officialPrices?.[
      String(modelName || '')
        .trim()
        .toLowerCase()
    ];
  const rates = reference?.video_token_rates;
  if (!Array.isArray(rates)) return null;
  const key = String(resolution || '').toLowerCase();
  return (
    rates.find((row) => String(row?.resolution || '').toLowerCase() === key) ||
    null
  );
};

export const videoOfficialRowFacts = ({
  resolution,
  sellOutput,
  sellInput,
  officialRate,
  unit = 'token',
} = {}) => {
  const officialOutput =
    unit === 'second'
      ? videoTokenSecondCNY(officialRate?.output, resolution)
      : Number(officialRate?.output);
  const officialInput =
    unit === 'second'
      ? videoTokenSecondCNY(officialRate?.input, resolution)
      : Number(officialRate?.input);
  const outputSecond =
    unit === 'second'
      ? Number(sellOutput)
      : videoTokenSecondCNY(sellOutput, resolution);
  const inputSecond =
    unit === 'second'
      ? Number(sellInput)
      : videoTokenSecondCNY(sellInput, resolution);
  const outputRatio =
    Number.isFinite(Number(sellOutput)) &&
    Number(sellOutput) > 0 &&
    Number.isFinite(officialOutput) &&
    officialOutput > 0
      ? Number(sellOutput) / officialOutput
      : null;
  const inputRatio =
    Number.isFinite(Number(sellInput)) &&
    Number(sellInput) > 0 &&
    Number.isFinite(officialInput) &&
    officialInput > 0
      ? Number(sellInput) / officialInput
      : null;
  return {
    output: { ratio: outputRatio, perSecondCNY: outputSecond },
    input: { ratio: inputRatio, perSecondCNY: inputSecond },
  };
};

export const collectVideoOfficialRatios = (priceBlocks = []) => {
  const values = [];
  for (const block of priceBlocks) {
    const priceData = block?.priceData;
    const tokenRows = priceData?.videoTokenPrices;
    const secondRows = priceData?.videoSecondPrices;
    const isVideoToken = Boolean(tokenRows?.length);
    const rows = isVideoToken ? tokenRows : secondRows;
    if (!rows?.length) continue;
    for (const row of rows) {
      const facts = videoOfficialRowFacts({
        resolution: row.resolution,
        sellOutput: isVideoToken ? row.textCNY : row.outputCNY,
        sellInput: isVideoToken ? row.videoCNY : row.inputCNY,
        officialRate: block.officialVideoRates?.[row.resolution],
        unit: isVideoToken ? 'token' : 'second',
      });
      for (const side of [facts.output, facts.input]) {
        const n = Number(side.ratio);
        if (Number.isFinite(n) && n > 0) values.push(n);
      }
    }
  }
  return values;
};

export const seedanceModelRatioFrom720pSecond = (price) =>
  Number(price) / (VIDEO_TOKENS_PER_SECOND['720p'] / 1_000_000) / 2;

export const videoTokenSecondPriceRows = (record, basePrice, formatPrice) => {
  if (
    record?.quota_type !== 0 ||
    !Array.isArray(record.video_token_price_tiers)
  ) {
    return [];
  }
  return record.video_token_price_tiers.flatMap((tier) => {
    const tokensPerSecond = VIDEO_TOKENS_PER_SECOND[tier.resolution];
    if (!tokensPerSecond) return [];
    const factor = tokensPerSecond / 1_000_000;
    const videoRate = basePrice * tier.video_ratio * factor;
    return [
      {
        resolution: tier.resolution,
        outputPrice: formatPrice(basePrice * tier.text_ratio * factor),
        videoOutputPrice: formatPrice(videoRate),
        inputPrice: formatPrice(videoRate),
      },
    ];
  });
};

export const videoTokenPriceItems = (priceData, t) =>
  (priceData?.videoTokenPrices || []).flatMap((row) => [
    {
      key: `${row.resolution}-text`,
      label: `${row.resolution.toUpperCase()} · ${t('不含视频输入')}`,
      value: row.textPrice,
      suffix: `/ 1${priceData.unitLabel} ${t('视频 tokens')}`,
    },
    {
      key: `${row.resolution}-video`,
      label: `${row.resolution.toUpperCase()} · ${t('含视频输入')}`,
      value: row.videoPrice,
      suffix: `/ 1${priceData.unitLabel} ${t('视频 tokens')}`,
    },
  ]);

// Catalog prices already include the selected model's sale discount.
export const videoCatalogTokenPriceData = (
  record,
  group,
  tokenUnit = 'M',
  precision = 4,
) => {
  const rows = record?.group_video_token_prices?.[group];
  if (!rows?.length) return null;
  const divisor = tokenUnit === 'K' ? 1000 : 1;
  const rates = rows.map((row) => ({
    resolution: row.resolution,
    textPrice: row.output_cny,
    videoPrice: row.input_cny,
  }));
  return {
    isVideoCatalogPrice: true,
    videoTokenRates: rates,
    videoTokenPrices: rates.map((row) => ({
      resolution: row.resolution,
      textPrice: `¥${(row.textPrice / divisor).toFixed(precision)}`,
      videoPrice: `¥${(row.videoPrice / divisor).toFixed(precision)}`,
      textCNY: row.textPrice,
      videoCNY: row.videoPrice,
    })),
    unitLabel: tokenUnit === 'K' ? 'K' : 'M',
    isPerToken: true,
    usedGroup: group,
    usedGroupRatio: 1,
  };
};

export const MIXED_SEEDANCE_BILLING_NOTE =
  '按实际视频 Token 或按生成秒数结算。按秒计费使用「不含视频输入」的参考秒价，不另收参考素材费用；具体计费方式见账单。';
export const isMixedSeedanceBilling = (model) =>
  ['seedance-2.0', 'seedance-2.5'].includes(model);
