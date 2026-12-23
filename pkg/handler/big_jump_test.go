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
	"encoding/json"
	"math"
	"math/rand"
	"sync"
	"testing"
	"time"
)

// jsonStore keeps values as JSON, like the valkey store of the service, so the tests also cover
// that the handler state survives the round trip.
type jsonStore struct {
	mux    sync.Mutex
	values map[string][]byte
}

func (this *jsonStore) Set(key string, value interface{}) error {
	buff, err := json.Marshal(value)
	if err != nil {
		return err
	}
	this.mux.Lock()
	defer this.mux.Unlock()
	if this.values == nil {
		this.values = map[string][]byte{}
	}
	this.values[key] = buff
	return nil
}

func (this *jsonStore) Get(key string, value interface{}) (exists bool, err error) {
	this.mux.Lock()
	defer this.mux.Unlock()
	buff, ok := this.values[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(buff, value)
}

type reading struct {
	at    time.Time
	value float64
}

var testStart = time.Date(2026, 11, 13, 0, 0, 0, 0, time.UTC)

// quietShare is the share of reports that come only after Tasmota's TelePeriod of 300 s.
// A Tasmota plug that raised false alarms mostly reported every 20 to 60 s. With 1 %, the
// non-zero increments of a steady 40 W plug have a mean of 1.04 Wh and a standard deviation of
// 0.31 Wh, close to the 1.12 Wh and 0.37 Wh measured on that plug.
const quietShare = 0.01

// meterReadings simulates a meter like that plug, starting after from.
// Every one to four hours the load changes to one of powers (in watts). The counter is reported
// in kWh rounded down to 0.001, mostly every 20 to 60 s and otherwise after 300 s.
func meterReadings(seed int64, from reading, duration time.Duration, powers ...float64) (result []reading) {
	rnd := rand.New(rand.NewSource(seed))
	energy := from.value
	at := from.at
	end := from.at.Add(duration)
	segmentEnd := at
	power := 0.0
	for at.Before(end) {
		if !at.Before(segmentEnd) {
			power = powers[rnd.Intn(len(powers))]
			segmentEnd = at.Add(time.Hour + time.Duration(rnd.Int63n(int64(3*time.Hour))))
		}
		gap := 300 * time.Second
		if rnd.Float64() >= quietShare {
			gap = 20*time.Second + time.Duration(rnd.Int63n(int64(40*time.Second)))
		}
		at = at.Add(gap)
		energy += power / 1000 * gap.Hours()
		result = append(result, reading{at: at, value: math.Floor(energy*1000) / 1000})
	}
	return result
}

// after returns the reading that follows r after d with the counter increased by increment.
func after(r reading, d time.Duration, increment float64) reading {
	return reading{at: r.at.Add(d), value: math.Round((r.value+increment)*1000) / 1000}
}

// feed hands the readings to the handler one by one, as the controller does with a buffer of
// two values, and returns the readings reported as a big jump.
func feed(t *testing.T, store Store, previous reading, readings ...reading) (alarms []reading) {
	t.Helper()
	handler := BigJumpHandler{}
	for _, current := range readings {
		context := Context{DeviceId: "test-device", ServiceId: "test-service", Store: store, Time: current.at}
		anomaly, _, err := handler.Handle(context, []interface{}{previous.value, current.value})
		if err != nil {
			t.Fatal(err)
		}
		if anomaly {
			alarms = append(alarms, current)
		}
		previous = current
	}
	return alarms
}

// learnedPlug returns a store that has learned eight days of a simulated plug with the given
// loads (in watts), which is past the learning phase, and the last reading.
func learnedPlug(t *testing.T, powers ...float64) (*jsonStore, reading) {
	t.Helper()
	store := &jsonStore{}
	start := reading{at: testStart, value: 33.0}
	readings := meterReadings(1, start, 8*24*time.Hour, powers...)
	if alarms := feed(t, store, start, readings...); len(alarms) > 0 {
		t.Fatalf("learning the plug raised %v alarms, the first at %v", len(alarms), alarms[0])
	}
	return store, readings[len(readings)-1]
}

func TestBigJumpHandler_PlugWithIrregularReportsRaisesNoAlarmForAWeek(t *testing.T) {
	tests := []struct {
		name   string
		powers []float64
	}{
		{name: "steady 40 W", powers: []float64{40}},
		{name: "steady 95 W", powers: []float64{95}},
		{name: "changing between 40 and 95 W", powers: []float64{40, 40, 95}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			start := reading{at: testStart, value: 33.0}
			readings := meterReadings(2, start, 7*24*time.Hour, test.powers...)
			if alarms := feed(t, &jsonStore{}, start, readings...); len(alarms) > 0 {
				t.Errorf("%v false alarms, the first at %v", len(alarms), alarms[0])
			}
		})
	}
}

func TestBigJumpHandler_PauseAtSteadyLoadIsNoBigJump(t *testing.T) {
	tests := []struct {
		name      string
		power     float64
		pause     time.Duration
		increment float64
	}{
		// the first two were reported as big jumps on plugs at steady load
		{name: "3 Wh in 276 s at 40 W", power: 40, pause: 276 * time.Second, increment: 0.003},
		{name: "4 Wh in 153 s at 95 W", power: 95, pause: 153 * time.Second, increment: 0.004},
		{name: "8 Wh in 300 s at 95 W", power: 95, pause: 300 * time.Second, increment: 0.008},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store, last := learnedPlug(t, test.power)
			if alarms := feed(t, store, last, after(last, test.pause, test.increment)); len(alarms) > 0 {
				t.Errorf("reported as big jump: %v", alarms[0])
			}
		})
	}
}

func TestBigJumpHandler_ReportsBigJump(t *testing.T) {
	tests := []struct {
		name      string
		pause     time.Duration
		increment float64
	}{
		{name: "500 Wh in 30 s", pause: 30 * time.Second, increment: 0.5},
		{name: "50 Wh in 60 s", pause: 60 * time.Second, increment: 0.05},
		{name: "50 Wh in 300 s", pause: 300 * time.Second, increment: 0.05},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store, last := learnedPlug(t, 40, 40, 95)
			if alarms := feed(t, store, last, after(last, test.pause, test.increment)); len(alarms) != 1 {
				t.Errorf("not reported as big jump")
			}
		})
	}
}

func TestBigJumpHandler_NoAlarmDuringLearningPhase(t *testing.T) {
	store := &jsonStore{}
	start := reading{at: testStart, value: 33.0}
	readings := meterReadings(3, start, 5*time.Hour, 40)
	readings = append(readings, after(readings[len(readings)-1], 30*time.Second, 0.5))
	if alarms := feed(t, store, start, readings...); len(alarms) > 0 {
		t.Errorf("reported %v during the learning phase", alarms[0])
	}
}

func TestBigJumpHandler_ResetRaisesNoAlarmAndDetectionContinues(t *testing.T) {
	store, last := learnedPlug(t, 40, 40, 95)
	reset := reading{at: last.at.Add(40 * time.Second), value: 0}
	readings := append([]reading{reset}, meterReadings(4, reset, 24*time.Hour, 40, 40, 95)...)
	if alarms := feed(t, store, last, readings...); len(alarms) > 0 {
		t.Fatalf("reported %v after a reset", alarms[0])
	}
	last = readings[len(readings)-1]
	if alarms := feed(t, store, last, after(last, 60*time.Second, 0.05)); len(alarms) != 1 {
		t.Errorf("50 Wh in 60 s after a reset not reported as big jump")
	}
}

func TestBigJumpHandler_ValuesProcessedOutOfOrderRaiseNoAlarm(t *testing.T) {
	// observed on a plug: 7.445 arrived at .444 and 7.446 at .488, but were processed swapped
	store, last := learnedPlug(t, 40, 40, 95)
	secondArrived := after(last, 40*time.Second, 0.002)
	firstArrived := reading{at: secondArrived.at.Add(-44 * time.Millisecond), value: secondArrived.value - 0.001}
	next := after(secondArrived, 40*time.Second, 0.001)
	if alarms := feed(t, store, last, secondArrived, firstArrived, next); len(alarms) > 0 {
		t.Errorf("reported %v", alarms[0])
	}
}

func TestBigJumpHandler_FloatNoiseDoesNotShrinkTheRoundingAllowance(t *testing.T) {
	store, last := learnedPlug(t, 40, 40, 95)
	noisy := reading{at: last.at.Add(time.Second), value: last.value + 1e-12}
	// two resolution steps arriving at once are covered by the rounding allowance alone
	bundled := reading{at: noisy.at, value: last.value + 0.002}
	if alarms := feed(t, store, last, noisy, bundled); len(alarms) > 0 {
		t.Errorf("reported %v", alarms[0])
	}
}

func TestBigJumpHandler_ForgetsWindowsOlderThanSevenDays(t *testing.T) {
	store := &jsonStore{}
	start := reading{at: testStart, value: 33.0}
	readings := meterReadings(5, start, 24*time.Hour, 2000)
	readings = append(readings, meterReadings(6, readings[len(readings)-1], 8*24*time.Hour, 40, 40, 95)...)
	feed(t, store, start, readings...)
	// plausible at 2000 W, but not at 40 or 95 W
	last := readings[len(readings)-1]
	if alarms := feed(t, store, last, after(last, 60*time.Second, 0.02)); len(alarms) != 1 {
		t.Errorf("20 Wh in 60 s not reported as big jump, the 2000 W day is still learned")
	}
}

// A bidirectional meter is read by the consumption and the feed-in handler, one register each,
// for the same device and service. A feed-in handler added to a meter whose consumption is
// already learned must not see the other register as its previous reading, nor the reverse.
func TestBigJumpHandler_HandlersOfOneServiceKeepTheirOwnState(t *testing.T) {
	store := &jsonStore{}
	handler := BigJumpHandler{}
	consumption, feedIn := 536.35, 715334.1
	at := testStart
	for i := 0; i < 3000; i++ {
		at = at.Add(time.Minute)
		consumption = math.Round((consumption+0.01)*1000) / 1000
		feedIn = math.Round((feedIn+0.05)*1000) / 1000
		registers := []struct {
			handler string
			value   float64
		}{{"consumption", consumption}, {"feed-in", feedIn}}
		if i < 2000 {
			registers = registers[:1]
		}
		for _, register := range registers {
			context := Context{HandlerName: register.handler, DeviceId: "test-device", ServiceId: "test-service", Store: store, Time: at}
			anomaly, _, err := handler.Handle(context, []interface{}{register.value, register.value})
			if err != nil {
				t.Fatal(err)
			}
			if anomaly {
				t.Fatalf("%v reported a big jump at %v", register.handler, at)
			}
		}
	}
}

// minuteReadings simulates a meter read once a minute that counts perHour kWh an hour.
func minuteReadings(from reading, duration time.Duration, perHour float64) (result []reading) {
	energy := from.value
	for at := from.at.Add(time.Minute); !at.After(from.at.Add(duration)); at = at.Add(time.Minute) {
		energy += perHour / 60
		result = append(result, reading{at: at, value: math.Floor(energy*1000) / 1000})
	}
	return result
}

// Observed on a meter read once a minute after its state was lost on a Sunday: a window closed
// every minute, so 100 windows were known within hours, and the start of work on Monday was
// reported as five big jumps.
func TestBigJumpHandler_LoadOfAWorkingDayAfterALearnedWeekendIsNoBigJump(t *testing.T) {
	store := &jsonStore{}
	start := reading{at: testStart, value: 371000}
	weekend := minuteReadings(start, 28*time.Hour, 12)
	monday := minuteReadings(weekend[len(weekend)-1], 8*time.Hour, 150)
	if alarms := feed(t, store, start, append(weekend, monday...)...); len(alarms) > 0 {
		t.Errorf("%v big jumps reported, the first at %v", len(alarms), alarms[0])
	}
}

// A state written before learning had a start takes it from the oldest window still stored,
// so a rollout does not make a learned meter start over.
func TestBigJumpHandler_StateWithoutStartOfLearningKeepsWhatItLearned(t *testing.T) {
	store, last := learnedPlug(t, 40, 40, 95)
	key := Context{DeviceId: "test-device", ServiceId: "test-service"}.PrepareKey("", "state")
	state := map[string]interface{}{}
	if exists, err := store.Get(key, &state); err != nil || !exists {
		t.Fatalf("no state under %v: %v", key, err)
	}
	delete(state, "since")
	if err := store.Set(key, state); err != nil {
		t.Fatal(err)
	}
	readings := meterReadings(7, last, time.Hour, 40)
	if alarms := feed(t, store, last, readings...); len(alarms) > 0 {
		t.Fatalf("reported %v", alarms[0])
	}
	last = readings[len(readings)-1]
	if alarms := feed(t, store, last, after(last, 60*time.Second, 0.05)); len(alarms) != 1 {
		t.Errorf("50 Wh in 60 s not reported as big jump")
	}
}

// repeatedReadings simulates a reader that sends every interval but gets a new value from the
// meter only every refresh, and repeats the last one in between. The meter counts perHour kWh an
// hour in steps of step.
func repeatedReadings(from reading, duration time.Duration, interval time.Duration, refresh time.Duration, step float64, perHour func(at time.Time) float64) (result []reading) {
	energy, value := from.value, from.value
	refreshed := from.at
	for at := from.at.Add(interval); !at.After(from.at.Add(duration)); at = at.Add(interval) {
		energy += perHour(at) * interval.Hours()
		if at.Sub(refreshed) >= refresh {
			value = math.Floor(energy/step) * step
			refreshed = at
		}
		result = append(result, reading{at: at, value: value})
	}
	return result
}

// Observed on an electricity meter and on heat meters: the reader repeats a value until the meter
// answers again, so the consumption of the whole pause arrives in one step.
func TestBigJumpHandler_StepAfterRepeatedReadingsIsNoBigJump(t *testing.T) {
	workingHours := func(low float64, high float64) func(at time.Time) float64 {
		return func(at time.Time) float64 {
			if at.Hour() >= 6 && at.Hour() < 16 {
				return high
			}
			return low
		}
	}
	tests := []struct {
		name     string
		interval time.Duration
		refresh  time.Duration
		step     float64
		perHour  func(at time.Time) float64
	}{
		{name: "sent every minute, read every 5 minutes", interval: time.Minute, refresh: 5 * time.Minute, step: 1.2, perHour: workingHours(60, 200)},
		{name: "sent every 5 minutes, read every 2 hours", interval: 5 * time.Minute, refresh: 2 * time.Hour, step: 1, perHour: workingHours(5, 70)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			start := reading{at: testStart, value: 1200}
			readings := repeatedReadings(start, 10*24*time.Hour, test.interval, test.refresh, test.step, test.perHour)
			if alarms := feed(t, &jsonStore{}, start, readings...); len(alarms) > 0 {
				t.Errorf("%v false alarms, the first at %v", len(alarms), alarms[0])
			}
		})
	}
}

// The time a value has been repeated counts only up to bigJumpMaxWindow, otherwise a meter that
// stood still for a night could jump by a night's worth of its highest power unnoticed.
func TestBigJumpHandler_ReportsBigJumpAfterALongStandstill(t *testing.T) {
	store, last := learnedPlug(t, 40, 40, 95)
	standstill := repeatedReadings(last, 10*time.Hour, time.Minute, 24*time.Hour, 0.001, func(time.Time) float64 { return 0 })
	if alarms := feed(t, store, last, standstill...); len(alarms) > 0 {
		t.Fatalf("reported %v during the standstill", alarms[0])
	}
	last = standstill[len(standstill)-1]
	if alarms := feed(t, store, last, after(last, time.Minute, 0.5)); len(alarms) != 1 {
		t.Errorf("500 Wh after a standstill of 10 hours not reported as big jump")
	}
}

// A state written before the time of the last change was stored must not count the time since 1970
// as a standstill, which would hide a jump right after a rollout.
func TestBigJumpHandler_StateWithoutLastChangeStillReportsABigJump(t *testing.T) {
	store, last := learnedPlug(t, 40, 40, 95)
	key := Context{DeviceId: "test-device", ServiceId: "test-service"}.PrepareKey("", "state")
	state := map[string]interface{}{}
	if exists, err := store.Get(key, &state); err != nil || !exists {
		t.Fatalf("no state under %v: %v", key, err)
	}
	delete(state, "change_time")
	if err := store.Set(key, state); err != nil {
		t.Fatal(err)
	}
	if alarms := feed(t, store, last, after(last, 60*time.Second, 0.05)); len(alarms) != 1 {
		t.Errorf("50 Wh in 60 s not reported as big jump")
	}
}

// The usual increase after a repeated value bounds the next one, so a jump far below the highest
// power times the pause is still seen: here 60 kWh against 1.5 * 200 kWh/h * 30 min.
func TestBigJumpHandler_ReportsStepAboveTheUsualOneAfterRepeatedReadings(t *testing.T) {
	store := &jsonStore{}
	start := reading{at: testStart, value: 1200}
	readings := repeatedReadings(start, 10*24*time.Hour, time.Minute, 5*time.Minute, 1.2, func(at time.Time) float64 {
		if at.Hour() >= 6 && at.Hour() < 16 {
			return 200
		}
		return 0
	})
	if alarms := feed(t, store, start, readings...); len(alarms) > 0 {
		t.Fatalf("%v false alarms, the first at %v", len(alarms), alarms[0])
	}
	last := readings[len(readings)-1]
	if alarms := feed(t, store, last, reading{at: last.at.Add(time.Minute), value: last.value + 60}); len(alarms) != 1 {
		t.Errorf("60 kWh after a standstill not reported as big jump")
	}
}
