package ratio_setting

import "testing"

func TestWan3EstimatedReserveSeconds(t *testing.T) {
	if Wan3MaxDuration != 30 {
		t.Fatalf("Wan3MaxDuration = %d, want 30", Wan3MaxDuration)
	}
	if Wan3MaxReferenceVideoDuration != 15 {
		t.Fatalf("Wan3MaxReferenceVideoDuration = %d, want 15", Wan3MaxReferenceVideoDuration)
	}
	if Wan3MaxBillableReferenceSeconds != 16 {
		t.Fatalf("Wan3MaxBillableReferenceSeconds = %d, want 16", Wan3MaxBillableReferenceSeconds)
	}
	if Wan3MaxBillableSeconds != 46 {
		t.Fatalf("Wan3MaxBillableSeconds = %d, want 46", Wan3MaxBillableSeconds)
	}
	tests := []struct {
		duration          int
		hasReferenceVideo bool
		want              int
	}{
		{duration: 5, hasReferenceVideo: false, want: 5},
		{duration: 15, hasReferenceVideo: false, want: 15},
		{duration: 30, hasReferenceVideo: false, want: 30},
		{duration: 5, hasReferenceVideo: true, want: 30},
		{duration: 14, hasReferenceVideo: true, want: 30},
		{duration: 15, hasReferenceVideo: true, want: 31},
		{duration: 30, hasReferenceVideo: true, want: 46},
	}
	for _, tc := range tests {
		if got := Wan3EstimatedReserveSeconds(tc.duration, tc.hasReferenceVideo); got != tc.want {
			t.Errorf("Wan3EstimatedReserveSeconds(%d, %v) = %d, want %d", tc.duration, tc.hasReferenceVideo, got, tc.want)
		}
	}
}
