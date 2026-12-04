// Open synchronously in the click handler so browsers preserve the user gesture.
export function openPaymentWindow(browser = window) {
  const popup = browser.open('about:blank', '_blank');
  if (!popup) throw new Error('请允许浏览器打开付款窗口，然后重试。');
  popup.opener = null;
  popup.document.title = '正在准备付款';
  popup.document.body.textContent = '正在准备付款页面…';
  return popup;
}

export function submitPaymentWindow(popup, checkout) {
  if (popup.closed) throw new Error('付款窗口已关闭，请在充值订单中继续付款。');
  const target = new URL(checkout.url);
  if (!['https:', 'http:'].includes(target.protocol))
    throw new Error('付款地址无效');
  const form = popup.document.createElement('form');
  form.method = 'POST';
  form.acceptCharset = 'utf-8';
  form.action = target.href;
  for (const [name, value] of Object.entries(checkout.data)) {
    const input = popup.document.createElement('input');
    input.type = 'hidden';
    input.name = name;
    input.value = String(value);
    form.appendChild(input);
  }
  popup.document.body.appendChild(form);
  form.submit();
}
