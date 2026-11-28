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

export function createAnalyticsBatcher({
  send,
  delayMs = 150,
  maxBatchSize = 25,
  setTimer = globalThis.setTimeout,
  clearTimer = globalThis.clearTimeout,
}) {
  let queue = [];
  let timer = null;
  let pendingSend = Promise.resolve();

  const flush = () => {
    if (timer !== null) {
      clearTimer(timer);
      timer = null;
    }
    if (queue.length === 0) return pendingSend;

    const events = queue;
    queue = [];
    pendingSend = pendingSend.then(() => send(events)).catch(() => {});
    return pendingSend;
  };

  const enqueue = (event) => {
    queue.push(event);
    if (queue.length >= maxBatchSize) {
      flush();
      return;
    }
    if (timer === null) {
      timer = setTimer(flush, delayMs);
    }
  };

  const drain = (sendNow) => {
    if (timer !== null) {
      clearTimer(timer);
      timer = null;
    }
    if (queue.length === 0) return false;

    const events = queue;
    queue = [];
    try {
      sendNow(events);
    } catch {
      // Page teardown is best-effort; never create a retry loop here.
    }
    return true;
  };

  return {
    enqueue,
    flush,
    drain,
    whenIdle: () => pendingSend,
  };
}
