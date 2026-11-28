import React from 'react';

/** Pagination owns presentation; pages keep their data and request lifecycle. */
export default function RecordPagination({ total, page, pageSize, loading, onPageChange, copy }) {
  if (total <= 0) return null;
  const pages = Math.max(1, Math.ceil(total / pageSize));
  return (
    <nav className='enterprise-pagination' aria-label={copy.pagination}>
      <span role='status'>{copy.pageLabel(total, page, pages)}</span>
      <div>
        <button type='button' className='global-button secondary'
          disabled={loading || page <= 1} onClick={() => onPageChange?.(page - 1)}>
          {copy.previous}
        </button>
        <button type='button' className='global-button secondary'
          disabled={loading || page >= pages} onClick={() => onPageChange?.(page + 1)}>
          {copy.next}
        </button>
      </div>
    </nav>
  );
}
