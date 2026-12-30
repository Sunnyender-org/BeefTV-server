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
import { isGlobalSiteHost } from '../../helpers/site-context';
import {
  trackAnalyticsActionFailure,
  trackAnalyticsEvent,
} from '../../hooks/common/useAnalyticsTracking';
import { API } from '../../helpers/api';
import { extractAuthErrorMessage } from '../../helpers/auth-error';
import { showError, showSuccess } from '../../helpers/utils';
import {
  Button,
  Card,
  Divider,
  Form,
  Input,
  Typography,
} from '@douyinfe/semi-ui';
import React, { useState } from 'react';
import { useTranslation } from 'react-i18next';

const { Title, Text, Paragraph } = Typography;

const TwoFAVerification = ({ onSuccess, onBack, isModal = false }) => {
  const { t, i18n } = useTranslation();
  const isEn = isGlobalSiteHost() || String(i18n?.language || '').toLowerCase().startsWith('en');
  const [loading, setLoading] = useState(false);
  const [useBackupCode, setUseBackupCode] = useState(false);
  const [verificationCode, setVerificationCode] = useState('');

  const handleSubmit = async () => {
    if (isGlobalSiteHost())
      trackAnalyticsEvent('entry_click', {
        eventKey: 'login_2fa',
        eventLabel: 'Submit sign-in verification',
      });
    const code = verificationCode.trim();
    if (!code) {
      if (isGlobalSiteHost()) trackAnalyticsActionFailure('login_start');
      showError(isEn ? 'Please enter your verification code' : '请输入验证码');
      return;
    }
    // Validate code format
    if (useBackupCode && code.length !== 8) {
      if (isGlobalSiteHost()) trackAnalyticsActionFailure('login_start');
      showError(isEn ? 'Backup code must be 8 characters (no spaces)' : '备用码必须是8位');
      return;
    } else if (!useBackupCode && !/^\d{6}$/.test(code)) {
      if (isGlobalSiteHost()) trackAnalyticsActionFailure('login_start');
      showError(isEn ? 'Verification code must be 6 digits' : '验证码必须是6位数字');
      return;
    }

    setLoading(true);
    try {
      const res = await API.post(
        '/api/user/login/2fa',
        {
          code,
        },
        { skipErrorHandler: true },
      );

      if (res.data.success) {
        showSuccess(isEn ? 'Signed in successfully' : '登录成功');
        // 保存用户信息到本地存储
        localStorage.setItem('user', JSON.stringify(res.data.data));
        if (onSuccess) {
          onSuccess(res.data.data);
        }
      } else {
        if (isGlobalSiteHost()) trackAnalyticsActionFailure('login_start');
        const serverMsg = String(res.data.message || '').trim();
        const safeMsg = isEn && (!serverMsg || /[\u4e00-\u9fff]/.test(serverMsg))
          ? 'Verification failed. Please check the code and try again.'
          : (serverMsg || '验证失败，请重试');
        showError(safeMsg);
      }
    } catch (error) {
      if (isGlobalSiteHost()) trackAnalyticsActionFailure('login_start');
      showError(
        extractAuthErrorMessage(error, { fallback: isEn ? 'Verification failed. Please try again.' : '验证失败，请重试' }),
      );
    } finally {
      setLoading(false);
    }
  };

  const handleKeyPress = (e) => {
    if (e.key === 'Enter') {
      handleSubmit();
    }
  };

  if (isModal) {
    return (
      <div className='space-y-4'>
        <Paragraph className='text-gray-600 dark:text-gray-300'>
          {isEn
            ? 'Enter the verification code from your authenticator app to sign in.'
            : t('请输入认证器应用显示的验证码完成登录')}
        </Paragraph>

        <Form onSubmit={handleSubmit}>
          <Form.Input
            field='code'
            label={useBackupCode ? (isEn ? 'Backup code' : '备用码') : (isEn ? 'Verification code' : '验证码')}
            placeholder={useBackupCode ? (isEn ? 'Enter 8-character backup code' : '请输入8位备用码') : (isEn ? 'Enter 6-digit verification code' : '请输入6位验证码')}
            value={verificationCode}
            onChange={setVerificationCode}
            onKeyPress={handleKeyPress}
            size='large'
            style={{ marginBottom: 16 }}
            autoFocus
          />

          <Button
            htmlType='submit'
            type='primary'
            loading={loading}
            block
            size='large'
            style={{ marginBottom: 16 }}
          >
            {isEn ? 'Verify and sign in' : t('验证并登录')}
          </Button>
        </Form>

        <Divider />

        <div style={{ textAlign: 'center' }}>
          <Button
            theme='borderless'
            type='tertiary'
            onClick={() => {
              setUseBackupCode(!useBackupCode);
              setVerificationCode('');
            }}
            style={{ marginRight: 16, color: '#1890ff', padding: 0 }}
          >
            {useBackupCode
              ? (isEn ? 'Use authenticator code' : '使用认证器验证码')
              : (isEn ? 'Use backup code' : '使用备用码')}
          </Button>

          {onBack && (
            <Button
              theme='borderless'
              type='tertiary'
              onClick={onBack}
              style={{ color: '#1890ff', padding: 0 }}
            >
              {isEn ? 'Back to sign in' : t('返回登录')}
            </Button>
          )}
        </div>

        <div className='bg-gray-50 dark:bg-gray-800 rounded-lg p-3'>
          <Text size='small' type='secondary'>
            <strong>{isEn ? 'Tips:' : t('提示：')}</strong>
            <br />
            {isEn ? '• Codes refresh every 30 seconds' : t('• 验证码每30秒更新一次')}
            <br />
            {isEn ? '• Use a backup code if you cannot access your authenticator app' : t('• 如果无法获取验证码，请使用备用码')}
            <br />
            {isEn ? '• Each backup code can only be used once' : t('• 每个备用码只能使用一次')}
          </Text>
        </div>
      </div>
    );
  }

  return (
    <div
      style={{
        display: 'flex',
        justifyContent: 'center',
        alignItems: 'center',
        minHeight: '60vh',
      }}
    >
      <Card style={{ width: 400, padding: 24 }}>
        <div style={{ textAlign: 'center', marginBottom: 24 }}>
          <Title heading={3}>{isEn ? 'Two-factor authentication' : t('两步验证')}</Title>
          <Paragraph type='secondary'>
            {isEn
              ? 'Enter the verification code from your authenticator app to sign in.'
              : t('请输入认证器应用显示的验证码完成登录')}
          </Paragraph>
        </div>

        <Form onSubmit={handleSubmit}>
          <Form.Input
            field='code'
            label={useBackupCode ? (isEn ? 'Backup code' : '备用码') : (isEn ? 'Verification code' : '验证码')}
            placeholder={useBackupCode ? (isEn ? 'Enter 8-character backup code' : '请输入8位备用码') : (isEn ? 'Enter 6-digit verification code' : '请输入6位验证码')}
            value={verificationCode}
            onChange={setVerificationCode}
            onKeyPress={handleKeyPress}
            size='large'
            style={{ marginBottom: 16 }}
            autoFocus
          />

          <Button
            htmlType='submit'
            type='primary'
            loading={loading}
            block
            size='large'
            style={{ marginBottom: 16 }}
          >
            {isEn ? 'Verify and sign in' : t('验证并登录')}
          </Button>
        </Form>

        <Divider />

        <div style={{ textAlign: 'center' }}>
          <Button
            theme='borderless'
            type='tertiary'
            onClick={() => {
              setUseBackupCode(!useBackupCode);
              setVerificationCode('');
            }}
            style={{ marginRight: 16, color: '#1890ff', padding: 0 }}
          >
            {useBackupCode
              ? (isEn ? 'Use authenticator code' : '使用认证器验证码')
              : (isEn ? 'Use backup code' : '使用备用码')}
          </Button>

          {onBack && (
            <Button
              theme='borderless'
              type='tertiary'
              onClick={onBack}
              style={{ color: '#1890ff', padding: 0 }}
            >
              {isEn ? 'Back to sign in' : t('返回登录')}
            </Button>
          )}
        </div>

        <div
          style={{
            marginTop: 24,
            padding: 16,
            background: '#f6f8fa',
            borderRadius: 6,
          }}
        >
          <Text size='small' type='secondary'>
            <strong>{isEn ? 'Tips:' : t('提示：')}</strong>
            <br />
            {isEn ? '• Codes refresh every 30 seconds' : t('• 验证码每30秒更新一次')}
            <br />
            {isEn ? '• Use a backup code if you cannot access your authenticator app' : t('• 如果无法获取验证码，请使用备用码')}
            <br />
            {isEn ? '• Each backup code can only be used once' : t('• 每个备用码只能使用一次')}
          </Text>
        </div>
      </Card>
    </div>
  );
};

export default TwoFAVerification;
