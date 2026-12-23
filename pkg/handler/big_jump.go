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
	"math"
	"slices"
	"time"
)

func init() {
	/* Get Energy, kWh. Electricity and heat meters carry Consumption on the counter variable,
	   not Total, so one aspect alone selects none of them. The name is the key of the stored
	   buffers and anomalies and must not change. */
	Registry.RegisterWithAnyAspect("big_jump_anom_electricity_consumption_total_kwh", "Meter reading jumped unusually far", "urn:infai:ses:measuring-function:474471c3-e401-4b54-8963-53739a3b1de4", []string{
		"urn:infai:ses:aspect:fdc999eb-d366-44e8-9d24-bfd48d5fece1", // Total
		"urn:infai:ses:aspect:74a7b913-73ac-42b7-9b35-573f2c1e97cf", // Consumption
		"urn:infai:ses:aspect:412a48ad-3a80-46f7-8b99-408c4b9c3528", // Electricity
		"urn:infai:ses:aspect:1d69d3b6-d16f-430c-bf58-f23b26cd84c4", // Heating
	}, "urn:infai:ses:characteristic:3febed55-ba9b-43dc-8709-9c73bae3716e", 2, BigJumpHandler{})

	/* Get Energy, kWh, Generation: the feed-in register (OBIS 2.8.0). Bidirectional meters carry
	   Electricity on both counters, Generation tells the feed-in one apart. Inverters also carry
	   Generation on a daily counter that resets at midnight: Total is preferred and Today never read. */
	Registry.RegisterWithPreferredAspects("big_jump_anom_electricity_generation_kwh", "Meter reading jumped unusually far", "urn:infai:ses:measuring-function:474471c3-e401-4b54-8963-53739a3b1de4", []string{
		"urn:infai:ses:aspect:fa09fdeb-3dbe-42ca-9404-1ee9380bce2f", // Generation
	}, []string{
		"urn:infai:ses:aspect:fdc999eb-d366-44e8-9d24-bfd48d5fece1", // Total
	}, []string{
		"urn:infai:ses:aspect:82b9e844-1fa6-4fb5-8213-ec7333a9a8ba", // Today
	}, "urn:infai:ses:characteristic:3febed55-ba9b-43dc-8709-9c73bae3716e", 2, BigJumpHandler{})

	/* Get Volume, Water, Liter */
	Registry.Register("big_jump_anom_volume_water_liter", "Meter reading jumped unusually far", "urn:infai:ses:measuring-function:f5344662-63d2-40b7-9b9e-0b28a2d34252", "urn:infai:ses:aspect:b8b3b549-3b01-4604-a727-20aa528c21c9", "urn:infai:ses:characteristic:aeb260f8-5fe5-4989-9e66-3c0a4ff273c4", 2, BigJumpHandler{})

	/* Get Volume, Gas, Liter */
	Registry.Register("big_jump_anom_consumption_gas_liter", "Meter reading jumped unusually far", "urn:infai:ses:measuring-function:f5344662-63d2-40b7-9b9e-0b28a2d34252", "urn:infai:ses:aspect:7ea324c1-48e4-419a-a499-325d79dac09f", "urn:infai:ses:characteristic:aeb260f8-5fe5-4989-9e66-3c0a4ff273c4", 2, BigJumpHandler{})
}

// BigJumpHandler reports a meter reading that rose by more than the meter can plausibly count
// in the time it had. docs/big-jump-and-jump-back.md derives the test and lists the alternatives
// that were rejected. A reading is reported if
//
//	increment > powerLimit * elapsed + bigJumpAllowanceSteps * resolution
//
// elapsed is the time since the previous reading. Some readers repeat a value until the meter
// answers again, and the increase then covers the whole pause: after a repeated value powerLimit
// may count since the last change, up to bigJumpMaxWindow, but allows no more than
// bigJumpPowerFactor times the bigJumpQuantile quantile of the largest increase per hour after a
// repeated value.
// resolution is the smallest increase seen so far, the step the meter rounds to; the allowance
// covers the rounding of both readings. powerLimit is bigJumpPowerFactor times the
// bigJumpQuantile quantile of the mean power ("power" stands for counting speed, of any unit)
// of the windows closed within the last bigJumpHorizon. Nothing is reported during the first
// bigJumpMinLearning after learning started.
// A window starts at a reading and closes with the first reading at least bigJumpWindowSteps
// steps or bigJumpMaxWindow later, so rounding changes its mean power by about
// 1/bigJumpWindowSteps at most. Every window is learned, jumps included: the quantile keeps a
// rare jump from raising the limit, while a lasting change of the load is learned.
// A falling reading (a reset, or readings processed out of order) is neither tested nor learned
// and starts a new window.
//
// Times are those at which the platform received the readings. When readings arrive bundled,
// elapsed is shorter than the time the meter counted, which this test cannot see.
type BigJumpHandler struct{}

const (
	bigJumpWindowSteps    = 10
	bigJumpMaxWindow      = 30 * time.Minute
	bigJumpHorizon        = 7 * 24 * time.Hour
	bigJumpQuantile       = 0.99
	bigJumpPowerFactor    = 1.5
	bigJumpAllowanceSteps = 2
	// bigJumpMinWindows and bigJumpMinLearning are the learning phase: readings are tested once
	// this many windows within the horizon are known and learning has lasted this long
	bigJumpMinWindows = 100
	// a week, so that working days and weekend are both learned. A meter that closes a window
	// every minute would otherwise count as learned after two hours of one load.
	bigJumpMinLearning = 7 * 24 * time.Hour
	// bigJumpMinSteps is how many hours with an increase after a repeated value must be known
	// before they bound the next one, so that a few small ones do not make an ordinary one a big jump
	bigJumpMinSteps = 20
	// bigJumpMaxWindows bounds the stored windows of a meter whose windows close every few seconds
	bigJumpMaxWindows = 5000
	// bigJumpTolerance is the relative difference below which two readings count as equal,
	// so float noise neither counts as an increase nor shrinks the resolution
	bigJumpTolerance = 1e-9
)

// bigJumpState is read and written for every reading. Times are unix seconds.
type bigJumpState struct {
	PrevTime    float64 `json:"prev_time"`
	PrevValue   float64 `json:"prev_value"`
	WindowTime  float64 `json:"window_time"`
	WindowValue float64 `json:"window_value"`
	Resolution  float64 `json:"resolution"`  // 0 until the first increase
	PowerLimit  float64 `json:"power_limit"` // per second, as of the last closed window
	Windows     int     `json:"windows"`     // windows within the horizon, as of the last closed window
	// ChangeTime is when the value last changed. 0 in a state written before this field existed.
	ChangeTime float64 `json:"change_time"`
	StepLimit  float64 `json:"step_limit"` // for an increase after a repeated value, as of the last learned one
	Steps      int     `json:"steps"`      // hours StepLimit rests on
	// StepHour and StepMax are the newest hour stored and its increase, so the stored hours are
	// read only when they change
	StepHour int64   `json:"step_hour"`
	StepMax  float64 `json:"step_max"`
	// Since is when learning started: the end of the first window, or of the first one after
	// all others left the horizon. 0 in a state written before this field existed.
	Since float64 `json:"since"`
}

// bigJumpWindow is stored for every closed window
type bigJumpWindow struct {
	End   float64 `json:"end"`   // unix seconds
	Power float64 `json:"power"` // mean increase per second
}

// bigJumpStep is stored for every hour with an increase after a repeated value
type bigJumpStep struct {
	Hour     int64   `json:"hour"`     // unix hours
	Increase float64 `json:"increase"` // the largest of the hour
}

func (this BigJumpHandler) Handle(context Context, values []interface{}) (anomaly bool, description string, err error) {
	castValues, err := CastList[float64](values)
	if err != nil {
		return false, "", err
	}
	slog.Debug("BigJumpHandler.Handle", "castValues", castValues)
	// the previous value is taken from the state, where it is stored together with its time
	value := castValues[len(castValues)-1]
	now := float64(context.Time.UnixMilli()) / 1000

	stateKey := context.PrepareKey(context.HandlerName, "state")
	state := bigJumpState{}
	exists, err := context.Store.Get(stateKey, &state)
	if err != nil {
		return false, "", err
	}
	if !exists {
		state = bigJumpState{PrevTime: now, PrevValue: value, WindowTime: now, WindowValue: value, ChangeTime: now}
		return false, "", context.Store.Set(stateKey, state)
	}

	tolerance := bigJumpTolerance * math.Max(1, math.Abs(value))
	increment := value - state.PrevValue
	if math.Abs(increment) <= tolerance {
		increment = 0
	}
	// readings processed out of order can go back in time
	elapsed := math.Max(now-state.PrevTime, 0)
	if increment > 0 && (state.Resolution == 0 || increment < state.Resolution) {
		state.Resolution = increment
	}

	repeated := state.ChangeTime > 0 && state.PrevTime > state.ChangeTime
	limit := 0.0
	if state.Windows >= bigJumpMinWindows && state.Since > 0 && now-state.Since >= bigJumpMinLearning.Seconds() {
		limit = state.PowerLimit * elapsed
		if repeated {
			sinceChange := state.PowerLimit * math.Min(now-state.ChangeTime, bigJumpMaxWindow.Seconds())
			if state.Steps >= bigJumpMinSteps {
				sinceChange = math.Min(sinceChange, state.StepLimit)
			}
			limit = math.Max(limit, sinceChange)
		}
		limit += bigJumpAllowanceSteps * state.Resolution
		anomaly = increment > limit+tolerance
	}
	usedPowerLimit, usedWindows := state.PowerLimit, state.Windows

	switch {
	case increment < 0:
		state.WindowTime, state.WindowValue = now, value
	case windowCloses(state, now, value, tolerance):
		var oldest float64
		state.PowerLimit, state.Windows, oldest, err = learnWindow(context, now, (value-state.WindowValue)/(now-state.WindowTime))
		if err != nil {
			return false, "", err
		}
		// a state without Since takes the oldest window still stored
		if state.Since == 0 || state.Windows == 1 {
			state.Since = oldest
		}
		state.WindowTime, state.WindowValue = now, value
	}
	if hour := int64(now / 3600); repeated && increment > 0 && (hour != state.StepHour || increment > state.StepMax) {
		state.StepLimit, state.Steps, err = learnStep(context, hour, increment)
		if err != nil {
			return false, "", err
		}
		state.StepHour, state.StepMax = hour, increment
	}
	if increment != 0 || state.ChangeTime == 0 {
		state.ChangeTime = now
	}
	state.PrevTime, state.PrevValue = now, value
	err = context.Store.Set(stateKey, state)
	if err != nil {
		return false, "", err
	}

	if anomaly {
		slog.Info("Meter reading had big jump.", "castValues", castValues, "increment", increment, "elapsedSeconds", elapsed, "limit", limit, "powerLimitPerHour", usedPowerLimit*3600, "resolution", state.Resolution, "windows", usedWindows)
		return true, "Meter reading had big jump.", nil
	}
	return false, "", nil
}

func windowCloses(state bigJumpState, now float64, value float64, tolerance float64) bool {
	duration := now - state.WindowTime
	if duration <= 0 {
		return false
	}
	enoughSteps := state.Resolution > 0 && value-state.WindowValue >= bigJumpWindowSteps*state.Resolution-tolerance
	return enoughSteps || duration >= bigJumpMaxWindow.Seconds()
}

// learnWindow stores the mean power of a closed window, forgets the windows outside the horizon,
// and returns the power limit, the number of windows it rests on and the end of the oldest of them
func learnWindow(context Context, end float64, power float64) (powerLimit float64, windows int, oldest float64, err error) {
	key := context.PrepareKey(context.HandlerName, "windows")
	known := []bigJumpWindow{}
	_, err = context.Store.Get(key, &known)
	if err != nil {
		return 0, 0, 0, err
	}
	known = append(known, bigJumpWindow{End: end, Power: power})
	horizonStart := end - bigJumpHorizon.Seconds()
	known = slices.DeleteFunc(known, func(window bigJumpWindow) bool {
		return window.End < horizonStart
	})
	if len(known) > bigJumpMaxWindows {
		known = known[len(known)-bigJumpMaxWindows:]
	}
	err = context.Store.Set(key, known)
	if err != nil {
		return 0, 0, 0, err
	}
	powers := make([]float64, len(known))
	for i, window := range known {
		powers[i] = window.Power
	}
	return upperLimit(powers), len(known), known[0].End, nil
}

// learnStep stores the largest increase after a repeated value of an hour, forgets the hours
// outside the horizon, and returns the limit for the next one and the number of hours it rests on
func learnStep(context Context, hour int64, increase float64) (stepLimit float64, steps int, err error) {
	key := context.PrepareKey(context.HandlerName, "steps")
	known := []bigJumpStep{}
	_, err = context.Store.Get(key, &known)
	if err != nil {
		return 0, 0, err
	}
	horizonStart := hour - int64(bigJumpHorizon.Hours())
	known = slices.DeleteFunc(known, func(step bigJumpStep) bool {
		if step.Hour == hour {
			increase = math.Max(increase, step.Increase)
		}
		return step.Hour == hour || step.Hour < horizonStart
	})
	known = append(known, bigJumpStep{Hour: hour, Increase: increase})
	err = context.Store.Set(key, known)
	if err != nil {
		return 0, 0, err
	}
	increases := make([]float64, len(known))
	for i, step := range known {
		increases[i] = step.Increase
	}
	return upperLimit(increases), len(known), nil
}

// upperLimit is bigJumpPowerFactor times the bigJumpQuantile quantile of values, which it sorts
func upperLimit(values []float64) float64 {
	slices.Sort(values)
	return bigJumpPowerFactor * values[min(len(values)-1, int(bigJumpQuantile*float64(len(values))))]
}

// ExplainedByMeterSwap is true: a new meter that counts from a higher level, or a changed
// transformer factor, looks like this finding.
func (this BigJumpHandler) ExplainedByMeterSwap() bool {
	return true
}
