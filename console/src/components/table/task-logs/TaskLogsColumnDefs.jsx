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
import { Progress, Tag, Typography } from '@douyinfe/semi-ui';
import {
  Music,
  FileText,
  HelpCircle,
  CheckCircle,
  Pause,
  Clock,
  Play,
  XCircle,
  Loader,
  List,
  Sparkles,
} from 'lucide-react';
import { CHANNEL_OPTIONS } from '../../../constants/channel.constants';
import {
  renderModelTag,
  renderQuotaForGroup,
  stringToColor,
} from '../../../helpers/render';
import {
  TASK_USAGE_FAILED,
  TASK_USAGE_PENDING,
  isTaskInFlight,
  taskLogModelName,
  taskLogTypeLabel,
  taskLogIsVideo,
  taskLogResultUrl,
  taskLogResultLabel,
  taskLogUsageFromRecord,
  taskLogTimingBreakdown,
  formatTaskDuration,
  formatReconcileDeadline,
} from '../../../helpers/task-log-billing';
import TaskImagePreview from './TaskImagePreview';
import { Avatar, Space } from '@douyinfe/semi-ui';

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

// Render functions
const renderTimestamp = (timestampInSeconds) => {
  const date = new Date(timestampInSeconds * 1000); // 从秒转换为毫秒

  const year = date.getFullYear(); // 获取年份
  const month = ('0' + (date.getMonth() + 1)).slice(-2); // 获取月份，从0开始需要+1，并保证两位数
  const day = ('0' + date.getDate()).slice(-2); // 获取日期，并保证两位数
  const hours = ('0' + date.getHours()).slice(-2); // 获取小时，并保证两位数
  const minutes = ('0' + date.getMinutes()).slice(-2); // 获取分钟，并保证两位数
  const seconds = ('0' + date.getSeconds()).slice(-2); // 获取秒钟，并保证两位数

  return `${year}-${month}-${day} ${hours}:${minutes}:${seconds}`; // 格式化输出
};

function renderTaskTiming(record, t) {
  const timing = taskLogTimingBreakdown(record);
  if (timing.isInFlight) {
    if (timing.isQueued && timing.queueSeconds != null) {
      return (
        <Tag color='orange' shape='circle' className='tabular-nums'>
          {t('已排队')} {formatTaskDuration(timing.queueSeconds)}
        </Tag>
      );
    }
    if (timing.runSeconds != null) {
      return (
        <div className='tabular-nums text-xs text-gray-500'>
          <Tag color='blue' shape='circle' size='small'>
            {t('已执行')} {formatTaskDuration(timing.runSeconds)}
          </Tag>
          {timing.queueSeconds != null && timing.queueSeconds > 0 ? (
            <div className='mt-0.5'>
              {t('曾排队')} {formatTaskDuration(timing.queueSeconds)}
            </div>
          ) : null}
        </div>
      );
    }
    if (timing.totalSeconds != null) {
      return (
        <Tag color='blue' shape='circle' size='small' className='tabular-nums'>
          {t('已用时')} {formatTaskDuration(timing.totalSeconds)}
        </Tag>
      );
    }
    return '-';
  }
  if (timing.totalSeconds == null) return '-';
  const isSlow =
    (timing.queueSeconds != null && timing.queueSeconds >= 180) ||
    timing.totalSeconds >= 600;
  return (
    <div className='tabular-nums text-xs text-gray-500'>
      <Tag color={isSlow ? 'orange' : 'grey'} shape='circle' size='small'>
        {t('总用时')} {formatTaskDuration(timing.totalSeconds)}
      </Tag>
      {timing.queueSeconds != null && timing.queueSeconds > 0 ? (
        <div className='mt-0.5'>
          {t('排队')} {formatTaskDuration(timing.queueSeconds)}
          {timing.runSeconds != null
            ? ` · ${t('执行')} ${formatTaskDuration(timing.runSeconds)}`
            : ''}
        </div>
      ) : null}
    </div>
  );
}

const renderType = (record, t) => {
  const label = taskLogTypeLabel(record);
  const Icon =
    label === '生成音乐'
      ? Music
      : label === '生成歌词'
        ? FileText
        : label === '未知'
          ? HelpCircle
          : Sparkles;
  return (
    <Tag
      color={
        label === '未知'
          ? 'white'
          : label === '生成音乐'
            ? 'grey'
            : label === '生成歌词'
              ? 'pink'
              : 'blue'
      }
      shape='circle'
      prefixIcon={<Icon size={14} />}
    >
      {t(label)}
    </Tag>
  );
};

const renderPlatform = (platform, t) => {
  let option = CHANNEL_OPTIONS.find(
    (opt) => String(opt.value) === String(platform),
  );
  if (option) {
    return (
      <Tag color={option.color} shape='circle'>
        {option.label}
      </Tag>
    );
  }
  switch (platform) {
    case 'suno':
      return (
        <Tag color='green' shape='circle'>
          {t('Suno')}
        </Tag>
      );
    default:
      return (
        <Tag color='white' shape='circle'>
          {t('未知')}
        </Tag>
      );
  }
};

const renderStatus = (type, t) => {
  switch (type) {
    case 'SUCCESS':
      return (
        <Tag
          color='green'
          shape='circle'
          prefixIcon={<CheckCircle size={14} />}
        >
          {t('成功')}
        </Tag>
      );
    case 'NOT_START':
      return (
        <Tag color='grey' shape='circle' prefixIcon={<Pause size={14} />}>
          {t('未启动')}
        </Tag>
      );
    case 'SUBMITTED':
      return (
        <Tag color='yellow' shape='circle' prefixIcon={<Clock size={14} />}>
          {t('排队中')}
        </Tag>
      );
    case 'IN_PROGRESS':
      return (
        <Tag color='blue' shape='circle' prefixIcon={<Play size={14} />}>
          {t('执行中')}
        </Tag>
      );
    case 'FAILURE':
      return (
        <Tag color='red' shape='circle' prefixIcon={<XCircle size={14} />}>
          {t('失败')}
        </Tag>
      );
    case 'QUEUED':
      return (
        <Tag color='orange' shape='circle' prefixIcon={<List size={14} />}>
          {t('排队中')}
        </Tag>
      );
    case 'RECONCILING':
      return (
        <Tag color='gold' shape='circle' prefixIcon={<Clock size={14} />}>
          {t('核对中')}
        </Tag>
      );
    case 'UNKNOWN':
      return (
        <Tag color='white' shape='circle' prefixIcon={<HelpCircle size={14} />}>
          {t('未知')}
        </Tag>
      );
    case '':
      return (
        <Tag color='grey' shape='circle' prefixIcon={<Loader size={14} />}>
          {t('正在提交')}
        </Tag>
      );
    default:
      return (
        <Tag color='white' shape='circle' prefixIcon={<HelpCircle size={14} />}>
          {t('未知')}
        </Tag>
      );
  }
};

export const getTaskLogsColumns = ({
  t,
  COLUMN_KEYS,
  copyText,
  openContentModal,
  isAdminUser,
  openVideoModal,
  openAudioModal,
  showUserInfoFunc,
}) => {
  return [
    {
      key: COLUMN_KEYS.SUBMIT_TIME,
      title: t('时间'),
      dataIndex: 'submit_time',
      width: 196,
      render: (text, record) => {
        const timingNode = renderTaskTiming(record, t);
        return (
          <div>
            <div>{text ? renderTimestamp(text) : '-'}</div>
            {record.finish_time ? (
              <div className='text-xs text-gray-500'>
                {renderTimestamp(record.finish_time)}
              </div>
            ) : null}
            {timingNode !== '-' ? (
              <div className='mt-1'>{timingNode}</div>
            ) : null}
          </div>
        );
      },
    },
    {
      key: COLUMN_KEYS.FINISH_TIME,
      title: t('结束时间'),
      dataIndex: 'finish_time',
      render: (text) => {
        return <div>{text ? renderTimestamp(text) : '-'}</div>;
      },
    },
    {
      key: COLUMN_KEYS.DURATION,
      title: t('用时'),
      dataIndex: 'finish_time',
      render: (_finish, record) => renderTaskTiming(record, t),
    },
    {
      key: COLUMN_KEYS.CHANNEL,
      title: t('渠道'),
      dataIndex: 'channel_id',
      width: 80,
      render: (text) => {
        return isAdminUser ? (
          <div>
            <Tag
              color={colors[parseInt(text) % colors.length]}
              size='large'
              shape='circle'
              onClick={(e) => {
                e.stopPropagation();
                copyText(text);
              }}
            >
              {text}
            </Tag>
          </div>
        ) : (
          <></>
        );
      },
    },
    {
      key: COLUMN_KEYS.USERNAME,
      title: t('用户'),
      dataIndex: 'username',
      width: 108,
      render: (userId, record) => {
        if (!isAdminUser) {
          return <></>;
        }
        const displayText = String(record.username || userId || '?');
        return (
          <Space>
            <Avatar
              size='extra-small'
              color={stringToColor(displayText)}
              style={{ cursor: 'pointer' }}
              onClick={(event) => {
                event.stopPropagation();
                showUserInfoFunc(record);
              }}
            >
              {displayText.slice(0, 1)}
            </Avatar>
            <Typography.Text>{displayText}</Typography.Text>
          </Space>
        );
      },
    },
    {
      key: COLUMN_KEYS.MODEL,
      title: t('模型'),
      dataIndex: 'model_name',
      width: 220,
      ellipsis: true,
      render: (_, record) => {
        const name =
          taskLogModelName(record) || String(record.platform || '').trim();
        if (!name) {
          return '-';
        }
        return renderModelTag(name, {
          onClick: (e) => {
            e?.stopPropagation?.();
            copyText(name);
          },
        });
      },
    },
    {
      key: COLUMN_KEYS.TYPE,
      title: t('类型'),
      dataIndex: 'action',
      width: 112,
      render: (text, record) => {
        return <div>{renderType(record, t)}</div>;
      },
    },
    {
      key: COLUMN_KEYS.PLATFORM,
      title: t('平台'),
      dataIndex: 'platform',
      render: (text) => {
        return <div>{renderPlatform(text, t)}</div>;
      },
    },
    {
      key: COLUMN_KEYS.TASK_STATUS,
      title: t('状态'),
      dataIndex: 'status',
      width: 96,
      render: (text, record) => {
        const hideQueuedProgress = taskLogTimingBreakdown(record).isQueued;
        return (
          <div>
            {renderStatus(text, t)}
            {isTaskInFlight(record) && !hideQueuedProgress && record.progress ? (
              <div className='text-xs text-gray-500 mt-1'>
                {record.progress}
              </div>
            ) : null}
          </div>
        );
      },
    },
    {
      key: COLUMN_KEYS.PROGRESS,
      title: t('进度'),
      dataIndex: 'progress',
      render: (text, record) => {
        return (
          <div>
            {isNaN(text?.replace('%', '')) ? (
              text || '-'
            ) : (
              <Progress
                stroke={
                  record.status === 'FAILURE'
                    ? 'var(--semi-color-warning)'
                    : null
                }
                percent={text ? parseInt(text.replace('%', '')) : 0}
                showInfo={true}
                aria-label='task progress'
                style={{ minWidth: '160px' }}
              />
            )}
          </div>
        );
      },
    },
    {
      key: COLUMN_KEYS.COST,
      title: t('花费'),
      dataIndex: 'charged_quota',
      width: 132,
      render: (_, record) => {
        const usage = taskLogUsageFromRecord(record);
        const quotaScope = record.market || record.group;
        const money = renderQuotaForGroup(usage.charged, quotaScope, 2);
        if (usage.state === TASK_USAGE_PENDING) {
          const deadline = formatReconcileDeadline(record.reconcile_deadline);
          return (
            <>
              <span>
                {t('已预扣')}{' '}
                {renderQuotaForGroup(usage.reserved, quotaScope, 2)}
              </span>
              <div className='text-xs text-gray-500'>
                {deadline
                  ? t('核对中（最迟 {{time}} 自动退款）', { time: deadline })
                  : t('待结算')}
              </div>
            </>
          );
        }
        if (usage.state === TASK_USAGE_FAILED) {
          return t('已退回');
        }
        return money;
      },
    },
    {
      key: COLUMN_KEYS.TASK_ID,
      title: t('任务ID'),
      dataIndex: 'task_id',
      render: (text) => {
        return (
          <Typography.Text
            ellipsis={{ showTooltip: true }}
            onClick={(e) => {
              e.stopPropagation();
              if (text) {
                copyText(text);
              }
            }}
          >
            <div>{text}</div>
          </Typography.Text>
        );
      },
    },
    {
      key: COLUMN_KEYS.OFFICIAL_TASK_ID,
      title: t('官方任务号'),
      dataIndex: 'official_task_id',
      render: (text, record) => {
        if (!isAdminUser) {
          return <></>;
        }
        const official = String(text || '').trim();
        if (official) {
          return (
            <Typography.Text
              ellipsis={{ showTooltip: true }}
              onClick={(e) => {
                e.stopPropagation();
                copyText(official);
              }}
            >
              {official}
            </Typography.Text>
          );
        }
        if (String(record.task_id || '').startsWith('task_')) {
          return t('官方编号尚未写入');
        }
        return '-';
      },
    },
    {
      key: COLUMN_KEYS.FAIL_REASON,
      title: t('结果'),
      dataIndex: 'fail_reason',
      width: 148,
      fixed: 'right',
      render: (text, record) => {
        const isSunoSuccess =
          record.platform === 'suno' &&
          record.status === 'SUCCESS' &&
          Array.isArray(record.data) &&
          record.data.some((c) => c.audio_url);
        if (isSunoSuccess) {
          return (
            <a
              href='#'
              onClick={(e) => {
                e.preventDefault();
                e.stopPropagation();
                openAudioModal(record.data);
              }}
            >
              {t('点击预览音乐')}
            </a>
          );
        }

        const resultUrl = taskLogResultUrl(record);
        if (resultUrl && record.result_media_type === 'image')
          return <TaskImagePreview src={resultUrl} />;
        if (resultUrl && taskLogIsVideo(record)) {
          return (
            <a
              href='#'
              onClick={(e) => {
                e.preventDefault();
                e.stopPropagation();
                openVideoModal(resultUrl);
              }}
            >
              {t('点击预览视频')}
            </a>
          );
        }
        if (!text) {
          return t(taskLogResultLabel(record));
        }
        return (
          <Typography.Text
            ellipsis={{ showTooltip: true }}
            style={{ width: 100 }}
            onClick={(e) => {
              e.stopPropagation();
              openContentModal(text);
            }}
          >
            {text}
          </Typography.Text>
        );
      },
    },
  ];
};
