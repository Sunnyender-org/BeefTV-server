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

// Mirrors TokenBoxVideoPrice.Cost: a task without a reference video bills its
// output seconds at the output rate; once a reference video is attached, every
// second (generated and reference, the reference floored at 4 s) bills at the
// "with video input" rate stored as input_*_cny.
export const videoSecondPriceRows = (record, group) => {
  const price = record?.group_video_second_prices?.[group];
  if (!price) return null;
  return ['720p', '1080p'].map((resolution) => {
    const withVideo = `¥${Number(price[`input_${resolution}_cny`]).toFixed(4)}`;
    const outputCNY = Number(price[`output_${resolution}_cny`]);
    const inputCNY = Number(price[`input_${resolution}_cny`]);
    return {
      resolution,
      outputPrice: `¥${outputCNY.toFixed(4)}`,
      videoOutputPrice: withVideo,
      inputPrice: withVideo,
      outputCNY,
      inputCNY,
    };
  });
};

const resolutionSortRank = (resolution) => {
  const token = String(resolution || '').trim().toLowerCase();
  const kMatch = token.match(/^(\d+(?:\.\d+)?)k$/);
  if (kMatch) return Number(kMatch[1]) * 1000;
  const pMatch = token.match(/^(\d+)p?$/);
  if (pMatch) return Number(pMatch[1]);
  return Number.MAX_SAFE_INTEGER;
};

// These tiers multiply the same saved base and group factor used by the relay.
export const meteredVideoPriceRows = (record, multiplier, format) => {
  const tiers = record?.video_second_multipliers;
  if (!tiers || record.quota_type !== 1) return null;
  const base = Number(record.model_price) * Number(multiplier);
  if (!Number.isFinite(base) || base <= 0) return null;
  return Object.entries(tiers)
    .map(([resolution, factor]) => ({
      resolution,
      outputPrice: format(base * Number(factor), 6),
    }))
    .sort((a, b) => resolutionSortRank(a.resolution) - resolutionSortRank(b.resolution));
};
