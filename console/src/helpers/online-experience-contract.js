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

const DEFAULT_FAILURE_MESSAGE = '请求失败，请稍后重试。';

export const sanitizeOnlineExperienceMessage = (
  message,
  fallback = DEFAULT_FAILURE_MESSAGE,
) => {
  const value = typeof message === 'string' ? message.trim() : '';
  const unknownImage = '图片结果暂未确认，请勿重复提交，请查询当前任务。';
  const safeFallback = value.startsWith(unknownImage) ? unknownImage : fallback;
  if (!value || value.length > 300) return safeFallback;
  if (
    /<\/?[a-z][^>]*>/i.test(value) ||
    /https?:\/\//i.test(value) ||
    /(?:traceback|stack trace|private upstream|\bpost\s+")/i.test(value) ||
    /(?:dial\s+tcp|connection\s+refused|no\s+such\s+host|econnrefused|localhost)/i.test(
      value,
    ) ||
    /\b(?:\d{1,3}\.){3}\d{1,3}(?::\d+)?\b/.test(value) ||
    /\b(?:channel|account)\s*(?:id|#)?\s*[:=]?\s*\d+\b/i.test(value) ||
    /\b(?:authorization|bearer|api[_ -]?key|secret|access[_ -]?token)\b/i.test(
      value,
    ) ||
    /\b(?:sk|rk|pk)-[a-z0-9_-]{8,}\b/i.test(value) ||
    /(?:\/var\/|\/home\/|\/users\/|[a-z]:\\)/i.test(value) ||
    /\b(?:[a-z0-9-]+\.)+[a-z]{2,}(?::\d{2,5})?\b/i.test(value) ||
    /\b[a-z][a-z0-9_-]{2,}:\d{2,5}\b/i.test(value) ||
    /\b(?:channel|account)[_:-][a-z0-9_-]+\b/i.test(value)
  ) {
    return safeFallback;
  }
  return value;
};

export class OnlineExperienceContractError extends Error {
  constructor(code, message = DEFAULT_FAILURE_MESSAGE, details = {}) {
    super(sanitizeOnlineExperienceMessage(message));
    this.name = 'OnlineExperienceContractError';
    this.code = code;
    this.requestId = details.requestId ?? null;
    this.retryable = details.retryable === true;
    this.data = details.data ?? null;
  }
}

const responseHeader = (response, name) => {
  const headers = response?.headers;
  if (typeof headers?.get === 'function') return headers.get(name);
  const key = Object.keys(headers ?? {}).find(
    (candidate) => candidate.toLowerCase() === name.toLowerCase(),
  );
  return key ? headers[key] : null;
};

export const unwrapOnlineExperienceResponse = (response) => {
  const body = response?.data;
  if (
    body == null ||
    (body?.success === true &&
      !Object.prototype.hasOwnProperty.call(body, 'data'))
  ) {
    throw new OnlineExperienceContractError(
      'INVALID_API_RESPONSE',
      '服务返回了无效响应，请重试。',
    );
  }
  if (body?.success === false) {
    const failure =
      body.error && typeof body.error === 'object' ? body.error : body;
    throw new OnlineExperienceContractError(
      failure.code ||
        failure.error_code ||
        body.code ||
        body.error_code ||
        'BUSINESS_REQUEST_FAILED',
      failure.message ||
        failure.error_message ||
        body.message ||
        body.error_message ||
        DEFAULT_FAILURE_MESSAGE,
      {
        requestId:
          failure.request_id ??
          failure.requestId ??
          body.request_id ??
          body.requestId ??
          responseHeader(response, 'x-oneapi-request-id') ??
          responseHeader(response, 'x-request-id') ??
          null,
        retryable: failure.retryable ?? body.retryable,
        data: body.data ?? failure.data ?? null,
      },
    );
  }
  return body?.success === true ? body.data : body;
};

const legacyOnlineExperienceBootstrap = () => ({
  surface: 'legacy',
  rolloutVersion: null,
  capabilities: [],
});

export const normalizeOnlineExperienceBootstrap = (response) => {
  let payload;
  try {
    payload = unwrapOnlineExperienceResponse(response);
  } catch {
    return legacyOnlineExperienceBootstrap();
  }

  const rolloutVersion = payload?.rollout_version ?? payload?.rolloutVersion;
  if (
    payload?.surface !== 'v3' ||
    typeof rolloutVersion !== 'string' ||
    rolloutVersion.trim() === '' ||
    !Array.isArray(payload.capabilities)
  ) {
    return legacyOnlineExperienceBootstrap();
  }

  const capabilities = payload.capabilities.map((capability) => {
    const operations = Array.isArray(capability?.operations)
      ? Array.from(
          new Set(
            capability.operations.filter(
              (operation) =>
                typeof operation === 'string' && operation.trim() !== '',
            ),
          ),
        )
      : null;
    if (
      typeof capability?.model !== 'string' ||
      capability.model.trim() === '' ||
      typeof capability?.group !== 'string' ||
      capability.group.trim() === '' ||
      operations === null ||
      operations.length !== capability.operations.length
    ) {
      return null;
    }
    const extras = {};
    for (const key of [
      'seconds',
      'durations',
      'allowed_seconds',
      'resolution',
      'resolutions',
      'sizes',
      'ratio',
      'ratios',
      'aspect_ratio',
      'aspect_ratios',
      'qualities',
      'quality',
      'constraints',
      'default_seconds',
      'default_resolution',
      'default_ratio',
    ]) {
      if (capability[key] != null) extras[key] = capability[key];
    }
    return {
      model: capability.model,
      group: capability.group,
      operations,
      ...extras,
    };
  });

  if (capabilities.some((capability) => capability === null)) {
    return legacyOnlineExperienceBootstrap();
  }

  return {
    surface: 'v3',
    rolloutVersion,
    capabilities,
  };
};

export const classifyOnlineExperienceError = (error) => {
  if (error?.name === 'AbortError') {
    return {
      status: 'cancelled',
      code: 'REQUEST_CANCELLED',
      message: '操作已取消。',
    };
  }
  if (error instanceof OnlineExperienceContractError) {
    return {
      status: 'failed',
      code: error.code,
      message: error.message,
    };
  }
  return {
    status: 'failed',
    code: 'REQUEST_FAILED',
    message: DEFAULT_FAILURE_MESSAGE,
  };
};

export const normalizeImageGenerationResult = (payload) => {
  const usableImages = Array.isArray(payload?.data)
    ? payload.data.filter(
        (item) =>
          item &&
          ((typeof item.url === 'string' && item.url.trim() !== '') ||
            (typeof item.b64_json === 'string' && item.b64_json.trim() !== '')),
      )
    : [];
  if (usableImages.length === 0) {
    throw new OnlineExperienceContractError(
      'IMAGE_EMPTY_RESULT',
      '图片服务未返回可用结果，请重试。',
    );
  }
  return { ...payload, data: usableImages };
};

export const normalizeOnlineExperienceSsePayload = (payload) => {
  if (payload?.error) {
    throw new OnlineExperienceContractError(
      payload.error.code || 'SSE_REQUEST_FAILED',
      payload.error.message || DEFAULT_FAILURE_MESSAGE,
    );
  }
  if (payload?.success === false) {
    throw new OnlineExperienceContractError(
      payload.code || 'BUSINESS_REQUEST_FAILED',
      payload.message || DEFAULT_FAILURE_MESSAGE,
    );
  }
  return payload;
};

export const requireReadyOnlineArtifact = (artifact) => {
  if (!artifact?.id || artifact.status !== 'ready') {
    throw new OnlineExperienceContractError(
      'ARTIFACT_NOT_READY',
      '任务已结束，但文件还没准备好，请稍后重试。',
    );
  }
  return artifact;
};

export const canReportChatSuccess = ({
  streamDone = false,
  pendingToolCount = 0,
  hasRenderableOutput = true,
} = {}) =>
  streamDone === true && pendingToolCount === 0 && hasRenderableOutput === true;

export const isConsumerCustomRequestEnabled = ({
  showCustomRequestEditor = true,
  customRequestMode = false,
} = {}) => showCustomRequestEditor === true && customRequestMode === true;

export const isConsumerDebugEnabled = ({
  showDebugPanelToggle = true,
  showDebugPanel = false,
} = {}) => showDebugPanelToggle === true && showDebugPanel === true;

export const takeCommittedOnlineExperienceTransports = (
  pendingTransports,
  messages,
) => {
  if (!(pendingTransports instanceof Map)) return [];
  const committedIds = new Set(
    (Array.isArray(messages) ? messages : [])
      .map((message) => message?.id)
      .filter(Boolean),
  );
  const ready = [];
  for (const [messageId, start] of pendingTransports.entries()) {
    if (!committedIds.has(messageId)) continue;
    pendingTransports.delete(messageId);
    if (typeof start === 'function') ready.push(start);
  }
  return ready;
};

export const settleOnlineExperienceMessagesForContextSwitch = (
  messages,
  pausedOperationByMessageId = {},
) =>
  (Array.isArray(messages) ? messages : []).map((message) => {
    if (!['loading', 'incomplete'].includes(message?.status)) return message;
    if (message.onlineTaskId) {
      return {
        ...message,
        status: 'paused',
        transportPaused: true,
        content: '已暂停等待，任务仍在后台运行，可稍后查看结果。',
        onlineOperation:
          pausedOperationByMessageId[message.id] || message.onlineOperation,
      };
    }
    return {
      ...message,
      status: 'cancelled',
      content: message.content || '已停止',
    };
  });
