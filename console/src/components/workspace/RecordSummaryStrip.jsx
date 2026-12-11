import React from 'react';

export default function RecordSummaryStrip({
  ariaLabel = '汇总',
  items = [],
  className = '',
}) {
  if (!Array.isArray(items) || items.length === 0) {
    return null;
  }

  return (
    <section
      className={`workspace-record-summary${className ? ` ${className}` : ''}`}
      aria-label={ariaLabel}
    >
      {items.map((item) => (
        <div
          key={item.key || item.label}
          className={`workspace-record-summary-item${item.primary ? ' is-primary' : ''}${item.error ? ' is-error' : ''}`}
        >
          <span className='workspace-record-summary-label'>{item.label}</span>
          <strong
            className='workspace-record-summary-value'
            title={item.title || undefined}
          >
            {item.value}
          </strong>
          {item.detail ? (
            <span
              className={`workspace-record-summary-detail${item.error ? ' is-error' : ''}`}
              title={item.detailTitle || undefined}
            >
              {item.detail}
            </span>
          ) : null}
        </div>
      ))}
    </section>
  );
}
