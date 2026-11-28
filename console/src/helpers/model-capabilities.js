/*
Copyright (C) 2025 QuantumNous

Licensed under the GNU Affero General Public License v3. See
<https://www.gnu.org/licenses/>. For commercial licensing, please contact
support@quantumnous.com.
*/

// Lightweight frontend capability hints. Backend/provider metadata should
// eventually own this, but the playground needs a conservative client-side
// gate before sending provider-specific optional fields.
export const modelSupportsReasoning = (modelId) => {
  if (!modelId) return false;
  const id = String(modelId).toLowerCase();

  // OpenAI o-series / GPT-5+ reasoning_effort.
  if (id.startsWith('o1') || id.startsWith('o3') || id.startsWith('o4')) {
    return true;
  }
  if (id.startsWith('gpt-5')) return true;

  // Claude 4+ extended thinking. Fable 5.1 has an explicit thinking variant.
  if (/claude-(opus|sonnet|haiku)-[4-9]/.test(id)) return true;
  if (id.startsWith('claude-fable-5-1')) return true;

  // Gemini 2.5+ thinking.
  if (id.startsWith('gemini-2.5') || id.startsWith('gemini-3')) return true;

  // DeepSeek R1 series.
  if (id.includes('deepseek-r1') || id.includes('deepseek-reasoner')) {
    return true;
  }

  return false;
};
