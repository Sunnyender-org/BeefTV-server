import React, { useId, useState } from 'react';
import { isBeefTVGlobalHost } from '../../helpers/site-brand';
import './usage-trend-chart.css';

// Horizontal tangents keep each segment within its two measured daily values.
function curvePath(points) {
  return points.reduce((path, point, i) => {
    if (!i) return `M ${point.x} ${point.y}`;
    const previous = points[i - 1];
    const middle = (previous.x + point.x) / 2;
    return `${path} C ${middle} ${previous.y}, ${middle} ${point.y}, ${point.x} ${point.y}`;
  }, '');
}
function niceMaximum(value) {
  if (value <= 0) return 1;
  const magnitude = 10 ** Math.floor(Math.log10(value));
  const scaled = value / magnitude;
  return ([1, 2, 3, 5].find(step => scaled <= step) || 10) * magnitude;
}

export default function UsageTrendChart({
  series,
  quotaPerUnit = 500000,
  currencySymbol,
  formatSpend,
  countTitle,
  countLabel,
  description,
  title,
  initialActive = null,
}) {
  const en = isBeefTVGlobalHost();
  const sym = currencySymbol ?? (en ? '$' : '¥');
  const resolveSpend = formatSpend ?? ((quota) => `${sym}${(Number(quota || 0) / quotaPerUnit).toFixed(2)}`);
  const resolvedCountTitle = countTitle ?? (en ? 'Requests' : '调用');
  const resolveCountLabel = countLabel ?? ((count) => (en ? `${count} request${count === 1 ? '' : 's'}` : `${count} 次调用`));
  const [active, setActive] = useState(initialActive);
  const gradient = `usage-gradient-${useId().replace(/:/g, '')}`;
  const days = series?.days || [];
  if (!days.length) return null;
  const values = days.map(day => day.quota / quotaPerUnit);
  const maximum = niceMaximum(Math.max(...values.map(Math.abs)));
  const minimum = Math.min(...values) < 0 ? -maximum : 0;
  const width = 1000, height = 200, top = 12, bottom = 188;
  const yFor = value => bottom - (value - minimum) / (maximum - minimum) * (bottom - top);
  const points = days.map((day, i) => ({
    ...day, x: days.length === 1 ? width / 2 : i * width / (days.length - 1),
    y: yFor(values[i]),
  }));
  const path = curvePath(points);
  const current = active === null ? null : points[active];
  const tickPrecision = Math.min(12, Math.max(2, 2 - Math.floor(Math.log10(maximum))));
  const tickLabel = value => {
    const amount = value.toLocaleString(en ? 'en-US' : 'zh-CN', { maximumFractionDigits: tickPrecision });
    return `${sym}${amount}`;
  };
  const ticks = [1, .75, .5, .25, 0].map(fraction => ({
    fraction,
    label: tickLabel(minimum + (maximum - minimum) * fraction),
  }));
  const labelLength = Math.max(...ticks.map(tick => tick.label.length));
  const last = days.length - 1;
  const midpoint = Math.round(last / 2);
  const majorTicks = [0, Math.round(last / 4), midpoint, Math.round(last * .75), last];
  const area = `${path} L ${points.at(-1).x} ${yFor(0)} L ${points[0].x} ${yFor(0)} Z`;
  return (
    <section className='global-usage-chart-section workspace-trend-section' aria-labelledby='usage-chart-title'>
      <div className='global-section-head global-section-head--padded'>
        <h2 id='usage-chart-title'>{title}</h2>
      </div>
      <div className='workspace-trend' role='group' aria-label={description}
        style={labelLength > 6 ? { gridTemplateColumns: `${labelLength * 8}px minmax(0, 1fr)` } : undefined}>
        <div className='workspace-trend-y' aria-hidden='true'>
          {ticks.map(({ fraction, label }) => (
            <span key={fraction} style={{ top: `${(top + (1 - fraction) * (bottom - top)) / height * 100}%` }}>{label}</span>
          ))}
        </div>
        <div className='workspace-trend-plot' onPointerLeave={() => setActive(null)}>
          <svg viewBox={`0 0 ${width} ${height}`} preserveAspectRatio='none' aria-hidden='true'>
            <defs><linearGradient id={gradient} x1='0' x2='0' y1='0' y2='1'>
              <stop offset='0%' stopColor='currentColor' stopOpacity='.2' />
              <stop offset='100%' stopColor='currentColor' stopOpacity='.015' />
            </linearGradient></defs>
            {[0, .25, .5, .75, 1].map(fraction => <line className='workspace-trend-grid' key={fraction} x1='0' x2={width} y1={top + fraction * (bottom - top)} y2={top + fraction * (bottom - top)} />)}
            <path d={area} fill={`url(#${gradient})`} />
            <path className='workspace-trend-line' d={path} />
            {current && <>
              <line className='workspace-trend-crosshair' x1={current.x} x2={current.x} y1={top} y2={bottom} />
            </>}
          </svg>
          {current && <span className='workspace-trend-dot' aria-hidden='true' style={{ left: `${current.x / width * 100}%`, top: `${current.y / height * 100}%` }} />}
          <div className='workspace-trend-targets'>
            {points.map((day, index) => <button key={day.key} type='button'
              className='workspace-trend-target' aria-label={`${day.key}${en ? ', ' : '，'}${resolveSpend(day.quota)}${en ? ', ' : '，'}${resolveCountLabel(day.count)}`}
              onPointerEnter={() => setActive(index)} onFocus={() => setActive(index)}
              onBlur={() => setActive(null)} onClick={() => setActive(index)}
              onKeyDown={event => {
                if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key)) return;
                event.preventDefault();
                const next = event.key === 'Home' ? 0 : event.key === 'End' ? days.length - 1 : Math.max(0, Math.min(days.length - 1, index + (event.key === 'ArrowRight' ? 1 : -1)));
                event.currentTarget.parentElement.children[next].focus();
              }} />)}
          </div>
          {current && <div className='workspace-trend-tooltip' role='status'
            style={{ '--tip-left': `${current.x / width * 100}%` }}>
            <strong>{current.key}</strong>
            <span><i aria-hidden='true' />{en ? 'Spend' : '消耗'} <b>{resolveSpend(current.quota)}</b></span>
            <span>{resolvedCountTitle} <b>{en ? String(resolveCountLabel(current.count)).replace(/\s*requests?$/i, '') : String(resolveCountLabel(current.count)).replace(/\s*次调用$/, ' 次')}</b></span>
          </div>}
        </div>
        <div className='workspace-trend-x' aria-hidden='true'>
          {days.map((day, index) => (
            <span key={day.key} style={{ left: `${last ? index / last * 100 : 50}%` }}
              className={index === midpoint ? 'is-midpoint' : majorTicks.includes(index) ? '' : 'is-minor'}>
              {day.key.slice(5)}
            </span>
          ))}
        </div>
      </div>
    </section>
  );
}
