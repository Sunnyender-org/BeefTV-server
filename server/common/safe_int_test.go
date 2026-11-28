package common

import (
	"math"
	"testing"
)

func TestSafeInt64ToUint64(t *testing.T) {
	if _, ok := SafeInt64ToUint64(-1); ok {
		t.Fatal("negative int64 must not convert to uint64")
	}
	got, ok := SafeInt64ToUint64(math.MaxInt64)
	if !ok {
		t.Fatal("MaxInt64 should convert to uint64")
	}
	if got != uint64(math.MaxInt64) {
		t.Fatalf("unexpected conversion: got %d", got)
	}
}

func TestSafeUint64ToInt64(t *testing.T) {
	if _, ok := SafeUint64ToInt64(uint64(math.MaxInt64) + 1); ok {
		t.Fatal("value above MaxInt64 must not convert to int64")
	}
	got, ok := SafeUint64ToInt64(uint64(math.MaxInt64))
	if !ok {
		t.Fatal("MaxInt64 should convert to int64")
	}
	if got != math.MaxInt64 {
		t.Fatalf("unexpected conversion: got %d", got)
	}
}

func TestSafeUint64ToInt(t *testing.T) {
	if _, ok := SafeUint64ToInt(uint64(math.MaxInt) + 1); ok {
		t.Fatal("value above MaxInt must not convert to int")
	}
	got, ok := SafeUint64ToInt(uint64(math.MaxInt))
	if !ok {
		t.Fatal("MaxInt should convert to int")
	}
	if got != math.MaxInt {
		t.Fatalf("unexpected conversion: got %d", got)
	}
}
