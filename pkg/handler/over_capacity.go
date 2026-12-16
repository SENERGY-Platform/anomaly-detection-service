/*
 * Copyright 2025 InfAI (CC SES)
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *    http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package handler

import (
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"time"
)

func init() {
	/* Get Energy, kWh. Same selection as jump_back. The name is the key of the stored state and
	   anomalies and must not change. */
	Registry.RegisterWithAnyAspect("over_capacity_anom_electricity_consumption_total_kwh", "More counted than the meter can measure", "urn:infai:ses:measuring-function:474471c3-e401-4b54-8963-53739a3b1de4", []string{
		"urn:infai:ses:aspect:fdc999eb-d366-44e8-9d24-bfd48d5fece1", // Total
		"urn:infai:ses:aspect:74a7b913-73ac-42b7-9b35-573f2c1e97cf", // Consumption
		"urn:infai:ses:aspect:412a48ad-3a80-46f7-8b99-408c4b9c3528", // Electricity
		"urn:infai:ses:aspect:1d69d3b6-d16f-430c-bf58-f23b26cd84c4", // Heating
	}, "urn:infai:ses:characteristic:3febed55-ba9b-43dc-8709-9c73bae3716e", 1, OverCapacityHandler{PerUnit: 1, Unit: "kWh"})

	/* Get Energy, kWh, Generation: the feed-in register, selected like jump_back. */
	Registry.RegisterWithPreferredAspects("over_capacity_anom_electricity_generation_kwh", "More counted than the meter can measure", "urn:infai:ses:measuring-function:474471c3-e401-4b54-8963-53739a3b1de4", []string{
		"urn:infai:ses:aspect:fa09fdeb-3dbe-42ca-9404-1ee9380bce2f", // Generation
	}, []string{
		"urn:infai:ses:aspect:fdc999eb-d366-44e8-9d24-bfd48d5fece1", // Total
	}, []string{
		"urn:infai:ses:aspect:82b9e844-1fa6-4fb5-8213-ec7333a9a8ba", // Today
	}, "urn:infai:ses:characteristic:3febed55-ba9b-43dc-8709-9c73bae3716e", 1, OverCapacityHandler{PerUnit: 1, Unit: "kWh"})

	/* Get Volume, Water, Liter */
	Registry.Register("over_capacity_anom_volume_water_liter", "More counted than the meter can measure", "urn:infai:ses:measuring-function:f5344662-63d2-40b7-9b9e-0b28a2d34252", "urn:infai:ses:aspect:b8b3b549-3b01-4604-a727-20aa528c21c9", "urn:infai:ses:characteristic:aeb260f8-5fe5-4989-9e66-3c0a4ff273c4", 1, OverCapacityHandler{PerUnit: 1000, Unit: "m³"})

	/* Get Volume, Gas, Liter */
	Registry.Register("over_capacity_anom_consumption_gas_liter", "More counted than the meter can measure", "urn:infai:ses:measuring-function:f5344662-63d2-40b7-9b9e-0b28a2d34252", "urn:infai:ses:aspect:7ea324c1-48e4-419a-a499-325d79dac09f", "urn:infai:ses:characteristic:aeb260f8-5fe5-4989-9e66-3c0a4ff273c4", 1, OverCapacityHandler{PerUnit: 1000, Unit: "m³"})
}

// OverCapacityHandler reports a meter reading that rose by more than the device's
// max-per-hour attribute allows, which the meter cannot have counted. The attribute is in the
// unit read on the meter, PerUnit is how many of the received units make one of them (litres
// per cubic metre). A device without a positive limit is not checked.
type OverCapacityHandler struct {
	PerUnit float64
	Unit    string
}

// overCapacityState is stored per handler, device and service. Times are unix seconds.
type overCapacityState struct {
	PrevValue float64 `json:"prev_value"`
	PrevTime  int64   `json:"prev_time"`
	// HourStart is the start of the clock hour (UTC) the readings are summed over, HourValue the
	// level the meter had then, as far as it is known: the last reading before it.
	HourStart int64   `json:"hour_start"`
	HourValue float64 `json:"hour_value"`
	// HourTime is when HourValue was read, so the rise is judged over the window it really spans
	HourTime int64 `json:"hour_time"`
	// ReportedHour is the HourStart of the last report, so a hour is reported once
	ReportedHour int64 `json:"reported_hour"`
}

func (this OverCapacityHandler) Handle(context Context, values []interface{}) (anomaly bool, description string, err error) {
	if len(values) == 0 || values[len(values)-1] == nil {
		return false, "", nil
	}
	value, err := Cast[float64](values[len(values)-1])
	if err != nil {
		return false, "", err
	}
	now := context.Time.Unix()
	hour := context.Time.UTC().Truncate(time.Hour).Unix()

	stateKey := context.PrepareKey(context.HandlerName, "state")
	state := overCapacityState{}
	exists, err := context.Store.Get(stateKey, &state)
	if err != nil {
		return false, "", err
	}
	if !exists {
		return false, "", context.Store.Set(stateKey, overCapacityState{PrevValue: value, PrevTime: now, HourStart: hour, HourValue: value, HourTime: now, ReportedHour: -1})
	}

	// the limit is not read first: the state has to follow the meter even while no limit is set
	limit, limited := this.limit(context)
	elapsed := time.Duration(now-state.PrevTime) * time.Second
	rise := value - state.PrevValue
	rate := 0.0
	switch {
	case value < state.PrevValue:
		// a falling reading is jump_back's finding, only the level it counts from changes
		state.HourStart, state.HourValue, state.HourTime = hour, value, now
	case elapsed > time.Hour:
		// the hour start is unknown across a gap, so only the average over the gap can be judged
		perHour := rise / elapsed.Hours()
		if limited && perHour > limit && state.ReportedHour != hour {
			anomaly, rate = true, perHour
			state.ReportedHour = hour
		}
		state.HourStart, state.HourValue, state.HourTime = hour, value, now
	default:
		if hour != state.HourStart {
			state.HourStart, state.HourValue, state.HourTime = hour, state.PrevValue, state.PrevTime
		}
		// the window starts at the last reading before the hour and may span more than an hour
		window := math.Max(1, float64(now-state.HourTime)/3600)
		if limited && (value-state.HourValue)/window > limit && state.ReportedHour != state.HourStart {
			anomaly, rate = true, (value-state.HourValue)/window
			state.ReportedHour = state.HourStart
		}
	}
	state.PrevValue, state.PrevTime = value, now
	err = context.Store.Set(stateKey, state)
	if err != nil {
		return false, "", err
	}
	if !anomaly {
		return false, "", nil
	}
	slog.Info("Meter reading rose more than the meter can measure.", "device_id", context.DeviceId, "service_id", context.ServiceId, "rate_per_hour", rate, "limit", limit)
	return true, fmt.Sprintf("Meter reading rose by %s %s within an hour, more than the meter can measure (%s %s).",
		this.format(rate), this.Unit, this.format(limit), this.Unit), nil
}

// limit is the max-per-hour attribute in the received unit. A missing, empty, non-positive or
// invalid value switches the check off, an invalid one is logged once.
func (this OverCapacityHandler) limit(context Context) (limit float64, ok bool) {
	key := context.Settings.MaxPerHourKey
	raw, ok := context.attribute(key)
	if !ok {
		return 0, false
	}
	parsed, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) {
		context.logInvalidAttribute(key, raw)
		return 0, false
	}
	if parsed <= 0 {
		return 0, false
	}
	return parsed * this.PerUnit, true
}

// format writes an amount of the received unit in the unit read on the meter, two decimals at most.
func (this OverCapacityHandler) format(amount float64) string {
	return strconv.FormatFloat(math.Round(amount/this.PerUnit*100)/100, 'f', -1, 64)
}

// TakesNewerValuesOnly is true: a backlog flushed out of order would show rises that never happened.
func (this OverCapacityHandler) TakesNewerValuesOnly() bool {
	return true
}
