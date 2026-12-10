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
  Input,
  Radio,
  RadioGroup,
  Select,
  Spin,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import { Search } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { API, showError } from '../../helpers';
import BusinessJourneyTimeline from './BusinessJourneyTimeline';
import BusinessJourneyPeople from './BusinessJourneyPeople';
import BusinessJourneyInsights from './BusinessJourneyInsights';
import {
  JOURNEY_CACHE_TTL_MS,
  JOURNEY_FUNNELS,
  JOURNEY_MARKET_LABELS,
  JOURNEY_SEGMENT_OPTIONS,
  buildStageLabels,
  formatNumber,
} from './business-journey-view-model';

const { Text, Title } = Typography;

export default function BusinessJourneyAnalytics({
  params,
  market = 'global',
  dedicatedBeefTV = false,
  reloadToken = 0,
  onDataChange,
}) {
  const { t } = useTranslation();
  const [mode, setMode] = useState('people');
  const [view, setView] = useState('visitors');
  const [segment, setSegment] = useState('all');
  const [includeInternal, setIncludeInternal] = useState(false);
  const [searchInput, setSearchInput] = useState('');
  const [search, setSearch] = useState('');
  const [sourceInput, setSourceInput] = useState('');
  const [campaignInput, setCampaignInput] = useState('');
  const [source, setSource] = useState('');
  const [campaign, setCampaign] = useState('');
  const [funnel, setFunnel] = useState('activation');
  const [windowDays, setWindowDays] = useState(7);
  const [cohort, setCohort] = useState('register');
  const [dropoffStep, setDropoffStep] = useState(null);
  const [page, setPage] = useState(1);
  const [limit, setLimit] = useState(20);
  const [data, setData] = useState(null);
  const [insights, setInsights] = useState(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState(false);
  const [retry, setRetry] = useState(0);
  const [timelineVisitor, setTimelineVisitor] = useState(null);
  const requestId = useRef(0);
  const reloadSeen = useRef(reloadToken);
  const baseQuery = useMemo(
    () => ({
      ...params,
      market,
      view,
      segment,
      include_internal: includeInternal,
      search,
      source,
      campaign,
      funnel,
      window_days: windowDays,
      cohort,
    }),
    [
      params,
      market,
      view,
      segment,
      includeInternal,
      search,
      source,
      campaign,
      funnel,
      windowDays,
      cohort,
    ],
  );
  const timelineParams = useMemo(
    () => ({
      ...params,
      market,
      include_internal: includeInternal,
      ...(dropoffStep !== null || segment === 'stalled'
        ? { observation_days: windowDays }
        : {}),
    }),
    [params, market, includeInternal, dropoffStep, segment, windowDays],
  );

  useEffect(() => {
    setPage(1);
    setDropoffStep(null);
    setTimelineVisitor(null);
  }, [
    market,
    params,
    view,
    segment,
    includeInternal,
    search,
    source,
    campaign,
    funnel,
    windowDays,
  ]);

  useEffect(() => {
    const currentRequest = ++requestId.current;
    let cancelled = false;
    const forceRefresh = reloadSeen.current !== reloadToken || retry > 0;
    reloadSeen.current = reloadToken;
    setLoading(true);
    setError(false);
    // Never show a previous market or population under new filter labels.
    if (mode === 'people') setData(null);
    else setInsights(null);
    const endpoint =
      mode === 'people'
        ? '/api/business/journey'
        : '/api/business/journey/insights';
    const query =
      mode === 'people'
        ? {
            ...baseQuery,
            page,
            limit,
            ...(dropoffStep !== null ? { dropoff_step: dropoffStep } : {}),
          }
        : baseQuery;
    API.get(endpoint, {
      params: query,
      cacheTtlMs: JOURNEY_CACHE_TTL_MS,
      forceRefresh,
    })
      .then((res) => {
        if (cancelled || currentRequest !== requestId.current) return;
        if (!res.data.success)
          throw new Error(res.data.message || t('旅程数据加载失败'));
        const next = res.data.data || {};
        if (mode === 'people') {
          setData(next);
          onDataChange?.(next);
        } else setInsights(next);
      })
      .catch((cause) => {
        if (!cancelled && currentRequest === requestId.current) {
          setError(true);
          showError(cause);
        }
      })
      .finally(() => {
        if (!cancelled && currentRequest === requestId.current)
          setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [
    baseQuery,
    mode,
    page,
    limit,
    dropoffStep,
    reloadToken,
    retry,
    onDataChange,
    t,
  ]);

  const submitSearch = () => {
    setSearch(searchInput.trim());
    setPage(1);
  };
  const openTimeline = useCallback((record) => setTimelineVisitor(record), []);
  const stageLabels = useMemo(
    () => buildStageLabels(data?.stages, insights?.funnel?.stages),
    [data, insights],
  );
  const showFunnelControls =
    mode === 'conversion' || dropoffStep !== null || segment === 'stalled';
  return (
    <div className='min-w-0' data-testid='business-journey-analytics'>
      <div className='mb-4'>
        <Title heading={5} style={{ margin: 0 }}>
          {t('用户旅程')}
        </Title>
        <Text type='secondary'>
          {t('从操作顺序追到使用、付款与后续留存。')}
        </Text>
      </div>
      <div className='mb-4 flex flex-wrap items-center gap-3'>
        <RadioGroup
          aria-label={t('旅程工作视图')}
          type='button'
          value={mode}
          onChange={(event) => setMode(event.target.value)}
        >
          {[
            ['people', '用户明细'],
            ['conversion', '转化路径'],
            ['retention', '留存'],
          ].map(([key, label]) => (
            <Radio key={key} value={key}>
              {t(label)}
            </Radio>
          ))}
        </RadioGroup>
        <Tag color={dedicatedBeefTV ? 'violet' : 'blue'}>
          {dedicatedBeefTV ? 'BeefTV' : t(JOURNEY_MARKET_LABELS[market])}
        </Tag>
      </div>
      <div className='mb-4 flex flex-wrap items-center gap-3 rounded-lg border border-semi-color-border p-3'>
        <span className='sr-only' id='journey-identity-label'>
          {t('身份视角')}
        </span>
        <Select
          aria-labelledby='journey-identity-label'
          value={view}
          onChange={setView}
          style={{ width: 155 }}
          optionList={[
            { value: 'visitors', label: t('访客视角') },
            { value: 'users', label: t('账号视角') },
          ]}
        />
        <span className='sr-only' id='journey-segment-label'>
          {t('人群筛选')}
        </span>
        <Select
          aria-labelledby='journey-segment-label'
          value={segment}
          onChange={setSegment}
          style={{ width: 190 }}
          optionList={JOURNEY_SEGMENT_OPTIONS.map((option) => ({
            ...option,
            label: t(option.label),
          }))}
        />
        <Checkbox
          checked={includeInternal}
          onChange={(event) => setIncludeInternal(event.target.checked)}
        >
          {t('包含内部账号')}
        </Checkbox>
        <div className='flex w-full flex-wrap items-center gap-2 sm:w-auto'>
          <Input
            aria-label={t('访客 ID 或用户 ID')}
            value={searchInput}
            onChange={setSearchInput}
            onEnterPress={submitSearch}
            placeholder={t('访客 ID 或用户 ID')}
            style={{ width: 215, maxWidth: '100%' }}
            prefix={<Search size={14} />}
            showClear
          />
          <Button onClick={submitSearch}>{t('搜索')}</Button>
          {search && (
            <Button
              theme='borderless'
              onClick={() => {
                setSearchInput('');
                setSearch('');
              }}
            >
              {t('清除搜索')}
            </Button>
          )}
        </div>
      </div>
      <div className='mb-4 flex flex-wrap items-center gap-2'>
        <Input
          aria-label={t('来源筛选')}
          placeholder={t('来源（精确匹配）')}
          value={sourceInput}
          onChange={setSourceInput}
          style={{ width: 185, maxWidth: '100%' }}
        />
        <Input
          aria-label={t('活动筛选')}
          placeholder={t('活动（精确匹配）')}
          value={campaignInput}
          onChange={setCampaignInput}
          style={{ width: 185, maxWidth: '100%' }}
        />
        <Button
          onClick={() => {
            setSource(sourceInput.trim());
            setCampaign(campaignInput.trim());
          }}
        >
          {t('应用来源筛选')}
        </Button>
        {(source || campaign) && (
          <Button
            theme='borderless'
            onClick={() => {
              setSourceInput('');
              setCampaignInput('');
              setSource('');
              setCampaign('');
            }}
          >
            {t('清除来源筛选')}
          </Button>
        )}
      </div>
      {showFunnelControls && (
        <div className='mb-4 flex flex-wrap items-center gap-3'>
          <span className='sr-only' id='journey-funnel-label'>
            {t('转化目标')}
          </span>
          <Select
            aria-labelledby='journey-funnel-label'
            value={funnel}
            onChange={setFunnel}
            style={{ width: 255, maxWidth: '100%' }}
            optionList={JOURNEY_FUNNELS.map((option) => ({
              ...option,
              label: t(option.label),
            }))}
          />
          <span className='sr-only' id='journey-window-label'>
            {t('观察窗口')}
          </span>
          <Select
            aria-labelledby='journey-window-label'
            value={windowDays}
            onChange={setWindowDays}
            style={{ width: 145 }}
            optionList={[1, 7, 30].map((value) => ({
              value,
              label: t('观察 {{days}} 天', { days: value }),
            }))}
          />
        </div>
      )}
      {mode === 'people' && dropoffStep !== null && (
        <div className='mb-4 flex flex-wrap items-center gap-2'>
          <Tag color='orange'>
            {t('第 {{step}} 步后未继续的成熟人群', { step: dropoffStep + 1 })}
            <span className='ml-2'>
              {t('明细包含筛选结束日后的观察期；转化期限按每人起点计算。')}
            </span>
          </Tag>
          <Button
            theme='borderless'
            size='small'
            onClick={() => setDropoffStep(null)}
          >
            {t('清除下钻筛选')}
          </Button>
        </div>
      )}
      {view === 'visitors' && (
        <Text type='tertiary' size='small' className='mb-4 block'>
          {t('访客按浏览器去重；账号视角合并已确认归属的跨设备活动。')}
        </Text>
      )}
      <div aria-busy={loading}>
        <Spin spinning={loading}>
          {loading ? (
            <div className='flex min-h-[200px] items-center justify-center'>
              <Text type='secondary'>{t('正在加载旅程数据')}</Text>
            </div>
          ) : error ? (
            <Empty description={t('旅程数据加载失败')}>
              <Button onClick={() => setRetry((value) => value + 1)}>
                {t('重试')}
              </Button>
            </Empty>
          ) : mode === 'people' ? (
            <>
              <dl className='mb-4 grid grid-cols-2 gap-3 border-y border-semi-color-border py-4 lg:grid-cols-4'>
                {[
                  [
                    t(view === 'users' ? '账号数' : '访客数'),
                    data?.totals?.visitors,
                  ],
                  [
                    t(view === 'users' ? '已注册账号' : '已注册访客'),
                    data?.totals?.registered_visitors,
                  ],
                  [t('历史已付费'), data?.totals?.paid_visitors],
                  [t('回访'), data?.totals?.returning_visitors],
                ].map(([label, value]) => (
                  <div key={label}>
                    <dt className='text-sm text-semi-color-text-2'>{label}</dt>
                    <dd className='mt-1 text-2xl font-semibold tabular-nums'>
                      {formatNumber(value)}
                    </dd>
                  </div>
                ))}
              </dl>
              <BusinessJourneyPeople
                data={data}
                loading={loading}
                view={view}
                market={market}
                timeZone={params?.tz}
                page={page}
                limit={limit}
                onPageChange={setPage}
                onLimitChange={(value) => {
                  setLimit(value);
                  setPage(1);
                }}
                onOpen={openTimeline}
              />
              {(data?.notes || []).map((note) => (
                <Text
                  key={note}
                  type='tertiary'
                  size='small'
                  className='mt-2 block'
                >
                  {t(note)}
                </Text>
              ))}
            </>
          ) : (
            <BusinessJourneyInsights
              mode={mode}
              data={insights}
              cohort={cohort}
              onCohortChange={setCohort}
              onDropoff={(index) => {
                setDropoffStep(index);
                setPage(1);
                setMode('people');
              }}
              timeZone={params?.tz}
            />
          )}
        </Spin>
      </div>
      <BusinessJourneyTimeline
        visible={Boolean(timelineVisitor)}
        visitor={timelineVisitor}
        view={view}
        params={timelineParams}
        stageLabels={stageLabels}
        onClose={() => setTimelineVisitor(null)}
      />
    </div>
  );
}
