import { API } from './runtime';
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
import { copy } from '../../../helpers/utils';
import { showError } from '../../../helpers/utils';
import { showNotice } from '../../../helpers/utils';
import { getLogo } from '../../../helpers/utils';
import { getSystemName } from '../../../helpers/utils';
import { useSearchParams, Link } from 'react-router-dom';
import { Button, Card, Form, Typography, Banner } from '@douyinfe/semi-ui';
import { IconMail, IconLock, IconCopy } from '@douyinfe/semi-icons';
import { useTranslation } from 'react-i18next';
import { isGlobalSiteHost } from './site-context';
import { isBeefTVGlobalHost } from '../../../helpers/site-brand';

import GlobalAuthFrame from './GlobalAuthFrame';
import { extractAuthErrorMessage } from '../../../helpers/auth-error';

const { Text, Title } = Typography;

const PasswordResetConfirm = () => {
  const globalSite = isGlobalSiteHost();
  const isEn = isBeefTVGlobalHost();
  const { t } = useTranslation();
  const [inputs, setInputs] = useState({
    email: '',
    token: '',
  });
  const { email, token } = inputs;
  const isValidResetLink = email && token;

  const [loading, setLoading] = useState(false);
  const [disableButton, setDisableButton] = useState(false);
  const [countdown, setCountdown] = useState(30);
  const [newPassword, setNewPassword] = useState('');
  const [searchParams, setSearchParams] = useSearchParams();
  const [formApi, setFormApi] = useState(null);

  const logo = getLogo();
  const systemName = getSystemName();

  useEffect(() => {
    let token = searchParams.get('token');
    let email = searchParams.get('email');
    setInputs({
      token: token || '',
      email: email || '',
    });
    if (formApi) {
      formApi.setValues({
        email: email || '',
        newPassword: newPassword || '',
      });
    }
  }, [searchParams, newPassword, formApi]);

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

  async function handleSubmit(e) {
    if (!email || !token) {
      showError(isEn ? 'Invalid reset link. Please request a new password reset.' : t('无效的重置链接，请重新发起密码重置请求'));
      return;
    }
    setDisableButton(true);
    setLoading(true);
    try {
      const res = await API.post(`/api/user/reset`, {
        email,
        token,
      });
      const { success, message } = res.data;
      if (success) {
        let password = res.data.data;
        setNewPassword(password);
        await copy(password);
        showNotice(`${isEn ? 'Password reset and copied to clipboard:' : t('密码已重置并已复制到剪贴板：')} ${password}`);
      } else {
        setDisableButton(false);
        showError(message);
      }
    } catch (error) {
      setDisableButton(false);
      showError(
        extractAuthErrorMessage(error, {
          fallback: isEn ? 'Reset failed. Please try again.' : t('重置失败，请重试'),
        }),
      );
    } finally {
      setLoading(false);
    }
  }

  const content = (
    <div
      className={
        globalSite
          ? 'global-auth-confirm-form'
          : 'relative overflow-hidden bg-gray-100 flex items-center justify-center py-12 px-4 sm:px-6 lg:px-8'
      }
    >
      {/* 背景模糊晕染球 */}
      <div
        className={globalSite ? 'hidden' : 'blur-ball blur-ball-indigo'}
        style={{ top: '-80px', right: '-80px', transform: 'none' }}
      />
      <div
        className={globalSite ? 'hidden' : 'blur-ball blur-ball-teal'}
        style={{ top: '50%', left: '-120px' }}
      />
      <div className={globalSite ? 'w-full' : 'w-full max-w-sm mt-[60px]'}>
        <div className='flex flex-col items-center'>
          <div className='w-full max-w-md'>
            <div
              className={
                globalSite
                  ? 'hidden'
                  : 'flex items-center justify-center mb-6 gap-2'
              }
            >
              <img src={logo} alt={t('Logo')} className='h-10 rounded-full' />
              <Title heading={3} className='!text-gray-800'>
                {systemName}
              </Title>
            </div>

            <Card className='border-0 !rounded-2xl overflow-hidden'>
              <div className='flex justify-center pt-6 pb-2'>
                <Title heading={3} className='text-gray-800 dark:text-gray-200'>
                  {isEn ? 'Confirm password reset' : globalSite ? '确认重置密码' : t('密码重置确认')}
                </Title>
              </div>
              <div className='px-2 py-8'>
                {!isValidResetLink && (
                  <Banner
                    type='danger'
                    description={isEn ? 'Invalid reset link. Please request a new password reset.' : t('无效的重置链接，请重新发起密码重置请求')}
                    className='mb-4 !rounded-lg'
                    closeIcon={null}
                  />
                )}
                <Form
                  getFormApi={(api) => setFormApi(api)}
                  initValues={{
                    email: email || '',
                    newPassword: newPassword || '',
                  }}
                  className='space-y-4'
                >
                  <Form.Input
                    field='email'
                    label={isEn ? 'Email' : t('邮箱')}
                    name='email'
                    disabled={true}
                    prefix={<IconMail />}
                    placeholder={email ? '' : (isEn ? 'Loading email...' : t('等待获取邮箱信息...'))}
                  />

                  {newPassword && (
                    <Form.Input
                      field='newPassword'
                      label={isEn ? 'New password' : t('新密码')}
                      name='newPassword'
                      disabled={true}
                      prefix={<IconLock />}
                      suffix={
                        <Button
                          icon={<IconCopy />}
                          type='tertiary'
                          theme='borderless'
                          onClick={async () => {
                            await copy(newPassword);
                            showNotice(
                              `${isEn ? 'Password copied to clipboard:' : t('密码已复制到剪贴板：')} ${newPassword}`,
                            );
                          }}
                        >
                          {isEn ? 'Copy' : t('复制')}
                        </Button>
                      }
                    />
                  )}

                  <div className='space-y-2 pt-2'>
                    <Button
                      theme='solid'
                      className='w-full !rounded-full'
                      type='primary'
                      htmlType='submit'
                      onClick={handleSubmit}
                      loading={loading}
                      disabled={
                        disableButton || newPassword || !isValidResetLink
                      }
                    >
                      {newPassword
                        ? (isEn ? 'Password reset complete' : t('密码重置完成'))
                        : (isEn ? 'Confirm password reset' : t('确认重置密码'))}
                    </Button>
                  </div>
                </Form>

                <div className='mt-6 text-center text-sm'>
                  <Text>
                    <Link
                      to='/login'
                      className='text-blue-600 hover:text-blue-800 font-medium'
                    >
                      {isEn ? 'Back to sign in' : t('返回登录')}
                    </Link>
                  </Text>
                </div>
              </div>
            </Card>
          </div>
        </div>
      </div>
    </div>
  );
  return globalSite ? (
    <GlobalAuthFrame mode='confirm'>{content}</GlobalAuthFrame>
  ) : (
    content
  );
};

export default PasswordResetConfirm;
