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
	/* Get Energy, kWh. Electricity and heat meters carry Consumption on the counter variable,
	   not Total, so one aspect alone selects none of them. The name is the key of the stored
	   buffers and anomalies and must not change. */
	Registry.RegisterWithAnyAspect("jump_back_anom_electricity_consumption_total_kwh", "Meter reading jumped back", "urn:infai:ses:measuring-function:474471c3-e401-4b54-8963-53739a3b1de4", []string{
		"urn:infai:ses:aspect:fdc999eb-d366-44e8-9d24-bfd48d5fece1", // Total
		"urn:infai:ses:aspect:74a7b913-73ac-42b7-9b35-573f2c1e97cf", // Consumption
		"urn:infai:ses:aspect:412a48ad-3a80-46f7-8b99-408c4b9c3528", // Electricity
		"urn:infai:ses:aspect:1d69d3b6-d16f-430c-bf58-f23b26cd84c4", // Heating
	}, "urn:infai:ses:characteristic:3febed55-ba9b-43dc-8709-9c73bae3716e", jumpBackBufferSize, JumpBackHandler{})

	/* Get Energy, kWh, Generation: the feed-in register (OBIS 2.8.0). Bidirectional meters carry
	   Electricity on both counters, Generation tells the feed-in one apart. Inverters also carry
	   Generation on a daily counter that resets at midnight: Total is preferred and Today never read. */
	Registry.RegisterWithPreferredAspects("jump_back_anom_electricity_generation_kwh", "Meter reading jumped back", "urn:infai:ses:measuring-function:474471c3-e401-4b54-8963-53739a3b1de4", []string{
		"urn:infai:ses:aspect:fa09fdeb-3dbe-42ca-9404-1ee9380bce2f", // Generation
	}, []string{
		"urn:infai:ses:aspect:fdc999eb-d366-44e8-9d24-bfd48d5fece1", // Total
	}, []string{
		"urn:infai:ses:aspect:82b9e844-1fa6-4fb5-8213-ec7333a9a8ba", // Today
	}, "urn:infai:ses:characteristic:3febed55-ba9b-43dc-8709-9c73bae3716e", jumpBackBufferSize, JumpBackHandler{})

	/* Get Volume, Water, Liter */
	Registry.Register("jump_back_anom_volume_water_liter", "Meter reading jumped back", "urn:infai:ses:measuring-function:f5344662-63d2-40b7-9b9e-0b28a2d34252", "urn:infai:ses:aspect:b8b3b549-3b01-4604-a727-20aa528c21c9", "urn:infai:ses:characteristic:aeb260f8-5fe5-4989-9e66-3c0a4ff273c4", jumpBackBufferSize, JumpBackHandler{})

	/* Get Volume, Gas, Liter */
	Registry.Register("jump_back_anom_consumption_gas_liter", "Meter reading jumped back", "urn:infai:ses:measuring-function:f5344662-63d2-40b7-9b9e-0b28a2d34252", "urn:infai:ses:aspect:7ea324c1-48e4-419a-a499-325d79dac09f", "urn:infai:ses:characteristic:aeb260f8-5fe5-4989-9e66-3c0a4ff273c4", jumpBackBufferSize, JumpBackHandler{})
}

// jumpBackBufferSize is three because a drop between the two older values is only reported
// once the newest value confirms it. A value processed out of order is followed by one at or
// above the level before the drop again; after a reset, the meter stays below that level.
const jumpBackBufferSize = 3

type JumpBackHandler struct{}

func (this JumpBackHandler) Handle(context Context, values []interface{}) (anomaly bool, description string, err error) {
	castValues, err := CastList[float64](values)
	if err != nil {
		return false, "", err
	}
	slog.Debug("JumpBackHandler.Handle", "castValues", castValues)
	before, dropped, next := castValues[0], castValues[1], castValues[2]
	if dropped < before && next < before {
		slog.Info("Meter reading jumped back.", "castValues", castValues)
		return true, "Meter reading jumped back.", nil
	}
	return false, "", nil
}

// ExplainedByMeterSwap is true: a new meter that counts from a lower level looks like this
// finding.
func (this JumpBackHandler) ExplainedByMeterSwap() bool {
	return true
}

// TakesNewerValuesOnly is true: a backlog flushed in descending order looks like this finding.
func (this JumpBackHandler) TakesNewerValuesOnly() bool {
	return true
}
