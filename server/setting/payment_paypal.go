package setting

var PayPalEnabled = false
var PayPalClientID = ""
var PayPalClientSecret = ""
var PayPalWebhookID = ""
var PayPalSandbox = true
var PayPalUnitPrice = 1.0
var PayPalMinTopUp = 1

// Global PayPal is isolated from the legacy/domestic PayPal account so its
// credentials and environment can be rolled out independently.
var GlobalPayPalEnabled = false
var GlobalPayPalClientID = ""
var GlobalPayPalClientSecret = ""
var GlobalPayPalWebhookID = ""
var GlobalPayPalSandbox = true
