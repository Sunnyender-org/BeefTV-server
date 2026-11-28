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

import React, { useEffect, useState } from 'react';
import { Button, Card, Space, Spin, Tag, Typography } from '@douyinfe/semi-ui';
import { IconChevronDown, IconChevronUp } from '@douyinfe/semi-icons';
import { useTranslation } from 'react-i18next';
import { API, showError, toBoolean } from '../../helpers';
import SettingsRiskControl from '../Setting/Operation/SettingsRiskControl';

const riskControlDefaults = {
  RiskControlEnabled: false,
  RiskControlMode: 'off',
  RiskControlOpenAISafetyIdentifierMode: 'off',
  RiskControlOpenAIModerationMode: 'off',
  RiskControlOpenAIModerationBaseURL: 'https://api.openai.com',
  RiskControlOpenAIModerationModel: 'omni-moderation-latest',
  RiskControlOpenAIModerationTimeoutMs: 2000,
  RiskControlOpenAIModerationUserCooldownSeconds: 3600,
  RiskControlAutoUserDisableMode: 'off',
  RiskControlFailOpen: true,
  RiskControlContactQQ: '1366283741',
};

export default function ChannelRiskControlPanel() {
  const { t } = useTranslation();
  const [expanded, setExpanded] = useState(false);
  const [loading, setLoading] = useState(false);
  const [options, setOptions] = useState(riskControlDefaults);

  const refresh = async () => {
    setLoading(true);
    try {
      const res = await API.get('/api/option/');
      const { success, message, data } = res.data;
      if (!success) {
        showError(message);
        return;
      }
      const nextOptions = { ...riskControlDefaults };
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
      showError('风控设置加载失败');
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    refresh();
  }, []);

  return (
    <Card style={{ marginBottom: 12 }}>
      <div
        style={{
          alignItems: 'center',
          display: 'flex',
          gap: 12,
          justifyContent: 'space-between',
        }}
      >
        <Space wrap>
          <Typography.Title heading={5} style={{ margin: 0 }}>
            {t('风控设置')}
          </Typography.Title>
          <Tag color={options.RiskControlEnabled ? 'green' : 'grey'}>
            {options.RiskControlEnabled ? '已启用' : '未启用'}
          </Tag>
          <Tag color='blue'>
            {t('OpenAI Moderation:')} {options.RiskControlOpenAIModerationMode}
          </Tag>
          <Tag
            color={
              options.RiskControlOpenAISafetyIdentifierMode === 'enforce'
                ? 'red'
                : options.RiskControlOpenAISafetyIdentifierMode === 'shadow'
                  ? 'blue'
                  : 'grey'
            }
          >
            {t('OpenAI 安全标识')}:{' '}
            {options.RiskControlOpenAISafetyIdentifierMode}
          </Tag>
          <Tag color='grey'>
            {t('检测间隔')}{' '}
            {options.RiskControlOpenAIModerationUserCooldownSeconds}s
          </Tag>
        </Space>
        <Button
          icon={expanded ? <IconChevronUp /> : <IconChevronDown />}
          onClick={() => setExpanded(!expanded)}
          type='tertiary'
        >
          {expanded ? '收起' : '展开'}
        </Button>
      </div>
      {expanded ? (
        <div style={{ marginTop: 12 }}>
          <Spin spinning={loading}>
            <SettingsRiskControl options={options} refresh={refresh} />
          </Spin>
        </div>
      ) : null}
    </Card>
  );
}
