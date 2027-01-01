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

import React from 'react';
import EnterpriseContact from './EnterpriseContact';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import GlobalBrandMark, { BrandHomeLink } from './EnterpriseBrandMark';
import { beefTVDocsUrl, isBeefTVCNHost, isBeefTVGlobalHost, isBeefTVSite, siteBrand } from '../../helpers/site-brand';
import './enterprise-footer.css';
import { enterpriseDocsOrigin } from './Overseas/site-context';

const NAV = [
  { to: '/pricing', label: '模型与价格' },
  { to: '/docs/quickstart', label: '开发文档' },
  { to: '/status', label: '服务状态' },
  { to: '/console', label: '控制台' },
];

export default function EnterpriseFooter() {
  const { t } = useTranslation();

  return (
    <footer className='ent-footer'>
      <div className='ent-footer-inner'>
        <div className='ent-footer-main'>
          <div className='ent-footer-identity'>
            <BrandHomeLink className='ent-footer-brand'>
              <GlobalBrandMark />
              <strong>{siteBrand().name}</strong>
            </BrandHomeLink>
            <EnterpriseContact />
          </div>
          <nav aria-label={t('页脚导航')}>
            {(isBeefTVSite()
              ? [
                  { to: '/pricing', label: '模型与价格' },
                  {
                    to: beefTVDocsUrl(),
                    label: '用户指南',
                  },
                  ...(!isBeefTVGlobalHost()
                    ? [{ to: '/help', label: '使用帮助' }]
                    : []),
                  { to: '/console', label: '我的账号' },
                ]
              : NAV
            ).map((item) =>
              item.to === '/help' ? (
                <a key={item.to} href={item.to}>
                  {t(item.label)}
                </a>
              ) : item.to.startsWith('https://') ? (
                <a
                  key={item.to}
                  href={item.to}
                  target='_blank'
                  rel='noopener noreferrer'
                >
                  {t(item.label)}
                </a>
              ) : item.to.startsWith('/docs') ? (
                <a
                  key={item.to}
                  href={`${enterpriseDocsOrigin()}${item.to}`}
                  target='_blank'
                  rel='noopener noreferrer'
                >
                  {t(item.label)}
                </a>
              ) : (
                <Link key={item.to} to={item.to}>
                  {t(item.label)}
                </Link>
              ),
            )}
          </nav>
        </div>
        <div className='ent-footer-bottom'>
          <span>
            © {isBeefTVCNHost() ? '上海博文思智能科技有限公司' : siteBrand().name}
          </span>
          <span>
            {isBeefTVSite() ? (
              <>
                <a
                  href='https://github.com/Sunnyender-org/BeefTV-server'
                  target='_blank'
                  rel='noopener noreferrer'
                >
                  {t('服务端开源代码')} (AGPL-3.0)
                </a>
                {' · '}
              </>
            ) : null}
            {t('Based on ')}
            <a
              href='https://github.com/QuantumNous/new-api'
              target='_blank'
              rel='noopener noreferrer'
            >
              {t('New API')}
            </a>
            {t(' by ')}
            <a
              href='https://github.com/QuantumNous'
              target='_blank'
              rel='noopener noreferrer'
            >
              {t('QuantumNous')}
            </a>
            {t('.')}
          </span>
          <nav aria-label={t('条款')}>
            {isBeefTVCNHost() ? (
              <a
                href='https://beian.miit.gov.cn/'
                target='_blank'
                rel='noopener noreferrer'
              >
                沪ICP备2026063390号-1
              </a>
            ) : null}
            <Link to={isBeefTVSite() ? '/user-agreement' : '/terms'}>
              {t('服务条款')}
            </Link>
            <Link to={isBeefTVSite() ? '/privacy-policy' : '/privacy'}>
              {t('隐私说明')}
            </Link>
          </nav>
        </div>
      </div>
    </footer>
  );
}
