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

import React, {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';
import {
  Button,
  Checkbox,
  Empty,
  SideSheet,
  Spin,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import { useTranslation } from 'react-i18next';
import { API, showError } from '../../helpers';
import { useIsMobile } from '../../hooks/common/useIsMobile';
import {
  JOURNEY_CACHE_TTL_MS,
  JOURNEY_RESULTS,
  formatAmount,
  formatDateTime,
  groupTimelineSessions,
  mergeTimelinePage,
  paidAmountLabel,
  refundAmountLabel,
  stageColor,
  translateJourneyLabel,
} from './business-journey-view-model';

const { Text } = Typography;
const SummaryCell = ({ label, children }) => (
  <div className='min-w-0'>
    <Text type='tertiary' size='small'>
      {label}
    </Text>
    <div className='mt-1 break-words'>{children}</div>
  </div>
);
const isBackgroundEvent = (event) =>
  ['exposure', 'entry_view', 'heartbeat', 'scroll', 'scroll_depth'].includes(
    event.event_type,
  );

export default function BusinessJourneyTimeline({
  visible,
  visitor,
  view = 'visitors',
  params,
  stageLabels = {},
  onClose,
}) {
  const { t } = useTranslation();
  const mobile = useIsMobile();
  const [timeline, setTimeline] = useState(null);
  const [loading, setLoading] = useState(false);
  const [failed, setFailed] = useState(false);
  const [showBackground, setShowBackground] = useState(false);
  const requestId = useRef(0);
  const mounted = useRef(true);
  const date = (value) => formatDateTime(value, t('暂无'), params?.tz);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      requestId.current += 1;
    };
  }, []);
  const identity = useMemo(() => {
    if (
      (view === 'users' ||
        visitor?.person_key?.startsWith('u:') ||
        !visitor?.visitor_id) &&
      visitor?.user_id
    )
      return { user_id: visitor.user_id };
    return visitor?.visitor_id ? { visitor_id: visitor.visitor_id } : null;
  }, [view, visitor]);
  const load = useCallback(
    async (cursor) => {
      if (!identity) return;
      const current = ++requestId.current;
      setLoading(true);
      setFailed(false);
      try {
        const res = await API.get('/api/business/journey/timeline', {
          params: {
            ...params,
            ...identity,
            limit: 100,
            ...(cursor ? { cursor } : {}),
          },
          cacheTtlMs: JOURNEY_CACHE_TTL_MS,
        });
        if (!mounted.current || current !== requestId.current) return;
        if (!res.data.success)
          throw new Error(res.data.message || t('时间线加载失败'));
        setTimeline((previous) =>
          cursor ? mergeTimelinePage(previous, res.data.data) : res.data.data,
        );
      } catch (error) {
        if (mounted.current && current === requestId.current) {
          setFailed(true);
          showError(error);
        }
      } finally {
        if (mounted.current && current === requestId.current) setLoading(false);
      }
    },
    [identity, params, t],
  );
  useEffect(() => {
    requestId.current += 1;
    setTimeline(null);
    setShowBackground(false);
    if (visible) load();
    return () => {
      requestId.current += 1;
    };
  }, [visible, load]);
  const events = timeline?.events || [];
  const visibleEvents = useMemo(
    () =>
      showBackground
        ? events
        : events.filter((event) => !isBackgroundEvent(event)),
    [events, showBackground],
  );
  const sessions = useMemo(
    () => groupTimelineSessions(visibleEvents),
    [visibleEvents],
  );
  const hiddenCount = events.length - visibleEvents.length;
  const summary = { ...visitor, ...timeline, market: params?.market };
  return (
    <SideSheet
      title={t('用户旅程时间线')}
      visible={visible}
      onCancel={onClose}
      placement='right'
      width={mobile ? '100%' : 680}
      bodyStyle={{ padding: mobile ? 16 : 24 }}
    >
      <Spin spinning={loading && !timeline}>
        {timeline ? (
          <div data-testid='journey-timeline'>
            <div className='mb-5 grid grid-cols-1 gap-4 rounded-lg border border-semi-color-border p-4 sm:grid-cols-2'>
              <SummaryCell label={t('用户')}>
                {summary.identity_conflict
                  ? t('身份归属不确定')
                  : summary.user_id
                    ? summary.username || `#${summary.user_id}`
                    : t('匿名访客')}
                {summary.user_id > 0 && (
                  <Text type='tertiary' size='small' className='block'>
                    {summary.registered_at
                      ? date(summary.registered_at)
                      : t('注册时间未采集')}
                  </Text>
                )}
              </SummaryCell>
              {summary.visitor_id && (
                <SummaryCell label={t('访客 ID')}>
                  <Text copyable className='break-all'>
                    {summary.visitor_id}
                  </Text>
                </SummaryCell>
              )}
              <SummaryCell label={t('最高阶段')}>
                <Tag color={stageColor(summary.last_stage)}>
                  {t(
                    summary.last_stage_label ||
                      stageLabels[summary.last_stage] ||
                      '暂无',
                  )}
                </Tag>
              </SummaryCell>
              <SummaryCell label={t('最后操作')}>
                {translateJourneyLabel(
                  summary.last_action || '最后操作未采集',
                  t,
                )}
                <Text type='tertiary' size='small' className='block break-all'>
                  {summary.last_action_path || summary.last_path}
                </Text>
                <Text type='tertiary' size='small' className='block'>
                  {date(summary.last_action_at)}
                </Text>
              </SummaryCell>
              <SummaryCell label={t('首次成功调用')}>
                {summary.first_success_at
                  ? date(summary.first_success_at)
                  : t('尚无成功记录')}
              </SummaryCell>
              {(summary.refunded_amount_usd > 0 ||
                summary.refunded_amount_cny > 0) && (
                <SummaryCell label={t('已记录退款')}>
                  {refundAmountLabel(summary)}
                </SummaryCell>
              )}
              <SummaryCell label={t('本期付款')}>
                {paidAmountLabel(summary, true)}
              </SummaryCell>
              <SummaryCell label={t('历史付款')}>
                {paidAmountLabel(summary)}
                {summary.first_paid_at > 0 && (
                  <Text type='tertiary' size='small' className='block'>
                    {t('首次')} {date(summary.first_paid_at)}
                  </Text>
                )}
              </SummaryCell>
            </div>
            {(timeline.quality_notes || []).map((note) => (
              <Text
                key={note}
                type='warning'
                size='small'
                className='mb-2 block'
              >
                {t(note)}
              </Text>
            ))}
            <div className='mb-5'>
              <Checkbox
                checked={showBackground}
                onChange={(event) => setShowBackground(event.target.checked)}
              >
                {t('显示曝光与后台事件')}
              </Checkbox>
              {hiddenCount > 0 && (
                <Text type='tertiary' size='small' className='mt-1 block'>
                  {t('已折叠 {{count}} 条后台事件', { count: hiddenCount })}
                </Text>
              )}
            </div>
            {sessions.length ? (
              <div className='space-y-5'>
                {sessions.map((session, sessionIndex) => (
                  <section
                    key={session.key}
                    aria-label={t('会话 {{number}}', {
                      number: sessionIndex + 1,
                    })}
                  >
                    <div className='mb-3 border-b border-semi-color-border pb-2'>
                      <strong>
                        {session.key === 'unknown'
                          ? t('未关联会话的记录')
                          : t('会话 {{number}}', { number: sessionIndex + 1 })}
                      </strong>
                      <Text type='tertiary' size='small' className='mt-1 block'>
                        {date(session.startedAt)}
                      </Text>
                    </div>
                    <ol className='space-y-4'>
                      {session.events.map((event, index) => {
                        const result =
                          JOURNEY_RESULTS[event.result] ||
                          (['click', 'button_click', 'entry_click'].includes(
                            event.event_type,
                          )
                            ? JOURNEY_RESULTS.click
                            : null);
                        return (
                          <li
                            key={
                              event.event_id ||
                              event.id ||
                              `${event.created_at}-${index}`
                            }
                            className='border-l-2 border-semi-color-border pl-3'
                          >
                            <div className='flex flex-wrap items-center gap-2'>
                              <Text type='tertiary' size='small'>
                                {date(
                                  Number(event.occurred_at_ms || 0) / 1000 ||
                                    event.created_at,
                                )}
                              </Text>
                              {result && (
                                <Tag color={result[1]} size='small'>
                                  {t(result[0])}
                                </Tag>
                              )}
                              {['unknown', 'received'].includes(
                                event.order_confidence,
                              ) && (
                                <Tag color='grey' size='small'>
                                  {t('顺序未确认')}
                                </Tag>
                              )}
                            </div>
                            <div className='mt-1 break-words font-medium'>
                              {translateJourneyLabel(
                                event.label ||
                                  event.event_key ||
                                  event.event_type,
                                t,
                              )}
                            </div>
                            {event.path && (
                              <Text
                                type='tertiary'
                                size='small'
                                className='mt-1 block break-all'
                              >
                                {event.path}
                              </Text>
                            )}
                            {(event.amount_usd > 0 || event.amount_cny > 0) && (
                              <Text
                                type='secondary'
                                size='small'
                                className='mt-1 block'
                              >
                                {event.amount_usd > 0
                                  ? formatAmount(event.amount_usd, '$')
                                  : formatAmount(event.amount_cny, '¥')}
                              </Text>
                            )}
                          </li>
                        );
                      })}
                    </ol>
                  </section>
                ))}
              </div>
            ) : (
              <Empty
                description={t(
                  events.length
                    ? '当前记录均为后台事件，可勾选查看。'
                    : '该访客在所选范围内没有事件记录。',
                )}
              />
            )}
            {timeline.has_more && (
              <Button
                className='mt-5'
                block
                loading={loading}
                disabled={loading || !timeline.next_cursor}
                onClick={() => load(timeline.next_cursor)}
              >
                {t(failed ? '重试加载更多' : '加载更多事件')}
              </Button>
            )}
            {!timeline.has_more && (
              <Text type='tertiary' size='small' className='mt-5 block'>
                {t('已展示所选范围内全部已采集记录')}
              </Text>
            )}
          </div>
        ) : loading ? (
          <div className='min-h-[180px]' />
        ) : (
          <Empty description={t('没有加载到该访客的时间线')}>
            <Button onClick={() => load()}>{t('重试')}</Button>
          </Empty>
        )}
      </Spin>
    </SideSheet>
  );
}
