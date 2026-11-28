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

import React, { useEffect, useRef, useState } from 'react';
import {
  Banner,
  Button,
  Col,
  Form,
  Input,
  Modal,
  Row,
  Select,
  Space,
  Spin,
  Table,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import {
  IconDelete,
  IconKey,
  IconMail,
  IconPlay,
  IconRefresh,
  IconSave,
  IconSearch,
} from '@douyinfe/semi-icons';
import {
  API,
  compareObjects,
  showError,
  showSuccess,
  showWarning,
  isRoot,
  toBoolean,
} from '../../../helpers';
import { useTranslation } from 'react-i18next';
import {
  buildRiskEventAuditParams,
  defaultRiskEventAuditFilters,
} from './risk-event-audit';

const modeOptions = [
  { label: '关闭', value: 'off' },
  { label: '影子模式', value: 'shadow' },
  { label: '强制拦截', value: 'enforce' },
];

const autoUserDisableModeOptions = [
  { label: '关闭', value: 'off' },
  { label: '影子模式', value: 'shadow' },
  { label: '自动临停/封禁', value: 'enforce' },
];

const statusOptions = [
  { label: '未处理', value: 'open' },
  { label: '已忽略', value: 'dismissed' },
  { label: '已警告', value: 'warned' },
  { label: '已限制', value: 'restricted' },
  { label: '已冻结', value: 'frozen' },
  { label: '已停用', value: 'disabled' },
  { label: '临时停用', value: 'temporary_disabled' },
  { label: '已解决', value: 'resolved' },
];

const signalOptions = [
  { label: 'OpenAI identifier blocked', value: 'identifier_blocked' },
  { label: '上游 policy violation', value: 'policy_violation' },
  { label: 'OpenAI moderation flagged', value: 'moderation_flagged' },
];

const riskEventPolicyFamilyOptions = [
  { label: 'OpenAI Cyber 命中', value: 'cyber_policy' },
  { label: '全部风控类型', value: '' },
];

const riskEventProviderOptions = [
  { label: '全部 Provider', value: '' },
  { label: 'OpenAI', value: 'openai' },
];

const riskEventSourceOptions = [
  { label: '全部事件来源', value: '' },
  { label: 'OpenAI Safety Identifier', value: 'openai_safety_identifier' },
  { label: 'OpenAI Moderation', value: 'openai_moderation' },
  { label: '上游策略错误', value: 'upstream_policy_error' },
  { label: '本地敏感词', value: 'local_sensitive_word' },
  { label: '限速', value: 'rate_limit' },
  { label: '人工处置', value: 'manual' },
  { label: '自动处置', value: 'auto' },
];

const riskEventWhitelistOptions = [
  { label: '全部白名单状态', value: '' },
  { label: '仅白名单事件', value: 'true' },
  { label: '排除白名单事件', value: 'false' },
];

const riskEventRangeOptions = [
  { label: '最近 24 小时', value: '1' },
  { label: '最近 7 天', value: '7' },
  { label: '最近 30 天', value: '30' },
  { label: '最近 90 天', value: '90' },
  { label: '全部留存记录', value: '0' },
];

const statusColorMap = {
  open: 'orange',
  dismissed: 'grey',
  warned: 'yellow',
  restricted: 'red',
  frozen: 'red',
  disabled: 'red',
  temporary_disabled: 'red',
  resolved: 'green',
};

const reviewStatusLabelMap = {
  open: '待审核',
  dismissed: '已忽略',
  warned: '已警告',
  restricted: '已限制',
  frozen: '已冻结',
  disabled: '已停用',
  temporary_disabled: '临时停用',
  resolved: '已解决',
};

const riskStateLabelMap = {
  clear: '风控正常',
  watch: '观察中',
  throttled: '已限速',
  review: '待复核',
  restricted: '已限制',
  frozen: '已冻结',
};

const riskReasonLabelMap = {
  manual_temp_disable_user: '手动临时停用',
  auto_temp_disable_user: '自动临时停用',
  manual_disable_user: '手动停用',
  auto_disable_user: '自动封禁',
  manual_freeze: '手动冻结',
  manual_unfreeze: '手动解冻',
  manual_temp_restore_user: '临停已恢复',
  manual_enable_user: '手动启用',
  auto_cyber_warning: 'Cyber 首次预警',
};

const temporaryDisableReasonCodes = [
  'manual_temp_disable_user',
  'auto_temp_disable_user',
];

const permanentDisableReasonCodes = [
  'manual_disable_user',
  'auto_disable_user',
];

const actionLabelMap = {
  dismiss: '忽略',
  warn: '标记警告',
  restrict_provider: '限制 OpenAI 7 天',
  disable_user_6h_notify: '停用6小时并发邮件',
  disable_user_notify: '停用账号并发邮件',
  unrestrict: '解除限制',
  unfreeze: '解除冻结',
};

const timelineSignalMap = {
  identifier_blocked: { label: '安全标识命中', color: 'red' },
  policy_violation: { label: '上游策略命中', color: 'red' },
  moderation_flagged: { label: 'Moderation 命中', color: 'red' },
  manual_dismiss: { label: '人工忽略', color: 'grey' },
  manual_warn: { label: '人工警告', color: 'yellow' },
  manual_restrict_provider: { label: '人工限制 Provider', color: 'red' },
  manual_unrestrict_provider: { label: '人工解除限制', color: 'green' },
  manual_freeze: { label: '人工冻结', color: 'red' },
  manual_unfreeze: { label: '人工解冻', color: 'green' },
  manual_disable_user: { label: '人工停用账号', color: 'red' },
  manual_temp_disable_user: { label: '人工临时停用', color: 'red' },
  manual_temp_restore_user: { label: '临停恢复', color: 'green' },
  manual_enable_user: { label: '人工启用账号', color: 'green' },
  auto_temp_disable_user: { label: '自动临时停用', color: 'red' },
  auto_disable_user: { label: '自动封禁账号', color: 'red' },
  auto_cyber_warning: { label: 'Cyber 首次预警', color: 'orange' },
};

const moderationCategoryLabelMap = {
  harassment: '骚扰/辱骂/攻击类内容',
  'harassment/threatening': '威胁性骚扰/攻击',
  hate: '仇恨内容',
  'hate/threatening': '威胁性仇恨内容',
  illicit: '违法违规协助',
  'illicit/violent': '暴力违法协助',
  'self-harm': '自伤相关内容',
  'self-harm/intent': '自伤意图',
  'self-harm/instructions': '自伤方法',
  sexual: '性相关内容',
  'sexual/minors': '未成年人性相关内容',
  violence: '暴力内容',
  'violence/graphic': '血腥暴力内容',
};

function formatTime(value) {
  if (!value) return '-';
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return date.toLocaleString();
}

function formatJson(value) {
  if (!value) return '{}';
  try {
    return JSON.stringify(JSON.parse(value), null, 2);
  } catch {
    return value;
  }
}

function parseJsonObject(value) {
  if (!value) return {};
  try {
    const parsed = JSON.parse(value);
    return parsed && typeof parsed === 'object' && !Array.isArray(parsed)
      ? parsed
      : {};
  } catch {
    return {};
  }
}

function formatIdName(id, name) {
  if (!id) return '-';
  return name ? `#${id} ${name}` : `#${id}`;
}

function formatRiskEventError(record) {
  const metadata = parseJsonObject(record?.metadata_json);
  const statusCode = metadata.status_code ? `HTTP ${metadata.status_code}` : '';
  const code =
    metadata.error_code ||
    metadata.upstream_error_code ||
    metadata.error_type ||
    metadata.upstream_error_type ||
    '';
  return [statusCode, code].filter(Boolean).join(' · ') || '-';
}

function moderationCategoryLabel(category) {
  return moderationCategoryLabelMap[category] || category;
}

function reviewStatusLabel(status) {
  return reviewStatusLabelMap[status] || status || '-';
}

function riskEventSignalLabel(signal) {
  return signalOptions.find((item) => item.value === signal)?.label || signal;
}

function renderRiskEventAuditSummary(summary, t) {
  const metrics = [
    {
      label: '当前筛选事件',
      value: summary?.total || 0,
      color: 'var(--semi-color-text-0)',
    },
    {
      label: 'OpenAI Cyber 命中',
      value: summary?.cyber_policy_events || 0,
      color: 'var(--semi-color-danger)',
    },
    {
      label: '涉及用户',
      value: summary?.distinct_users || 0,
      color: 'var(--semi-color-text-0)',
    },
    {
      label: '涉及渠道账号',
      value: summary?.distinct_channels || 0,
      color: 'var(--semi-color-text-0)',
    },
    {
      label: '白名单事件',
      value: summary?.whitelisted_events || 0,
      color: 'var(--semi-color-warning)',
    },
  ];
  return (
    <div
      style={{
        display: 'grid',
        gridTemplateColumns: 'repeat(auto-fit, minmax(140px, 1fr))',
        borderTop: '1px solid var(--semi-color-border)',
        borderBottom: '1px solid var(--semi-color-border)',
        marginBottom: 12,
      }}
    >
      {metrics.map((metric) => (
        <div
          key={metric.label}
          style={{
            minWidth: 0,
            padding: '10px 12px',
          }}
        >
          <Typography.Text type='tertiary' style={{ fontSize: 12 }}>
            {t(metric.label)}
          </Typography.Text>
          <div
            style={{
              color: metric.color,
              fontSize: 22,
              fontVariantNumeric: 'tabular-nums',
              fontWeight: 600,
              lineHeight: 1.3,
              marginTop: 2,
            }}
          >
            {metric.value}
          </div>
        </div>
      ))}
    </div>
  );
}

function riskReasonLabel(reasonCode) {
  return riskReasonLabelMap[reasonCode] || reasonCode || '';
}

function isTemporaryDisableState(state) {
  return (
    state?.state === 'frozen' &&
    temporaryDisableReasonCodes.includes(state?.reason_code)
  );
}

function isPermanentDisableState(state) {
  return permanentDisableReasonCodes.includes(state?.reason_code);
}

function isClosedDisableReviewStatus(status) {
  return status === 'disabled' || status === 'temporary_disabled';
}

function isAccountRestoreReason(reasonCode) {
  return (
    reasonCode === 'manual_temp_restore_user' ||
    reasonCode === 'manual_enable_user'
  );
}

function isProviderRestrictionActive(providerState) {
  if (!providerState || providerState.state !== 'restricted') {
    return false;
  }
  if (!providerState.expires_at) {
    return true;
  }
  const expiresTime = new Date(providerState.expires_at).getTime();
  return !Number.isFinite(expiresTime) || expiresTime > Date.now();
}

function getCurrentAccountState(record) {
  const userStatus = Number(record?.current_user_status || 0);
  const state = record?.current_user_state || null;
  const providerState = record?.current_provider_state || null;
  const reasonLabel = riskReasonLabel(state?.reason_code);
  const updatedAt = state?.updated_at;
  const untilTime = state?.frozen_until
    ? new Date(state.frozen_until).getTime()
    : NaN;
  const temporaryExpired =
    Number.isFinite(untilTime) && untilTime <= Date.now();

  if (!userStatus && !state && !providerState) {
    return {
      color: 'grey',
      disabled: false,
      label: '账号状态未知',
    };
  }

  if (userStatus === 2 && isTemporaryDisableState(state)) {
    return {
      color: 'red',
      disabled: true,
      label: temporaryExpired ? '用户表停用，临停到期未恢复' : '用户表临停中',
      reasonLabel,
      temporary: true,
      temporaryExpired,
      until: state?.frozen_until,
      updatedAt,
      timeLabel: '停用时间',
    };
  }

  if (userStatus === 2) {
    return {
      color: 'red',
      disabled: true,
      label: isPermanentDisableState(state) ? '用户表已封禁' : '用户表已停用',
      permanent: isPermanentDisableState(state),
      reasonLabel: reasonLabel || 'users.status=disabled',
      updatedAt,
      timeLabel: '停用时间',
    };
  }

  if (state?.state && state.state !== 'clear') {
    return {
      color: state.state === 'frozen' ? 'red' : 'orange',
      disabled: false,
      label: riskStateLabelMap[state.state] || state.state,
      reasonLabel,
      until: state.frozen_until,
      updatedAt,
      timeLabel: isAccountRestoreReason(state?.reason_code)
        ? '恢复时间'
        : '变更时间',
    };
  }

  if (isProviderRestrictionActive(providerState)) {
    return {
      color: 'orange',
      disabled: false,
      label: '服务商限制中',
      reasonLabel: riskReasonLabel(providerState?.reason_code),
      until: providerState?.expires_at,
      updatedAt: providerState?.updated_at,
      timeLabel: '限制时间',
    };
  }

  if (state?.state === 'clear' && (reasonLabel || updatedAt)) {
    return {
      color: 'green',
      disabled: false,
      label: '用户表正常',
      reasonLabel,
      updatedAt,
      timeLabel: isAccountRestoreReason(state?.reason_code)
        ? '恢复时间'
        : '变更时间',
    };
  }

  return {
    color: 'green',
    disabled: false,
    label: '用户表正常',
  };
}

function accountReviewContextNotice(record, accountState) {
  if (!record || accountState?.disabled) return null;
  if (!isClosedDisableReviewStatus(record.status)) return null;
  if (accountState?.reasonLabel && accountState?.updatedAt) return null;
  return record.status === 'temporary_disabled'
    ? '审核单曾临停，当前用户表已启用'
    : '审核单曾停用，当前用户表已启用';
}

function renderCurrentAccountState(record, t) {
  const state = getCurrentAccountState(record);
  const reviewNotice = accountReviewContextNotice(record, state);
  return (
    <Space vertical align='start' spacing={2}>
      <Tag color={state.color}>{t(state.label)}</Tag>
      {state.until ? (
        <Typography.Text type='tertiary' style={{ fontSize: 12 }}>
          {t('预计恢复')}: {formatTime(state.until)}
        </Typography.Text>
      ) : null}
      {state.updatedAt ? (
        <Typography.Text type='tertiary' style={{ fontSize: 12 }}>
          {t(state.timeLabel || '变更时间')}: {formatTime(state.updatedAt)}
        </Typography.Text>
      ) : null}
      {state.reasonLabel ? (
        <Typography.Text type='tertiary' style={{ fontSize: 12 }}>
          {t(state.reasonLabel)}
        </Typography.Text>
      ) : null}
      {reviewNotice ? (
        <Typography.Text
          style={{ color: 'var(--semi-color-warning)', fontSize: 12 }}
        >
          {t(reviewNotice)}
        </Typography.Text>
      ) : null}
    </Space>
  );
}

function currentAccountActionHint(accountState, t) {
  if (accountState.temporaryExpired) {
    return t('临停已到期，先确认恢复状态');
  }
  if (accountState.temporary) {
    return t('账号临时停用中，无需重复停用');
  }
  return t('账号已停用，无需重复停用');
}

function numericValue(value) {
  if (typeof value === 'number') return value;
  if (typeof value === 'string' && value.trim() !== '') {
    const parsed = Number(value);
    return Number.isFinite(parsed) ? parsed : null;
  }
  return null;
}

function riskCategoryKeysFromRecord(record) {
  const categories = parseJsonObject(record?.categories_json);
  const metadata = parseJsonObject(record?.metadata_json);
  let keys = Object.keys(categories).filter((key) => Boolean(categories[key]));
  if (!keys.length && Array.isArray(metadata.categories)) {
    keys = metadata.categories.filter(Boolean);
  }
  if (!keys.length && metadata.top_category) {
    keys = [metadata.top_category];
  }
  return Array.from(new Set(keys)).sort();
}

function riskCategoryEntriesFromRecord(record) {
  const scores = parseJsonObject(record?.scores_json);
  const metadata = parseJsonObject(record?.metadata_json);
  return riskCategoryKeysFromRecord(record).map((key) => ({
    key,
    label: moderationCategoryLabel(key),
    score:
      scores[key] !== undefined
        ? numericValue(scores[key])
        : key === metadata.top_category
          ? numericValue(metadata.top_score)
          : null,
  }));
}

function renderRiskCategoryTags(record) {
  const entries = riskCategoryEntriesFromRecord(record);
  if (!entries.length) return '-';
  return (
    <Space wrap>
      {entries.map((entry) => (
        <Tag color='red' key={entry.key} title={entry.key}>
          {entry.label}
        </Tag>
      ))}
    </Space>
  );
}

function formatRiskEventTopScore(record) {
  const metadata = parseJsonObject(record?.metadata_json);
  const metadataScore = numericValue(metadata.top_score);
  if (metadataScore !== null) return metadataScore.toFixed(3);
  const entries = riskCategoryEntriesFromRecord(record)
    .map((entry) => entry.score)
    .filter((score) => score !== null);
  if (!entries.length) return '-';
  return Math.max(...entries).toFixed(3);
}

function timelineSignalConfig(event) {
  return (
    timelineSignalMap[event?.signal] || {
      label: riskReasonLabel(event?.signal) || event?.signal || '风控事件',
      color: event?.severity === 'info' ? 'grey' : 'orange',
    }
  );
}

function timelineMetadataItems(event, t) {
  const metadata = parseJsonObject(event?.metadata_json);
  const items = [];
  if (metadata.actor) items.push(`${t('操作者')}: ${metadata.actor}`);
  if (metadata.review_item_id) {
    items.push(`${t('审核项')}: #${metadata.review_item_id}`);
  }
  if (metadata.trigger_event_id) {
    items.push(`${t('触发事件')}: #${metadata.trigger_event_id}`);
  }
  const restoreAt =
    metadata.temporary_disable_until || metadata.expires_at || null;
  if (restoreAt) items.push(`${t('预计恢复')}: ${formatTime(restoreAt)}`);
  if (event?.request_id) items.push(`Request ID: ${event.request_id}`);
  if (event?.model_name) items.push(`${t('模型')}: ${event.model_name}`);
  return items;
}

function timelineReason(event) {
  const metadata = parseJsonObject(event?.metadata_json);
  return metadata.reason_summary || event?.reason_summary || '';
}

function renderAccountTimeline(detailItem, t) {
  const events = detailItem?.timeline || [];
  if (!events.length) {
    return (
      <Typography.Text type='tertiary'>{t('暂无账号时间线')}</Typography.Text>
    );
  }
  return (
    <div style={{ marginTop: 8, marginBottom: 16 }}>
      {events.map((event) => {
        const config = timelineSignalConfig(event);
        const metadataItems = timelineMetadataItems(event, t);
        const reason = timelineReason(event);
        const reasonLabel = riskReasonLabelMap[event.signal];
        return (
          <div
            key={`risk-timeline-${event.id}`}
            style={{
              display: 'grid',
              gridTemplateColumns: '170px minmax(0, 1fr)',
              gap: 12,
              padding: '10px 0',
              borderBottom: '1px solid var(--semi-color-border)',
            }}
          >
            <Typography.Text type='tertiary'>
              {formatTime(event.created_at)}
            </Typography.Text>
            <Space vertical align='start' spacing={4}>
              <Space wrap>
                <Tag color={config.color}>{t(config.label)}</Tag>
                <Typography.Text strong>
                  {t(reasonLabel || config.label)}
                </Typography.Text>
              </Space>
              {reason ? <Typography.Text>{reason}</Typography.Text> : null}
              {metadataItems.length ? (
                <Space wrap>
                  {metadataItems.map((item) => (
                    <Typography.Text
                      key={item}
                      type='tertiary'
                      style={{ fontSize: 12 }}
                    >
                      {item}
                    </Typography.Text>
                  ))}
                </Space>
              ) : null}
            </Space>
          </div>
        );
      })}
    </div>
  );
}

export default function SettingsRiskControl(props) {
  const { t } = useTranslation();
  const activeSection = props.activeSection || 'all';
  const showSettings = activeSection === 'all' || activeSection === 'settings';
  const showEvents = activeSection === 'all' || activeSection === 'events';
  const showReview = activeSection === 'all' || activeSection === 'review';
  const refForm = useRef();
  const [loading, setLoading] = useState(false);
  const [providerLoading, setProviderLoading] = useState(false);
  const [eventLoading, setEventLoading] = useState(false);
  const [reviewLoading, setReviewLoading] = useState(false);
  const [detailLoading, setDetailLoading] = useState(false);
  const [apiKey, setApiKey] = useState('');
  const [riskEvents, setRiskEvents] = useState([]);
  const [riskEventTotal, setRiskEventTotal] = useState(0);
  const [riskEventSummary, setRiskEventSummary] = useState({
    total: 0,
    cyber_policy_events: 0,
    whitelisted_events: 0,
    distinct_users: 0,
    distinct_channels: 0,
  });
  const [riskEventPage, setRiskEventPage] = useState(1);
  const [riskEventPageSize, setRiskEventPageSize] = useState(20);
  const [riskEventFilters, setRiskEventFilters] = useState({
    ...defaultRiskEventAuditFilters,
  });
  const [riskEventDetail, setRiskEventDetail] = useState(null);
  const [reviewItems, setReviewItems] = useState([]);
  const [reviewTotal, setReviewTotal] = useState(0);
  const [reviewPage, setReviewPage] = useState(1);
  const [reviewPageSize, setReviewPageSize] = useState(10);
  const [reviewFilters, setReviewFilters] = useState({
    status: 'open',
    signal: '',
    user_id: '',
  });
  const [detailItem, setDetailItem] = useState(null);
  const [provider, setProvider] = useState({
    configured: false,
    base_url: 'https://api.openai.com',
    model: 'omni-moderation-latest',
    timeout_ms: 2000,
  });
  const [inputs, setInputs] = useState({
    RiskControlEnabled: false,
    RiskControlMode: 'off',
    RiskControlOpenAISafetyIdentifierMode: 'off',
    RiskControlOpenAIModerationMode: 'off',
    RiskControlOpenAIModerationBaseURL: 'https://api.openai.com',
    RiskControlOpenAIModerationModel: 'omni-moderation-latest',
    RiskControlOpenAIModerationTimeoutMs: 2000,
    RiskControlOpenAIModerationUserCooldownSeconds: 3600,
    RiskControlOpenAIModerationActionMinScore: 0.8,
    RiskControlOpenAIModerationActionCategories:
      'sexual,sexual/minors,self-harm,self-harm/intent,self-harm/instructions,illicit/violent',
    RiskControlAutoUserDisableMode: 'off',
    RiskControlUserWhitelist: '',
    RiskControlFailOpen: true,
    RiskControlContactQQ: '1366283741',
  });
  const [inputsRow, setInputsRow] = useState(inputs);
  const canDisableUser = isRoot();

  const fetchProvider = async () => {
    const res = await API.get('/api/risk/root/moderation_provider');
    const { success, message, data } = res.data;
    if (!success) {
      showError(message);
      return;
    }
    setProvider(data);
  };

  const onSubmit = async () => {
    const updateArray = compareObjects(inputs, inputsRow);
    if (!updateArray.length) return showWarning(t('你似乎并没有修改什么'));
    setLoading(true);
    try {
      if (updateArray.some((item) => item.key === 'RiskControlUserWhitelist')) {
        const latestOptions = await API.get('/api/option/');
        const latestWhitelist =
          latestOptions.data?.data?.find(
            (item) => item.key === 'RiskControlUserWhitelist',
          )?.value || '';
        if (
          latestOptions.data?.success &&
          latestWhitelist !== (inputsRow.RiskControlUserWhitelist || '')
        ) {
          showError(t('风控白名单已被其他操作更新，请刷新后再保存'));
          props.refresh();
          return;
        }
      }
      const responses = await Promise.all(
        updateArray.map((item) => {
          let value = inputs[item.key];
          if (typeof value === 'boolean') value = String(value);
          return API.put('/api/option/', {
            key: item.key,
            value,
          });
        }),
      );
      const failed = responses.find((res) => !res.data?.success);
      if (failed) {
        showError(failed.data?.message || t('保存失败，请重试'));
        return;
      }
      const currentInputs = structuredClone(inputs);
      setInputsRow(currentInputs);
      refForm.current?.setValues(currentInputs);
      showSuccess(t('保存成功'));
      props.refresh();
      if (canDisableUser) {
        fetchProvider();
      }
    } catch {
      showError(t('保存失败，请重试'));
    } finally {
      setLoading(false);
    }
  };

  const saveApiKey = async () => {
    const value = apiKey.trim();
    if (!value) return showWarning(t('请输入 OpenAI Platform API Key'));
    setProviderLoading(true);
    try {
      const res = await API.put('/api/risk/root/moderation_provider/key', {
        api_key: value,
      });
      const { success, message, data } = res.data;
      if (!success) return showError(message);
      setProvider(data);
      setApiKey('');
      showSuccess(t('保存成功'));
    } catch {
      showError(t('保存失败，请重试'));
    } finally {
      setProviderLoading(false);
    }
  };

  const clearApiKey = async () => {
    setProviderLoading(true);
    try {
      const res = await API.put('/api/risk/root/moderation_provider/key', {
        clear: true,
      });
      const { success, message, data } = res.data;
      if (!success) return showError(message);
      setProvider(data);
      setApiKey('');
      showSuccess(t('已清空'));
    } catch {
      showError(t('清空失败，请重试'));
    } finally {
      setProviderLoading(false);
    }
  };

  const testProvider = async () => {
    setProviderLoading(true);
    try {
      const res = await API.post('/api/risk/root/moderation_provider/test');
      const { success, message, data } = res.data;
      if (!success) return showError(message);
      showSuccess(
        `${t('测试成功')}: ${data.model || provider.model || 'omni-moderation-latest'}`,
      );
      fetchProvider();
    } catch {
      showError(t('测试失败，请重试'));
    } finally {
      setProviderLoading(false);
    }
  };

  const fetchRiskEvents = async (
    page = riskEventPage,
    pageSize = riskEventPageSize,
    filters = riskEventFilters,
  ) => {
    setEventLoading(true);
    try {
      const params = buildRiskEventAuditParams(page, pageSize, filters);
      const res = await API.get(`/api/risk/admin/events?${params}`);
      const { success, message, data } = res.data;
      if (!success) return showError(message);
      setRiskEvents(data.items || []);
      setRiskEventTotal(data.total || 0);
      setRiskEventSummary(
        data.summary || {
          total: 0,
          cyber_policy_events: 0,
          whitelisted_events: 0,
          distinct_users: 0,
          distinct_channels: 0,
        },
      );
      setRiskEventPage(data.page || page);
      setRiskEventPageSize(data.page_size || pageSize);
    } catch {
      showError(t('风控事件溯源加载失败'));
    } finally {
      setEventLoading(false);
    }
  };

  const resetRiskEventFilters = () => {
    const nextFilters = { ...defaultRiskEventAuditFilters };
    setRiskEventFilters(nextFilters);
    fetchRiskEvents(1, riskEventPageSize, nextFilters);
  };

  const fetchReviewItems = async (
    page = reviewPage,
    pageSize = reviewPageSize,
    filters = reviewFilters,
  ) => {
    setReviewLoading(true);
    try {
      const params = new URLSearchParams({
        p: String(page),
        page_size: String(pageSize),
      });
      if (filters.status) params.set('status', filters.status);
      if (filters.signal) params.set('signal', filters.signal);
      if (filters.user_id) params.set('user_id', filters.user_id);
      const res = await API.get(`/api/risk/admin/review_items?${params}`);
      const { success, message, data } = res.data;
      if (!success) return showError(message);
      setReviewItems(data.items || []);
      setReviewTotal(data.total || 0);
      setReviewPage(data.page || page);
      setReviewPageSize(data.page_size || pageSize);
    } catch {
      showError(t('风控审核队列加载失败'));
    } finally {
      setReviewLoading(false);
    }
  };

  const applyReviewAction = async (record, action) => {
    const isDisableAction = action === 'disable_user_notify';
    const isTemporaryDisableAction = action === 'disable_user_6h_notify';
    const expiresAt =
      action === 'restrict_provider'
        ? new Date(Date.now() + 7 * 24 * 60 * 60 * 1000).toISOString()
        : '';
    Modal.confirm({
      title: t(actionLabelMap[action] || action),
      content:
        isDisableAction || isTemporaryDisableAction
          ? `${t('用户')} #${record.user_id} · ${record.signal} · ${
              isTemporaryDisableAction
                ? t('将停用该账号 6 小时，到期自动恢复并发送邮件通知')
                : t('将停用该账号并发送邮件通知')
            }`
          : `${t('用户')} #${record.user_id} · ${record.signal}`,
      onOk: async () => {
        setReviewLoading(true);
        try {
          const res = await API.post(
            `/api/risk/admin/review_items/${record.id}/action`,
            {
              action,
              reason_summary: actionLabelMap[action] || action,
              expires_at: expiresAt,
            },
          );
          const { success, message } = res.data;
          if (!success) return showError(message);
          showSuccess(t('处理成功'));
          fetchReviewItems();
        } catch {
          showError(t('处理失败，请重试'));
        } finally {
          setReviewLoading(false);
        }
      },
    });
  };

  const openReviewDetail = async (record) => {
    if (!record?.id) return;
    setDetailLoading(true);
    try {
      const res = await API.get(`/api/risk/admin/review_items/${record.id}`);
      const { success, message, data } = res.data;
      if (!success) return showError(message);
      setDetailItem(data);
    } catch {
      showError(t('风控详情加载失败'));
    } finally {
      setDetailLoading(false);
    }
  };

  const detailEventColumns = [
    {
      title: t('时间'),
      dataIndex: 'created_at',
      render: formatTime,
      width: 170,
    },
    {
      title: t('Request ID'),
      dataIndex: 'request_id',
      render: (value) =>
        value ? (
          <Typography.Text style={{ fontFamily: 'monospace' }}>
            {value}
          </Typography.Text>
        ) : (
          '-'
        ),
      width: 280,
    },
    {
      title: t('模型'),
      dataIndex: 'model_name',
      render: (value) => value || '-',
      width: 130,
    },
    {
      title: t('类别'),
      render: (_, record) => renderRiskCategoryTags(record),
      width: 220,
    },
    {
      title: t('最高分'),
      render: (_, record) => formatRiskEventTopScore(record),
      width: 90,
    },
    {
      title: t('渠道'),
      render: (_, record) =>
        formatIdName(record.channel_id, record.channel_name),
      width: 160,
    },
    {
      title: t('令牌'),
      render: (_, record) => formatIdName(record.token_id, record.token_name),
      width: 150,
    },
    {
      title: t('上游错误'),
      render: (_, record) => formatRiskEventError(record),
      width: 180,
    },
  ];

  const riskEventColumns = [
    {
      title: t('时间'),
      dataIndex: 'created_at',
      render: formatTime,
      width: 180,
    },
    {
      title: t('上游账号风险'),
      width: 210,
      render: (_, record) => (
        <Space vertical align='start' spacing={4}>
          {record.provider_account_alert ? (
            <Tag color='red'>{t('OpenAI Cyber 命中')}</Tag>
          ) : (
            <Tag color='blue'>
              {t(riskEventSignalLabel(record.signal) || '风控事件')}
            </Tag>
          )}
          <Typography.Text type='tertiary' style={{ fontSize: 12 }}>
            {record.provider_account_alert
              ? t('可能触发渠道账号警告邮件')
              : record.source || '-'}
          </Typography.Text>
          {record.risk_whitelisted ? (
            <Tag color='orange'>{t('风控白名单')}</Tag>
          ) : null}
        </Space>
      ),
    },
    {
      title: t('用户'),
      width: 190,
      render: (_, record) => {
        const currentStatus = Number(record.current_user_status);
        return (
          <Space vertical align='start' spacing={2}>
            <Typography.Text strong>
              {formatIdName(record.user_id, record.username)}
            </Typography.Text>
            <Tag
              color={
                currentStatus === 2
                  ? 'red'
                  : currentStatus === 1
                    ? 'green'
                    : 'grey'
              }
            >
              {currentStatus === 2
                ? t('当前已停用')
                : currentStatus === 1
                  ? t('当前可用')
                  : t('账号状态未知')}
            </Tag>
          </Space>
        );
      },
    },
    {
      title: t('渠道账号'),
      width: 230,
      render: (_, record) => (
        <Space vertical align='start' spacing={2}>
          <Typography.Text strong>
            {formatIdName(record.channel_id, record.channel_name)}
          </Typography.Text>
          {record.channel_group ? (
            <Typography.Text type='tertiary' style={{ fontSize: 12 }}>
              {record.channel_group}
            </Typography.Text>
          ) : null}
        </Space>
      ),
    },
    {
      title: t('模型'),
      dataIndex: 'model_name',
      render: (value) => value || '-',
      width: 130,
    },
    {
      title: t('Request ID'),
      dataIndex: 'request_id',
      render: (value) =>
        value ? (
          <Typography.Text
            copyable={{ content: value }}
            style={{
              display: 'inline-block',
              fontFamily: 'monospace',
              maxWidth: 260,
              overflowWrap: 'anywhere',
            }}
          >
            {value}
          </Typography.Text>
        ) : (
          '-'
        ),
      width: 300,
    },
    {
      title: t('上游错误'),
      width: 190,
      render: (_, record) => (
        <Space vertical align='start' spacing={3}>
          <Typography.Text>
            {record.upstream_error_code || formatRiskEventError(record)}
          </Typography.Text>
          {record.upstream_error_type ? (
            <Typography.Text type='tertiary' style={{ fontSize: 12 }}>
              {record.upstream_error_type}
            </Typography.Text>
          ) : null}
          <Tag color={record.action === 'review' ? 'orange' : 'grey'}>
            {record.action || '-'}
          </Tag>
        </Space>
      ),
    },
    {
      title: t('审核关联'),
      width: 150,
      render: (_, record) =>
        record.review_item_id ? (
          <Space vertical align='start' spacing={3}>
            <Typography.Text strong>#{record.review_item_id}</Typography.Text>
            <Tag color={statusColorMap[record.review_status] || 'grey'}>
              {t(reviewStatusLabel(record.review_status))}
            </Tag>
          </Space>
        ) : (
          <Typography.Text type='tertiary'>
            {t('未进入审核队列')}
          </Typography.Text>
        ),
    },
    {
      title: t('操作'),
      width: 90,
      fixed: 'right',
      render: (_, record) => (
        <Button size='small' onClick={() => setRiskEventDetail(record)}>
          {t('详情')}
        </Button>
      ),
    },
  ];

  const reviewColumns = [
    {
      title: t('用户'),
      dataIndex: 'user_id',
      render: (value) => `#${value}`,
      width: 90,
    },
    {
      title: t('信号'),
      dataIndex: 'signal',
      render: (value, record) => (
        <Space vertical align='start' spacing={4}>
          <Tag color='blue'>{value}</Tag>
          <Tag color={statusColorMap[record.status] || 'grey'}>
            {t(reviewStatusLabel(record.status))}
          </Tag>
        </Space>
      ),
      width: 190,
    },
    {
      title: t('账号当前状态'),
      render: (_, record) => renderCurrentAccountState(record, t),
      width: 230,
    },
    {
      title: t('次数'),
      dataIndex: 'event_count',
      width: 80,
    },
    {
      title: t('类别'),
      render: (_, record) => renderRiskCategoryTags(record),
      width: 220,
    },
    {
      title: t('最近命中'),
      dataIndex: 'last_event_at',
      render: formatTime,
      width: 180,
    },
    {
      title: t('原因'),
      dataIndex: 'reason_summary',
      render: (value) => value || '-',
    },
    {
      title: t('操作'),
      width: 520,
      render: (_, record) => {
        const accountState = getCurrentAccountState(record);
        const canApplyDisableActions = canDisableUser && !accountState.disabled;
        return (
          <Space wrap>
            <Button size='small' onClick={() => openReviewDetail(record)}>
              {t('详情')}
            </Button>
            {record.status === 'open' ? (
              <>
                <Button
                  size='small'
                  type='tertiary'
                  onClick={() => applyReviewAction(record, 'dismiss')}
                >
                  {t('忽略')}
                </Button>
                {accountState.disabled ? (
                  <Typography.Text type='tertiary' style={{ fontSize: 12 }}>
                    {currentAccountActionHint(accountState, t)}
                  </Typography.Text>
                ) : (
                  <>
                    <Button
                      size='small'
                      type='warning'
                      onClick={() => applyReviewAction(record, 'warn')}
                    >
                      {t('警告')}
                    </Button>
                    <Button
                      size='small'
                      type='danger'
                      onClick={() =>
                        applyReviewAction(record, 'restrict_provider')
                      }
                    >
                      {t('限制7天')}
                    </Button>
                  </>
                )}
                {canApplyDisableActions ? (
                  <>
                    <Button
                      size='small'
                      type='danger'
                      icon={<IconMail />}
                      onClick={() =>
                        applyReviewAction(record, 'disable_user_6h_notify')
                      }
                    >
                      {t('停用6小时')}
                    </Button>
                    <Button
                      size='small'
                      type='danger'
                      icon={<IconMail />}
                      onClick={() =>
                        applyReviewAction(record, 'disable_user_notify')
                      }
                    >
                      {t('停用并通知')}
                    </Button>
                  </>
                ) : null}
              </>
            ) : record.status === 'restricted' ||
              isProviderRestrictionActive(record?.current_provider_state) ? (
              <Button
                size='small'
                type='tertiary'
                onClick={() => applyReviewAction(record, 'unrestrict')}
              >
                {t('解除限制')}
              </Button>
            ) : record.status === 'frozen' ? (
              <Button
                size='small'
                type='tertiary'
                onClick={() => applyReviewAction(record, 'unfreeze')}
              >
                {t('解除冻结')}
              </Button>
            ) : (
              <Typography.Text type='tertiary'>-</Typography.Text>
            )}
          </Space>
        );
      },
    },
  ];

  useEffect(() => {
    const currentInputs = { ...inputs };
    for (let key in props.options || {}) {
      if (Object.keys(currentInputs).includes(key)) {
        if (typeof currentInputs[key] === 'boolean') {
          currentInputs[key] = toBoolean(props.options[key]);
        } else if (key === 'RiskControlOpenAIModerationTimeoutMs') {
          currentInputs[key] = parseInt(props.options[key], 10) || 2000;
        } else if (key === 'RiskControlOpenAIModerationUserCooldownSeconds') {
          const parsed = parseInt(props.options[key], 10);
          currentInputs[key] = Number.isNaN(parsed) ? 3600 : parsed;
        } else if (key === 'RiskControlOpenAIModerationActionMinScore') {
          const parsed = parseFloat(props.options[key]);
          currentInputs[key] = Number.isNaN(parsed) ? 0.8 : parsed;
        } else {
          currentInputs[key] = props.options[key];
        }
      }
    }
    setInputs(currentInputs);
    setInputsRow(structuredClone(currentInputs));
    refForm.current?.setValues(currentInputs);
  }, [props.options]);

  useEffect(() => {
    if (showSettings && canDisableUser) {
      fetchProvider();
    }
    if (showEvents) {
      fetchRiskEvents(1, riskEventPageSize, riskEventFilters);
    }
    if (showReview) {
      fetchReviewItems(1, reviewPageSize, reviewFilters);
    }
  }, [activeSection]);

  return (
    <Spin
      spinning={
        (showSettings && (loading || providerLoading)) ||
        (showReview && (reviewLoading || detailLoading))
      }
    >
      {showSettings ? (
        <Form
          values={inputs}
          getFormApi={(formAPI) => (refForm.current = formAPI)}
          style={{ marginBottom: 15 }}
        >
          <Form.Section text={t('风控设置')}>
            <Row gutter={16}>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.Switch
                  field='RiskControlEnabled'
                  label={t('启用风控')}
                  checkedText={'｜'}
                  uncheckedText={'〇'}
                  onChange={(value) =>
                    setInputs({ ...inputs, RiskControlEnabled: value })
                  }
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.Switch
                  field='RiskControlFailOpen'
                  label={t('Provider 失败时放行')}
                  checkedText={'｜'}
                  uncheckedText={'〇'}
                  onChange={(value) =>
                    setInputs({ ...inputs, RiskControlFailOpen: value })
                  }
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.Select
                  field='RiskControlMode'
                  label={t('全局模式')}
                  optionList={modeOptions.map((item) => ({
                    ...item,
                    label: t(item.label),
                  }))}
                  onChange={(value) =>
                    setInputs({ ...inputs, RiskControlMode: value })
                  }
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.Select
                  field='RiskControlAutoUserDisableMode'
                  label={t('自动账号处置')}
                  optionList={autoUserDisableModeOptions.map((item) => ({
                    ...item,
                    label: t(item.label),
                  }))}
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      RiskControlAutoUserDisableMode: value,
                    })
                  }
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.Select
                  field='RiskControlOpenAIModerationMode'
                  label={t('OpenAI Moderation')}
                  optionList={modeOptions.map((item) => ({
                    ...item,
                    label: t(item.label),
                  }))}
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      RiskControlOpenAIModerationMode: value,
                    })
                  }
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.Select
                  field='RiskControlOpenAISafetyIdentifierMode'
                  label={t('OpenAI 安全标识')}
                  optionList={modeOptions.map((item) => ({
                    ...item,
                    label: t(item.label),
                  }))}
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      RiskControlOpenAISafetyIdentifierMode: value,
                    })
                  }
                />
              </Col>
            </Row>
            <Row gutter={16}>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.Input
                  field='RiskControlOpenAIModerationBaseURL'
                  label={t('Moderation Base URL')}
                  placeholder='https://api.openai.com'
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      RiskControlOpenAIModerationBaseURL: value,
                    })
                  }
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.Input
                  field='RiskControlOpenAIModerationModel'
                  label={t('Moderation 模型')}
                  placeholder={t('omni-moderation-latest')}
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      RiskControlOpenAIModerationModel: value,
                    })
                  }
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.InputNumber
                  field='RiskControlOpenAIModerationTimeoutMs'
                  label={t('超时毫秒')}
                  min={500}
                  step={500}
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      RiskControlOpenAIModerationTimeoutMs: value,
                    })
                  }
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.InputNumber
                  field='RiskControlOpenAIModerationUserCooldownSeconds'
                  label={t('用户检测间隔秒')}
                  min={0}
                  step={300}
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      RiskControlOpenAIModerationUserCooldownSeconds: value,
                    })
                  }
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.InputNumber
                  field='RiskControlOpenAIModerationActionMinScore'
                  label={t('Moderation 处置分数线')}
                  min={0}
                  max={1}
                  step={0.05}
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      RiskControlOpenAIModerationActionMinScore: value,
                    })
                  }
                />
              </Col>
              <Col xs={24} sm={12} md={6} lg={6} xl={6}>
                <Form.Input
                  field='RiskControlContactQQ'
                  label={t('风控异议 QQ')}
                  placeholder={t('留空则提示联系管理员')}
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      RiskControlContactQQ: value,
                    })
                  }
                />
              </Col>
              <Col xs={24} sm={24} md={12} lg={12} xl={12}>
                <Form.TextArea
                  field='RiskControlOpenAIModerationActionCategories'
                  label={t('Moderation 处置类别')}
                  placeholder={t('逗号或换行分隔，填 * 表示全部类别')}
                  extraText={t(
                    '只有这些类别达到分数线才会进入复核或停用账号，其余类别只记录。',
                  )}
                  autosize
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      RiskControlOpenAIModerationActionCategories: value,
                    })
                  }
                />
              </Col>
              <Col xs={24} sm={24} md={12} lg={12} xl={12}>
                <Form.TextArea
                  field='RiskControlUserWhitelist'
                  label={t('风控白名单用户 ID')}
                  placeholder={t('逗号或换行分隔，例如：1102, 1139')}
                  autosize
                  onChange={(value) =>
                    setInputs({
                      ...inputs,
                      RiskControlUserWhitelist: value,
                    })
                  }
                />
              </Col>
            </Row>
            {canDisableUser ? (
              <Row gutter={16}>
                <Col xs={24} sm={24} md={16} lg={16} xl={16}>
                  <div style={{ marginBottom: 6, fontWeight: 600 }}>
                    {t('风控专用 OpenAI Platform API Key')}
                    <Tag
                      color={provider.configured ? 'green' : 'grey'}
                      style={{ marginLeft: 8 }}
                    >
                      {provider.configured ? t('已配置') : t('未配置')}
                    </Tag>
                  </div>
                  <Input
                    mode='password'
                    value={apiKey}
                    placeholder={t('仅保存新 key，不回显已保存 key')}
                    onChange={setApiKey}
                  />
                </Col>
                <Col xs={24} sm={24} md={8} lg={8} xl={8}>
                  <Space wrap style={{ marginTop: 28 }}>
                    <Button icon={<IconKey />} onClick={saveApiKey}>
                      {t('保存 Key')}
                    </Button>
                    <Button
                      icon={<IconPlay />}
                      type='tertiary'
                      onClick={testProvider}
                    >
                      {t('测试')}
                    </Button>
                    <Button
                      icon={<IconDelete />}
                      type='danger'
                      disabled={!provider.configured}
                      onClick={clearApiKey}
                    >
                      {t('清空')}
                    </Button>
                  </Space>
                </Col>
              </Row>
            ) : null}
            <Space style={{ marginTop: 16 }}>
              <Button icon={<IconSave />} type='primary' onClick={onSubmit}>
                {t('保存风控设置')}
              </Button>
            </Space>
          </Form.Section>
        </Form>
      ) : null}
      {showEvents ? (
        <Spin spinning={eventLoading}>
          <div style={{ marginTop: 12 }}>
            <Space wrap style={{ marginBottom: 8 }}>
              <Typography.Title heading={5} style={{ margin: 0 }}>
                {t('上游账号风险溯源')}
              </Typography.Title>
              <Tag color='red'>
                {t('OpenAI Cyber')}: {riskEventSummary.cyber_policy_events || 0}
              </Tag>
            </Space>
            <Banner
              fullMode={false}
              type='info'
              description={t(
                '这里展示全部原始风控事件。OpenAI Cyber 命中表示上游账号可能收到安全警告邮件；“审核队列”只包含达到处置阈值的事件，两者数量不会始终一致。',
              )}
              style={{ marginBottom: 12 }}
            />
            <Space wrap style={{ marginBottom: 12 }}>
              <Select
                style={{ width: 190 }}
                value={riskEventFilters.policy_family}
                optionList={riskEventPolicyFamilyOptions.map((item) => ({
                  ...item,
                  label: t(item.label),
                }))}
                onChange={(value) =>
                  setRiskEventFilters({
                    ...riskEventFilters,
                    policy_family: value,
                  })
                }
              />
              <Select
                style={{ width: 220 }}
                value={riskEventFilters.provider}
                optionList={riskEventProviderOptions.map((item) => ({
                  ...item,
                  label: t(item.label),
                }))}
                onChange={(value) =>
                  setRiskEventFilters({ ...riskEventFilters, provider: value })
                }
              />
              <Select
                style={{ width: 220 }}
                value={riskEventFilters.source}
                optionList={riskEventSourceOptions.map((item) => ({
                  ...item,
                  label: t(item.label),
                }))}
                onChange={(value) =>
                  setRiskEventFilters({ ...riskEventFilters, source: value })
                }
              />
              <Select
                style={{ width: 220 }}
                value={riskEventFilters.signal}
                optionList={[
                  { label: t('全部信号'), value: '' },
                  ...signalOptions.map((item) => ({
                    ...item,
                    label: t(item.label),
                  })),
                ]}
                onChange={(value) =>
                  setRiskEventFilters({ ...riskEventFilters, signal: value })
                }
              />
              <Select
                style={{ width: 180 }}
                value={riskEventFilters.risk_whitelisted}
                optionList={riskEventWhitelistOptions.map((item) => ({
                  ...item,
                  label: t(item.label),
                }))}
                onChange={(value) =>
                  setRiskEventFilters({
                    ...riskEventFilters,
                    risk_whitelisted: value,
                  })
                }
              />
              <Select
                style={{ width: 160 }}
                value={riskEventFilters.since_days}
                optionList={riskEventRangeOptions.map((item) => ({
                  ...item,
                  label: t(item.label),
                }))}
                onChange={(value) =>
                  setRiskEventFilters({
                    ...riskEventFilters,
                    since_days: value,
                  })
                }
              />
              <Input
                style={{ width: 130 }}
                value={riskEventFilters.user_id}
                placeholder={t('用户 ID')}
                onChange={(value) =>
                  setRiskEventFilters({
                    ...riskEventFilters,
                    user_id: value.trim(),
                  })
                }
                onEnterPress={() =>
                  fetchRiskEvents(1, riskEventPageSize, riskEventFilters)
                }
              />
              <Input
                style={{ width: 130 }}
                value={riskEventFilters.channel_id}
                placeholder={t('渠道 ID')}
                onChange={(value) =>
                  setRiskEventFilters({
                    ...riskEventFilters,
                    channel_id: value.trim(),
                  })
                }
                onEnterPress={() =>
                  fetchRiskEvents(1, riskEventPageSize, riskEventFilters)
                }
              />
              <Input
                style={{ width: 260 }}
                value={riskEventFilters.request_id}
                prefix={<IconSearch />}
                placeholder={t('精确 Request ID')}
                onChange={(value) =>
                  setRiskEventFilters({
                    ...riskEventFilters,
                    request_id: value.trim(),
                  })
                }
                onEnterPress={() =>
                  fetchRiskEvents(1, riskEventPageSize, riskEventFilters)
                }
              />
              <Button
                type='primary'
                icon={<IconSearch />}
                onClick={() =>
                  fetchRiskEvents(1, riskEventPageSize, riskEventFilters)
                }
              >
                {t('查询')}
              </Button>
              <Button icon={<IconRefresh />} onClick={resetRiskEventFilters}>
                {t('重置为 Cyber')}
              </Button>
            </Space>
            {renderRiskEventAuditSummary(riskEventSummary, t)}
            <Table
              columns={riskEventColumns}
              dataSource={riskEvents}
              rowKey={(record) => `risk-event-audit-${record.id}`}
              size='small'
              scroll={{ x: 1680 }}
              pagination={{
                currentPage: riskEventPage,
                pageSize: riskEventPageSize,
                total: riskEventTotal,
                pageSizeOptions: [10, 20, 50, 100],
                onPageChange: (page) =>
                  fetchRiskEvents(page, riskEventPageSize, riskEventFilters),
                onPageSizeChange: (size) =>
                  fetchRiskEvents(1, size, riskEventFilters),
              }}
            />
          </div>
        </Spin>
      ) : null}
      {showReview ? (
        <div style={{ marginTop: 12 }}>
          <Typography.Title heading={5}>{t('风控审核队列')}</Typography.Title>
          <Space wrap style={{ marginBottom: 12 }}>
            <Select
              style={{ width: 140 }}
              value={reviewFilters.status}
              optionList={[
                { label: t('全部状态'), value: '' },
                ...statusOptions.map((item) => ({
                  ...item,
                  label: t(item.label),
                })),
              ]}
              onChange={(value) =>
                setReviewFilters({ ...reviewFilters, status: value })
              }
            />
            <Select
              style={{ width: 230 }}
              value={reviewFilters.signal}
              optionList={[
                { label: t('全部信号'), value: '' },
                ...signalOptions.map((item) => ({
                  ...item,
                  label: t(item.label),
                })),
              ]}
              onChange={(value) =>
                setReviewFilters({ ...reviewFilters, signal: value })
              }
            />
            <Input
              style={{ width: 160 }}
              value={reviewFilters.user_id}
              placeholder={t('用户 ID')}
              onChange={(value) =>
                setReviewFilters({ ...reviewFilters, user_id: value.trim() })
              }
              onEnterPress={() => fetchReviewItems(1, reviewPageSize)}
            />
            <Button
              icon={<IconRefresh />}
              onClick={() => fetchReviewItems(1, reviewPageSize)}
            >
              {t('刷新')}
            </Button>
          </Space>
          <Table
            columns={reviewColumns}
            dataSource={reviewItems}
            rowKey={(record) => `risk-review-${record.id}`}
            size='small'
            scroll={{ x: 'max-content' }}
            pagination={{
              currentPage: reviewPage,
              pageSize: reviewPageSize,
              total: reviewTotal,
              pageSizeOptions: [10, 20, 50, 100],
              onPageChange: (page) => fetchReviewItems(page, reviewPageSize),
              onPageSizeChange: (size) => fetchReviewItems(1, size),
            }}
          />
        </div>
      ) : null}
      {showEvents ? (
        <Modal
          title={t('风控事件溯源详情')}
          visible={Boolean(riskEventDetail)}
          onCancel={() => setRiskEventDetail(null)}
          footer={null}
          width={960}
        >
          {riskEventDetail ? (
            <div>
              <Space wrap style={{ marginBottom: 12 }}>
                {riskEventDetail.provider_account_alert ? (
                  <Tag color='red'>{t('OpenAI Cyber 命中')}</Tag>
                ) : (
                  <Tag color='blue'>
                    {t(riskEventSignalLabel(riskEventDetail.signal))}
                  </Tag>
                )}
                {riskEventDetail.risk_whitelisted ? (
                  <Tag color='orange'>{t('风控白名单')}</Tag>
                ) : (
                  <Tag color='grey'>{t('非白名单')}</Tag>
                )}
                <Tag
                  color={
                    riskEventDetail.action === 'review' ? 'orange' : 'grey'
                  }
                >
                  {riskEventDetail.action || '-'}
                </Tag>
              </Space>
              <div
                style={{
                  display: 'grid',
                  gap: '10px 20px',
                  gridTemplateColumns: 'repeat(auto-fit, minmax(260px, 1fr))',
                  marginBottom: 16,
                }}
              >
                <div>
                  <Typography.Text type='tertiary'>{t('时间')}</Typography.Text>
                  <div>{formatTime(riskEventDetail.created_at)}</div>
                </div>
                <div>
                  <Typography.Text type='tertiary'>{t('用户')}</Typography.Text>
                  <div>
                    {formatIdName(
                      riskEventDetail.user_id,
                      riskEventDetail.username,
                    )}
                  </div>
                </div>
                <div>
                  <Typography.Text type='tertiary'>
                    {t('渠道账号')}
                  </Typography.Text>
                  <div>
                    {formatIdName(
                      riskEventDetail.channel_id,
                      riskEventDetail.channel_name,
                    )}
                  </div>
                </div>
                <div>
                  <Typography.Text type='tertiary'>{t('模型')}</Typography.Text>
                  <div>{riskEventDetail.model_name || '-'}</div>
                </div>
                <div>
                  <Typography.Text type='tertiary'>{t('信号')}</Typography.Text>
                  <div>{riskEventDetail.signal || '-'}</div>
                </div>
                <div>
                  <Typography.Text type='tertiary'>
                    {t('Policy Family')}
                  </Typography.Text>
                  <div>{riskEventDetail.policy_family || '-'}</div>
                </div>
                <div>
                  <Typography.Text type='tertiary'>
                    {t('上游错误')}
                  </Typography.Text>
                  <div>
                    {riskEventDetail.upstream_error_code ||
                      formatRiskEventError(riskEventDetail)}
                  </div>
                </div>
                <div>
                  <Typography.Text type='tertiary'>
                    {t('审核关联')}
                  </Typography.Text>
                  <div>
                    {riskEventDetail.review_item_id
                      ? `#${riskEventDetail.review_item_id} · ${t(
                          reviewStatusLabel(riskEventDetail.review_status),
                        )}`
                      : t('未进入审核队列')}
                  </div>
                </div>
              </div>
              <Typography.Text type='tertiary'>Request ID</Typography.Text>
              <div style={{ marginBottom: 16, marginTop: 4 }}>
                {riskEventDetail.request_id ? (
                  <Typography.Text
                    copyable={{ content: riskEventDetail.request_id }}
                    style={{
                      fontFamily: 'monospace',
                      overflowWrap: 'anywhere',
                    }}
                  >
                    {riskEventDetail.request_id}
                  </Typography.Text>
                ) : (
                  '-'
                )}
              </div>
              <Typography.Text strong>{t('Metadata')}</Typography.Text>
              <pre
                style={{
                  background: 'var(--semi-color-fill-0)',
                  border: '1px solid var(--semi-color-border)',
                  borderRadius: 6,
                  maxHeight: 260,
                  overflow: 'auto',
                  padding: 12,
                  whiteSpace: 'pre-wrap',
                }}
              >
                {formatJson(riskEventDetail.metadata_json)}
              </pre>
              {riskEventDetail.categories_json &&
              riskEventDetail.categories_json !== '{}' ? (
                <>
                  <Typography.Text strong>{t('检测类别')}</Typography.Text>
                  <pre
                    style={{
                      background: 'var(--semi-color-fill-0)',
                      border: '1px solid var(--semi-color-border)',
                      borderRadius: 6,
                      maxHeight: 180,
                      overflow: 'auto',
                      padding: 12,
                      whiteSpace: 'pre-wrap',
                    }}
                  >
                    {formatJson(riskEventDetail.categories_json)}
                  </pre>
                </>
              ) : null}
            </div>
          ) : null}
        </Modal>
      ) : null}
      {showReview ? (
        <Modal
          title={t('风控详情')}
          visible={Boolean(detailItem)}
          onCancel={() => setDetailItem(null)}
          footer={null}
          width={1280}
        >
          {detailItem ? (
            <div>
              <p>
                <b>{t('用户')}:</b> #{detailItem.user_id}
              </p>
              <div style={{ marginBottom: 12 }}>
                <b>{t('账号当前状态')}:</b>
                <div style={{ marginTop: 6 }}>
                  {renderCurrentAccountState(detailItem, t)}
                </div>
              </div>
              <p>
                <b>{t('Provider')}:</b> {detailItem.provider || '-'}
              </p>
              <p>
                <b>{t('信号')}:</b> {detailItem.signal}
              </p>
              <p>
                <b>{t('审核状态')}:</b>{' '}
                {t(reviewStatusLabel(detailItem.status))}
              </p>
              <p>
                <b>{t('首次命中')}:</b> {formatTime(detailItem.first_event_at)}
              </p>
              <p>
                <b>{t('最近命中')}:</b> {formatTime(detailItem.last_event_at)}
              </p>
              <p>
                <b>{t('原因')}:</b> {detailItem.reason_summary || '-'}
              </p>
              <p>
                <b>{t('来源')}:</b> {detailItem.source || '-'}
              </p>
              <Typography.Text strong>{t('账号时间线')}</Typography.Text>
              {renderAccountTimeline(detailItem, t)}
              <Typography.Text strong>{t('风险事件')}</Typography.Text>
              <Table
                style={{ marginTop: 8, marginBottom: 16 }}
                columns={detailEventColumns}
                dataSource={detailItem.events || []}
                rowKey={(record) => `risk-event-${record.id}`}
                size='small'
                pagination={false}
                scroll={{ x: 1280 }}
              />
              <Typography.Text strong>{t('Metadata')}</Typography.Text>
              <pre style={{ whiteSpace: 'pre-wrap', marginTop: 8 }}>
                {formatJson(detailItem.metadata_json)}
              </pre>
            </div>
          ) : null}
        </Modal>
      ) : null}
    </Spin>
  );
}
