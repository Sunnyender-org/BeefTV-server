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

// Failure signals are browser observations, never authoritative business results.
// Only this fixed vocabulary is accepted; error text, forms and credentials are
// deliberately absent from the telemetry payload.
const FAILURE_LABELS = {
  login_start: 'Sign-in page reported a problem',
  signup_start: 'Sign-up page reported a problem',
  auth_callback: 'Authentication callback reported a problem',
  api_key_create: 'API key setup reported a problem',
  api_key_copy: 'API key copy reported a problem',
  topup_start: 'Checkout page reported a problem',
};

export function analyticsActionFailure(eventKey) {
  if (
    typeof eventKey !== 'string' ||
    !Object.prototype.hasOwnProperty.call(FAILURE_LABELS, eventKey)
  )
    return null;
  return {
    eventKey,
    eventLabel: FAILURE_LABELS[eventKey],
    metadata: { observation: 'client' },
  };
}
