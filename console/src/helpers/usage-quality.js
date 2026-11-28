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

import { getLogOther } from './log';

export const UNKNOWN_TOKEN_DISPLAY = '—';

export const USAGE_QUALITY_UNKNOWN = 'unknown';
export const USAGE_QUALITY_OBSERVED = 'observed';
export const USAGE_QUALITY_ESTIMATED = 'estimated';

export const LEGACY_TYPE64_ESTIMATE_REASON =
  'cursor_agent_v1_no_authoritative_input_receipt';
export const TYPE64_ESTIMATE_BASIS =
  'max(request_boundary,observed_output_charge)';
export const LEGACY_TYPE64_RECONCILIATION_MODE = 'calibrated_request_boundary';

export function isLegacyType64EstimatedLog(other) {
  if (!other || typeof other !== 'object') {
    return false;
  }
  if (other.usage_quality && typeof other.usage_quality === 'object') {
    return false;
  }
  if (other.usage_estimate_reason === LEGACY_TYPE64_ESTIMATE_REASON) {
    return true;
  }
  if (other.usage_estimate_basis === TYPE64_ESTIMATE_BASIS) {
    return true;
  }
  if (
    other.usage_estimated === true &&
    (other.usage_reconciliation_mode === TYPE64_ESTIMATE_BASIS ||
      other.usage_reconciliation_mode === LEGACY_TYPE64_RECONCILIATION_MODE)
  ) {
    return true;
  }
  return false;
}

export function getUsageQuality(other) {
  const quality = other?.usage_quality;
  if (quality && typeof quality === 'object') {
    return quality;
  }
  if (isLegacyType64EstimatedLog(other)) {
    return {
      input: USAGE_QUALITY_UNKNOWN,
      cache_read: USAGE_QUALITY_UNKNOWN,
      cache_write: USAGE_QUALITY_UNKNOWN,
      output: USAGE_QUALITY_UNKNOWN,
      search: USAGE_QUALITY_UNKNOWN,
      citation: USAGE_QUALITY_UNKNOWN,
      progress: USAGE_QUALITY_UNKNOWN,
      quota: USAGE_QUALITY_ESTIMATED,
    };
  }
  return {};
}

export function isUsageFieldUnknown(other, field) {
  return getUsageQuality(other)[field] === USAGE_QUALITY_UNKNOWN;
}

export function isUsageFieldObserved(other, field) {
  return getUsageQuality(other)[field] === USAGE_QUALITY_OBSERVED;
}

export function isUsageChargeEstimated(other) {
  if (other?.usage_estimated === true) {
    return true;
  }
  if (isLegacyType64EstimatedLog(other)) {
    return true;
  }
  return getUsageQuality(other).quota === USAGE_QUALITY_ESTIMATED;
}

export function getUsageObserved(other) {
  const observed = other?.usage_observed;
  if (!observed || typeof observed !== 'object') {
    return {};
  }
  return observed;
}

function toNonNegativeNumber(value) {
  const parsed = Number(value);
  if (!Number.isFinite(parsed) || parsed <= 0) {
    return 0;
  }
  return parsed;
}

function toObservedCount(value) {
  const parsed = Number(value);
  if (!Number.isFinite(parsed) || parsed < 0) {
    return 0;
  }
  return parsed;
}

export function formatUsageInputDisplay(record, other) {
  if (isUsageFieldUnknown(other, 'input')) {
    return {
      unknown: true,
      display: UNKNOWN_TOKEN_DISPLAY,
      value: null,
      cacheUnknown:
        isUsageFieldUnknown(other, 'cache_read') ||
        isUsageFieldUnknown(other, 'cache_write'),
    };
  }
  return {
    unknown: false,
    display: null,
    value: toNonNegativeNumber(record?.prompt_tokens),
    cacheUnknown: false,
  };
}

export function formatUsageOutputDisplay(record, other) {
  const raw = Number(record?.completion_tokens);
  const tokens = Number.isFinite(raw) && raw > 0 ? raw : 0;
  if (isUsageFieldObserved(other, 'output')) {
    const observed = toObservedCount(
      getUsageObserved(other).output_tokens ?? record?.completion_tokens,
    );
    return {
      unknown: false,
      estimated: false,
      observed: true,
      display: String(observed),
      value: observed,
    };
  }
  if (isUsageFieldUnknown(other, 'output')) {
    if (tokens > 0) {
      return {
        unknown: false,
        estimated: true,
        observed: false,
        display: String(tokens),
        value: tokens,
      };
    }
    return {
      unknown: true,
      estimated: false,
      observed: false,
      display: UNKNOWN_TOKEN_DISPLAY,
      value: null,
    };
  }
  if (tokens <= 0) {
    return {
      unknown: false,
      estimated: false,
      observed: false,
      display: '',
      value: 0,
    };
  }
  return {
    unknown: false,
    estimated: false,
    observed: false,
    display: String(tokens),
    value: tokens,
  };
}

export function formatObservedTokenSummary(
  log,
  other,
  copy = { tokensLabel: 'tokens', unknown: UNKNOWN_TOKEN_DISPLAY },
) {
  const parsedOther =
    other && typeof other === 'object' ? other : getLogOther(log?.other);
  const outputDisplay = formatUsageOutputDisplay(log, parsedOther);
  if (isUsageFieldUnknown(parsedOther, 'input')) {
    if (outputDisplay.unknown || outputDisplay.value == null) {
      return copy.unknown;
    }
    return `${copy.unknown} · ${outputDisplay.value} ${copy.tokensLabel}`;
  }
  const total =
    toNonNegativeNumber(log?.prompt_tokens) +
    (outputDisplay.unknown ? 0 : outputDisplay.value || 0);
  return `${total} ${copy.tokensLabel}`;
}

export function formatEstimatedChargeLabel(
  other,
  copy = { estimated: 'actual charge from estimated usage' },
) {
  if (other?.usage_estimate_reason === 'cursor_turn_abandoned') {
    return copy.abandoned || '本轮未完成，按预估结算';
  }
  if (!isUsageChargeEstimated(other)) {
    return '';
  }
  return copy.estimated;
}

export function isReplacedProvisionalTurn(other) {
  return other?.usage_reconciliation_mode === 'replace_provisional';
}

export function describeTurnBillingNote(other, copy = {}) {
  if (other?.usage_estimate_reason === 'cursor_turn_abandoned') {
    return copy.abandoned || '本轮未完成，按预估结算';
  }
  if (isReplacedProvisionalTurn(other)) {
    return copy.multiCall || '本轮包含多次模型调用';
  }
  return '';
}

export function shouldSkipTokenPriceBreakdown(other) {
  return (
    isUsageChargeEstimated(other) ||
    isUsageFieldUnknown(other, 'input') ||
    isUsageFieldUnknown(other, 'cache_read') ||
    isUsageFieldUnknown(other, 'cache_write')
  );
}

function observedCount(other, qualityField, observedKey, fallbackKeys = []) {
  if (!isUsageFieldObserved(other, qualityField)) {
    return null;
  }
  const observed = getUsageObserved(other);
  if (Object.prototype.hasOwnProperty.call(observed, observedKey)) {
    return toObservedCount(observed[observedKey]);
  }
  for (const key of fallbackKeys) {
    if (Object.prototype.hasOwnProperty.call(other || {}, key)) {
      return toObservedCount(other[key]);
    }
  }
  return 0;
}

export function describeEstimatedUsageDetail(record, other, copy = {}) {
  const outputDisplay = formatUsageOutputDisplay(record, other);
  const completedSearches = observedCount(
    other,
    'search',
    'completed_searches',
    ['cursor_agent_v1_completed_search_count'],
  );
  const approvedRequests = (() => {
    const observed = getUsageObserved(other);
    if (
      Object.prototype.hasOwnProperty.call(
        observed,
        'hosted_search_requests_approved',
      )
    ) {
      return toObservedCount(observed.hosted_search_requests_approved);
    }
    if (
      Object.prototype.hasOwnProperty.call(
        other || {},
        'cursor_agent_v1_hosted_search_requests_approved',
      )
    ) {
      return toObservedCount(
        other.cursor_agent_v1_hosted_search_requests_approved,
      );
    }
    return null;
  })();
  const estimated = isUsageChargeEstimated(other);
  const estimatedLabel = copy.estimated || '预估用量';
  return {
    estimated,
    outputTokens: outputDisplay.unknown ? null : outputDisplay.value,
    outputEstimated: Boolean(outputDisplay.estimated),
    completedSearches,
    searchRequests: approvedRequests,
    parts: [
      estimated ? estimatedLabel : null,
      copy.debit ? `${copy.debit}：${copy.debitValue || ''}` : null,
      outputDisplay.unknown || outputDisplay.value == null
        ? null
        : `${copy.output || '输出'} ${outputDisplay.value}`,
      completedSearches !== null
        ? `${copy.completedSearches || '完成的搜索'} ${completedSearches}`
        : null,
      approvedRequests !== null
        ? `${copy.searchRequests || '搜索请求'} ${approvedRequests}`
        : null,
    ].filter(Boolean),
  };
}

export function formatTpmStat(
  stat,
  copy = {
    tpm: 'TPM:',
    partial: 'partial',
  },
) {
  const tpm = Number(stat?.tpm || 0);
  const base = `${copy.tpm} ${tpm}`;
  if (stat?.tpm_partial) {
    return {
      partial: true,
      text: `${base} (${copy.partial})`,
    };
  }
  return {
    partial: false,
    text: base,
  };
}
