import { expect, it } from 'bun:test';
import { fileURLToPath } from 'node:url';

// Bun module mocks are process-wide across files; run in an isolated child
// process so earlier helper mocks in unrelated test files cannot shadow helpers.
it('renders UserBeefTVTeamModal and wires UsersColumnDefs action without mock pollution', () => {
  const result = Bun.spawnSync(
    [
      process.execPath,
      'test',
      '--timeout',
      '20000',
      './test-fixtures/user-beeftv-team-modal.test.jsx',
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
});
