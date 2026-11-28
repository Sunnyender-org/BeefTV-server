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

import { ONLINE_EXPERIENCE_PATH } from '../../constants/common.constant';

export const ONLINE_WORKSPACE_IMAGE_PATH = `${ONLINE_EXPERIENCE_PATH}/image`;
export const ONLINE_WORKSPACE_VIDEO_PATH = `${ONLINE_EXPERIENCE_PATH}/video`;
export const ONLINE_WORKSPACE_WORKS_PATH = `${ONLINE_EXPERIENCE_PATH}/works`;

export const ONLINE_WORKSPACE_NAV = Object.freeze([
  {
    page: 'conversation',
    path: ONLINE_EXPERIENCE_PATH,
    label: '对话',
  },
]);

const queryFromSearch = (search = '') => {
  if (typeof search !== 'string' || search === '') return '';
  return search.startsWith('?') ? search.slice(1) : search;
};

export const isOnlineWorkspacePath = (pathname) => {
  const path = typeof pathname === 'string' ? pathname.split('?')[0] : '';
  return (
    path === ONLINE_EXPERIENCE_PATH ||
    path === ONLINE_WORKSPACE_IMAGE_PATH ||
    path === ONLINE_WORKSPACE_VIDEO_PATH ||
    path === ONLINE_WORKSPACE_WORKS_PATH
  );
};

export const workspacePageFromPath = (pathname) => {
  const path = typeof pathname === 'string' ? pathname.split('?')[0] : '';
  if (path === ONLINE_WORKSPACE_IMAGE_PATH) return 'image';
  if (path === ONLINE_WORKSPACE_VIDEO_PATH) return 'video';
  if (path === ONLINE_WORKSPACE_WORKS_PATH) return 'works';
  if (path === ONLINE_EXPERIENCE_PATH) return 'conversation';
  return null;
};

export const conversationLocationForWorkspacePath = (pathname, search = '') => {
  const page = workspacePageFromPath(pathname);
  const params = new URLSearchParams(queryFromSearch(search));
  if (page === 'works') params.set('works', '1');
  if (page === 'image' && !params.get('tool')) params.set('tool', 'image');
  if (page === 'video' && !params.get('tool')) params.set('tool', 'video');
  const query = params.toString();
  return query ? `${ONLINE_EXPERIENCE_PATH}?${query}` : ONLINE_EXPERIENCE_PATH;
};

export const workspacePathForTaskType = () => ONLINE_EXPERIENCE_PATH;
