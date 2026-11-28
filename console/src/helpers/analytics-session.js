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

// Session identity is only a browser observation. The server authenticates every
// event independently; observed_user_id can suppress a stale identity, not grant one.
export const ANALYTICS_IDLE_MS = 30 * 60 * 1000;
const STATE_KEY = 'beefapi_analytics_session_v2';

export function nextAnalyticsSession({
  storage,
  userId = 0,
  now = Date.now(),
  active = true,
  randomId,
}) {
  let state;
  try {
    state = JSON.parse(storage.getItem(STATE_KEY) || 'null');
  } catch {
    /* fresh session */
  }
  const valid =
    state &&
    typeof state.id === 'string' &&
    Number.isSafeInteger(state.sequence) &&
    Number.isFinite(state.lastActive);
  const changedAccount = valid && state.userId > 0 && state.userId !== userId;
  const idle = valid && active && now - state.lastActive >= ANALYTICS_IDLE_MS;
  if (!valid || changedAccount || idle) {
    state = { id: randomId('s'), userId, sequence: 0, lastActive: now };
  }
  // An anonymous fragment may join its same-session login. Logout/account
  // switching always cuts the fragment, so a second account cannot inherit it.
  state.userId = userId;
  state.sequence += 1;
  if (active) state.lastActive = now;
  storage.setItem(STATE_KEY, JSON.stringify(state));
  storage.setItem('beefapi_session_id', state.id);
  return {
    sessionId: state.id,
    sequence: state.sequence,
    occurredAtMS: now,
    observedUserId: userId,
  };
}

export function analyticsUserId(storage) {
  try {
    const id = JSON.parse(storage.getItem('user') || 'null')?.id;
    return Number.isSafeInteger(id) && id > 0 ? id : 0;
  } catch {
    return 0;
  }
}

export function analyticsSafePath(value) {
  // Query/hash may contain OAuth codes, shared conversation IDs or credentials.
  try {
    return new URL(value, 'https://analytics.invalid').pathname;
  } catch {
    return '';
  }
}
