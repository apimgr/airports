package main

import (
	"testing"
	"time"
)

func TestBuildEpochAndDate(t *testing.T) {
	oldEpoch := BuildEpoch
	t.Cleanup(func() { BuildEpoch = oldEpoch })
	tests := []struct {
		name      string
		epoch     string
		wantEpoch int64
		wantDate  string
	}{
		{name: "unset", epoch: "0", wantEpoch: 0, wantDate: "N/A"},
		{name: "invalid", epoch: "invalid", wantEpoch: 0, wantDate: "N/A"},
		{name: "valid", epoch: "1765112713", wantEpoch: 1765112713, wantDate: time.Unix(1765112713, 0).UTC().Format(time.RFC3339)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			BuildEpoch = test.epoch
			gotEpoch := buildEpoch()
			if gotEpoch != test.wantEpoch {
				t.Errorf("buildEpoch() = %d, want %d", gotEpoch, test.wantEpoch)
			}
			if got := buildDateFromEpoch(test.epoch); got != test.wantDate {
				t.Errorf("buildDateFromEpoch(%q) = %q, want %q", test.epoch, got, test.wantDate)
			}
		})
	}
}
