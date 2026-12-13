import React, { useEffect, useRef, useState } from 'react';

const ALIPAY_ALLOWED_HOSTS = new Set([
  'openapi.alipay.com',
  'openapi.alipaydev.com',
  'openapi-sandbox.dl.alipaydev.com',
]);

export function resolveAllowedAlipayGatewayURL(rawUrl) {
  if (typeof rawUrl !== 'string' || !rawUrl.trim()) return null;
  let target;
  try {
    target = new URL(rawUrl, location.origin);
  } catch {
    return null;
  }
  if (target.username || target.password) return null;
  const localPreview =
    import.meta.env.DEV &&
    ['127.0.0.1', 'localhost'].includes(location.hostname) &&
    target.origin === location.origin &&
    target.pathname === '/api/preview/checkout';
  if (
    !localPreview &&
    (target.protocol !== 'https:' ||
      target.port !== '' ||
      !ALIPAY_ALLOWED_HOSTS.has(target.hostname))
  ) {
    return null;
  }
  return target.href;
}

export function validateAlipayEmbedForm(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) return null;
  const actionUrl = resolveAllowedAlipayGatewayURL(raw.action_url);
  if (!actionUrl) return null;
  if (!raw.fields || typeof raw.fields !== 'object' || Array.isArray(raw.fields)) {
    return null;
  }
  const entries = Object.entries(raw.fields);
  if (entries.length === 0 || entries.length > 32) return null;
  const fields = {};
  for (const [k, v] of entries) {
    if (typeof k !== 'string' || !k || typeof v !== 'string') return null;
    fields[k] = v;
  }
  if (!fields.sign || !fields.biz_content || fields.method !== 'alipay.trade.page.pay') {
    return null;
  }
  return { actionUrl, fields };
}

export default function AlipayEmbedQRCode({ embed, tradeNo, loadingLabel = '正在加载支付宝二维码…', title = '支付宝付款码' }) {
  const formRef = useRef(null);
  const submittedRef = useRef(false);
  const [loaded, setLoaded] = useState(false);
  const frameName = `beeftv-alipay-qr-${String(tradeNo || 'order').replace(/[^A-Za-z0-9_-]/g, '')}`;

  useEffect(() => {
    submittedRef.current = true;
    setLoaded(false);
    if (formRef.current) {
      const nativeSubmit = window.HTMLFormElement?.prototype?.submit;
      if (typeof nativeSubmit === 'function') {
        nativeSubmit.call(formRef.current);
      } else {
        formRef.current.submit();
      }
    }
  }, [embed, tradeNo]);

  function handleFrameLoad(event) {
    if (!submittedRef.current) return;
    try {
      if (event.currentTarget.contentWindow?.location?.href === 'about:blank') {
        return;
      }
    } catch {
      // Cross-origin Alipay document throws SecurityError on location access, confirming load.
    }
    setLoaded(true);
  }

  return (
    <div className='enterprise-alipay-qr-frame-wrap'>
      {!loaded && (
        <span className='enterprise-alipay-qr-loading' aria-live='polite'>
          {loadingLabel}
        </span>
      )}
      <iframe
        name={frameName}
        title={title}
        className='enterprise-alipay-qr-iframe'
        sandbox='allow-scripts allow-forms allow-same-origin'
        referrerPolicy='no-referrer'
        scrolling='no'
        onLoad={handleFrameLoad}
      />
      <form
        ref={formRef}
        method='POST'
        action={embed.actionUrl}
        target={frameName}
        acceptCharset='utf-8'
        className='enterprise-alipay-qr-form'
      >
        {Object.entries(embed.fields).map(([key, value]) => (
          <input key={key} type='hidden' name={key} value={value} />
        ))}
      </form>
    </div>
  );
}
