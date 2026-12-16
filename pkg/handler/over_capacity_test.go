package handler

import (
	"testing"
	"time"
)

func TestOverCapacityHandler_Handle(t *testing.T) {
	base := time.Date(2026, 1, 10, 10, 0, 0, 0, time.UTC)
	at := func(minutes int) time.Time { return base.Add(time.Duration(minutes) * time.Minute) }
	kwh := OverCapacityHandler{PerUnit: 1, Unit: "kWh"}
	cubic := OverCapacityHandler{PerUnit: 1000, Unit: "m³"}
	limit100 := map[string]string{testMaxKey: "100"}
	type step struct {
		value       interface{}
		at          time.Time
		wantAnomaly bool
		wantDesc    string
	}
	tests := []struct {
		name       string
		handler    OverCapacityHandler
		attributes map[string]string
		steps      []step
	}{
		{
			name:    "no_attribute_is_off",
			handler: kwh,
			steps:   []step{{value: 0.0, at: at(0)}, {value: 100000.0, at: at(10)}},
		},
		{
			name:       "zero_limit_is_off",
			handler:    kwh,
			attributes: map[string]string{testMaxKey: "0"},
			steps:      []step{{value: 0.0, at: at(0)}, {value: 100000.0, at: at(10)}},
		},
		{
			name:       "invalid_is_off",
			handler:    kwh,
			attributes: map[string]string{testMaxKey: "viel"},
			steps:      []step{{value: 0.0, at: at(0)}, {value: 100000.0, at: at(10)}},
		},
		{
			name:       "within_limit_is_not_reported",
			handler:    kwh,
			attributes: limit100,
			steps:      []step{{value: 0.0, at: at(0)}, {value: 60.0, at: at(20)}, {value: 100.0, at: at(40)}},
		},
		{
			name:       "exceeding_within_one_hour_reports_once",
			handler:    kwh,
			attributes: limit100,
			steps: []step{
				{value: 0.0, at: at(0)},
				{value: 60.0, at: at(20)},
				{value: 120.5, at: at(40), wantAnomaly: true, wantDesc: "Meter reading rose by 120.5 kWh within an hour, more than the meter can measure (100 kWh)."},
				{value: 200.0, at: at(50)},
			},
		},
		{
			name:       "next_hour_can_report_again",
			handler:    kwh,
			attributes: limit100,
			steps: []step{
				{value: 0.0, at: at(0)},
				{value: 150.0, at: at(30), wantAnomaly: true, wantDesc: "Meter reading rose by 150 kWh within an hour, more than the meter can measure (100 kWh)."},
				{value: 160.0, at: at(55)},
				{value: 400.0, at: at(80), wantAnomaly: true, wantDesc: "Meter reading rose by 240 kWh within an hour, more than the meter can measure (100 kWh)."},
			},
		},
		{
			// 90 kWh an hour with the last reading before 11:00 taken at 10:20: by 11:59 the window
			// spans 99 minutes and rises by 148.5, which is still 90 an hour
			name:       "window_from_the_reading_before_the_hour_is_judged_per_hour",
			handler:    kwh,
			attributes: limit100,
			steps: []step{
				{value: 30.0, at: at(20)},
				{value: 91.5, at: at(61)},
				{value: 135.0, at: at(90)},
				{value: 178.5, at: at(119)},
			},
		},
		{
			name:       "gap_longer_than_an_hour_is_judged_by_its_average",
			handler:    kwh,
			attributes: limit100,
			steps: []step{
				{value: 0.0, at: at(0)},
				{value: 150.0, at: at(120)},
				{value: 600.0, at: at(240), wantAnomaly: true, wantDesc: "Meter reading rose by 225 kWh within an hour, more than the meter can measure (100 kWh)."},
			},
		},
		{
			name:       "decrease_resets_the_level",
			handler:    kwh,
			attributes: limit100,
			steps: []step{
				{value: 5000.0, at: at(0)},
				{value: 10.0, at: at(10)},
				{value: 90.0, at: at(20)},
			},
		},
		{
			name:       "cubic_metres_are_compared_in_litres",
			handler:    cubic,
			attributes: map[string]string{testMaxKey: "2"},
			steps: []step{
				{value: 1000.0, at: at(0)},
				{value: 2900.0, at: at(20)},
				{value: 3250.0, at: at(40), wantAnomaly: true, wantDesc: "Meter reading rose by 2.25 m³ within an hour, more than the meter can measure (2 m³)."},
			},
		},
		{
			name:       "nil_is_ignored",
			handler:    kwh,
			attributes: limit100,
			steps:      []step{{value: 0.0, at: at(0)}, {value: nil, at: at(10)}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := &TestStore{}
			for i, s := range tt.steps {
				anomaly, desc, err := tt.handler.Handle(testContext(t, store, tt.attributes, s.at), []interface{}{s.value})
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
