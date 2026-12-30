import { useEffect, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { isBeefTVGlobalHost, isBeefTVSite } from '../../../helpers/site-brand';

function unitBezier(p1x, p1y, p2x, p2y) {
  const cx = 3 * p1x;
  const bx = 3 * (p2x - p1x) - cx;
  const ax = 1 - cx - bx;
  const cy = 3 * p1y;
  const by = 3 * (p2y - p1y) - cy;
  const ay = 1 - cy - by;
  const sampleX = (t) => ((ax * t + bx) * t + cx) * t;
  const sampleY = (t) => ((ay * t + by) * t + cy) * t;
  const sampleSlope = (t) => 3 * ax * t * t + 2 * bx * t + cx;
  return (x) => {
    let t = x;
    for (let i = 0; i < 8; i += 1) {
      const slope = sampleSlope(t);
      if (Math.abs(slope) < 1e-6) break;
      t -= (sampleX(t) - x) / slope;
    }
    return sampleY(t);
  };
}

const RINGS = [
  {
    cy: 118,
    rx: 158,
    ry: 34,
    offset: 112,
    opacity: 0.08,
    duration: 27,
    delay: -8,
  },
  {
    cy: 155,
    rx: 212,
    ry: 43,
    offset: 286,
    opacity: 0.09,
    duration: 25,
    delay: -17,
  },
  {
    cy: 198,
    rx: 258,
    ry: 51,
    offset: 438,
    opacity: 0.11,
    duration: 29,
    delay: -12,
  },
  {
    cy: 244,
    rx: 295,
    ry: 58,
    offset: 594,
    opacity: 0.12,
    duration: 24,
    delay: -6,
  },
  {
    cy: 294,
    rx: 322,
    ry: 64,
    offset: 746,
    opacity: 0.14,
    duration: 31,
    delay: -21,
  },
  {
    cy: 346,
    rx: 338,
    ry: 69,
    offset: 872,
    opacity: 0.13,
    duration: 26,
    delay: -14,
    warm: true,
  },
  {
    cy: 400,
    rx: 344,
    ry: 72,
    offset: 1016,
    opacity: 0.16,
    duration: 30,
    delay: -9,
  },
  {
    cy: 454,
    rx: 338,
    ry: 69,
    offset: 1164,
    opacity: 0.14,
    duration: 28,
    delay: -19,
  },
  {
    cy: 506,
    rx: 322,
    ry: 64,
    offset: 1308,
    opacity: 0.12,
    duration: 23,
    delay: -7,
    warm: true,
  },
  {
    cy: 556,
    rx: 295,
    ry: 58,
    offset: 1452,
    opacity: 0.12,
    duration: 32,
    delay: -24,
  },
  {
    cy: 602,
    rx: 258,
    ry: 51,
    offset: 1596,
    opacity: 0.11,
    duration: 27,
    delay: -15,
  },
  {
    cy: 645,
    rx: 212,
    ry: 43,
    offset: 1740,
    opacity: 0.09,
    duration: 25,
    delay: -4,
  },
  {
    cy: 682,
    rx: 158,
    ry: 34,
    offset: 1884,
    opacity: 0.08,
    duration: 29,
    delay: -18,
  },
];

const EnterpriseAuthHero = ({ variant = 'default' }) => {
  const { t } = useTranslation();
  const heroRef = useRef(null);
  const markRef = useRef(null);
  const fieldRef = useRef(null);
  const liveBRef = useRef(null);
  const liveF1Ref = useRef(null);
  const liveF2Ref = useRef(null);

  useEffect(() => {
    const hero = heroRef.current;
    const mark = markRef.current;
    const field = fieldRef.current;
    const liveB = liveBRef.current;
    const liveF1 = liveF1Ref.current;
    const liveF2 = liveF2Ref.current;
    if (!hero || !mark || !field || !liveB || !liveF1 || !liveF2) return;
    if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) return;
    if (window.matchMedia('(max-width: 899px)').matches) return;

    const easeForward = unitBezier(0.22, 1, 0.36, 1);
    const tB = { x: 0, y: 0 };
    const tF = { x: 0, y: 0 };
    const tR = { x: 0, y: 0 };
    const cB = { x: 0, y: 0 };
    const cF = { x: 0, y: 0 };
    const cR = { x: 0, y: 0 };
    let hoverC = 0;
    let overMark = false;
    let adv1 = 0;
    let adv2 = 0;
    let last = performance.now();
    let frame = 0;
    let interval = 0;
    let startTimer = 0;

    const apply = () => {
      liveB.style.transform = `translate3d(${cB.x.toFixed(2)}px,${cB.y.toFixed(2)}px,0)`;
      liveF1.style.transform = `translate3d(${(cF.x + adv1 + hoverC).toFixed(2)}px,${cF.y.toFixed(2)}px,0)`;
      liveF2.style.transform = `translate3d(${(cF.x + adv2 + hoverC).toFixed(2)}px,${cF.y.toFixed(2)}px,0)`;
      field.style.setProperty('--shift-x', `${cR.x.toFixed(2)}px`);
      field.style.setProperty('--shift-y', `${cR.y.toFixed(2)}px`);
    };

    const tick = (now) => {
      const dt = Math.min(40, now - last);
      last = now;
      const k = 1 - Math.exp(-dt / 120);
      const hk = 1 - Math.exp(-dt / 200);
      cB.x += (tB.x - cB.x) * k;
      cB.y += (tB.y - cB.y) * k;
      cF.x += (tF.x - cF.x) * k;
      cF.y += (tF.y - cF.y) * k;
      cR.x += (tR.x - cR.x) * k;
      cR.y += (tR.y - cR.y) * k;
      hoverC += ((overMark ? 6 : 0) - hoverC) * hk;
      apply();
      frame = requestAnimationFrame(tick);
    };

    const pointInHero = (event) => {
      const box = hero.getBoundingClientRect();
      const nx = ((event.clientX - box.left) / box.width - 0.5) * 2;
      const ny = ((event.clientY - box.top) / box.height - 0.5) * 2;
      tB.x = nx * 6;
      tB.y = ny * 6;
      tF.x = nx * 10;
      tF.y = ny * 10;
      tR.x = -nx * 3;
      tR.y = -ny * 3;
    };

    const leaveHero = () => {
      tB.x = 0;
      tB.y = 0;
      tF.x = 0;
      tF.y = 0;
      tR.x = 0;
      tR.y = 0;
      overMark = false;
    };

    const sampleAdvance = (ms) => {
      if (ms < 0) return 0;
      if (ms <= 700) return 14 * easeForward(ms / 700);
      if (ms <= 1600) return 14 * (1 - easeForward((ms - 700) / 900));
      return 0;
    };

    const runAdvance = () => {
      const started = performance.now();
      const step = (now) => {
        const elapsed = now - started;
        adv1 = sampleAdvance(elapsed);
        adv2 = sampleAdvance(elapsed - 60);
        if (elapsed < 1660) requestAnimationFrame(step);
        else {
          adv1 = 0;
          adv2 = 0;
        }
      };
      requestAnimationFrame(step);
    };

    const enterMark = () => {
      overMark = true;
    };
    const leaveMark = () => {
      overMark = false;
    };

    hero.addEventListener('pointermove', pointInHero);
    hero.addEventListener('pointerleave', leaveHero);
    mark.addEventListener('pointerenter', enterMark);
    mark.addEventListener('pointerleave', leaveMark);
    frame = requestAnimationFrame(tick);
    startTimer = window.setTimeout(() => {
      runAdvance();
      interval = window.setInterval(runAdvance, 9000);
    }, 2200);

    return () => {
      hero.removeEventListener('pointermove', pointInHero);
      hero.removeEventListener('pointerleave', leaveHero);
      mark.removeEventListener('pointerenter', enterMark);
      mark.removeEventListener('pointerleave', leaveMark);
      cancelAnimationFrame(frame);
      window.clearTimeout(startTimer);
      window.clearInterval(interval);
    };
  }, []);

  const isEn = isBeefTVGlobalHost();
  if (isBeefTVSite() && variant === 'web')
    return (
      <aside
        className='enterprise-auth-hero beeftv-auth-hero beeftv-auth-hero--web'
        aria-hidden='true'
      >
        <div className='beeftv-web-hero-backdrop' />
        <div className='beeftv-web-hero-inner'>
          <div className='beeftv-web-hero-pills'>
            <span>{isEn ? 'AI Director Canvas' : t('AI 导演画布')}</span>
            <span>{isEn ? 'Synced Cloud Space' : t('云空间实时同源')}</span>
            <span>{isEn ? 'Cloud Media Rendering' : t('云端极速成片')}</span>
          </div>
          <div className='beeftv-web-hero-frame'>
            <img
              src='/account-ui/beeftv/beeftv-web-showcase.webp'
              alt=''
              width='1280'
              height='720'
            />
          </div>
        </div>
        <div className='enterprise-auth-hero-copy beeftv-web-hero-copy'>
          <p>{isEn ? 'BeefTV Web Studio.' : t('BeefTV 网页工作台。')}</p>
          <span>{isEn ? 'Open your browser and pick up right where desktop left off.' : t('打开浏览器，与桌面端云空间无缝接力创作。')}</span>
        </div>
      </aside>
    );

  if (isBeefTVSite())
    return (
      <aside
        className='enterprise-auth-hero beeftv-auth-hero'
        aria-hidden='true'
      >
        <div className='enterprise-auth-hero-stage'>
          <img className='beeftv-brand-lockup' src='/assets/beeftv-logo.svg' alt='' width='730' height='164' />
        </div>
        <div className='enterprise-auth-hero-copy'>
          <p>{isEn ? 'BeefTV — turn ideas into films.' : t('BeefTV，让想法成为作品。')}</p>
          <span>{isEn ? 'Connect web or desktop to start creating.' : t('连接桌面端，开始图片与视频创作。')}</span>
        </div>
      </aside>
    );
  return (
    <aside className='enterprise-auth-hero' aria-hidden='true' ref={heroRef}>
      <div className='enterprise-auth-hero-stage'>
        <div className='enterprise-auth-hero-field' ref={fieldRef}>
          <svg viewBox='0 0 800 800' role='presentation'>
            <g className='enterprise-auth-hero-shell'>
              {RINGS.map((ring) => (
                <ellipse
                  key={`${ring.cy}-${ring.rx}`}
                  className={
                    ring.warm
                      ? 'enterprise-auth-ring is-warm'
                      : 'enterprise-auth-ring'
                  }
                  cx='400'
                  cy={ring.cy}
                  rx={ring.rx}
                  ry={ring.ry}
                  pathLength='2000'
                  strokeDasharray='410 24 132 18 286 34 194 28 350 66 210 248'
                  strokeDashoffset={ring.offset}
                  style={{
                    '--ring-opacity': String(ring.opacity),
                    '--ring-duration': `${ring.duration}s`,
                    '--ring-delay': `${ring.delay}s`,
                  }}
                />
              ))}
            </g>
          </svg>
        </div>
        <svg
          className='enterprise-auth-hero-mark'
          viewBox='0 0 1200 700'
          overflow='visible'
          aria-hidden='true'
          ref={markRef}
        >
          <g className='enterprise-auth-assemble-b'>
            <g className='enterprise-auth-live-b' ref={liveBRef}>
              <path
                fillRule='evenodd'
                clipRule='evenodd'
                d='M0 4H463C570 4 648 82 648 207C648 268 629 318 598 350C634 382 658 432 658 500C658 616 582 700 470 700H0ZM144 160H440C476 160 499 186 499 224C499 253 486 271 463 278H144ZM370 278H445L582 350H428ZM428 350H582L470 422H374ZM374 422H470C493 433 506 458 506 490C506 524 481 550 442 550H144V430H374Z'
              />
            </g>
          </g>
          <g className='enterprise-auth-assemble-f1'>
            <g className='enterprise-auth-live-f1' ref={liveF1Ref}>
              <path d='M556 4H1122L1035 160H680C665 104 622 47 556 4Z' />
            </g>
          </g>
          <g className='enterprise-auth-assemble-f2'>
            <g className='enterprise-auth-live-f2' ref={liveF2Ref}>
              <path d='M679 292H1200L1114 444H684C670 414 658 384 650 350C657 328 667 309 679 292Z' />
            </g>
          </g>
        </svg>
      </div>
      <div className='enterprise-auth-hero-copy'>
        <p>{t('一个 API，让 AI 服务于业务。')}</p>
        <span>{t('密钥和用量，都在工作台里。')}</span>
      </div>
    </aside>
  );
};

export default EnterpriseAuthHero;
