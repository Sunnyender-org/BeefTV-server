package common

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

type verificationValue struct {
	code string
	time time.Time
}

const (
	EmailVerificationPurpose = "v"
	PasswordResetPurpose     = "r"
	// EmailBindPurpose is a distinct purpose from EmailVerificationPurpose so a
	// code minted for account registration can never be replayed to bind an
	// address onto another account, and vice versa.
	EmailBindPurpose = "b"
)

var verificationMutex sync.Mutex
var verificationMap map[string]verificationValue
var verificationMapMaxSize = 10
var VerificationValidMinutes = 10

func GenerateVerificationCode(length int) string {
	code := uuid.New().String()
	code = strings.Replace(code, "-", "", -1)
	if length == 0 {
		return code
	}
	return code[:length]
}

// BindVerificationKey scopes an account-binding code to the requesting account
// as well as the address.
//
// The store is keyed by purpose+key, so without the user id a code minted for
// one account would be redeemable by any other account that asked for the same
// address — the flow would prove "somebody can read this mailbox", not "this
// signed-in account owns this mailbox". Including the id makes the code usable
// only by the account it was issued to.
func BindVerificationKey(userID int, email string) string {
	return fmt.Sprintf("%d:%s", userID, strings.ToLower(strings.TrimSpace(email)))
}

func RegisterVerificationCodeWithKey(key string, code string, purpose string) {
	verificationMutex.Lock()
	defer verificationMutex.Unlock()
	verificationMap[purpose+key] = verificationValue{
		code: code,
		time: time.Now(),
	}
	if len(verificationMap) > verificationMapMaxSize {
		removeExpiredPairs()
	}
}

func VerifyCodeWithKey(key string, code string, purpose string) bool {
	verificationMutex.Lock()
	defer verificationMutex.Unlock()
	value, okay := verificationMap[purpose+key]
	now := time.Now()
	if !okay || int(now.Sub(value.time).Seconds()) >= VerificationValidMinutes*60 {
		return false
	}
	return code == value.code
}

func DeleteKey(key string, purpose string) {
	verificationMutex.Lock()
	defer verificationMutex.Unlock()
	delete(verificationMap, purpose+key)
}

// ConsumeVerificationCodeWithKey verifies a code and deletes it in the same
// critical section, so a verified code can be redeemed exactly once even when
// several requests present it concurrently.
//
// The (purpose, key) pair is part of the lookup: a code issued for one purpose
// is not a credential for another. Callers that change account state must use
// this rather than VerifyCodeWithKey, which only compares.
func ConsumeVerificationCodeWithKey(key string, code string, purpose string) bool {
	verificationMutex.Lock()
	defer verificationMutex.Unlock()
	mapKey := purpose + key
	value, okay := verificationMap[mapKey]
	now := time.Now()
	if !okay || int(now.Sub(value.time).Seconds()) >= VerificationValidMinutes*60 {
		return false
	}
	if code != value.code {
		return false
	}
	delete(verificationMap, mapKey)
	return true
}

// no lock inside, so the caller must lock the verificationMap before calling!
func removeExpiredPairs() {
	now := time.Now()
	for key := range verificationMap {
		if int(now.Sub(verificationMap[key].time).Seconds()) >= VerificationValidMinutes*60 {
			delete(verificationMap, key)
		}
	}
}

func init() {
	verificationMutex.Lock()
	defer verificationMutex.Unlock()
	verificationMap = make(map[string]verificationValue)
}
