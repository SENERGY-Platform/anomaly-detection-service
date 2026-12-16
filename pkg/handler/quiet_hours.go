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
	"strconv"
	"strings"
)

func init() {
	/* Get Energy, kWh. Same selection as jump_back. The name is the key of the stored state and
	   anomalies and must not change. */
	Registry.RegisterWithAnyAspect("quiet_hours_anom_electricity_consumption_total_kwh", "Value within quiet hours", "urn:infai:ses:measuring-function:474471c3-e401-4b54-8963-53739a3b1de4", []string{
		"urn:infai:ses:aspect:fdc999eb-d366-44e8-9d24-bfd48d5fece1", // Total
		"urn:infai:ses:aspect:74a7b913-73ac-42b7-9b35-573f2c1e97cf", // Consumption
		"urn:infai:ses:aspect:412a48ad-3a80-46f7-8b99-408c4b9c3528", // Electricity
		"urn:infai:ses:aspect:1d69d3b6-d16f-430c-bf58-f23b26cd84c4", // Heating
	}, "urn:infai:ses:characteristic:3febed55-ba9b-43dc-8709-9c73bae3716e", 1, QuietHoursHandler{})

	/* Get Energy, kWh, Generation: the feed-in register, selected like jump_back. */
	Registry.RegisterWithPreferredAspects("quiet_hours_anom_electricity_generation_kwh", "Value within quiet hours", "urn:infai:ses:measuring-function:474471c3-e401-4b54-8963-53739a3b1de4", []string{
		"urn:infai:ses:aspect:fa09fdeb-3dbe-42ca-9404-1ee9380bce2f", // Generation
	}, []string{
		"urn:infai:ses:aspect:fdc999eb-d366-44e8-9d24-bfd48d5fece1", // Total
	}, []string{
		"urn:infai:ses:aspect:82b9e844-1fa6-4fb5-8213-ec7333a9a8ba", // Today
	}, "urn:infai:ses:characteristic:3febed55-ba9b-43dc-8709-9c73bae3716e", 1, QuietHoursHandler{})

	/* Get Volume, Water, Liter */
	Registry.Register("quiet_hours_anom_volume_water_liter", "Value within quiet hours", "urn:infai:ses:measuring-function:f5344662-63d2-40b7-9b9e-0b28a2d34252", "urn:infai:ses:aspect:b8b3b549-3b01-4604-a727-20aa528c21c9", "urn:infai:ses:characteristic:aeb260f8-5fe5-4989-9e66-3c0a4ff273c4", 1, QuietHoursHandler{})

	/* Get Volume, Gas, Liter */
	Registry.Register("quiet_hours_anom_consumption_gas_liter", "Value within quiet hours", "urn:infai:ses:measuring-function:f5344662-63d2-40b7-9b9e-0b28a2d34252", "urn:infai:ses:aspect:7ea324c1-48e4-419a-a499-325d79dac09f", "urn:infai:ses:characteristic:aeb260f8-5fe5-4989-9e66-3c0a4ff273c4", 1, QuietHoursHandler{})
}

// QuietHoursHandler reports a value received within the device's quiet hours, once per night.
// The attribute holds local hours "<from>-<to>", the window running from the start of hour from
// to the start of hour to and across midnight when to is the smaller. A device without a valid
// window, or one with from equal to to, is not checked.
type QuietHoursHandler struct{}

// quietHoursState is stored per handler, device and service.
type quietHoursState struct {
	// Night is the local date the last reported night began on
	Night string `json:"night"`
}

func (this QuietHoursHandler) Handle(context Context, values []interface{}) (anomaly bool, description string, err error) {
	if len(values) == 0 || values[len(values)-1] == nil {
		return false, "", nil
	}
	from, to, ok := this.window(context)
	if !ok {
		return false, "", nil
	}
	local := context.Time.In(context.Settings.location())
	hour := local.Hour()
	acrossMidnight := from > to
	var inside bool
	if acrossMidnight {
		inside = hour >= from || hour < to
	} else {
		inside = hour >= from && hour < to
	}
	if !inside {
		return false, "", nil
	}
	// the part of a night after midnight belongs to the evening it began on
	night := local
	if acrossMidnight && hour < to {
		night = local.AddDate(0, 0, -1)
	}
	nightKey := night.Format("2006-01-02")

	stateKey := context.PrepareKey(context.HandlerName, "state")
	state := quietHoursState{}
	_, err = context.Store.Get(stateKey, &state)
	if err != nil {
		return false, "", err
	}
	if state.Night == nightKey {
		return false, "", nil
	}
	err = context.Store.Set(stateKey, quietHoursState{Night: nightKey})
	if err != nil {
		return false, "", err
	}
	slog.Info("Value received within quiet hours.", "device_id", context.DeviceId, "service_id", context.ServiceId, "night", nightKey)
	return true, fmt.Sprintf("Value received at %s within the quiet hours %d–%d.", local.Format("15:04"), from, to), nil
}

// window parses the attribute. An invalid value is logged once and counts as absent.
func (this QuietHoursHandler) window(context Context) (from int, to int, ok bool) {
	key := context.Settings.QuietHoursKey
	raw, present := context.attribute(key)
	if !present {
		return 0, 0, false
	}
	fromRaw, toRaw, found := strings.Cut(raw, "-")
	from, errFrom := strconv.Atoi(strings.TrimSpace(fromRaw))
	to, errTo := strconv.Atoi(strings.TrimSpace(toRaw))
	if !found || errFrom != nil || errTo != nil || from < 0 || from > 23 || to < 0 || to > 23 {
		context.logInvalidAttribute(key, raw)
		return 0, 0, false
	}
	return from, to, from != to
}
