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

import React, { useContext, useEffect, useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { KeyRound, Monitor, ChevronLeft, ChevronRight } from 'lucide-react';
import { API, renderQuota } from './runtime';
import { showError } from '../../../helpers/utils.jsx';
import { UserContext } from '../../../context/User';
import {
  buildGlobalOnboardingState,
  isGlobalCreditOrder,
  loadEnterpriseDashboardSnapshot,
  normalizePageItems,
} from './global-console-state.js';
import GlobalFirstRequest from './GlobalFirstRequest.jsx';
import { getLogOther } from '../../../helpers/log';
import '../../GlobalConsole/global-console.css';
import './enterprise-membership.css';
import { beefTVDocsOrigin, isBeefTVSite } from '../../../helpers/site-brand';
import { formatBytes, percentUsed } from './membership-team-helpers.mjs';

const COPY = {
  title: '概览',
  balance: '可用余额',
  spend: '近7天消费',
  requests: '近7天请求',
  keys: 'API 密钥',
  recent: '最近请求',
  viewUsage: '查看全部用量',
  emptyActivity: '最近的 API 请求会显示在这里。',
  setup: '开始使用',
  setupNavigation: '设置步骤',
  previousStep: '上一步',
  nextStep: '下一步',
  setupComplete: '设置已完成',
  setupCompleteCopy: '账户可以开始调用 API。',
  completed: '已完成',
  accountSummary: '账户摘要',
  time: '时间',
  model: '模型',
  tokens: 'Tokens',
  cost: '费用',
  status: '状态',
  retry: '重试',
  loadingActivity: '正在读取请求…',
  activityError: '暂时读不到请求记录。',
  unknownModel: '未知模型',
  failed: '失败',
  pending: '处理中',
  succeeded: '已完成',
  createKey: '创建密钥',
  apiKeys: 'API 密钥',
};

const formatRecentTime = (timestamp) =>
  new Date(Number(timestamp || 0) * 1000).toLocaleString('zh-CN', {
    month: 'numeric',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  });

const formatTokenCount = (log) =>
  Number(log?.prompt_tokens || 0) + Number(log?.completion_tokens || 0);

const SETUP_STAGES = [
  {
    index: '01',
    title: '充值企业钱包',
    copy: '充值后即可调用模型。',
    action: '去充值',
    to: '/console/topup',
  },
  {
    index: '02',
    title: '创建 API 密钥',
    copy: '在服务端创建密钥，并妥善保存。',
    action: '创建密钥',
    to: '/console/token',
  },
  {
    index: '03',
    title: '发起首次调用',
    copy: '发送一次请求，然后在用量里核对。',
    action: '查看密钥',
    to: '/console/token',
  },
];

export function EnterpriseSetupStage({
  activeStep = 1,
  completedSteps = 0,
  completedStages,
  firstRequest,
  onPrevious,
  onNext,
  transitionDirection = 'next',
}) {
  const stage = SETUP_STAGES[activeStep - 1];
  const stageCompletion =
    completedStages || [1, 2, 3].map((step) => step <= completedSteps);

  return (
    <>
      <div className='global-dashboard-panel-head'>
        <h2>{COPY.setup}</h2>
        <div className='global-setup-nav' aria-label={COPY.setupNavigation}>
          <button
            type='button'
            aria-label={COPY.previousStep}
            disabled={activeStep === 1}
            onClick={onPrevious}
          >
            <ChevronLeft aria-hidden='true' size={15} strokeWidth={2.2} />
          </button>
          <span>{activeStep}/3</span>
          <button
            type='button'
            aria-label={COPY.nextStep}
            disabled={activeStep === 3}
            onClick={onNext}
          >
            <ChevronRight aria-hidden='true' size={15} strokeWidth={2.2} />
          </button>
        </div>
      </div>

      <div
        className='global-setup-track'
        aria-label={`3 步里已完成 ${completedSteps} 步`}
      >
        {[1, 2, 3].map((step) => (
          <span
            key={step}
            className={stageCompletion[step - 1] ? 'done' : ''}
            data-setup-step={step}
            data-complete={String(Boolean(stageCompletion[step - 1]))}
          />
        ))}
      </div>

      <div
        key={`${activeStep}-${transitionDirection}`}
        className={`global-setup-stage-content global-setup-stage-content--${transitionDirection}`}
      >
        {completedSteps === 3 ? (
          <div className='global-setup-complete'>
            <span aria-hidden='true'>✓</span>
            <div>
              <strong>{COPY.setupComplete}</strong>
              <small>{COPY.setupCompleteCopy}</small>
            </div>
            <Link to='/console/token'>{COPY.apiKeys}</Link>
          </div>
        ) : (
          <div className='global-setup-summary'>
            <div className='global-setup-summary-copy'>
              <span>{stage.index}</span>
              <div>
                <div className='global-setup-summary-title'>
                  <strong>{stage.title}</strong>
                  {stageCompletion[activeStep - 1] && (
                    <small>{COPY.completed}</small>
                  )}
                </div>
                <p>{stage.copy}</p>
              </div>
            </div>
            {activeStep === 3 && firstRequest ? (
              firstRequest
            ) : (
              <Link className='global-button' to={stage.to}>
                {stage.action}
              </Link>
            )}
          </div>
        )}
      </div>
    </>
  );
}

const GlobalConsole = () => {
  const { t } = useTranslation();
  const beefTV = isBeefTVSite();
  const [userState, userDispatch] = useContext(UserContext);
  const [tokens, setTokens] = useState([]);
  const [orders, setOrders] = useState([]);
  const [snapshot, setSnapshot] = useState(null);
  const [membershipSummary, setMembershipSummary] = useState(null);
  const [keyCount, setKeyCount] = useState(null);
  const [loadError, setLoadError] = useState(false);
  const [loading, setLoading] = useState(true);
  const [selectedSetupStep, setSelectedSetupStep] = useState(1);
  const [setupTransitionDirection, setSetupTransitionDirection] =
    useState('next');

  const refresh = async () => {
    setLoading(true);
    setLoadError(false);
    try {
      const [selfRes, tokenRes, orderRes, activity, memberRes] = await Promise.all([
        API.get('/api/user/self'),
        beefTV
          ? Promise.resolve({ data: {} })
          : API.get('/api/token/?p=1&page_size=20'),
        API.get('/api/user/topup/self?p=1&page_size=20'),
        loadEnterpriseDashboardSnapshot(API).then(
          (next) => ({ snapshot: next }),
          (error) => ({ error }),
        ),
        beefTV
          ? API.get('/api/beeftv/membership').catch(() => ({ data: {} }))
          : Promise.resolve({ data: {} }),
      ]);
      if (selfRes.data?.success) {
        userDispatch({ type: 'login', payload: selfRes.data.data });
        localStorage.setItem('user', JSON.stringify(selfRes.data.data));
      }
      if (memberRes?.data?.success) {
        setMembershipSummary(memberRes.data.data || null);
      }
      if (tokenRes.data?.success) {
        const page = tokenRes.data.data;
        setTokens(normalizePageItems(page));
        setKeyCount(
          Number.isFinite(Number(page?.total))
            ? Number(page.total)
            : normalizePageItems(page).length,
        );
      }
      if (orderRes.data?.success) {
        setOrders(
          normalizePageItems(orderRes.data.data).filter(isGlobalCreditOrder),
        );
      }
      setSnapshot(activity.snapshot || null);
      if (activity.error) {
        setLoadError(true);
        showError(activity.error.message || COPY.activityError);
      }
    } catch (error) {
      setLoadError(true);
      setSnapshot(null);
      showError(error?.message || '暂时读不到概览');
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    refresh();
  }, []);

  const state = useMemo(
    () =>
      buildGlobalOnboardingState({
        user: userState?.user,
        tokens,
        globalOrders: orders,
      }),
    [orders, tokens, userState?.user],
  );

  const funded = state.hasCredit || state.hasPayment;
  const metrics = [
    {
      label: COPY.balance,
      value: loading ? '—' : renderQuota(userState?.user?.quota || 0),
    },
    {
      label: COPY.spend,
      value: loading || !snapshot ? '—' : renderQuota(snapshot.spentQuota),
    },
    {
      label: COPY.requests,
      value:
        loading || !snapshot
          ? '—'
          : snapshot.requestCount.toLocaleString('zh-CN'),
    },
    {
      label: COPY.keys,
      value:
        loading || keyCount == null
          ? '—'
          : Number(keyCount).toLocaleString('zh-CN'),
    },
  ];

  const recommendedSetupStep = funded ? (state.hasKey ? 3 : 2) : 1;

  useEffect(() => {
    setSelectedSetupStep(recommendedSetupStep);
  }, [recommendedSetupStep]);

  return (
    <main className='global-console-page global-dashboard-page'>
      <div className='global-console-shell global-console-shell--compact'>
        <section className='global-workspace' aria-labelledby='dashboard-title'>
          <header className='global-workspace-header'>
            <div className='global-workspace-title'>
              <h1 id='dashboard-title'>{beefTV ? '账户概览' : COPY.title}</h1>
            </div>
            <Link className='global-button' to='/console/token'><KeyRound aria-hidden='true' />API Key</Link>
          </header>

          <div className='global-workspace-content'>
            <section
              className='global-dashboard-metrics'
              aria-label={COPY.accountSummary}
            >
              {(beefTV ? metrics.slice(0, 3) : metrics).map((metric) => (
                <article className='global-dashboard-metric' key={metric.label}>
                  {metric.label === COPY.balance ? (
                    <div className='workspace-balance-metric-head'>
                      <span>{metric.label}</span>
                      <Link className='global-button workspace-balance-topup' to='/console/topup'>充值</Link>
                    </div>
                  ) : <span>{metric.label}</span>}
                  <strong>{metric.value}</strong>
                </article>
              ))}
            </section>

            {beefTV && membershipSummary && (
              <div className='enterprise-overview-cloud-strip' aria-label='云空间与会员摘要'>
                <div className='enterprise-overview-cloud-left'>
                  <strong>
                    {membershipSummary.personal_membership?.plan_name || 'Free 免费版'}
                  </strong>
                  <span className='tabular-nums'>
                    云空间 {formatBytes(membershipSummary.cloud_sync?.storage_used_bytes || 0)} /{' '}
                    {formatBytes(
                      membershipSummary.cloud_sync?.storage_limit_bytes ||
                        membershipSummary.personal_membership?.storage_limit_bytes ||
                        0,
                    )}
                  </span>
                  <span className='enterprise-overview-cloud-bar' aria-hidden='true'>
                    <span
                      style={{
                        width: `${percentUsed(
                          membershipSummary.cloud_sync?.storage_used_bytes,
                          membershipSummary.cloud_sync?.storage_limit_bytes ||
                            membershipSummary.personal_membership?.storage_limit_bytes,
                        )}%`,
                      }}
                    />
                  </span>
                  <span className='tabular-nums'>
                    本月下载 {formatBytes(membershipSummary.cloud_sync?.monthly_download_used_bytes || 0)} /{' '}
                    {formatBytes(
                      membershipSummary.cloud_sync?.monthly_download_limit_bytes ||
                        membershipSummary.personal_membership?.monthly_download_bytes ||
                        0,
                    )}
                  </span>
                  {(membershipSummary.teams || []).length > 0 && (
                    <span>
                      ·{' '}
                      <Link className='enterprise-membership-inline-link' to='/console/team'>
                        已加入 {membershipSummary.teams.length} 个团队
                      </Link>
                    </span>
                  )}
                </div>
                <Link className='enterprise-membership-inline-link' to='/console/cloud-space'>
                  管理云空间
                </Link>
              </div>
            )}

            <div className='global-dashboard-main'>
              <section className='global-dashboard-panel global-dashboard-activity'>
                <div className='global-dashboard-panel-head'>
                  <h2>{beefTV ? t('最近生成') : COPY.recent}</h2>
                  <Link to='/console/log'>{COPY.viewUsage}</Link>
                </div>
                {snapshot?.recent.length > 0 ? (
                  <div className='global-dashboard-request-list'>
                    <div
                      className='global-dashboard-request-head'
                      aria-hidden='true'
                    >
                      <span>{COPY.time}</span>
                      <span>{COPY.model}</span>
                      <span>{COPY.tokens}</span>
                      <span>{COPY.cost}</span>
                      <span>{COPY.status}</span>
                    </div>
                    {snapshot.recent.map((log) => {
                      const other = getLogOther(log.other);
                      const failed =
                        Number(log.type) === 5 ||
                        other?.task_usage_state === 'failed';
                      const pending =
                        other?.task_usage_state === 'pending' ||
                        other?.usage_receipt_state === 'provisional';
                      return (
                        <div
                          className='global-dashboard-request'
                          key={log.id || log.request_id}
                        >
                          <time>{formatRecentTime(log.created_at)}</time>
                          <strong title={log.model_name}>
                            {log.model_name || COPY.unknownModel}
                          </strong>
                          <span>
                            {formatTokenCount(log).toLocaleString('zh-CN')}
                          </span>
                          <span className='global-dashboard-request-cost'>
                            {pending || Number(log.type) === 5
                              ? '—'
                              : renderQuota(log.quota || 0)}
                          </span>
                          <b
                            className={
                              failed
                                ? 'failed'
                                : pending
                                  ? 'pending'
                                  : 'success'
                            }
                          >
                            {failed
                              ? COPY.failed
                              : pending
                                ? COPY.pending
                                : COPY.succeeded}
                          </b>
                        </div>
                      );
                    })}
                  </div>
                ) : (
                  <div className='global-dashboard-empty'>
                    <span>
                      {loading
                        ? COPY.loadingActivity
                        : loadError
                          ? COPY.activityError
                          : beefTV
                            ? t('在 BeefTV 中创作后，生成记录会显示在这里。')
                            : COPY.emptyActivity}
                    </span>
                    {!loading &&
                      (loadError ? (
                        <button
                          className='global-button secondary'
                          onClick={refresh}
                        >
                          {COPY.retry}
                        </button>
                      ) : beefTV ? (
                        <a href='/help'>{t('连接 BeefTV')}</a>
                      ) : (
                        <Link to='/console/token'>{COPY.createKey}</Link>
                      ))}
                  </div>
                )}
              </section>

              <section className={`global-dashboard-panel global-dashboard-setup${beefTV ? ' beeftv-connection-panel' : ''}`}>
                {beefTV ? (
                  <BeefTVGettingStarted />
                ) : (
                  <EnterpriseSetupStage
                    firstRequest={
                      <GlobalFirstRequest
                        tokens={tokens}
                        checking={loading}
                        onCheck={refresh}
                      />
                    }
                    activeStep={selectedSetupStep}
                    completedSteps={state.completed}
                    completedStages={[
                      funded,
                      state.hasKey,
                      state.hasFirstRequest,
                    ]}
                    onPrevious={() => {
                      setSetupTransitionDirection('previous');
                      setSelectedSetupStep((step) => Math.max(1, step - 1));
                    }}
                    onNext={() => {
                      setSetupTransitionDirection('next');
                      setSelectedSetupStep((step) => Math.min(3, step + 1));
                    }}
                    transitionDirection={setupTransitionDirection}
                  />
                )}
              </section>
            </div>
          </div>
        </section>
      </div>
    </main>
  );
};

export default GlobalConsole;

export function BeefTVGettingStarted() {
  const { t } = useTranslation();
  return (
    <div className='beeftv-getting-started'>
      <h2><Monitor size={20} strokeWidth={1.6} aria-hidden='true' />{t('连接 BeefTV')}</h2>
      <ol className='beeftv-connection-steps' aria-label={t('桌面端连接步骤')}>
        <li>
          <span className='beeftv-connection-step-number' aria-hidden='true'>01</span>
          <div className='beeftv-connection-step-content'>
            <h3>{t('打开网页版或下载客户端')}</h3>
            <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8, marginTop: 6 }}>
              <a
                className='global-button beeftv-connection-primary'
                href='https://web.beeftv.cn'
                target='_blank'
                rel='noopener noreferrer'
              >
                {t('打开网页版')}
              </a>
              <a className='global-button secondary' href='/#download'>
                {t('下载 BeefTV')}
              </a>
            </div>
          </div>
        </li>
        <li>
          <span className='beeftv-connection-step-number' aria-hidden='true'>02</span>
          <div className='beeftv-connection-step-content'>
            <h3>{t('找到官方渠道')}</h3>
            <p>{t('打开「模型配置」')}<br />{t('选择「BeefTV 官方渠道」')}</p>
          </div>
        </li>
        <li>
          <span className='beeftv-connection-step-number' aria-hidden='true'>03</span>
          <div className='beeftv-connection-step-content'>
            <h3>{t('完成连接')}</h3>
            <p>{t('点击「一键连接」')}</p>
          </div>
        </li>
      </ol>
      <div className='beeftv-connection-links'>
        <a className='beeftv-connection-guide' href='/help'>
          {t('查看连接指南')}
        </a>
        <a
          className='beeftv-connection-guide'
          href={`${beefTVDocsOrigin()}/docs/overview/user-guide`}
          target='_blank'
          rel='noopener noreferrer'
        >
          {t('用户使用指南')}
        </a>
      </div>
    </div>
  );
}
