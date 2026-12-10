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

import {
  getCurrencyConfig,
  getQuotaPerUnit,
} from '../../../helpers/quota-format';
import {
  displayAmountToQuota,
  quotaToDisplayAmount,
} from '../../../helpers/quota';

export const USER_MARKETS = {
  all: 'all',
  domestic: 'domestic',
  global: 'global',
  enterprise: 'enterprise',
};

const getDomesticMoneyConfig = () => {
  const config = getCurrencyConfig();
  const type = config.type || 'USD';
  if (type === 'TOKENS') {
    return { ...config, symbol: '', currency: 'TOKENS' };
  }
  const currency =
    type === 'CNY' || config.symbol === '¥'
      ? 'CNY'
      : type === 'USD'
        ? 'USD'
        : 'CUSTOM';
  return { ...config, currency };
};

export const getMarketMoneyConfig = (market) =>
  market === USER_MARKETS.global
    ? { symbol: '$', currency: 'USD', rate: 1, type: 'USD' }
    : market === USER_MARKETS.enterprise
      ? { symbol: '¥', currency: 'CNY', rate: 1, type: 'CNY' }
      : getDomesticMoneyConfig();

export const quotaToMarketAmount = (quota, market) => {
  const raw = Number(quota || 0);
  if (market !== USER_MARKETS.global && market !== USER_MARKETS.enterprise) {
    return quotaToDisplayAmount(raw);
  }
  const perUnit = Number(getQuotaPerUnit() || 1);
  return raw / perUnit;
};

export const marketAmountToQuota = (amount, market) => {
  const raw = Number(amount || 0);
  if (market !== USER_MARKETS.global && market !== USER_MARKETS.enterprise) {
    return displayAmountToQuota(raw);
  }
  const perUnit = Number(getQuotaPerUnit() || 1);
  return Math.round(raw * perUnit);
};

export const formatMarketQuota = (quota, market, digits = 2) => {
  const { symbol } = getMarketMoneyConfig(market);
  const amount = quotaToMarketAmount(quota, market);
  return `${symbol}${amount.toLocaleString(undefined, {
    minimumFractionDigits: digits,
    maximumFractionDigits: digits,
  })}`;
};

export const walletForMarket = (record, market) =>
  market === USER_MARKETS.enterprise
    ? record?.enterprise_wallet || {
        market,
        quota: 0,
        used_quota: 0,
        request_count: 0,
      }
    : market === USER_MARKETS.global
      ? record?.global_wallet || {
          market: USER_MARKETS.global,
          quota: 0,
          used_quota: 0,
          request_count: 0,
        }
      : record?.domestic_wallet || {
          market: USER_MARKETS.domestic,
          quota: record?.quota || 0,
          used_quota: record?.used_quota || 0,
          request_count: record?.request_count || 0,
        };

export const normalizeUserMarket = (market) =>
  Object.values(USER_MARKETS).includes(market) ? market : USER_MARKETS.all;

export const resolveEffectiveUserMarket = (market, dedicatedBeefTV = false) =>
  dedicatedBeefTV ? USER_MARKETS.enterprise : normalizeUserMarket(market);

export const defaultWalletAdjustMarket = (dedicatedBeefTV = false) =>
  dedicatedBeefTV ? USER_MARKETS.enterprise : USER_MARKETS.domestic;

export const defaultUserActionMarket = (user, dedicatedBeefTV = false) => {
  if (dedicatedBeefTV) {
    return USER_MARKETS.enterprise;
  }
  return [USER_MARKETS.global, USER_MARKETS.enterprise].includes(
    user?.signup_market,
  )
    ? user.signup_market
    : USER_MARKETS.domestic;
};

export const visibleUserWalletMarkets = (
  market = USER_MARKETS.all,
  dedicatedBeefTV = false,
) => {
  if (dedicatedBeefTV) {
    return [USER_MARKETS.enterprise];
  }
  const normalized = normalizeUserMarket(market);
  return [
    USER_MARKETS.domestic,
    USER_MARKETS.enterprise,
    USER_MARKETS.global,
  ].filter((item) => normalized === USER_MARKETS.all || normalized === item);
};

export const visibleEditWalletMarkets = (dedicatedBeefTV = false) =>
  dedicatedBeefTV
    ? [USER_MARKETS.enterprise]
    : [USER_MARKETS.domestic, USER_MARKETS.enterprise, USER_MARKETS.global];

export const visibleAffRateMarkets = (dedicatedBeefTV = false) =>
  dedicatedBeefTV
    ? [USER_MARKETS.enterprise]
    : [USER_MARKETS.domestic, USER_MARKETS.global, USER_MARKETS.enterprise];
