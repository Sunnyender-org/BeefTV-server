// Email-binding flow (start / resend / confirm).
//
// The address is resolved server-side from the flow token, so this module
// decides which of the three calls a click maps to, and what a response means
// for the client's flow state. Keeping it out of the component makes the
// decisions testable without rendering the whole settings page.
//
// Contract with the backend:
//   POST /api/user/email/bind/start   { email }        -> { flow_token, email, expires_in }
//   POST /api/user/email/bind/resend  { flow_token }   -> { flow_token, email, expires_in }
//   POST /api/oauth/email/bind        { flow_token, code, email }
// The legacy { email, code } body still works, but the client always sends the
// token when it has one: the token is what keeps the code and the address from
// drifting apart.

export const EMAIL_BIND_START_URL = '/api/user/email/bind/start';
export const EMAIL_BIND_RESEND_URL = '/api/user/email/bind/resend';
export const EMAIL_BIND_CONFIRM_URL = '/api/oauth/email/bind';

export const EMPTY_EMAIL_BIND_FLOW = {
  token: '',
  email: '',
  // True when completing the flow replaces an address the account already
  // holds, so a second code (old_code, mailed to the current address) is
  // required. The server decides this; the client never guesses.
  oldRequired: false,
  currentEmail: '',
};

const sameAddress = (a, b) =>
  String(a || '')
    .trim()
    .toLowerCase() ===
  String(b || '')
    .trim()
    .toLowerCase();

// A second click for the same address re-sends through the throttled resend
// route so the live flow keeps its expiry and its attempt budget instead of a
// parallel flow being minted behind the user's back.
export const buildEmailBindSendRequest = ({ flow, email }) => {
  const address = String(email || '').trim();
  if (flow?.token && sameAddress(flow.email, address)) {
    return {
      url: EMAIL_BIND_RESEND_URL,
      body: { flow_token: flow.token },
      kind: 'resend',
    };
  }
  return { url: EMAIL_BIND_START_URL, body: { email: address }, kind: 'start' };
};

export const buildEmailBindConfirmRequest = ({
  flow,
  email,
  code,
  oldCode,
}) => {
  const body = {
    flow_token: flow?.token || undefined,
    email: String(email || '').trim(),
    code: String(code || '').trim(),
  };
  // Only sent when the server asked for it; the server refuses a change that
  // needs it and does not present it.
  const trimmedOld = String(oldCode || '').trim();
  if (flow?.oldRequired || trimmedOld) {
    body.old_code = trimmedOld;
  }
  return { url: EMAIL_BIND_CONFIRM_URL, body };
};

// Applies a start/resend response. `expired: true` (or a missing token) means the
// previous flow is unusable, so the next send has to start a new one.
export const applyEmailBindSendResponse = (data, previousFlow) => {
  if (!data || !data.success) {
    return {
      flow: data && data.expired ? EMPTY_EMAIL_BIND_FLOW : previousFlow,
      success: false,
      message: data?.message || '',
      retryAfter: data?.retry_after,
    };
  }
  return {
    flow: {
      token: data.flow_token || previousFlow?.token || '',
      email: data.email || previousFlow?.email || '',
      oldRequired: Boolean(data.old_email_required),
      currentEmail: data.current_email || '',
    },
    success: true,
    message: data.message || '',
    expiresIn: data.expires_in,
    retryAfter: data.retry_after,
  };
};

// Applies a confirm response. A success clears the flow; an authoritative
// failure (expired / locked / spent) clears it too, because the proof is gone and
// re-sending is the only way forward. A plain wrong code keeps the flow so the
// user can retry within its attempt budget.
export const applyEmailBindConfirmResponse = (data) => {
  if (data && data.success) {
    return { flow: EMPTY_EMAIL_BIND_FLOW, success: true, message: '' };
  }
  // The server answered "you must prove the address being replaced": keep the
  // flow (and its new-address code, which was deliberately not consumed) and
  // tell the UI to collect the replacement code.
  if (data && data.old_email_required) {
    return {
      flow: undefined,
      oldRequired: true,
      currentEmail: data.current_email || '',
      success: false,
      message: data.message || '',
    };
  }
  return {
    flow: data && data.expired ? EMPTY_EMAIL_BIND_FLOW : undefined,
    success: false,
    message: data?.message || '',
  };
};
