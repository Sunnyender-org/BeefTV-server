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

const READY_STATUSES = new Set(['ready', 'available', 'completed']);
const PENDING_STATUSES = new Set([
  'uploading',
  'processing',
  'pending',
  'queued',
  'saving',
]);
const FAILED_STATUSES = new Set(['failed', 'failure', 'error']);

export const isArtifactReady = (artifact) =>
  READY_STATUSES.has(String(artifact?.status ?? '').toLowerCase());

export const canDownloadArtifact = (artifact) => isArtifactReady(artifact);

export const canPreviewArtifact = (artifact) => isArtifactReady(artifact);

export const canReuseArtifact = (artifact) => isArtifactReady(artifact);

export const canDeleteArtifact = (artifact) =>
  Boolean(artifact?.id) &&
  String(artifact?.status ?? '').toLowerCase() !== 'deleted';

export const artifactStatusLabelKey = (status) => {
  const normalized = String(status ?? '').toLowerCase();
  if (READY_STATUSES.has(normalized)) return '已就绪';
  if (PENDING_STATUSES.has(normalized)) return '处理中';
  if (FAILED_STATUSES.has(normalized)) return '未完成';
  if (normalized === 'deleted') return '已删除';
  return '状态未知';
};

export const artifactByteLabel = (bytes) => {
  const value = Number(bytes);
  if (!Number.isFinite(value) || value <= 0) return null;
  if (value < 1024) return `${value} B`;
  if (value < 1024 * 1024) return `${Math.round(value / 1024)} KB`;
  return `${(value / (1024 * 1024)).toFixed(1)} MB`;
};

export const artifactLibraryItemView = (artifact) => {
  const ready = isArtifactReady(artifact);
  const type = artifact?.type;
  return {
    ready,
    showImagePreview: ready && type === 'image',
    showVideoPreview: ready && type === 'video',
    canDownload: ready,
    canReuseAsImage: ready && type === 'image',
    canDelete: canDeleteArtifact(artifact),
    byteLabel: ready ? artifactByteLabel(artifact?.size_bytes) : null,
    statusKey: artifactStatusLabelKey(artifact?.status),
  };
};
