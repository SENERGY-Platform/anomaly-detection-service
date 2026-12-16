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
	"log/slog"
	"strconv"
	"time"
)

func init() {
	/* Get Energy, kWh. Same selection as jump_back. The name is the key of the stored state and
	   anomalies and must not change. */
	Registry.RegisterWithAnyAspect("stuck_anom_electricity_consumption_total_kwh", "Meter reading does not change", "urn:infai:ses:measuring-function:474471c3-e401-4b54-8963-53739a3b1de4", []string{
		"urn:infai:ses:aspect:fdc999eb-d366-44e8-9d24-bfd48d5fece1", // Total
		"urn:infai:ses:aspect:74a7b913-73ac-42b7-9b35-573f2c1e97cf", // Consumption
		"urn:infai:ses:aspect:412a48ad-3a80-46f7-8b99-408c4b9c3528", // Electricity
		"urn:infai:ses:aspect:1d69d3b6-d16f-430c-bf58-f23b26cd84c4", // Heating
	}, "urn:infai:ses:characteristic:3febed55-ba9b-43dc-8709-9c73bae3716e", 1, StuckHandler{})

	/* Get Energy, kWh, Generation: the feed-in register, selected like jump_back. */
	Registry.RegisterWithPreferredAspects("stuck_anom_electricity_generation_kwh", "Meter reading does not change", "urn:infai:ses:measuring-function:474471c3-e401-4b54-8963-53739a3b1de4", []string{
		"urn:infai:ses:aspect:fa09fdeb-3dbe-42ca-9404-1ee9380bce2f", // Generation
	}, []string{
		"urn:infai:ses:aspect:fdc999eb-d366-44e8-9d24-bfd48d5fece1", // Total
	}, []string{
		"urn:infai:ses:aspect:82b9e844-1fa6-4fb5-8213-ec7333a9a8ba", // Today
	}, "urn:infai:ses:characteristic:3febed55-ba9b-43dc-8709-9c73bae3716e", 1, StuckHandler{})

	/* Get Volume, Water, Liter */
	Registry.Register("stuck_anom_volume_water_liter", "Meter reading does not change", "urn:infai:ses:measuring-function:f5344662-63d2-40b7-9b9e-0b28a2d34252", "urn:infai:ses:aspect:b8b3b549-3b01-4604-a727-20aa528c21c9", "urn:infai:ses:characteristic:aeb260f8-5fe5-4989-9e66-3c0a4ff273c4", 1, StuckHandler{})

	/* Get Volume, Gas, Liter */
	Registry.Register("stuck_anom_consumption_gas_liter", "Meter reading does not change", "urn:infai:ses:measuring-function:f5344662-63d2-40b7-9b9e-0b28a2d34252", "urn:infai:ses:aspect:7ea324c1-48e4-419a-a499-325d79dac09f", "urn:infai:ses:characteristic:aeb260f8-5fe5-4989-9e66-3c0a4ff273c4", 1, StuckHandler{DefaultLimit: stuckGasDefault})
}

const (
	// stuckGasDefault applies to gas meters without the attribute, inside the heating season only.
	stuckGasDefault = 48 * time.Hour
	// stuckMaxHours bounds the attribute so the limit cannot overflow a time.Duration.
	stuckMaxHours = 24 * 365 * 100
)

// StuckHandler reports a meter whose reading has not changed although messages keep arriving.
// The limit comes from the stuck-hours attribute of the device, 0 switching the check off. A
// handler with a DefaultLimit applies it to devices without the attribute, from October to April
// in the local time zone only: outside the season a gas meter standing still is normal.
// Electricity, heat and water have no default, since idle periods of any length are normal there.
type StuckHandler struct {
	DefaultLimit time.Duration
}

// stuckState is stored per handler, device and service. Times are unix seconds.
type stuckState struct {
	Value     float64 `json:"value"`
	ChangedAt int64   `json:"changed_at"`
	// Reported is set once the standstill since ChangedAt has been reported
	Reported bool `json:"reported"`
}

func (this StuckHandler) Handle(context Context, values []interface{}) (anomaly bool, description string, err error) {
	if len(values) == 0 || values[len(values)-1] == nil {
		return false, "", nil
	}
	value, err := Cast[float64](values[len(values)-1])
	if err != nil {
		return false, "", err
	}
	now := context.Time.Unix()

	stateKey := context.PrepareKey(context.HandlerName, "state")
	state := stuckState{}
	exists, err := context.Store.Get(stateKey, &state)
	if err != nil {
		return false, "", err
	}
	if !exists || value != state.Value {
		return false, "", context.Store.Set(stateKey, stuckState{Value: value, ChangedAt: now})
	}
	if state.Reported {
		return false, "", nil
	}
	limit, active := this.limit(context)
	if !active || time.Duration(now-state.ChangedAt)*time.Second <= limit {
		return false, "", nil
	}
	state.Reported = true
	err = context.Store.Set(stateKey, state)
	if err != nil {
		return false, "", err
	}
	since := time.Unix(state.ChangedAt, 0).UTC().Format("2006-01-02T15:04")
	slog.Info("Meter reading has not changed.", "device_id", context.DeviceId, "service_id", context.ServiceId, "since", since)
	return true, "Meter reading has not changed since " + since + " UTC.", nil
}

// limit is the device's own limit, or the handler's default inside the heating season.
// A missing, empty or invalid attribute falls back to the default; an invalid one is logged once.
func (this StuckHandler) limit(context Context) (limit time.Duration, active bool) {
	key := context.Settings.StuckHoursKey
	if raw, ok := context.attribute(key); ok {
		hours, err := strconv.ParseFloat(raw, 64)
		if err == nil && hours >= 0 && hours <= stuckMaxHours {
			return time.Duration(hours * float64(time.Hour)), hours > 0
		}
		context.logInvalidAttribute(key, raw)
	}
	if this.DefaultLimit <= 0 {
		return 0, false
	}
	month := context.Time.In(context.Settings.location()).Month()
	return this.DefaultLimit, month >= time.October || month <= time.April
}

// TakesNewerValuesOnly is true: a backlog flushed in older order must not count as a change.
func (this StuckHandler) TakesNewerValuesOnly() bool {
	return true
}
