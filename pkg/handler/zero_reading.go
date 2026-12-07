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
)

func init() {
	/* Get Energy, kWh. Same selection as jump_back: electricity and heat meters carry
	   Consumption on the counter variable, not Total. The name is the key of the stored
	   buffers and anomalies and must not change. */
	Registry.RegisterWithAnyAspect("zero_reading_anom_electricity_consumption_total_kwh", "Meter reading is zero", "urn:infai:ses:measuring-function:474471c3-e401-4b54-8963-53739a3b1de4", []string{
		"urn:infai:ses:aspect:fdc999eb-d366-44e8-9d24-bfd48d5fece1", // Total
		"urn:infai:ses:aspect:74a7b913-73ac-42b7-9b35-573f2c1e97cf", // Consumption
		"urn:infai:ses:aspect:412a48ad-3a80-46f7-8b99-408c4b9c3528", // Electricity
		"urn:infai:ses:aspect:1d69d3b6-d16f-430c-bf58-f23b26cd84c4", // Heating
	}, "urn:infai:ses:characteristic:3febed55-ba9b-43dc-8709-9c73bae3716e", zeroReadingBufferSize, ZeroReadingHandler{})

	/* Get Volume, Water, Liter */
	Registry.Register("zero_reading_anom_volume_water_liter", "Meter reading is zero", "urn:infai:ses:measuring-function:f5344662-63d2-40b7-9b9e-0b28a2d34252", "urn:infai:ses:aspect:b8b3b549-3b01-4604-a727-20aa528c21c9", "urn:infai:ses:characteristic:aeb260f8-5fe5-4989-9e66-3c0a4ff273c4", zeroReadingBufferSize, ZeroReadingHandler{})

	/* Get Volume, Gas, Liter */
	Registry.Register("zero_reading_anom_consumption_gas_liter", "Meter reading is zero", "urn:infai:ses:measuring-function:f5344662-63d2-40b7-9b9e-0b28a2d34252", "urn:infai:ses:aspect:7ea324c1-48e4-419a-a499-325d79dac09f", "urn:infai:ses:characteristic:aeb260f8-5fe5-4989-9e66-3c0a4ff273c4", zeroReadingBufferSize, ZeroReadingHandler{})
}

// zeroReadingBufferSize is 100 readings, enough that a single dropped or garbled value cannot
// raise the finding on its own. The length is not a waiting period: a meter that reads zero reads
// zero no matter how long one watches.
const zeroReadingBufferSize = 100

const zeroReadingDescription = "Meter reading is zero, the meter has never counted."

type ZeroReadingHandler struct{}

// Handle reports a buffer of at least two readings that are all exactly zero. A cumulative meter
// that has ever counted carries a value above zero, so a constant zero means the reading path has
// never delivered a count, whether or not anything is being consumed right now.
//
// There is deliberately no detector for a counter that is merely frozen at some value. On a
// cumulative meter a defect and an idle period look exactly alike, and an idle period is the
// normal state for heat over the summer and for gas and water at night. Telling them apart needs
// context this framework cannot offer, because a handler sees one device and one service and
// knows neither the season nor the other meters at the site. That decision belongs to a consumer
// that can compare a meter against its siblings.
func (this ZeroReadingHandler) Handle(context Context, values []interface{}) (anomaly bool, description string, err error) {
	if len(values) < 2 {
		return false, "", nil
	}
	for _, value := range values {
		// Cast turns a missing reading into 0, which would pass as a zero meter.
		if value == nil {
			return false, "", nil
		}
	}
	castValues, err := CastList[float64](values)
	if err != nil {
		return false, "", err
	}
	for _, value := range castValues {
		if value != 0 {
			return false, "", nil
		}
	}
	slog.Info("Meter reading is zero.", "count", len(castValues))
	return true, zeroReadingDescription, nil
}
