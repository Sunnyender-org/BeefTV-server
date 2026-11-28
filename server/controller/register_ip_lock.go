package controller

import (
	"strings"
	"sync"
)

type registerIPLockRef struct {
	mu   sync.Mutex
	refs int
}

var registerIPLocks sync.Map
var registerIPLocksCreateMu sync.Mutex

func acquireRegisterIPLock(registerIP string) func() {
	registerIP = strings.TrimSpace(registerIP)
	if registerIP == "" {
		return func() {}
	}

	registerIPLocksCreateMu.Lock()
	var lockRef *registerIPLockRef
	if value, ok := registerIPLocks.Load(registerIP); ok {
		lockRef = value.(*registerIPLockRef)
	} else {
		lockRef = &registerIPLockRef{}
		registerIPLocks.Store(registerIP, lockRef)
	}
	lockRef.refs++
	registerIPLocksCreateMu.Unlock()

	lockRef.mu.Lock()
	return func() {
		lockRef.mu.Unlock()

		registerIPLocksCreateMu.Lock()
		lockRef.refs--
		if lockRef.refs == 0 {
			registerIPLocks.Delete(registerIP)
		}
		registerIPLocksCreateMu.Unlock()
	}
}
