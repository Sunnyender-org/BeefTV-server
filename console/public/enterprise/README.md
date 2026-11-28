# Enterprise console screenshots

Captured on 2026-09-12 from the actual enterprise React console connected to its isolated local PostgreSQL backend, using `web/scripts/capture-enterprise-console.mjs`.

- wallet: `/console/topup`; real test wallet and current order state.
- keys: `/console/token`; real test key, using the application's built-in masking.
- usage: `/console/log`; refreshed from the real console with 14 days / 55 simulated local-only call records and matching daily aggregates. Records are marked `preview_usage_*` and are not real API consumption. The homepage caption identifies example data. This refresh used a targeted Playwright capture after waiting for the sidebar and records to load; the original capture script above still targets the initial empty state.

Wallet and keys capture the rendered workspace. The refreshed usage image captures the local console viewport, including its local-development banner. No page data is replaced for capture, and no post-capture image editing is applied. These are test-account product screenshots, not production customer balances or usage.

## Wallet refresh — 2026-09-13

`console-wallet-current.png` replaces the old wallet image on the homepage. It is a direct browser capture of the current production enterprise console using the existing dedicated zero-balance acceptance account. It shows actual enabled Alipay/WeChat methods and the real ¥50 quote. The captured region ends after the recharge form, excluding account identity and order records; no payment was submitted and no image/DOM data was edited. Keys and usage retain the previously captured, masked local example data described above. Homepage asset URLs carry a new version to avoid serving older cached images.

## Enterprise contact QR — 2026-09-28

`lucas-wecom-qr.jpg` is the unmodified image Lucas supplied in the Beefteam chat on 2026-09-28 at 21:06, message `om_x100b64922d1100b0c4cc308d1e7355c`, explicitly requesting a contact entry in the enterprise footer. `EnterpriseFooter.jsx` opens it in a dialog and offers the original image for download. Replace this asset when Lucas supplies an updated contact code; do not substitute a group-invitation code.
