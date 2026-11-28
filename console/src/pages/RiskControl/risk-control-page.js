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

export const RISK_CONTROL_PAGE_PATHS = Object.freeze({
  overview: '/console/risk',
  events: '/console/risk/events',
  review: '/console/risk/review',
  settings: '/console/risk/settings',
});

export function riskControlPageFromPath(pathname) {
  if (pathname.endsWith('/events')) return 'events';
  if (pathname.endsWith('/review')) return 'review';
  if (pathname.endsWith('/settings')) return 'settings';
  return 'overview';
}

export function riskControlPageForAccess(pathname, canManageSettings) {
  const page = riskControlPageFromPath(pathname);
  if (page === 'settings' && !canManageSettings) return 'overview';
  return page;
}
