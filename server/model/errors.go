package model

import "errors"

// Common errors
var (
	ErrDatabase = errors.New("database error")
)

// User auth errors
var (
	ErrInvalidCredentials   = errors.New("invalid credentials")
	ErrUserEmptyCredentials = errors.New("empty credentials")
	ErrUserBanned           = errors.New("user banned")
)

// Token auth errors
var (
	ErrTokenNotProvided       = errors.New("token not provided")
	ErrTokenInvalid           = errors.New("token invalid")
	ErrTokenQuotaInsufficient = errors.New("token quota insufficient")
)

// Redemption errors
var ErrRedeemFailed = errors.New("redeem.failed")

// 2FA errors
var ErrTwoFANotEnabled = errors.New("2fa not enabled")
