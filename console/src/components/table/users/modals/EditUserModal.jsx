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

import React, { useContext, useEffect, useMemo, useState, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { API, showError, showSuccess, isRoot } from '../../../../helpers';
import { StatusContext } from '../../../../context/Status';
import { isDedicatedBeefTVMode } from '../../../../helpers/site-brand';
import {
  defaultWalletAdjustMarket,
  formatMarketQuota,
  getMarketMoneyConfig,
  marketAmountToQuota,
  quotaToMarketAmount,
  USER_MARKETS,
  visibleAffRateMarkets,
  visibleEditWalletMarkets,
  walletForMarket,
} from '../user-market';
import { useIsMobile } from '../../../../hooks/common/useIsMobile';
import {
  Button,
  Modal,
  SideSheet,
  Space,
  Spin,
  Typography,
  Card,
  Tag,
  Form,
  Avatar,
  Row,
  Col,
  InputNumber,
  Select,
  TextArea,
  RadioGroup,
  Radio,
  Switch,
} from '@douyinfe/semi-ui';
import {
  IconUser,
  IconSave,
  IconClose,
  IconLink,
  IconUserGroup,
  IconEdit,
  IconCoinMoneyStroked,
  IconAlertTriangle,
} from '@douyinfe/semi-icons';
import UserBindingManagementModal from './UserBindingManagementModal';
import UserBeefTVTeamModal from './UserBeefTVTeamModal';
import UserEmail from '../UserEmail';
import AffiliateManualCreditPanel from './AffiliateManualCreditPanel';

const { Text, Title } = Typography;

const WalletSummary = ({ market, user, onAdjust, t }) => {
  const wallet = walletForMarket(user, market);
  const isGlobal = market === USER_MARKETS.global;
  const keyCount = isGlobal
    ? Number(user?.global_key_count || 0)
    : market === USER_MARKETS.enterprise
      ? Number(user?.enterprise_key_count || 0)
      : Number(user?.domestic_key_count || 0);
  return (
    <div
      className='rounded-xl p-4 min-h-36'
      style={{
        background: 'var(--semi-color-fill-0)',
        border: '1px solid var(--semi-color-border)',
      }}
    >
      <div className='flex items-start justify-between gap-3'>
        <div>
          <div className='text-xs font-medium text-[var(--semi-color-text-2)]'>
            {isGlobal
              ? t('海外钱包')
              : market === USER_MARKETS.enterprise
                ? t('BeefTV 钱包')
                : t('国内钱包')}{' '}
            · {getMarketMoneyConfig(market).currency}
          </div>
          <div className='text-2xl font-semibold tabular-nums mt-1 text-[var(--semi-color-text-0)]'>
            {formatMarketQuota(wallet.quota, market)}
          </div>
        </div>
        <Tag
          color={
            isGlobal
              ? 'blue'
              : market === USER_MARKETS.enterprise
                ? 'violet'
                : 'amber'
          }
          shape='circle'
        >
          {market === USER_MARKETS.enterprise
            ? 'BeefTV'
            : isGlobal
              ? t('海外')
              : t('国内')}
        </Tag>
      </div>
      <div className='grid grid-cols-3 gap-2 mt-4 text-xs'>
        <div>
          <div className='text-[var(--semi-color-text-2)]'>{t('已用')}</div>
          <div className='font-medium tabular-nums mt-1'>
            {formatMarketQuota(wallet.used_quota, market)}
          </div>
        </div>
        <div>
          <div className='text-[var(--semi-color-text-2)]'>{t('请求')}</div>
          <div className='font-medium tabular-nums mt-1'>
            {Number(wallet.request_count || 0).toLocaleString()}
          </div>
        </div>
        <div>
          <div className='text-[var(--semi-color-text-2)]'>{t('API Key')}</div>
          <div className='font-medium tabular-nums mt-1'>{keyCount}</div>
        </div>
      </div>
      <Button
        className='mt-4'
        size='small'
        theme='outline'
        onClick={() => onAdjust(market)}
      >
        {t('调整此钱包')}
      </Button>
    </div>
  );
};

const EditUserModal = (props) => {
  const { t } = useTranslation();
  const [statusState] = useContext(StatusContext);
  const dedicatedBeefTV =
    props.dedicatedBeefTV ?? isDedicatedBeefTVMode(statusState?.status);
  const userId = props.editingUser.id;
  const [loading, setLoading] = useState(true);
  const [adjustModalOpen, setAdjustModalOpen] = useState(false);
  const [adjustQuotaLocal, setAdjustQuotaLocal] = useState('');
  const [adjustAmountLocal, setAdjustAmountLocal] = useState('');
  const [adjustMode, setAdjustMode] = useState('add');
  const [adjustMarket, setAdjustMarket] = useState(() =>
    defaultWalletAdjustMarket(dedicatedBeefTV),
  );
  const [adjustReason, setAdjustReason] = useState('');
  const [adjustLoading, setAdjustLoading] = useState(false);
  const isMobile = useIsMobile();
  const [groupOptions, setGroupOptions] = useState([]);
  const [bindingModalVisible, setBindingModalVisible] = useState(false);
  const [beeftvTeamModalVisible, setBeeftvTeamModalVisible] = useState(false);
  const formApiRef = useRef(null);
  const [showAdjustQuotaRaw, setShowAdjustQuotaRaw] = useState(false);
  const [inputs, setInputs] = useState(null);
  // 邀请返佣比例覆盖：null = 使用全局；数字 = 0~100 之间的百分比（UI 层）
  const [affRateLocal, setAffRateLocal] = useState(null);
  const [affRateGlobalLocal, setAffRateGlobalLocal] = useState(null);
  const [affRateEnterpriseLocal, setAffRateEnterpriseLocal] = useState(null);
  const [affRateLoading, setAffRateLoading] = useState(false);
  const [affRateSavingMarket, setAffRateSavingMarket] = useState('');
  const [inviterIdLocal, setInviterIdLocal] = useState(0);
  const [inviterLoading, setInviterLoading] = useState(false);
  const [riskWhitelistLocal, setRiskWhitelistLocal] = useState(false);
  const [riskWhitelistLoading, setRiskWhitelistLoading] = useState(false);
  const [paymentRiskExemptLocal, setPaymentRiskExemptLocal] = useState(false);
  const [paymentRiskResetAtLocal, setPaymentRiskResetAtLocal] = useState(0);
  const [paymentRiskPausedLocal, setPaymentRiskPausedLocal] = useState(false);
  const [paymentRiskPayersLocal, setPaymentRiskPayersLocal] = useState(0);
  const [paymentRiskLoading, setPaymentRiskLoading] = useState(false);
  const [relayMaxConcurrentLocal, setRelayMaxConcurrentLocal] = useState(null);
  const [defaultRelayMaxConcurrent, setDefaultRelayMaxConcurrent] =
    useState(50);
  const [concurrencyLoading, setConcurrencyLoading] = useState(false);
  const [externalApiMaxConcurrentLocal, setExternalApiMaxConcurrentLocal] =
    useState(null);
  const [
    defaultExternalApiMaxConcurrent,
    setDefaultExternalApiMaxConcurrent,
  ] = useState(0);
  const [externalApiConcurrencyLoading, setExternalApiConcurrencyLoading] =
    useState(false);
  const [externalApiIpmLocal, setExternalApiIpmLocal] = useState(null);
  const [externalApiRpmLocal, setExternalApiRpmLocal] = useState(null);
  const [defaultExternalApiIpm, setDefaultExternalApiIpm] = useState(0);
  const [defaultExternalApiRpm, setDefaultExternalApiRpm] = useState(0);
  const [externalApiRateLoading, setExternalApiRateLoading] = useState(false);
  const [externalApiModelLimitsLocal, setExternalApiModelLimitsLocal] =
    useState({});
  const [externalApiModelOptions, setExternalApiModelOptions] = useState([]);
  const externalApiModelOptionsKey = useMemo(
    () => externalApiModelOptions.map((o) => o.value).join('\n'),
    [externalApiModelOptions],
  );
  const [modelLimitDraftName, setModelLimitDraftName] = useState('');
  const [modelLimitDraftConc, setModelLimitDraftConc] = useState(null);
  const [modelLimitDraftRpm, setModelLimitDraftRpm] = useState(null);
  const [externalApiModelLimitLoading, setExternalApiModelLimitLoading] =
    useState(false);

  const isEdit = Boolean(userId);

  const getInitValues = () => ({
    username: '',
    display_name: '',
    password: '',
    github_id: '',
    google_id: '',
    oidc_id: '',
    discord_id: '',
    wechat_id: '',
    telegram_id: '',
    linux_do_id: '',
    email: '',
    quota: 0,
    quota_amount: 0,
    group: 'default',
    role: 1,
    remark: '',
  });

  const fetchGroups = async () => {
    try {
      let res = await API.get(`/api/group/`);
      setGroupOptions(res.data.data.map((g) => ({ label: g, value: g })));
    } catch (e) {
      showError(e.message);
    }
  };

  const fetchExternalApiModelOptions = async () => {
    try {
      const res = await API.get('/api/channel/models_enabled');
      const list = res?.data?.data;
      if (Array.isArray(list)) {
        const sorted = [
          ...new Set(
            list
              .map((m) => String(m || '').trim().toLowerCase())
              .filter(Boolean),
          ),
        ].sort();
        setExternalApiModelOptions(sorted.map((m) => ({ value: m, label: m })));
      }
    } catch {
      // Non-fatal: admins can still type a custom model ID manually.
    }
  };

  const handleCancel = () => props.handleClose();

  const loadUser = async () => {
    setLoading(true);
    const url = userId ? `/api/user/${userId}` : `/api/user/self`;
    const res = await API.get(url);
    const { success, message, data } = res.data;
    if (success) {
      data.password = '';
      data.quota_amount = Number(
        quotaToMarketAmount(
          data.quota || 0,
          defaultWalletAdjustMarket(dedicatedBeefTV),
        ).toFixed(6),
      );
      setInputs({ ...getInitValues(), ...data });
      // 初始化返佣覆盖值（后端存 0~1，UI 层显示为百分比）
      const override = data.aff_rate_override;
      const overrides = data.aff_rate_overrides || {};
      const toPercent = (value) =>
        typeof value === 'number' ? Number((value * 100).toFixed(4)) : null;
      setAffRateLocal(toPercent(override ?? overrides.domestic));
      setAffRateGlobalLocal(toPercent(overrides.global));
      setAffRateEnterpriseLocal(toPercent(overrides.enterprise));
      setInviterIdLocal(Number(data.inviter_id || 0));
      setRiskWhitelistLocal(Boolean(data.risk_control_whitelisted));
      setPaymentRiskExemptLocal(Boolean(data.payment_risk_exempt));
      setPaymentRiskResetAtLocal(Number(data.payment_risk_reset_at || 0));
      setPaymentRiskPausedLocal(Boolean(data.payment_risk_paused));
      setPaymentRiskPayersLocal(Number(data.payment_risk_payers_30d || 0));
      const customConcurrency = Number(data.relay_max_concurrent || 0);
      setRelayMaxConcurrentLocal(customConcurrency > 0 ? customConcurrency : null);
      setDefaultRelayMaxConcurrent(
        data.default_relay_max_concurrent === undefined ||
          data.default_relay_max_concurrent === null
          ? 50
          : Number(data.default_relay_max_concurrent),
      );
      const customExternalConcurrency = Number(
        data.external_api_max_concurrent || 0,
      );
      setExternalApiMaxConcurrentLocal(
        customExternalConcurrency > 0 ? customExternalConcurrency : null,
      );
      setDefaultExternalApiMaxConcurrent(
        data.default_external_api_max_concurrent === undefined ||
          data.default_external_api_max_concurrent === null
          ? 0
          : Number(data.default_external_api_max_concurrent),
      );
      const customIpm = Number(data.external_api_image_ipm || 0);
      const customRpm = Number(data.external_api_request_rpm || 0);
      setExternalApiIpmLocal(customIpm > 0 ? customIpm : null);
      setExternalApiRpmLocal(customRpm > 0 ? customRpm : null);
      setDefaultExternalApiIpm(Number(data.default_external_api_image_ipm || 0));
      setDefaultExternalApiRpm(
        Number(data.default_external_api_request_rpm || 0),
      );
      setExternalApiModelLimitsLocal(
        data.external_api_model_limits &&
          typeof data.external_api_model_limits === 'object'
          ? data.external_api_model_limits
          : {},
      );
      setModelLimitDraftName('');
      setModelLimitDraftConc(null);
      setModelLimitDraftRpm(null);
    } else {
      showError(message);
    }
    setLoading(false);
  };

  // 单独保存返佣比例覆盖；走 dedicated admin endpoint，不进 main submit。
  const saveAffRate = async (
    market = defaultWalletAdjustMarket(dedicatedBeefTV),
  ) => {
    if (!userId) return;
    const localValue =
      market === USER_MARKETS.global
        ? affRateGlobalLocal
        : market === USER_MARKETS.enterprise
          ? affRateEnterpriseLocal
          : affRateLocal;
    setAffRateLoading(true);
    setAffRateSavingMarket(market);
    try {
      const ratePayload =
        localValue === null || localValue === undefined || localValue === ''
          ? null
          : Number(localValue) / 100;
      const res = await API.put(`/api/user/${userId}/aff_rate`, {
        rate: ratePayload,
        market,
      });
      const { success, message } = res.data;
      if (success) {
        showSuccess(
          ratePayload === null
            ? dedicatedBeefTV
              ? t('已清除返佣覆盖（恢复使用全站默认比例）')
              : t('已清除返佣覆盖（恢复使用该站默认比例）')
            : t('返佣比例已保存'),
        );
        props.refresh && props.refresh();
      } else {
        showError(message);
      }
    } catch (e) {
      showError(e.response?.data?.message || e.message);
    } finally {
      setAffRateLoading(false);
      setAffRateSavingMarket('');
    }
  };

  const saveInviter = async () => {
    if (!userId) return;
    const inviterId = Number(inviterIdLocal || 0);
    if (!Number.isInteger(inviterId) || inviterId < 0) {
      showError(t('请输入有效的邀请人用户 ID'));
      return;
    }
    setInviterLoading(true);
    try {
      const res = await API.put(`/api/user/${userId}/inviter`, {
        inviter_id: inviterId,
      });
      const { success, message } = res.data;
      if (success) {
        showSuccess(t('邀请人已保存'));
        setInputs((prev) => (prev ? { ...prev, inviter_id: inviterId } : prev));
        props.refresh && props.refresh();
      } else {
        showError(message);
      }
    } catch (e) {
      showError(e.response?.data?.message || e.message);
    } finally {
      setInviterLoading(false);
    }
  };

  const anyConcurrencySaving =
    concurrencyLoading ||
    externalApiConcurrencyLoading ||
    externalApiRateLoading ||
    externalApiModelLimitLoading;

  const saveExternalApiModelLimitPatch = async (
    modelName,
    maxConc,
    reqRpm,
    clearDraft = false,
  ) => {
    if (!userId || anyConcurrencySaving) return;
    const normModel = String(modelName || '').trim().toLowerCase();
    if (!normModel) {
      showError(t('请选择或输入模型 ID'));
      return;
    }
    const cleanConc =
      maxConc === '' || maxConc === null || maxConc === undefined
        ? 0
        : Math.trunc(Number(maxConc));
    const cleanRpm =
      reqRpm === '' || reqRpm === null || reqRpm === undefined
        ? 0
        : Math.trunc(Number(reqRpm));
    if (
      !Number.isInteger(cleanConc) ||
      cleanConc < 0 ||
      cleanConc > 10000 ||
      !Number.isInteger(cleanRpm) ||
      cleanRpm < 0 ||
      cleanRpm > 100000
    ) {
      showError(t('并发须在 0–10000 之间，RPM 须在 0–100000 之间'));
      return;
    }
    setExternalApiModelLimitLoading(true);
    try {
      const res = await API.put(`/api/user/${userId}/concurrency`, {
        external_api_model_limit_patch: {
          model: normModel,
          max_concurrent: cleanConc,
          request_rpm: cleanRpm,
        },
      });
      const { success, message, data } = res.data;
      if (success) {
        const nextMap =
          data?.external_api_model_limits &&
          typeof data.external_api_model_limits === 'object'
            ? data.external_api_model_limits
            : {};
        setExternalApiModelLimitsLocal(nextMap);
        setInputs((prev) =>
          prev
            ? { ...prev, external_api_model_limits: nextMap }
            : prev,
        );
        if (clearDraft) {
          setModelLimitDraftName('');
          setModelLimitDraftConc(null);
          setModelLimitDraftRpm(null);
        }
        showSuccess(
          cleanConc === 0 && cleanRpm === 0
            ? t('已撤销 {{m}} 的单独覆盖', { m: normModel })
            : t('已保存 {{m}} 的单独覆盖', { m: normModel }),
        );
        props.refresh && props.refresh();
      } else {
        showError(message);
      }
    } catch (e) {
      showError(e.response?.data?.message || e.message);
    } finally {
      setExternalApiModelLimitLoading(false);
    }
  };

  const saveUserConcurrency = async (overrideValue = relayMaxConcurrentLocal) => {
    if (!userId || anyConcurrencySaving) return;
    const normalized =
      overrideValue === '' || overrideValue === null || overrideValue === undefined
        ? 0
        : Math.trunc(Number(overrideValue));
    if (!Number.isInteger(normalized) || normalized < 0 || normalized > 10000) {
      showError(t('请输入 0–10000 之间的整数并发上限'));
      return;
    }
    setConcurrencyLoading(true);
    try {
      const res = await API.put(`/api/user/${userId}/concurrency`, {
        max_concurrent: normalized,
      });
      const { success, message, data } = res.data;
      if (success) {
        const savedLimit = Number(data?.relay_max_concurrent ?? normalized);
        const nextDefault =
          data?.default_relay_max_concurrent === undefined
            ? defaultRelayMaxConcurrent
            : Number(data.default_relay_max_concurrent);
        setRelayMaxConcurrentLocal(savedLimit > 0 ? savedLimit : null);
        setDefaultRelayMaxConcurrent(nextDefault);
        setInputs((prev) =>
          prev
            ? {
                ...prev,
                relay_max_concurrent: savedLimit,
                default_relay_max_concurrent: nextDefault,
              }
            : prev,
        );
        showSuccess(
          savedLimit > 0
            ? t('用户并发上限已保存')
            : t('已恢复跟随全站默认并发'),
        );
        props.refresh && props.refresh();
      } else {
        showError(message);
      }
    } catch (e) {
      showError(e.response?.data?.message || e.message);
    } finally {
      setConcurrencyLoading(false);
    }
  };

  // 保存该用户外部 API Key 的生图 IPM / 总请求 RPM 覆盖；0 或留空表示跟随全站默认。
  const saveExternalApiRates = async (
    ipmValue = externalApiIpmLocal,
    rpmValue = externalApiRpmLocal,
  ) => {
    if (!userId || anyConcurrencySaving) return;
    const normalize = (value) =>
      value === '' || value === null || value === undefined
        ? 0
        : Math.trunc(Number(value));
    const ipm = normalize(ipmValue);
    const rpm = normalize(rpmValue);
    const invalid = (n) => !Number.isInteger(n) || n < 0 || n > 100000;
    if (invalid(ipm) || invalid(rpm)) {
      showError(t('请输入 0–100000 之间的整数'));
      return;
    }
    setExternalApiRateLoading(true);
    try {
      const res = await API.put(`/api/user/${userId}/concurrency`, {
        external_api_image_ipm: ipm,
        external_api_request_rpm: rpm,
      });
      const { success, message, data } = res.data;
      if (success) {
        const savedIpm = Number(data?.external_api_image_ipm ?? ipm);
        const savedRpm = Number(data?.external_api_request_rpm ?? rpm);
        const nextDefaultIpm = Number(
          data?.default_external_api_image_ipm ?? defaultExternalApiIpm,
        );
        const nextDefaultRpm = Number(
          data?.default_external_api_request_rpm ?? defaultExternalApiRpm,
        );
        setExternalApiIpmLocal(savedIpm > 0 ? savedIpm : null);
        setExternalApiRpmLocal(savedRpm > 0 ? savedRpm : null);
        setDefaultExternalApiIpm(nextDefaultIpm);
        setDefaultExternalApiRpm(nextDefaultRpm);
        setInputs((prev) =>
          prev
            ? {
                ...prev,
                external_api_image_ipm: savedIpm,
                external_api_request_rpm: savedRpm,
                default_external_api_image_ipm: nextDefaultIpm,
                default_external_api_request_rpm: nextDefaultRpm,
              }
            : prev,
        );
        showSuccess(
          savedIpm > 0 || savedRpm > 0
            ? t('外部 API 频率上限已保存')
            : t('已恢复跟随全站默认频率上限'),
        );
        props.refresh && props.refresh();
      } else {
        showError(message);
      }
    } catch (e) {
      showError(e.response?.data?.message || e.message);
    } finally {
      setExternalApiRateLoading(false);
    }
  };

  const saveExternalApiConcurrency = async (
    overrideValue = externalApiMaxConcurrentLocal,
  ) => {
    if (!userId || anyConcurrencySaving) return;
    const normalized =
      overrideValue === '' || overrideValue === null || overrideValue === undefined
        ? 0
        : Math.trunc(Number(overrideValue));
    if (!Number.isInteger(normalized) || normalized < 0 || normalized > 10000) {
      showError(t('请输入 0–10000 之间的整数并发上限'));
      return;
    }
    setExternalApiConcurrencyLoading(true);
    try {
      const res = await API.put(`/api/user/${userId}/concurrency`, {
        external_api_max_concurrent: normalized,
      });
      const { success, message, data } = res.data;
      if (success) {
        const savedLimit = Number(
          data?.external_api_max_concurrent ?? normalized,
        );
        const nextDefault =
          data?.default_external_api_max_concurrent === undefined
            ? defaultExternalApiMaxConcurrent
            : Number(data.default_external_api_max_concurrent);
        setExternalApiMaxConcurrentLocal(savedLimit > 0 ? savedLimit : null);
        setDefaultExternalApiMaxConcurrent(nextDefault);
        setInputs((prev) =>
          prev
            ? {
                ...prev,
                external_api_max_concurrent: savedLimit,
                default_external_api_max_concurrent: nextDefault,
              }
            : prev,
        );
        showSuccess(
          savedLimit > 0
            ? t('外部 API Key 并发上限已保存')
            : t('已恢复跟随全站默认外部 API 并发'),
        );
        props.refresh && props.refresh();
      } else {
        showError(message);
      }
    } catch (e) {
      showError(e.response?.data?.message || e.message);
    } finally {
      setExternalApiConcurrencyLoading(false);
    }
  };

  const saveRiskWhitelist = async (checked) => {
    if (!userId) return;
    setRiskWhitelistLoading(true);
    try {
      const res = await API.put(`/api/user/${userId}/risk_control_whitelist`, {
        whitelisted: checked,
      });
      const { success, message, data } = res.data;
      if (success) {
        const nextWhitelisted =
          data?.risk_control_whitelisted ?? Boolean(checked);
        setRiskWhitelistLocal(nextWhitelisted);
        setInputs((prev) =>
          prev
            ? {
                ...prev,
                risk_control_whitelisted: nextWhitelisted,
              }
            : prev,
        );
        showSuccess(
          nextWhitelisted ? t('已加入风控白名单') : t('已移出风控白名单'),
        );
        props.refresh && props.refresh();
      } else {
        showError(message);
      }
    } catch (e) {
      showError(e.response?.data?.message || e.message);
    } finally {
      setRiskWhitelistLoading(false);
    }
  };

  const savePaymentRiskExempt = async (checked) => {
    if (!userId) return;
    setPaymentRiskLoading(true);
    try {
      const res = await API.put(`/api/user/${userId}/payment_risk`, {
        payment_risk_exempt: Boolean(checked),
      });
      const { success, message, data } = res.data;
      if (success) {
        const nextExempt = Boolean(data?.payment_risk_exempt ?? checked);
        setPaymentRiskExemptLocal(nextExempt);
        setPaymentRiskPausedLocal(Boolean(data?.payment_risk_paused));
        setPaymentRiskPayersLocal(Number(data?.payment_risk_payers_30d || 0));
        setInputs((prev) =>
          prev
            ? {
                ...prev,
                payment_risk_exempt: nextExempt,
                payment_risk_paused: Boolean(data?.payment_risk_paused),
                payment_risk_payers_30d: Number(
                  data?.payment_risk_payers_30d || 0,
                ),
              }
            : prev,
        );
        showSuccess(
          nextExempt ? t('已加入支付风控白名单') : t('已移出支付风控白名单'),
        );
        props.refresh && props.refresh();
      } else {
        showError(message);
      }
    } catch (e) {
      showError(e.response?.data?.message || e.message);
    } finally {
      setPaymentRiskLoading(false);
    }
  };

  const resetPaymentRisk = async () => {
    if (!userId) return;
    setPaymentRiskLoading(true);
    try {
      const res = await API.put(`/api/user/${userId}/payment_risk`, {
        reset_payment_risk: true,
        re_enable_user: true,
      });
      const { success, message, data } = res.data;
      if (success) {
        const nextResetAt = Number(data?.payment_risk_reset_at || 0);
        setPaymentRiskResetAtLocal(nextResetAt);
        setPaymentRiskPausedLocal(Boolean(data?.payment_risk_paused));
        setPaymentRiskPayersLocal(Number(data?.payment_risk_payers_30d || 0));
        setInputs((prev) =>
          prev
            ? {
                ...prev,
                status: data?.status ?? prev.status,
                payment_risk_reset_at: nextResetAt,
                payment_risk_paused: Boolean(data?.payment_risk_paused),
                payment_risk_payers_30d: Number(
                  data?.payment_risk_payers_30d || 0,
                ),
              }
            : prev,
        );
        showSuccess(
          data?.re_enabled
            ? t('已解除支付风控并重新启用账号')
            : t('已解除支付风控拦截'),
        );
        props.refresh && props.refresh();
      } else {
        showError(message);
      }
    } catch (e) {
      showError(e.response?.data?.message || e.message);
    } finally {
      setPaymentRiskLoading(false);
    }
  };

  useEffect(() => {
    if (inputs && formApiRef.current) {
      formApiRef.current.setValues(inputs);
    }
  }, [inputs]);

  useEffect(() => {
    loadUser();
    if (userId) {
      fetchGroups();
    }
    setBindingModalVisible(false);
    setBeeftvTeamModalVisible(false);
  }, [props.editingUser.id]);

  useEffect(() => {
    if (props.visible && userId) {
      fetchExternalApiModelOptions();
    }
  }, [props.visible, userId]);

  useEffect(() => {
    if (!props.visible) {
      setBeeftvTeamModalVisible(false);
    }
  }, [props.visible]);

  const openBindingModal = () => {
    setBindingModalVisible(true);
  };

  const closeBindingModal = () => {
    setBindingModalVisible(false);
  };

  useEffect(() => {
    if (dedicatedBeefTV) {
      setAdjustMarket(USER_MARKETS.enterprise);
    }
  }, [dedicatedBeefTV]);

  const openWalletAdjustment = (market) => {
    setAdjustMarket(dedicatedBeefTV ? USER_MARKETS.enterprise : market);
    setAdjustMode('add');
    setAdjustQuotaLocal('');
    setAdjustAmountLocal('');
    setAdjustReason('');
    setAdjustModalOpen(true);
  };

  /* ----------------------- submit ----------------------- */
  const submit = async (values) => {
    setLoading(true);
    let payload = { ...values };
    delete payload.quota;
    delete payload.quota_amount;
    if (userId) {
      payload.id = parseInt(userId);
    }
    const url = userId ? `/api/user/` : `/api/user/self`;
    const res = await API.put(url, payload);
    const { success, message } = res.data;
    if (success) {
      showSuccess(t('用户信息更新成功！'));
      props.refresh();
      props.handleClose();
    } else {
      showError(message);
    }
    setLoading(false);
  };

  /* --------------------- atomic quota adjust -------------------- */
  const adjustQuota = async () => {
    const quotaVal = parseInt(adjustQuotaLocal) || 0;
    if (quotaVal <= 0 && adjustMode !== 'override') return;
    if (
      adjustMode === 'override' &&
      (adjustQuotaLocal === '' || adjustQuotaLocal == null)
    )
      return;
    if (!adjustReason.trim()) {
      showError(t('请填写调整原因'));
      return;
    }
    setAdjustLoading(true);
    try {
      const idempotencyKey =
        globalThis.crypto?.randomUUID?.() ||
        `wallet-${userId}-${adjustMarket}-${Date.now()}`;
      const res = await API.post(
        `/api/user/${userId}/wallets/${adjustMarket}/adjust`,
        {
          mode: adjustMode,
          value: adjustMode === 'override' ? quotaVal : Math.abs(quotaVal),
          reason: adjustReason.trim(),
          idempotency_key: idempotencyKey,
        },
      );
      const { success, message } = res.data;
      if (success) {
        showSuccess(t('调整额度成功'));
        setAdjustModalOpen(false);
        setAdjustQuotaLocal('');
        setAdjustAmountLocal('');
        setAdjustReason('');
        const userRes = await API.get(`/api/user/${userId}`);
        if (userRes.data.success) {
          const data = userRes.data.data;
          data.password = '';
          data.quota_amount = Number(
            quotaToMarketAmount(
              data.quota || 0,
              defaultWalletAdjustMarket(dedicatedBeefTV),
            ).toFixed(6),
          );
          setInputs({ ...getInitValues(), ...data });
        }
        props.refresh();
      } else {
        showError(message);
      }
    } catch (e) {
      showError(e.message);
    }
    setAdjustLoading(false);
  };

  const getPreviewText = () => {
    const current = walletForMarket(inputs, adjustMarket).quota || 0;
    const val = parseInt(adjustQuotaLocal) || 0;
    let result;
    switch (adjustMode) {
      case 'add':
        result = current + Math.abs(val);
        return `${t('当前余额')}：${formatMarketQuota(current, adjustMarket)}，+${formatMarketQuota(Math.abs(val), adjustMarket)} = ${formatMarketQuota(result, adjustMarket)}`;
      case 'subtract':
        result = current - Math.abs(val);
        return `${t('当前余额')}：${formatMarketQuota(current, adjustMarket)}，-${formatMarketQuota(Math.abs(val), adjustMarket)} = ${formatMarketQuota(result, adjustMarket)}`;
      case 'override':
        return `${t('当前余额')}：${formatMarketQuota(current, adjustMarket)} → ${formatMarketQuota(val, adjustMarket)}`;
      default:
        return '';
    }
  };

  /* --------------------------- UI --------------------------- */
  return (
    <>
      <SideSheet
        placement='right'
        title={
          <Space>
            <Tag color='blue' shape='circle'>
              {t(isEdit ? '编辑' : '新建')}
            </Tag>
            <Title heading={4} className='m-0'>
              {isEdit ? t('编辑用户') : t('创建用户')}
            </Title>
          </Space>
        }
        bodyStyle={{ padding: 0 }}
        visible={props.visible}
        width={isMobile ? '100%' : 600}
        footer={
          <div
            className='flex justify-end'
            style={{ background: 'var(--semi-color-bg-1)' }}
          >
            <Space>
              <Button
                theme='solid'
                onClick={() => formApiRef.current?.submitForm()}
                icon={<IconSave />}
                loading={loading}
              >
                {t('提交')}
              </Button>
              <Button
                theme='light'
                type='primary'
                onClick={handleCancel}
                icon={<IconClose />}
              >
                {t('取消')}
              </Button>
            </Space>
          </div>
        }
        closeIcon={null}
        onCancel={handleCancel}
      >
        <Spin spinning={loading}>
          <Form
            initValues={getInitValues()}
            getFormApi={(api) => (formApiRef.current = api)}
            onSubmit={submit}
          >
            {({ values }) => (
              <div className='p-2 space-y-3'>
                {/* 基本信息 */}
                <Card className='!rounded-2xl shadow-sm border-0'>
                  <div className='flex items-center mb-2'>
                    <Avatar
                      size='small'
                      color='blue'
                      className='mr-2 shadow-md'
                    >
                      <IconUser size={16} />
                    </Avatar>
                    <div>
                      <Text className='text-lg font-medium'>
                        {t('基本信息')}
                      </Text>
                      <div className='text-xs text-gray-600'>
                        {t('用户的基本账户信息')}
                      </div>
                    </div>
                  </div>

                  <div className='py-3'>
                    <div className='mb-1 text-sm font-medium'>{t('邮箱')}</div>
                    <UserEmail email={inputs?.email} t={t} />
                  </div>

                  <Row gutter={12}>
                    <Col span={24}>
                      <Form.Input
                        field='username'
                        label={t('用户名')}
                        placeholder={t('请输入新的用户名')}
                        rules={[{ required: true, message: t('请输入用户名') }]}
                        showClear
                      />
                    </Col>

                    <Col span={24}>
                      <Form.Input
                        field='password'
                        label={t('密码')}
                        placeholder={t('请输入新的密码，最短 8 位')}
                        mode='password'
                        showClear
                      />
                    </Col>

                    <Col span={24}>
                      <Form.Input
                        field='display_name'
                        label={t('显示名称')}
                        placeholder={t('请输入新的显示名称')}
                        showClear
                      />
                    </Col>

                    <Col span={24}>
                      <Form.Input
                        field='remark'
                        label={t('备注')}
                        placeholder={t('请输入备注（仅管理员可见）')}
                        showClear
                      />
                    </Col>
                  </Row>
                </Card>

                {userId && (
                  <Card className='!rounded-2xl shadow-sm border-0'>
                    <div className='flex items-center justify-between gap-3 mb-3'>
                      <div className='flex items-center min-w-0'>
                        <Avatar
                          size='small'
                          color='amber'
                          className='mr-2 shadow-md'
                        >
                          <IconCoinMoneyStroked size={16} />
                        </Avatar>
                        <div className='min-w-0'>
                          <Text className='text-lg font-medium'>
                            {t('资金账户')}
                          </Text>
                          <div className='text-xs text-[var(--semi-color-text-2)]'>
                            {dedicatedBeefTV
                              ? t('调整余额时请填写原因，系统会自动记录操作日志')
                              : t('各站钱包隔离，调整时必须明确市场和原因')}
                          </div>
                        </div>
                      </div>
                      <Space spacing='tight' wrap>
                        {!dedicatedBeefTV && (
                          <>
                            <Tag color='amber' shape='circle'>
                              {t('国内')} ·{' '}
                              {getMarketMoneyConfig(USER_MARKETS.domestic).currency}
                            </Tag>
                            <Tag color='blue' shape='circle'>
                              {t('海外')} ·{' '}
                              {getMarketMoneyConfig(USER_MARKETS.global).currency}
                            </Tag>
                          </>
                        )}
                        <Tag color='violet' shape='circle'>
                          {'BeefTV'} ·{' '}
                          {
                            getMarketMoneyConfig(USER_MARKETS.enterprise)
                              .currency
                          }
                        </Tag>
                      </Space>
                    </div>
                    <div
                      className={`grid grid-cols-1 gap-3 ${
                        dedicatedBeefTV ? '' : 'xl:grid-cols-3'
                      }`}
                    >
                      {visibleEditWalletMarkets(dedicatedBeefTV).map(
                        (walletMarket) => (
                          <WalletSummary
                            key={walletMarket}
                            market={walletMarket}
                            user={inputs}
                            onAdjust={openWalletAdjustment}
                            t={t}
                          />
                        ),
                      )}
                    </div>
                    <div className='mt-3 flex flex-wrap items-center justify-between gap-2 pt-3 border-t border-[var(--semi-color-border)]'>
                      <Text type='secondary' size='small'>
                        {t('BeefTV 团队归属（加入/移出团队、角色与消费上限）与会员权益')}
                      </Text>
                      <Button
                        size='small'
                        theme='outline'
                        icon={<IconUserGroup />}
                        onClick={() => setBeeftvTeamModalVisible(true)}
                      >
                        {t('管理团队归属与会员')}
                      </Button>
                    </div>
                  </Card>
                )}

                {/* 权限设置 */}
                {userId && (
                  <Card className='!rounded-2xl shadow-sm border-0'>
                    <div className='flex items-center mb-2'>
                      <Avatar
                        size='small'
                        color='green'
                        className='mr-2 shadow-md'
                      >
                        <IconUserGroup size={16} />
                      </Avatar>
                      <div>
                        <Text className='text-lg font-medium'>
                          {t('权限设置')}
                        </Text>
                        <div className='text-xs text-gray-600'>
                          {dedicatedBeefTV
                            ? t('账号角色与默认分组')
                            : t('共享身份的角色与默认分组')}
                        </div>
                      </div>
                    </div>

                    <Row gutter={12}>
                      <Col span={24}>
                        <Form.Select
                          field='group'
                          label={t('分组')}
                          placeholder={t('请选择分组')}
                          optionList={groupOptions}
                          allowAdditions
                          search
                          rules={[{ required: true, message: t('请选择分组') }]}
                        />
                      </Col>

                      <Col span={24}>
                        <Form.Select
                          field='role'
                          label={t('角色')}
                          placeholder={t('请选择角色')}
                          optionList={[
                            { label: t('普通用户'), value: 1 },
                            { label: t('高级用户'), value: 2 },
                            { label: t('管理员'), value: 10 },
                            { label: t('超级管理员'), value: 100 },
                          ]}
                          rules={[{ required: true, message: t('请选择角色') }]}
                        />
                      </Col>
                    </Row>
                  </Card>
                )}

                {/* 单用户并发配额（admin only；独立 endpoint，不走主 submit） */}
                {userId && (
                  <Card className='!rounded-2xl shadow-sm border-0'>
                    <div className='flex items-center justify-between gap-2 mb-3'>
                      <div className='flex items-center'>
                        <Avatar
                          size='small'
                          color='blue'
                          className='mr-2 shadow-md'
                        >
                          <IconEdit size={16} />
                        </Avatar>
                        <div>
                          <Text className='text-lg font-medium'>
                            {t('并发配额')}
                          </Text>
                          <div className='text-xs text-gray-600'>
                            {t('同步与异步生图共用此账号并发上限，保存后实时生效')}
                          </div>
                        </div>
                      </div>
                      <Tag
                        color={
                          Number(inputs?.relay_max_concurrent || 0) > 0
                            ? 'blue'
                            : 'grey'
                        }
                        shape='circle'
                      >
                        {Number(inputs?.relay_max_concurrent || 0) > 0
                          ? t('自定义 {{n}} 并发', {
                              n: Number(inputs.relay_max_concurrent),
                            })
                          : defaultRelayMaxConcurrent > 0
                            ? t('默认 {{n}} 并发', {
                                n: defaultRelayMaxConcurrent,
                              })
                            : t('默认不限')}
                      </Tag>
                    </div>
                    <Row gutter={[12, 12]} align='bottom'>
                      <Col span={14}>
                        <Form.Slot label={t('单用户最大并发')}>
                          <InputNumber
                            value={relayMaxConcurrentLocal}
                            onChange={(v) => {
                              if (v === '' || v === null || v === undefined) {
                                setRelayMaxConcurrentLocal(null);
                                return;
                              }
                              const parsed = Number(v);
                              if (!Number.isFinite(parsed)) {
                                return;
                              }
                              setRelayMaxConcurrentLocal(Math.trunc(parsed));
                            }}
                            placeholder={
                              defaultRelayMaxConcurrent > 0
                                ? t('留空或 0 使用全站默认（{{n}}）', {
                                    n: defaultRelayMaxConcurrent,
                                  })
                                : t('留空或 0 使用全站默认（不限）')
                            }
                            min={0}
                            max={10000}
                            step={10}
                            precision={0}
                            style={{ width: '100%' }}
                          />
                        </Form.Slot>
                      </Col>
                      <Col span={5}>
                        <Form.Slot label=' '>
                          <Button
                            theme='solid'
                            loading={concurrencyLoading}
                            disabled={
                              externalApiConcurrencyLoading ||
                              externalApiRateLoading
                            }
                            onClick={() => saveUserConcurrency()}
                            style={{ width: '100%' }}
                          >
                            {t('保存')}
                          </Button>
                        </Form.Slot>
                      </Col>
                      <Col span={5}>
                        <Form.Slot label=' '>
                          <Button
                            type='tertiary'
                            disabled={anyConcurrencySaving}
                            onClick={() => saveUserConcurrency(0)}
                            style={{ width: '100%' }}
                          >
                            {t('恢复默认')}
                          </Button>
                        </Form.Slot>
                      </Col>
                    </Row>

                    <div
                      className='mt-4 pt-4'
                      style={{
                        borderTop: '1px solid var(--semi-color-border)',
                      }}
                    >
                      <div className='flex items-center justify-between mb-2 gap-2 flex-wrap'>
                        <div>
                          <Text strong>{t('外部 API Key 并发上限')}</Text>
                          <div className='text-xs text-gray-600'>
                            {t(
                              '仅限制该用户的外部手动 API Key 写提交，不影响 BeefTV 客户端与网页体验',
                            )}
                          </div>
                        </div>
                        <Tag
                          color={
                            Number(inputs?.external_api_max_concurrent || 0) > 0
                              ? 'blue'
                              : 'grey'
                          }
                          shape='circle'
                        >
                          {Number(inputs?.external_api_max_concurrent || 0) > 0
                            ? t('自定义 {{n}} 并发', {
                                n: Number(inputs.external_api_max_concurrent),
                              })
                            : defaultExternalApiMaxConcurrent > 0
                              ? t('跟随全站默认 {{n}}', {
                                  n: defaultExternalApiMaxConcurrent,
                                })
                              : t('默认不限')}
                        </Tag>
                      </div>
                      <Row gutter={[12, 12]} align='bottom'>
                        <Col span={14}>
                          <Form.Slot label={t('单用户外部 API 并发')}>
                            <InputNumber
                              value={externalApiMaxConcurrentLocal}
                              onChange={(v) => {
                                if (v === '' || v === null || v === undefined) {
                                  setExternalApiMaxConcurrentLocal(null);
                                  return;
                                }
                                const parsed = Number(v);
                                if (!Number.isFinite(parsed)) {
                                  return;
                                }
                                setExternalApiMaxConcurrentLocal(
                                  Math.trunc(parsed),
                                );
                              }}
                              placeholder={
                                defaultExternalApiMaxConcurrent > 0
                                  ? t('留空或 0 使用全站默认（{{n}}）', {
                                      n: defaultExternalApiMaxConcurrent,
                                    })
                                  : t('留空或 0 使用全站默认（不限）')
                              }
                              min={0}
                              max={10000}
                              step={5}
                              precision={0}
                              style={{ width: '100%' }}
                            />
                          </Form.Slot>
                        </Col>
                        <Col span={5}>
                          <Form.Slot label=' '>
                            <Button
                              theme='solid'
                              loading={externalApiConcurrencyLoading}
                              disabled={
                                concurrencyLoading || externalApiRateLoading
                              }
                              onClick={() => saveExternalApiConcurrency()}
                              style={{ width: '100%' }}
                            >
                              {t('保存')}
                            </Button>
                          </Form.Slot>
                        </Col>
                        <Col span={5}>
                          <Form.Slot label=' '>
                            <Button
                              type='tertiary'
                              disabled={anyConcurrencySaving}
                              onClick={() => saveExternalApiConcurrency(0)}
                              style={{ width: '100%' }}
                            >
                              {t('恢复默认')}
                            </Button>
                          </Form.Slot>
                        </Col>
                      </Row>
                      {(() => {
                        const effectiveTotal =
                          Number(inputs?.relay_max_concurrent || 0) > 0
                            ? Number(inputs.relay_max_concurrent)
                            : defaultRelayMaxConcurrent;
                        const previewExt =
                          Number(externalApiMaxConcurrentLocal || 0) > 0
                            ? Number(externalApiMaxConcurrentLocal)
                            : Number(inputs?.external_api_max_concurrent || 0) > 0
                              ? Number(inputs.external_api_max_concurrent)
                              : defaultExternalApiMaxConcurrent;
                        if (
                          effectiveTotal > 0 &&
                          previewExt > 0 &&
                          previewExt > effectiveTotal
                        ) {
                          return (
                            <div
                              className='text-xs mt-2'
                              style={{ color: 'var(--semi-color-warning)' }}
                            >
                              {t(
                                '提示：当前账号总并发上限为 {{total}}，外部 API 实际并发不会超过总并发上限；如需更高并发请同步调高上方总并发。',
                                { total: effectiveTotal },
                              )}
                            </div>
                          );
                        }
                        return null;
                      })()}
                    </div>

                    <div
                      className='mt-4 pt-4'
                      style={{
                        borderTop: '1px solid var(--semi-color-border)',
                      }}
                    >
                      {(() => {
                        const savedIpm = Number(
                          inputs?.external_api_image_ipm || 0,
                        );
                        const savedRpm = Number(
                          inputs?.external_api_request_rpm || 0,
                        );
                        const draftIpm = Number(externalApiIpmLocal || 0);
                        const draftRpm = Number(externalApiRpmLocal || 0);
                        const ratesDirty =
                          draftIpm !== savedIpm || draftRpm !== savedRpm;
                        const hasCustomRates = draftIpm > 0 || draftRpm > 0;
                        return (
                          <>
                            <div className='flex items-center justify-between mb-2 gap-2 flex-wrap'>
                              <div>
                                <Text strong>{t('外部 API Key 频率上限')}</Text>
                                <div className='text-xs text-gray-600'>
                                  {t(
                                    '按每分钟生图张数（IPM）与总请求次数（RPM）限制该用户的外部手动 API Key，留空或 0 跟随全站默认（单独保存）',
                                  )}
                                </div>
                              </div>
                              <div className='flex items-center gap-1'>
                                {ratesDirty && (
                                  <Tag color='orange' shape='circle'>
                                    {t('未保存')}
                                  </Tag>
                                )}
                                <Tag
                                  color={hasCustomRates ? 'blue' : 'grey'}
                                  shape='circle'
                                >
                                  {hasCustomRates
                                    ? t('已自定义')
                                    : t('跟随全站默认')}
                                </Tag>
                              </div>
                            </div>
                            <Row gutter={[12, 12]} align='bottom'>
                              <Col span={12}>
                                <Form.Slot label={t('生图 IPM（张/分）')}>
                                  <InputNumber
                                    value={externalApiIpmLocal}
                                    onChange={(v) => {
                                      if (
                                        v === '' ||
                                        v === null ||
                                        v === undefined
                                      ) {
                                        setExternalApiIpmLocal(null);
                                        return;
                                      }
                                      const parsed = Number(v);
                                      if (!Number.isFinite(parsed)) return;
                                      setExternalApiIpmLocal(
                                        Math.trunc(parsed),
                                      );
                                    }}
                                    placeholder={
                                      defaultExternalApiIpm > 0
                                        ? t('默认 {{n}}（留空或 0 跟随）', {
                                            n: defaultExternalApiIpm,
                                          })
                                        : t('默认不限（留空或 0 跟随）')
                                    }
                                    min={0}
                                    max={100000}
                                    step={10}
                                    precision={0}
                                    style={{ width: '100%' }}
                                  />
                                </Form.Slot>
                              </Col>
                              <Col span={12}>
                                <Form.Slot label={t('总请求 RPM（次/分）')}>
                                  <InputNumber
                                    value={externalApiRpmLocal}
                                    onChange={(v) => {
                                      if (
                                        v === '' ||
                                        v === null ||
                                        v === undefined
                                      ) {
                                        setExternalApiRpmLocal(null);
                                        return;
                                      }
                                      const parsed = Number(v);
                                      if (!Number.isFinite(parsed)) return;
                                      setExternalApiRpmLocal(
                                        Math.trunc(parsed),
                                      );
                                    }}
                                    placeholder={
                                      defaultExternalApiRpm > 0
                                        ? t('默认 {{n}}（留空或 0 跟随）', {
                                            n: defaultExternalApiRpm,
                                          })
                                        : t('默认不限（留空或 0 跟随）')
                                    }
                                    min={0}
                                    max={100000}
                                    step={10}
                                    precision={0}
                                    style={{ width: '100%' }}
                                  />
                                </Form.Slot>
                              </Col>
                            </Row>
                            <div className='flex items-center gap-2 mt-3'>
                              <Button
                                theme='solid'
                                loading={externalApiRateLoading}
                                disabled={
                                  concurrencyLoading ||
                                  externalApiConcurrencyLoading
                                }
                                onClick={() => saveExternalApiRates()}
                              >
                                {t('保存频率上限')}
                              </Button>
                              <Button
                                type='tertiary'
                                disabled={anyConcurrencySaving}
                                onClick={() => saveExternalApiRates(0, 0)}
                              >
                                {t('恢复默认')}
                              </Button>
                            </div>
                          </>
                        );
                      })()}
                    </div>

                    <div
                      className='mt-4 pt-4'
                      style={{
                        borderTop: '1px solid var(--semi-color-border)',
                      }}
                    >
                      <div className='flex items-center justify-between mb-2 gap-2 flex-wrap'>
                        <div>
                          <Text strong>{t('按模型单独覆盖')}</Text>
                          <div className='text-xs text-gray-600'>
                            {t(
                              '优先级高于模型全站默认与上方通用外部限制；仅影响指定模型且单独计数，两项填 0 可撤销',
                            )}
                          </div>
                        </div>
                        <Tag
                          color={
                            Object.keys(externalApiModelLimitsLocal || {})
                              .length > 0
                              ? 'blue'
                              : 'grey'
                          }
                          shape='circle'
                        >
                          {Object.keys(externalApiModelLimitsLocal || {})
                            .length > 0
                            ? t('已配置 {{n}} 个模型', {
                                n: Object.keys(externalApiModelLimitsLocal)
                                  .length,
                              })
                            : t('暂无模型特例')}
                        </Tag>
                      </div>

                      {Object.keys(externalApiModelLimitsLocal || {}).length >
                        0 && (
                        <div className='flex flex-col gap-2 mb-3'>
                          {Object.entries(externalApiModelLimitsLocal)
                            .sort(([a], [b]) => a.localeCompare(b))
                            .map(([modelKey, entry]) => (
                              <div
                                key={modelKey}
                                className='flex items-center justify-between gap-2 flex-wrap px-3 py-2 rounded-lg'
                                style={{
                                  border: '1px solid var(--semi-color-border)',
                                  background: 'var(--semi-color-fill-0)',
                                }}
                              >
                                <div className='flex items-center gap-2 flex-wrap min-w-0'>
                                  <code className='text-xs'>{modelKey}</code>
                                  {Number(entry?.max_concurrent || 0) > 0 && (
                                    <Tag size='small' color='blue'>
                                      {t('并发 {{n}}', {
                                        n: Number(entry.max_concurrent),
                                      })}
                                    </Tag>
                                  )}
                                  {Number(entry?.request_rpm || 0) > 0 && (
                                    <Tag size='small' color='cyan'>
                                      {t('RPM {{n}}', {
                                        n: Number(entry.request_rpm),
                                      })}
                                    </Tag>
                                  )}
                                </div>
                                <Space spacing={6}>
                                  <Button
                                    size='small'
                                    disabled={anyConcurrencySaving}
                                    onClick={() => {
                                      setModelLimitDraftName(modelKey);
                                      setModelLimitDraftConc(
                                        Number(entry?.max_concurrent || 0) > 0
                                          ? Number(entry.max_concurrent)
                                          : null,
                                      );
                                      setModelLimitDraftRpm(
                                        Number(entry?.request_rpm || 0) > 0
                                          ? Number(entry.request_rpm)
                                          : null,
                                      );
                                    }}
                                  >
                                    {t('编辑')}
                                  </Button>
                                  <Button
                                    size='small'
                                    type='danger'
                                    theme='borderless'
                                    disabled={anyConcurrencySaving}
                                    onClick={() =>
                                      saveExternalApiModelLimitPatch(
                                        modelKey,
                                        0,
                                        0,
                                      )
                                    }
                                  >
                                    {t('删除')}
                                  </Button>
                                </Space>
                              </div>
                            ))}
                        </div>
                      )}

                      <Row gutter={[8, 8]} align='bottom'>
                        <Col span={10}>
                          <Form.Slot label={t('模型 ID')}>
                            <Select
                              key={`external-api-model-select:${externalApiModelOptionsKey}`}
                              filter
                              allowCreate
                              showClear
                              placeholder={t('选择或输入模型')}
                              optionList={externalApiModelOptions}
                              value={modelLimitDraftName || undefined}
                              onChange={(v) =>
                                setModelLimitDraftName(v || '')
                              }
                              style={{ width: '100%' }}
                            />
                          </Form.Slot>
                        </Col>
                        <Col span={5}>
                          <Form.Slot label={t('并发上限')}>
                            <InputNumber
                              value={modelLimitDraftConc}
                              min={0}
                              max={10000}
                              precision={0}
                              placeholder={t('0=默认')}
                              onChange={(v) => {
                                if (v === '' || v === null || v === undefined) {
                                  setModelLimitDraftConc(null);
                                  return;
                                }
                                const parsed = Number(v);
                                if (!Number.isFinite(parsed)) return;
                                setModelLimitDraftConc(Math.trunc(parsed));
                              }}
                              style={{ width: '100%' }}
                            />
                          </Form.Slot>
                        </Col>
                        <Col span={5}>
                          <Form.Slot label={t('RPM')}>
                            <InputNumber
                              value={modelLimitDraftRpm}
                              min={0}
                              max={100000}
                              precision={0}
                              placeholder={t('0=默认')}
                              onChange={(v) => {
                                if (v === '' || v === null || v === undefined) {
                                  setModelLimitDraftRpm(null);
                                  return;
                                }
                                const parsed = Number(v);
                                if (!Number.isFinite(parsed)) return;
                                setModelLimitDraftRpm(Math.trunc(parsed));
                              }}
                              style={{ width: '100%' }}
                            />
                          </Form.Slot>
                        </Col>
                        <Col span={4}>
                          <Form.Slot label=' '>
                            <Button
                              theme='solid'
                              loading={externalApiModelLimitLoading}
                              disabled={
                                anyConcurrencySaving ||
                                !String(modelLimitDraftName || '').trim()
                              }
                              onClick={() =>
                                saveExternalApiModelLimitPatch(
                                  modelLimitDraftName,
                                  modelLimitDraftConc,
                                  modelLimitDraftRpm,
                                  true,
                                )
                              }
                              style={{ width: '100%' }}
                            >
                              {t('保存')}
                            </Button>
                          </Form.Slot>
                        </Col>
                      </Row>
                    </div>
                  </Card>
                )}

                {userId && (
                  <Card className='!rounded-2xl shadow-sm border-0'>
                    <div className='flex items-center justify-between mb-3'>
                      <div className='flex items-center'>
                        <Avatar
                          size='small'
                          color='amber'
                          className='mr-2 shadow-md'
                        >
                          <IconAlertTriangle size={16} />
                        </Avatar>
                        <div>
                          <Text className='text-lg font-medium'>
                            {t('支付风控')}
                          </Text>
                          <div className='text-xs text-gray-600'>
                            {t(
                              '高级用户自动免除新号 24h ¥500 首充限额；此处可单独放行或解除直连风控',
                            )}
                          </div>
                        </div>
                      </div>
                      <Space>
                        {paymentRiskPausedLocal ? (
                          <Tag color='red' shape='circle'>
                            {t('直连已暂停')}
                          </Tag>
                        ) : paymentRiskExemptLocal ? (
                          <Tag color='green' shape='circle'>
                            {t('已白名单')}
                          </Tag>
                        ) : (
                          <Tag color='grey' shape='circle'>
                            {t('正常')}
                          </Tag>
                        )}
                      </Space>
                    </div>
                    <Row gutter={[12, 12]} align='middle'>
                      <Col span={12}>
                        <Form.Slot label={t('支付风控白名单')}>
                          <Space>
                            <Switch
                              checked={paymentRiskExemptLocal}
                              loading={paymentRiskLoading}
                              onChange={savePaymentRiskExempt}
                            />
                            <Text type='tertiary' size='small'>
                              {t('豁免限额与多付款人拦截')}
                            </Text>
                          </Space>
                        </Form.Slot>
                      </Col>
                      <Col span={12}>
                        <Form.Slot label={t('解除支付风控')}>
                          <Space wrap>
                            <Button
                              size='small'
                              theme='light'
                              type='warning'
                              loading={paymentRiskLoading}
                              onClick={resetPaymentRisk}
                            >
                              {t('重置窗口并解除拦截')}
                            </Button>
                          </Space>
                        </Form.Slot>
                      </Col>
                    </Row>
                    <div className='text-xs text-gray-500 mt-2'>
                      {t('当前窗口内独立付款人数')}：{paymentRiskPayersLocal}
                      {paymentRiskResetAtLocal > 0
                        ? ` · ${t('最近解除时间')}：${new Date(
                            paymentRiskResetAtLocal * 1000,
                          ).toLocaleString()}`
                        : ''}
                    </div>
                  </Card>
                )}

                {userId && isRoot() && (
                  <Card className='!rounded-2xl shadow-sm border-0'>
                    <div className='flex items-center mb-3'>
                      <Avatar
                        size='small'
                        color='red'
                        className='mr-2 shadow-md'
                      >
                        <IconAlertTriangle size={16} />
                      </Avatar>
                      <div>
                        <Text className='text-lg font-medium'>
                          {t('风控白名单')}
                        </Text>
                        <div className='text-xs text-gray-600'>
                          {t('单用户风控放行')}
                        </div>
                      </div>
                    </div>
                    <Form.Slot label={t('白名单状态')}>
                      <Space>
                        <Switch
                          checked={riskWhitelistLocal}
                          loading={riskWhitelistLoading}
                          onChange={saveRiskWhitelist}
                        />
                        <Tag
                          color={riskWhitelistLocal ? 'green' : 'grey'}
                          shape='circle'
                        >
                          {riskWhitelistLocal ? t('已白名单') : t('未白名单')}
                        </Tag>
                      </Space>
                    </Form.Slot>
                  </Card>
                )}

                {/* 邀请关系（admin only；独立 endpoint，不走主 submit） */}
                {userId && (
                  <Card className='!rounded-2xl shadow-sm border-0'>
                    <div className='flex items-center mb-3'>
                      <Avatar
                        size='small'
                        color='orange'
                        className='mr-2 shadow-md'
                      >
                        <IconCoinMoneyStroked size={16} />
                      </Avatar>
                      <div>
                        <Text className='text-lg font-medium'>
                          {t('邀请关系')}
                        </Text>
                        <div className='text-xs text-gray-600'>
                          {t('查看用户自己的邀请码，并修改该用户的邀请人')}
                        </div>
                      </div>
                    </div>
                    <Row gutter={[12, 12]} align='middle'>
                      <Col span={12}>
                        <Form.Slot label={t('自身邀请码')}>
                          <div
                            className='flex items-center h-8 px-3 rounded-md'
                            style={{
                              background: 'var(--semi-color-fill-0)',
                              border: '1px solid var(--semi-color-border)',
                            }}
                          >
                            <Text
                              code
                              copyable={
                                inputs?.aff_code
                                  ? { content: inputs.aff_code }
                                  : false
                              }
                            >
                              {inputs?.aff_code || t('未生成')}
                            </Text>
                          </div>
                        </Form.Slot>
                      </Col>
                      <Col span={12}>
                        <Form.Slot label={t('邀请人用户 ID')}>
                          <Space className='w-full'>
                            <InputNumber
                              value={inviterIdLocal}
                              onChange={(v) =>
                                setInviterIdLocal(
                                  v === '' || v === null || v === undefined
                                    ? 0
                                    : Math.trunc(Number(v)),
                                )
                              }
                              placeholder={t('0 表示无邀请人')}
                              min={0}
                              step={1}
                              precision={0}
                              style={{ width: '100%' }}
                            />
                            <Button
                              theme='solid'
                              loading={inviterLoading}
                              onClick={saveInviter}
                            >
                              {t('保存')}
                            </Button>
                          </Space>
                        </Form.Slot>
                      </Col>
                      {[
                        {
                          market: USER_MARKETS.domestic,
                          label: t('国内邀请返佣比例'),
                          value: affRateLocal,
                          setValue: setAffRateLocal,
                        },
                        {
                          market: USER_MARKETS.global,
                          label: t('海外邀请返佣比例'),
                          value: affRateGlobalLocal,
                          setValue: setAffRateGlobalLocal,
                        },
                        {
                          market: USER_MARKETS.enterprise,
                          label: dedicatedBeefTV
                            ? t('邀请返佣比例')
                            : t('BeefTV 邀请返佣比例'),
                          value: affRateEnterpriseLocal,
                          setValue: setAffRateEnterpriseLocal,
                        },
                      ]
                        .filter((row) =>
                          visibleAffRateMarkets(dedicatedBeefTV).includes(
                            row.market,
                          ),
                        )
                        .map((row) => (
                        <React.Fragment key={row.market}>
                          <Col span={14}>
                            <Form.Slot label={row.label}>
                              <InputNumber
                                value={row.value}
                                onChange={(v) =>
                                  row.setValue(
                                    v === '' || v === null || v === undefined
                                      ? null
                                      : v,
                                  )
                                }
                                placeholder={
                                  dedicatedBeefTV
                                    ? t('留空使用全站默认比例')
                                    : t('使用该站默认比例')
                                }
                                suffix={t('%')}
                                min={0}
                                max={100}
                                step={0.5}
                                precision={2}
                                style={{ width: '100%' }}
                              />
                            </Form.Slot>
                          </Col>
                          <Col span={5}>
                            <Form.Slot label=' '>
                              <Button
                                theme='solid'
                                loading={
                                  affRateLoading &&
                                  affRateSavingMarket === row.market
                                }
                                onClick={() => saveAffRate(row.market)}
                                style={{ width: '100%' }}
                              >
                                {row.value === null || row.value === undefined
                                  ? t('清除')
                                  : t('保存')}
                              </Button>
                            </Form.Slot>
                          </Col>
                          <Col span={5}>
                            <Form.Slot label=' '>
                              <Button
                                type='tertiary'
                                disabled={affRateLoading}
                                onClick={() => row.setValue(null)}
                                style={{ width: '100%' }}
                              >
                                {t('置空')}
                              </Button>
                            </Form.Slot>
                          </Col>
                        </React.Fragment>
                      ))}
                      <Col span={24}>
                        <Text type='secondary' size='small'>
                          {dedicatedBeefTV
                            ? t('留空使用全站默认比例，填 0 关闭该用户返佣收益。')
                            : t(
                                '国内、海外、BeefTV 各自一份。留空用该站默认比例。填 0 关闭该站收益。',
                              )}
                        </Text>
                      </Col>
                    </Row>
                    {!dedicatedBeefTV && (
                      <AffiliateManualCreditPanel
                        userId={userId}
                        username={inputs?.username}
                        affQuota={inputs?.aff_quota}
                        affHistoryQuota={inputs?.aff_history_quota}
                        onBalancesChange={(balances) =>
                          setInputs((previous) =>
                            previous ? { ...previous, ...balances } : previous,
                          )
                        }
                        onRefresh={() => props.refresh?.()}
                      />
                    )}
                  </Card>
                )}

                {/* 绑定信息入口 */}
                {userId && (
                  <Card className='!rounded-2xl shadow-sm border-0'>
                    <div className='flex items-center justify-between gap-3'>
                      <div className='flex items-center min-w-0'>
                        <Avatar
                          size='small'
                          color='purple'
                          className='mr-2 shadow-md'
                        >
                          <IconLink size={16} />
                        </Avatar>
                        <div className='min-w-0'>
                          <Text className='text-lg font-medium'>
                            {t('绑定信息')}
                          </Text>
                          <div className='text-xs text-gray-600'>
                            {t('管理用户已绑定的第三方账户，支持筛选与解绑')}
                          </div>
                        </div>
                      </div>
                      <Button
                        type='primary'
                        theme='outline'
                        onClick={openBindingModal}
                      >
                        {t('管理绑定')}
                      </Button>
                    </div>
                  </Card>
                )}
              </div>
            )}
          </Form>
        </Spin>
      </SideSheet>

      <UserBindingManagementModal
        visible={bindingModalVisible}
        onCancel={closeBindingModal}
        userId={userId}
        isMobile={isMobile}
        formApiRef={formApiRef}
      />

      {/* 调整额度模态框 */}
      <Modal
        centered
        visible={adjustModalOpen}
        onOk={adjustQuota}
        onCancel={() => {
          setAdjustModalOpen(false);
          setAdjustQuotaLocal('');
          setAdjustAmountLocal('');
          setAdjustReason('');
          setAdjustMode('add');
        }}
        confirmLoading={adjustLoading}
        maskClosable={false}
        okText={
          adjustMode === 'add'
            ? t('确认增加')
            : adjustMode === 'subtract'
              ? t('确认扣减')
              : t('确认覆盖')
        }
        okButtonProps={{
          type: adjustMode === 'add' ? 'primary' : 'danger',
          disabled: adjustLoading || !adjustReason.trim(),
        }}
        closable={null}
        title={
          <div className='flex items-center'>
            <IconEdit className='mr-2' />
            {adjustMarket === USER_MARKETS.global
              ? t('调整海外钱包')
              : adjustMarket === USER_MARKETS.enterprise
                ? t('调整 BeefTV 钱包')
                : t('调整国内钱包')}
          </div>
        }
      >
        <div
          className='rounded-lg px-3 py-2 mb-4 flex items-center justify-between'
          style={{ background: 'var(--semi-color-fill-0)' }}
        >
          <div>
            <div className='text-xs text-[var(--semi-color-text-2)]'>
              {t('目标钱包')}
            </div>
            <div className='font-medium mt-0.5'>
              {adjustMarket === USER_MARKETS.global
                ? `${t('海外钱包')} · ${getMarketMoneyConfig(adjustMarket).currency}`
                : adjustMarket === USER_MARKETS.enterprise
                  ? `${t('BeefTV 钱包')} · ${getMarketMoneyConfig(adjustMarket).currency}`
                  : `${t('国内钱包')} · ${getMarketMoneyConfig(adjustMarket).currency}`}
            </div>
          </div>
          <Tag
            color={
              adjustMarket === USER_MARKETS.global
                ? 'blue'
                : adjustMarket === USER_MARKETS.enterprise
                  ? 'violet'
                  : 'amber'
            }
            shape='circle'
          >
            {adjustMarket === USER_MARKETS.global
              ? t('海外')
              : adjustMarket === USER_MARKETS.enterprise
                ? 'BeefTV'
                : t('国内')}
          </Tag>
        </div>
        <div className='mb-4'>
          <Text type='secondary' className='block mb-2'>
            {getPreviewText()}
          </Text>
        </div>
        <div className='mb-3'>
          <div className='mb-1'>
            <Text size='small'>{t('操作')}</Text>
          </div>
          <RadioGroup
            type='button'
            value={adjustMode}
            onChange={(e) => {
              setAdjustMode(e.target.value);
              setAdjustQuotaLocal('');
              setAdjustAmountLocal('');
            }}
            style={{ width: '100%' }}
          >
            <Radio value='add'>{t('添加')}</Radio>
            <Radio value='subtract'>{t('减少')}</Radio>
            <Radio value='override'>{t('覆盖')}</Radio>
          </RadioGroup>
        </div>
        <div className='mb-3'>
          <div className='mb-1'>
            <Text size='small'>{t('金额')}</Text>
          </div>
          <InputNumber
            prefix={getMarketMoneyConfig(adjustMarket).symbol}
            placeholder={t('输入金额')}
            value={adjustAmountLocal}
            precision={6}
            min={adjustMode === 'override' ? undefined : 0}
            step={0.000001}
            onChange={(val) => {
              const amount = val === '' || val == null ? '' : val;
              setAdjustAmountLocal(amount);
              setAdjustQuotaLocal(
                amount === ''
                  ? ''
                  : adjustMode === 'override'
                    ? marketAmountToQuota(amount, adjustMarket)
                    : marketAmountToQuota(Math.abs(amount), adjustMarket),
              );
            }}
            style={{ width: '100%' }}
            showClear
          />
        </div>
        <div
          className='text-xs cursor-pointer mt-2'
          style={{ color: 'var(--semi-color-text-2)' }}
          onClick={() => setShowAdjustQuotaRaw((v) => !v)}
        >
          {showAdjustQuotaRaw
            ? `▾ ${t('收起原生额度输入')}`
            : `▸ ${t('使用原生额度输入')}`}
        </div>
        <div
          style={{ display: showAdjustQuotaRaw ? 'block' : 'none' }}
          className='mt-2'
        >
          <div className='mb-1'>
            <Text size='small'>{t('额度')}</Text>
          </div>
          <InputNumber
            placeholder={t('输入额度')}
            value={adjustQuotaLocal}
            min={adjustMode === 'override' ? undefined : 0}
            onChange={(val) => {
              const quota = val === '' || val == null ? '' : val;
              setAdjustQuotaLocal(quota);
              setAdjustAmountLocal(
                quota === ''
                  ? ''
                  : adjustMode === 'override'
                    ? Number(
                        quotaToMarketAmount(quota, adjustMarket).toFixed(6),
                      )
                    : Number(
                        quotaToMarketAmount(
                          Math.abs(quota),
                          adjustMarket,
                        ).toFixed(6),
                      ),
              );
            }}
            style={{ width: '100%' }}
            showClear
            step={500000}
          />
        </div>
        <div className='mt-4'>
          <div className='mb-1'>
            <Text size='small'>{t('调整原因')}</Text>
          </div>
          <TextArea
            value={adjustReason}
            onChange={setAdjustReason}
            placeholder={t('必填，例如：客服补偿、退款冲正、账务修正')}
            maxCount={255}
            rows={3}
          />
          <div className='text-xs text-[var(--semi-color-text-2)] mt-1'>
            {dedicatedBeefTV
              ? t('操作会记录管理员、调整前后余额和原因')
              : t('操作会记录管理员、市场、调整前后余额和原因')}
          </div>
        </div>
      </Modal>
      <UserBeefTVTeamModal
        visible={beeftvTeamModalVisible}
        onCancel={() => setBeeftvTeamModalVisible(false)}
        user={
          Number(inputs?.id) === Number(userId) ? inputs : props.editingUser
        }
        t={t}
        onSuccess={() => props.refresh?.()}
      />
    </>
  );
};

export default EditUserModal;
