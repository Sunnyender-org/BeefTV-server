// Shared by the marketing pages and the account app. Campaign copy is editorial;
// it must never be used to calculate payment amounts or model prices.
// One shared campaign window (China Standard Time), never reset per visitor.
export const campaignWindow = {
  startsAt: '2026-11-25T00:00:00+08:00',
  endsAt: '2026-12-06T00:00:00+08:00',
};
export const campaignDismissKey = `beeftv-campaign-dismissed:${campaignWindow.startsAt}-${campaignWindow.endsAt}`;

export function campaignRemaining(now = Date.now()) {
  const start = Date.parse(campaignWindow.startsAt);
  const end = Date.parse(campaignWindow.endsAt);
  if (now < start || now >= end) return null;
  const total = Math.ceil((end - now) / 1000);
  return {
    days: Math.floor(total / 86400),
    hours: Math.floor(total / 3600) % 24,
    minutes: Math.floor(total / 60) % 60,
    seconds: total % 60,
  };
}

export function renderCampaignBanner() {
  return `<aside class="beeftv-campaign" aria-label="BeefTV 最新活动">
    <div class="beeftv-campaign-inner">
      <div class="beeftv-campaign-message" tabindex="0" aria-label="最新活动优惠">
        <div class="beeftv-campaign-countdown" role="timer" aria-live="off" aria-label="活动倒计时">
          <span data-countdown="days">--</span><span aria-hidden="true">天</span><span data-countdown="hours">--</span><span aria-hidden="true">:</span><span data-countdown="minutes">--</span><span aria-hidden="true">:</span><span data-countdown="seconds">--</span>
        </div>
        <p class="beeftv-campaign-copy">BeefTV最新活动，SD 2.0 Mini/Fast 惊爆3折，每秒低至¥0.07/秒。 GPT Image 2.5/2.6 低至 ¥0.1/张起，SeeDream 5.5 只需¥0.02/张</p>
      </div>
      <a class="beeftv-campaign-cta" href="/console/topup">立刻充值</a>
      <button class="beeftv-campaign-close" type="button" aria-label="关闭活动横幅"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" aria-hidden="true"><path d="m6 6 12 12M18 6 6 18"/></svg></button>
    </div>
  </aside>`;
}

export function enhanceCampaignBanner(banner) {
  if (!banner) return () => {};
  // Local visual preview only: never reactivate an expired campaign on the public site.
  const localPreview = ['localhost', '127.0.0.1', '[::1]'].includes(window.location.hostname)
    && new URLSearchParams(window.location.search).get('campaign-preview') === 'double11';
  const previewStartedAt = Date.now();
  const previewTime = Date.parse(campaignWindow.endsAt) - 3 * 86400000;
  const root = document.documentElement;
  const countdown = banner.querySelector('[role="timer"]');
  const closeButton = banner.querySelector('.beeftv-campaign-close');
  let dismissed = false;
  let interval;
  if (!localPreview) {
    try { dismissed = localStorage.getItem(campaignDismissKey) === '1'; } catch {}
  }
  const updateHeight = () => {
    root.style.setProperty('--beeftv-campaign-height', `${Math.ceil(banner.getBoundingClientRect().height)}px`);
  };
  const tick = () => {
    const remaining = campaignRemaining(localPreview ? previewTime + Date.now() - previewStartedAt : Date.now());
    banner.hidden = dismissed || !remaining;
    if (remaining && !dismissed) {
      for (const [part, value] of Object.entries(remaining)) {
        banner.querySelector(`[data-countdown="${part}"]`).textContent = String(value).padStart(2, '0');
      }
      countdown.setAttribute('aria-label', `活动剩余${remaining.days}天${remaining.hours}小时${remaining.minutes}分${remaining.seconds}秒`);
    }
    updateHeight();
    if (banner.hidden && interval) clearInterval(interval);
  };
  const dismiss = () => {
    dismissed = true;
    if (!localPreview) {
      try { localStorage.setItem(campaignDismissKey, '1'); } catch {}
    }
    tick();
    // Restore keyboard focus to a visible control after removing the banner.
    const next = document.querySelector('.home-header a, .enterprise-rail a, .enterprise-mobile a, .skill-header a, .enterprise-auth a');
    next?.focus({ preventScroll: true });
  };
  closeButton.addEventListener('click', dismiss);
  const syncDismissal = event => {
    if (!localPreview && event.key === campaignDismissKey) {
      dismissed = event.newValue === '1';
      tick();
    }
  };
  window.addEventListener('storage', syncDismissal);
  tick();
  root.classList.add('beeftv-campaign-fixed');
  const observer = typeof ResizeObserver !== 'undefined' ? new ResizeObserver(updateHeight) : null;
  observer?.observe(banner);
  if (!banner.hidden) interval = setInterval(tick, 1000);
  return () => {
    clearInterval(interval);
    observer?.disconnect();
    closeButton.removeEventListener('click', dismiss);
    window.removeEventListener('storage', syncDismissal);
    root.classList.remove('beeftv-campaign-fixed');
    root.style.removeProperty('--beeftv-campaign-height');
  };
}
