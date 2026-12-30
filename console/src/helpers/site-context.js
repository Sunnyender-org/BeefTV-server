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
import { isBeefTVGlobalHost, isBeefTVSite } from './site-brand';

export const isGlobalSiteHost = (hostname = window.location.hostname) => {
  const normalized = String(hostname || '')
    .trim()
    .toLowerCase()
    .replace(/\.$/, '');
  return (
    normalized === 'global.beefapi.com' ||
    normalized === 'global.localhost' ||
    isBeefTVGlobalHost(normalized)
  );
};

export const globalConsolePath = () =>
  isGlobalSiteHost() ? '/console' : '/console/token';

export const rootRouteDecision = ({ globalSite }) => {
  if (!globalSite) return 'domestic-home';
  return 'global-home';
};

export const shouldHydrateCachedUser = ({ globalSite, pathname }) =>
  !(globalSite && pathname === '/');

export const hasOAuthOptionsForSite = ({ globalSite, status = {} }) => {
  if (globalSite) return Boolean(status.google_oauth);
  return Boolean(
    status.github_oauth ||
      status.google_oauth ||
      status.discord_oauth ||
      status.oidc_enabled ||
      status.wechat_login ||
      status.linuxdo_oauth ||
      status.telegram_oauth ||
      (status.custom_oauth_providers || []).length > 0,
  );
};

export const isEnterpriseSiteHost = (hostname = window.location.hostname) => {
  const normalized = String(hostname || '')
    .trim()
    .toLowerCase()
    .replace(/\.$/, '');
  return (
    normalized === 'enterprise.beefapi.com' ||
    normalized === 'enterprise.localhost' ||
    isBeefTVSite(normalized)
  );
};

export const globalDocsOrigin = (hostname = globalThis.location?.hostname) => {
  const normalized = String(hostname || '')
    .trim()
    .toLowerCase()
    .replace(/\.$/, '');
  return normalized === 'global.localhost'
    ? 'http://localhost:35407'
    : 'https://docs.global.beefapi.com';
};

export const enterpriseDocsOrigin = (
  hostname = globalThis.location?.hostname,
) => {
  const normalized = String(hostname || '')
    .trim()
    .toLowerCase()
    .replace(/\.$/, '');
  return normalized === 'enterprise.localhost'
    ? 'http://localhost:35408'
    : 'https://docs.enterprise.beefapi.com';
};
