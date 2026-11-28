package common

import (
	"fmt"
	"log"
)

func SecurityAlert(eventType string, detail string) {
	msg := fmt.Sprintf("[SECURITY] %s: %s", eventType, detail)
	log.Println(msg)
	SysError(msg)
}
