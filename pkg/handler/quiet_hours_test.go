package handler

import (
	"testing"
	"time"
)

func TestQuietHoursHandler_Handle(t *testing.T) {
	berlin, err := time.LoadLocation(berlinTestZone)
	if err != nil {
		t.Skip("no tzdata:", err)
	}
	local := func(day int, hour int, minute int) time.Time {
		return time.Date(2026, 1, day, hour, minute, 0, 0, berlin)
	}
	type step struct {
		at          time.Time
		wantAnomaly bool
		wantDesc    string
	}
	attr := func(value string) map[string]string { return map[string]string{testQuietKey: value} }
	tests := []struct {
		name       string
		attributes map[string]string
		steps      []step
	}{
		{
			name:       "inside_and_outside",
			attributes: attr("0-6"),
			steps: []step{
				{at: local(10, 7, 0)},
				{at: local(10, 6, 0)},
				{at: local(10, 0, 0), wantAnomaly: true, wantDesc: "Value received at 00:00 within the quiet hours 0–6."},
			},
		},
		{
			name:       "upper_bound_is_exclusive",
			attributes: attr("0-6"),
			steps:      []step{{at: local(10, 5, 59), wantAnomaly: true, wantDesc: "Value received at 05:59 within the quiet hours 0–6."}},
		},
		{
			name:       "once_per_night",
			attributes: attr("0-6"),
			steps: []step{
				{at: local(10, 1, 0), wantAnomaly: true, wantDesc: "Value received at 01:00 within the quiet hours 0–6."},
				{at: local(10, 2, 0)},
				{at: local(11, 3, 0), wantAnomaly: true, wantDesc: "Value received at 03:00 within the quiet hours 0–6."},
			},
		},
		{
			name:       "across_midnight_belongs_to_the_evening_before",
			attributes: attr("22-5"),
			steps: []step{
				{at: local(10, 22, 30), wantAnomaly: true, wantDesc: "Value received at 22:30 within the quiet hours 22–5."},
				{at: local(11, 2, 0)},
				{at: local(11, 12, 0)},
				{at: local(11, 23, 0), wantAnomaly: true, wantDesc: "Value received at 23:00 within the quiet hours 22–5."},
			},
		},
		{
			name:       "across_midnight_morning_first_is_one_night",
			attributes: attr("22-5"),
			steps: []step{
				{at: local(11, 2, 0), wantAnomaly: true, wantDesc: "Value received at 02:00 within the quiet hours 22–5."},
				{at: local(11, 4, 0)},
			},
		},
		{
			name:       "from_equal_to_is_off",
			attributes: attr("3-3"),
			steps:      []step{{at: local(10, 3, 0)}},
		},
		{
			name:       "invalid_is_off",
			attributes: attr("25-3"),
			steps:      []step{{at: local(10, 1, 0)}},
		},
		{
			name:       "malformed_is_off",
			attributes: attr("night"),
			steps:      []step{{at: local(10, 1, 0)}},
		},
		{
			name:  "no_attribute_is_off",
			steps: []step{{at: local(10, 1, 0)}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &TestStore{}
			for i, s := range tt.steps {
				anomaly, desc, err := QuietHoursHandler{}.Handle(testContext(t, store, tt.attributes, s.at.UTC()), []interface{}{1.0})
				if err != nil {
					t.Fatalf("step %d: %v", i, err)
				}
				if anomaly != s.wantAnomaly || desc != s.wantDesc {
					t.Errorf("step %d: got (%v, %q), want (%v, %q)", i, anomaly, desc, s.wantAnomaly, s.wantDesc)
				}
			}
		})
	}
}
