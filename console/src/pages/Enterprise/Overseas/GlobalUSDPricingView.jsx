import React, { useMemo, useState } from 'react';
import { RefreshCw, Search } from 'lucide-react';
import FeedbackState from '../../../components/workspace/FeedbackState';
import '../../GlobalConsole/global-console.css';
import './enterprise-video-pricing.css';

const USD_SECTION_META = [
  { key: 'text', title: 'Text Models', subtitle: 'Per 1M tokens (USD)' },
  { key: 'image', title: 'Image Models', subtitle: 'Per image or resolution tier (USD)' },
  { key: 'video', title: 'Video Models', subtitle: 'Per second or per 1M video tokens (USD)' },
  { key: 'audio', title: 'Audio Models', subtitle: 'Per minute or per request (USD)' },
  { key: '3d', title: '3D Models', subtitle: 'Per generation / credit (USD)' },
  { key: 'media', title: 'Upscaling & Media Processing', subtitle: 'Per second, minute, or request (USD)' },
];

export function formatUSDPrice(value) {
  if (value == null || !Number.isFinite(Number(value))) return '—';
  const num = Number(value);
  if (num === 0) return '$0.00';
  const fixed = Math.abs(num).toFixed(6).replace(/(\.\d{2}\d*?)0+$/, '$1');
  return `${num < 0 ? '-' : ''}$${fixed}`;
}

function formatDiscountBadge(ratios) {
  if (!ratios || typeof ratios !== 'object') return '—';
  const vals = Object.values(ratios)
    .map((v) => Number(v))
    .filter((v) => Number.isFinite(v) && v > 0);
  if (vals.length === 0) return '—';
  const min = Math.min(...vals);
  const max = Math.max(...vals);
  const fmt = (r) => {
    const pct = Math.round((1 - r) * 100);
    if (pct > 0) return `${pct}% off`;
    if (pct < 0) return `${Math.abs(pct)}% above`;
    return 'Official';
  };
  return Math.abs(max - min) < 0.01 ? fmt(min) : `${fmt(max)}–${fmt(min)}`;
}

export function classifyGlobalUSDModel(row) {
  const name = String(row?.model_name || '').toLowerCase();
  const mode = String(row?.mode || '').toLowerCase();
  if (name.includes('flashvsr') || name.includes('upscale') || name.includes('erase') || name.includes('birefnet') || name.includes('scene-3d') || name.includes('depth') || name.includes('enhance') || name.includes('restore') || name.includes('seedvr')) {
    return 'media';
  }
  if (name.includes('hy3d') || name.includes('hunyuan3d') || name.includes('seed3d') || row?.unit === 'credit') {
    return '3d';
  }
  if (name.includes('audio') || name.includes('tts') || name.includes('whisper') || name.includes('voice') || row?.unit === 'minute') {
    return 'audio';
  }
  if (mode === 'video' || row?.unit === 'second' || Array.isArray(row?.video_token_rates) || row?.per_second_usd) {
    return 'video';
  }
  if (row?.unit === 'image' || row?.image_price_table) {
    return 'image';
  }
  return 'text';
}

function renderImageTierSummary(row) {
  const table = row?.image_price_table;
  if (!table?.output) return `${formatUSDPrice(row?.per_request_usd)} / img`;
  const tier = table.output.standard || Object.values(table.output)[0];
  if (!tier || typeof tier !== 'object') return `${formatUSDPrice(row?.per_request_usd)} / img`;
  const parts = Object.entries(tier)
    .filter(([, v]) => Number.isFinite(Number(v)) && Number(v) > 0)
    .map(([res, v]) => `${res}: ${formatUSDPrice(v)}`);
  return parts.length > 0 ? parts.join(' · ') : `${formatUSDPrice(row?.per_request_usd)} / img`;
}

function resolutionRank(res) {
  const s = String(res || '').toLowerCase();
  const match = s.match(/^(\d+(?:\.\d+)?)(p|k)$/);
  if (!match) return Number.MAX_SAFE_INTEGER;
  const num = Number(match[1]);
  return match[2] === 'k' ? num * 1000 : num;
}

function renderVideoRateSummary(row) {
  if (Array.isArray(row?.video_token_rates) && row.video_token_rates.length > 0) {
    return row.video_token_rates
      .slice()
      .sort((a, b) => resolutionRank(a?.resolution) - resolutionRank(b?.resolution))
      .map((r) => `${r.resolution}: ${formatUSDPrice(r.output_usd)}/M${r.input_usd > 0 ? ` (in ${formatUSDPrice(r.input_usd)}/M)` : ''}`)
      .join(' · ');
  }
  if (row?.per_second_usd && typeof row.per_second_usd === 'object') {
    return Object.entries(row.per_second_usd)
      .sort(([a], [b]) => resolutionRank(a) - resolutionRank(b))
      .map(([res, v]) => `${res}: ${formatUSDPrice(v)}/s`)
      .join(' · ');
  }
  return `${formatUSDPrice(row?.per_request_usd)} / ${row?.unit || 'req'}`;
}

export default function GlobalUSDPricingView({ loading, error, rows = [], onRetry }) {
  const [query, setQuery] = useState('');
  const [activeFilter, setActiveFilter] = useState('all');

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    return rows.filter((row) => {
      if (activeFilter !== 'all' && classifyGlobalUSDModel(row) !== activeFilter) return false;
      if (q && !String(row?.model_name || '').toLowerCase().includes(q)) return false;
      return true;
    });
  }, [rows, query, activeFilter]);

  const grouped = useMemo(() => {
    const buckets = Object.fromEntries(USD_SECTION_META.map((s) => [s.key, []]));
    for (const row of filtered) {
      buckets[classifyGlobalUSDModel(row)].push(row);
    }
    return USD_SECTION_META
      .map((meta) => ({ ...meta, items: buckets[meta.key] }))
      .filter((section) => section.items.length > 0);
  }, [filtered]);

  return (
    <main className='global-console-page'>
      <div className='global-console-shell global-console-shell--compact'>
        <section className='global-workspace' aria-label='Models & Pricing'>
          <header className='global-workspace-header'>
            <div className='global-workspace-title'>
              <h1>Models &amp; Pricing</h1>
              <p className='global-console-subtitle'>
                All prices are billed in USD from your BeefTV Global balance.
              </p>
            </div>
            <div className='global-workspace-actions'>
              <button
                type='button'
                className='global-button global-refresh-button'
                disabled={loading}
                onClick={() => onRetry?.()}
              >
                <RefreshCw
                  size={14}
                  aria-hidden='true'
                  className={loading ? 'global-refresh-icon--spinning' : ''}
                />
                <span>{loading ? 'Refreshing…' : 'Refresh'}</span>
              </button>
            </div>
          </header>
          <div className='global-workspace-content'>

      <div className='global-console-toolbar' style={{ display: 'flex', flexWrap: 'wrap', gap: 12, alignItems: 'center', marginBottom: 20 }}>
        <label style={{ position: 'relative', display: 'inline-flex', alignItems: 'center' }}>
          <Search size={14} style={{ position: 'absolute', left: 10, opacity: 0.55 }} aria-hidden='true' />
          <input
            type='search'
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder='Search model ID…'
            aria-label='Search model ID'
            style={{
              padding: '7px 12px 7px 30px',
              borderRadius: 8,
              border: '1px solid var(--semi-color-border, #e5e7eb)',
              background: 'var(--semi-color-bg-1, #fff)',
              color: 'inherit',
              minWidth: 220,
            }}
          />
        </label>
        <div role='tablist' aria-label='Model categories' style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
          {[{ key: 'all', title: 'All' }, ...USD_SECTION_META].map((tab) => {
            const active = activeFilter === tab.key;
            return (
              <button
                key={tab.key}
                type='button'
                role='tab'
                aria-selected={active}
                className={`global-console-button${active ? ' is-active' : ''}`}
                style={active ? { fontWeight: 600, background: 'var(--semi-color-primary-light-default, #eef2ff)' } : undefined}
                onClick={() => setActiveFilter(tab.key)}
              >
                {tab.title}
              </button>
            );
          })}
        </div>
      </div>

      {loading ? (
        <div className='global-console-card' style={{ padding: 32, textAlign: 'center', opacity: 0.7 }}>
          Loading USD pricing…
        </div>
      ) : error ? (
        <FeedbackState kind='error' title='Unable to load pricing. Please try again.' onRetry={onRetry} />
      ) : grouped.length === 0 ? (
        <div className='global-console-card' style={{ padding: 32, textAlign: 'center', opacity: 0.7 }}>
          No matching models found.
        </div>
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 24 }}>
          {grouped.map((section) => (
            <section key={section.key} className='global-console-card' aria-label={section.title} style={{ overflowX: 'auto' }}>
              <div style={{ padding: '16px 20px 8px', display: 'flex', justifyContent: 'space-between', alignItems: 'baseline', gap: 12 }}>
                <h2 style={{ margin: 0, fontSize: 16, fontWeight: 600 }}>{section.title}</h2>
                <span style={{ fontSize: 12, opacity: 0.65 }}>{section.subtitle}</span>
              </div>
              {section.key === 'text' ? (
                <table className='global-console-table' style={{ width: '100%', borderCollapse: 'collapse' }}>
                  <thead>
                    <tr>
                      <th style={{ textAlign: 'left', padding: '10px 20px' }}>Model</th>
                      <th style={{ textAlign: 'right', padding: '10px 16px' }}>Input</th>
                      <th style={{ textAlign: 'right', padding: '10px 16px' }}>Output</th>
                      <th style={{ textAlign: 'right', padding: '10px 16px' }}>Cache Read</th>
                      <th style={{ textAlign: 'right', padding: '10px 16px' }}>Cache Write</th>
                      <th style={{ textAlign: 'right', padding: '10px 20px' }}>vs. Official</th>
                    </tr>
                  </thead>
                  <tbody>
                    {section.items.map((row) => (
                      <tr key={row.model_name} style={{ borderTop: '1px solid var(--semi-color-border, #e5e7eb)' }}>
                        <td style={{ padding: '11px 20px', fontFamily: 'ui-monospace, monospace', fontSize: 13 }}>{row.model_name}</td>
                        <td style={{ padding: '11px 16px', textAlign: 'right', fontVariantNumeric: 'tabular-nums' }}>{formatUSDPrice(row.input_usd)}</td>
                        <td style={{ padding: '11px 16px', textAlign: 'right', fontVariantNumeric: 'tabular-nums' }}>{formatUSDPrice(row.output_usd)}</td>
                        <td style={{ padding: '11px 16px', textAlign: 'right', fontVariantNumeric: 'tabular-nums' }}>{formatUSDPrice(row.cache_read_usd)}</td>
                        <td style={{ padding: '11px 16px', textAlign: 'right', fontVariantNumeric: 'tabular-nums' }}>{formatUSDPrice(row.cache_write_usd)}</td>
                        <td style={{ padding: '11px 20px', textAlign: 'right', fontSize: 12, opacity: 0.8 }}>{formatDiscountBadge(row.official_price_ratios)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              ) : (
                <table className='global-console-table' style={{ width: '100%', borderCollapse: 'collapse' }}>
                  <thead>
                    <tr>
                      <th style={{ textAlign: 'left', padding: '10px 20px' }}>Model</th>
                      <th style={{ textAlign: 'left', padding: '10px 16px' }}>Rates (USD)</th>
                      <th style={{ textAlign: 'right', padding: '10px 20px' }}>vs. Official</th>
                    </tr>
                  </thead>
                  <tbody>
                    {section.items.map((row) => (
                      <tr key={row.model_name} style={{ borderTop: '1px solid var(--semi-color-border, #e5e7eb)' }}>
                        <td style={{ padding: '11px 20px', fontFamily: 'ui-monospace, monospace', fontSize: 13 }}>{row.model_name}</td>
                        <td style={{ padding: '11px 16px', fontSize: 13, fontVariantNumeric: 'tabular-nums' }}>
                          {section.key === 'image'
                            ? renderImageTierSummary(row)
                            : section.key === 'video'
                              ? renderVideoRateSummary(row)
                              : `${formatUSDPrice(row.per_request_usd)} / ${row.unit || 'request'}`}
                        </td>
                        <td style={{ padding: '11px 20px', textAlign: 'right', fontSize: 12, opacity: 0.8 }}>{formatDiscountBadge(row.official_price_ratios)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              )}
            </section>
          ))}
        </div>
      )}
          </div>
        </section>
      </div>
    </main>
  );
}
