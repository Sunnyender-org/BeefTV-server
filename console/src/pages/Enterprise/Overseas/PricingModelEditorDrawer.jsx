import React, { useEffect, useMemo, useState } from 'react';
import {
  Banner,
  Button,
  Input,
  InputNumber,
  Modal,
  Select,
  SideSheet,
  Tag,
} from '@douyinfe/semi-ui';
import { API, showSuccess } from '../../../helpers';
import { videoTokenSecondCNY } from '../../../helpers/video-token-pricing';
import {
  ENTERPRISE_PRICEBOOK_URL,
  enterpriseFieldValue,
  enterprisePriceFields,
  enterpriseUnitLabel,
  updateEnterpriseField,
} from '../../Setting/Ratio/enterprise-cny-pricebook-state';
import {
  ENTERPRISE_DISPLAY_KIND_LABELS,
  ENTERPRISE_DISPLAY_KIND_OPTIONS,
  ENTERPRISE_PRICING_DISPLAY_OPTION_KEY,
  buildEnterprisePricingDisplayValue,
  hasCustomDisplayOverride,
  validateEnterprisePricingDisplayDraft,
} from '../../Setting/Ratio/enterprise-pricing-display-state';
import {
  OFFICIAL_MODEL_PRICES_OPTION_KEY,
  buildOfficialModelPricesOptionValue,
  perRequestOfficialUnitSuffix,
  positiveOfficialPriceOrNull,
} from '../../Setting/Ratio/official-model-price-state';
import ImageTierMatrixEditor from '../../Setting/Ratio/components/ImageTierMatrixEditor';
import {
  applyModelDisplayEdit,
  applyModelOfficialEdit,
  cloneValue,
  computeLiveOfficialPreview,
  createModelDisplayDraft,
  createModelOfficialDraft,
  createModelPriceDraft,
  hasModelDisplayChanges,
  hasModelOfficialChanges,
  hasModelPriceDraftChanges,
  mergeModelPriceDraftIntoPricebook,
  officialEditorKind,
  officialPerSecondResolutionsForModel,
  resolveEditableModelPrice,
  validateModelPriceDraft,
} from './pricing-admin-state';
import './pricing-admin-editor.css';

const formatPriceNum = (value) => {
  const n = Number(value);
  if (!Number.isFinite(n)) return '—';
  return Number(n.toFixed(6)).toString();
};

const isPriceInputEmpty = (value) =>
  value === '' || value === null || value === undefined;

const numericOrEmpty = (value) =>
  isPriceInputEmpty(value) ? '' : Number(value);

export default function PricingModelEditorDrawer({
  visible,
  modelOptions = [],
  initialModelName = '',
  adminState,
  onClose,
  onReloadAdmin,
  onAfterSave,
  onRefreshPublicPrices,
  onPricebookSynced,
  onOptionsSynced,
  onStageDraft,
}) {
  const [selectedModelName, setSelectedModelName] = useState(initialModelName);
  const reloadNonce = adminState?.reloadNonce || 0;
  const [modelDraft, setModelDraft] = useState({});
  const [trackedKeys, setTrackedKeys] = useState([]);
  const [overrideActivated, setOverrideActivated] = useState(false);
  const [officialEntry, setOfficialEntry] = useState({});
  const [officialReset, setOfficialReset] = useState(false);
  const [displayEntry, setDisplayEntry] = useState({
    display_kind: '',
    sort_order: '',
    display_name: '',
    feature_project: '',
  });
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const [conflict, setConflict] = useState(false);

  const activeOption = useMemo(() => {
    if (!modelOptions.length) {
      return { modelName: selectedModelName, label: selectedModelName, row: null };
    }
    return (
      modelOptions.find((item) => item.modelName === selectedModelName) ||
      modelOptions[0]
    );
  }, [modelOptions, selectedModelName]);

  const activeModelName = activeOption?.modelName || '';
  const activeRow = activeOption?.row || null;
  const prices = adminState?.prices || {};
  const modelMeta = adminState?.modelMeta || {};
  const grouped = adminState?.grouped || null;
  const unpriced = adminState?.unpriced || [];
  const version = adminState?.version ?? null;
  const savedOfficialDraft = adminState?.officialDraft || {};
  const officialBuiltin = adminState?.officialBuiltin || {};
  const savedDisplayOverrides = adminState?.displayOverrides || {};

  const target = useMemo(
    () =>
      resolveEditableModelPrice({
        modelName: activeModelName,
        prices,
        grouped,
        unpriced,
        row: activeRow,
      }),
    [activeModelName, prices, grouped, unpriced, activeRow],
  );

  const meta = modelMeta?.[activeModelName] || null;
  const officialSnapshot = useMemo(
    () =>
      createModelOfficialDraft(
        activeModelName,
        savedOfficialDraft,
        officialBuiltin,
      ),
    [activeModelName, savedOfficialDraft, officialBuiltin],
  );

  useEffect(() => {
    if (visible) {
      setSelectedModelName(
        initialModelName || modelOptions[0]?.modelName || '',
      );
    }
  }, [visible, initialModelName, modelOptions]);

  useEffect(() => {
    if (!visible || !activeModelName) return;
    setError('');
    setConflict(false);
    setOverrideActivated(false);

    if (target.kind === 'unpriced' && target.defaultEntry) {
      setModelDraft({ [target.key]: cloneValue(target.defaultEntry) });
      setTrackedKeys([target.key]);
    } else {
      setModelDraft(createModelPriceDraft(target, prices));
      setTrackedKeys(target.keys ? [...target.keys] : []);
    }

    setOfficialEntry(cloneValue(officialSnapshot.entry || {}));
    setOfficialReset(false);
    setDisplayEntry(
      createModelDisplayDraft(activeModelName, savedDisplayOverrides),
    );
    // Intentionally re-seed local form drafts only when opening, switching models,
    // or explicitly reloading after conflict so mid-save syncs do not wipe other sections.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [visible, activeModelName, reloadNonce]);

  const effectivePriceKind =
    overrideActivated && target.kind === 'code-default'
      ? 'entry'
      : target.kind === 'unpriced'
        ? 'entry'
        : target.kind;

  const activeEntryKey =
    effectivePriceKind === 'entry'
      ? target.key || activeModelName
      : activeModelName;
  const activeEntry =
    effectivePriceKind === 'entry' ? modelDraft[activeEntryKey] || null : null;
  const savedEntry = prices?.[activeEntryKey] || null;

  const priceFields = useMemo(() => {
    if (effectivePriceKind !== 'entry' || !activeEntry) return [];
    return enterprisePriceFields(activeEntry, meta, activeEntryKey, savedEntry);
  }, [effectivePriceKind, activeEntry, meta, activeEntryKey, savedEntry]);

  const priceChanged = useMemo(
    () => hasModelPriceDraftChanges(prices, modelDraft, trackedKeys),
    [prices, modelDraft, trackedKeys],
  );
  const priceValid = useMemo(
    () => validateModelPriceDraft(modelDraft),
    [modelDraft],
  );

  const officialChanged = useMemo(
    () =>
      hasModelOfficialChanges({
        modelName: activeModelName,
        savedOfficialDraftMap: savedOfficialDraft,
        officialBuiltinMap: officialBuiltin,
        localEntry: officialEntry,
        resetToDefault: officialReset,
      }),
    [
      activeModelName,
      savedOfficialDraft,
      officialBuiltin,
      officialEntry,
      officialReset,
    ],
  );

  const displayChanged = useMemo(
    () =>
      hasModelDisplayChanges(
        activeModelName,
        savedDisplayOverrides,
        displayEntry,
      ),
    [activeModelName, savedDisplayOverrides, displayEntry],
  );

  const displayValidationError = useMemo(() => {
    if (!displayChanged) return '';
    return validateEnterprisePricingDisplayDraft(
      applyModelDisplayEdit(
        activeModelName,
        savedDisplayOverrides,
        displayEntry,
      ),
    );
  }, [displayChanged, activeModelName, savedDisplayOverrides, displayEntry]);

  const hasAnyChanges = priceChanged || officialChanged || displayChanged;
  const canSave =
    Boolean(adminState?.loaded) &&
    hasAnyChanges &&
    !saving &&
    !conflict &&
    (!priceChanged || (priceValid && version !== null)) &&
    !displayValidationError;

  const effectiveOfficialForPreview = officialReset
    ? officialSnapshot.builtin || {}
    : officialEntry;

  const livePreview = useMemo(
    () =>
      computeLiveOfficialPreview({
        modelName: activeModelName,
        targetKind: effectivePriceKind,
        entry: activeEntry,
        modelDraft,
        meta,
        officialEntry: effectiveOfficialForPreview,
        row: activeRow,
      }),
    [
      activeModelName,
      effectivePriceKind,
      activeEntry,
      modelDraft,
      meta,
      effectiveOfficialForPreview,
      activeRow,
    ],
  );

  const officialKind = useMemo(
    () =>
      officialEditorKind({
        modelName: activeModelName,
        priceTargetKind: effectivePriceKind,
        entry: activeEntry,
        meta,
        row: activeRow,
        officialEntry: effectiveOfficialForPreview,
      }),
    [
      activeModelName,
      effectivePriceKind,
      activeEntry,
      meta,
      activeRow,
      effectiveOfficialForPreview,
    ],
  );

  const officialResolutions = useMemo(
    () =>
      officialPerSecondResolutionsForModel({
        entry: activeEntry,
        meta,
        row: activeRow,
        officialEntry: effectiveOfficialForPreview,
      }),
    [activeEntry, meta, activeRow, effectiveOfficialForPreview],
  );

  const requestSwitchModel = (nextModelName) => {
    if (!nextModelName || nextModelName === activeModelName) return;
    if (!hasAnyChanges) {
      setSelectedModelName(nextModelName);
      return;
    }
    Modal.confirm({
      title: '切换前放弃未保存修改？',
      content: '当前型号的修改尚未保存，切换后会丢弃这些改动。',
      okText: '放弃并切换',
      cancelText: '继续编辑',
      onOk: () => setSelectedModelName(nextModelName),
    });
  };

  const requestClose = () => {
    if (saving) return;
    if (!hasAnyChanges) {
      onClose?.();
      return;
    }
    Modal.confirm({
      title: '放弃未保存的价格修改？',
      content: '关闭编辑面板会丢弃当前未保存的修改。',
      okText: '放弃并关闭',
      cancelText: '继续编辑',
      onOk: () => onClose?.(),
    });
  };

  const activateSelfHostedOverride = () => {
    if (target.kind !== 'code-default' || !target.defaultEntry) return;
    setOverrideActivated(true);
    setModelDraft({ [target.key]: cloneValue(target.defaultEntry) });
    setTrackedKeys([target.key]);
  };

  const updateEntryField = (path, value) => {
    setModelDraft((prev) => {
      const current = prev[activeEntryKey];
      if (!current) return prev;
      return {
        ...prev,
        [activeEntryKey]: updateEnterpriseField(
          current,
          path,
          numericOrEmpty(value),
        ),
      };
    });
  };

  const updateTierKeyPrice = (key, rawValue) => {
    setModelDraft((prev) => {
      const existsInSaved = Object.prototype.hasOwnProperty.call(prices, key);
      if (isPriceInputEmpty(rawValue)) {
        if (!existsInSaved) {
          if (!Object.prototype.hasOwnProperty.call(prev, key)) return prev;
          const next = { ...prev };
          delete next[key];
          return next;
        }
        return {
          ...prev,
          [key]: {
            ...(prev[key] || { input_cny: 0, output_cny: 0 }),
            fixed_cny: '',
          },
        };
      }
      const nextNum = Number(rawValue);
      return {
        ...prev,
        [key]: {
          ...(prev[key] || { input_cny: 0, output_cny: 0 }),
          fixed_cny: nextNum,
        },
      };
    });
  };

  const updateMidjourneyTier = (key, rawValue, { allowDelete = false } = {}) => {
    setModelDraft((prev) => {
      if (isPriceInputEmpty(rawValue)) {
        if (allowDelete) {
          const next = { ...prev };
          delete next[key];
          return next;
        }
        return {
          ...prev,
          [key]: {
            ...(prev[key] || { input_cny: 0, output_cny: 0 }),
            fixed_cny: '',
          },
        };
      }
      return {
        ...prev,
        [key]: {
          ...(prev[key] || { input_cny: 0, output_cny: 0 }),
          fixed_cny: Number(rawValue),
        },
      };
    });
  };

  const updateOfficialField = (field, value) => {
    setOfficialReset(false);
    setOfficialEntry((prev) => ({
      ...prev,
      [field]: isPriceInputEmpty(value) ? '' : value,
    }));
  };

  const updateOfficialPerSecond = (resolution, value) => {
    setOfficialReset(false);
    setOfficialEntry((prev) => ({
      ...prev,
      per_second: {
        ...(prev.per_second || {}),
        [resolution]: isPriceInputEmpty(value) ? '' : Number(value),
      },
    }));
  };

  const handleResetOfficial = () => {
    setOfficialReset(true);
    setOfficialEntry(cloneValue(officialSnapshot.builtin || {}));
  };

  const updateDisplayField = (field, value) => {
    setDisplayEntry((prev) => ({
      ...prev,
      [field]: value ?? '',
    }));
  };

  const handleResetDisplay = () => {
    setDisplayEntry({
      display_kind: '',
      sort_order: '',
      display_name: '',
      feature_project: '',
    });
  };

  const handleSave = async () => {
    if (!canSave) return;
    if (onStageDraft) {
      setError('');
      let nextPrices = null;
      let nextOfficialDraft = null;
      let nextDisplayOverrides = null;
      if (priceChanged) {
        nextPrices = mergeModelPriceDraftIntoPricebook(
          prices,
          modelDraft,
          trackedKeys,
        );
      }
      if (officialChanged) {
        nextOfficialDraft = applyModelOfficialEdit({
          modelName: activeModelName,
          savedOfficialDraftMap: savedOfficialDraft,
          localEntry: officialEntry,
          resetToDefault: officialReset,
        });
      }
      if (displayChanged) {
        nextDisplayOverrides = applyModelDisplayEdit(
          activeModelName,
          savedDisplayOverrides,
          displayEntry,
        );
        const validationErr =
          validateEnterprisePricingDisplayDraft(nextDisplayOverrides);
        if (validationErr) {
          setError(validationErr);
          return;
        }
      }
      onStageDraft({
        modelName: activeModelName,
        prices: nextPrices,
        officialDraft: nextOfficialDraft,
        displayOverrides: nextDisplayOverrides,
      });
      onClose?.();
      return;
    }
    setSaving(true);
    setError('');
    let savedAnySection = false;
    try {
      if (priceChanged) {
        const mergedPrices = mergeModelPriceDraftIntoPricebook(
          prices,
          modelDraft,
          trackedKeys,
        );
        const res = await API.put(
          ENTERPRISE_PRICEBOOK_URL,
          {
            prices: mergedPrices,
            expected_version: version,
          },
          { skipErrorHandler: true },
        );
        if (!res?.data?.success || !res?.data?.data?.prices) {
          throw new Error(res?.data?.message || '保存企业售价失败');
        }
        savedAnySection = true;
        setTrackedKeys(Object.keys(modelDraft));
        onPricebookSynced?.(res.data.data);
      }

      if (officialChanged) {
        const nextOfficialMap = applyModelOfficialEdit({
          modelName: activeModelName,
          savedOfficialDraftMap: savedOfficialDraft,
          localEntry: officialEntry,
          resetToDefault: officialReset,
        });
        const res = await API.put(
          '/api/option/',
          {
            key: OFFICIAL_MODEL_PRICES_OPTION_KEY,
            value: buildOfficialModelPricesOptionValue(nextOfficialMap),
          },
          { skipErrorHandler: true },
        );
        if (!res?.data?.success) {
          throw new Error(res?.data?.message || '保存官方参考价失败');
        }
        savedAnySection = true;
        onOptionsSynced?.({ officialDraft: nextOfficialMap });
      }

      if (displayChanged) {
        const nextDisplayMap = applyModelDisplayEdit(
          activeModelName,
          savedDisplayOverrides,
          displayEntry,
        );
        const validationErr =
          validateEnterprisePricingDisplayDraft(nextDisplayMap);
        if (validationErr) {
          throw new Error(validationErr);
        }
        const res = await API.put(
          '/api/option/',
          {
            key: ENTERPRISE_PRICING_DISPLAY_OPTION_KEY,
            value: buildEnterprisePricingDisplayValue(nextDisplayMap),
          },
          { skipErrorHandler: true },
        );
        if (!res?.data?.success) {
          throw new Error(res?.data?.message || '保存页面展示设置失败');
        }
        savedAnySection = true;
        onOptionsSynced?.({ displayOverrides: nextDisplayMap });
      }

      showSuccess('已保存并刷新价格页');
      await onAfterSave?.();
      onClose?.();
    } catch (err) {
      if (savedAnySection) {
        onRefreshPublicPrices?.();
      }
      if (err?.response?.status === 409) {
        setConflict(true);
        setError(
          '企业价目表已被其他管理员更新。当前输入已保留以便核对，点击「加载最新价格」将用最新数据替换当前表单并重新编辑。',
        );
      } else {
        setError(
          err?.response?.data?.message || err?.message || '保存失败，请重试',
        );
      }
    } finally {
      setSaving(false);
    }
  };

  const changedSections = [
    priceChanged ? '企业站售价' : null,
    officialChanged ? '官方参考价' : null,
    displayChanged ? '页面展示' : null,
  ].filter(Boolean);

  const unitLabel =
    effectivePriceKind === 'entry' && activeEntry
      ? enterpriseUnitLabel(activeEntry, meta, activeEntryKey)
      : '';

  const officialStatusTag = officialReset
    ? officialSnapshot.hasBuiltin
      ? { color: 'blue', text: '将恢复内置默认' }
      : { color: 'grey', text: '将清空参考价' }
    : officialChanged
      ? { color: 'green', text: '待保存自定义' }
      : officialSnapshot.status === 'custom'
        ? { color: 'green', text: '已自定义' }
        : officialSnapshot.status === 'builtin'
          ? { color: 'blue', text: '内置默认' }
          : { color: 'grey', text: '未配置' };

  const autoKindLabel =
    activeRow?.display_kind && !activeRow?.display_kind_override
      ? `自动（${ENTERPRISE_DISPLAY_KIND_LABELS[activeRow.display_kind] || activeRow.display_kind}）`
      : '自动分类（按系统规则）';

  const perReqSuffix = perRequestOfficialUnitSuffix({
    model_name: activeModelName,
    unit: meta?.unit || activeRow?.unit,
    display_kind: activeRow?.display_kind,
  });

  return (
    <SideSheet
      visible={visible}
      onCancel={requestClose}
      placement='right'
      width={640}
      className='pricing-editor-drawer'
      maskClosable={!hasAnyChanges}
      title={
        <div className='pricing-editor-header'>
          <div className='pricing-editor-title-row'>
            <strong>{activeOption?.label || activeModelName || '编辑价格'}</strong>
            {livePreview?.discountLabel ? (
              <Tag color='green' size='small'>
                {livePreview.discountLabel}
              </Tag>
            ) : null}
          </div>
          {activeModelName &&
          activeOption?.label &&
          activeOption.label !== activeModelName ? (
            <code className='pricing-editor-model-code'>{activeModelName}</code>
          ) : null}
        </div>
      }
      footer={
        <div className='pricing-editor-footer'>
          <span className='pricing-editor-footer-status'>
            {changedSections.length > 0
              ? onStageDraft
                ? `已修改：${changedSections.join('、')} · 暂存后点击页面顶部「保存改动」统一生效`
                : `已修改：${changedSections.join('、')}`
              : '未修改'}
          </span>
          <div className='pricing-editor-footer-actions'>
            {conflict ? (
              <Button
                onClick={async () => {
                  const ok = await onReloadAdmin?.();
                  if (ok !== false) {
                    setConflict(false);
                    setError('');
                  } else {
                    setError('重新加载最新价格失败，请稍后重试。');
                  }
                }}
              >
                加载最新价格
              </Button>
            ) : null}
            <Button onClick={requestClose} disabled={saving}>
              取消
            </Button>
            <Button
              theme='solid'
              type='primary'
              loading={saving}
              disabled={!canSave}
              onClick={handleSave}
              className='pricing-editor-save-btn'
            >
              {onStageDraft ? '应用到草稿' : '保存并生效'}
            </Button>
          </div>
        </div>
      }
    >
      <div className='pricing-editor-body'>
        {modelOptions.length > 1 ? (
          <div className='pricing-editor-variants'>
            <span className='pricing-editor-variants-label'>选择子型号</span>
            <div className='pricing-editor-variant-pills'>
              {modelOptions.map((option) => {
                const active = option.modelName === activeModelName;
                return (
                  <button
                    key={option.modelName}
                    type='button'
                    className={`pricing-editor-variant-pill${active ? ' is-active' : ''}`}
                    onClick={() => requestSwitchModel(option.modelName)}
                  >
                    {option.label || option.modelName}
                  </button>
                );
              })}
            </div>
          </div>
        ) : null}

        {error ? (
          <Banner
            type={conflict ? 'warning' : 'danger'}
            bordered
            fullMode={false}
            description={error}
            closeIcon={null}
            className='pricing-editor-banner'
          />
        ) : null}

        {/* Section 1: Enterprise CNY Sell Price */}
        <section className='pricing-editor-section'>
          <div className='pricing-editor-section-head'>
            <div>
              <h3>企业站售价</h3>
              <p>实时计费权威（人民币 CNY），保存后立即生效。</p>
            </div>
            {unitLabel ? <Tag size='small'>{unitLabel}</Tag> : null}
          </div>

          {effectivePriceKind === 'image-matrix' && target.group ? (
            <div className='pricing-editor-matrix-wrap'>
              <ImageTierMatrixEditor
                group={target.group}
                getValue={(key) => modelDraft?.[key]?.fixed_cny}
                onChange={updateTierKeyPrice}
                isChanged={(key) =>
                  JSON.stringify(prices?.[key]) !==
                  JSON.stringify(modelDraft?.[key])
                }
                isInvalid={(key) =>
                  Object.prototype.hasOwnProperty.call(modelDraft, key) &&
                  !validateModelPriceDraft({ [key]: modelDraft[key] })
                }
                allowCreateTier
                currencyPrefix='¥'
                unitText='元 / 张'
                referenceUnitText='元 / 张'
                fallbackUnitText='元 / 次'
                disabled={saving || conflict}
              />
            </div>
          ) : effectivePriceKind === 'midjourney' ? (
            <div className='pricing-editor-fields'>
              <label className='pricing-editor-field'>
                <span className='pricing-editor-field-label'>
                  <span>1K 标准（每张）</span>
                  <small>元 / 张</small>
                </span>
                <InputNumber
                  prefix='¥'
                  min={0}
                  step={0.01}
                  hideButtons
                  disabled={saving || conflict}
                  value={
                    modelDraft?.[target.key1k]?.fixed_cny ??
                    (target.baseKey ? modelDraft?.[target.baseKey]?.fixed_cny : undefined)
                  }
                  onChange={(val) =>
                    updateMidjourneyTier(
                      Object.prototype.hasOwnProperty.call(modelDraft, target.key1k) ||
                        !target.baseKey
                        ? target.key1k
                        : target.baseKey,
                      val,
                    )
                  }
                />
              </label>
              <label className='pricing-editor-field'>
                <span className='pricing-editor-field-label'>
                  <span>2K --hd（每张，选填）</span>
                  <small>留空关闭 2K</small>
                </span>
                <InputNumber
                  prefix='¥'
                  min={0}
                  step={0.01}
                  hideButtons
                  placeholder='未开放'
                  disabled={saving || conflict}
                  value={modelDraft?.[target.key2k]?.fixed_cny}
                  onChange={(val) =>
                    updateMidjourneyTier(target.key2k, val, {
                      allowDelete: true,
                    })
                  }
                />
              </label>
              {livePreview?.kind === 'midjourney' ? (
                <div className='pricing-editor-preview'>
                  <span className='pricing-editor-preview-label'>
                    单次 4 张实付
                  </span>
                  <span className='pricing-editor-preview-values'>
                    {livePreview.call1k !== null
                      ? `1K ¥${formatPriceNum(livePreview.call1k)}/次`
                      : '1K 未定价'}
                    {livePreview.call2k !== null
                      ? ` · 2K ¥${formatPriceNum(livePreview.call2k)}/次`
                      : ''}
                  </span>
                </div>
              ) : null}
            </div>
          ) : effectivePriceKind === 'entry' && activeEntry ? (
            <>
              <div className='pricing-editor-fields'>
                {priceFields.map((field) => {
                  const rawVal = enterpriseFieldValue(activeEntry, field.path);
                  const isTokenVideo =
                    activeEntry.video_pricing?.mode === 'tokens' &&
                    field.resolution;
                  const convertedSecond =
                    isTokenVideo && Number(rawVal) > 0
                      ? videoTokenSecondCNY(Number(rawVal), field.resolution)
                      : null;
                  const suffixText = field.seconds
                    ? '秒'
                    : field.tokens
                      ? 'Tokens'
                      : field.ratio
                        ? '×'
                        : field.path[1] === 'reference_image'
                          ? '元 / 张'
                          : unitLabel;
                  return (
                    <label
                      key={field.path.join('.')}
                      className='pricing-editor-field'
                    >
                      <span className='pricing-editor-field-label'>
                        <span>
                          {field.resolution
                            ? `${field.resolution} · ${field.label}`
                            : field.label}
                        </span>
                        <small>{suffixText}</small>
                      </span>
                      <InputNumber
                        prefix={
                          field.seconds || field.tokens || field.ratio
                            ? undefined
                            : '¥'
                        }
                        min={field.tokens ? 1 : 0}
                        max={
                          field.ratio
                            ? 100
                            : field.seconds
                              ? 30
                              : undefined
                        }
                        step={field.seconds || field.tokens ? 1 : 0.01}
                        precision={
                          field.seconds || field.tokens ? 0 : undefined
                        }
                        hideButtons
                        disabled={saving || conflict}
                        value={rawVal}
                        onChange={(val) => updateEntryField(field.path, val)}
                      />
                      {convertedSecond != null ? (
                        <span className='pricing-editor-field-hint'>
                          16:9 24fps 折合 ¥{formatPriceNum(convertedSecond)} / 秒
                        </span>
                      ) : null}
                    </label>
                  );
                })}
              </div>

              {livePreview?.kind === 'multiplier_seconds' ? (
                <div className='pricing-editor-preview'>
                  <span className='pricing-editor-preview-label'>实时换算</span>
                  <span className='pricing-editor-preview-values'>
                    {livePreview.tiers
                      .map(
                        (tier) =>
                          `${tier.resolution} ¥${formatPriceNum(tier.price)}/秒`,
                      )
                      .join(' · ')}
                  </span>
                  {livePreview.hasOfficial ? (
                    <span className='pricing-editor-preview-sub'>
                      官价：
                      {livePreview.tiers
                        .filter((tier) => tier.official !== null)
                        .map(
                          (tier) =>
                            `${tier.resolution} ¥${formatPriceNum(tier.official)}/秒`,
                        )
                        .join(' · ')}
                    </span>
                  ) : null}
                </div>
              ) : livePreview?.kind === 'video_official' ? (
                <div className='pricing-editor-preview'>
                  <span className='pricing-editor-preview-label'>官方参考</span>
                  <span className='pricing-editor-preview-values'>
                    {livePreview.tiers
                      .map((tier) =>
                        tier.official !== undefined
                          ? `${tier.resolution} ¥${formatPriceNum(tier.official)}/秒`
                          : `${tier.resolution} ${tier.officialOutput ? `无参 ¥${formatPriceNum(tier.officialOutput)}` : ''}${tier.officialInput ? ` / 含参 ¥${formatPriceNum(tier.officialInput)}` : ''} 元/百万Tokens`,
                      )
                      .join(' · ')}
                  </span>
                </div>
              ) : null}

              {meta?.note ? (
                <p className='pricing-editor-note'>{meta.note}</p>
              ) : null}
            </>
          ) : target.kind === 'code-default' ? (
            <div className='pricing-editor-callout'>
              <p>{target.reason}</p>
              <Button size='small' onClick={activateSelfHostedOverride}>
                在企业价目表中覆盖定价
              </Button>
            </div>
          ) : (
            <div className='pricing-editor-callout'>
              <p>{target.reason}</p>
            </div>
          )}

          {(effectivePriceKind === 'entry' ||
            effectivePriceKind === 'image-matrix' ||
            effectivePriceKind === 'midjourney') &&
          !priceValid ? (
            <p className='pricing-editor-error-text' role='alert'>
              当前存在空值或无效价格（必填售价须大于 0，留空字段无法保存），请修正后再保存。
            </p>
          ) : null}
        </section>

        {/* Section 2: Official Reference Price */}
        <section className='pricing-editor-section'>
          <div className='pricing-editor-section-head'>
            <div>
              <div className='pricing-editor-section-title-row'>
                <h3>官方参考价</h3>
                <Tag color={officialStatusTag.color} size='small'>
                  {officialStatusTag.text}
                </Tag>
              </div>
              <p>用于计算并展示价格页最右侧「相对官方价格」折扣。</p>
            </div>
            {officialSnapshot.hasCustom || officialChanged ? (
              <Button
                size='small'
                theme='borderless'
                type='tertiary'
                disabled={saving}
                onClick={handleResetOfficial}
              >
                {officialSnapshot.hasBuiltin ? '恢复内置默认' : '清空参考价'}
              </Button>
            ) : null}
          </div>

          {officialKind === 'video' ? (
            <div className='pricing-editor-fields'>
              {officialResolutions.map((res) => (
                <label key={res} className='pricing-editor-field'>
                  <span className='pricing-editor-field-label'>
                    <span>{res} 官方秒价</span>
                    <small>¥ / 秒</small>
                  </span>
                  <InputNumber
                    prefix='¥'
                    min={0}
                    step={0.01}
                    hideButtons
                    placeholder='未设置'
                    disabled={saving}
                    value={
                      positiveOfficialPriceOrNull(
                        officialEntry?.per_second?.[res],
                      ) ?? undefined
                    }
                    onChange={(val) => updateOfficialPerSecond(res, val)}
                  />
                </label>
              ))}
              {Array.isArray(officialEntry?.video_token_rates) &&
              officialEntry.video_token_rates.length > 0 ? (
                <p className='pricing-editor-note pricing-editor-field--full'>
                  当前已保留该模型的视频 Token 官方参考价（
                  {officialEntry.video_token_rates
                    .map(
                      (rate) =>
                        `${rate.resolution} 无参 ¥${formatPriceNum(rate.output)}${rate.input ? ` / 含参 ¥${formatPriceNum(rate.input)}` : ''}`,
                    )
                    .join(' · ')}
                  ）。
                </p>
              ) : null}
            </div>
          ) : officialKind === 'tokens' ? (
            <div className='pricing-editor-fields'>
              <label className='pricing-editor-field'>
                <span className='pricing-editor-field-label'>
                  <span>输入官价</span>
                  <small>¥ / 百万 Tokens</small>
                </span>
                <InputNumber
                  prefix='¥'
                  min={0}
                  step={0.01}
                  hideButtons
                  placeholder='未设置'
                  disabled={saving}
                  value={
                    positiveOfficialPriceOrNull(officialEntry?.input) ??
                    undefined
                  }
                  onChange={(val) => updateOfficialField('input', val)}
                />
              </label>
              <label className='pricing-editor-field'>
                <span className='pricing-editor-field-label'>
                  <span>输出官价</span>
                  <small>¥ / 百万 Tokens</small>
                </span>
                <InputNumber
                  prefix='¥'
                  min={0}
                  step={0.01}
                  hideButtons
                  placeholder='未设置'
                  disabled={saving}
                  value={
                    positiveOfficialPriceOrNull(officialEntry?.output) ??
                    undefined
                  }
                  onChange={(val) => updateOfficialField('output', val)}
                />
              </label>
            </div>
          ) : (
            <div className='pricing-editor-fields'>
              <label className='pricing-editor-field'>
                <span className='pricing-editor-field-label'>
                  <span>官方参考单价</span>
                  <small>{perReqSuffix}</small>
                </span>
                <InputNumber
                  prefix='¥'
                  min={0}
                  step={0.01}
                  hideButtons
                  placeholder='未设置'
                  disabled={saving}
                  value={
                    positiveOfficialPriceOrNull(officialEntry?.per_request) ??
                    undefined
                  }
                  onChange={(val) => updateOfficialField('per_request', val)}
                />
              </label>
            </div>
          )}

          <label className='pricing-editor-field pricing-editor-field--spaced'>
            <span className='pricing-editor-field-label'>
              <span>官方定价来源链接（选填）</span>
            </span>
            <Input
              placeholder='https://...'
              disabled={saving}
              value={officialEntry?.source || ''}
              onChange={(val) => updateOfficialField('source', val)}
            />
          </label>
        </section>

        {/* Section 3: Pricing Page Display Override */}
        <section className='pricing-editor-section'>
          <div className='pricing-editor-section-head'>
            <div>
              <h3>价格页展示与排序</h3>
              <p>仅影响本页展示位置与文案，不改变实际计费和 API 模型 ID。</p>
            </div>
            {hasCustomDisplayOverride(displayEntry) ? (
              <Button
                size='small'
                theme='borderless'
                type='tertiary'
                disabled={saving}
                onClick={handleResetDisplay}
              >
                恢复默认展示
              </Button>
            ) : null}
          </div>

          <div className='pricing-editor-fields'>
            <label className='pricing-editor-field'>
              <span className='pricing-editor-field-label'>
                <span>展示分类</span>
              </span>
              <Select
                style={{ width: '100%' }}
                disabled={saving}
                value={displayEntry.display_kind}
                onChange={(val) => updateDisplayField('display_kind', val)}
                optionList={[
                  { value: '', label: autoKindLabel },
                  ...ENTERPRISE_DISPLAY_KIND_OPTIONS,
                ]}
              />
            </label>

            <label className='pricing-editor-field'>
              <span className='pricing-editor-field-label'>
                <span>组内排序权重</span>
                <small>越小越靠前</small>
              </span>
              <InputNumber
                step={1}
                precision={0}
                min={-10000}
                max={10000}
                placeholder='默认'
                disabled={saving}
                value={
                  displayEntry.sort_order === '' ||
                  displayEntry.sort_order === null
                    ? undefined
                    : displayEntry.sort_order
                }
                onChange={(val) =>
                  updateDisplayField(
                    'sort_order',
                    isPriceInputEmpty(val) ? '' : val,
                  )
                }
              />
            </label>

            <label className='pricing-editor-field'>
              <span className='pricing-editor-field-label'>
                <span>展示名称</span>
              </span>
              <Input
                maxLength={80}
                placeholder='留空沿用默认名称'
                disabled={saving}
                value={displayEntry.display_name}
                onChange={(val) => updateDisplayField('display_name', val)}
              />
            </label>

            <label className='pricing-editor-field'>
              <span className='pricing-editor-field-label'>
                <span>计费项目文案</span>
              </span>
              <Input
                maxLength={80}
                placeholder='留空沿用默认文案'
                disabled={saving}
                value={displayEntry.feature_project}
                onChange={(val) => updateDisplayField('feature_project', val)}
              />
            </label>
          </div>

          {displayValidationError ? (
            <p className='pricing-editor-error-text' role='alert'>
              {displayValidationError}
            </p>
          ) : null}
        </section>
      </div>
    </SideSheet>
  );
}
