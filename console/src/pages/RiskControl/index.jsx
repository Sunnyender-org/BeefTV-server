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

import React, { useCallback, useEffect, useState } from 'react';
import {
  Banner,
  Spin,
  TabPane,
  Tabs,
  Tag,
  Typography,
} from '@douyinfe/semi-ui';
import { useTranslation } from 'react-i18next';
import { useLocation, useNavigate } from 'react-router-dom';
import { API, isRoot, showError, toBoolean } from '../../helpers';
import SettingsRiskControl from '../Setting/Operation/SettingsRiskControl';
import RiskOverview from './RiskOverview';
import {
  RISK_CONTROL_PAGE_PATHS,
  riskControlPageForAccess,
  riskControlPageFromPath,
} from './risk-control-page';

const RISK_CONTROL_DEFAULTS = Object.freeze({
  RiskControlEnabled: false,
  RiskControlMode: 'off',
  RiskControlOpenAISafetyIdentifierMode: 'off',
  RiskControlOpenAIModerationMode: 'off',
  RiskControlOpenAIModerationBaseURL: 'https://api.openai.com',
  RiskControlOpenAIModerationModel: 'omni-moderation-latest',
  RiskControlOpenAIModerationTimeoutMs: 2000,
  RiskControlOpenAIModerationUserCooldownSeconds: 3600,
  RiskControlOpenAIModerationActionMinScore: 0.8,
  RiskControlAutoUserDisableMode: 'off',
  RiskControlUserWhitelist: '',
  RiskControlFailOpen: true,
  RiskControlContactQQ: '1366283741',
});

export default function RiskControlPage() {
  const { t } = useTranslation();
  const location = useLocation();
  const navigate = useNavigate();
  const [loading, setLoading] = useState(true);
  const [options, setOptions] = useState({ ...RISK_CONTROL_DEFAULTS });
  const canManageSettings = isRoot();
  const requestedPage = riskControlPageFromPath(location.pathname);
  const activePage = riskControlPageForAccess(
    location.pathname,
    canManageSettings,
  );

  const refreshOptions = useCallback(async () => {
    if (!canManageSettings) {
      setLoading(false);
      return;
    }
    setLoading(true);
    try {
      const res = await API.get('/api/option/');
      const { success, message, data } = res.data;
      if (!success) {
        showError(message);
        return;
      }
      const nextOptions = { ...RISK_CONTROL_DEFAULTS };
      data.forEach((item) => {
        if (!Object.prototype.hasOwnProperty.call(nextOptions, item.key)) {
          return;
        }
        nextOptions[item.key] =
          typeof nextOptions[item.key] === 'boolean'
            ? toBoolean(item.value)
            : item.value;
      });
      setOptions(nextOptions);
    } catch {
      showError(t('风控设置加载失败'));
    } finally {
      setLoading(false);
    }
  }, [canManageSettings, t]);

  useEffect(() => {
    refreshOptions();
  }, [refreshOptions]);

  useEffect(() => {
    if (!canManageSettings && requestedPage === 'settings') {
      navigate(RISK_CONTROL_PAGE_PATHS.overview, { replace: true });
    }
  }, [canManageSettings, navigate, requestedPage]);

  const changePage = (page) => {
    const path = RISK_CONTROL_PAGE_PATHS[page];
    if (path && path !== location.pathname) navigate(path);
  };

  return (
    <div style={{ marginTop: 60, padding: '0 12px 32px' }}>
      <div
        style={{
          alignItems: 'flex-start',
          display: 'flex',
          flexWrap: 'wrap',
          gap: 12,
          justifyContent: 'space-between',
          marginBottom: 14,
        }}
      >
        <div>
          <Typography.Title heading={3} style={{ margin: 0 }}>
            {t('风控管理')}
          </Typography.Title>
          <Typography.Text type='secondary'>
            {t('追踪上游风险信号，处理审核项，并集中管理风控策略。')}
          </Typography.Text>
        </div>
        {canManageSettings ? (
          <Tag color={options.RiskControlEnabled ? 'green' : 'grey'}>
            {options.RiskControlEnabled ? t('风控已启用') : t('风控未启用')}
          </Tag>
        ) : (
          <Tag color='blue'>{t('管理员审计视图')}</Tag>
        )}
      </div>

      <Tabs
        type='line'
        activeKey={activePage}
        onChange={changePage}
        style={{ marginBottom: 16 }}
      >
        <TabPane tab={t('总览')} itemKey='overview' />
        <TabPane tab={t('原始事件')} itemKey='events' />
        <TabPane tab={t('审核队列')} itemKey='review' />
        {canManageSettings ? (
          <TabPane tab={t('策略配置')} itemKey='settings' />
        ) : null}
      </Tabs>

      {activePage === 'overview' ? (
        <RiskOverview
          options={options}
          canManageSettings={canManageSettings}
          onNavigate={changePage}
          onRefreshOptions={canManageSettings ? refreshOptions : undefined}
        />
      ) : (
        <Spin spinning={loading}>
          {activePage === 'settings' ? (
            <Banner
              fullMode={false}
              type='warning'
              description={t(
                '策略配置会影响全局风控与账号处置。保存前请核对模式、白名单和自动停用设置。',
              )}
              style={{ marginBottom: 12 }}
            />
          ) : null}
          <SettingsRiskControl
            activeSection={activePage}
            options={options}
            refresh={refreshOptions}
          />
        </Spin>
      )}
    </div>
  );
}
