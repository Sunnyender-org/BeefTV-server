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

import i18n from 'i18next';
import { initReactI18next } from 'react-i18next';
import LanguageDetector from 'i18next-browser-languagedetector';

import { supportedLanguages } from './language';
import { bundledLocaleResources, lazyLocaleBackend } from './localeBackend';
import { isGlobalSiteHost } from '../helpers/site-context';

const globalSite = typeof window !== 'undefined' && isGlobalSiteHost();

export const i18nReady = i18n
  .use(LanguageDetector)
  .use(lazyLocaleBackend)
  .use(initReactI18next)
  .init({
    lng: globalSite ? 'en' : undefined,
    load: 'currentOnly',
    supportedLngs: globalSite ? ['en'] : supportedLanguages,
    partialBundledLanguages: true,
    resources: bundledLocaleResources,
    fallbackLng: globalSite ? 'en' : 'zh-CN',
    // Empty translations should fall back to the next language in
    // `fallbackLng` instead of rendering as blank. Our i18n:extract
    // workflow seeds untranslated locale entries as "" and we rely on
    // zh-CN's source-string fallback — without this flag, every new
    // string would render blank in en/fr/ja/ru/vi until manually
    // translated. Pre-existing keys are mostly populated, but new
    // additions land empty.
    returnEmptyString: false,
    nsSeparator: false,
    interpolation: {
      escapeValue: false,
    },
  });

if (typeof window !== 'undefined') {
  window.__i18n = i18n;

  const syncDocumentLanguage = (language) => {
    const normalized = String(language || '').trim();
    document.documentElement.lang = globalSite ? 'en' : normalized || 'zh-CN';
  };
  i18n.on('languageChanged', syncDocumentLanguage);
  i18nReady.then(() => syncDocumentLanguage(i18n.resolvedLanguage));
}

export default i18n;
