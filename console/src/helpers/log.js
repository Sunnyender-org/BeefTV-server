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

export function getLogOther(otherStr) {
  if (otherStr === undefined || otherStr === null || otherStr === '') {
    return {};
  }
  if (typeof otherStr === 'object') {
    return otherStr;
  }
  try {
    return JSON.parse(otherStr);
  } catch (e) {
    console.error(`Failed to parse record.other: "${otherStr}".`, e);
    return null;
  }
}

export function isIPv4Address(value) {
  if (typeof value !== 'string') {
    return false;
  }
  const candidate = value.trim();
  if (!candidate) {
    return false;
  }
  const parts = candidate.split('.');
  if (parts.length !== 4) {
    return false;
  }
  return parts.every((part) => {
    if (!/^\d+$/.test(part)) {
      return false;
    }
    const num = Number(part);
    return num >= 0 && num <= 255;
  });
}

export function extractEmbeddedIPv4(value) {
  if (typeof value !== 'string') {
    return '';
  }
  const candidate = value.trim();
  if (!candidate) {
    return '';
  }
  if (isIPv4Address(candidate)) {
    return candidate;
  }

  const lower = candidate.toLowerCase();
  const mappedMatch = lower.match(/::ffff:(\d+\.\d+\.\d+\.\d+)$/);
  if (mappedMatch && isIPv4Address(mappedMatch[1])) {
    return mappedMatch[1];
  }

  return '';
}

export function formatIpForList(value) {
  const candidate = typeof value === 'string' ? value.trim() : '';
  if (!candidate) {
    return '';
  }
  const ipv4 = extractEmbeddedIPv4(candidate);
  if (ipv4) {
    return ipv4;
  }
  return candidate;
}
