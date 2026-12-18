import React, { useEffect, useState } from 'react';
import { Input, InputNumber, Modal, Select, Switch, TextArea } from '@douyinfe/semi-ui';
import { Plus, Trash2 } from 'lucide-react';
import {
  SHOWCASE_ASPECTS,
  SHOWCASE_CATEGORIES,
  SHOWCASE_COVER_VARIANTS,
  SHOWCASE_EXECUTION_MODES,
  SHOWCASE_SLOT_MEDIA_KINDS,
  buildShowcasePayload,
  createEmptyShowcaseDraft,
  draftFromShowcaseCase,
  validateShowcaseForm,
  validateShowcaseUrl,
} from './showcase-helpers';

export default function ShowcaseEditorModal({
  visible,
  mode,
  initialItem,
  defaultSortOrder = 10,
  submitting = false,
  submitError = '',
  onCancel,
  onSubmit,
}) {
  const isEdit = mode === 'edit';
  const [draft, setDraft] = useState(() => createEmptyShowcaseDraft(defaultSortOrder));
  const [errors, setErrors] = useState({});

  useEffect(() => {
    if (!visible) return;
    if (isEdit && initialItem) {
      setDraft(draftFromShowcaseCase(initialItem));
    } else {
      setDraft(createEmptyShowcaseDraft(defaultSortOrder));
    }
    setErrors({});
  }, [visible, isEdit, initialItem, defaultSortOrder]);

  const updateField = (field, value) => {
    setDraft((prev) => ({ ...prev, [field]: value }));
    setErrors((prev) => {
      if (!prev[field]) return prev;
      const next = { ...prev };
      delete next[field];
      return next;
    });
  };

  const handleAddHint = () => {
    setDraft((prev) => {
      const nextIndex = prev.replacementHints.length + 1;
      return {
        ...prev,
        replacementHints: [
          ...prev.replacementHints,
          { id: `hint-${nextIndex}`, label: '', value: '' },
        ],
      };
    });
  };

  const handleUpdateHint = (index, key, value) => {
    setDraft((prev) => {
      const next = prev.replacementHints.map((h, i) =>
        i === index ? { ...h, [key]: value } : h,
      );
      return { ...prev, replacementHints: next };
    });
    setErrors((prev) => {
      if (!prev.replacementHints) return prev;
      const next = { ...prev };
      delete next.replacementHints;
      return next;
    });
  };

  const handleRemoveHint = (index) => {
    setDraft((prev) => ({
      ...prev,
      replacementHints: prev.replacementHints.filter((_, i) => i !== index),
    }));
  };

  const handleSubmit = async () => {
    const check = validateShowcaseForm(draft);
    if (!check.valid) {
      setErrors(check.errors);
      return;
    }
    const payload = buildShowcasePayload(draft, { isEdit });
    await onSubmit?.(payload, draft.id);
  };

  const posterValid = !validateShowcaseUrl(draft.posterUrl, { allowEmpty: false });
  const videoValid = !validateShowcaseUrl(draft.previewVideoUrl, { allowEmpty: false });
  const frameClass =
    draft.aspect === '16:9'
      ? 'admin-showcase-preview-frame is-16-9'
      : draft.aspect === '1:1'
        ? 'admin-showcase-preview-frame is-1-1'
        : 'admin-showcase-preview-frame';

  return (
    <Modal
      visible={visible}
      title={isEdit ? `编辑案例 · ${initialItem?.id || ''}` : '新建案例'}
      onCancel={onCancel}
      onOk={handleSubmit}
      okText={isEdit ? '保存修改' : '创建案例'}
      cancelText='取消'
      confirmLoading={submitting}
      width={940}
      style={{ maxWidth: '94vw' }}
      maskClosable={!submitting}
    >
      {submitError ? (
        <div className='admin-showcase-banner-error' role='alert'>
          <span>{submitError}</span>
        </div>
      ) : null}

      <div className='admin-showcase-editor-grid'>
        <div className='admin-showcase-form-section'>
          <div className='admin-showcase-row-2'>
            <div className='admin-showcase-field'>
              <label className='admin-showcase-label' htmlFor='showcase-id'>
                <span>
                  案例 ID (Slug)<span className='admin-showcase-label-req'>*</span>
                </span>
              </label>
              <Input
                id='showcase-id'
                value={draft.id}
                disabled={isEdit}
                placeholder='例如：showcase-viral-character-swap'
                onChange={(val) => updateField('id', val)}
              />
              {errors.id ? <span className='admin-showcase-field-err'>{errors.id}</span> : null}
            </div>

            <div className='admin-showcase-field'>
              <label className='admin-showcase-label'>
                <span>
                  分类<span className='admin-showcase-label-req'>*</span>
                </span>
              </label>
              <Select
                value={draft.category}
                style={{ width: '100%' }}
                onChange={(val) => updateField('category', val)}
              >
                {SHOWCASE_CATEGORIES.map((cat) => (
                  <Select.Option key={cat} value={cat}>
                    {cat}
                  </Select.Option>
                ))}
              </Select>
              {errors.category ? (
                <span className='admin-showcase-field-err'>{errors.category}</span>
              ) : null}
            </div>
          </div>

          <div className='admin-showcase-field'>
            <label className='admin-showcase-label' htmlFor='showcase-title'>
              <span>
                案例标题<span className='admin-showcase-label-req'>*</span>
              </span>
            </label>
            <Input
              id='showcase-title'
              value={draft.title}
              placeholder='例如：原片运镜不变 · 一键换主角'
              onChange={(val) => updateField('title', val)}
            />
            {errors.title ? <span className='admin-showcase-field-err'>{errors.title}</span> : null}
          </div>

          <div className='admin-showcase-field'>
            <label className='admin-showcase-label' htmlFor='showcase-subtitle'>
              <span>副标题说明</span>
            </label>
            <Input
              id='showcase-subtitle'
              value={draft.subtitle}
              placeholder='简述案例效果与适用场景'
              onChange={(val) => updateField('subtitle', val)}
            />
            {errors.subtitle ? (
              <span className='admin-showcase-field-err'>{errors.subtitle}</span>
            ) : null}
          </div>

          <div className='admin-showcase-row-3'>
            <div className='admin-showcase-field'>
              <label className='admin-showcase-label'>
                <span>画幅比例</span>
              </label>
              <Select
                value={draft.aspect}
                style={{ width: '100%' }}
                onChange={(val) => updateField('aspect', val)}
              >
                {SHOWCASE_ASPECTS.map((aspect) => (
                  <Select.Option key={aspect} value={aspect}>
                    {aspect}
                  </Select.Option>
                ))}
              </Select>
              {errors.aspect ? (
                <span className='admin-showcase-field-err'>{errors.aspect}</span>
              ) : null}
            </div>

            <div className='admin-showcase-field'>
              <label className='admin-showcase-label' htmlFor='showcase-duration'>
                <span>时长标签</span>
              </label>
              <Input
                id='showcase-duration'
                value={draft.durationLabel}
                placeholder='例如：15s'
                onChange={(val) => updateField('durationLabel', val)}
              />
              {errors.durationLabel ? (
                <span className='admin-showcase-field-err'>{errors.durationLabel}</span>
              ) : null}
            </div>

            <div className='admin-showcase-field'>
              <label className='admin-showcase-label' htmlFor='showcase-sort'>
                <span>排序权重</span>
              </label>
              <InputNumber
                id='showcase-sort'
                value={draft.sortOrder}
                style={{ width: '100%' }}
                onChange={(val) => updateField('sortOrder', val)}
              />
            </div>
          </div>

          <div className='admin-showcase-row-2'>
            <div className='admin-showcase-field'>
              <label className='admin-showcase-label' htmlFor='showcase-variant'>
                <span>封面样式标识 (coverVariant)</span>
              </label>
              <Select
                id='showcase-variant'
                filter
                allowCreate
                defaultActiveFirstOption
                value={draft.coverVariant}
                style={{ width: '100%' }}
                onChange={(val) => updateField('coverVariant', val)}
              >
                {SHOWCASE_COVER_VARIANTS.map((variant) => (
                  <Select.Option key={variant} value={variant}>
                    {variant}
                  </Select.Option>
                ))}
              </Select>
              {errors.coverVariant ? (
                <span className='admin-showcase-field-err'>{errors.coverVariant}</span>
              ) : null}
            </div>

            <div className='admin-showcase-field'>
              <label className='admin-showcase-label'>
                <span>上架状态</span>
              </label>
              <div style={{ display: 'flex', alignItems: 'center', gap: 8, minHeight: 32 }}>
                <Switch
                  checked={draft.enabled}
                  aria-label='案例上架状态'
                  onChange={(checked) => updateField('enabled', checked)}
                />
                <span>{draft.enabled ? '已启用（向客户端展示）' : '已下架（仅后台可见）'}</span>
              </div>
            </div>
          </div>

          <div className='admin-showcase-row-3'>
            <div className='admin-showcase-field'>
              <label className='admin-showcase-label'>
                <span>执行模式 (mode)</span>
              </label>
              <Select
                value={draft.mode || ''}
                style={{ width: '100%' }}
                onChange={(val) => updateField('mode', val)}
              >
                {SHOWCASE_EXECUTION_MODES.map((m) => (
                  <Select.Option key={m.value || 'default'} value={m.value}>
                    {m.label}
                  </Select.Option>
                ))}
              </Select>
              {errors.mode ? (
                <span className='admin-showcase-field-err'>{errors.mode}</span>
              ) : null}
            </div>

            <div className='admin-showcase-field'>
              <label className='admin-showcase-label' htmlFor='showcase-badge'>
                <span>卡片角标 (badge)</span>
              </label>
              <Input
                id='showcase-badge'
                value={draft.badge}
                placeholder='例如：H3 最新 · 声画直出'
                onChange={(val) => updateField('badge', val)}
              />
              {errors.badge ? (
                <span className='admin-showcase-field-err'>{errors.badge}</span>
              ) : null}
            </div>

            <div className='admin-showcase-field'>
              <label className='admin-showcase-label'>
                <span>成片音轨标识</span>
              </label>
              <Select
                value={
                  draft.hasAudio === true
                    ? 'true'
                    : draft.hasAudio === false
                      ? 'false'
                      : 'auto'
                }
                style={{ width: '100%' }}
                onChange={(val) =>
                  updateField(
                    'hasAudio',
                    val === 'true' ? true : val === 'false' ? false : null,
                  )
                }
              >
                <Select.Option value='true'>有声成片 (hasAudio: true)</Select.Option>
                <Select.Option value='false'>静音成片 (hasAudio: false)</Select.Option>
                <Select.Option value='auto'>自动推断 (null)</Select.Option>
              </Select>
            </div>
          </div>

          <div className='admin-showcase-row-2'>
            <div className='admin-showcase-field'>
              <label className='admin-showcase-label' htmlFor='showcase-featured-models'>
                <span>关联展示模型（逗号分隔）</span>
              </label>
              <Input
                id='showcase-featured-models'
                value={draft.featuredModelsText}
                placeholder='minimax-h3-beeftv, gpt-image-2.6'
                onChange={(val) => updateField('featuredModelsText', val)}
              />
            </div>

            <div className='admin-showcase-field'>
              <label className='admin-showcase-label'>
                <span>同步带入参考原片</span>
              </label>
              <div style={{ display: 'flex', alignItems: 'center', gap: 8, minHeight: 32 }}>
                <Switch
                  checked={Boolean(draft.seedReferenceVideo)}
                  aria-label='同步带入参考原片'
                  onChange={(checked) => updateField('seedReferenceVideo', checked)}
                />
                <span>
                  {draft.seedReferenceVideo ? '复用案例带入参考原片' : '不预置参考原片'}
                </span>
              </div>
            </div>
          </div>

          <div className='admin-showcase-field'>
            <label className='admin-showcase-label' htmlFor='showcase-workflow-summary'>
              <span>流程摘要 (workflowSummary)</span>
            </label>
            <Input
              id='showcase-workflow-summary'
              value={draft.workflowSummary}
              placeholder='例如：一句提示词直出 1080p 画面与环境音轨'
              onChange={(val) => updateField('workflowSummary', val)}
            />
            {errors.workflowSummary ? (
              <span className='admin-showcase-field-err'>{errors.workflowSummary}</span>
            ) : null}
          </div>

          <div className='admin-showcase-field'>
            <label className='admin-showcase-label' htmlFor='showcase-poster'>
              <span>
                封面图 URL<span className='admin-showcase-label-req'>*</span>
              </span>
            </label>
            <Input
              id='showcase-poster'
              value={draft.posterUrl}
              placeholder='/showcase/example.webp 或 https://...'
              onChange={(val) => updateField('posterUrl', val)}
            />
            {errors.posterUrl ? (
              <span className='admin-showcase-field-err'>{errors.posterUrl}</span>
            ) : null}
          </div>

          <div className='admin-showcase-field'>
            <label className='admin-showcase-label' htmlFor='showcase-video'>
              <span>
                预览视频 URL<span className='admin-showcase-label-req'>*</span>
              </span>
            </label>
            <Input
              id='showcase-video'
              value={draft.previewVideoUrl}
              placeholder='https://beeftv-prod-.../showcase/v1/example.mp4'
              onChange={(val) => updateField('previewVideoUrl', val)}
            />
            {errors.previewVideoUrl ? (
              <span className='admin-showcase-field-err'>{errors.previewVideoUrl}</span>
            ) : null}
          </div>

          <div className='admin-showcase-field'>
            <label className='admin-showcase-label' htmlFor='showcase-ref-video'>
              <span>参考原片 URL（可选）</span>
            </label>
            <Input
              id='showcase-ref-video'
              value={draft.referenceVideoUrl}
              placeholder='留空或填写 https://... / /showcase/...'
              onChange={(val) => updateField('referenceVideoUrl', val)}
            />
            {errors.referenceVideoUrl ? (
              <span className='admin-showcase-field-err'>{errors.referenceVideoUrl}</span>
            ) : null}
          </div>

          <div className='admin-showcase-field'>
            <label className='admin-showcase-label' htmlFor='showcase-template-bundle'>
              <span>同款画布包 URL（.zip，可选）</span>
            </label>
            <Input
              id='showcase-template-bundle'
              value={draft.templateBundleUrl}
              placeholder='留空或填写 https://cdn.beeftv.cn/static/showcase/templates/...'
              onChange={(val) => updateField('templateBundleUrl', val)}
            />
            {errors.templateBundleUrl ? (
              <span className='admin-showcase-field-err'>{errors.templateBundleUrl}</span>
            ) : null}
          </div>

          <div className='admin-showcase-row-3'>
            <div className='admin-showcase-field'>
              <label className='admin-showcase-label' htmlFor='showcase-img-model'>
                <span>默认图像模型</span>
              </label>
              <Input
                id='showcase-img-model'
                value={draft.defaultImageModel}
                placeholder='gpt-image-2.6'
                onChange={(val) => updateField('defaultImageModel', val)}
              />
            </div>
            <div className='admin-showcase-field'>
              <label className='admin-showcase-label' htmlFor='showcase-vid-model'>
                <span>默认视频模型</span>
              </label>
              <Input
                id='showcase-vid-model'
                value={draft.defaultVideoModel}
                placeholder='minimax-h3-beeftv'
                onChange={(val) => updateField('defaultVideoModel', val)}
              />
            </div>
            <div className='admin-showcase-field'>
              <label className='admin-showcase-label' htmlFor='showcase-skill'>
                <span>Skill ID</span>
              </label>
              <Input
                id='showcase-skill'
                value={draft.skillId}
                placeholder='viral-video-clone'
                onChange={(val) => updateField('skillId', val)}
              />
            </div>
          </div>

          <div className='admin-showcase-row-3'>
            <div className='admin-showcase-field'>
              <label className='admin-showcase-label'>
                <span>槽位素材类型</span>
              </label>
              <Select
                value={draft.slotMediaKind}
                style={{ width: '100%' }}
                onChange={(val) => updateField('slotMediaKind', val)}
              >
                {SHOWCASE_SLOT_MEDIA_KINDS.map((kind) => (
                  <Select.Option key={kind.value} value={kind.value}>
                    {kind.label}
                  </Select.Option>
                ))}
              </Select>
              {errors.slotMediaKind ? (
                <span className='admin-showcase-field-err'>{errors.slotMediaKind}</span>
              ) : null}
            </div>

            <div className='admin-showcase-field'>
              <label className='admin-showcase-label' htmlFor='showcase-slot-label'>
                <span>槽位上传标签</span>
              </label>
              <Input
                id='showcase-slot-label'
                value={draft.slotLabel}
                placeholder='例如：上传主角参考图'
                onChange={(val) => updateField('slotLabel', val)}
              />
            </div>

            <div className='admin-showcase-field'>
              <label className='admin-showcase-label' htmlFor='showcase-slot-placeholder'>
                <span>槽位占位符</span>
              </label>
              <Input
                id='showcase-slot-placeholder'
                value={draft.slotPlaceholder}
                placeholder='【替换为你的主角形象或参考图】'
                onChange={(val) => updateField('slotPlaceholder', val)}
              />
            </div>
          </div>

          <div className='admin-showcase-field'>
            <label className='admin-showcase-label' htmlFor='showcase-prompt'>
              <span>提示词模板 (promptTemplate)</span>
            </label>
            <TextArea
              id='showcase-prompt'
              value={draft.promptTemplate}
              rows={4}
              placeholder='输入飞入工作台后预填的完整提示词模板...'
              onChange={(val) => updateField('promptTemplate', val)}
            />
          </div>

          <div className='admin-showcase-hints-box'>
            <div className='admin-showcase-hints-head'>
              <span className='admin-showcase-label'>
                快速替换提示词 ({draft.replacementHints.length}/20)
              </span>
              <button
                type='button'
                className='admin-showcase-btn'
                onClick={handleAddHint}
                disabled={draft.replacementHints.length >= 20}
              >
                <Plus size={14} aria-hidden='true' />
                <span>添加替换提示</span>
              </button>
            </div>
            {draft.replacementHints.length === 0 ? (
              <span style={{ fontSize: 12, color: 'var(--global-dim)' }}>
                暂无替换提示，点击右上角添加快捷替换示例。
              </span>
            ) : (
              draft.replacementHints.map((hint, idx) => (
                <div key={idx} className='admin-showcase-hint-row'>
                  <Input
                    value={hint.id}
                    placeholder='id (如 cyber-girl)'
                    aria-label={`第 ${idx + 1} 条替换提示 id`}
                    onChange={(val) => handleUpdateHint(idx, 'id', val)}
                  />
                  <Input
                    value={hint.label}
                    placeholder='按钮标签'
                    aria-label={`第 ${idx + 1} 条替换提示标签`}
                    onChange={(val) => handleUpdateHint(idx, 'label', val)}
                  />
                  <Input
                    value={hint.value}
                    placeholder='替换进提示词的内容'
                    aria-label={`第 ${idx + 1} 条替换提示内容`}
                    onChange={(val) => handleUpdateHint(idx, 'value', val)}
                  />
                  <button
                    type='button'
                    className='admin-showcase-icon-btn is-danger'
                    aria-label={`删除第 ${idx + 1} 条替换提示`}
                    onClick={() => handleRemoveHint(idx)}
                  >
                    <Trash2 size={14} aria-hidden='true' />
                  </button>
                </div>
              ))
            )}
            {errors.replacementHints ? (
              <span className='admin-showcase-field-err'>{errors.replacementHints}</span>
            ) : null}
          </div>
        </div>

        <aside className='admin-showcase-preview-card' aria-label='实时媒体预览'>
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
            <strong style={{ fontSize: 14 }}>实时预览</strong>
            <span className='admin-showcase-badge'>
              {draft.aspect} · {draft.durationLabel || '—'}
            </span>
          </div>
          <div className={frameClass}>
            {videoValid ? (
              <video
                key={draft.previewVideoUrl}
                className='admin-showcase-preview-video'
                src={draft.previewVideoUrl}
                poster={posterValid ? draft.posterUrl : undefined}
                controls
                playsInline
                preload='metadata'
              />
            ) : posterValid ? (
              <img
                src={draft.posterUrl}
                alt={draft.title || '封面预览'}
                className='admin-showcase-preview-video'
              />
            ) : (
              <div className='admin-showcase-preview-placeholder'>
                填写合法的封面图或预览视频 URL 后，可在此实时预览画面
              </div>
            )}
          </div>
          <div>
            <div style={{ fontSize: 14, fontWeight: 600 }}>
              {draft.title || '未填写案例标题'}
            </div>
            <div style={{ fontSize: 12, color: 'var(--global-soft)', marginTop: 4 }}>
              {draft.subtitle || '未填写副标题说明'}
            </div>
          </div>
          <div className='admin-showcase-meta-stack'>
            <span>分类：{draft.category}</span>
            <span>模式：{draft.mode || '标准'}</span>
            {draft.badge ? <span>角标：{draft.badge}</span> : null}
            <span>
              模型：{draft.defaultImageModel || '—'} / {draft.defaultVideoModel || '—'}
            </span>
            <span>Skill：{draft.skillId || '—'}</span>
            <span>槽位：{draft.slotMediaKind}</span>
          </div>
        </aside>
      </div>
    </Modal>
  );
}
