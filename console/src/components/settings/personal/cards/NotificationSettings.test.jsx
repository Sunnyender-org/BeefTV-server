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

import { expect, it } from 'bun:test';
import { fileURLToPath } from 'node:url';

// Bun module mocks are process-wide across files; run the DOM test in a child
// process so earlier helper or UI mocks cannot shadow NotificationSettings.
it('preserves multi-digit and decimal threshold edits without cross-file mock pollution', () => {
  const result = Bun.spawnSync(
    [
      process.execPath,
      'test',
      '--timeout',
      '20000',
      './test-fixtures/notification-settings.test.jsx',
    ],
    {
      cwd: fileURLToPath(new URL('../../../../../', import.meta.url)),
      stdout: 'pipe',
      stderr: 'pipe',
      timeout: 25000,
    },
  );
  const stdout = new TextDecoder().decode(result.stdout);
  const stderr = new TextDecoder().decode(result.stderr);
  const combined = `${stdout}\n${stderr}`;
  if (result.exitCode !== 0) {
    throw new Error(
      `Child bun test failed (exitCode=${result.exitCode}, signal=${result.signalCode}):\n${combined}`,
    );
  }
  expect(combined).toMatch(/\b[1-9]\d* pass\b/);
  expect(combined).toContain('0 fail');
  expect(result.exitCode).toBe(0);
}, 30000);
