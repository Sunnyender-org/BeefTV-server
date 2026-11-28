import React from 'react';

/** Shared decorative chevron; the owning button supplies its accessible name. */
export default function DisclosureIcon() {
  return (
    <svg viewBox='0 0 16 16' aria-hidden='true' focusable='false'>
      <path d='M3.5 6l4.5 4.5L12.5 6' fill='none' stroke='currentColor'
        strokeWidth='1.6' strokeLinecap='round' strokeLinejoin='round' />
    </svg>
  );
}
