package system_setting

import (
	"strings"

	"github.com/QuantumNous/new-api/setting/config"
)

const DefaultBeefTVGlobalUserAgreementEN = `BeefTV Terms of Service
Effective Date: January 2, 2027

1. Scope of Service
These Terms govern your access to and use of BeefTV Global services (https://beeftv.ai, https://app.beeftv.ai, and https://api.beeftv.ai), including BeefTV Web Studio, optional cloud sync storage, managed multi-model AI generation APIs, and companion desktop integrations.

2. Accounts & Eligibility
You must provide accurate account information and keep your credentials and API keys secure. You are responsible for all activity and compute consumption under your account.

3. Pay-As-You-Go Credits & Optional Storage Plans
- Prepaid USD credits are pay-as-you-go with no forced monthly subscription and do not expire while your account remains active.
- Before submitting any paid generation, BeefTV displays an estimated USD cost based on the selected model, resolution, and duration. Actual charges reflect upstream execution and failed or canceled tasks prior to upstream billing are refunded automatically.
- Optional cloud storage plans (Free, Pro, Studio) govern cloud workspace storage quotas, download traffic, version history, and monthly cloud timeline export minutes. Local desktop rendering is always free.
- Because compute credits are consumed by third-party AI model inference, used credits are non-refundable except in cases of verified billing error or unfulfilled generation.

4. Your Content & Commercial Ownership
You retain ownership of all scripts, prompts, reference media, and generated images, audio, and video outputs you create using BeefTV, subject to the applicable upstream model provider terms. You may use your outputs for personal and commercial projects. You represent that you have all necessary rights to any reference assets you upload.

5. Acceptable Use
You may not use BeefTV to generate illegal content, non-consensual intimate imagery, CSAM, malware, fraud, impersonation without authorization, or to abuse or circumvent service security, rate limits, or payment controls.

6. Third-Party Models & BYOK
Managed compute routes requests to third-party AI model providers. When you use Bring Your Own Key (BYOK), local ComfyUI, or custom plugins, your relationship with those external providers is governed by their respective terms.

7. Disclaimers & Limitation of Liability
BeefTV is provided "as is" and "as available." To the maximum extent permitted by law, our aggregate liability for any claim arising out of these Terms is limited to the amount you paid to BeefTV in the 12 months preceding the claim.

8. Contact
For billing, legal, or account inquiries, contact us via https://beeftv.ai or our official community channels listed on the website.`

const DefaultBeefTVGlobalPrivacyPolicyEN = `BeefTV Privacy Policy
Effective Date: January 2, 2027

1. Overview
BeefTV respects your privacy. This Privacy Policy explains what information we collect and how we use and protect it when you use BeefTV Global services (https://beeftv.ai, https://app.beeftv.ai, and https://api.beeftv.ai).

2. Local-First Desktop vs. Web Studio
- BeefTV Desktop is local-first: projects, media files, and BYOK API keys stay on your device unless you explicitly enable Cloud Sync or connect managed compute.
- BeefTV Web Studio stores your synced projects, canvas metadata, and uploaded reference/output media in encrypted cloud object storage so you can edit across devices.

3. Information We Collect
- Account details: email address, display name, and OAuth identifier (such as Google sign-in).
- Billing & usage records: top-up history, USD credit balance, model usage logs, and cloud storage/export quota metrics. Card and cryptocurrency payments are processed by third-party payment processors; BeefTV does not store raw credit card numbers.
- Technical & security logs: IP address, browser/device metadata, and anti-abuse verification signals (such as Cloudflare Turnstile) to prevent fraud and keep the service reliable.

4. How We Use Information
We use your information strictly to authenticate your account, execute requested AI generations, sync and render your projects, process payments and refunds, prevent abuse, and respond to support requests. We do not sell your personal information.

5. Third-Party Processors & AI Model Providers
When you submit a generation task on managed compute, only the prompts and reference media required for that request are transmitted to the selected upstream model provider. Cloud infrastructure and payment partners process data solely to deliver the service.

6. Retention & Deletion
You can delete synced projects and permanently empty your Cloud Trash directly in BeefTV Web Studio. You may request account deletion or export of your account records at any time through our official support channels.

7. Contact
If you have questions about this Privacy Policy or your data rights, reach out via https://beeftv.ai or our official community channels listed on the website.`

type LegalSettings struct {
	UserAgreement             string `json:"user_agreement"`
	BeefTVUserAgreement       string `json:"beeftv_user_agreement"`
	BeefTVGlobalUserAgreement string `json:"beeftv_global_user_agreement"`
	PrivacyPolicy             string `json:"privacy_policy"`
	BeefTVGlobalPrivacyPolicy string `json:"beeftv_global_privacy_policy"`
}

// UserAgreementForBrand returns the brand-specific user agreement when
// configured for BeefTV, falling back to the shared UserAgreement so rollout
// remains zero-downtime and other brands never inherit BeefTV-only terms.
func (s *LegalSettings) UserAgreementForBrand(brand string) string {
	if s == nil {
		return ""
	}
	if brand == "beeftv" && strings.TrimSpace(s.BeefTVUserAgreement) != "" {
		return s.BeefTVUserAgreement
	}
	return s.UserAgreement
}

// UserAgreementForSite returns the English global terms for BeefTV Global hosts
// (beeftv.ai / api.beeftv.ai) while preserving brand-specific Chinese terms elsewhere.
func (s *LegalSettings) UserAgreementForSite(brand, siteVariant string) string {
	if brand == "beeftv" && strings.EqualFold(strings.TrimSpace(siteVariant), "global") {
		if s != nil && strings.TrimSpace(s.BeefTVGlobalUserAgreement) != "" {
			return s.BeefTVGlobalUserAgreement
		}
		return DefaultBeefTVGlobalUserAgreementEN
	}
	return s.UserAgreementForBrand(brand)
}

// PrivacyPolicyForSite returns the English global privacy policy for BeefTV Global hosts
// while preserving the shared privacy policy for domestic/other hosts.
func (s *LegalSettings) PrivacyPolicyForSite(brand, siteVariant string) string {
	if brand == "beeftv" && strings.EqualFold(strings.TrimSpace(siteVariant), "global") {
		if s != nil && strings.TrimSpace(s.BeefTVGlobalPrivacyPolicy) != "" {
			return s.BeefTVGlobalPrivacyPolicy
		}
		return DefaultBeefTVGlobalPrivacyPolicyEN
	}
	if s == nil {
		return ""
	}
	return s.PrivacyPolicy
}

var defaultLegalSettings = LegalSettings{
	UserAgreement:             "",
	BeefTVUserAgreement:       "",
	BeefTVGlobalUserAgreement: "",
	PrivacyPolicy:             "",
	BeefTVGlobalPrivacyPolicy: "",
}

func init() {
	config.GlobalConfig.Register("legal", &defaultLegalSettings)
}

func GetLegalSettings() *LegalSettings {
	return &defaultLegalSettings
}
