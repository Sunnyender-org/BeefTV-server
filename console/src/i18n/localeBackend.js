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

import zhCNTranslation from './locales/zh-CN.json';
import { normalizeLanguage, supportedLanguages } from './language';

const localeLoaders = {
  'zh-TW': () => import('./locales/zh-TW.json'),
  en: () => import('./locales/en.json'),
  fr: () => import('./locales/fr.json'),
  ru: () => import('./locales/ru.json'),
  ja: () => import('./locales/ja.json'),
  vi: () => import('./locales/vi.json'),
};

export const bundledLocaleResources = {
  'zh-CN': zhCNTranslation,
};

export const lazyLocaleCodes = Object.freeze(Object.keys(localeLoaders));

export const loadLocaleNamespace = async (
  language,
  namespace = 'translation',
) => {
  const normalizedLanguage = normalizeLanguage(language);

  if (normalizedLanguage === 'zh-CN') {
    return zhCNTranslation[namespace] ?? zhCNTranslation;
  }

  const loader = localeLoaders[normalizedLanguage];
  if (!loader || !supportedLanguages.includes(normalizedLanguage)) {
    throw new Error(`Unsupported locale: ${language}`);
  }

  const module = await loader();
  const resources = module.default ?? module;
  return resources[namespace] ?? resources;
};

export const lazyLocaleBackend = {
  type: 'backend',
  read(language, namespace) {
    return loadLocaleNamespace(language, namespace);
  },
};
