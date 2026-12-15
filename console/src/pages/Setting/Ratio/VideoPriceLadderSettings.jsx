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
import {
  Banner,
  Button,
  Input,
  InputNumber,
  Select,
  Spin,
  Switch,
  Tag,
} from '@douyinfe/semi-ui';
import { useTranslation } from 'react-i18next';
import { API, showError, showSuccess } from '../../../helpers';
import {
  formatVideoCatalogNavItems,
  sortVideoCatalogRateEntries,
  videoCatalogSaveModels,
} from './video-catalog-editor-state';

const RESOLUTIONS = ['480p', '720p', '768p', '1080p', '2k', '4k'];
const clone = (value) => JSON.parse(JSON.stringify(value));

export default function VideoPriceLadderSettings({
  refresh,
  onOpenEnterpriseVideo,
}) {
  const { t } = useTranslation();
  const [models, setModels] = useState({});
  const [storedModels, setStoredModels] = useState({});
  const [templates, setTemplates] = useState({});
  const [version, setVersion] = useState('');
  const [storageVersion, setStorageVersion] = useState('');
  const [selected, setSelected] = useState('');
  const [draft, setDraft] = useState(null);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [adding, setAdding] = useState(false);
  const [templateKey, setTemplateKey] = useState('seedance');
  const navItems = useMemo(() => formatVideoCatalogNavItems(models), [models]);
  const sortedRates = useMemo(
    () => sortVideoCatalogRateEntries(draft?.pricing?.rates),
    [draft?.pricing?.rates],
  );
  const load = async () => {
    setLoading(true);
    try {
      const { data } = await API.get('/api/option/video-models');
      if (!data.success) throw new Error(data.message);
      setModels(data.data.models);
      setStoredModels(data.data.stored_models || {});
      setTemplates(data.data.templates);
      setVersion(data.data.version);
      setStorageVersion(data.data.storage_version);
      const sorted = formatVideoCatalogNavItems(data.data.models);
      const id =
        selected && data.data.models[selected] ? selected : sorted[0]?.id;
      setSelected(id || '');
      setDraft(id ? clone(data.data.models[id]) : null);
      setAdding(false);
    } catch (error) {
      showError(error.message || t('加载失败'));
    } finally {
      setLoading(false);
    }
  };
  useEffect(() => {
    load();
  }, []);
  const patch = (key, value) => setDraft((old) => ({ ...old, [key]: value }));
  const nested = (key, field, value) =>
    setDraft((old) => ({ ...old, [key]: { ...old[key], [field]: value } }));
  const price = (resolution, field, value) =>
    setDraft((old) => ({
      ...old,
      pricing: {
        ...old.pricing,
        rates: {
          ...old.pricing.rates,
          [resolution]: {
            ...old.pricing.rates[resolution],
            [field]: Number(value ?? 0),
          },
        },
      },
    }));
  const selectModel = (id) => {
    setSelected(id);
    setDraft(clone(models[id]));
    setTemplateKey(models[id]?.payload || 'seedance');
    setAdding(false);
  };
  const selectTemplate = (kind) => {
    const next = clone(templates[kind] || templates['kling-v4']);
    next.id = draft?.id || '';
    next.label = draft?.label || '';
    for (const r of next.resolutions.length
      ? next.resolutions
      : ['480p', '720p', '1080p'])
      next.pricing.rates[r] = { output: 0, reference_video: 0 };
    setTemplateKey(kind);
    setDraft(next);
  };
  const save = async () => {
    if (!draft?.id?.trim() || !draft?.label?.trim())
      return showError(t('请填写模型名称和显示名称'));
    if (adding && models[draft.id]) return showError(t('模型已存在'));
    setSaving(true);
    try {
      const next = videoCatalogSaveModels(storedModels, draft);
      const { data } = await API.put('/api/option/video-models', {
        models: next,
        version,
        storage_version: storageVersion,
      });
      if (!data.success) throw new Error(data.message || t('保存失败'));
      setModels(data.data.models);
      setStoredModels(data.data.stored_models || {});
      setVersion(data.data.version);
      setStorageVersion(data.data.storage_version);
      setSelected(draft.id);
      setAdding(false);
      showSuccess(t('视频模型配置已保存'));
      await refresh?.();
    } catch (error) {
      showError(
        error.response?.data?.message || error.message || t('保存失败'),
      );
    } finally {
      setSaving(false);
    }
  };
  const field = (label, control, hint) => (
    <label className='flex flex-col gap-2 min-w-0'>
      <span className='text-sm text-semi-color-text-1'>{label}</span>
      {control}
      {hint && (
        <span className='text-xs text-semi-color-text-2 leading-relaxed'>
          {hint}
        </span>
      )}
    </label>
  );
  const number = (value, onChange, min = 0, max = 10000) => (
    <InputNumber
      value={value ?? 0}
      onChange={onChange}
      min={min}
      max={max}
      style={{ width: '100%' }}
    />
  );
  return (
    <Spin spinning={loading || saving}>
      <div className='space-y-5'>
        <div className='flex flex-wrap items-start justify-between gap-3'>
          <div>
            <h3 className='text-lg font-semibold'>{t('视频模型价格')}</h3>
            <p className='text-sm text-semi-color-text-2 mt-1'>
              {t(
                '管理视频模型的参数范围（分辨率、时长、参考素材上限）及非企业分组默认售价。',
              )}
            </p>
          </div>
          <Button
            onClick={() => {
              setAdding(true);
              setSelected('');
              setTemplateKey('seedance');
              const next = clone(templates.seedance);
              next.id = '';
              next.label = '';
              next.pricing.rates = {
                '720p': { output: 0, reference_video: 0 },
                '1080p': { output: 0, reference_video: 0 },
              };
              setDraft(next);
            }}
            disabled={!templates.seedance}
          >
            {t('添加视频模型')}
          </Button>
        </div>
        <Banner
          type='info'
          bordered
          fullMode={false}
          closeIcon={null}
          description={
            <div className='flex flex-wrap items-center justify-between gap-3'>
              <span>
                {t(
                  'BeefTV 企业站所有视频模型的实际售价（含 Wan 3.0 / Wan 3.0 Prime、Seedance、MiniMax H3、可灵、MAGI-2 等）统一在「企业站价格 → 视频」中修改；修改本页售价不会覆盖企业站价格。',
                )}
              </span>
              {onOpenEnterpriseVideo && (
                <Button
                  size='small'
                  theme='solid'
                  onClick={onOpenEnterpriseVideo}
                >
                  {t('前往企业站价格（视频）')}
                </Button>
              )}
            </div>
          }
        />
        <div
          className='flex flex-wrap gap-2'
          role='navigation'
          aria-label={t('视频模型')}
        >
          {navItems.map((m) => (
            <Button
              key={m.id}
              title={m.id}
              theme={m.id === selected ? 'solid' : 'light'}
              onClick={() => selectModel(m.id)}
            >
              {m.displayLabel}
            </Button>
          ))}
        </div>
        {draft && (
          <div className='rounded-xl border border-semi-color-border bg-semi-color-bg-1 p-5 space-y-6'>
            <div className='grid grid-cols-1 md:grid-cols-2 gap-4'>
              {field(
                t('模型名称'),
                <Input
                  value={draft.id}
                  disabled={!adding}
                  onChange={(v) => patch('id', v.trim())}
                />,
              )}
              {field(
                t('显示名称'),
                <Input
                  value={draft.label}
                  onChange={(v) => patch('label', v)}
                />,
              )}
              {field(
                t('接入类型'),
                <Select
                  value={adding ? templateKey : draft.payload}
                  disabled={!adding}
                  onChange={selectTemplate}
                  optionList={[
                    { value: 'grok', label: t('Grok 视频生成') },
                    { value: 'grok-edit', label: t('Grok 视频编辑') },
                    { value: 'tokenhub-kling', label: 'TokenHub 可灵 V3' },
                    { value: 'fal-h3', label: 'MiniMax H3 (fal.ai / 自部署)' },
                    { value: 'higgsfield-magi2', label: 'MAGI-2 (Higgsfield)' },
                    { value: 'sandai-magi2', label: 'MAGI-2 (Sand AI 官方)' },
                    { value: 'kling-v4', label: '可灵 Kling 4.0 (官方)' },
                    { value: 'kling-v4-flash', label: '可灵 Kling 4.0 Flash (官方)' },
                    { value: 'kling-v4-5-preview', label: '可灵 Kling 4.5 Preview (官方)' },
                    { value: 'seedance', label: t('Seedance 视频生成') },
                  ]}
                />,
              )}
              {field(
                t('来源分组'),
                <Input
                  value={draft.source_group}
                  onChange={(v) => patch('source_group', v.trim())}
                />,
                t('留空使用应用所属分组；渠道仍需在分组设置中开放。'),
              )}
            </div>
            <section className='space-y-4'>
              <div className='flex flex-wrap items-center gap-3'>
                <h4 className='font-semibold'>{t('售价')}</h4>
                <Tag color='blue'>CNY</Tag>
              </div>
              {field(
                t('计费方式'),
                <Select
                  value={draft.pricing.mode}
                  onChange={(v) => nested('pricing', 'mode', v)}
                  optionList={
                    draft.payload === 'seedance'
                      ? [
                          {
                            value: 'combined_seconds',
                            label: t('按秒，含视频输入按合并时长'),
                          },
                          { value: 'tokens', label: t('按百万视频 token') },
                        ]
                      : draft.payload === 'kling-v4'
                        ? [
                            {
                              value: 'kling_v4_seconds',
                              label: t('Kling 4.0 按秒（含视频输入与 HDR 附加费）'),
                            },
                          ]
                        : [
                            {
                              value: 'seconds',
                              label: t('按秒，参考素材单独计费'),
                            },
                          ]
                  }
                />,
              )}
              <div className='overflow-x-auto'>
                <table className='w-full text-sm' style={{ minWidth: 420 }}>
                  <thead>
                    <tr className='text-semi-color-text-2'>
                      <th className='text-left py-2'>{t('分辨率')}</th>
                      <th className='text-left p-2'>{t('生成价格')}</th>
                      <th className='text-left p-2'>
                        {draft.pricing.mode === 'seconds'
                          ? t('参考视频每秒')
                          : t('含视频输入单价')}
                      </th>
                      {draft.pricing.mode === 'kling_v4_seconds' && (
                        <th className='text-left p-2'>{t('HDR 附加费/秒')}</th>
                      )}
                    </tr>
                  </thead>
                  <tbody>
                    {sortedRates.map(([r, rate]) => (
                      <tr key={r} className='border-t border-semi-color-border'>
                        <td className='py-3 pr-3 font-medium'>
                          {r.toUpperCase()}
                        </td>
                        <td className='p-2'>
                          {number(rate.output, (v) => price(r, 'output', v))}
                        </td>
                        <td className='p-2'>
                          {number(rate.reference_video, (v) =>
                            price(r, 'reference_video', v),
                          )}
                        </td>
                        {draft.pricing.mode === 'kling_v4_seconds' && (
                          <td className='p-2'>
                            {number(rate.hdr, (v) => price(r, 'hdr', v))}
                          </td>
                        )}
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
              <p className='text-sm text-semi-color-text-2'>
                {draft.pricing.mode === 'tokens'
                  ? t(
                      '价格单位：元 / 百万视频 token，按上游返回的实际用量结算。',
                    )
                  : draft.pricing.mode === 'kling_v4_seconds'
                    ? t(
                        '价格单位：元 / 秒。无视频输入按输出秒数计费；带参考视频按 max(输出×2, 输入+输出) × 含视频输入单价计费；开启 HDR 按输出秒数另计 HDR 附加费。',
                      )
                    : draft.pricing.mode === 'combined_seconds'
                    ? t(
                        '价格单位：元 / 秒。带参考视频时，生成时长与计费参考时长都使用含视频输入单价。',
                      )
                    : t(
                        '价格单位：元 / 秒。生成视频、参考视频和参考图片的费用相加。',
                      )}
              </p>
              <div className='grid grid-cols-1 md:grid-cols-2 gap-4'>
                {draft.pricing.mode !== 'tokens' &&
                  field(
                    t('每张参考图价格'),
                    number(draft.pricing.reference_image, (v) =>
                      nested('pricing', 'reference_image', Number(v ?? 0)),
                    ),
                    t('元 / 张，0 表示不单独收费。'),
                  )}
                {draft.pricing.mode === 'combined_seconds' &&
                  field(
                    t('参考视频最低计费秒数'),
                    number(
                      draft.pricing.min_reference_seconds,
                      (v) =>
                        nested(
                          'pricing',
                          'min_reference_seconds',
                          Number(v ?? 0),
                        ),
                      0,
                      15,
                    ),
                  )}
              </div>
            </section>
            <section className='space-y-4'>
              <h4 className='font-semibold'>{t('参数范围')}</h4>
              {!draft.inheritsSource &&
                field(
                  t('支持的分辨率'),
                  <Select
                    multiple
                    value={draft.resolutions}
                    onChange={(values) => {
                      const rates = {};
                      for (const r of values)
                        rates[r] = draft.pricing.rates[r] || {
                          output: 0,
                          reference_video: 0,
                        };
                      setDraft({
                        ...draft,
                        resolutions: values,
                        pricing: { ...draft.pricing, rates },
                        resolutionWithReferences: values.includes(
                          draft.resolutionWithReferences,
                        )
                          ? draft.resolutionWithReferences
                          : '',
                      });
                    }}
                    optionList={RESOLUTIONS.map((r) => ({
                      value: r,
                      label: r.toUpperCase(),
                    }))}
                  />,
                )}
              <div className='grid grid-cols-1 md:grid-cols-3 gap-4'>
                {draft.seconds && (
                  <>
                    {field(
                      t('最短秒数'),
                      number(
                        draft.seconds.min,
                        (v) => nested('seconds', 'min', v),
                        1,
                        draft.payload === 'higgsfield-magi2' ||
                          draft.payload === 'sandai-magi2' ||
                          draft.payload === 'kling-v4' ||
                          draft.pricing.mode === 'tokens'
                          ? 30
                          : 15,
                      ),
                    )}
                    {field(
                      t('最长秒数'),
                      number(
                        draft.seconds.max,
                        (v) => nested('seconds', 'max', v),
                        1,
                        draft.payload === 'higgsfield-magi2' ||
                          draft.payload === 'sandai-magi2' ||
                          draft.payload === 'kling-v4' ||
                          draft.pricing.mode === 'tokens'
                          ? 30
                          : 15,
                      ),
                    )}
                    {field(
                      t('默认秒数'),
                      number(
                        draft.seconds.fallback,
                        (v) => nested('seconds', 'fallback', v),
                        1,
                        draft.payload === 'higgsfield-magi2' ||
                          draft.payload === 'sandai-magi2' ||
                          draft.payload === 'kling-v4' ||
                          draft.pricing.mode === 'tokens'
                          ? 30
                          : 15,
                      ),
                    )}
                  </>
                )}
                {field(
                  t('最多参考图片'),
                  number(
                    draft.images.max,
                    (v) => nested('images', 'max', v),
                    0,
                    draft.payload === 'higgsfield-magi2' ||
                      draft.payload === 'sandai-magi2' ||
                      draft.payload === 'kling-v4'
                      ? 10
                      : 9,
                  ),
                )}
                {field(
                  t('最多参考视频'),
                  number(
                    draft.videos.max,
                    (v) => nested('videos', 'max', v),
                    draft.videos.min,
                    draft.payload === 'higgsfield-magi2' ||
                      draft.payload === 'sandai-magi2' ||
                      draft.payload === 'kling-v4'
                      ? 5
                      : 3,
                  ),
                )}
                {field(
                  t('参考视频总时长上限'),
                  number(
                    draft.videos.maxTotalSeconds,
                    (v) => nested('videos', 'maxTotalSeconds', v),
                    0,
                    draft.payload === 'higgsfield-magi2' ||
                      draft.payload === 'sandai-magi2' ||
                      draft.payload === 'kling-v4' ||
                      draft.pricing.mode === 'tokens'
                      ? 30
                      : 15,
                  ),
                )}
                {draft.seconds &&
                  field(
                    t('带图最长秒数'),
                    number(
                      draft.seconds.maxWithImages,
                      (v) => nested('seconds', 'maxWithImages', v),
                      0,
                      draft.payload === 'higgsfield-magi2' ||
                        draft.payload === 'sandai-magi2' ||
                        draft.payload === 'kling-v4' ||
                        draft.pricing.mode === 'tokens'
                        ? 30
                        : 15,
                    ),
                    t('0 表示沿用最长秒数。'),
                  )}
                {!draft.inheritsSource &&
                  field(
                    t('带图分辨率限制'),
                    <Select
                      value={draft.resolutionWithReferences || ''}
                      onChange={(v) => patch('resolutionWithReferences', v)}
                      optionList={[
                        { value: '', label: t('不额外限制') },
                        ...draft.resolutions.map((r) => ({
                          value: r,
                          label: r.toUpperCase(),
                        })),
                      ]}
                    />,
                  )}
              </div>
              {field(
                t('画面比例'),
                <Input
                  value={draft.ratios.join(', ')}
                  onChange={(v) =>
                    patch(
                      'ratios',
                      v
                        .split(',')
                        .map((x) => x.trim())
                        .filter(Boolean),
                    )
                  }
                />,
                t('使用逗号分隔，例如 16:9, 9:16, 1:1。'),
              )}
              {draft.payload === 'grok' &&
                field(
                  t('支持音频开关'),
                  <Switch
                    checked={draft.audio}
                    onChange={(v) => patch('audio', v)}
                  />,
                )}
            </section>
            <div className='flex flex-wrap items-center gap-3 border-t border-semi-color-border pt-4'>
              <Button theme='solid' onClick={save} loading={saving}>
                {t('保存视频模型')}
              </Button>
              <span className='text-sm text-semi-color-text-2'>
                {t('保存价格不会自动开放渠道，请在渠道分组中配置可用范围。')}
              </span>
            </div>
          </div>
        )}
      </div>
    </Spin>
  );
}
