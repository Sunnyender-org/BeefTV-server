/*
Copyright (C) 2025 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/

import React from 'react';
import { Navigate, useLocation } from 'react-router-dom';
import { UserContext } from '../context/User';
import { history } from './history';
import { SessionProbeLoading, SessionProbeRetry } from './session-probe-ui';
import {
  canProbeServerSession,
  probeServerUserSession,
  readCachedUser,
} from './user-session';
import {
  authReturnToFromLocation,
  resolvePostAuthDestination,
  saveAuthReturnTo,
} from './auth-return-to';

export function authHeader() {
  // return authorization header with jwt token
  let user = JSON.parse(localStorage.getItem('user'));

  if (user && user.token) {
    return { Authorization: 'Bearer ' + user.token };
  } else {
    return {};
  }
}

export function useSessionUser() {
  const context = React.useContext(UserContext);
  const userDispatch = Array.isArray(context) ? context[1] : context?.dispatch;
  const dispatchRef = React.useRef(userDispatch);
  dispatchRef.current = userDispatch;

  const cachedUser = readCachedUser();
  const [retryNonce, setRetryNonce] = React.useState(0);
  const [probeState, setProbeState] = React.useState(() => ({
    user: null,
    checking: !cachedUser && canProbeServerSession(),
    error: false,
  }));
  const settledRef = React.useRef(false);

  React.useEffect(() => {
    if (cachedUser) {
      settledRef.current = true;
      setProbeState((prev) =>
        prev.checking || prev.error || prev.user
          ? { user: null, checking: false, error: false }
          : prev,
      );
      return undefined;
    }
    const force = retryNonce > 0;
    if (!force && (settledRef.current || !canProbeServerSession())) {
      setProbeState((prev) =>
        prev.checking ? { ...prev, checking: false } : prev,
      );
      return undefined;
    }
    let cancelled = false;
    setProbeState({ user: null, checking: true, error: false });
    probeServerUserSession({ force }).then((result) => {
      if (cancelled) return;
      settledRef.current = result.status !== 'error';
      if (result.status === 'authenticated' && result.user) {
        dispatchRef.current?.({ type: 'login', payload: result.user });
        setProbeState({ user: result.user, checking: false, error: false });
        return;
      }
      if (result.status === 'error') {
        setProbeState({ user: null, checking: false, error: true });
        return;
      }
      setProbeState({ user: null, checking: false, error: false });
    });
    return () => {
      cancelled = true;
    };
  }, [cachedUser?.id, retryNonce]);

  const retry = React.useCallback(() => {
    settledRef.current = false;
    setRetryNonce((n) => n + 1);
  }, []);

  const user = cachedUser || probeState.user;
  return {
    user,
    checking: !user && probeState.checking,
    error: !user && !probeState.checking && probeState.error,
    retry,
  };
}

export const AuthRedirect = ({ children, fallback = '/console/token' }) => {
  const location = useLocation();
  const { user, checking } = useSessionUser();
  const targetRef = React.useRef(null);

  React.useEffect(() => {
    if (!user) {
      targetRef.current = null;
      return;
    }
    if (targetRef.current?.consumed) return;
    const resolved = resolvePostAuthDestination({
      location,
      storage: globalThis.window?.sessionStorage,
      fallback,
      consume: true,
      allowStoredDesktopAuth: false,
    });
    targetRef.current = { to: resolved, consumed: true };
  }, [user, location, fallback]);

  if (user) {
    const to =
      targetRef.current?.to ||
      resolvePostAuthDestination({
        location,
        storage: globalThis.window?.sessionStorage,
        fallback,
        consume: false,
        allowStoredDesktopAuth: false,
      });
    return <Navigate to={to} replace />;
  }

  if (checking) {
    return <SessionProbeLoading />;
  }

  // When probe returns anonymous OR error (e.g. rolling deploy 404/5xx),
  // render the auth form so password login, registration, and intent=login OAuth remain available.
  return children;
};

function PrivateRoute({ children }) {
  const location = useLocation();
  const { user, checking, error, retry } = useSessionUser();

  if (user) {
    return children;
  }
  if (checking) {
    return <SessionProbeLoading />;
  }
  if (error) {
    saveAuthReturnTo(
      globalThis.window?.sessionStorage,
      authReturnToFromLocation(location),
    );
    return <SessionProbeRetry onRetry={retry} from={location} />;
  }
  saveAuthReturnTo(
    globalThis.window?.sessionStorage,
    authReturnToFromLocation(location),
  );
  return <Navigate to='/login' state={{ from: location }} replace />;
}

function RoleRoute({ children, minRole }) {
  const location = useLocation();
  const { user, checking, error, retry } = useSessionUser();

  if (user) {
    if (typeof user.role === 'number' && user.role >= minRole) {
      return children;
    }
    return <Navigate to='/console' replace />;
  }
  if (checking) {
    return <SessionProbeLoading />;
  }
  if (error) {
    saveAuthReturnTo(
      globalThis.window?.sessionStorage,
      authReturnToFromLocation(location),
    );
    return <SessionProbeRetry onRetry={retry} from={location} />;
  }
  saveAuthReturnTo(
    globalThis.window?.sessionStorage,
    authReturnToFromLocation(location),
  );
  return <Navigate to='/login' state={{ from: location }} replace />;
}

export function AdminRoute({ children }) {
  return <RoleRoute minRole={10}>{children}</RoleRoute>;
}

export function RootRoute({ children }) {
  return <RoleRoute minRole={100}>{children}</RoleRoute>;
}

export { PrivateRoute };
