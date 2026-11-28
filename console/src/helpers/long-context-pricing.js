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

// A long-context tier is a set of multipliers on the model's base prices that
// applies to the whole request once its input exceeds threshold_tokens. The
// backend ships it on /api/pricing rows as `long_context_tier`.
export const longContextTierOf = (record) => {
  const tier = record?.long_context_tier;
  if (!tier || !(Number(tier.threshold_tokens) > 0)) return null;
  return tier;
};

// 272000 -> "272K", 1000000 -> "1M", 1048576 -> "1M", 1500000 -> "1.5M"
export const formatContextThreshold = (tokens) => {
  const value = Number(tokens);
  if (!(value > 0)) return '';
  if (value >= 1000000) {
    return `${Number((value / 1000000).toFixed(1))}M`;
  }
  return `${Math.round(value / 1000)}K`;
};

const hasValue = (value) =>
  value !== null && value !== undefined && value !== '';

// One extra row after the base prices when a model has a long-context tier,
// so every price surface states the surcharge without a second table.
export const longContextPriceItems = (longContext, t, unitSuffix) => {
  if (!longContext) return [];
  const label = t('超过 {{threshold}} 上下文', {
    threshold: longContext.thresholdLabel,
  });
  const parts =
    unitSuffix === 'x'
      ? [
          [t('输入倍率'), `×${longContext.inputRatio}`],
          [t('补全倍率'), `×${longContext.outputRatio}`],
          [t('缓存倍率'), `×${longContext.cacheRatio}`],
        ]
      : [
          [t('输入'), longContext.inputPrice],
          [t('补全'), longContext.completionPrice],
          [t('缓存读取'), longContext.cachePrice],
          [t('缓存创建'), longContext.createCachePrice],
        ];
  const value = parts
    .filter(([, v]) => hasValue(v))
    .map(([name, v]) => `${name} ${v}`)
    .join(' · ');
  return [
    {
      key: 'long-context',
      label,
      value,
      suffix: unitSuffix === 'x' ? '' : unitSuffix,
    },
  ];
};
