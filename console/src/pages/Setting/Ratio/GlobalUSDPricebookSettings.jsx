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
  Button,
  Input,
  InputNumber,
  Select,
  Spin,
  Tag,
} from '@douyinfe/semi-ui';
import {
  IconChevronDown,
  IconChevronUp,
  IconRefresh,
  IconSave,
  IconSearch,
} from '@douyinfe/semi-icons';
import { useTranslation } from 'react-i18next';
import { API, showError, showSuccess } from '../../../helpers';
import {
  GLOBAL_USD_PRICEBOOK_OPTION_KEY,
  parseGlobalUSDPricebook,
} from './global-usd-pricebook-state';
import {
  providerForModel,
  recommendedMultiplier,
  priceFields,
  discountLabel,
  formatUSDPrice,
  multiplierPrice,
  prepareMultiplierRows,
  refreshMultiplierRows,
  changedPriceCount,
  serializeMultiplierRows,
  hasPerRequestReference,
  hasInvalidRows,
  rowHasReference,
  videoPricePreview,
  extractGlobalImageTierGroups,
  updateGlobalTierDraft,
} from './global-multiplier-state';
import {
  matchesImageTierGroup,
  shouldAutoExpandImageTierGroup,
  summarizeImageTierGroup,
} from './image-tier-pricing';
import ImageTierMatrixEditor from './components/ImageTierMatrixEditor';
import OfficialUSDReferenceSettings from './OfficialUSDReferenceSettings';
import './global-pricebook.css';

// Vendor names and the pricebook eyebrow are brand text, not translatable copy.
const EYEBROW = 'USD PRICING';
const SUGGESTED_MULTIPLIERS = [
  ['GPT', '0.3×'],
  ['Anthropic', '0.4×'],
  ['xAI', '0.3×'],
  ['DeepSeek / GLM / K3', '0.65×'],
];

const labels = ['输入', '输出', '缓存读取', '缓存写入'];
export default function GlobalUSDPricebookSettings({ options, refresh }) {
  const { t } = useTranslation();
  const [inventory, setInventory] = useState([]);
  const [references, setReferences] = useState({});
  const [overrides, setOverrides] = useState([]);
  const [version, setVersion] = useState('');
  const [rows, setRows] = useState({});
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [search, setSearch] = useState('');
  const [provider, setProvider] = useState('all');
  const [onlyPending, setOnlyPending] = useState(false);
  const [onlyUnpriced, setOnlyUnpriced] = useState(false);
  const [saved, setSaved] = useState({});
  const [tierDrafts, setTierDrafts] = useState({});
  const [expandedTiers, setExpandedTiers] = useState({});
  const [error, setError] = useState('');

  const load = async (background = false) => {
    if (!background) setLoading(true);
    setError('');
    try {
      const { data } = await API.get('/api/channel/pricing?group=global');
      if (!data?.success)
        throw new Error(data?.message || t('加载模型列表失败'));
      if (!data.official_usd_model_prices)
        throw new Error(t('官方美元价格暂不可用，请刷新重试'));
      setInventory(data.data || []);
      setReferences(data.official_usd_model_prices);
      setOverrides(data.official_usd_reference_overrides || []);
      setVersion(data.official_usd_reference_version);
    } catch (e) {
      setError(e.message);
    } finally {
      if (!background) setLoading(false);
    }
  };
  useEffect(() => {
    load();
    const onFocus = () => load(true);
    const timer = window.setInterval(() => {
      if (!document.hidden) load(true);
    }, 30000);
    window.addEventListener('focus', onFocus);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener('focus', onFocus);
    };
  }, []);
  useEffect(() => {
    setSaved(
      parseGlobalUSDPricebook(options?.[GLOBAL_USD_PRICEBOOK_OPTION_KEY]),
    );
    setRows({});
    setTierDrafts({});
  }, [options?.[GLOBAL_USD_PRICEBOOK_OPTION_KEY]]);
  useEffect(() => {
    setRows((previous) =>
      refreshMultiplierRows(saved, inventory, references, version, previous),
    );
  }, [saved, inventory, references, version]);

  const tierGroups = useMemo(
    () => extractGlobalImageTierGroups(saved, tierDrafts),
    [saved, tierDrafts],
  );
  const refFor = (row) => references[row.referenceKey];
  const hasReference = (row) => rowHasReference(row, references);
  // Unpriced: open to the global group but absent from the pricebook, so
  // customers cannot see or call it. Pending: priced or priceable, but with no
  // official reference to compare against.
  const isUnpriced = (row) => row.unpriced && !row.proposed;
  const count = changedPriceCount(saved, rows, tierDrafts);
  const pending = Object.values(rows).filter((r) => !hasReference(r)).length;
  const unpriced = Object.values(rows).filter(isUnpriced).length;
  const filtered = useMemo(
    () =>
      Object.values(rows).filter((row) => {
        const needle = search.trim().toLowerCase();
        const tierGroup = tierGroups.get(row.name);
        const searchMatch = !needle
          ? true
          : row.name.toLowerCase().includes(needle) ||
            Boolean(tierGroup && matchesImageTierGroup(tierGroup, needle));
        return (
          searchMatch &&
          (provider === 'all' || providerForModel(row.name) === provider) &&
          (!onlyPending || !hasReference(row)) &&
          (!onlyUnpriced || isUnpriced(row))
        );
      }),
    [rows, search, provider, onlyPending, onlyUnpriced, references, tierGroups],
  );
  const orphanTierGroups = useMemo(() => {
    if (onlyUnpriced || onlyPending) return [];
    const needle = search.trim().toLowerCase();
    return [...tierGroups.values()].filter((group) => {
      if (Object.hasOwn(rows, group.baseName)) return false;
      if (provider !== 'all' && providerForModel(group.baseName) !== provider) {
        return false;
      }
      if (!needle) return true;
      return matchesImageTierGroup(group, needle);
    });
  }, [tierGroups, rows, search, provider, onlyUnpriced, onlyPending]);
  const editTier = (modelName, key, value) => {
    setExpandedTiers((previous) =>
      Object.hasOwn(previous, modelName)
        ? previous
        : { ...previous, [modelName]: true },
    );
    setTierDrafts((previous) =>
      updateGlobalTierDraft(saved, previous, key, value),
    );
  };
  const tierMetricsFor = (modelName, tierGroup) => {
    const valueFor = (key) =>
      Object.hasOwn(tierDrafts, key)
        ? tierDrafts[key]
        : saved[key]?.per_request_usd;
    const changedKeys = tierGroup.allKeys.filter(
      (key) =>
        Object.hasOwn(tierDrafts, key) &&
        tierDrafts[key] !== saved[key]?.per_request_usd,
    );
    const invalidKeys = tierGroup.allKeys.filter((key) => {
      const v = valueFor(key);
      return !(typeof v === 'number' && Number.isFinite(v) && v > 0);
    });
    const summary = summarizeImageTierGroup(tierGroup, valueFor);
    const rangeText =
      summary.minPrice === null
        ? summary.basePrice !== null
          ? formatUSDPrice(summary.basePrice)
          : '—'
        : summary.minPrice === summary.maxPrice
          ? formatUSDPrice(summary.minPrice)
          : `${formatUSDPrice(summary.minPrice)}–${formatUSDPrice(summary.maxPrice)}`;
    const hasOverride = Object.hasOwn(expandedTiers, modelName);
    const isOpen =
      invalidKeys.length > 0
        ? true
        : hasOverride
          ? expandedTiers[modelName]
          : shouldAutoExpandImageTierGroup(tierGroup, search);
    return { valueFor, changedKeys, invalidKeys, summary, rangeText, isOpen };
  };
  const renderTierSection = (modelName, tierGroup, metrics, reference) => (
    <div className='gpb-tier-section'>
      <button
        type='button'
        className='gpb-tier-toggle'
        aria-expanded={metrics.isOpen}
        aria-controls={`gpb-tier-${modelName}`}
        aria-label={`${modelName} ${t('质量与尺寸价格')}`}
        onClick={() =>
          setExpandedTiers((previous) => ({
            ...previous,
            [modelName]: !metrics.isOpen,
          }))
        }
      >
        <span>
          {t('质量与尺寸价格（{{count}} 档）', {
            count: metrics.summary.tierCount,
          })}
        </span>
        {metrics.changedKeys.length > 0 && (
          <span className='gpb-tier-pill'>
            {t('已改 {{count}} 项', { count: metrics.changedKeys.length })}
          </span>
        )}
        {metrics.isOpen ? <IconChevronUp /> : <IconChevronDown />}
      </button>
      {metrics.isOpen && (
        <div className='gpb-detail gpb-tier-panel' id={`gpb-tier-${modelName}`}>
          <ImageTierMatrixEditor
            group={tierGroup}
            allowCreateTier
            fallbackKey={
              !tierGroup.baseKey &&
              (!saved[modelName] || saved[modelName].mode === 'per_request')
                ? modelName
                : null
            }
            getValue={metrics.valueFor}
            onChange={(key, value) => editTier(modelName, key, value)}
            isChanged={(key) =>
              Object.hasOwn(tierDrafts, key) &&
              tierDrafts[key] !== saved[key]?.per_request_usd
            }
            isInvalid={(key) => {
              const v = metrics.valueFor(key);
              return !(typeof v === 'number' && Number.isFinite(v) && v > 0);
            }}
            currencyPrefix='$'
            unitText={t('美元 / 张')}
            referenceUnitText={t('美元 / 张')}
            fallbackUnitText={t('美元 / 次')}
            disabled={saving}
          />
          {metrics.invalidKeys.length > 0 && (
            <p className='gpb-reference-invalid' role='alert'>
              {t('分层图片单价必须大于 0')}
            </p>
          )}
          {reference?.source ? (
            <a href={reference.source} target='_blank' rel='noreferrer'>
              {t('查看官方来源')} ↗
            </a>
          ) : null}
          {reference?.note ? <p>{reference.note}</p> : null}
        </div>
      )}
    </div>
  );
  const edit = (name, multiplier, referenceKey = rows[name].referenceKey) => {
    setRows((previous) => ({
      ...previous,
      [name]: {
        ...previous[name],
        manual: false,
        multiplier,
        referenceKey,
        proposed: multiplierPrice(
          saved[name],
          references[referenceKey],
          multiplier,
          version,
          referenceKey,
          previous[name].isRequest,
        ),
      },
    }));
  };
  const unitLabel = (row) =>
    row.unit === 'second'
      ? t('480p 每秒')
      : row.unit === 'image'
        ? t('每张')
        : t('每次');
  const preset = () => {
    setRows((previous) =>
      Object.fromEntries(
        Object.entries(previous).map(([name, row]) => {
          const multiplier = recommendedMultiplier(name);
          if (row.isRequest || multiplier == null) return [name, row];
          return [
            name,
            {
              ...row,
              manual: false,
              multiplier,
              proposed: multiplierPrice(
                saved[name],
                references[row.referenceKey],
                multiplier,
                version,
                row.referenceKey,
              ),
            },
          ];
        }),
      ),
    );
  };
  const save = async () => {
    setSaving(true);
    try {
      const membership = await API.get('/api/channel/pricing?group=global');
      if (!membership.data?.success) throw new Error(t('加载模型列表失败'));
      const liveNames = [
        ...new Set((membership.data.data || []).map((item) => item.model_name)),
      ].sort();
      if (
        JSON.stringify(liveNames) !== JSON.stringify(Object.keys(rows).sort())
      ) {
        await load(true);
        throw new Error(t('模型列表已更新，请核对后再保存'));
      }
      const value = serializeMultiplierRows(saved, rows, tierDrafts);
      const baseline = await API.get('/api/option/');
      const current = baseline.data?.data?.find(
        (item) => item.key === GLOBAL_USD_PRICEBOOK_OPTION_KEY,
      )?.value;
      if (!baseline.data?.success || !current)
        throw new Error(t('保存前读取失败，请刷新重试'));
      const stable = (book) =>
        JSON.stringify(
          Object.keys(book)
            .sort()
            .map((name) => [name, Object.entries(book[name]).sort()]),
        );
      if (stable(parseGlobalUSDPricebook(current)) !== stable(saved))
        throw new Error(t('价格已发生变化，请刷新核对'));
      const { data } = await API.put('/api/option/', {
        key: GLOBAL_USD_PRICEBOOK_OPTION_KEY,
        value,
      });
      if (!data?.success)
        throw new Error(data?.message || t('保存失败，请重试'));
      // Read back the saved option instead of treating HTTP 200 as persistence proof.
      const response = await API.get('/api/option/');
      const actual = response.data?.data?.find(
        (item) => item.key === GLOBAL_USD_PRICEBOOK_OPTION_KEY,
      )?.value;
      if (!response.data?.success || !actual)
        throw new Error(t('保存后读取失败，请刷新核对'));
      const parsed = parseGlobalUSDPricebook(actual);
      const intended = JSON.parse(value);
      const equal = (a, b) =>
        JSON.stringify(Object.entries(a || {}).sort()) ===
        JSON.stringify(Object.entries(b || {}).sort());
      if (
        Object.keys(parsed).length !== Object.keys(intended).length ||
        Object.keys(intended).some(
          (name) => !equal(parsed[name], intended[name]),
        )
      )
        throw new Error(t('价格已发生变化，请刷新核对'));
      setSaved(parsed);
      setRows(prepareMultiplierRows(parsed, inventory, references, version));
      setTierDrafts({});
      showSuccess(t('保存成功'));
      await refresh?.();
    } catch (e) {
      showError(e.message);
    } finally {
      setSaving(false);
    }
  };
  const invalid = hasInvalidRows(rows, references, tierDrafts);
  return (
    <section className='global-pricebook' aria-label={t('海外模型定价')}>
      <header className='gpb-header'>
        <div>
          <div className='gpb-eyebrow'>{EYEBROW}</div>
          <h2>{t('海外模型定价')}</h2>
          <p>{t('设置官方价倍率，输入、输出与缓存价格一起计算。')}</p>
        </div>
        <Button
          theme='solid'
          type='primary'
          icon={<IconSave />}
          loading={saving}
          disabled={loading || !!error || !count || invalid}
          onClick={save}
        >
          {t('保存更改')} {count ? `(${count})` : ''}
        </Button>
      </header>
      <div className='gpb-presets'>
        <span>{t('建议倍率')}</span>
        {SUGGESTED_MULTIPLIERS.map(([vendor, factor]) => (
          <span key={vendor}>
            {vendor} <b>{factor}</b>
          </span>
        ))}
        <Button
          size='small'
          theme='borderless'
          onClick={preset}
          disabled={loading || !!error}
        >
          {t('重新预填')}
        </Button>
      </div>
      <div className='gpb-toolbar'>
        <Input
          prefix={<IconSearch />}
          placeholder={t('搜索模型')}
          value={search}
          onChange={setSearch}
          showClear
        />
        <Select
          aria-label={t('模型厂商')}
          value={provider}
          onChange={setProvider}
          optionList={[
            'all',
            'OpenAI',
            'Anthropic',
            'xAI',
            'DeepSeek',
            'GLM',
            'Kimi K3',
            'Other',
          ].map((p) => ({ label: p === 'all' ? t('全部厂商') : p, value: p }))}
        />
        <Button
          theme={onlyUnpriced ? 'light' : 'borderless'}
          type={unpriced ? 'danger' : 'tertiary'}
          onClick={() => setOnlyUnpriced(!onlyUnpriced)}
        >
          {t('未定价')} {unpriced}
        </Button>
        <Button
          theme={onlyPending ? 'light' : 'borderless'}
          onClick={() => setOnlyPending(!onlyPending)}
        >
          {t('待补官方价')} {pending}
        </Button>
        <Button
          aria-label={t('刷新')}
          icon={<IconRefresh />}
          onClick={() => load()}
        />
      </div>
      {unpriced > 0 && !loading && !error ? (
        <div role='status' className='gpb-unpriced'>
          {t(
            '{{count}} 个模型已开放给 global 分组但还没有价格，用户现在看不到也无法调用。',
            {
              count: unpriced,
            },
          )}
        </div>
      ) : null}
      <div className='gpb-caption'>
        <span>
          {t('Global 分组当前可用模型')} ·{' '}
          {t('文本按美元 / 百万 tokens，图片按张，视频按 480p 每秒')}
        </span>
        <span>
          {count ? t('预览尚未保存') : t('当前已保存价格')} ·{' '}
          {t('参考价更新于')} {version || '—'}
        </span>
      </div>
      {error ? (
        <div role='alert' className='gpb-error'>
          {error} <Button onClick={() => load()}>{t('重试')}</Button>
        </div>
      ) : (
        <Spin spinning={loading}>
          <div className='gpb-list'>
            <div className='gpb-row gpb-columns'>
              <span>{t('模型')}</span>
              <span>{t('官方价倍率')}</span>
              <span>{t('官方参考价')}</span>
              <span>{t('折后价格')}</span>
              <span />
            </div>
            {filtered.map((row) => {
              const reference = refFor(row);
              const price = row.proposed || saved[row.name];
              const tierGroup = tierGroups.get(row.name);
              const tierMetrics = tierGroup
                ? tierMetricsFor(row.name, tierGroup)
                : null;
              const changed =
                Boolean(tierMetrics?.changedKeys.length) ||
                (row.proposed &&
                  JSON.stringify(row.proposed) !==
                    JSON.stringify(saved[row.name]));
              return (
                <article
                  className={`gpb-model ${changed ? 'gpb-changed' : ''}`}
                  key={row.name}
                >
                  <div className='gpb-row'>
                    <div className='gpb-name'>
                      <strong>{row.name}</strong>
                      <small>
                        {providerForModel(row.name)}{' '}
                        {tierMetrics
                          ? `· ${t('{{count}} 档', { count: tierMetrics.summary.tierCount })}`
                          : row.isRequest
                            ? `· ${unitLabel(row)}`
                            : ''}
                      </small>
                      {isUnpriced(row) ? (
                        <Tag size='small' color='red'>
                          {t('未定价')}
                        </Tag>
                      ) : !hasReference(row) ? (
                        <Tag size='small' color='orange'>
                          {t('待补官方价')}
                        </Tag>
                      ) : null}
                      {tierMetrics?.invalidKeys.length > 0 ? (
                        <Tag size='small' color='red'>
                          {t('价格无效')}
                        </Tag>
                      ) : null}
                    </div>
                    <div className='gpb-multiplier'>
                      <InputNumber
                        aria-label={`${row.name} ${t('官方价倍率')}`}
                        value={row.multiplier}
                        onChange={(value) => edit(row.name, value)}
                        min={0.001}
                        step={0.05}
                        precision={4}
                        formatter={(value) =>
                          String(value ?? '')
                            .replace(/(\.\d*?)0+$/, '$1')
                            .replace(/\.$/, '')
                        }
                        suffix='×'
                        disabled={
                          Boolean(tierGroup) ||
                          (row.isRequest && !hasReference(row))
                        }
                        hideButtons
                      />
                      <span>
                        {tierGroup
                          ? t('分层定价')
                          : price?.pricing_mode === 'manual'
                            ? t('手动价格')
                            : row.isRequest && !hasReference(row)
                              ? t('固定价格')
                              : discountLabel(row.multiplier)}
                      </span>
                    </div>
                    <div className='gpb-prices gpb-reference'>
                      <small>{t('官方参考价')}</small>
                      <span>
                        {row.isRequest
                          ? hasPerRequestReference(reference)
                            ? formatUSDPrice(reference.per_request_usd)
                            : '—'
                          : reference
                            ? `${formatUSDPrice(reference.input_usd)} / ${formatUSDPrice(reference.output_usd)}`
                            : '—'}
                      </span>
                      <small>
                        {row.isRequest ? unitLabel(row) : t('输入 / 输出')}
                      </small>
                      {!row.isRequest && (
                        <div className='gpb-cache'>
                          <span>
                            {t('缓存读取')}{' '}
                            <b>{formatUSDPrice(reference?.cache_read_usd)}</b>
                          </span>
                          <span>
                            {t('缓存写入')}{' '}
                            <b>{formatUSDPrice(reference?.cache_write_usd)}</b>
                          </span>
                        </div>
                      )}
                    </div>
                    <div className='gpb-prices'>
                      <small>{t('折后价格')}</small>
                      <strong>
                        {tierMetrics
                          ? tierMetrics.rangeText
                          : row.isRequest
                            ? price?.per_request_usd != null
                              ? formatUSDPrice(price.per_request_usd)
                              : '—'
                            : price
                              ? `${formatUSDPrice(price.input_usd)} / ${formatUSDPrice(price.output_usd)}`
                              : '—'}
                      </strong>
                      <small>
                        {changed
                          ? t('待保存')
                          : isUnpriced(row)
                            ? t('用户不可见')
                            : tierMetrics
                              ? `${t('{{count}} 档', { count: tierMetrics.summary.tierCount })}${tierMetrics.summary.referencePrice !== null ? ` · ${t('参考图')} ${formatUSDPrice(tierMetrics.summary.referencePrice)}` : ''}`
                              : row.isRequest
                                ? unitLabel(row)
                                : !hasReference(row)
                                  ? t('保留原价')
                                  : t('输入 / 输出')}
                      </small>
                      {row.unit === 'second' &&
                        (() => {
                          const preview = videoPricePreview(
                            reference,
                            price?.per_request_usd,
                          );
                          return preview ? (
                            <div className='gpb-cache'>
                              {['720p', '1080p'].map((res) =>
                                preview.perSecond[res] != null ? (
                                  <span key={res}>
                                    {res}{' '}
                                    <b>
                                      {formatUSDPrice(preview.perSecond[res])}
                                    </b>
                                  </span>
                                ) : null,
                              )}
                              <span>
                                {t('参考图')}{' '}
                                <b>{formatUSDPrice(preview.inputImage)}</b>
                              </span>
                            </div>
                          ) : null;
                        })()}
                      {!row.isRequest && (
                        <div className='gpb-cache'>
                          <span>
                            {t('缓存读取')}{' '}
                            <b>{formatUSDPrice(price?.cache_read_usd)}</b>
                          </span>
                          <span>
                            {t('缓存写入')}{' '}
                            <b>{formatUSDPrice(price?.cache_write_usd)}</b>
                          </span>
                        </div>
                      )}
                    </div>
                    <span
                      className='gpb-change-dot'
                      title={changed ? t('待保存') : ''}
                    >
                      {changed ? '●' : ''}
                    </span>
                  </div>
                  {tierGroup &&
                    renderTierSection(
                      row.name,
                      tierGroup,
                      tierMetrics,
                      reference,
                    )}
                  {(!tierGroup ||
                    (saved[row.name] &&
                      saved[row.name].mode !== 'per_request')) && (
                    <details>
                      <summary>{t('价格明细')}</summary>
                      <div className='gpb-detail'>
                        <div className='gpb-detail-grid'>
                          {priceFields.map((field, i) => (
                            <div key={field}>
                              <small>{t(labels[i])}</small>
                              <strong>{formatUSDPrice(price?.[field])}</strong>
                              <small>
                                {t('官方')} {formatUSDPrice(reference?.[field])}
                              </small>
                            </div>
                          ))}
                        </div>
                        <Button
                          size='small'
                          theme='borderless'
                          onClick={() =>
                            setRows((previous) => ({
                              ...previous,
                              [row.name]: {
                                ...previous[row.name],
                                manual: !row.manual,
                              },
                            }))
                          }
                        >
                          {row.manual ? t('收起手动价格') : t('手动设置单价')}
                        </Button>
                        {row.manual ? (
                          <div className='gpb-detail-grid'>
                            {(row.isRequest
                              ? ['per_request_usd']
                              : priceFields
                            ).map((field) => (
                              <label key={field}>
                                {field === 'per_request_usd'
                                  ? `${t('固定价格')} · ${unitLabel(row)}`
                                  : t(labels[priceFields.indexOf(field)])}
                                <InputNumber
                                  aria-label={`${row.name} ${field}`}
                                  min={0}
                                  precision={6}
                                  value={price?.[field]}
                                  onChange={(value) =>
                                    setRows((previous) => {
                                      const updated = {
                                        ...(previous[row.name].proposed ||
                                          saved[row.name]),
                                        [field]: value,
                                        mode: row.isRequest
                                          ? 'per_request'
                                          : 'token',
                                      };
                                      updated.pricing_mode = 'manual';
                                      delete updated.pricing_multiplier;
                                      delete updated.reference_version;
                                      delete updated.reference_key;
                                      return {
                                        ...previous,
                                        [row.name]: {
                                          ...previous[row.name],
                                          proposed: updated,
                                        },
                                      };
                                    })
                                  }
                                />
                              </label>
                            ))}
                          </div>
                        ) : null}
                        {reference?.source ? (
                          <a
                            href={reference.source}
                            target='_blank'
                            rel='noreferrer'
                          >
                            {t('查看官方来源')} ↗
                          </a>
                        ) : (
                          <p>{t('缺少官方价格时保留原价，倍率暂不应用。')}</p>
                        )}
                        {reference?.note ? <p>{reference.note}</p> : null}
                      </div>
                    </details>
                  )}
                </article>
              );
            })}
            {orphanTierGroups.map((tierGroup) => {
              const modelName = tierGroup.baseName;
              const tierMetrics = tierMetricsFor(modelName, tierGroup);
              const changed = tierMetrics.changedKeys.length > 0;
              return (
                <article
                  className={`gpb-model ${changed ? 'gpb-changed' : ''}`}
                  key={`orphan:${modelName}`}
                >
                  <div className='gpb-row'>
                    <div className='gpb-name'>
                      <strong>{modelName}</strong>
                      <small>
                        {providerForModel(modelName)} ·{' '}
                        {t('{{count}} 档', {
                          count: tierMetrics.summary.tierCount,
                        })}
                      </small>
                      <Tag size='small' color='grey'>
                        {t('仅价目表（未开放给 global 分组）')}
                      </Tag>
                      {tierMetrics.invalidKeys.length > 0 ? (
                        <Tag size='small' color='red'>
                          {t('价格无效')}
                        </Tag>
                      ) : null}
                    </div>
                    <div className='gpb-multiplier'>
                      <span>{t('分层定价')}</span>
                    </div>
                    <div className='gpb-prices gpb-reference'>
                      <small>{t('官方参考价')}</small>
                      <span>—</span>
                      <small>{t('每张')}</small>
                    </div>
                    <div className='gpb-prices'>
                      <small>{t('折后价格')}</small>
                      <strong>{tierMetrics.rangeText}</strong>
                      <small>
                        {changed
                          ? t('待保存')
                          : `${t('{{count}} 档', { count: tierMetrics.summary.tierCount })}${tierMetrics.summary.referencePrice !== null ? ` · ${t('参考图')} ${formatUSDPrice(tierMetrics.summary.referencePrice)}` : ''}`}
                      </small>
                    </div>
                    <span
                      className='gpb-change-dot'
                      title={changed ? t('待保存') : ''}
                    >
                      {changed ? '●' : ''}
                    </span>
                  </div>
                  {renderTierSection(modelName, tierGroup, tierMetrics, null)}
                </article>
              );
            })}
            {!loading && !filtered.length && !orphanTierGroups.length ? (
              <div className='gpb-empty'>{t('没有匹配的模型')}</div>
            ) : null}
          </div>
        </Spin>
      )}
      <OfficialUSDReferenceSettings
        options={options}
        references={references}
        overrides={overrides}
        inventory={inventory}
        onSaved={() => load(true)}
      />
      <footer>
        {t(
          '美元价格保留精度，折扣展示向上保留一位小数。保存后生效，官方调价不会自动改动已保存价格。',
        )}
      </footer>
    </section>
  );
}
