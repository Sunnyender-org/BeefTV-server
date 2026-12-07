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
import { Input, InputNumber } from '@douyinfe/semi-ui';
import { useTranslation } from 'react-i18next';
import { resolveImageTierGrid } from '../image-tier-pricing';
import './image-tier-matrix.css';

export default function ImageTierMatrixEditor({
  group,
  getValue,
  onChange,
  isChanged = () => false,
  isInvalid = () => false,
  allowCreateTier = false,
  fallbackKey = null,
  currencyPrefix = '¥',
  unitText = '',
  referenceUnitText = '',
  fallbackUnitText = '',
  disabled = false,
  inputMode = 'number',
  precision,
  min = 0,
}) {
  const { t } = useTranslation();
  if (!group) return null;

  const qualityLabels = {
    low: t('低'),
    medium: t('中'),
    high: t('高'),
    xhigh: t('超高'),
    max: t('极致'),
    standard: t('标准'),
    layers: t('分层'),
  };
  const headerLabel = group.family === 'seedream' ? t('模式') : t('质量');
  const grid = allowCreateTier
    ? resolveImageTierGrid(group)
    : { qualities: group.qualities, resolutions: group.resolutions };
  const resolvedUnit = unitText || t('元 / 张');
  const resolvedRefUnit = referenceUnitText || resolvedUnit;
  const resolvedFallbackUnit = fallbackUnitText || t('元 / 次');
  const effectiveReferenceKey =
    group.referenceKey ||
    (allowCreateTier ? `${group.baseName}/reference` : null);
  const effectiveFallbackKey = group.baseKey || fallbackKey;

  const renderInput = (key, configured = true) => {
    const value = getValue(key);
    const changed = isChanged(key);
    const invalid =
      configured || (value !== undefined && value !== '')
        ? isInvalid(key)
        : false;
    const cellClass = [
      'itm-input-wrap',
      changed ? 'itm-changed' : '',
      invalid ? 'itm-invalid' : '',
    ]
      .filter(Boolean)
      .join(' ');
    const placeholder = configured ? '' : t('未配置');

    if (inputMode === 'string') {
      return (
        <div className={cellClass}>
          <Input
            aria-label={key}
            size='small'
            prefix={currencyPrefix}
            placeholder={placeholder}
            value={value ?? ''}
            disabled={disabled}
            inputMode='decimal'
            validateStatus={invalid ? 'error' : 'default'}
            onChange={(nextValue) => onChange(key, nextValue)}
          />
        </div>
      );
    }

    return (
      <div className={cellClass}>
        <InputNumber
          aria-label={key}
          size='small'
          prefix={currencyPrefix}
          placeholder={placeholder}
          min={min}
          precision={precision}
          hideButtons
          disabled={disabled}
          value={value}
          validateStatus={invalid ? 'error' : 'default'}
          onChange={(nextValue) => onChange(key, nextValue)}
        />
      </div>
    );
  };

  return (
    <div className='itm-root'>
      <div className='itm-caption'>
        <span>
          {t('每张输出图像')} · {resolvedUnit}
        </span>
      </div>
      <div className='itm-table-scroll'>
        <table className='itm-table'>
          <thead>
            <tr>
              <th scope='col'>{headerLabel}</th>
              {grid.resolutions.map((resolution) => (
                <th scope='col' key={resolution}>
                  {resolution}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {grid.qualities.map((quality) => (
              <tr key={quality}>
                <th scope='row'>
                  <span className='itm-quality-label'>
                    {qualityLabels[quality] || quality}
                  </span>
                  <small>{quality}</small>
                </th>
                {grid.resolutions.map((resolution) => {
                  const configuredKey = group.tierKeys[quality]?.[resolution];
                  if (!configuredKey && !allowCreateTier) {
                    return (
                      <td key={resolution} className='itm-unconfigured'>
                        {t('未配置')}
                      </td>
                    );
                  }
                  const key =
                    configuredKey ||
                    `${group.baseName}/${quality}/${resolution}`;
                  return (
                    <td key={resolution}>
                      {renderInput(key, Boolean(configuredKey))}
                    </td>
                  );
                })}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {(effectiveReferenceKey || effectiveFallbackKey) && (
        <div className='itm-extras'>
          {effectiveReferenceKey && (
            <label className='itm-extra-field'>
              <span className='itm-extra-label'>
                <span>{t('每张参考图或蒙版')}</span>
                <small>{effectiveReferenceKey}</small>
              </span>
              <div className='itm-extra-control'>
                {renderInput(
                  effectiveReferenceKey,
                  Boolean(group.referenceKey),
                )}
                <small>{resolvedRefUnit}</small>
              </div>
            </label>
          )}
          {effectiveFallbackKey && (
            <label className='itm-extra-field'>
              <span className='itm-extra-label'>
                <span>{t('默认兜底单价')}</span>
                <small>
                  {t('裸键')} {effectiveFallbackKey}
                </small>
              </span>
              <div className='itm-extra-control'>
                {renderInput(effectiveFallbackKey, Boolean(group.baseKey))}
                <small>{resolvedFallbackUnit}</small>
              </div>
            </label>
          )}
        </div>
      )}
    </div>
  );
}
