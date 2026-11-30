import { describe, expect, it } from 'bun:test';
import {
  AGENT_PROMPT_MODES,
  AUTO_CREATE_KEY_PREVIEW_PLACEHOLDER,
  DEFAULT_ENV_KEY_PLACEHOLDER,
  buildAgentEnvSnippet,
  buildAgentSetupPrompt,
  maskApiKeyForPreview,
  normalizeAgentEndpoints,
} from './agent-setup-prompt.mjs';

describe('agent-setup-prompt', () => {
  it('normalizes endpoints with canonical CN defaults and OpenAPI/llms URLs', () => {
    expect(normalizeAgentEndpoints()).toEqual({
      originUrl: 'https://beeftv.cn',
      apiBase: 'https://beeftv.cn/v1',
      docsOrigin: 'https://docs.beeftv.cn',
      tokenPageUrl: 'https://beeftv.cn/console/token',
      openApiUrl: 'https://docs.beeftv.cn/openapi.json',
      llmsUrl: 'https://docs.beeftv.cn/llms.txt',
    });

    expect(
      normalizeAgentEndpoints({
        apiBase: 'https://beeftv.app/v1/',
        originUrl: 'https://beeftv.app/',
      }),
    ).toEqual({
      originUrl: 'https://beeftv.app',
      apiBase: 'https://beeftv.app/v1',
      docsOrigin: 'https://docs.beeftv.cn',
      tokenPageUrl: 'https://beeftv.app/console/token',
      openApiUrl: 'https://docs.beeftv.cn/openapi.json',
      llmsUrl: 'https://docs.beeftv.cn/llms.txt',
    });
  });

  it('builds safe integration prompt without leaking secrets by default', () => {
    expect(AGENT_PROMPT_MODES.map(m => m.id)).toEqual(['integrate', 'migrate']);

    const prompt = buildAgentSetupPrompt({
      mode: 'integrate',
      apiBase: 'https://beeftv.cn/v1',
      originUrl: 'https://beeftv.cn',
    });

    expect(prompt).toContain('为当前项目接入 BeefTV 云端 API');
    expect(prompt).toContain('https://beeftv.cn/v1');
    expect(prompt).toContain('https://beeftv.cn/console/token');
    expect(prompt).toContain('https://docs.beeftv.cn/openapi.json');
    expect(prompt).toContain('https://docs.beeftv.cn/llms.txt');
    expect(prompt).toContain('POST /v1/media/tasks');
    expect(prompt).toContain('GET https://beeftv.cn/v1/balance');
    expect(prompt).toContain('--location-trusted');
    expect(prompt.toLowerCase()).not.toContain('beefapi');
  });

  it('builds migration prompt with codebase scan and task mapping guidance', () => {
    const prompt = buildAgentSetupPrompt({
      mode: 'migrate',
      apiBase: 'https://beeftv.cn/v1',
      originUrl: 'https://beeftv.cn',
    });

    expect(prompt).toContain('迁移到 BeefTV 云端 API');
    expect(prompt).toContain('## 2. 迁移步骤');
    expect(prompt).toContain('FAL_KEY');
    expect(prompt).toContain('POST /v1/media/tasks');
    expect(prompt).toContain('task_ref');
  });

  it('masks keys in preview mode and injects clean single-line keys only when maskKey=false', () => {
    const secret = 'sk-beeftv-secret-1234567890abcd\nINJECTED=1';
    const preview = buildAgentSetupPrompt({
      mode: 'integrate',
      apiBase: 'https://beeftv.cn/v1',
      originUrl: 'https://beeftv.cn',
      apiKey: secret,
      maskKey: true,
    });
    expect(preview).not.toContain('1234567890');
    expect(preview).not.toContain('\nINJECTED=1');
    expect(preview).toContain('sk-beef**********ED=1');

    const full = buildAgentSetupPrompt({
      mode: 'integrate',
      apiBase: 'https://beeftv.cn/v1',
      originUrl: 'https://beeftv.cn',
      apiKey: 'sk-beeftv-live-token-9988',
      maskKey: false,
    });
    expect(full).toContain('BEEFTV_API_KEY=sk-beeftv-live-token-9988');
    expect(full).toContain('严禁硬编码到源码');

    const autoPreview = buildAgentSetupPrompt({
      mode: 'integrate',
      apiBase: 'https://beeftv.cn/v1',
      originUrl: 'https://beeftv.cn',
      autoCreateKey: true,
    });
    expect(autoPreview).toContain(`BEEFTV_API_KEY=${AUTO_CREATE_KEY_PREVIEW_PLACEHOLDER}`);
  });

  it('formats dotenv and shell export snippets safely', () => {
    expect(
      buildAgentEnvSnippet({
        apiBase: 'https://beeftv.cn/v1',
        originUrl: 'https://beeftv.cn',
      }),
    ).toBe(`BEEFTV_BASE_URL=https://beeftv.cn/v1\nBEEFTV_API_KEY=${DEFAULT_ENV_KEY_PLACEHOLDER}`);

    expect(
      buildAgentEnvSnippet({
        apiBase: 'https://beeftv.cn/v1',
        originUrl: 'https://beeftv.cn',
        apiKey: 'sk-test$quote"key',
        format: 'export',
      }),
    ).toBe('export BEEFTV_BASE_URL="https://beeftv.cn/v1"\nexport BEEFTV_API_KEY="sk-test\\$quote\\"key"');

    expect(maskApiKeyForPreview('beef**********4d8c')).toBe('sk-beef**********4d8c');
  });
});
