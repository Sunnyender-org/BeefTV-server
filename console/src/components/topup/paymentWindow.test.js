import { test, expect } from 'bun:test';
import { openPaymentWindow, submitPaymentWindow } from './paymentWindow';
test('blocked popup fails before any checkout can be submitted', () => {
  expect(() => openPaymentWindow({open: () => null})).toThrow('请允许');
});
test('checkout posts the original signed fields inside the reserved tab', () => {
  let submitted = false;
  const elements = [];
  const popup = { closed: false, opener: {}, document: {
    body: { appendChild: (f) => elements.push(f) },
    createElement: () => ({ children: [], appendChild(child) { this.children.push(child); }, submit() { submitted = true; } }),
  }};
  expect(openPaymentWindow({open: () => popup})).toBe(popup);
  expect(popup.opener).toBeNull();
  submitPaymentWindow(popup, {url:'https://payment.example/submit.php',data:{out_trade_no:'original',money:'50.00'}});
  expect(submitted).toBe(true);
  expect(elements[0].method).toBe('POST');
  expect(elements[0].children.map(x => [x.name,x.value])).toEqual([['out_trade_no','original'],['money','50.00']]);
});
test('closed tab and non-http payment addresses cannot submit', () => {
  expect(() => submitPaymentWindow({closed:true}, {})).toThrow('继续付款');
  expect(() => submitPaymentWindow({closed:false}, {url:'javascript:alert(1)'})).toThrow('付款地址无效');
});
