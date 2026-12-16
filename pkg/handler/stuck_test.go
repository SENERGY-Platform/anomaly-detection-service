package handler

import (
	"strings"
	"testing"
	"time"
)

const (
	testStuckKey    = "maintenance/stuck-hours"
	testMaxKey      = "maintenance/max-per-hour"
	testQuietKey    = "maintenance/quiet-hours"
	berlinTestZone  = "Europe/Berlin"
	testDeviceName  = "test-device"
	testServiceName = "test-service"
)

func testSettings(t *testing.T) Settings {
	t.Helper()
	location, err := time.LoadLocation(berlinTestZone)
	if err != nil {
		t.Skip("no tzdata:", err)
	}
	return Settings{Location: location, StuckHoursKey: testStuckKey, MaxPerHourKey: testMaxKey, QuietHoursKey: testQuietKey}
}

func testContext(t *testing.T, store Store, attributes map[string]string, at time.Time) Context {
	return Context{HandlerName: "h", DeviceId: testDeviceName, ServiceId: testServiceName, Store: store, Time: at, Attributes: attributes, Settings: testSettings(t)}
}

func TestStuckHandler_Handle(t *testing.T) {
	winter := time.Date(2026, 1, 10, 12, 0, 0, 0, time.UTC)
	summer := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	hours := func(base time.Time, h int) time.Time { return base.Add(time.Duration(h) * time.Hour) }
	attr := func(value string) map[string]string { return map[string]string{testStuckKey: value} }
	type step struct {
		value       interface{}
		at          time.Time
		wantAnomaly bool
		wantDesc    string
	}
	tests := []struct {
		name       string
		handler    StuckHandler
		attributes map[string]string
		steps      []step
	}{
		{
			name:       "first_message_stores_without_report",
			attributes: attr("1"),
			steps:      []step{{value: 5.0, at: winter}},
		},
		{
			name:       "change_resets_the_clock",
			attributes: attr("2"),
			steps: []step{
				{value: 5.0, at: winter},
				{value: 5.0, at: hours(winter, 1)},
				{value: 6.0, at: hours(winter, 3)},
				{value: 6.0, at: hours(winter, 4)},
			},
		},
		{
			name:       "limit_exceeded_reports_once",
			attributes: attr("2"),
			steps: []step{
				{value: 5.0, at: winter},
				{value: 5.0, at: hours(winter, 2)},
				{value: 5.0, at: hours(winter, 3), wantAnomaly: true, wantDesc: "Meter reading has not changed since 2026-01-10T12:00 UTC."},
				{value: 5.0, at: hours(winter, 4)},
				{value: 5.0, at: hours(winter, 40)},
			},
		},
		{
			name:       "fractional_limit",
			attributes: attr("0.5"),
			steps: []step{
				{value: 5.0, at: winter},
				{value: 5.0, at: winter.Add(31 * time.Minute), wantAnomaly: true, wantDesc: "Meter reading has not changed since 2026-01-10T12:00 UTC."},
			},
		},
		{
			name:       "change_then_stuck_again_reports_again",
			attributes: attr("2"),
			steps: []step{
				{value: 5.0, at: winter},
				{value: 5.0, at: hours(winter, 3), wantAnomaly: true, wantDesc: "Meter reading has not changed since 2026-01-10T12:00 UTC."},
				{value: 6.0, at: hours(winter, 4)},
				{value: 6.0, at: hours(winter, 7), wantAnomaly: true, wantDesc: "Meter reading has not changed since 2026-01-10T16:00 UTC."},
			},
		},
		{
			name:       "attribute_zero_is_off_even_for_gas",
			handler:    StuckHandler{DefaultLimit: stuckGasDefault},
			attributes: attr("0"),
			steps:      []step{{value: 5.0, at: winter}, {value: 5.0, at: hours(winter, 100)}},
		},
		{
			name:       "invalid_attribute_counts_as_absent",
			attributes: attr("abc"),
			steps:      []step{{value: 5.0, at: winter}, {value: 5.0, at: hours(winter, 100)}},
		},
		{
			name:       "negative_attribute_counts_as_absent",
			handler:    StuckHandler{DefaultLimit: stuckGasDefault},
			attributes: attr("-1"),
			steps: []step{
				{value: 5.0, at: winter},
				{value: 5.0, at: hours(winter, 49), wantAnomaly: true, wantDesc: "Meter reading has not changed since 2026-01-10T12:00 UTC."},
			},
		},
		{
			name:    "gas_default_inside_the_season",
			handler: StuckHandler{DefaultLimit: stuckGasDefault},
			steps: []step{
				{value: 5.0, at: winter},
				{value: 5.0, at: hours(winter, 47)},
				{value: 5.0, at: hours(winter, 49), wantAnomaly: true, wantDesc: "Meter reading has not changed since 2026-01-10T12:00 UTC."},
			},
		},
		{
			name:    "gas_default_outside_the_season",
			handler: StuckHandler{DefaultLimit: stuckGasDefault},
			steps:   []step{{value: 5.0, at: summer}, {value: 5.0, at: hours(summer, 100)}},
		},
		{
			name:       "attribute_holds_outside_the_season",
			handler:    StuckHandler{DefaultLimit: stuckGasDefault},
			attributes: attr("10"),
			steps: []step{
				{value: 5.0, at: summer},
				{value: 5.0, at: hours(summer, 11), wantAnomaly: true, wantDesc: "Meter reading has not changed since 2026-07-10T12:00 UTC."},
			},
		},
		{
			// 2026-04-30 23:30 UTC is already 1 May in Berlin
			name:    "season_is_read_in_local_time",
			handler: StuckHandler{DefaultLimit: stuckGasDefault},
			steps: []step{
				{value: 5.0, at: time.Date(2026, 4, 28, 12, 0, 0, 0, time.UTC)},
				{value: 5.0, at: time.Date(2026, 4, 30, 23, 30, 0, 0, time.UTC)},
			},
		},
		{
			name:  "electricity_without_attribute_is_off",
			steps: []step{{value: 5.0, at: winter}, {value: 5.0, at: hours(winter, 500)}},
		},
		{
			name:       "nil_is_ignored",
			attributes: attr("1"),
			steps: []step{
				{value: 5.0, at: winter},
				{value: nil, at: hours(winter, 5)},
				{value: 5.0, at: hours(winter, 6), wantAnomaly: true, wantDesc: "Meter reading has not changed since 2026-01-10T12:00 UTC."},
			},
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

func TestStuckHandler_RegisteredNames(t *testing.T) {
	for _, name := range []string{
		"stuck_anom_electricity_consumption_total_kwh", "stuck_anom_electricity_generation_kwh", "stuck_anom_volume_water_liter", "stuck_anom_consumption_gas_liter",
		"over_capacity_anom_electricity_consumption_total_kwh", "over_capacity_anom_electricity_generation_kwh", "over_capacity_anom_volume_water_liter", "over_capacity_anom_consumption_gas_liter",
		"quiet_hours_anom_electricity_consumption_total_kwh", "quiet_hours_anom_electricity_generation_kwh", "quiet_hours_anom_volume_water_liter", "quiet_hours_anom_consumption_gas_liter",
	} {
		found := false
		for _, entry := range Registry.List() {
			if entry.Name == name {
				found = true
				if entry.BufferSize != 1 || strings.TrimSpace(entry.DisplayName) == "" {
					t.Errorf("%s: unexpected entry %+v", name, entry)
				}
			}
		}
		if !found {
			t.Errorf("%s is not registered", name)
		}
	}
}
