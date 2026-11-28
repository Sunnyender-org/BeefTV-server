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

import { API } from './api';
import { unwrapOnlineExperienceResponse } from './online-experience-contract';

export const createServerChatSession = async ({ title, model }) => {
  const response = await API.post(
    '/api/chat/sessions',
    { title, model },
    { skipErrorHandler: true },
  );
  return unwrapOnlineExperienceResponse(response);
};

export const listServerChatSessions = async (params = {}) => {
  const response = await API.get('/api/chat/sessions', {
    params,
    skipErrorHandler: true,
  });
  return unwrapOnlineExperienceResponse(response);
};

export const getServerChatMessages = async (sessionId, params = {}) => {
  const response = await API.get(`/api/chat/sessions/${sessionId}/messages`, {
    params,
    skipErrorHandler: true,
  });
  return unwrapOnlineExperienceResponse(response);
};

export const createServerChatMessage = async (sessionId, message) => {
  const response = await API.post(
    `/api/chat/sessions/${sessionId}/messages`,
    message,
    { skipErrorHandler: true },
  );
  return unwrapOnlineExperienceResponse(response);
};

export const updateServerChatSession = async (sessionId, updates) => {
  const response = await API.patch(`/api/chat/sessions/${sessionId}`, updates, {
    skipErrorHandler: true,
  });
  return unwrapOnlineExperienceResponse(response);
};

export const deleteServerChatSession = async (sessionId) => {
  const response = await API.delete(`/api/chat/sessions/${sessionId}`, {
    skipErrorHandler: true,
  });
  return unwrapOnlineExperienceResponse(response);
};
