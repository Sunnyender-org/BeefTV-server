package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The forward target is where BeefAPI hands a BFShop order's Infini callback, so
// a bad value must be refused at write time instead of failing every unknown
// callback at runtime.
func TestValidateInfiniBFShopWebhookURL(t *testing.T) {
	valid := []string{
		"",
		"https://shop.example.com/api/v1/payments/webhook/infini",
		"http://127.0.0.1:8080/api/v1/payments/webhook/infini",
	}
	for _, value := range valid {
		require.NoError(t, validateOptionValue("InfiniBFShopWebhookURL", value), "%q", value)
	}

	invalid := []string{
		" ",
		"shop.example.com/api/v1/payments/webhook/infini",
		"/api/v1/payments/webhook/infini",
		"ftp://shop.example.com/webhook",
		" https://shop.example.com/api/v1/payments/webhook/infini",
		"https://",
	}
	for _, value := range invalid {
		require.Error(t, validateOptionValue("InfiniBFShopWebhookURL", value), "%q", value)
	}
}
