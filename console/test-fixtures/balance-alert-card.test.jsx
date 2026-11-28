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

import React, { act } from 'react';
import { describe, expect, it, mock } from 'bun:test';
import { createRoot } from 'react-dom/client';
import { renderToStaticMarkup } from 'react-dom/server';
import { JSDOM } from 'jsdom';
import zhCN from '../src/i18n/locales/zh-CN.json';
import en from '../src/i18n/locales/en.json';
import BalanceAlertCard, {
  currencyAmountToQuota,
  quotaToCurrencyAmount,
} from '../src/components/settings/personal/cards/BalanceAlertCard';

globalThis.IS_REACT_ACT_ENVIRONMENT = true;

const makeTranslator = (locale) => (key) => locale.translation[key] || key;

describe('BalanceAlertCard', () => {
  it('converts between internal quota and currency amount', () => {
    expect(quotaToCurrencyAmount(10000000, 500000)).toBe('20');
    expect(quotaToCurrencyAmount(9250000, 500000)).toBe('18.5');
    expect(currencyAmountToQuota('20', 500000)).toBe(10000000);
    expect(currencyAmountToQuota('12.5', 500000)).toBe(6250000);
    expect(currencyAmountToQuota('0', 500000)).toBe(0);
    expect(currencyAmountToQuota('-5', 500000)).toBe(0);
  });

  it('renders default 20 threshold, registered email, and English translations without Chinese fallback', () => {
    const htmlZh = renderToStaticMarkup(
      <BalanceAlertCard
        t={makeTranslator(zhCN)}
        userEmail='user@example.com'
        currencySymbol='¥'
        quotaPerUnit={500000}
        defaultThresholdQuota={10000000}
        warningDisabled={false}
        warningThreshold={10000000}
      />,
    );
    expect(htmlZh).toContain('user@example.com');
    expect(htmlZh).toContain('value="20"');
    expect(htmlZh).toContain('¥10');
    expect(htmlZh).toContain('¥20');
    expect(htmlZh).toContain('¥50');
    expect(htmlZh).toContain('¥100');

    const htmlEn = renderToStaticMarkup(
      <BalanceAlertCard
        t={makeTranslator(en)}
        userEmail=''
        currencySymbol='$'
        quotaPerUnit={500000}
        defaultThresholdQuota={10000000}
        warningDisabled={false}
        warningThreshold={10000000}
        onBindEmail={() => {}}
      />,
    );
    expect(htmlEn).toContain('Balance Alert');
    expect(htmlEn).toContain('Link email');
    expect(htmlEn).toContain('$20');
    expect(htmlEn).not.toMatch(/[\u4e00-\u9fff]/);
  });

  it('submits updated threshold and opt-out toggle via onSave', async () => {
    const dom = new JSDOM('<!doctype html><html><body></body></html>', {
      url: 'https://beeftv.app/console/personal',
    });
    const prevGlobals = {
      window: globalThis.window,
      document: globalThis.document,
      navigator: globalThis.navigator,
      HTMLElement: globalThis.HTMLElement,
      Node: globalThis.Node,
    };
    Object.assign(globalThis, {
      window: dom.window,
      document: dom.window.document,
      navigator: dom.window.navigator,
      HTMLElement: dom.window.HTMLElement,
      Node: dom.window.Node,
    });

    const container = dom.window.document.createElement('div');
    dom.window.document.body.appendChild(container);
    const root = createRoot(container);

    const onSave = mock();
    const onToggleDisabled = mock();
    const onThresholdQuotaChange = mock();

    try {
      await act(async () => {
        root.render(
          <BalanceAlertCard
            t={makeTranslator(zhCN)}
            userEmail='creator@beeftv.app'
            currencySymbol='¥'
            quotaPerUnit={500000}
            defaultThresholdQuota={10000000}
            warningDisabled={false}
            warningThreshold={10000000}
            onToggleDisabled={onToggleDisabled}
            onThresholdQuotaChange={onThresholdQuotaChange}
            onSave={onSave}
          />,
        );
      });

      const preset50 = Array.from(container.querySelectorAll('button')).find(
        (btn) => btn.textContent.trim() === '¥50',
      );
      expect(preset50).toBeTruthy();
      await act(async () => {
        preset50.click();
      });
      expect(onThresholdQuotaChange).toHaveBeenCalledWith(25000000);

      const saveBtn = Array.from(container.querySelectorAll('button')).find(
        (btn) => btn.textContent.trim() === '保存设置',
      );
      expect(saveBtn).toBeTruthy();
      await act(async () => {
        saveBtn.click();
      });
      expect(onSave).toHaveBeenCalledWith({
        quota_warning_disabled: false,
        quota_warning_threshold: 25000000,
      });

      await act(async () => {
        root.render(
          <BalanceAlertCard
            t={makeTranslator(zhCN)}
            userEmail='creator@beeftv.app'
            currencySymbol='¥'
            quotaPerUnit={500000}
            defaultThresholdQuota={10000000}
            warningDisabled={true}
            warningThreshold={25000000}
            onToggleDisabled={onToggleDisabled}
            onThresholdQuotaChange={onThresholdQuotaChange}
            onSave={onSave}
          />,
        );
      });
      const saveBtnDisabled = Array.from(
        container.querySelectorAll('button'),
      ).find((btn) => btn.textContent.trim() === '保存设置');
      await act(async () => {
        saveBtnDisabled.click();
      });
      expect(onSave).toHaveBeenLastCalledWith({
        quota_warning_disabled: true,
        quota_warning_threshold: 25000000,
      });
    } finally {
      await act(async () => {
        root.unmount();
      });
      Object.assign(globalThis, prevGlobals);
      dom.window.close();
    }
  });
});
