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

import React, { useEffect, useId, useRef, useState } from 'react';
import { MessageCircle, X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { siteBrand } from '../../helpers/site-brand';
import './enterprise-contact.css';

export default function EnterpriseContact({
  className = 'ent-footer-contact',
}) {
  const { t } = useTranslation();
  const [contactOpen, setContactOpen] = useState(false);
  const dialogRef = useRef(null);
  const contactTitleId = useId();
  const contactDescriptionId = useId();

  useEffect(() => {
    if (!contactOpen) return;
    const dialog = dialogRef.current;
    const previousOverflow = document.body.style.overflow;
    dialog.showModal();
    document.body.style.overflow = 'hidden';
    return () => {
      dialog.close();
      document.body.style.overflow = previousOverflow;
    };
  }, [contactOpen]);

  return (
    <>
      <button
        className={`ent-contact-trigger ${className}`}
        type='button'
        aria-haspopup='dialog'
        aria-label={t('联系我们')}
        onClick={() => setContactOpen(true)}
      >
        <MessageCircle size={16} aria-hidden='true' />
        <span>{t('联系我们')}</span>
      </button>
      <dialog
        ref={dialogRef}
        className='ent-contact-dialog'
        aria-labelledby={contactTitleId}
        aria-describedby={contactDescriptionId}
        onClose={() => setContactOpen(false)}
        onClick={(event) => {
          if (event.target === event.currentTarget) dialogRef.current.close();
        }}
      >
        <div className='ent-contact-content'>
          <header className='ent-contact-header'>
            <h2 id={contactTitleId}>{t('联系我们')}</h2>
            <button
              className='ent-contact-close'
              type='button'
              aria-label={t('关闭')}
              autoFocus
              onClick={() => dialogRef.current.close()}
            >
              <X size={20} aria-hidden='true' />
            </button>
          </header>
          <p id={contactDescriptionId}>
            {t('扫码添加 Lucas，备注 BeefTV')}
          </p>
          {contactOpen && (
            <img
              className='ent-contact-qr'
              src='/account-ui/enterprise/lucas-wecom-qr.jpg'
              alt={t('Lucas 的企业微信二维码')}
              width='982'
              height='984'
            />
          )}
          <a
            className='ent-contact-save'
            href='/account-ui/enterprise/lucas-wecom-qr.jpg'
            download={`${siteBrand().name}-Lucas-WeCom.jpg`}
          >
            {t('保存二维码')}
          </a>
          <p className='ent-contact-hint'>
            {t('手机上可保存图片，在微信扫一扫中从相册识别。')}
          </p>
        </div>
      </dialog>
    </>
  );
}
