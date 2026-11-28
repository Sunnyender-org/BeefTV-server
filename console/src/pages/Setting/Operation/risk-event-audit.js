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

export const defaultRiskEventAuditFilters = Object.freeze({
  policy_family: 'cyber_policy',
  provider: '',
  source: '',
  signal: '',
  risk_whitelisted: '',
  since_days: '30',
  user_id: '',
  channel_id: '',
  request_id: '',
});

export function buildRiskEventAuditParams(page, pageSize, filters = {}) {
  const params = new URLSearchParams({
    p: String(page || 1),
    page_size: String(pageSize || 20),
  });
  [
    'policy_family',
    'provider',
    'source',
    'signal',
    'risk_whitelisted',
    'since_days',
    'user_id',
    'channel_id',
    'request_id',
  ].forEach((key) => {
    const value = String(filters[key] ?? '').trim();
    if (value) params.set(key, value);
  });
  return params;
}
