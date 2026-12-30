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

import React, { useContext, useEffect, useMemo, useState } from 'react';
import { getLogo } from '../../../helpers/utils';
import { showError } from '../../../helpers/utils';
import { showInfo } from '../../../helpers/utils';
import { showSuccess } from '../../../helpers/utils';
import { getSystemName } from '../../../helpers/utils';
import { StatusContext } from '../../../context/Status';
import Turnstile from 'react-turnstile';
import {
  appendCaptchaQuery,
  executeWithCaptchaFallback,
  resolveEffectiveStatus,
  useCaptchaWidgetState,
} from '../../../helpers/tencent-captcha';
import { Button, Card, Form, Typography } from '@douyinfe/semi-ui';
import { IconMail } from '@douyinfe/semi-icons';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { isGlobalSiteHost } from './site-context';
import { isBeefTVGlobalHost } from '../../../helpers/site-brand';
import GlobalAuthFrame from './GlobalAuthFrame.jsx';
import { extractAuthErrorMessage } from '../../../helpers/auth-error';

const { Text, Title } = Typography;

const PasswordResetForm = () => {
  const globalSite = isGlobalSiteHost();
  const isEn = isBeefTVGlobalHost();
  const { t, i18n } = useTranslation();
  const [statusState] = useContext(StatusContext);
  const [inputs, setInputs] = useState({
    email: '',
  });
  const { email } = inputs;

  const [loading, setLoading] = useState(false);
  const [disableButton, setDisableButton] = useState(false);
  const [countdown, setCountdown] = useState(30);

  const logo = getLogo();
  const systemName = getSystemName();

  const status = useMemo(
    () => resolveEffectiveStatus(statusState?.status),
    [statusState?.status],
  );
  const captchaState = useCaptchaWidgetState(status);
  const {
    turnstileSiteKey,
    turnstileWidgetKey,
    turnstileRetry,
    showTurnstile,
    onTurnstileVerify,
    onTurnstileBeforeInteractive,
    onTurnstileError,
    onTurnstileExpire,
  } = captchaState;

  useEffect(() => {
    let countdownInterval = null;
    if (disableButton && countdown > 0) {
      countdownInterval = setInterval(() => {
        setCountdown(countdown - 1);
      }, 1000);
    } else if (countdown === 0) {
      setDisableButton(false);
      setCountdown(30);
    }
    return () => clearInterval(countdownInterval);
  }, [disableButton, countdown]);

  function handleChange(value) {
    setInputs((inputs) => ({ ...inputs, email: value }));
  }

  async function handleSubmit(e) {
    if (!email) {
      showError(isEn ? 'Please enter your email address.' : t('请输入邮箱地址'));
      return;
    }
    setLoading(true);
    try {
      const outcome = await executeWithCaptchaFallback({
        status,
        captchaState,
        lang: i18n?.language,
        sendRequest: (query) =>
          API.get(
            appendCaptchaQuery(
              `/api/reset_password?email=${encodeURIComponent(email)}`,
              query,
            ),
          ),
      });
      if (outcome.captchaFailed) {
        if (!outcome.captcha.cancelled) {
          (outcome.captcha.info ? showInfo : showError)(
            outcome.captcha.info
              ? t(outcome.captcha.message)
              : outcome.captcha.message,
          );
        }
        return;
      }
      const { success, message } = outcome.res.data;
      if (success) {
        setDisableButton(true);
        showSuccess(isEn ? 'Reset link sent. Please check your inbox.' : t('重置邮件发送成功，请检查邮箱！'));
        setInputs({ ...inputs, email: '' });
      } else {
        showError(message);
      }
    } catch (error) {
      setDisableButton(false);
      showError(
        extractAuthErrorMessage(error, {
          fallback: isEn ? 'Failed to send reset link. Please try again.' : t('发送失败，请重试'),
        }),
      );
    } finally {
      setLoading(false);
    }
  }

  const form = (
    <div className='global-auth-render flex flex-col items-center'>
      <div className='global-auth-form-inner w-full max-w-md'>
        <div className='global-auth-inline-brand flex items-center justify-center mb-6 gap-2'>
          <img src={logo} alt={t('Logo')} className='h-10 rounded-full' />
          <Title heading={3} className='!text-gray-800'>
            {systemName}
          </Title>
        </div>
        <Card className='global-auth-card border-0 !rounded-2xl overflow-hidden'>
          <div className='global-auth-card-title flex justify-center pt-6 pb-2'>
            <Title heading={3} className='text-gray-800 dark:text-gray-200'>
              {isEn ? 'Reset password' : globalSite ? '重置密码' : t('密码重置')}
            </Title>
          </div>
          <div className='px-2 py-8'>
            <Form className='space-y-3'>
              <Form.Input
                field='email'
                label={isEn ? 'Email' : globalSite ? '邮箱' : t('邮箱')}
                placeholder={
                  isEn
                    ? 'Email address used for sign-up'
                    : globalSite
                      ? '注册时使用的邮箱'
                      : t('请输入您的邮箱地址')
                }
                name='email'
                value={email}
                onChange={handleChange}
                prefix={<IconMail />}
              />
              <div className='space-y-2 pt-2'>
                <Button
                  theme='solid'
                  className='w-full !rounded-full'
                  type='primary'
                  htmlType='submit'
                  onClick={handleSubmit}
                  loading={loading}
                  disabled={disableButton}
                >
                  {disableButton
                    ? `${isEn ? 'Retry' : globalSite ? '重试' : t('重试')} (${countdown})`
                    : isEn
                      ? 'Send reset link'
                      : globalSite
                        ? '发送重置链接'
                        : t('提交')}
                </Button>
              </div>
            </Form>
            <div className='mt-6 text-center text-sm'>
              <Text>
                {isEn ? 'Remember your password?' : globalSite ? '想起密码了？' : t('想起来了？')}{' '}
                <Link
                  to='/login'
                  className='text-blue-600 hover:text-blue-800 font-medium'
                >
                  {isEn ? 'Sign in' : globalSite ? '登录' : t('登录')}
                </Link>
              </Text>
            </div>
          </div>
        </Card>
        {showTurnstile && (
          <div className='flex justify-center mt-6'>
            <Turnstile
              key={turnstileWidgetKey}
              sitekey={turnstileSiteKey}
              retry={turnstileRetry}
              onVerify={onTurnstileVerify}
              onError={onTurnstileError}
              onExpire={onTurnstileExpire}
              onTimeout={onTurnstileError}
              onUnsupported={onTurnstileError}
              onBeforeInteractive={onTurnstileBeforeInteractive}
            />
          </div>
        )}
      </div>
    </div>
  );

  if (globalSite) return <GlobalAuthFrame mode='reset'>{form}</GlobalAuthFrame>;

  return (
    <div className='relative overflow-hidden bg-gray-100 flex items-center justify-center py-12 px-4 sm:px-6 lg:px-8'>
      <div
        className='blur-ball blur-ball-indigo'
        style={{ top: '-80px', right: '-80px', transform: 'none' }}
      />
      <div
        className='blur-ball blur-ball-teal'
        style={{ top: '50%', left: '-120px' }}
      />
      <div className='w-full max-w-sm mt-[60px]'>{form}</div>
    </div>
  );
};

export default PasswordResetForm;
