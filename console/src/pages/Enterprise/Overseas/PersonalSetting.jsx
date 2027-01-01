import { API, updateAPI, setUserData, renderQuota } from './runtime';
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

import React, { useContext, useEffect, useState } from 'react';
import { isBeefTVGlobalHost, isBeefTVSite, accountLabel } from '../../../helpers/site-brand';
import { useNavigate } from 'react-router-dom';
import { copy } from '../../../helpers/utils';
import { showError } from '../../../helpers/utils';
import { showInfo } from '../../../helpers/utils';
import { showSuccess } from '../../../helpers/utils';
import { setStatusData } from '../../../helpers/data';
import { prepareCredentialCreationOptions } from '../../../helpers/passkey';
import { buildRegistrationResult } from '../../../helpers/passkey';
import { isPasskeySupported } from '../../../helpers/passkey';
import { UserContext } from '../../../context/User';
import { Modal } from '@douyinfe/semi-ui';
import { useTranslation } from 'react-i18next';
import {
  EMPTY_EMAIL_BIND_FLOW,
  applyEmailBindConfirmResponse,
  applyEmailBindSendResponse,
  buildEmailBindConfirmRequest,
  buildEmailBindSendRequest,
} from '../../../helpers/email-bind-flow';
import { isGlobalSiteHost } from './site-context';
import '../../GlobalConsole/global-console.css';

const GLOBAL_ACCOUNT_COPY = {
  title: '账号',
  summary: '账号概况',
  account: '账号',
  email: '邮箱',
  credit: '人民币余额',
  requests: '调用次数',
  fallback: '账号',
  missingEmail: '未设置',
};

// 导入子组件
import UserInfoHeader from '../../../components/settings/personal/components/UserInfoHeader.jsx';
import AccountManagement from '../../../components/settings/personal/cards/AccountManagement.jsx';
import BalanceAlertCard from '../../../components/settings/personal/cards/BalanceAlertCard.jsx';
import NotificationSettings from '../../../components/settings/personal/cards/NotificationSettings.jsx';
import PreferencesSettings from '../../../components/settings/personal/cards/PreferencesSettings.jsx';
import CheckinCalendar from '../../../components/settings/personal/cards/CheckinCalendar.jsx';
import EmailBindModal from '../../../components/settings/personal/modals/EmailBindModal.jsx';
import WeChatBindModal from '../../../components/settings/personal/modals/WeChatBindModal.jsx';
import AccountDeleteModal from '../../../components/settings/personal/modals/AccountDeleteModal.jsx';
import ChangePasswordModal from '../../../components/settings/personal/modals/ChangePasswordModal.jsx';

const PersonalSetting = () => {
  const globalSite = isGlobalSiteHost();
  const [userState, userDispatch] = useContext(UserContext);
  let navigate = useNavigate();
  const { t } = useTranslation();

  const [inputs, setInputs] = useState({
    wechat_verification_code: '',
    email_verification_code: '',
    email_verification_code_old: '',
    email: '',
    self_account_deletion_confirmation: '',
    original_password: '',
    set_new_password: '',
    set_new_password_confirmation: '',
  });
  const [status, setStatus] = useState({});
  const [showChangePasswordModal, setShowChangePasswordModal] = useState(false);
  const [showWeChatBindModal, setShowWeChatBindModal] = useState(false);
  const [showEmailBindModal, setShowEmailBindModal] = useState(false);
  // Handle of the server-side email-bind flow: the address is resolved from it
  // at confirm time, so the code and the address cannot drift apart client-side.
  const [emailBindFlow, setEmailBindFlow] = useState(EMPTY_EMAIL_BIND_FLOW);
  const [showAccountDeleteModal, setShowAccountDeleteModal] = useState(false);
  const [turnstileEnabled, setTurnstileEnabled] = useState(false);
  const [turnstileSiteKey, setTurnstileSiteKey] = useState('');
  const [loading, setLoading] = useState(false);
  const [disableButton, setDisableButton] = useState(false);
  const [countdown, setCountdown] = useState(30);
  const [systemToken, setSystemToken] = useState('');
  const [passkeyStatus, setPasskeyStatus] = useState({ enabled: false });
  const [passkeyRegisterLoading, setPasskeyRegisterLoading] = useState(false);
  const [passkeyDeleteLoading, setPasskeyDeleteLoading] = useState(false);
  const [passkeySupported, setPasskeySupported] = useState(false);
  const [savingNotification, setSavingNotification] = useState(false);
  const [notificationSettings, setNotificationSettings] = useState({
    warningType: 'email',
    warningDisabled: false,
    warningThreshold: 10000000,
    webhookUrl: '',
    webhookSecret: '',
    notificationEmail: '',
    barkUrl: '',
    gotifyUrl: '',
    gotifyToken: '',
    gotifyPriority: 5,
    upstreamModelUpdateNotifyEnabled: false,
    acceptUnsetModelRatioModel: false,
    recordIpLog: false,
  });

  useEffect(() => {
    let saved = localStorage.getItem('status');
    if (saved) {
      const parsed = JSON.parse(saved);
      setStatus(parsed);
      if (parsed.turnstile_check && parsed.turnstile_site_key) {
        setTurnstileEnabled(true);
        setTurnstileSiteKey(parsed.turnstile_site_key);
      } else {
        setTurnstileEnabled(false);
        setTurnstileSiteKey('');
      }
    }
    // Always refresh status from server to avoid stale flags (e.g., admin just enabled OAuth)
    (async () => {
      try {
        const res = await API.get('/api/status');
        const { success, data } = res.data;
        if (success && data) {
          setStatus(data);
          setStatusData(data);
          if (data.turnstile_check && data.turnstile_site_key) {
            setTurnstileEnabled(true);
            setTurnstileSiteKey(data.turnstile_site_key);
          } else {
            setTurnstileEnabled(false);
            setTurnstileSiteKey('');
          }
        }
      } catch (e) {
        // ignore and keep local status
      }
    })();

    getUserData();

    isPasskeySupported()
      .then(setPasskeySupported)
      .catch(() => setPasskeySupported(false));
  }, []);

  useEffect(() => {
    let countdownInterval = null;
    if (disableButton && countdown > 0) {
      countdownInterval = setInterval(() => {
        setCountdown((prev) => prev - 1);
      }, 1000);
    } else if (countdown <= 0) {
      setDisableButton(false);
      setCountdown(30);
    }
    return () => clearInterval(countdownInterval); // Clean up on unmount
  }, [disableButton, countdown]);

  useEffect(() => {
    const defaultQuota =
      Number(status?.quota_remind_threshold) > 0
        ? Number(status.quota_remind_threshold)
        : 10000000;
    if (userState?.user?.setting) {
      const settings = JSON.parse(userState.user.setting);
      setNotificationSettings({
        warningType: settings.notify_type || 'email',
        warningDisabled: settings.quota_warning_disabled === true,
        warningThreshold: settings.quota_warning_threshold || defaultQuota,
        webhookUrl: settings.webhook_url || '',
        webhookSecret: settings.webhook_secret || '',
        notificationEmail: settings.notification_email || '',
        barkUrl: settings.bark_url || '',
        gotifyUrl: settings.gotify_url || '',
        gotifyToken: settings.gotify_token || '',
        gotifyPriority:
          settings.gotify_priority !== undefined ? settings.gotify_priority : 5,
        upstreamModelUpdateNotifyEnabled:
          settings.upstream_model_update_notify_enabled === true,
        acceptUnsetModelRatioModel:
          settings.accept_unset_model_ratio_model || false,
        recordIpLog: settings.record_ip_log || false,
      });
    } else {
      setNotificationSettings((prev) => ({
        ...prev,
        warningThreshold: defaultQuota,
      }));
    }
  }, [userState?.user?.setting, status?.quota_remind_threshold]);

  const handleInputChange = (name, value) => {
    setInputs((inputs) => ({ ...inputs, [name]: value }));
  };

  const generateAccessToken = async () => {
    const res = await API.get('/api/user/token');
    const { success, message, data } = res.data;
    if (success) {
      setSystemToken(data);
      await copy(data);
      showSuccess(t('令牌已重置并已复制到剪贴板'));
    } else {
      showError(message);
    }
  };

  const passkeyAvailable = Boolean(status?.passkey_login);

  const loadPasskeyStatus = async (enabled = passkeyAvailable) => {
    if (!enabled) return;
    try {
      const res = await API.get('/api/user/passkey');
      const { success, data, message } = res.data;
      if (success) {
        setPasskeyStatus({
          enabled: data?.enabled || false,
          last_used_at: data?.last_used_at || null,
          backup_eligible: data?.backup_eligible || false,
          backup_state: data?.backup_state || false,
        });
      } else {
        showError(message);
      }
    } catch (error) {
      // 忽略错误，保留默认状态
    }
  };

  useEffect(() => {
    if (passkeyAvailable && userState?.user) {
      loadPasskeyStatus(true);
    } else if (!passkeyAvailable) {
      setPasskeyStatus({ enabled: false });
    }
  }, [passkeyAvailable, userState?.user?.id]);

  const handleRegisterPasskey = async () => {
    if (!passkeySupported || !window.PublicKeyCredential) {
      showInfo(t('当前设备不支持 Passkey'));
      return;
    }
    setPasskeyRegisterLoading(true);
    try {
      const beginRes = await API.post('/api/user/passkey/register/begin');
      const { success, message, data } = beginRes.data;
      if (!success) {
        showError(message || t('无法发起 Passkey 注册'));
        return;
      }

      const publicKey = prepareCredentialCreationOptions(
        data?.options || data?.publicKey || data,
      );
      const credential = await navigator.credentials.create({ publicKey });
      const payload = buildRegistrationResult(credential);
      if (!payload) {
        showError(t('Passkey 注册失败，请重试'));
        return;
      }

      const finishRes = await API.post(
        '/api/user/passkey/register/finish',
        payload,
      );
      if (finishRes.data.success) {
        showSuccess(t('Passkey 注册成功'));
        await loadPasskeyStatus(true);
      } else {
        showError(finishRes.data.message || t('Passkey 注册失败，请重试'));
      }
    } catch (error) {
      if (error?.name === 'AbortError') {
        showInfo(t('已取消 Passkey 注册'));
      } else {
        showError(t('Passkey 注册失败，请重试'));
      }
    } finally {
      setPasskeyRegisterLoading(false);
    }
  };

  const handleRemovePasskey = async () => {
    setPasskeyDeleteLoading(true);
    try {
      const res = await API.delete('/api/user/passkey');
      const { success, message } = res.data;
      if (success) {
        showSuccess(t('Passkey 已解绑'));
        await loadPasskeyStatus(true);
      } else {
        showError(message || t('操作失败，请重试'));
      }
    } catch (error) {
      showError(t('操作失败，请重试'));
    } finally {
      setPasskeyDeleteLoading(false);
    }
  };

  const getUserData = async (options) => {
    let res = await API.get(`/api/user/self`, options);
    const { success, message, data } = res.data;
    if (success) {
      userDispatch({ type: 'login', payload: data });
      setUserData(data);
    } else {
      showError(message);
    }
  };

  const handleSystemTokenClick = async (e) => {
    e.target.select();
    await copy(e.target.value);
    showSuccess(t('系统令牌已复制到剪切板'));
  };

  const deleteAccount = async () => {
    if (inputs.self_account_deletion_confirmation !== userState.user.username) {
      showError(t('请输入你的账户名以确认删除！'));
      return;
    }

    const res = await API.delete('/api/user/self');
    const { success, message } = res.data;

    if (success) {
      showSuccess(t('账户已删除！'));
      try {
        await API.get('/api/user/logout');
      } catch {
        // Account row is already deleted on the server.
      }
      userDispatch({ type: 'logout' });
      localStorage.removeItem('user');
      navigate('/login', { replace: true });
    } else {
      showError(message);
    }
  };

  const bindWeChat = async () => {
    if (inputs.wechat_verification_code === '') return;
    const res = await API.post('/api/oauth/wechat/bind', {
      code: inputs.wechat_verification_code,
    });
    const { success, message } = res.data;
    if (success) {
      showSuccess(t('微信账户绑定成功！'));
      setShowWeChatBindModal(false);
    } else {
      showError(message);
    }
  };

  const changePassword = async () => {
    // if (inputs.original_password === '') {
    //   showError(t('请输入原密码！'));
    //   return;
    // }
    if (inputs.set_new_password === '') {
      showError(t('请输入新密码！'));
      return;
    }
    if (inputs.original_password === inputs.set_new_password) {
      showError(t('新密码需要和原密码不一致！'));
      return;
    }
    if (inputs.set_new_password !== inputs.set_new_password_confirmation) {
      showError(t('两次输入的密码不一致！'));
      return;
    }
    const res = await API.put(`/api/user/self`, {
      original_password: inputs.original_password,
      password: inputs.set_new_password,
    });
    const { success, message } = res.data;
    if (success) {
      showSuccess(t('密码修改成功！'));
      setShowWeChatBindModal(false);
    } else {
      showError(message);
    }
    setShowChangePasswordModal(false);
  };

  const sendVerificationCode = async () => {
    if (inputs.email.trim() === '') {
      showError(t('请输入邮箱！'));
      return;
    }
    setLoading(true);
    try {
      // start -> resend is decided in one place (see web/src/helpers/email-bind-flow.js);
      // a second click for the same address re-sends through the throttled route so
      // the live flow keeps its expiry and attempt budget.
      const request = buildEmailBindSendRequest({
        flow: emailBindFlow,
        email: inputs.email,
      });
      const res = await API.post(request.url, request.body);
      const applied = applyEmailBindSendResponse(res.data, emailBindFlow);
      const retryAfterSeconds = Math.ceil(Number(applied.retryAfter) || 0);
      if (applied.success) {
        if (retryAfterSeconds > 0) {
          setCountdown(retryAfterSeconds);
        }
        setDisableButton(true);
        setEmailBindFlow(applied.flow);
        showSuccess(
          applied.flow.oldRequired
            ? t('验证码已发送至新邮箱和当前邮箱，请分别查收！')
            : t('验证码发送成功，请检查邮箱！'),
        );
      } else {
        if (retryAfterSeconds > 0) {
          setCountdown(retryAfterSeconds);
          setDisableButton(true);
        }
        setEmailBindFlow(applied.flow);
        showError(applied.message || t('发送验证码失败，请重试'));
      }
    } catch (err) {
      showError(
        err?.status && err?.message
          ? err.message
          : t('发送验证码失败，请重试'),
      );
    } finally {
      setLoading(false);
    }
  };

  const bindEmail = async () => {
    if (inputs.email.trim() === '') {
      showError(t('请输入邮箱！'));
      return;
    }
    if (inputs.email_verification_code.trim() === '') {
      showError(t('请输入邮箱验证码！'));
      return;
    }
    if (
      emailBindFlow.oldRequired &&
      inputs.email_verification_code_old.trim() === ''
    ) {
      showError(t('更换邮箱需要验证当前邮箱，请输入当前邮箱收到的验证码！'));
      return;
    }
    setLoading(true);
    try {
      const request = buildEmailBindConfirmRequest({
        flow: emailBindFlow,
        email: inputs.email,
        code: inputs.email_verification_code,
        oldCode: inputs.email_verification_code_old,
      });
      const res = await API.post(request.url, request.body);
      const applied = applyEmailBindConfirmResponse(res.data);
      // A wrong code keeps the flow so the user can retry inside its attempt
      // budget; an expired/locked/spent proof drops it so the next send starts over.
      // A demanded replacement code keeps the flow AND reveals the second input,
      // because the new-address code was deliberately left unconsumed.
      if (applied.flow !== undefined) {
        setEmailBindFlow(applied.flow);
      } else if (applied.oldRequired) {
        setEmailBindFlow((previous) => ({
          ...previous,
          oldRequired: true,
          currentEmail: applied.currentEmail,
        }));
      }
      if (applied.success) {
        const boundEmail = emailBindFlow.email || inputs.email.trim();
        showSuccess(t('邮箱账户绑定成功！'));
        setShowEmailBindModal(false);
        setDisableButton(false);
        setCountdown(30);
        setInputs((prev) => ({
          ...prev,
          email: '',
          email_verification_code: '',
          email_verification_code_old: '',
        }));
        try {
          await getUserData({ forceRefresh: true });
        } catch {
          if (boundEmail && userState?.user) {
            const nextUser = { ...userState.user, email: boundEmail };
            userDispatch({ type: 'login', payload: nextUser });
            setUserData(nextUser);
          }
        }
      } else {
        showError(applied.message || t('绑定失败，请重试'));
      }
    } catch (err) {
      showError(
        err?.status && err?.message ? err.message : t('绑定失败，请重试'),
      );
    } finally {
      setLoading(false);
    }
  };

  const copyText = async (text) => {
    if (await copy(text)) {
      showSuccess(t('已复制：') + text);
    } else {
      // setSearchKeyword(text);
      Modal.error({ title: t('无法复制到剪贴板，请手动复制'), content: text });
    }
  };

  const handleNotificationSettingChange = (type, value) => {
    setNotificationSettings((prev) => ({
      ...prev,
      [type]: value.target
        ? value.target.value !== undefined
          ? value.target.value
          : value.target.checked
        : value, // handle checkbox properly
    }));
  };

  const saveNotificationSettings = async (partialPayload = null) => {
    const isPartial =
      partialPayload &&
      typeof partialPayload === 'object' &&
      !partialPayload.nativeEvent;
    setSavingNotification(true);
    try {
      const payload = isPartial
        ? partialPayload
        : {
            notify_type: notificationSettings.warningType,
            quota_warning_disabled: Boolean(
              notificationSettings.warningDisabled,
            ),
            quota_warning_threshold: parseFloat(
              notificationSettings.warningThreshold,
            ),
            webhook_url: notificationSettings.webhookUrl,
            webhook_secret: notificationSettings.webhookSecret,
            notification_email: notificationSettings.notificationEmail,
            bark_url: notificationSettings.barkUrl,
            gotify_url: notificationSettings.gotifyUrl,
            gotify_token: notificationSettings.gotifyToken,
            gotify_priority: (() => {
              const parsed = parseInt(notificationSettings.gotifyPriority);
              return isNaN(parsed) ? 5 : parsed;
            })(),
            upstream_model_update_notify_enabled:
              notificationSettings.upstreamModelUpdateNotifyEnabled === true,
            accept_unset_model_ratio_model:
              notificationSettings.acceptUnsetModelRatioModel,
            record_ip_log: notificationSettings.recordIpLog,
          };
      const res = await API.put('/api/user/setting', payload);

      if (res.data.success) {
        showSuccess(t('设置保存成功'));
        await getUserData();
      } else {
        showError(res.data.message);
      }
    } catch (error) {
      showError(t('设置保存失败'));
    } finally {
      setSavingNotification(false);
    }
  };

  return (
    <div
      className={
        globalSite ? 'global-console-page global-account-page' : 'mt-[60px]'
      }
    >
      <div className='flex justify-center'>
        <div
          className={
            globalSite
              ? 'global-console-shell global-console-shell--compact'
              : 'w-full max-w-7xl mx-auto px-2'
          }
        >
          {globalSite && (
            <header className='global-workspace-header global-account-header'>
              <div className='global-workspace-title'>
                <h1>{t(GLOBAL_ACCOUNT_COPY.title)}</h1>
                {isBeefTVSite() && (
                  <p className='beeftv-account-label'>
                    {accountLabel(userState?.user)}
                  </p>
                )}
              </div>
            </header>
          )}
          <div className={globalSite ? 'global-account-content' : undefined}>
            {/* 顶部用户信息区域 */}
            {!globalSite ? (
              <UserInfoHeader t={t} userState={userState} />
            ) : null}

            {/* 签到日历 - 仅在启用时显示 */}
            {!globalSite && status?.checkin_enabled && (
              <div className='mt-4 md:mt-6'>
                <CheckinCalendar
                  t={t}
                  status={status}
                  turnstileEnabled={turnstileEnabled}
                  turnstileSiteKey={turnstileSiteKey}
                />
              </div>
            )}

            {/* 账户管理和其他设置 */}
            <div
              className={
                globalSite
                  ? 'global-account-grid'
                  : 'grid grid-cols-1 xl:grid-cols-2 items-start gap-4 md:gap-6 mt-4 md:mt-6'
              }
            >
              {/* 左侧：账户管理设置 */}
              <div className='flex flex-col gap-4 md:gap-6'>
                <AccountManagement
                  hideAccessToken={isBeefTVSite()}
                  hidePasskey={!passkeyAvailable}
                  hideUnavailableProviders
                  t={t}
                  userState={userState}
                  status={status}
                  systemToken={systemToken}
                  setShowEmailBindModal={setShowEmailBindModal}
                  setShowWeChatBindModal={setShowWeChatBindModal}
                  generateAccessToken={generateAccessToken}
                  handleSystemTokenClick={handleSystemTokenClick}
                  setShowChangePasswordModal={setShowChangePasswordModal}
                  setShowAccountDeleteModal={setShowAccountDeleteModal}
                  passkeyStatus={passkeyStatus}
                  passkeySupported={passkeySupported}
                  passkeyRegisterLoading={passkeyRegisterLoading}
                  passkeyDeleteLoading={passkeyDeleteLoading}
                  onPasskeyRegister={handleRegisterPasskey}
                  onPasskeyDelete={handleRemovePasskey}
                />

                {/* 偏好设置（语言等） */}
                {!globalSite && <PreferencesSettings t={t} />}

                {globalSite && (
                  <BalanceAlertCard
                    t={t}
                    userEmail={userState?.user?.email}
                    currencySymbol={isBeefTVGlobalHost() ? '$' : '¥'}
                    quotaPerUnit={status?.quota_per_unit || 500000}
                    defaultThresholdQuota={
                      status?.quota_remind_threshold || 10000000
                    }
                    warningDisabled={notificationSettings.warningDisabled}
                    warningThreshold={notificationSettings.warningThreshold}
                    onToggleDisabled={(disabled) =>
                      handleNotificationSettingChange(
                        'warningDisabled',
                        disabled,
                      )
                    }
                    onThresholdQuotaChange={(quota) =>
                      handleNotificationSettingChange('warningThreshold', quota)
                    }
                    onSave={saveNotificationSettings}
                    onBindEmail={() => setShowEmailBindModal(true)}
                    saving={savingNotification}
                  />
                )}
              </div>

              {/* 右侧：其他设置 */}
              {!globalSite && (
                <NotificationSettings
                  t={t}
                  notificationSettings={notificationSettings}
                  handleNotificationSettingChange={
                    handleNotificationSettingChange
                  }
                  saveNotificationSettings={saveNotificationSettings}
                />
              )}
            </div>
          </div>
        </div>
      </div>

      {/* 模态框组件 */}
      <EmailBindModal
        t={t}
        showEmailBindModal={showEmailBindModal}
        setShowEmailBindModal={setShowEmailBindModal}
        inputs={inputs}
        handleInputChange={handleInputChange}
        sendVerificationCode={sendVerificationCode}
        bindEmail={bindEmail}
        emailBindFlow={emailBindFlow}
        disableButton={disableButton}
        loading={loading}
        countdown={countdown}
      />

      <WeChatBindModal
        t={t}
        showWeChatBindModal={showWeChatBindModal}
        setShowWeChatBindModal={setShowWeChatBindModal}
        inputs={inputs}
        handleInputChange={handleInputChange}
        bindWeChat={bindWeChat}
        status={status}
      />

      <AccountDeleteModal
        t={t}
        showAccountDeleteModal={showAccountDeleteModal}
        setShowAccountDeleteModal={setShowAccountDeleteModal}
        inputs={inputs}
        handleInputChange={handleInputChange}
        deleteAccount={deleteAccount}
        userState={userState}
      />

      <ChangePasswordModal
        t={t}
        showChangePasswordModal={showChangePasswordModal}
        setShowChangePasswordModal={setShowChangePasswordModal}
        inputs={inputs}
        handleInputChange={handleInputChange}
        changePassword={changePassword}
      />
    </div>
  );
};

export default PersonalSetting;
