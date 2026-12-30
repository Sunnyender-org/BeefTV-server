import React from 'react';
import { Link } from 'react-router-dom';
import GlobalBrandMark, { BrandHomeLink } from '../EnterpriseBrandMark';
import { isBeefTVGlobalHost, isBeefTVSite, siteBrand } from '../../../helpers/site-brand';
import EnterpriseAuthHero from './EnterpriseAuthHero';
import '../enterprise-auth.css';

const CONTENT = {
  confirm: { title: '重置密码' },
  login: { title: '登录你的 API 工作台' },
  register: {
    title: '从一个账号开始',
    body: '创建账号后，即可管理 API 密钥和用量。',
  },
  reset: {
    title: '回到你的工作台',
    body: '使用账号邮箱找回密码，已有 API 密钥不受影响。',
  },
  consent: {
    title: '连接 BeefTV',
    body: '确认后，BeefTV 将使用当前企业账号调用模型。',
  },
  auth: {
    title: '先登录企业账号',
    body: '登录或注册后，再确认这次 BeefTV 连接。',
  },
};

const CONTENT_EN = {
  confirm: { title: 'Reset password' },
  login: { title: 'Sign in to BeefTV' },
  register: {
    title: 'Create your BeefTV account',
    body: 'Sign in to sync your cloud canvas and create across web and desktop.',
  },
  reset: {
    title: 'Reset your BeefTV password',
    body: 'Use your account email to receive a password reset link.',
  },
  consent: {
    title: 'Connect BeefTV',
    body: 'Confirm to continue with your current BeefTV account.',
  },
  auth: {
    title: 'Sign in to BeefTV first',
    body: 'Sign in or create an account to confirm this connection.',
  },
};

const GlobalAuthFrame = ({
  mode = 'login',
  title,
  body,
  heroVariant = 'default',
  children,
}) => {
  const isEn = isBeefTVGlobalHost();
  const tvContent = {
    login: { title: '登录 BeefTV' },
    register: {
      title: '创建 BeefTV 账号',
      body: '登录后连接桌面端，开始创作。',
    },
    reset: { title: '找回 BeefTV 密码', body: '使用账号邮箱重置密码。' },
    auth: { title: '先登录 BeefTV', body: '登录或注册后，确认连接桌面端。' },
    consent: {
      title: '连接 BeefTV',
      body: '确认后即可在桌面端使用当前账号创作。',
    },
  };
  const content = isEn
    ? CONTENT_EN[mode] || CONTENT_EN.login
    : (isBeefTVSite() && tvContent[mode]) || CONTENT[mode] || CONTENT.login;
  const heading = title || content.title;
  const lead = body === undefined ? content.body : body;

  return (
    <div
      className={`enterprise-auth${
        heroVariant === 'web' ? ' is-web-oauth' : ''
      }`}
    >
      <EnterpriseAuthHero variant={heroVariant} />
      <section
        className='enterprise-auth-panel'
        aria-labelledby='enterprise-auth-title'
      >
        <div className='enterprise-auth-panel-inner'>
          <BrandHomeLink
            className='enterprise-auth-home'
            aria-label={isEn ? `${siteBrand().name} Home` : `${siteBrand().name} 首页`}
          >
            <GlobalBrandMark />
          </BrandHomeLink>
          <h1 id='enterprise-auth-title'>{heading}</h1>
          {lead ? <p className='enterprise-auth-lead'>{lead}</p> : null}
          <div className='enterprise-auth-form'>{children}</div>
          <p className='enterprise-auth-source'>
            <a
              href='https://github.com/Sunnyender-org/BeefTV-server'
              target='_blank'
              rel='noopener noreferrer'
            >
              {isEn ? 'Server source (AGPL-3.0)' : '服务端开源代码 (AGPL-3.0)'}
            </a>
            {' · Based on '}
            <a
              href='https://github.com/QuantumNous/new-api'
              target='_blank'
              rel='noopener noreferrer'
            >
              New API
            </a>
          </p>
        </div>
      </section>
    </div>
  );
};

export default GlobalAuthFrame;
