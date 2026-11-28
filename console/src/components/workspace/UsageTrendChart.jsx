import React, { useId, useState } from 'react';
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
  return (scaled <= 1 ? 1 : scaled <= 2 ? 2 : scaled <= 5 ? 5 : 10) * magnitude;
}

export default function UsageTrendChart({
  series,
  quotaPerUnit = 500000,
  formatSpend = (quota) => `¥${(Number(quota || 0) / quotaPerUnit).toFixed(2)}`,
  countLabel = (count) => `${count} 次调用`,
  description,
  title,
  initialActive = null,
}) {
  const [active, setActive] = useState(initialActive);
  const gradient = `usage-gradient-${useId().replace(/:/g, '')}`;
  const days = series?.days || [];
  if (!days.length) return null;
  const maximum = niceMaximum(Math.max(...days.map(day => Math.max(0, day.quota / quotaPerUnit))));
  const width = 1000, height = 200, top = 12, bottom = 188;
  const points = days.map((day, i) => ({
    ...day, x: days.length === 1 ? width / 2 : i * width / (days.length - 1),
    y: bottom - Math.max(0, day.quota / quotaPerUnit) / maximum * (bottom - top),
  }));
  const path = curvePath(points);
  const current = active === null ? null : points[active];
  const tickLabel = value => `¥${value.toLocaleString('zh-CN', { maximumFractionDigits: 2 })}`;
  const area = `${path} L ${points.at(-1).x} ${bottom} L ${points[0].x} ${bottom} Z`;
  return (
    <section className='global-usage-chart-section workspace-trend-section' aria-labelledby='usage-chart-title'>
      <div className='global-section-head global-section-head--padded'>
        <h2 id='usage-chart-title'>{title}</h2>
      </div>
      <div className='workspace-trend' role='group' aria-label={description}>
        <div className='workspace-trend-y' aria-hidden='true'>
          {[1, .75, .5, .25, 0].map(fraction => <span key={fraction} style={{ top: `${(top + (1 - fraction) * (bottom - top)) / height * 100}%` }}>{tickLabel(maximum * fraction)}</span>)}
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
              className='workspace-trend-target' aria-label={`${day.key}，${formatSpend(day.quota)}，${countLabel(day.count)}`}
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
            <span><i aria-hidden='true' />消耗 <b>{formatSpend(current.quota)}</b></span>
            <span>调用 <b>{String(countLabel(current.count)).replace(/\s*次调用$/, ' 次')}</b></span>
          </div>}
        </div>
        <div className='workspace-trend-x' aria-hidden='true'>
          {days.map((day, index) => <span key={day.key} style={{ left: `${days.length === 1 ? 50 : index / (days.length - 1) * 100}%` }} className={![0, Math.round((days.length - 1) / 4), Math.round((days.length - 1) / 2), Math.round((days.length - 1) * .75), days.length - 1].includes(index) ? 'is-minor' : ''}>{day.key.slice(5)}</span>)}
        </div>
      </div>
    </section>
  );
}
