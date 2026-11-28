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

// Turns one consume log into receipt line items (quantity × rate = amount) in
// USD, using the price facts the settlement wrote into `log.other`. The math
// mirrors service/text_quota.go so the lines reconcile with the charged quota.
// This module carries numbers only; callers own the customer-facing wording.

import { getLogOther } from './log';
import {
  describeEstimatedUsageDetail,
  describeTurnBillingNote,
  shouldSkipTokenPriceBreakdown,
} from './usage-quality';

export const RECEIPT_KIND_TOKEN = 'token';
export const RECEIPT_KIND_PER_REQUEST = 'per_request';
export const RECEIPT_KIND_ESTIMATED = 'estimated';
export const RECEIPT_KIND_UNAVAILABLE = 'unavailable';

export const RATE_PER_MILLION_TOKENS = 'per_million_tokens';
export const RATE_PER_REQUEST = 'per_request';
export const RATE_PER_THOUSAND_CALLS = 'per_thousand_calls';

const DEFAULT_QUOTA_PER_UNIT = 500000;

const num = (value, fallback = 0) => {
  const parsed = Number(value);
  return Number.isFinite(parsed) ? parsed : fallback;
};

const count = (value) => Math.max(0, Math.floor(num(value)));

// -1 is the shared "not per-request" sentinel. Older pricebook logs wrote 0
// instead while still carrying a positive model_ratio; read those as token
// billing rather than as a free per-request price.
export function isTokenBilledLog(other) {
  const modelPrice = other?.model_price;
  if (modelPrice === -1) {
    return true;
  }
  if (modelPrice == null || num(modelPrice) === 0) {
    return num(other?.model_ratio) > 0;
  }
  return false;
}

export function isPerRequestBilledLog(other) {
  const modelPrice = other?.model_price;
  if (modelPrice == null || modelPrice === -1) {
    return false;
  }
  const price = num(modelPrice, -1);
  if (price > 0) {
    return true;
  }
  return price === 0 && !(num(other?.model_ratio) > 0);
}

export function isTaskLog(other) {
  return other?.is_task === true || other?.task_id != null;
}

export function taskUsageReceiptTitle(other, t) {
  const label = (key) => (typeof t === 'function' ? t(key) : key);
  if (other?.video_submission === true) {
    return label('视频任务');
  }
  return label('任务');
}

// Anthropic-style usage reports input tokens without the cached tokens;
// OpenAI-style prompt_tokens already include them. Settlement persists the
// semantic it used as `usage_semantic`. Rows written before that field
// existed are classified the way the settlement classified them at the time:
// an `input_tokens_total` above prompt_tokens means cache was added on top
// (Anthropic); a Claude upstream without it means prompt_tokens were already
// inclusive; otherwise split 5m/1h cache writes on a non-Claude upstream
// identify the legacy Claude-derived case.
export function isAnthropicUsageSemantic(log, other) {
  const semantic = other?.usage_semantic;
  if (semantic === 'anthropic') return true;
  if (semantic === 'openai') return false;
  if (count(other?.input_tokens_total) > count(log?.prompt_tokens)) return true;
  if (other?.claude === true) return false;
  return (
    count(other?.cache_creation_tokens_5m) > 0 ||
    count(other?.cache_creation_tokens_1h) > 0
  );
}

function effectiveGroupRatio(other) {
  const special = other?.user_group_ratio;
  if (Number.isFinite(special) && special !== -1) {
    return special;
  }
  const ratio = other?.group_ratio;
  return Number.isFinite(ratio) ? ratio : 1;
}

function longContextSurcharge(other) {
  const tier = other?.long_context_tier;
  if (!tier || !(num(tier.threshold_tokens) > 0)) {
    return null;
  }
  return {
    thresholdTokens: count(tier.threshold_tokens),
    contextTokens: count(tier.context_tokens),
    inputRatio: num(tier.input_ratio, 1) || 1,
    outputRatio: num(tier.output_ratio, 1) || 1,
    cacheRatio: num(tier.cache_ratio, 1) || 1,
  };
}

function tokenLine(key, tokens, rateUsdPerMillion) {
  return {
    key,
    quantity: tokens,
    quantityUnit: 'tokens',
    rateUsd: rateUsdPerMillion,
    rateUnit: RATE_PER_MILLION_TOKENS,
    amountUsd: (tokens / 1000000) * rateUsdPerMillion,
  };
}

function callLine(key, calls, rateUsdPerThousand) {
  return {
    key,
    quantity: calls,
    quantityUnit: 'calls',
    rateUsd: rateUsdPerThousand,
    rateUnit: RATE_PER_THOUSAND_CALLS,
    amountUsd: (calls / 1000) * rateUsdPerThousand,
  };
}

function requestLine(key, rateUsd) {
  return {
    key,
    quantity: 1,
    quantityUnit: 'requests',
    rateUsd,
    rateUnit: RATE_PER_REQUEST,
    amountUsd: rateUsd,
  };
}

// Server tools and generation calls are priced the same way in both billing
// modes: (count / 1K) × price × group ratio, or a flat price per call.
function extraServiceLines(other, groupRatio) {
  const lines = [];
  const webSearchCalls = count(other?.web_search_call_count);
  if (other?.web_search && webSearchCalls > 0) {
    lines.push(
      callLine(
        'web_search',
        webSearchCalls,
        num(other?.web_search_price) * groupRatio,
      ),
    );
  }
  const fileSearchCalls = count(other?.file_search_call_count);
  if (other?.file_search && fileSearchCalls > 0) {
    lines.push(
      callLine(
        'file_search',
        fileSearchCalls,
        num(other?.file_search_price) * groupRatio,
      ),
    );
  }
  const imageGenerationPrice = num(other?.image_generation_call_price);
  if (other?.image_generation_call && imageGenerationPrice > 0) {
    lines.push(
      requestLine('image_generation', imageGenerationPrice * groupRatio),
    );
  }
  return lines;
}

function tokenLines(log, other, groupRatio, surcharge) {
  const inputUsd = num(other?.model_ratio) * 2 * groupRatio;
  const completionRatio = num(other?.completion_ratio);
  const cacheRatio = num(other?.cache_ratio, 1);
  const cacheWriteRatio = num(other?.cache_creation_ratio, 1);
  const inputTier = surcharge?.inputRatio ?? 1;
  const outputTier = surcharge?.outputRatio ?? 1;
  const cacheTier = surcharge?.cacheRatio ?? 1;

  const promptTokens = count(log?.prompt_tokens);
  const completionTokens = count(log?.completion_tokens);
  const cacheReadTokens = count(other?.cache_tokens);
  const cacheWriteTokens = count(other?.cache_creation_tokens);
  const cacheWrite5mTokens = count(other?.cache_creation_tokens_5m);
  const cacheWrite1hTokens = count(other?.cache_creation_tokens_1h);
  const imageTokens = other?.image ? count(other?.image_output) : 0;
  const audioPrice = num(other?.audio_input_price);
  const audioTokens =
    other?.audio_input_seperate_price && audioPrice > 0
      ? count(other?.audio_input_token_count)
      : 0;

  const anthropic = isAnthropicUsageSemantic(log, other);
  let baseInputTokens = promptTokens - imageTokens - audioTokens;
  if (!anthropic) {
    baseInputTokens -= cacheReadTokens + cacheWriteTokens;
  }
  baseInputTokens = Math.max(0, baseInputTokens);

  const lines = [tokenLine('input', baseInputTokens, inputUsd * inputTier)];

  if (cacheReadTokens > 0) {
    lines.push(
      tokenLine(
        'cache_read',
        cacheReadTokens,
        inputUsd * cacheRatio * cacheTier,
      ),
    );
  }

  // Settlement prices the 5m/1h split only under Anthropic semantics; under
  // OpenAI semantics the whole cache write is billed at the flat write ratio.
  const hasSplitCacheWrite =
    anthropic && (cacheWrite5mTokens > 0 || cacheWrite1hTokens > 0);
  if (hasSplitCacheWrite) {
    const remaining = Math.max(
      0,
      cacheWriteTokens - cacheWrite5mTokens - cacheWrite1hTokens,
    );
    if (remaining > 0) {
      lines.push(
        tokenLine(
          'cache_write',
          remaining,
          inputUsd * cacheWriteRatio * cacheTier,
        ),
      );
    }
    if (cacheWrite5mTokens > 0) {
      lines.push(
        tokenLine(
          'cache_write_5m',
          cacheWrite5mTokens,
          inputUsd *
            num(other?.cache_creation_ratio_5m, cacheWriteRatio) *
            cacheTier,
        ),
      );
    }
    if (cacheWrite1hTokens > 0) {
      lines.push(
        tokenLine(
          'cache_write_1h',
          cacheWrite1hTokens,
          inputUsd *
            num(other?.cache_creation_ratio_1h, cacheWriteRatio) *
            cacheTier,
        ),
      );
    }
  } else if (cacheWriteTokens > 0) {
    lines.push(
      tokenLine(
        'cache_write',
        cacheWriteTokens,
        inputUsd * cacheWriteRatio * cacheTier,
      ),
    );
  }

  if (imageTokens > 0) {
    lines.push(
      tokenLine(
        'image_input',
        imageTokens,
        inputUsd * num(other?.image_ratio, 1) * inputTier,
      ),
    );
  }

  if (audioTokens > 0) {
    lines.push(tokenLine('audio_input', audioTokens, audioPrice * groupRatio));
  }

  lines.push(
    tokenLine(
      'output',
      completionTokens,
      inputUsd * completionRatio * outputTier,
    ),
  );

  return lines.concat(extraServiceLines(other, groupRatio));
}

// A zero-quantity line (no output tokens, a $0 per-request base under a
// tool-only request) adds nothing a reader can act on. Keep one line so the
// receipt never renders empty.
function pruneEmptyLines(lines) {
  const kept = lines.filter(
    (line) =>
      line.quantity > 0 &&
      !(line.rateUnit === RATE_PER_REQUEST && line.rateUsd === 0),
  );
  return kept.length > 0 ? kept : lines.slice(0, 1);
}

export function buildUsageReceipt(log, otherInput, options = {}) {
  const other =
    otherInput && typeof otherInput === 'object'
      ? otherInput
      : getLogOther(log?.other) || {};
  const quotaPerUnit =
    num(options.quotaPerUnit, DEFAULT_QUOTA_PER_UNIT) || DEFAULT_QUOTA_PER_UNIT;
  const chargedQuota = num(log?.quota);
  const chargedUsd = chargedQuota / quotaPerUnit;

  const base = {
    lines: [],
    surcharge: null,
    chargedUsd,
    lineTotalUsd: 0,
    adjustmentUsd: 0,
    estimatedParts: [],
    turnNote: describeTurnBillingNote(other, options.turnCopy || {}),
  };

  if (shouldSkipTokenPriceBreakdown(other)) {
    const detail = describeEstimatedUsageDetail(log, other, options.copy || {});
    return {
      ...base,
      kind: RECEIPT_KIND_ESTIMATED,
      estimatedParts: detail.parts,
    };
  }

  if (isTaskLog(other)) {
    return { ...base, kind: RECEIPT_KIND_UNAVAILABLE };
  }

  const groupRatio = effectiveGroupRatio(other);
  let kind;
  let lines;
  let surcharge = null;
  if (isPerRequestBilledLog(other)) {
    kind = RECEIPT_KIND_PER_REQUEST;
    lines = [
      requestLine('per_request', num(other?.model_price) * groupRatio),
    ].concat(extraServiceLines(other, groupRatio));
  } else if (isTokenBilledLog(other)) {
    kind = RECEIPT_KIND_TOKEN;
    surcharge = longContextSurcharge(other);
    lines = tokenLines(log, other, groupRatio, surcharge);
  } else {
    return { ...base, kind: RECEIPT_KIND_UNAVAILABLE };
  }
  lines = pruneEmptyLines(lines);

  const lineTotalUsd = lines.reduce((sum, line) => sum + line.amountUsd, 0);
  // Settlement rounds to whole quota units and charges at least one unit for a
  // priced request, so differences up to one unit are rounding, not a gap.
  const deltaQuota = chargedQuota - lineTotalUsd * quotaPerUnit;
  const adjustmentUsd =
    Math.abs(deltaQuota) > 1 ? deltaQuota / quotaPerUnit : 0;

  return {
    ...base,
    kind,
    lines,
    surcharge,
    lineTotalUsd,
    adjustmentUsd,
  };
}
