import { expect, it } from 'bun:test';
import { fileURLToPath } from 'node:url';

// Run EditUserModal Select regression tests in a child process to avoid
// cross-file Bun mock pollution replacing Semi UI components or helpers/api.
it('runs EditUserModal model Select regression tests without mock pollution', () => {
  const result = Bun.spawnSync(
    [
      process.execPath,
      'test',
      '--timeout',
      '20000',
      './test-fixtures/edit-user-modal-model-select.test.jsx',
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
