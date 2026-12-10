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

import GlobalTrialAdmin from '../../pages/GlobalConsole/GlobalTrialAdmin';
import React, { useEffect, useState } from 'react';
import { Card, Spin } from '@douyinfe/semi-ui';
import SettingsGeneral from '../../pages/Setting/Operation/SettingsGeneral';
import SettingsHeaderNavModules from '../../pages/Setting/Operation/SettingsHeaderNavModules';
import SettingsSidebarModulesAdmin from '../../pages/Setting/Operation/SettingsSidebarModulesAdmin';
import SettingsSensitiveWords from '../../pages/Setting/Operation/SettingsSensitiveWords';
import SettingsLog from '../../pages/Setting/Operation/SettingsLog';
import SettingsMonitoring from '../../pages/Setting/Operation/SettingsMonitoring';
import SettingsCreditLimit from '../../pages/Setting/Operation/SettingsCreditLimit';
import SettingsCheckin from '../../pages/Setting/Operation/SettingsCheckin';
import SettingsPromotion from '../../pages/Setting/Operation/SettingsPromotion';
import SettingsSupplyPack from '../../pages/Setting/Operation/SettingsSupplyPack';
import SettingsTopupBonus from '../../pages/Setting/Operation/SettingsTopupBonus';
import SettingsSubscriptionBonus from '../../pages/Setting/Operation/SettingsSubscriptionBonus';
import { API, showError, toBoolean } from '../../helpers';

const OperationSetting = () => {
  let [inputs, setInputs] = useState({
    /* 额度相关 */
    QuotaForNewUser: 0,
    PreConsumedQuota: 0,
    QuotaForInviter: 0,
    QuotaForInvitee: 0,
    QuotaForInviterRate: 0,
    QuotaForInviterRateGlobal: 0.1,
    QuotaForInviterRateEnterprise: 0.1,
    'quota_setting.enable_free_model_pre_consume': true,
    'quota_setting.artifact_storage_limit_bytes': 100000000,
    'quota_setting.enable_subscription_wallet_fallback': false,

    /* 通用设置 */
    TopUpLink: '',
    'general_setting.docs_link': '',
    QuotaPerUnit: 0,
    USDExchangeRate: 0,
    RetryTimes: 0,
    'general_setting.quota_display_type': 'USD',
    DisplayTokenStatEnabled: false,
    DefaultCollapseSidebar: false,
    DemoSiteEnabled: false,
    SelfUseModeEnabled: false,

    /* 顶栏模块管理 */
    HeaderNavModules: '',

    /* 左侧边栏模块管理（管理员） */
    SidebarModulesAdmin: '',

    /* 敏感词设置 */
    CheckSensitiveEnabled: false,
    CheckSensitiveOnPromptEnabled: false,
    SensitiveWords: '',
    SensitiveWordsByRole: '',
    SensitiveSystemPromptEnabled: false,
    SensitiveSystemPromptOverrideEnabled: true,
    SensitiveSystemPromptGroups: '',
    SensitiveSystemPrompt: '',

    /* 日志设置 */
    LogConsumeEnabled: false,
    ErrorLogEnabled: false,

    /* 监控设置 */
    ChannelDisableThreshold: 0,
    QuotaRemindThreshold: 0,
    AutomaticDisableChannelEnabled: false,
    AutomaticEnableChannelEnabled: false,
    AutomaticDisableKeywords: '',
    AutomaticDisableStatusCodes: '401',
    AutomaticRetryStatusCodes:
      '100-199,300-399,401-407,409-499,500-503,505-523,525-599',
    'monitor_setting.auto_test_channel_enabled': false,
    'monitor_setting.auto_test_channel_minutes': 10 /* 签到设置 */,
    'checkin_setting.enabled': false,
    'checkin_setting.min_quota': 1000,
    'checkin_setting.max_quota': 10000,

    /* 消费返利活动 */
    'promotion_setting.enabled': false,
    'promotion_setting.start_at': 0,
    'promotion_setting.end_at': 0,
    'promotion_setting.tiers': '',
    'promotion_setting.scan_interval': 300,
    'promotion_setting.batch_size': 500,

    /* 大额充值赠送 */
    'topup_bonus_setting.enabled': false,
    'topup_bonus_setting.tiers': '',

    /* 月卡新人优惠 */
    'subscription_new_user_discount_setting.enabled': true,
    'subscription_new_user_discount_setting.discount': 0.9,
    'subscription_new_user_discount_setting.window_days': 7,

    /* 补给包 */
    'supply_pack_setting.enabled': false,
    'supply_pack_setting.key': 'default',
    'supply_pack_setting.name': '端午补给包',
    'supply_pack_setting.badge': '限时',
    'supply_pack_setting.description': '',
    'supply_pack_setting.pay_amount': 25,
    'supply_pack_setting.grant_amount': 50,
    'supply_pack_setting.only_subscription': false,
    'supply_pack_setting.limit_period': 'once',
    'supply_pack_setting.start_at': 0,
    'supply_pack_setting.end_at': 0,
    'supply_pack_setting.pending_order_ttl_seconds': 1800,

    /* 新人福利包 */
    'new_user_pack_setting.enabled': false,
    'new_user_pack_setting.key': 'new-user-welcome',
    'new_user_pack_setting.name': '新人福利包',
    'new_user_pack_setting.badge': '新人专享',
    'new_user_pack_setting.description':
      '25 元购买 50 元额度，仅限新人首单一次',
    'new_user_pack_setting.pay_amount': 25,
    'new_user_pack_setting.grant_amount': 50,
    'new_user_pack_setting.only_subscription': false,
    'new_user_pack_setting.limit_period': 'once',
    'new_user_pack_setting.start_at': 0,
    'new_user_pack_setting.end_at': 0,
    'new_user_pack_setting.pending_order_ttl_seconds': 1800,

    /* 月卡赠送活动 */
    'subscription_bonus_setting.enabled': false,
    'subscription_bonus_setting.existing_active_grant_enabled': false,
    'subscription_bonus_setting.existing_active_campaign_key':
      '2026-06-membership-push',
    'subscription_bonus_setting.existing_active_bonus': 0,
    'subscription_bonus_setting.new_purchase_grant_enabled': false,
    'subscription_bonus_setting.new_purchase_plan_grants': '',

    /* 令牌设置 */
    'token_setting.max_user_tokens': 1000,
    'token_setting.external_api_disabled': false,
    'token_setting.manual_token_creation_disabled': false,
    'token_setting.external_api_max_concurrent_per_user': 0,
    'token_setting.external_api_image_ipm_per_user': 0,
    'token_setting.external_api_request_rpm_per_user': 0,
  });

  let [loading, setLoading] = useState(false);

  const getOptions = async () => {
    const res = await API.get('/api/option/');
    const { success, message, data } = res.data;
    if (success) {
      let newInputs = {};
      data.forEach((item) => {
        if (typeof inputs[item.key] === 'boolean') {
          newInputs[item.key] = toBoolean(item.value);
        } else {
          newInputs[item.key] = item.value;
        }
      });

      setInputs(newInputs);
    } else {
      showError(message);
    }
  };
  async function onRefresh() {
    try {
      setLoading(true);
      await getOptions();
      // showSuccess('刷新成功');
    } catch (error) {
      showError('刷新失败');
    } finally {
      setLoading(false);
    }
  }

  useEffect(() => {
    onRefresh();
  }, []);

  return (
    <>
      <Spin spinning={loading} size='large'>
        <Card style={{ marginTop: '10px' }}>
          <GlobalTrialAdmin />
        </Card>
        {/* 通用设置 */}
        <Card style={{ marginTop: '10px' }}>
          <SettingsGeneral options={inputs} refresh={onRefresh} />
        </Card>
        {/* 顶栏模块管理 */}
        <div style={{ marginTop: '10px' }}>
          <SettingsHeaderNavModules options={inputs} refresh={onRefresh} />
        </div>
        {/* 左侧边栏模块管理（管理员） */}
        <div style={{ marginTop: '10px' }}>
          <SettingsSidebarModulesAdmin options={inputs} refresh={onRefresh} />
        </div>
        {/* 屏蔽词过滤设置 */}
        <Card style={{ marginTop: '10px' }}>
          <SettingsSensitiveWords options={inputs} refresh={onRefresh} />
        </Card>
        {/* 日志设置 */}
        <Card style={{ marginTop: '10px' }}>
          <SettingsLog options={inputs} refresh={onRefresh} />
        </Card>
        {/* 监控设置 */}
        <Card style={{ marginTop: '10px' }}>
          <SettingsMonitoring options={inputs} refresh={onRefresh} />
        </Card>
        {/* 额度设置 */}
        <Card style={{ marginTop: '10px' }}>
          <SettingsCreditLimit options={inputs} refresh={onRefresh} />
        </Card>
        {/* 签到设置 */}
        <Card style={{ marginTop: '10px' }}>
          <SettingsCheckin options={inputs} refresh={onRefresh} />
        </Card>
        {/* 消费返利活动 */}
        <Card style={{ marginTop: '10px' }}>
          <SettingsPromotion options={inputs} refresh={onRefresh} />
        </Card>
        {/* 补给包 */}
        <Card style={{ marginTop: '10px' }}>
          <SettingsSupplyPack options={inputs} refresh={onRefresh} />
        </Card>
        {/* 大额充值赠送 */}
        <Card style={{ marginTop: '10px' }}>
          <SettingsTopupBonus options={inputs} refresh={onRefresh} />
        </Card>
        {/* 月卡赠送活动 */}
        <Card style={{ marginTop: '10px' }}>
          <SettingsSubscriptionBonus options={inputs} refresh={onRefresh} />
        </Card>
      </Spin>
    </>
  );
};

export default OperationSetting;
