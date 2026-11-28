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

const MAX_ANALYTICS_EVENT_ID_LENGTH = 128;

function component(value, maxLength) {
  return String(value ?? '')
    .trim()
    .slice(0, maxLength);
}

function stableComponent(value) {
  const text = String(value ?? '');
  let first = 0x811c9dc5;
  let second = 0x9e3779b9;
  for (let index = 0; index < text.length; index += 1) {
    const code = text.charCodeAt(index);
    first = Math.imul(first ^ code, 0x01000193);
    second = Math.imul(second ^ code, 0x85ebca6b);
  }
  return [first, second]
    .map((part) => (part >>> 0).toString(16).padStart(8, '0'))
    .join('');
}

export function buildAnalyticsEventId({
  explicitId = '',
  sessionId = '',
  eventType = '',
  eventKey = '',
  dedupeKey = '',
  now = Date.now(),
  randomPart = Math.random().toString(16).slice(2),
} = {}) {
  const explicit = component(explicitId, MAX_ANALYTICS_EVENT_ID_LENGTH + 1);
  if (explicit && explicit.length <= MAX_ANALYTICS_EVENT_ID_LENGTH) {
    return explicit;
  }

  if (dedupeKey) {
    return [
      component(sessionId, 48),
      component(eventType, 32),
      component(eventKey || 'event', 24),
      stableComponent(dedupeKey),
    ]
      .join(':')
      .slice(0, MAX_ANALYTICS_EVENT_ID_LENGTH);
  }

  const candidate = [
    component(sessionId, 48),
    component(eventType, 32),
    component(eventKey || 'event', 32),
    String(now),
    component(randomPart, 32),
  ].join(':');
  if (candidate.length <= MAX_ANALYTICS_EVENT_ID_LENGTH) {
    return candidate;
  }

  return `evt:${String(now).slice(-16)}:${component(randomPart, 64)}`.slice(
    0,
    MAX_ANALYTICS_EVENT_ID_LENGTH,
  );
}
