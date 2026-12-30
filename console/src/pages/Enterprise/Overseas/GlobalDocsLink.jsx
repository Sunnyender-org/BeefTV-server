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
import { useTranslation } from 'react-i18next';
import { BookOpen, CircleHelp } from 'lucide-react';
import { enterpriseDocsOrigin } from './site-context';
import { beefTVDocsUrl, isBeefTVGlobalHost, isBeefTVSite } from '../../../helpers/site-brand';

const COPY = { label: '开发文档' };

export default function GlobalDocsLink({ onNavigate, hostname }) {
  const { t } = useTranslation();
  if (isBeefTVSite(hostname)) {
    const isGlobal = isBeefTVGlobalHost(hostname);
    return (
      <>
        <a
          className='global-sidebar-docs'
          href={beefTVDocsUrl(hostname)}
          target='_blank'
          rel='noopener noreferrer'
          onClick={onNavigate}
        >
          <BookOpen size={22} aria-hidden='true' />
          <span>{t('官方文档')}</span>
        </a>
        {!isGlobal && (
          <a
            className='global-sidebar-docs'
            href='/help/videos/'
            onClick={onNavigate}
          >
            <CircleHelp size={22} aria-hidden='true' />
            <span>{t('使用教程')}</span>
          </a>
        )}
      </>
    );
  }
  return (
    <a
      className='global-sidebar-docs'
      href={`${enterpriseDocsOrigin(hostname)}/docs/quickstart`}
      target='_blank'
      rel='noopener noreferrer'
      onClick={onNavigate}
    >
      <BookOpen size={22} aria-hidden='true' />
      <span>{COPY.label}</span>
    </a>
  );
}
