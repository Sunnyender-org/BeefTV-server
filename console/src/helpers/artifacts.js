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

export const uploadArtifact = async ({
  file,
  type,
  sessionId,
  messageId,
  parentId,
  taskId,
  metadata,
}) => {
  const formData = new FormData();
  formData.append('file', file);
  if (type) formData.append('type', type);
  if (sessionId) formData.append('session_id', sessionId);
  if (messageId) formData.append('message_id', messageId);
  if (parentId) formData.append('parent_id', parentId);
  if (taskId) formData.append('task_id', taskId);
  if (metadata) formData.append('metadata_json', JSON.stringify(metadata));

  const response = await API.post('/api/artifacts', formData, {
    headers: { 'Content-Type': 'multipart/form-data' },
    skipErrorHandler: true,
  });
  return unwrapOnlineExperienceResponse(response);
};

export const listArtifacts = async (params = {}) => {
  const response = await API.get('/api/artifacts', {
    params,
    skipErrorHandler: true,
  });
  return unwrapOnlineExperienceResponse(response);
};

export const getArtifact = async (artifactId) => {
  const response = await API.get(`/api/artifacts/${artifactId}`, {
    skipErrorHandler: true,
  });
  return unwrapOnlineExperienceResponse(response);
};

export const createArtifactImageEdit = async (artifactId, payload) => {
  const response = await API.post(
    `/api/artifacts/${artifactId}/image-edits`,
    payload,
    { skipErrorHandler: true },
  );
  return unwrapOnlineExperienceResponse(response);
};

export const createPresentationJob = async (payload) => {
  const response = await API.post('/api/presentations/jobs', payload, {
    skipErrorHandler: true,
  });
  return unwrapOnlineExperienceResponse(response);
};

export const getOnlineTask = async (taskId, { signal } = {}) => {
  const response = await API.get(`/api/online/tasks/${taskId}`, {
    skipErrorHandler: true,
    signal,
  });
  return unwrapOnlineExperienceResponse(response);
};

export const quoteOnlineVideo = async (payload) => {
  const response = await API.post('/api/online/video/quote', payload, {
    skipErrorHandler: true,
  });
  return unwrapOnlineExperienceResponse(response);
};

export const createOnlineVideoTask = async (payload, idempotencyKey) => {
  const headers = {};
  if (typeof idempotencyKey === 'string' && idempotencyKey.trim() !== '') {
    headers['Idempotency-Key'] = idempotencyKey;
  }
  const response = await API.post('/api/online/tasks', payload, {
    skipErrorHandler: true,
    headers,
  });
  return unwrapOnlineExperienceResponse(response);
};

export const getArtifactDownloadUrl = (artifactId) =>
  `/api/artifacts/${artifactId}/download`;

export {
  artifactByteLabel,
  artifactLibraryItemView,
  artifactStatusLabelKey,
  canDeleteArtifact,
  canDownloadArtifact,
  canPreviewArtifact,
  canReuseArtifact,
  isArtifactReady,
} from './artifact-readiness';
