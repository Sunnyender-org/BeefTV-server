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

import React, { useCallback, useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Button,
  Input,
  Select,
  Switch,
  Tag,
  Tooltip,
  Typography,
} from '@douyinfe/semi-ui';
import { RefreshCw } from 'lucide-react';
import CardTable from '../../common/ui/CardTable';
import CardPro from '../../common/ui/CardPro';
import { API, renderQuota, showError } from '../../../helpers';
import { createCardProPagination } from '../../../helpers/utils';

const { Text } = Typography;

// Admin 用户订阅复盘 ——cross-user 表格。
//   - 每行 = 一张 UserSubscription，带用户名/邮箱/套餐名
//   - 剩余天数 = (end_time - now) / 86400 向上取整
//   - 当周期已用 / 上限 = amount_used / amount_total
//   - 累计消耗 = 这张 UserSubscription 累计的 subscription-side 消耗
//     （= SUM(subscription_pre_consume_records.pre_consumed) WHERE status='consumed'）
//     钱包消耗不计在内；composite 计费里走钱包的那一段也不计。
//     按需启用（include_consumed=true）
//
// 设计取舍：
//   - 累计消耗默认关闭（include_consumed=false），admin 想看再打开开关，
//     避免每次列表查询都跑 GROUP BY subscription_pre_consume_records
//   - 用一套 CardPro + CardTable，IA 跟 Logs / Plans 一致
const UserSubscriptionsReviewTable = () => {
  const { t } = useTranslation();
  const [rows, setRows] = useState([]);
  const [total, setTotal] = useState(0);
  const [loading, setLoading] = useState(false);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);

  const [status, setStatus] = useState('active');
  // Draft vs applied filter pair. Input fields edit the draft locally;
  // load() only depends on the applied values, so typing doesn't fire a
  // request per character. Submit (Enter or 查询 button) copies draft →
  // applied and resets to page 1.
  const [keywordDraft, setKeywordDraft] = useState('');
  const [keyword, setKeyword] = useState('');
  const [daysLtDraft, setDaysLtDraft] = useState('');
  const [daysLt, setDaysLt] = useState('');
  const [includeConsumed, setIncludeConsumed] = useState(false);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const params = new URLSearchParams();
      params.set('page', String(page));
      params.set('page_size', String(pageSize));
      if (status) params.set('status', status);
      if (keyword.trim()) params.set('keyword', keyword.trim());
      const daysLtNum = Number(daysLt);
      if (Number.isFinite(daysLtNum) && daysLtNum > 0) {
        params.set('days_remaining_lt', String(daysLtNum));
      }
      if (includeConsumed) params.set('include_consumed', 'true');
      params.set('sort_by', 'end_time');
      const res = await API.get(
        `/api/subscription/admin/user_subscriptions?${params.toString()}`,
      );
      if (res.data?.success) {
        const data = res.data.data || {};
        setRows(Array.isArray(data.items) ? data.items : []);
        setTotal(Number(data.total || 0));
      } else {
        showError(res.data?.message || t('加载失败'));
      }
    } catch (e) {
      showError(e?.message || t('请求失败'));
    } finally {
      setLoading(false);
    }
  }, [page, pageSize, status, keyword, daysLt, includeConsumed, t]);

  const submitFilters = () => {
    setKeyword(keywordDraft.trim());
    setDaysLt(daysLtDraft.trim());
    setPage(1);
  };

  useEffect(() => {
    load();
  }, [load]);

  const renderRemaining = (endTime) => {
    const now = Math.floor(Date.now() / 1000);
    const diff = Number(endTime || 0) - now;
    if (diff <= 0)
      return (
        <Tag color='grey' shape='circle' size='small'>
          {t('已到期')}
        </Tag>
      );
    const days = Math.ceil(diff / 86400);
    const color = days <= 3 ? 'red' : days <= 7 ? 'orange' : 'green';
    return (
      <Tag color={color} shape='circle' size='small'>
        {days} {t('天')}
      </Tag>
    );
  };

  const renderStatus = (record) => {
    const now = Math.floor(Date.now() / 1000);
    if (record.status === 'cancelled')
      return (
        <Tag color='red' shape='circle' size='small'>
          {t('已作废')}
        </Tag>
      );
    if (record.status === 'expired' || record.end_time <= now)
      return (
        <Tag color='grey' shape='circle' size='small'>
          {t('已到期')}
        </Tag>
      );
    return (
      <Tag color='green' shape='circle' size='small'>
        {t('生效中')}
      </Tag>
    );
  };

  const columns = useMemo(
    () => [
      {
        title: t('用户'),
        dataIndex: 'username',
        render: (text, record) => (
          <div className='flex flex-col text-xs leading-tight'>
            <Text strong>{text || '-'}</Text>
            <Text type='tertiary' size='small'>
              {record.user_email || ''}
            </Text>
          </div>
        ),
      },
      {
        title: t('套餐'),
        dataIndex: 'plan_title',
        render: (text) => text || '-',
      },
      {
        title: t('状态'),
        dataIndex: 'status',
        render: (_, record) => renderStatus(record),
      },
      {
        title: t('剩余天数'),
        dataIndex: 'end_time',
        render: (text) => renderRemaining(text),
      },
      {
        title: t('当周期已用 / 上限'),
        dataIndex: 'amount_used',
        render: (text, record) => {
          const used = Number(record.amount_used || 0);
          const cap = Number(record.amount_total || 0);
          if (cap <= 0) {
            return (
              <span>
                {renderQuota(used)} / <Text type='tertiary'>{t('不限')}</Text>
              </span>
            );
          }
          const pct = cap > 0 ? Math.min(100, (used / cap) * 100) : 0;
          const color = pct >= 90 ? 'red' : pct >= 70 ? 'orange' : undefined;
          return (
            <Tooltip content={`${pct.toFixed(0)}%`}>
              <span style={{ color: color ? `var(--semi-color-${color})` : undefined }}>
                {renderQuota(used)} / {renderQuota(cap)}
              </span>
            </Tooltip>
          );
        },
      },
      {
        title: t('累计消耗'),
        dataIndex: 'total_consumed',
        render: (text) => {
          if (!includeConsumed)
            return (
              <Text type='tertiary' size='small'>
                —
              </Text>
            );
          return renderQuota(Number(text || 0));
        },
      },
      {
        title: t('订阅时段'),
        dataIndex: 'start_time',
        render: (_, record) => {
          const fmt = (ts) => {
            if (!ts) return '-';
            const d = new Date(Number(ts) * 1000);
            return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`;
          };
          return (
            <span className='text-xs whitespace-nowrap'>
              {fmt(record.start_time)} → {fmt(record.end_time)}
            </span>
          );
        },
      },
    ],
    [includeConsumed, t],
  );

  const onPageChange = (p) => setPage(p);
  const onPageSizeChange = (sz) => {
    setPageSize(sz);
    setPage(1);
  };

  return (
    <CardPro
      type='type1'
      descriptionArea={
        <div className='flex items-center gap-2 text-xs text-[var(--semi-color-text-2)]'>
          <span>{t('用户订阅复盘')}</span>
          <span className='opacity-60'>·</span>
          <span>{t('共 {{n}} 条', { n: total })}</span>
        </div>
      }
      actionsArea={
        <div className='flex flex-wrap items-center gap-2 w-full'>
          <Select
            size='small'
            value={status}
            onChange={(v) => {
              setStatus(v);
              setPage(1);
            }}
            style={{ width: 120 }}
            optionList={[
              { value: 'active', label: t('生效中') },
              { value: 'expired', label: t('已到期') },
              { value: 'cancelled', label: t('已作废') },
              { value: '', label: t('全部状态') },
            ]}
          />
          <Input
            size='small'
            value={keywordDraft}
            onChange={setKeywordDraft}
            placeholder={t('搜索用户名 / 邮箱')}
            style={{ width: 220 }}
            onKeyDown={(e) => {
              if (e.key === 'Enter') submitFilters();
            }}
          />
          <Input
            size='small'
            value={daysLtDraft}
            onChange={setDaysLtDraft}
            placeholder={t('剩余天数 <')}
            style={{ width: 130 }}
            onKeyDown={(e) => {
              if (e.key === 'Enter') submitFilters();
            }}
          />
          <div className='flex items-center gap-1.5 ml-1'>
            <Switch
              size='small'
              checked={includeConsumed}
              onChange={(v) => {
                setIncludeConsumed(v);
                setPage(1);
              }}
            />
            <Text size='small' type='tertiary' style={{ fontSize: 12 }}>
              {t('计算累计消耗')}
            </Text>
          </div>
          <Button
            size='small'
            theme='solid'
            type='primary'
            icon={<RefreshCw size={14} />}
            onClick={submitFilters}
            loading={loading}
          >
            {t('查询')}
          </Button>
        </div>
      }
      paginationArea={createCardProPagination({
        currentPage: page,
        pageSize: pageSize,
        total,
        onPageChange,
        onPageSizeChange,
        t,
      })}
      t={t}
    >
      <CardTable
        columns={columns}
        dataSource={rows}
        rowKey='id'
        loading={loading}
        pagination={false}
        scroll={{ x: 'max-content' }}
      />
    </CardPro>
  );
};

export default UserSubscriptionsReviewTable;
