import React, { useEffect, useMemo, useRef, useState } from 'react';
import {
  Button,
  Input,
  InputNumber,
  Modal,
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
import { API, showSuccess } from '../../../helpers';
import {
  ENTERPRISE_PRICEBOOK_URL,
  enterpriseCategoryForEntry,
  enterpriseUnitLabel,
  computeEnterpriseVideoPreview,
  enterprisePriceFields,
  enterpriseFieldValue,
  updateEnterpriseField,
  validateEnterprisePrices,
  changedEnterpriseModels,
  parseEnterprisePriceImport,
  stageEnterprisePriceImport,
} from './enterprise-cny-pricebook-state';
import {
  formatCompactPrice,
  groupImageTierKeys,
  inferImageTierFamily,
  matchesImageTierGroup,
  parseImageTierKey,
  shouldAutoExpandImageTierGroup,
  summarizeImageTierGroup,
} from './image-tier-pricing';
import ImageTierMatrixEditor from './components/ImageTierMatrixEditor';
import './global-pricebook.css';
import './enterprise-pricebook.css';

const isFixedCNYEntry = (entry) =>
  Boolean(entry && !entry.video_pricing && 'fixed_cny' in entry);

const categoryForItem = (item, prices, modelMeta) => {
  if (item.kind === 'image-matrix') return 'image';
  return enterpriseCategoryForEntry(
    item.key,
    prices[item.key],
    modelMeta?.[item.key],
  );
};

const categoryForMissing = (item) => {
  if (item.billing === 'video') return 'video';
  if (item.billing === 'fixed') return 'image';
  return 'tokens';
};

export default function EnterpriseCNYPricebookSettings({
  onDirtyChange,
  categoryJump,
}) {
  const { t } = useTranslation();
  const [prices, setPrices] = useState({});
  const [modelMeta, setModelMeta] = useState({});
  const [unpriced, setUnpriced] = useState([]);
  const [unpricedDrafts, setUnpricedDrafts] = useState({});
  const [saved, setSaved] = useState({});
  const [version, setVersion] = useState(null);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [search, setSearch] = useState('');
  const [category, setCategory] = useState(categoryJump?.category || 'all');
  const [expandedGroups, setExpandedGroups] = useState({});
  const [error, setError] = useState('');
  const [conflict, setConflict] = useState(false);
  const fileInput = useRef(null);
  const [pendingImport, setPendingImport] = useState(null);
  const [importing, setImporting] = useState(false);
  const [notice, setNotice] = useState('');

  const changed = useMemo(
    () => changedEnterpriseModels(saved, prices),
    [saved, prices],
  );
  const changedSet = useMemo(() => new Set(changed), [changed]);
  const busy = loading || saving || importing;
  const valid = validateEnterprisePrices(prices);
  const invalidNames = useMemo(
    () =>
      Object.keys(prices).filter(
        (name) => !validateEnterprisePrices({ [name]: prices[name] }),
      ),
    [prices],
  );
  const invalidSet = useMemo(() => new Set(invalidNames), [invalidNames]);

  const grouped = useMemo(
    () =>
      groupImageTierKeys(Object.keys(prices), {
        canGroupKey: (key) => isFixedCNYEntry(prices[key]),
        includeEmptyKnownBases: true,
      }),
    [prices],
  );

  const categoryCounts = useMemo(() => {
    const counts = {
      all: grouped.items.length,
      tokens: 0,
      image: 0,
      video: 0,
      unpriced: unpriced.length,
    };
    for (const item of grouped.items) {
      counts[categoryForItem(item, prices, modelMeta)] += 1;
    }
    return counts;
  }, [grouped.items, prices, modelMeta, unpriced.length]);

  const visibleItems = useMemo(() => {
    if (category === 'unpriced') return [];
    const needle = search.trim().toLowerCase();
    return grouped.items.filter((item) => {
      if (
        category !== 'all' &&
        categoryForItem(item, prices, modelMeta) !== category
      ) {
        return false;
      }
      if (!needle) return true;
      if (item.kind === 'image-matrix') {
        return matchesImageTierGroup(item.group, needle);
      }
      return item.key.toLowerCase().includes(needle);
    });
  }, [grouped.items, prices, modelMeta, search, category]);

  const missing = useMemo(() => {
    const needle = search.trim().toLowerCase();
    return unpriced.filter((item) => {
      if (
        category !== 'all' &&
        category !== 'unpriced' &&
        categoryForMissing(item) !== category
      ) {
        return false;
      }
      if (!needle) return true;
      return (
        item.model_name.toLowerCase().includes(needle) ||
        (item.price_key || '').toLowerCase().includes(needle)
      );
    });
  }, [unpriced, search, category]);

  const changedModelCount = useMemo(
    () =>
      grouped.items.filter((item) =>
        item.kind === 'image-matrix'
          ? item.group.allKeys.some((key) => changedSet.has(key))
          : changedSet.has(item.key),
      ).length,
    [grouped.items, changedSet],
  );

  const startPrice = (item, value) => {
    const amount = Number(value);
    if (!(amount > 0)) return;
    const entry =
      item.billing === 'tokens'
        ? {
            input_cny: amount,
            output_cny: amount,
            cache_read_cny: 0,
            cache_write_cny: 0,
          }
        : { fixed_cny: amount, input_cny: 0, output_cny: 0 };
    const priceKey = item.price_key || item.model_name;
    const parsedTier = parseImageTierKey(priceKey);
    const expandBase =
      parsedTier?.kind === 'tier'
        ? parsedTier.base
        : item.billing !== 'tokens' && inferImageTierFamily(priceKey)
          ? priceKey
          : null;
    if (expandBase) {
      setExpandedGroups((previous) => ({
        ...previous,
        [`matrix:${expandBase}`]: true,
      }));
    }
    setPrices((previous) => ({
      ...previous,
      [priceKey]: entry,
    }));
    setUnpriced((previous) =>
      previous.filter((row) => row.model_name !== item.model_name),
    );
  };
  const accept = (response) => {
    if (
      !response?.success ||
      !response.data?.prices ||
      typeof response.data.version !== 'string' ||
      response.data.currency !== 'CNY'
    )
      throw new Error(response?.message || t('加载企业价目失败'));
    setPrices(response.data.prices);
    setSaved(response.data.prices);
    setModelMeta(
      response.data.model_meta && typeof response.data.model_meta === 'object'
        ? response.data.model_meta
        : {},
    );
    setUnpricedDrafts({});
    setUnpriced(
      Array.isArray(response.data.unpriced_models)
        ? response.data.unpriced_models
        : [],
    );
    setVersion(response.data.version);
    setConflict(false);
  };
  const load = async () => {
    setLoading(true);
    setError('');
    try {
      accept((await API.get(ENTERPRISE_PRICEBOOK_URL)).data);
    } catch (e) {
      setError(e.message);
    } finally {
      setLoading(false);
    }
  };
  useEffect(() => {
    load();
  }, []);
  useEffect(() => {
    if (categoryJump?.category) {
      setCategory(categoryJump.category);
    }
  }, [categoryJump?.category, categoryJump?.nonce]);
  useEffect(() => {
    onDirtyChange?.(changed.length > 0);
  }, [changed.length, onDirtyChange]);
  useEffect(() => {
    if (!changed.length) return;
    const guard = (event) => {
      event.preventDefault();
      event.returnValue = '';
    };
    window.addEventListener('beforeunload', guard);
    return () => window.removeEventListener('beforeunload', guard);
  }, [changed.length]);
  const refresh = () => {
    if (!changed.length) return load();
    Modal.confirm({
      title: t('放弃未保存的价格修改？'),
      content: t('重新加载会用最新价格替换当前修改。'),
      okText: t('重新加载'),
      cancelText: t('取消'),
      onOk: load,
    });
  };
  const save = async () => {
    if (!valid || busy || conflict || version === null) return;
    setSaving(true);
    setError('');
    try {
      accept(
        (
          await API.put(ENTERPRISE_PRICEBOOK_URL, {
            prices,
            expected_version: version,
          })
        ).data,
      );
      setNotice('');
      showSuccess(t('企业价格已保存'));
    } catch (e) {
      if (e.response?.status === 409) {
        setConflict(true);
        setError(
          t(
            '企业价格已被其他管理员更新。当前修改已保留，请记录修改后重新加载最新价格。',
          ),
        );
      } else setError(e.response?.data?.message || e.message);
    } finally {
      setSaving(false);
    }
  };
  const readImport = async (event) => {
    const file = event.target.files?.[0];
    event.target.value = '';
    if (!file) return;
    setImporting(true);
    setError('');
    try {
      if (file.size > 2 * 1024 * 1024) throw new Error('size_limit');
      const imported = parseEnterprisePriceImport(await file.text());
      stageEnterprisePriceImport(prices, imported);
      setPendingImport(imported);
    } catch {
      setError(
        t(
          '导入失败：请使用有效的人民币价目 JSON 文件，检查重复模型、必填价格和文件大小（最多 2 MB）。',
        ),
      );
    } finally {
      setImporting(false);
    }
  };
  const applyImport = () => {
    setPrices((previous) =>
      stageEnterprisePriceImport(previous, pendingImport),
    );
    setNotice(t('价格已导入草稿，请检查后点击保存价格。'));
    setPendingImport(null);
    setSearch('');
    setCategory('all');
  };
  const unit = (entry, meta, name) => t(enterpriseUnitLabel(entry, meta, name));

  const filterTabs = [
    { key: 'all', label: t('全部'), count: categoryCounts.all },
    { key: 'tokens', label: t('文本'), count: categoryCounts.tokens },
    { key: 'image', label: t('图片 / 按次'), count: categoryCounts.image },
    { key: 'video', label: t('视频'), count: categoryCounts.video },
    { key: 'unpriced', label: t('未定价'), count: categoryCounts.unpriced },
  ];

  const totalEntries = Object.keys(prices).length;
  const totalModels = grouped.items.length;

  return (
    <section
      className='global-pricebook enterprise-pricebook'
      aria-label={t('企业站价格')}
    >
      <header className='gpb-header'>
        <div>
          <div className='gpb-eyebrow'>{t('人民币价格')}</div>
          <h2>{t('企业站价格')}</h2>
          <p>
            {t(
              '独立设置企业客户人民币价格，BeefTV 官网与桌面端售价均以此处为准。',
            )}
          </p>
        </div>
        <Tag color='blue' size='large'>
          CNY · ¥
        </Tag>
      </header>
      <div className='gpb-toolbar epb-toolbar'>
        <Input
          prefix={<IconSearch />}
          placeholder={t('搜索模型')}
          aria-label={t('搜索模型')}
          value={search}
          onChange={setSearch}
          showClear
        />
        <input
          ref={fileInput}
          type='file'
          accept='.json,application/json'
          hidden
          onChange={readImport}
        />
        <div className='epb-actions'>
          <Button
            disabled={busy || version === null || conflict}
            onClick={() => fileInput.current?.click()}
          >
            {t('导入价目文件')}
          </Button>
          <Button icon={<IconRefresh />} disabled={busy} onClick={refresh}>
            {t('重新加载')}
          </Button>
          <Button
            theme='solid'
            icon={<IconSave />}
            loading={saving}
            disabled={
              busy || !changed.length || !valid || conflict || version === null
            }
            onClick={save}
          >
            {t('保存价格')}
          </Button>
        </div>
      </div>
      <div className='epb-filters' role='group' aria-label={t('按类型筛选')}>
        {filterTabs.map((tab) => (
          <Button
            key={tab.key}
            size='small'
            aria-pressed={category === tab.key}
            theme={category === tab.key ? 'solid' : 'light'}
            type={
              tab.key === 'unpriced' && tab.count > 0 && category !== tab.key
                ? 'danger'
                : category === tab.key
                  ? 'primary'
                  : 'tertiary'
            }
            onClick={() => setCategory(tab.key)}
          >
            {tab.label} ({tab.count})
          </Button>
        ))}
      </div>
      <div className='gpb-caption' aria-live='polite'>
        <span>
          {t('共 {{count}} 个已定价模型', {
            count: totalModels,
          })}
          {totalEntries !== totalModels
            ? t('（含 {{entries}} 条价目）', { entries: totalEntries })
            : ''}
          {unpriced.length
            ? t('，{{count}} 个分组模型还没有价格', {
                count: unpriced.length,
              })
            : ''}
        </span>
        <span>
          {changedModelCount
            ? t('{{count}} 个模型未保存', { count: changedModelCount })
            : t('无未保存修改')}
        </span>
      </div>
      {notice && (
        <p className='epb-notice' role='status'>
          {notice}
        </p>
      )}
      {error && (
        <div className='gpb-unpriced' role='alert'>
          {error}
        </div>
      )}
      {!valid && (
        <div className='gpb-unpriced' role='alert'>
          {t(
            '输入单价、按次单价和视频输出单价必须大于 0；其他价格不得为负数，阈值须为正整数。',
          )}
          {invalidNames.length > 0 && (
            <p className='epb-invalid-models'>{invalidNames.join('、')}</p>
          )}
        </div>
      )}
      <Spin spinning={loading}>
        <div className='gpb-list'>
          {missing.map((item) => (
            <article className='gpb-model epb-model' key={item.model_name}>
              <div className='gpb-name'>
                <strong>{item.model_name}</strong>
                <small>{t('企业分组已启用，还没有价格')}</small>
              </div>
              {item.billing === 'video' ? (
                <p>{t('这个视频模型还没有企业价格。')}</p>
              ) : (
                <label className='epb-field'>
                  <span>
                    {item.billing === 'tokens' ? t('输入') : t('每次调用')}
                  </span>
                  <InputNumber
                    aria-label={`${item.model_name} ${t('价格')}`}
                    min={0}
                    disabled={busy}
                    value={unpricedDrafts[item.model_name]}
                    onChange={(value) =>
                      setUnpricedDrafts((previous) => ({
                        ...previous,
                        [item.model_name]: value,
                      }))
                    }
                  />
                  <small>
                    {item.billing === 'tokens'
                      ? t('元 / 百万 Tokens')
                      : t('元 / 次')}
                  </small>
                  <Button
                    disabled={busy || !(unpricedDrafts[item.model_name] > 0)}
                    onClick={() =>
                      startPrice(item, unpricedDrafts[item.model_name])
                    }
                  >
                    {t('添加')}
                  </Button>
                </label>
              )}
            </article>
          ))}
          {visibleItems.map((item) => {
            if (item.kind === 'image-matrix') {
              const { group } = item;
              const groupChangedKeys = group.allKeys.filter((key) =>
                changedSet.has(key),
              );
              const groupInvalidKeys = group.allKeys.filter((key) =>
                invalidSet.has(key),
              );
              const hasUserOverride = Object.hasOwn(expandedGroups, item.id);
              const isOpen =
                groupInvalidKeys.length > 0
                  ? true
                  : hasUserOverride
                    ? expandedGroups[item.id]
                    : shouldAutoExpandImageTierGroup(group, search);
              const summary = summarizeImageTierGroup(
                group,
                (key) => prices[key]?.fixed_cny,
              );
              const rangeText =
                summary.minPrice === null
                  ? '—'
                  : summary.minPrice === summary.maxPrice
                    ? formatCompactPrice(summary.minPrice, '¥')
                    : `${formatCompactPrice(summary.minPrice, '¥')}–${formatCompactPrice(summary.maxPrice, '¥')}`;
              const toggleOpen = () => {
                setExpandedGroups((previous) => ({
                  ...previous,
                  [item.id]: !isOpen,
                }));
              };

              const panelId = `epb-matrix-${group.baseName}`;
              const updateMatrixCell = (key, value) => {
                setExpandedGroups((previous) =>
                  Object.hasOwn(previous, item.id)
                    ? previous
                    : { ...previous, [item.id]: true },
                );
                setPrices((previous) => {
                  const isBlank =
                    value === '' || value === null || value === undefined;
                  if (!Object.hasOwn(previous, key)) {
                    if (isBlank) return previous;
                    return {
                      ...previous,
                      [key]: { fixed_cny: value, input_cny: 0, output_cny: 0 },
                    };
                  }
                  if (isBlank && !Object.hasOwn(saved, key)) {
                    const next = { ...previous };
                    delete next[key];
                    return next;
                  }
                  return {
                    ...previous,
                    [key]: updateEnterpriseField(
                      previous[key],
                      ['fixed_cny'],
                      value,
                    ),
                  };
                });
              };

              return (
                <article
                  className={`gpb-model epb-matrix-card ${groupChangedKeys.length > 0 ? 'gpb-changed' : ''}`}
                  key={item.id}
                >
                  <button
                    type='button'
                    className='epb-matrix-header'
                    aria-expanded={isOpen}
                    aria-controls={panelId}
                    onClick={toggleOpen}
                  >
                    <span className='epb-matrix-title'>
                      <span className='epb-matrix-name-row'>
                        <strong>{group.baseName}</strong>
                        <span className='epb-pill epb-pill-blue'>
                          {t('{{count}} 档', { count: summary.tierCount })}
                        </span>
                        {groupChangedKeys.length > 0 && (
                          <span className='epb-pill epb-pill-amber'>
                            {t('已改 {{count}} 项', {
                              count: groupChangedKeys.length,
                            })}
                          </span>
                        )}
                        {groupInvalidKeys.length > 0 && (
                          <span className='epb-pill epb-pill-red'>
                            {t('价格无效')}
                          </span>
                        )}
                      </span>
                      <small className='epb-matrix-summary'>
                        {summary.minPrice !== null
                          ? `${rangeText} / ${t('张')}`
                          : summary.basePrice !== null
                            ? `${formatCompactPrice(summary.basePrice, '¥')} / ${t('张')}`
                            : `— / ${t('张')}`}
                        {summary.referencePrice !== null
                          ? ` · ${t('参考图')} ${formatCompactPrice(summary.referencePrice, '¥')}`
                          : ''}
                        {summary.minPrice !== null && summary.basePrice !== null
                          ? ` · ${t('兜底')} ${formatCompactPrice(summary.basePrice, '¥')}`
                          : ''}
                      </small>
                    </span>
                    <span className='epb-matrix-action'>
                      <span>{isOpen ? t('收起') : t('展开价目表')}</span>
                      {isOpen ? <IconChevronUp /> : <IconChevronDown />}
                    </span>
                  </button>
                  {isOpen && (
                    <div className='epb-matrix-body' id={panelId}>
                      <ImageTierMatrixEditor
                        group={group}
                        allowCreateTier
                        getValue={(key) => prices[key]?.fixed_cny}
                        onChange={updateMatrixCell}
                        isChanged={(key) => changedSet.has(key)}
                        isInvalid={(key) => invalidSet.has(key)}
                        currencyPrefix='¥'
                        unitText={t('元 / 张')}
                        referenceUnitText={t('元 / 张')}
                        fallbackUnitText={t('元 / 次')}
                        disabled={busy}
                      />
                    </div>
                  )}
                </article>
              );
            }

            const name = item.key;
            const entry = prices[name];
            const meta = modelMeta[name] || null;
            const entryUnit = unit(entry, meta, name);
            const videoPreview = computeEnterpriseVideoPreview(entry, meta);
            return (
              <article
                className={`gpb-model epb-model ${changedSet.has(name) ? 'gpb-changed' : ''}`}
                key={item.id}
              >
                <div className='gpb-name'>
                  <strong>{name}</strong>
                  <small>{entryUnit}</small>
                  {entry.video_pricing?.mode === 'combined_seconds' && (
                    <small>{t('输出与参考视频合并时长计费')}</small>
                  )}
                  {entry.video_pricing?.mode === 'kling_v4_seconds' && (
                    <small>{t('Kling 4.0 按秒计费（支持含视频输入与 HDR 附加费）')}</small>
                  )}
                  {meta?.note && <small>{meta.note}</small>}
                </div>
                <div className='epb-fields'>
                  {enterprisePriceFields(entry, meta, name, saved[name]).map(
                    (field) => {
                    const label = `${field.resolution ? `${field.resolution} · ` : ''}${t(field.label)}`;
                    return (
                      <label className='epb-field' key={field.path.join('.')}>
                        <span>{label}</span>
                        <InputNumber
                          aria-label={`${name} ${label}`}
                          min={field.tokens ? 1 : 0}
                          max={
                            field.ratio ? 100 : field.seconds ? 30 : undefined
                          }
                          precision={
                            field.tokens || field.seconds ? 0 : undefined
                          }
                          disabled={busy}
                          value={enterpriseFieldValue(entry, field.path)}
                          onChange={(value) =>
                            setPrices((previous) => ({
                              ...previous,
                              [name]: updateEnterpriseField(
                                previous[name],
                                field.path,
                                value,
                              ),
                            }))
                          }
                        />
                        <small>
                          {field.tokens
                            ? 'Tokens'
                            : field.ratio
                              ? t('倍')
                              : field.seconds
                                ? t('秒')
                                : field.path.at(-1) === 'reference_image'
                                  ? t('元 / 张')
                                  : entryUnit}
                        </small>
                      </label>
                    );
                  })}
                  {videoPreview?.kind === 'multiplier_seconds' && (
                    <div className='epb-preview'>
                      <span className='epb-preview-values'>
                        {t('换算单价')}：
                        {videoPreview.tiers
                          .map(
                            (tier) =>
                              `${tier.resolution} ¥${tier.price}/${t('秒')}`,
                          )
                          .join(' · ')}
                      </span>
                      {videoPreview.discountLabel && (
                        <span className='epb-pill epb-pill-blue'>
                          {videoPreview.discountLabel}
                        </span>
                      )}
                      {videoPreview.hasOfficial && (
                        <span className='epb-preview-official'>
                          {t('官方参考')}：
                          {videoPreview.tiers
                            .filter((tier) => tier.official !== null)
                            .map((tier) => `${tier.resolution} ¥${tier.official}`)
                            .join(' / ')}
                        </span>
                      )}
                    </div>
                  )}
                  {videoPreview?.kind === 'video_official' &&
                    videoPreview.discountLabel && (
                      <div className='epb-preview'>
                        <span className='epb-pill epb-pill-blue'>
                          {videoPreview.discountLabel}
                        </span>
                        <span className='epb-preview-official'>
                          {t('官方参考')}：
                          {videoPreview.mode === 'tokens'
                            ? `${videoPreview.tiers
                                .map((tier) => {
                                  const parts = [];
                                  if (tier.officialOutput)
                                    parts.push(`¥${tier.officialOutput}`);
                                  if (tier.officialInput)
                                    parts.push(`含参考 ¥${tier.officialInput}`);
                                  return `${tier.resolution} ${parts.join(' / ')}`;
                                })
                                .join(' · ')}（${t('元 / 百万视频 Tokens')}）`
                            : videoPreview.tiers
                                .map(
                                  (tier) =>
                                    `${tier.resolution} ¥${tier.official}/${t('秒')}`,
                                )
                                .join(' · ')}
                        </span>
                      </div>
                    )}
                </div>
              </article>
            );
          })}
          {!visibleItems.length && !missing.length && (
            <div className='epb-empty'>
              {loading
                ? t('正在加载企业价格…')
                : error
                  ? t('企业价格暂不可用，请重新加载。')
                  : search || category !== 'all'
                    ? t('没有匹配的模型')
                    : t('暂无企业模型价格')}
            </div>
          )}
        </div>
      </Spin>
      <Modal
        visible={pendingImport !== null}
        title={t('检查导入价格')}
        okText={t('导入草稿')}
        cancelText={t('取消')}
        onOk={applyImport}
        onCancel={() => setPendingImport(null)}
      >
        <p>
          {t('将新增 {{added}} 个模型，更新 {{updated}} 个模型。', {
            added: Object.keys(pendingImport || {}).filter(
              (name) => !Object.hasOwn(prices, name),
            ).length,
            updated: Object.keys(pendingImport || {}).filter((name) =>
              Object.hasOwn(prices, name),
            ).length,
          })}
        </p>
        <p>
          {t(
            '已有模型会采用文件中的价格，未包含的模型保持不变。导入后仍需手动保存。',
          )}
        </p>
      </Modal>
    </section>
  );
}
