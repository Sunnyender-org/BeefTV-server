import React from 'react';
import { Modal } from '@douyinfe/semi-ui';

export default function ShowcasePreviewModal({ visible, item, onClose }) {
  return (
    <Modal
      visible={visible && Boolean(item)}
      title={item ? `${item.title} · 成片预览` : '成片预览'}
      onCancel={onClose}
      footer={null}
      width={720}
      style={{ maxWidth: '94vw' }}
      closeOnEsc
    >
      {item ? (
        <div>
          <video
            key={item.id}
            className='admin-showcase-modal-video'
            src={item.previewVideoUrl}
            poster={item.posterUrl}
            controls
            playsInline
            preload='metadata'
          />
          <div className='admin-showcase-modal-meta'>
            <div>
              <span className='admin-showcase-badge'>{item.category}</span>{' '}
              <span className='admin-showcase-badge'>
                {item.aspect} · {item.durationLabel || '未标注时长'}
              </span>{' '}
              <span className='admin-showcase-badge'>
                {item.enabled ? '已启用' : '已下架'}
              </span>
            </div>
            {item.subtitle ? <p style={{ margin: 0 }}>{item.subtitle}</p> : null}
            <div>
              <strong>绑定能力：</strong>
              <span className='admin-showcase-mono'>
                图: {item.defaultImageModel || '—'} / 视: {item.defaultVideoModel || '—'} / Skill:{' '}
                {item.skillId || '—'}
              </span>
            </div>
            {item.referenceVideoUrl ? (
              <div>
                <strong>参考视频：</strong>
                <span className='admin-showcase-mono'>{item.referenceVideoUrl}</span>
              </div>
            ) : null}
            {item.promptTemplate ? (
              <div>
                <strong>提示词模板：</strong>
                <span>{item.promptTemplate}</span>
              </div>
            ) : null}
          </div>
        </div>
      ) : null}
    </Modal>
  );
}
