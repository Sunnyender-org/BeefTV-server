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
import { Button, Input, InputNumber, Select, Tag } from '@douyinfe/semi-ui';
import { IconPlus, IconSave } from '@douyinfe/semi-icons';
import { useTranslation } from 'react-i18next';
import { API, showError, showSuccess } from '../../../helpers';
import {
  EMPTY_REFERENCE_ROW,
  OFFICIAL_USD_REFERENCE_OPTION_KEY,
  OFFICIAL_USD_REFERENCE_UNITS,
  buildOfficialUSDReferenceValue,
  referenceDraftError,
  referenceDraftFromValue,
  referenceDraftNames,
  referenceRowError,
  referenceRowFromEffective,
} from './official-usd-reference-state';

const numberFields = [
  ['input_usd', '输入 USD / 1M'],
  ['output_usd', '输出 USD / 1M'],
  ['cache_read_usd', '缓存读取'],
  ['cache_write_usd', '缓存写入'],
];

// Makes the overseas "Vs official" column writable: the built-in table stays as
// the fallback and every saved entry here adds to or overwrites it, so a new
// model needs a dashboard edit instead of a deploy.
export default function OfficialUSDReferenceSettings({
  options,
  references = {},
  overrides = [],
  inventory = [],
  onSaved,
}) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const [draft, setDraft] = useState({});
  const [newName, setNewName] = useState('');
  const [saving, setSaving] = useState(false);

  const savedValue = options?.[OFFICIAL_USD_REFERENCE_OPTION_KEY];
  useEffect(() => {
    setDraft(referenceDraftFromValue(savedValue));
  }, [savedValue, open]);

  const configured = useMemo(() => referenceDraftNames(draft), [draft]);
  const overrideSet = useMemo(() => new Set(overrides), [overrides]);
  const builtinNames = useMemo(
    () => Object.keys(references).filter((name) => !draft[name]).sort(),
    [references, draft],
  );
  const inventoryNames = useMemo(() => {
    const known = new Set([
      ...Object.keys(references),
      ...inventory.map((item) => item.model_name),
    ]);
    return Array.from(known).filter(Boolean).sort();
  }, [references, inventory]);

  const update = (name, field, value) =>
    setDraft((previous) => ({
      ...previous,
      [name]: { ...(previous[name] || EMPTY_REFERENCE_ROW), [field]: value },
    }));

  const addModel = (name) => {
    const trimmed = String(name || '').trim();
    if (!trimmed) return;
    setDraft((previous) => ({
      ...previous,
      [trimmed]: previous[trimmed] || { ...EMPTY_REFERENCE_ROW },
    }));
    setNewName('');
    setOpen(true);
  };

  const overrideWithBuiltin = (name) =>
    setDraft((previous) => ({
      ...previous,
      [name]: referenceRowFromEffective(references[name]),
    }));

  const remove = (name) =>
    setDraft((previous) => {
      const next = { ...previous };
      delete next[name];
      return next;
    });

  const error = referenceDraftError(draft);
  const dirty =
    buildOfficialUSDReferenceValue(draft) !==
    buildOfficialUSDReferenceValue(referenceDraftFromValue(savedValue));

  const save = async () => {
    setSaving(true);
    try {
      const value = buildOfficialUSDReferenceValue(draft);
      const { data } = await API.put('/api/option/', {
        key: OFFICIAL_USD_REFERENCE_OPTION_KEY,
        value,
      });
      if (!data?.success)
        throw new Error(data?.message || t('保存失败，请重试'));
      const response = await API.get('/api/option/');
      const actual = response.data?.data?.find(
        (item) => item.key === OFFICIAL_USD_REFERENCE_OPTION_KEY,
      )?.value;
      if (!response.data?.success) throw new Error(t('保存后读取失败，请刷新核对'));
      const intended = referenceDraftFromValue(value);
      const stored = referenceDraftFromValue(actual);
      if (
        JSON.stringify(referenceDraftNames(intended)) !==
        JSON.stringify(referenceDraftNames(stored))
      )
        throw new Error(t('参考价已发生变化，请刷新核对'));
      setDraft(stored);
      showSuccess(t('官方参考价已保存'));
      await onSaved?.();
    } catch (e) {
      showError(e.message);
    } finally {
      setSaving(false);
    }
  };

  return (
    <section className='gpb-references'>
      <header className='gpb-references-header'>
        <div>
          <h3>{t('官方价参考（美元）')}</h3>
          <p>
            {t(
              '内置 {{builtin}} 条，配置 {{configured}} 条。保存后立即用于海外价格页的官方价对比列，无需发布。',
              { builtin: Object.keys(references).length, configured: configured.length },
            )}
          </p>
        </div>
        <div className='gpb-references-actions'>
          <Button size='small' theme='borderless' onClick={() => setOpen(!open)}>
            {open ? t('收起') : t('展开编辑')}
          </Button>
          <Button
            size='small'
            theme='solid'
            type='primary'
            icon={<IconSave />}
            loading={saving}
            disabled={!!error || !dirty}
            onClick={save}
          >
            {t('保存参考价')}
          </Button>
        </div>
      </header>
      {open ? (
        <>
          <div className='gpb-toolbar'>
            <Input
              placeholder={t('输入模型名后添加，例如 gemini-3.7-flash')}
              value={newName}
              onChange={setNewName}
              onEnterPress={() => addModel(newName)}
              showClear
            />
            <Button icon={<IconPlus />} onClick={() => addModel(newName)}>
              {t('添加模型')}
            </Button>
          </div>
          {error ? (
            <div role='alert' className='gpb-error'>
              {error}
            </div>
          ) : null}
          <div className='gpb-list'>
            {configured.length ? (
              configured.map((name) => (
                <article className='gpb-reference-row' key={name}>
                  <div className='gpb-reference-name'>
                    <strong>{name}</strong>
                    <Tag size='small' color={overrideSet.has(name) ? 'blue' : 'green'}>
                      {overrideSet.has(name) ? t('已配置') : t('新增')}
                    </Tag>
                  </div>
                  <div className='gpb-reference-fields'>
                    {numberFields.map(([field, label]) => (
                      <label key={field}>
                        {t(label)}
                        <InputNumber
                          size='small'
                          min={0}
                          precision={6}
                          value={draft[name][field]}
                          onChange={(value) => update(name, field, value)}
                        />
                      </label>
                    ))}
                    <label>
                      {t('固定价 / 每秒或每张')}
                      <InputNumber
                        size='small'
                        min={0}
                        precision={6}
                        value={draft[name].per_request_usd}
                        onChange={(value) =>
                          update(name, 'per_request_usd', value)
                        }
                      />
                    </label>
                    <label>
                      {t('计价单位')}
                      <Select
                        size='small'
                        value={draft[name].unit}
                        onChange={(value) => update(name, 'unit', value)}
                        optionList={[
                          { label: t('不适用'), value: '' },
                          ...OFFICIAL_USD_REFERENCE_UNITS.map((unit) => ({
                            label: unit,
                            value: unit,
                          })),
                        ]}
                      />
                    </label>
                    <label className='gpb-reference-wide'>
                      {t('官方来源链接')}
                      <Input
                        size='small'
                        value={draft[name].source}
                        onChange={(value) => update(name, 'source', value)}
                      />
                    </label>
                    <label className='gpb-reference-wide'>
                      {t('备注（例如促销截止日）')}
                      <Input
                        size='small'
                        value={draft[name].note}
                        onChange={(value) => update(name, 'note', value)}
                      />
                    </label>
                  </div>
                  <div className='gpb-reference-footer'>
                    {referenceRowError(draft[name]) ? (
                      <span className='gpb-reference-invalid'>
                        {t(referenceRowError(draft[name]))}
                      </span>
                    ) : (
                      <span />
                    )}
                    <Button size='small' theme='borderless' type='danger' onClick={() => remove(name)}>
                      {t('移除')}
                    </Button>
                  </div>
                </article>
              ))
            ) : (
              <div className='gpb-empty'>
                {t('还没有配置条目，内置参考价继续生效。')}
              </div>
            )}
          </div>
          {builtinNames.length ? (
            <details className='gpb-builtin'>
              <summary>
                {t('内置参考价 {{count}} 条（展开可覆盖）', {
                  count: builtinNames.length,
                })}
              </summary>
              <div className='gpb-builtin-list'>
                {builtinNames.map((name) => (
                  <div className='gpb-builtin-row' key={name}>
                    <span>{name}</span>
                    <span>
                      {references[name]?.per_request_usd != null
                        ? `${references[name].per_request_usd} / ${references[name].unit || t('次')}`
                        : `${references[name]?.input_usd ?? '—'} / ${references[name]?.output_usd ?? '—'}`}
                    </span>
                    <Button size='small' theme='borderless' onClick={() => overrideWithBuiltin(name)}>
                      {t('覆盖')}
                    </Button>
                  </div>
                ))}
              </div>
            </details>
          ) : null}
        </>
      ) : null}
    </section>
  );
}
