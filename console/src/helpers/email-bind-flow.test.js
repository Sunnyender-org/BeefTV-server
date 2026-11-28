import { describe, expect, test } from 'bun:test';
import {
  EMAIL_BIND_CONFIRM_URL,
  EMAIL_BIND_RESEND_URL,
  EMAIL_BIND_START_URL,
  EMPTY_EMAIL_BIND_FLOW,
  applyEmailBindConfirmResponse,
  applyEmailBindSendResponse,
  buildEmailBindConfirmRequest,
  buildEmailBindSendRequest,
} from './email-bind-flow';

// start / resend / confirm wiring for the two PersonalSetting components.

describe('buildEmailBindSendRequest', () => {
  test('the first click starts a flow', () => {
    const request = buildEmailBindSendRequest({
      flow: EMPTY_EMAIL_BIND_FLOW,
      email: 'user@example.com',
    });
    expect(request.url).toBe(EMAIL_BIND_START_URL);
    expect(request.body).toEqual({ email: 'user@example.com' });
  });

  test('a second click for the same address re-sends through the throttled route', () => {
    const request = buildEmailBindSendRequest({
      flow: { token: 'tok-1', email: 'user@example.com' },
      email: ' User@Example.com ',
    });
    expect(request.url).toBe(EMAIL_BIND_RESEND_URL);
    expect(request.body).toEqual({ flow_token: 'tok-1' });
  });

  test('changing the address starts a new flow instead of resending the old one', () => {
    const request = buildEmailBindSendRequest({
      flow: { token: 'tok-1', email: 'user@example.com' },
      email: 'other@example.com',
    });
    expect(request.url).toBe(EMAIL_BIND_START_URL);
    expect(request.body).toEqual({ email: 'other@example.com' });
  });
});

describe('applyEmailBindSendResponse', () => {
  test('a successful start records the token the server chose', () => {
    const applied = applyEmailBindSendResponse(
      {
        success: true,
        flow_token: 'tok-2',
        email: 'user@example.com',
        expires_in: 300,
      },
      EMPTY_EMAIL_BIND_FLOW,
    );
    expect(applied.success).toBe(true);
    expect(applied.flow).toEqual({
      token: 'tok-2',
      email: 'user@example.com',
      oldRequired: false,
      currentEmail: '',
    });
    expect(applied.expiresIn).toBe(300);
  });

  test('a replacement flow is flagged and carries the masked current address', () => {
    const applied = applyEmailBindSendResponse(
      {
        success: true,
        flow_token: 'tok-3',
        email: 'new@example.com',
        current_email: 'o***@example.com',
        old_email_required: true,
      },
      EMPTY_EMAIL_BIND_FLOW,
    );
    expect(applied.flow.oldRequired).toBe(true);
    expect(applied.flow.currentEmail).toBe('o***@example.com');
  });

  test('an expired flow is dropped so the next click starts over', () => {
    const applied = applyEmailBindSendResponse(
      {
        success: false,
        expired: true,
        message: '绑定请求不存在或已过期，请重新发起',
      },
      { token: 'tok-1', email: 'user@example.com' },
    );
    expect(applied.success).toBe(false);
    expect(applied.flow).toEqual(EMPTY_EMAIL_BIND_FLOW);
  });

  test('a throttle keeps the live flow and surfaces the retry delay', () => {
    const applied = applyEmailBindSendResponse(
      {
        success: false,
        message: '验证码发送过于频繁，请稍后再试',
        retry_after: 60,
      },
      { token: 'tok-1', email: 'user@example.com' },
    );
    expect(applied.flow).toEqual({ token: 'tok-1', email: 'user@example.com' });
    expect(applied.retryAfter).toBe(60);
  });
});

describe('buildEmailBindConfirmRequest', () => {
  test('the token is sent so the server resolves the address', () => {
    const request = buildEmailBindConfirmRequest({
      flow: { token: 'tok-1', email: 'user@example.com' },
      email: 'user@example.com',
      code: ' 123456 ',
    });
    expect(request.url).toBe(EMAIL_BIND_CONFIRM_URL);
    expect(request.body.flow_token).toBe('tok-1');
    expect(request.body.code).toBe('123456');
    expect(request.body.old_code).toBeUndefined();
  });

  test('the replacement code is sent when the server asked for it', () => {
    const request = buildEmailBindConfirmRequest({
      flow: { token: 'tok-1', email: 'new@example.com', oldRequired: true },
      email: 'new@example.com',
      code: '123456',
      oldCode: ' 654321 ',
    });
    expect(request.body.old_code).toBe('654321');
  });
});

describe('applyEmailBindConfirmResponse', () => {
  test('success clears the flow', () => {
    const applied = applyEmailBindConfirmResponse({ success: true });
    expect(applied.success).toBe(true);
    expect(applied.flow).toEqual(EMPTY_EMAIL_BIND_FLOW);
  });

  test('a wrong code keeps the flow so the user can retry', () => {
    const applied = applyEmailBindConfirmResponse({
      success: false,
      message: '验证码错误',
    });
    expect(applied.success).toBe(false);
    expect(applied.flow).toBeUndefined();
  });

  test('a demanded replacement code keeps the flow and asks the UI for it', () => {
    const applied = applyEmailBindConfirmResponse({
      success: false,
      old_email_required: true,
      current_email: 'o***@example.com',
      message: '更换邮箱需要验证当前邮箱',
    });
    expect(applied.success).toBe(false);
    expect(applied.flow).toBeUndefined();
    expect(applied.oldRequired).toBe(true);
    expect(applied.currentEmail).toBe('o***@example.com');
  });

  test('an expired or locked proof clears the flow', () => {
    for (const message of [
      '验证码已过期，请重新获取',
      '验证码错误次数过多，请重新获取',
    ]) {
      const applied = applyEmailBindConfirmResponse({
        success: false,
        expired: true,
        message,
      });
      expect(applied.success).toBe(false);
      expect(applied.flow).toEqual(EMPTY_EMAIL_BIND_FLOW);
    }
  });
});
