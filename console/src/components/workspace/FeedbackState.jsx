import React from 'react';

/** Shared feedback structure without taking over fetching or retry policy. */
export default function FeedbackState({ kind = 'empty', title, children, onRetry, retryLabel = '重试', inline = false }) {
  return (
    <div className={`workspace-feedback workspace-feedback--${kind}${inline ? ' workspace-feedback--inline' : ''}`}
      role={kind === 'error' ? 'alert' : 'status'} aria-busy={kind === 'loading' || undefined}>
      {kind === 'loading' && <span className='workspace-loading-spinner' aria-hidden='true' />}
      {title && <strong>{title}</strong>}
      {children && <div className='workspace-feedback-detail'>{children}</div>}
      {onRetry && <button type='button' className='global-button secondary' onClick={onRetry}>{retryLabel}</button>}
    </div>
  );
}
