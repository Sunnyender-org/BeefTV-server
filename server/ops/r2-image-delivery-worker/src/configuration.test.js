import { expect, test } from 'bun:test';
import { readFileSync } from 'node:fs';

test('deployment enables the incoming cancellation signal used by image cleanup', () => {
  const example = readFileSync(new URL('../wrangler.toml.example', import.meta.url), 'utf8');
  const match = example.match(/^compatibility_flags\s*=\s*(\[[^\]]*\])/m);
  expect(match).not.toBeNull();
  const flags = JSON.parse(match[1]);
  expect(flags).toContain('enable_request_signal');
  expect(flags).toContain('global_fetch_strictly_public');
});
