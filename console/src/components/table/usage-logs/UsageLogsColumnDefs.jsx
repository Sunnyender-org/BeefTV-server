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

import React from 'react';
import {
  Avatar,
  Space,
  Tag,
  Tooltip,
  Popover,
  Typography,
} from '@douyinfe/semi-ui';
import {
  renderGroup,
  renderQuotaForGroup,
  stringToColor,
  getLogOther,
  formatIpForList,
  renderModelTag,
  renderModelPriceSimple,
  formatUsageInputDisplay,
  formatUsageOutputDisplay,
  isUsageChargeEstimated,
  isUsageFieldUnknown,
  shouldSkipTokenPriceBreakdown,
  describeEstimatedUsageDetail,
  formatContextThreshold,
  UNKNOWN_TOKEN_DISPLAY,
} from '../../../helpers';
import { IconHelpCircle } from '@douyinfe/semi-icons';
import { CircleAlert, Route, Sparkles } from 'lucide-react';
import { taskUsageReceiptTitle } from '../../../helpers/usage-receipt-lines';
import { formatReconcileDeadline } from '../../../helpers/task-log-billing';
import {
  resolveBeefTVLogTypeBadge,
  formatBeefTVMembershipPurchaseAmount,
} from './usage-logs-beeftv-format';

const colors = [
  'amber',
  'blue',
  'cyan',
  'green',
  'grey',
  'indigo',
  'light-blue',
  'lime',
  'orange',
  'pink',
  'purple',
  'red',
  'teal',
  'violet',
  'yellow',
];

function formatRatio(ratio) {
  if (ratio === undefined || ratio === null) {
    return '-';
  }
  if (typeof ratio === 'number') {
    return ratio.toFixed(4);
  }
  return String(ratio);
}

function buildChannelAffinityTooltip(affinity, t) {
  if (!affinity) {
    return null;
  }

  const keySource = affinity.key_source || '-';
  const keyPath = affinity.key_path || affinity.key_key || '-';
  const keyHint = affinity.key_hint || '';
  const keyFp = affinity.key_fp ? `#${affinity.key_fp}` : '';
  const keyText = `${keySource}:${keyPath}${keyFp}`;

  const lines = [
    t('渠道亲和性'),
    `${t('规则')}：${affinity.rule_name || '-'}`,
    `${t('分组')}：${affinity.selected_group || '-'}`,
    `${t('Key')}：${keyText}`,
    ...(keyHint ? [`${t('Key 摘要')}：${keyHint}`] : []),
  ];

  return (
    <div style={{ lineHeight: 1.6, display: 'flex', flexDirection: 'column' }}>
      {lines.map((line, i) => (
        <div key={i}>{line}</div>
      ))}
    </div>
  );
}

// Render functions
function renderType(type, t) {
  switch (type) {
    case 1:
      return (
        <Tag color='cyan' shape='circle'>
          {t('充值')}
        </Tag>
      );
    case 2:
      return (
        <Tag color='lime' shape='circle'>
          {t('消费')}
        </Tag>
      );
    case 3:
      return (
        <Tag color='orange' shape='circle'>
          {t('管理')}
        </Tag>
      );
    case 4:
      return (
        <Tag color='purple' shape='circle'>
          {t('系统')}
        </Tag>
      );
    case 5:
      return (
        <Tag color='red' shape='circle'>
          {t('错误')}
        </Tag>
      );
    case 6:
      return (
        <Tag color='teal' shape='circle'>
          {t('退款')}
        </Tag>
      );
    default:
      return (
        <Tag color='grey' shape='circle'>
          {t('未知')}
        </Tag>
      );
  }
}

function buildStreamStatusTooltip(ss, t) {
  if (!ss) return null;
  const lines = [t('流状态') + '：' + t('异常'), ss.end_reason || 'unknown'];
  if (ss.error_count > 0) {
    lines.push(`${t('软错误')}: ${ss.error_count}`);
  }
  if (ss.end_error) {
    lines.push(ss.end_error);
  }
  return (
    <div style={{ lineHeight: 1.6, display: 'flex', flexDirection: 'column' }}>
      {lines.map((line, i) => (
        <div key={i}>{line}</div>
      ))}
    </div>
  );
}

function renderIsStream(bool, t, streamStatus) {
  const isError = streamStatus && streamStatus.status !== 'ok';

  if (bool) {
    return (
      <span style={{ position: 'relative', display: 'inline-block' }}>
        <Tag color='blue' shape='circle'>
          {t('流')}
        </Tag>
        {isError && (
          <Tooltip content={buildStreamStatusTooltip(streamStatus, t)}>
            <span
              style={{
                position: 'absolute',
                right: -4,
                top: -4,
                lineHeight: 1,
                color: '#ef4444',
                cursor: 'pointer',
                userSelect: 'none',
              }}
            >
              <CircleAlert size={14} strokeWidth={2.5} color='currentColor' />
            </span>
          </Tooltip>
        )}
      </span>
    );
  } else {
    return (
      <Tag color='purple' shape='circle'>
        {t('非流')}
      </Tag>
    );
  }
}

function renderUseTime(type, t) {
  const time = parseInt(type);
  if (time < 101) {
    return (
      <Tag color='green' shape='circle'>
        {' '}
        {time} s{' '}
      </Tag>
    );
  } else if (time < 300) {
    return (
      <Tag color='orange' shape='circle'>
        {' '}
        {time} s{' '}
      </Tag>
    );
  } else {
    return (
      <Tag color='red' shape='circle'>
        {' '}
        {time} s{' '}
      </Tag>
    );
  }
}

function renderFirstUseTime(type, t) {
  let time = parseFloat(type) / 1000.0;
  time = time.toFixed(1);
  if (time < 3) {
    return (
      <Tag color='green' shape='circle'>
        {' '}
        {time} s{' '}
      </Tag>
    );
  } else if (time < 10) {
    return (
      <Tag color='orange' shape='circle'>
        {' '}
        {time} s{' '}
      </Tag>
    );
  } else {
    return (
      <Tag color='red' shape='circle'>
        {' '}
        {time} s{' '}
      </Tag>
    );
  }
}

function renderBillingTag(record, t) {
  const other = getLogOther(record.other);
  if (other?.billing_source === 'subscription') {
    return (
      <Tag color='green' shape='circle'>
        {t('订阅抵扣')}
      </Tag>
    );
  }
  return null;
}

function AccessibleHint({ label, children }) {
  return (
    <span tabIndex={0} aria-label={label} title={label}>
      {children}
      <span className='sr-only'>{label}</span>
    </span>
  );
}

function renderEstimatedChargeTag(other, t) {
  if (!isUsageChargeEstimated(other)) {
    return null;
  }
  const meaning = t('实际扣费按预估用量计算');
  return (
    <Tooltip content={meaning}>
      <AccessibleHint label={meaning}>
        <Tag color='amber' shape='circle' style={{ marginLeft: 6 }}>
          {t('预估用量')}
        </Tag>
      </AccessibleHint>
    </Tooltip>
  );
}

function renderModelName(record, copyText, t) {
  let other = getLogOther(record.other);
  let modelMapped =
    other?.is_model_mapped &&
    other?.upstream_model_name &&
    other?.upstream_model_name !== '';
  if (!modelMapped) {
    return renderModelTag(record.model_name, {
      onClick: (event) => {
        copyText(event, record.model_name).then((r) => {});
      },
    });
  } else {
    return (
      <>
        <Space vertical align={'start'}>
          <Popover
            content={
              <div style={{ padding: 10 }}>
                <Space vertical align={'start'}>
                  <div className='flex items-center'>
                    <Typography.Text strong style={{ marginRight: 8 }}>
                      {t('请求并计费模型')}:
                    </Typography.Text>
                    {renderModelTag(record.model_name, {
                      onClick: (event) => {
                        copyText(event, record.model_name).then((r) => {});
                      },
                    })}
                  </div>
                  <div className='flex items-center'>
                    <Typography.Text strong style={{ marginRight: 8 }}>
                      {t('实际模型')}:
                    </Typography.Text>
                    {renderModelTag(other.upstream_model_name, {
                      onClick: (event) => {
                        copyText(event, other.upstream_model_name).then(
                          (r) => {},
                        );
                      },
                    })}
                  </div>
                </Space>
              </div>
            }
          >
            {renderModelTag(record.model_name, {
              onClick: (event) => {
                copyText(event, record.model_name).then((r) => {});
              },
              suffixIcon: (
                <Route
                  style={{ width: '0.9em', height: '0.9em', opacity: 0.75 }}
                />
              ),
            })}
          </Popover>
        </Space>
      </>
    );
  }
}

function toTokenNumber(value) {
  const parsed = Number(value);
  if (!Number.isFinite(parsed) || parsed <= 0) {
    return 0;
  }
  return parsed;
}

function formatTokenCount(value) {
  return toTokenNumber(value).toLocaleString();
}

function getPromptCacheSummary(other) {
  if (!other || typeof other !== 'object') {
    return null;
  }
  if (
    isUsageFieldUnknown(other, 'cache_read') &&
    isUsageFieldUnknown(other, 'cache_write')
  ) {
    return null;
  }

  const cacheReadTokens = toTokenNumber(other.cache_tokens);
  const cacheCreationTokens = toTokenNumber(other.cache_creation_tokens);
  const cacheCreationTokens5m = toTokenNumber(other.cache_creation_tokens_5m);
  const cacheCreationTokens1h = toTokenNumber(other.cache_creation_tokens_1h);

  const hasSplitCacheCreation =
    cacheCreationTokens5m > 0 || cacheCreationTokens1h > 0;
  const cacheWriteTokens = hasSplitCacheCreation
    ? cacheCreationTokens5m + cacheCreationTokens1h
    : cacheCreationTokens;

  if (cacheReadTokens <= 0 && cacheWriteTokens <= 0) {
    return null;
  }

  return {
    cacheReadTokens,
    cacheWriteTokens,
  };
}

function getKiroPromptCacheTotalInput(other) {
  const adminInfo = other?.admin_info;
  return Math.max(
    toTokenNumber(adminInfo?.kiro_cache?.prompt_cache_total_input_tokens),
    toTokenNumber(adminInfo?.kiro?.prompt_cache_total_input_tokens),
  );
}

function getDisplayInputTokens(record, other) {
  if (isUsageFieldUnknown(other, 'input')) {
    return null;
  }
  const inputTotal = toTokenNumber(other?.input_tokens_total);
  const kiroInputTotal = getKiroPromptCacheTotalInput(other);
  if (kiroInputTotal > 0 && inputTotal > 0) {
    return inputTotal;
  }
  if (kiroInputTotal > 0) {
    return kiroInputTotal;
  }
  return toTokenNumber(record?.prompt_tokens);
}

function normalizeDetailText(detail) {
  return String(detail || '')
    .replace(/\n\r/g, '\n')
    .replace(/\r\n/g, '\n');
}

function getUsageLogGroupSummary(groupRatio, userGroupRatio, t) {
  const parsedUserGroupRatio = Number(userGroupRatio);
  const useUserGroupRatio =
    Number.isFinite(parsedUserGroupRatio) && parsedUserGroupRatio !== -1;
  const ratio = useUserGroupRatio ? userGroupRatio : groupRatio;
  if (ratio === undefined || ratio === null || ratio === '') {
    return '';
  }
  return `${useUserGroupRatio ? t('专属倍率') : t('分组')} ${formatRatio(ratio)}x`;
}

function renderCompactDetailSummary(summarySegments) {
  const segments = Array.isArray(summarySegments)
    ? summarySegments.filter((segment) => segment?.text)
    : [];
  if (!segments.length) {
    return null;
  }

  return (
    <div
      style={{
        maxWidth: 180,
        lineHeight: 1.35,
      }}
    >
      {segments.map((segment, index) => (
        <Typography.Text
          key={`${segment.text}-${index}`}
          type={segment.tone === 'secondary' ? 'tertiary' : undefined}
          size={segment.tone === 'secondary' ? 'small' : undefined}
          style={{
            display: 'block',
            maxWidth: '100%',
            fontSize: 12,
            marginTop: index === 0 ? 0 : 2,
            whiteSpace: 'nowrap',
            overflow: 'hidden',
            textOverflow: 'ellipsis',
          }}
        >
          {segment.text}
        </Typography.Text>
      ))}
    </div>
  );
}

function renderErrorAggregationTag(record, t) {
  const other = getLogOther(record.other);
  const aggregation = other?.error_aggregation;
  const count = Number(aggregation?.count || 0);
  if (record.type !== 5 || !Number.isFinite(count) || count <= 1) {
    return null;
  }
  const tooltipLines = [
    `${t('重复次数')}：${count}`,
    aggregation?.first_request_id
      ? `${t('首个请求')}：${aggregation.first_request_id}`
      : null,
    aggregation?.last_request_id
      ? `${t('最近请求')}：${aggregation.last_request_id}`
      : null,
  ].filter(Boolean);

  return (
    <Tooltip
      content={
        <div
          style={{ lineHeight: 1.6, display: 'flex', flexDirection: 'column' }}
        >
          {tooltipLines.map((line) => (
            <div key={line}>{line}</div>
          ))}
        </div>
      }
    >
      <Tag color='red' shape='circle' style={{ marginTop: 4 }}>
        {t('重复')} {count} {t('次')}
      </Tag>
    </Tooltip>
  );
}

function renderRequestErrorAttemptTag(record, t) {
  const other = getLogOther(record.other);
  const attempt = other?.request_error_attempt;
  const count = Number(attempt?.count || 0);
  if (record.type !== 5 || !Number.isFinite(count) || count <= 1) {
    return null;
  }

  const channelIds = Array.isArray(attempt?.channel_ids)
    ? attempt.channel_ids.join('->')
    : '';
  const tooltipLines = [
    `${t('同一请求尝试')}：${count} ${t('次')}`,
    channelIds ? `${t('渠道')}：${channelIds}` : null,
    attempt?.last_status_code
      ? `${t('最后状态码')}：${attempt.last_status_code}`
      : null,
    attempt?.last_error_code
      ? `${t('最后错误码')}：${attempt.last_error_code}`
      : null,
  ].filter(Boolean);

  return (
    <Tooltip
      content={
        <div
          style={{ lineHeight: 1.6, display: 'flex', flexDirection: 'column' }}
        >
          {tooltipLines.map((line) => (
            <div key={line}>{line}</div>
          ))}
        </div>
      }
    >
      <Tag
        color='orange'
        shape='circle'
        style={{ marginTop: 4, marginRight: 4 }}
      >
        {t('尝试')} {count} {t('次')}
      </Tag>
    </Tooltip>
  );
}

function getUsageLogDetailSummary(record, text, billingDisplayMode, t) {
  const other = getLogOther(record.other);

  if (record.type === 6) {
    return {
      segments: [{ text: t('异步任务退款'), tone: 'primary' }],
    };
  }

  if (other == null || record.type !== 2) {
    return null;
  }

  if (other.task_usage_state) {
    const group = record.market || record.group;
    const reserved = other.task_reserved_quota;
    const delta = Number(other.task_adjustment_quota || 0);
    if (other.task_usage_state === 'pending') {
      return {
        segments: [
          { text: taskUsageReceiptTitle(other, t), tone: 'primary' },
          {
            text: `${t('已预扣')}：${renderQuotaForGroup(reserved ?? record.quota, group, 6)}`,
            tone: 'secondary',
          },
        ],
      };
    }
    return {
      segments: [
        { text: taskUsageReceiptTitle(other, t), tone: 'primary' },
        reserved != null
          ? {
              text: `${t('预扣')}：${renderQuotaForGroup(reserved, group, 6)}`,
              tone: 'secondary',
            }
          : null,
        delta
          ? {
              text: `${delta > 0 ? t('补扣') : t('退回')}：${renderQuotaForGroup(Math.abs(delta), group, 6)}`,
              tone: 'secondary',
            }
          : null,
        {
          text: `${t('最终费用')}：${renderQuotaForGroup(record.quota, group, 6)}`,
          tone: 'secondary',
        },
      ].filter(Boolean),
    };
  }

  if (shouldSkipTokenPriceBreakdown(other)) {
    const groupText = getUsageLogGroupSummary(
      other?.group_ratio,
      other?.user_group_ratio,
      t,
    );
    const detail = describeEstimatedUsageDetail(record, other);
    const turnNote =
      other?.usage_estimate_reason === 'cursor_turn_abandoned'
        ? t('本轮未完成，按预估结算')
        : '';
    return {
      segments: [
        groupText ? { text: groupText, tone: 'primary' } : null,
        turnNote ? { text: turnNote, tone: 'primary' } : null,
        !turnNote && detail.estimated
          ? { text: t('预估用量'), tone: 'primary' }
          : null,
        {
          text: `${t('实际扣费按预估用量计算')}：${renderQuotaForGroup(record?.quota, record?.market || record?.group, 6)}`,
          tone: 'secondary',
        },
        detail.outputTokens != null
          ? {
              text: `${t('输出')} ${formatTokenCount(detail.outputTokens)}`,
              tone: 'secondary',
            }
          : null,
        detail.completedSearches != null
          ? {
              text: `${t('完成的搜索')} ${formatTokenCount(detail.completedSearches)}`,
              tone: 'secondary',
            }
          : null,
        detail.searchRequests != null
          ? {
              text: `${t('搜索请求')} ${formatTokenCount(detail.searchRequests)}`,
              tone: 'secondary',
            }
          : null,
      ].filter(Boolean),
    };
  }

  if (
    other?.violation_fee === true ||
    Boolean(other?.violation_fee_code) ||
    Boolean(other?.violation_fee_marker)
  ) {
    const feeQuota = other?.fee_quota ?? record?.quota;
    const groupText = getUsageLogGroupSummary(
      other?.group_ratio,
      other?.user_group_ratio,
      t,
    );
    return {
      segments: [
        groupText ? { text: groupText, tone: 'primary' } : null,
        { text: t('违规扣费'), tone: 'primary' },
        {
          text: `${t('扣费')}：${renderQuotaForGroup(feeQuota, record?.market || record?.group, 6)}`,
          tone: 'secondary',
        },
        text ? { text: `${t('详情')}：${text}`, tone: 'secondary' } : null,
      ].filter(Boolean),
    };
  }

  const longContextSegment = getLongContextTierSegment(other, t);
  const priceSegments = other?.claude
    ? renderModelPriceSimple(
        other.model_ratio,
        other.model_price,
        other.group_ratio,
        other?.user_group_ratio,
        other.cache_tokens || 0,
        other.cache_ratio || 1.0,
        other.cache_creation_tokens || 0,
        other.cache_creation_ratio || 1.0,
        other.cache_creation_tokens_5m || 0,
        other.cache_creation_ratio_5m || other.cache_creation_ratio || 1.0,
        other.cache_creation_tokens_1h || 0,
        other.cache_creation_ratio_1h || other.cache_creation_ratio || 1.0,
        false,
        1.0,
        other?.is_system_prompt_overwritten,
        'claude',
        billingDisplayMode,
        'segments',
      )
    : renderModelPriceSimple(
        other.model_ratio,
        other.model_price,
        other.group_ratio,
        other?.user_group_ratio,
        other.cache_tokens || 0,
        other.cache_ratio || 1.0,
        0,
        1.0,
        0,
        1.0,
        0,
        1.0,
        false,
        1.0,
        other?.is_system_prompt_overwritten,
        'openai',
        billingDisplayMode,
        'segments',
      );
  const turnNote =
    other?.usage_reconciliation_mode === 'replace_provisional'
      ? { text: t('本轮包含多次模型调用'), tone: 'primary' }
      : null;
  return {
    segments: [turnNote, longContextSegment, ...(priceSegments || [])].filter(
      Boolean,
    ),
  };
}

// The consume log stores which long-context tier a request landed on; surface
// it as the first line so the higher charge is explained before the math.
function getLongContextTierSegment(other, t) {
  const tier = other?.long_context_tier;
  if (!tier || !(Number(tier.threshold_tokens) > 0)) return null;
  return {
    text: `${t('超过 {{threshold}} 上下文', {
      threshold: formatContextThreshold(tier.threshold_tokens),
    })}：${t('输入')} ×${tier.input_ratio} · ${t('补全')} ×${tier.output_ratio} · ${t('缓存读取')} ×${tier.cache_ratio} · ${t('缓存创建')} ×${tier.cache_creation_ratio ?? tier.cache_ratio}`,
    tone: 'primary',
  };
}

export const getLogsColumns = ({
  t,
  COLUMN_KEYS,
  copyText,
  showUserInfoFunc,
  openChannelAffinityUsageCacheModal,
  isAdminUser,
  billingDisplayMode = 'price',
}) => {
  return [
    {
      key: COLUMN_KEYS.TIME,
      title: t('时间'),
      dataIndex: 'timestamp2string',
    },
    {
      key: COLUMN_KEYS.CHANNEL,
      title: t('渠道'),
      dataIndex: 'channel',
      render: (text, record, index) => {
        let isMultiKey = false;
        let multiKeyIndex = -1;
        let content = t('渠道') + `：${record.channel}`;
        let affinity = null;
        let showMarker = false;
        let other = getLogOther(record.other);
        if (other?.admin_info) {
          let adminInfo = other.admin_info;
          if (adminInfo?.is_multi_key) {
            isMultiKey = true;
            multiKeyIndex = adminInfo.multi_key_index;
          }
          if (
            Array.isArray(adminInfo.use_channel) &&
            adminInfo.use_channel.length > 0
          ) {
            content = t('渠道') + `：${adminInfo.use_channel.join('->')}`;
          }
          if (adminInfo.channel_affinity) {
            affinity = adminInfo.channel_affinity;
            showMarker = true;
          }
        }

        return isAdminUser &&
          (record.type === 0 ||
            record.type === 2 ||
            record.type === 5 ||
            record.type === 6) ? (
          <Space>
            <span style={{ position: 'relative', display: 'inline-block' }}>
              <Tooltip content={record.channel_name || t('未知渠道')}>
                <span>
                  <Tag
                    color={colors[parseInt(text) % colors.length]}
                    shape='circle'
                  >
                    {text}
                  </Tag>
                </span>
              </Tooltip>
              {showMarker && (
                <Tooltip
                  content={
                    <div style={{ lineHeight: 1.6 }}>
                      <div>{content}</div>
                      {affinity ? (
                        <div style={{ marginTop: 6 }}>
                          {buildChannelAffinityTooltip(affinity, t)}
                        </div>
                      ) : null}
                    </div>
                  }
                >
                  <span
                    style={{
                      position: 'absolute',
                      right: -4,
                      top: -4,
                      lineHeight: 1,
                      fontWeight: 600,
                      color: '#f59e0b',
                      cursor: 'pointer',
                      userSelect: 'none',
                    }}
                    onClick={(e) => {
                      e.stopPropagation();
                      openChannelAffinityUsageCacheModal?.(affinity);
                    }}
                  >
                    <Sparkles
                      size={14}
                      strokeWidth={2}
                      color='currentColor'
                      fill='currentColor'
                    />
                  </span>
                </Tooltip>
              )}
            </span>
            {isMultiKey && (
              <Tag color='white' shape='circle'>
                {multiKeyIndex}
              </Tag>
            )}
          </Space>
        ) : null;
      },
    },
    {
      key: COLUMN_KEYS.USERNAME,
      title: t('用户'),
      dataIndex: 'username',
      render: (text, record, index) => {
        return isAdminUser ? (
          <div>
            <Avatar
              size='extra-small'
              color={stringToColor(text)}
              style={{ marginRight: 4 }}
              onClick={(event) => {
                event.stopPropagation();
                showUserInfoFunc(record);
              }}
            >
              {typeof text === 'string' && text.slice(0, 1)}
            </Avatar>
            {text}
          </div>
        ) : (
          <></>
        );
      },
    },
    {
      key: COLUMN_KEYS.TOKEN,
      // 语义：dataIndex=token_name，是 API Key（auth credential），不是 LLM token 单位 —
      // 用 'API Key' i18n key 和 SSEViewer 的 LLM token 计数明确区分。
      title: t('API Key'),
      dataIndex: 'token_name',
      render: (text, record, index) => {
        return record.type === 0 ||
          record.type === 2 ||
          record.type === 5 ||
          record.type === 6 ? (
          <div>
            <Tag
              color='grey'
              shape='circle'
              onClick={(event) => {
                copyText(event, text);
              }}
            >
              {' '}
              {t(text)}{' '}
            </Tag>
          </div>
        ) : (
          <></>
        );
      },
    },
    {
      key: COLUMN_KEYS.GROUP,
      title: t('分组'),
      dataIndex: 'group',
      render: (text, record, index) => {
        if (
          record.type === 0 ||
          record.type === 2 ||
          record.type === 5 ||
          record.type === 6
        ) {
          if (record.group) {
            return <>{renderGroup(record.group)}</>;
          } else {
            let other = null;
            try {
              other = JSON.parse(record.other);
            } catch (e) {
              console.error(
                `Failed to parse record.other: "${record.other}".`,
                e,
              );
            }
            if (other === null) {
              return <></>;
            }
            if (other.group !== undefined) {
              return <>{renderGroup(other.group)}</>;
            } else {
              return <></>;
            }
          }
        } else {
          return <></>;
        }
      },
    },
    {
      key: COLUMN_KEYS.TYPE,
      title: t('类型'),
      dataIndex: 'type',
      render: (text, record, index) => {
        const other = getLogOther(record.other);
        if (other?.task_usage_state) {
          const state = other.task_usage_state;
          return (
            <Tag
              color={
                state === 'pending'
                  ? 'orange'
                  : state === 'failed'
                    ? 'red'
                    : 'green'
              }
              shape='circle'
            >
              {state === 'pending'
                ? t('生成中')
                : state === 'failed'
                  ? t('失败')
                  : state === 'settled'
                    ? t('已结算')
                    : t('成功')}
            </Tag>
          );
        }
        if (text === 2 && other?.is_task)
          return (
            <Tag color='orange' shape='circle'>
              {t('预扣')}
            </Tag>
          );
        if (text === 6 && other?.task_id)
          return (
            <Tag color='teal' shape='circle'>
              {t('结算退款')}
            </Tag>
          );
        const beefTVBadge = resolveBeefTVLogTypeBadge(text, other, t);
        if (beefTVBadge) {
          return (
            <Tag color={beefTVBadge.color} shape='circle'>
              {beefTVBadge.label}
            </Tag>
          );
        }
        return <>{renderType(text, t)}</>;
      },
    },
    {
      key: COLUMN_KEYS.MODEL,
      title: t('模型'),
      dataIndex: 'model_name',
      render: (text, record, index) => {
        return record.type === 0 ||
          record.type === 2 ||
          record.type === 5 ||
          record.type === 6 ? (
          <>{renderModelName(record, copyText, t)}</>
        ) : (
          <></>
        );
      },
    },
    {
      key: COLUMN_KEYS.USE_TIME,
      title: t('用时/首字'),
      dataIndex: 'use_time',
      render: (text, record, index) => {
        if (!(record.type === 2 || record.type === 5)) {
          return <></>;
        }
        if (record.is_stream) {
          let other = getLogOther(record.other);
          return (
            <>
              <Space>
                {renderUseTime(text, t)}
                {renderFirstUseTime(other?.frt, t)}
                {renderIsStream(record.is_stream, t, other?.stream_status)}
              </Space>
            </>
          );
        } else {
          return (
            <>
              <Space>
                {renderUseTime(text, t)}
                {renderIsStream(record.is_stream, t)}
              </Space>
            </>
          );
        }
      },
    },
    {
      key: COLUMN_KEYS.PROMPT,
      title: (
        <div className='flex items-center gap-1'>
          {t('输入')}
          <Tooltip
            content={t(
              '根据 Anthropic 协定，/v1/messages 的输入 tokens 仅统计非缓存输入，不包含缓存读取与缓存写入 tokens。',
            )}
          >
            <IconHelpCircle className='text-gray-400 cursor-help' />
          </Tooltip>
        </div>
      ),
      dataIndex: 'prompt_tokens',
      render: (text, record, index) => {
        const other = getLogOther(record.other);
        const inputDisplay = formatUsageInputDisplay(record, other);
        const cacheSummary = getPromptCacheSummary(other);
        const hasCacheRead = (cacheSummary?.cacheReadTokens || 0) > 0;
        const hasCacheWrite = (cacheSummary?.cacheWriteTokens || 0) > 0;
        const displayInputTokens = getDisplayInputTokens(record, other);
        const normalInputTokens = toTokenNumber(record.prompt_tokens);
        let cacheText = '';
        if (inputDisplay.cacheUnknown) {
          cacheText = `${t('缓存')} ${UNKNOWN_TOKEN_DISPLAY}`;
        } else if (hasCacheRead && hasCacheWrite) {
          cacheText = `${t('缓存读')} ${formatTokenCount(cacheSummary.cacheReadTokens)} · ${t('写')} ${formatTokenCount(cacheSummary.cacheWriteTokens)}`;
        } else if (hasCacheRead) {
          cacheText = `${t('缓存读')} ${formatTokenCount(cacheSummary.cacheReadTokens)}`;
        } else if (hasCacheWrite) {
          cacheText = `${t('缓存写')} ${formatTokenCount(cacheSummary.cacheWriteTokens)}`;
        }

        return record.type === 0 ||
          record.type === 2 ||
          record.type === 5 ||
          record.type === 6 ? (
          <div
            style={{
              display: 'inline-flex',
              flexDirection: 'column',
              alignItems: 'flex-start',
              lineHeight: 1.2,
            }}
          >
            <span>
              {inputDisplay.unknown ? (
                <Tooltip content={t('输入用量未知')}>
                  <AccessibleHint label={t('输入用量未知')}>
                    {UNKNOWN_TOKEN_DISPLAY}
                  </AccessibleHint>
                </Tooltip>
              ) : (
                formatTokenCount(displayInputTokens)
              )}
            </span>
            {!inputDisplay.unknown &&
            displayInputTokens !== normalInputTokens ? (
              <span
                style={{
                  marginTop: 2,
                  fontSize: 11,
                  color: 'var(--semi-color-text-2)',
                  whiteSpace: 'nowrap',
                }}
              >
                {t('普通输入')} {formatTokenCount(normalInputTokens)}
              </span>
            ) : null}
            {cacheText ? (
              <span
                style={{
                  marginTop: 2,
                  fontSize: 11,
                  color: 'var(--semi-color-text-2)',
                  whiteSpace: 'nowrap',
                }}
              >
                {cacheText}
              </span>
            ) : null}
          </div>
        ) : (
          <></>
        );
      },
    },
    {
      key: COLUMN_KEYS.COMPLETION,
      title: t('输出'),
      dataIndex: 'completion_tokens',
      render: (text, record, index) => {
        if (
          !(
            record.type === 0 ||
            record.type === 2 ||
            record.type === 5 ||
            record.type === 6
          )
        ) {
          return <></>;
        }
        const other = getLogOther(record.other);
        if (other?.actual_total_tokens > 0)
          return <span>{other.actual_total_tokens.toLocaleString()}</span>;
        const outputDisplay = formatUsageOutputDisplay(record, other);
        if (outputDisplay.unknown) {
          return (
            <Tooltip content={t('未知')}>
              <AccessibleHint label={t('未知')}>
                {UNKNOWN_TOKEN_DISPLAY}
              </AccessibleHint>
            </Tooltip>
          );
        }
        if (!outputDisplay.display) {
          return <></>;
        }
        return <span> {outputDisplay.display} </span>;
      },
    },
    {
      key: COLUMN_KEYS.COST,
      title: t('花费'),
      dataIndex: 'quota',
      render: (text, record, index) => {
        const other = getLogOther(record.other);
        const membershipCashAmount = formatBeefTVMembershipPurchaseAmount(
          record,
          other,
        );
        if (membershipCashAmount) {
          return (
            <Tag color='cyan' shape='circle'>
              {membershipCashAmount}
            </Tag>
          );
        }
        if (
          !(
            record.type === 0 ||
            record.type === 2 ||
            record.type === 5 ||
            record.type === 6
          )
        ) {
          return <></>;
        }
        const isSubscription = other?.billing_source === 'subscription';
        const estimatedTag = renderEstimatedChargeTag(other, t);
        if (isSubscription) {
          // Subscription billed: show only tag (no $0), but keep tooltip for equivalent cost.
          return (
            <Tooltip
              content={`${t('由订阅抵扣')}：${renderQuotaForGroup(text, record.market || record.group, 6)}`}
            >
              <span>
                {renderBillingTag(record, t)}
                {estimatedTag}
              </span>
            </Tooltip>
          );
        }
        return (
          <>
            {other?.task_usage_state === 'pending' && (
              <span>{t('已预扣')} </span>
            )}
            {renderQuotaForGroup(text, record.market || record.group, 6)}
            {other?.task_usage_state === 'pending' && (
              <div className='text-xs text-gray-500'>
                {formatReconcileDeadline(other?.task_reconcile_deadline)
                  ? t('核对中（最迟 {{time}} 自动退款）', {
                      time: formatReconcileDeadline(
                        other?.task_reconcile_deadline,
                      ),
                    })
                  : t('待结算')}
              </div>
            )}
            {other?.task_id && Number.isFinite(other.actual_quota) && (
              <div className='text-xs text-gray-500 whitespace-nowrap'>
                {t('最终费用')}{' '}
                {renderQuotaForGroup(
                  other.actual_quota,
                  record.market || record.group,
                  6,
                )}
              </div>
            )}
            {estimatedTag}
          </>
        );
      },
    },
    {
      key: COLUMN_KEYS.IP,
      title: (
        <div className='flex items-center gap-1'>
          {t('IP')}
          <Tooltip
            content={t(
              '只有当用户设置开启IP记录时，才会进行请求和错误类型日志的IP记录',
            )}
          >
            <IconHelpCircle className='text-gray-400 cursor-help' />
          </Tooltip>
        </div>
      ),
      dataIndex: 'ip',
      render: (text, record, index) => {
        const rawIp = typeof text === 'string' ? text.trim() : '';
        const displayIp = formatIpForList(rawIp);
        return (record.type === 2 || record.type === 5) && rawIp ? (
          <Tooltip content={text}>
            <span>
              <Tag
                color='orange'
                shape='circle'
                onClick={(event) => {
                  copyText(event, text);
                }}
              >
                {displayIp}
              </Tag>
            </span>
          </Tooltip>
        ) : (
          <></>
        );
      },
    },
    {
      key: COLUMN_KEYS.RETRY,
      title: t('重试'),
      dataIndex: 'retry',
      render: (text, record, index) => {
        if (!(record.type === 2 || record.type === 5)) {
          return <></>;
        }
        let content = t('渠道') + `：${record.channel}`;
        if (record.other !== '') {
          let other = getLogOther(record.other);
          if (!other) {
            return <></>;
          }
          if (other.admin_info !== undefined) {
            if (
              other.admin_info.use_channel !== null &&
              other.admin_info.use_channel !== undefined &&
              other.admin_info.use_channel !== ''
            ) {
              let useChannel = other.admin_info.use_channel;
              let useChannelStr = useChannel.join('->');
              content = t('渠道') + `：${useChannelStr}`;
            }
          }
        }
        return isAdminUser ? <div>{content}</div> : <></>;
      },
    },
    {
      key: COLUMN_KEYS.DETAILS,
      title: t('详情'),
      dataIndex: 'content',
      fixed: 'right',
      width: 200,
      render: (text, record, index) => {
        const detailSummary = getUsageLogDetailSummary(
          record,
          text,
          billingDisplayMode,
          t,
        );
        const aggregationTag = renderErrorAggregationTag(record, t);
        const attemptTag = renderRequestErrorAttemptTag(record, t);

        if (!detailSummary) {
          return (
            <div style={{ maxWidth: 200 }}>
              <Typography.Paragraph
                ellipsis={{
                  rows: 2,
                  showTooltip: {
                    type: 'popover',
                    opts: { style: { width: 240 } },
                  },
                }}
                style={{ maxWidth: 200, marginBottom: 0 }}
              >
                {text}
              </Typography.Paragraph>
              {attemptTag}
              {aggregationTag}
            </div>
          );
        }

        return (
          <div>
            {renderCompactDetailSummary(detailSummary.segments)}
            {attemptTag}
            {aggregationTag}
          </div>
        );
      },
    },
  ];
};
