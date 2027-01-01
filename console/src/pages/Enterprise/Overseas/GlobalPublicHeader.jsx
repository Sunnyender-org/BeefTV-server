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

import React, { useEffect, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { enterpriseDocsOrigin } from './site-context';
import { Menu, X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import './enterprise-public-header.css';
import GlobalBrandMark, { BrandHomeLink } from '../EnterpriseBrandMark.jsx';
import { beefTVDocsUrl, isBeefTVGlobalHost, isBeefTVSite, siteBrand } from '../../../helpers/site-brand';
import '../../../components/layout/GlobalPublicHeader.css';

export const GLOBAL_PUBLIC_HEADER_COPY = {
  brandHome: 'BeefTV 首页',
  brand: 'BeefTV',
  primaryNavigation: '主导航',
  pricing: '模型与价格',
  docs: '开发文档',
  status: '服务状态',
  getStarted: '开始接入',
};

export const GLOBAL_PUBLIC_NAV_LINKS = [
  {
    text: GLOBAL_PUBLIC_HEADER_COPY.pricing,
    itemKey: 'pricing',
    to: '/pricing',
  },
  {
    text: GLOBAL_PUBLIC_HEADER_COPY.docs,
    itemKey: 'docs',
    to: `${enterpriseDocsOrigin()}/docs/quickstart`,
  },
  {
    text: GLOBAL_PUBLIC_HEADER_COPY.status,
    itemKey: 'status',
    to: '/status',
  },
];

const NAV_ITEMS = GLOBAL_PUBLIC_NAV_LINKS.map((item) => ({
  key: item.itemKey,
  href: item.to,
  label: item.text,
}));

export function currentGlobalPublicNav(pathname = '') {
  if (pathname === '/pricing') return 'pricing';
  if (pathname === '/docs' || pathname.startsWith('/docs/')) return 'docs';
  if (pathname === '/status') return 'status';
  return '';
}

export default function GlobalPublicHeader({ pathname = '' }) {
  const active = currentGlobalPublicNav(pathname);
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const toggle = useRef(null);
  useEffect(() => {
    if (!open) return;
    const escape = (event) => {
      if (event.key === 'Escape') {
        setOpen(false);
        toggle.current?.focus();
      }
    };
    document.addEventListener('keydown', escape);
    return () => document.removeEventListener('keydown', escape);
  }, [open]);

  return (
    <header className='global-public-header enterprise-public-header'>
      <BrandHomeLink
        className='global-public-header-brand'
        aria-label={
          isBeefTVGlobalHost()
            ? `${siteBrand().name} Home`
            : `${siteBrand().name} 首页`
        }
      >
        <GlobalBrandMark />
        <span>{siteBrand().name}</span>
      </BrandHomeLink>
      <button
        ref={toggle}
        type='button'
        className='enterprise-public-menu'
        aria-label={t('主导航')}
        aria-expanded={open}
        aria-controls='enterprise-public-links'
        onClick={() => setOpen(!open)}
      >
        {open ? <X size={20} /> : <Menu size={20} />}
      </button>
      <nav
        id='enterprise-public-links'
        className={'global-public-header-links' + (open ? ' is-open' : '')}
        aria-label={t(GLOBAL_PUBLIC_HEADER_COPY.primaryNavigation)}
      >
        {(isBeefTVSite()
          ? [
              { key: 'pricing', href: '/pricing', label: '模型与价格' },
              {
                key: 'docs',
                href: beefTVDocsUrl(),
                label: '用户指南',
              },
              ...(!isBeefTVGlobalHost()
                ? [{ key: 'help', href: '/help', label: '使用帮助' }]
                : []),
            ]
          : NAV_ITEMS
        ).map((item) => {
          const internal = item.href.startsWith('/') && item.key !== 'help';
          const NavLink = internal ? Link : 'a';
          return (
            <NavLink
              key={item.key}
              onClick={() => setOpen(false)}
              {...(internal
                ? { to: item.href }
                : {
                    href: item.href,
                    ...(item.key === 'docs'
                      ? { target: '_blank', rel: 'noopener noreferrer' }
                      : {}),
                  })}
              aria-current={active === item.key ? 'page' : undefined}
            >
              {t(item.label)}
            </NavLink>
          );
        })}
      </nav>
      <Link className='global-public-header-cta' to='/console'>
        {isBeefTVSite() ? t('我的账号') : t(GLOBAL_PUBLIC_HEADER_COPY.getStarted)}
      </Link>
    </header>
  );
}
