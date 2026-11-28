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

import React, { useEffect, useMemo, useState } from 'react';
import { Button, Input, InputNumber, Spin } from '@douyinfe/semi-ui';
import { IconDelete, IconPlus } from '@douyinfe/semi-icons';
import { useTranslation } from 'react-i18next';
import {
  API,
  formatContextThreshold,
  showError,
  showSuccess,
} from '../../../helpers';

const OPTION_KEY = 'LongContextPriceTier';
const DEFAULT_ROW = {
  threshold_tokens: 272000,
  input_ratio: 2,
  output_ratio: 1.5,
  cache_ratio: 2,
};

const parseObject = (raw) => {
  if (raw && typeof raw === 'object') return raw;
  try {
    return JSON.parse(raw || '{}') || {};
  } catch {
    return {};
  }
};

const rowsFromOption = (raw) =>
  Object.entries(parseObject(raw)).map(([model, tier]) => ({
    model,
    threshold_tokens: Number(tier.threshold_tokens) || 0,
    input_ratio: Number(tier.input_ratio) || 0,
    output_ratio: Number(tier.output_ratio) || 0,
    cache_ratio: Number(tier.cache_ratio) || 0,
    cache_creation_ratio: tier.cache_creation_ratio ?? null,
  }));

const validateRows = (rows, t) => {
  const seen = new Set();
  for (const row of rows) {
    const model = row.model.trim();
    if (!model) return t('模型名称不能为空');
    if (seen.has(model)) return `${t('模型名称重复')}：${model}`;
    seen.add(model);
    if (!(row.threshold_tokens > 0))
      return `${model}：${t('上下文阈值必须大于 0')}`;
    for (const key of [
      'input_ratio',
      'output_ratio',
      'cache_ratio',
      ...(row.cache_creation_ratio == null ? [] : ['cache_creation_ratio']),
    ]) {
      if (!(row[key] > 0)) return `${model}：${t('倍率必须大于 0')}`;
    }
  }
  return null;
};

const usdPerMillion = (ratio) => `$${(Number(ratio) * 2).toFixed(2)}`;

const LongContextTierSettings = ({ options, refresh }) => {
  const { t } = useTranslation();
  const [rows, setRows] = useState(() => rowsFromOption(options?.[OPTION_KEY]));
  const [saving, setSaving] = useState(false);
  const modelRatio = useMemo(
    () => parseObject(options?.ModelRatio),
    [options?.ModelRatio],
  );
  const completionRatio = useMemo(
    () => parseObject(options?.CompletionRatio),
    [options?.CompletionRatio],
  );

  useEffect(() => {
    setRows(rowsFromOption(options?.[OPTION_KEY]));
  }, [options?.[OPTION_KEY]]);

  const updateRow = (index, field, value) => {
    setRows((current) =>
      current.map((row, i) => (i === index ? { ...row, [field]: value } : row)),
    );
  };

  const addRow = () => {
    setRows((current) => [...current, { model: '', ...DEFAULT_ROW }]);
  };

  const removeRow = (index) => {
    setRows((current) => current.filter((_, i) => i !== index));
  };

  const save = async () => {
    const validationError = validateRows(rows, t);
    if (validationError) {
      showError(validationError);
      return;
    }
    const payload = Object.fromEntries(
      rows.map((row) => [
        row.model.trim(),
        {
          threshold_tokens: Math.round(Number(row.threshold_tokens)),
          input_ratio: Number(row.input_ratio),
          output_ratio: Number(row.output_ratio),
          cache_ratio: Number(row.cache_ratio),
          ...(row.cache_creation_ratio == null
            ? {}
            : { cache_creation_ratio: Number(row.cache_creation_ratio) }),
        },
      ]),
    );
    setSaving(true);
    try {
      const response = await API.put('/api/option/', {
        key: OPTION_KEY,
        value: JSON.stringify(payload),
      });
      if (!response?.data?.success) {
        throw new Error(response?.data?.message || t('保存失败'));
      }
      showSuccess(t('长上下文加价已保存'));
      await refresh?.();
    } catch (error) {
      showError(error?.message || t('保存失败'));
    } finally {
      setSaving(false);
    }
  };

  const previewFor = (row) => {
    const base = Number(modelRatio[row.model.trim()]);
    if (!(base > 0)) return null;
    const completion = Number(completionRatio[row.model.trim()]) || 1;
    return {
      input: `${usdPerMillion(base)} → ${usdPerMillion(base * row.input_ratio)}`,
      output: `${usdPerMillion(base * completion)} → ${usdPerMillion(base * completion * row.output_ratio)}`,
    };
  };

  return (
    <Spin spinning={saving}>
      <div className='space-y-4'>
        <div className='rounded-xl border border-semi-color-border bg-semi-color-bg-0 p-4'>
          <h3 className='m-0 text-base font-semibold'>{t('长上下文加价')}</h3>
          <p className='m-0 mt-1 text-sm text-semi-color-text-2'>
            {t(
              '单次请求的输入上下文超过阈值时，整个请求按下面的倍率乘在该模型的基础价上。分组倍率和各价表照常生效；价格页和用量日志按同一规则显示。',
            )}
          </p>
        </div>

        <section className='overflow-hidden rounded-xl border border-semi-color-border bg-semi-color-bg-0'>
          <div className='overflow-x-auto'>
            <table className='w-full min-w-[920px] border-collapse text-sm'>
              <thead className='bg-semi-color-fill-0 text-semi-color-text-2'>
                <tr>
                  <th className='px-4 py-2 text-left font-medium'>
                    {t('模型')}
                  </th>
                  <th className='px-4 py-2 text-left font-medium'>
                    {t('上下文阈值（tokens）')}
                  </th>
                  <th className='px-4 py-2 text-left font-medium'>
                    {t('输入倍率')}
                  </th>
                  <th className='px-4 py-2 text-left font-medium'>
                    {t('补全倍率')}
                  </th>
                  <th className='px-4 py-2 text-left font-medium'>
                    {t('缓存读取')}
                  </th>
                  <th className='px-4 py-2 text-left font-medium'>
                    {t('缓存创建')}
                  </th>
                  <th className='px-4 py-2 text-left font-medium'>
                    {t('按当前模型倍率折算（$ / 1M）')}
                  </th>
                  <th className='px-4 py-2' />
                </tr>
              </thead>
              <tbody>
                {rows.map((row, index) => {
                  const preview = previewFor(row);
                  return (
                    <tr
                      key={index}
                      className='border-t border-semi-color-border align-top'
                    >
                      <td className='px-4 py-3'>
                        <Input
                          value={row.model}
                          placeholder='gpt-6-astra'
                          style={{ minWidth: 200 }}
                          onChange={(value) => updateRow(index, 'model', value)}
                          aria-label={t('模型')}
                        />
                      </td>
                      <td className='px-4 py-3'>
                        <InputNumber
                          min={1}
                          step={1000}
                          value={row.threshold_tokens}
                          onChange={(value) =>
                            updateRow(
                              index,
                              'threshold_tokens',
                              Number(value ?? 0),
                            )
                          }
                          suffix={
                            <span className='pr-2 text-xs text-semi-color-text-2'>
                              {formatContextThreshold(row.threshold_tokens)}
                            </span>
                          }
                          aria-label={t('上下文阈值（tokens）')}
                        />
                      </td>
                      {['input_ratio', 'output_ratio', 'cache_ratio'].map(
                        (key) => (
                          <td key={key} className='px-4 py-3'>
                            <InputNumber
                              min={0.01}
                              max={100}
                              step={0.1}
                              value={row[key]}
                              onChange={(value) =>
                                updateRow(index, key, Number(value ?? 0))
                              }
                              prefix='×'
                              aria-label={key}
                            />
                          </td>
                        ),
                      )}
                      <td className='px-4 py-3'>
                        <InputNumber
                          min={0.01}
                          max={100}
                          step={0.1}
                          value={row.cache_creation_ratio}
                          placeholder={String(row.cache_ratio)}
                          onChange={(value) =>
                            updateRow(
                              index,
                              'cache_creation_ratio',
                              value === '' || value == null
                                ? null
                                : Number(value),
                            )
                          }
                          prefix='×'
                          aria-label={t('缓存创建')}
                        />
                      </td>
                      <td className='px-4 py-3 text-xs leading-6 text-semi-color-text-2 tabular-nums'>
                        {preview ? (
                          <>
                            <div>
                              {t('输入')} {preview.input}
                            </div>
                            <div>
                              {t('补全')} {preview.output}
                            </div>
                          </>
                        ) : (
                          t('该模型尚未配置模型倍率')
                        )}
                      </td>
                      <td className='px-2 py-3 text-right'>
                        <Button
                          type='danger'
                          theme='borderless'
                          icon={<IconDelete />}
                          onClick={() => removeRow(index)}
                          aria-label={t('删除')}
                        />
                      </td>
                    </tr>
                  );
                })}
                {rows.length === 0 ? (
                  <tr className='border-t border-semi-color-border'>
                    <td
                      colSpan={8}
                      className='px-4 py-6 text-center text-sm text-semi-color-text-2'
                    >
                      {t('暂无长上下文加价规则，所有模型按基础价计费。')}
                    </td>
                  </tr>
                ) : null}
              </tbody>
            </table>
          </div>
          <div className='flex items-center justify-between border-t border-semi-color-border p-4'>
            <Button icon={<IconPlus />} onClick={addRow}>
              {t('添加模型')}
            </Button>
            <Button
              theme='solid'
              type='primary'
              onClick={save}
              loading={saving}
            >
              {t('保存长上下文加价')}
            </Button>
          </div>
        </section>
      </div>
    </Spin>
  );
};

export default LongContextTierSettings;
