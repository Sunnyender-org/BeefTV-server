import { expect, it } from 'bun:test';
import { fileURLToPath } from 'node:url';

// Bun module mocks are process-wide across files; run LoginForm component
// integration tests in a child process so shared utils mocks in other test
// files cannot replace getLogo/showError.
it('runs LoginForm 429 and auth error tests without cross-file mock pollution', () => {
  const result = Bun.spawnSync(
    [
      process.execPath,
      'test',
      '--timeout',
      '20000',
      './test-fixtures/login-form-429.test.jsx',
    ],
    {
      cwd: fileURLToPath(new URL('../../../../', import.meta.url)),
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
