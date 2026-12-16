/*
 * Copyright 2026 InfAI (CC SES)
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

package controller

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/configuration"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/handler"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/model"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/tests/docker"
	"github.com/testcontainers/testcontainers-go"
	"github.com/valkey-io/valkey-go"
)

func TestNewerValuesOnlyHandlers(t *testing.T) {
	got := map[string]bool{}
	want := map[string]bool{}
	for _, entry := range handler.Registry.List() {
		newerOnly, ok := entry.Handler.(handler.NewerValuesOnly)
		got[entry.Name] = ok && newerOnly.TakesNewerValuesOnly()
		want[entry.Name] = strings.HasPrefix(entry.Name, "jump_back_") || strings.HasPrefix(entry.Name, "stuck_") || strings.HasPrefix(entry.Name, "over_capacity_")
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("expected %v, got %v", want, got)
	}
}

// TestNewerValuesOnly runs against a real valkey, because the receive time is stored next to the
// buffer.
func TestNewerValuesOnly(t *testing.T) {
	testcontainers.SkipIfProviderIsNotHealthy(t)
	wg := &sync.WaitGroup{}
	defer wg.Wait()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	port, _, err := docker.ValKey(ctx, wg)
	if err != nil {
		t.Fatal(err)
	}
	client, err := valkey.NewClient(valkey.ClientOption{InitAddress: []string{"localhost:" + port}})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	entry := func(name string) handler.Entry {
		for _, e := range handler.Registry.List() {
			if e.Name == name {
				return e
			}
		}
		t.Fatalf("%v is not registered", name)
		return handler.Entry{}
	}
	const jumpBack = "jump_back_anom_electricity_consumption_total_kwh"
	base := time.Date(2026, 12, 8, 15, 48, 0, 0, time.UTC)
	clock := base.Add(time.Hour)
	newInfo := func(name string) *HandlerInfo {
		return &HandlerInfo{config: configuration.Config{}, handler: entry(name), valKeyClient: client, now: func() time.Time { return clock }}
	}
	at := func(seconds float64) time.Time {
		return base.Add(time.Duration(seconds * float64(time.Second)))
	}
	type step struct {
		value   float64
		at      time.Time
		anomaly bool
	}
	run := func(t *testing.T, info *HandlerInfo, deviceId string, steps []step) {
		t.Helper()
		for i, s := range steps {
			anomaly, _, err := info.detect(deviceId, "s", s.value, s.at)
			if err != nil {
				t.Fatalf("step %v: %v", i, err)
			}
			if anomaly != s.anomaly {
				t.Errorf("step %v (%v at %v): expected anomaly=%v", i, s.value, s.at.Format("15:04:05.000"), s.anomaly)
			}
		}
	}
	buffer := func(t *testing.T, info *HandlerInfo, deviceId string) []string {
		t.Helper()
		values, err := client.Do(ctx, client.B().Lrange().Key(valuesKey(info.handler.Name, deviceId, "s")).Start(0).Stop(int64(info.handler.BufferSize-1)).Build()).AsStrSlice()
		if err != nil {
			t.Fatal(err)
		}
		return values
	}
	newest := func(t *testing.T, info *HandlerInfo, deviceId string) (string, bool) {
		t.Helper()
		value, err := client.Do(ctx, client.B().Get().Key(newestTimeKey(valuesKey(info.handler.Name, deviceId, "s"))).Build()).ToString()
		if valkey.IsValkeyNil(err) {
			return "", false
		}
		if err != nil {
			t.Fatal(err)
		}
		return value, true
	}
	nanos := func(t time.Time) string {
		return strconv.FormatInt(t.UnixNano(), 10)
	}

	t.Run("a backlog flushed in descending order is no jump back", func(t *testing.T) {
		info := newInfo(jumpBack)
		run(t, info, "backlog", []step{
			{value: 102565.1, at: at(20)},
			{value: 102565.2, at: at(30)},
			{value: 102565.8, at: at(41.495)},
			{value: 102565.7, at: at(41.495)},
			{value: 102565.6, at: at(41.495)},
			{value: 102565.5, at: at(41.495)},
			{value: 102565.4, at: at(41.495)},
			{value: 102565.9, at: at(41.501)},
		})
		if got := buffer(t, info, "backlog"); !reflect.DeepEqual(got, []string{"102565.9", "102565.8", "102565.2"}) {
			t.Errorf("unexpected buffer, newest first: %v", got)
		}
	})

	t.Run("a reset with increasing times is reported", func(t *testing.T) {
		run(t, newInfo(jumpBack), "reset", []step{
			{value: 33.497, at: at(1)},
			{value: 33.498, at: at(2)},
			{value: 0, at: at(3)},
			{value: 0.001, at: at(4), anomaly: true},
		})
	})

	t.Run("a value at the time of the newest one or before is skipped", func(t *testing.T) {
		info := newInfo(jumpBack)
		run(t, info, "equal", []step{
			{value: 10, at: at(1)},
			{value: 11, at: at(2)},
			{value: 5, at: at(3)},
			{value: 4, at: at(3)},
			{value: 3, at: at(2)},
		})
		if got := buffer(t, info, "equal"); !reflect.DeepEqual(got, []string{"5", "11", "10"}) {
			t.Errorf("unexpected buffer, newest first: %v", got)
		}
		// the drop is confirmed by the next newer value
		run(t, info, "equal", []step{{value: 4.5, at: at(4), anomaly: true}})
	})

	t.Run("a buffer without a stored time takes the next value", func(t *testing.T) {
		info := newInfo(jumpBack)
		key := valuesKey(info.handler.Name, "old", "s")
		// written by the version before times were recorded
		for _, value := range []string{"100", "3"} {
			if err := client.Do(ctx, client.B().Lpush().Key(key).Element(value).Build()).Error(); err != nil {
				t.Fatal(err)
			}
		}
		run(t, info, "old", []step{{value: 4, at: at(10), anomaly: true}})
		if got, ok := newest(t, info, "old"); !ok || got != nanos(at(10)) {
			t.Errorf("expected the time of the value, got %q %v", got, ok)
		}
		run(t, info, "old", []step{{value: 2, at: at(9)}})
		if got := buffer(t, info, "old"); !reflect.DeepEqual(got, []string{"4", "3", "100"}) {
			t.Errorf("unexpected buffer, newest first: %v", got)
		}
	})

	t.Run("an unreadable stored time is unknown", func(t *testing.T) {
		info := newInfo(jumpBack)
		if err := client.Do(ctx, client.B().Set().Key(newestTimeKey(valuesKey(info.handler.Name, "garbled", "s"))).Value("not a time").Build()).Error(); err != nil {
			t.Fatal(err)
		}
		run(t, info, "garbled", []step{{value: 1, at: at(1)}})
		if got, ok := newest(t, info, "garbled"); !ok || got != nanos(at(1)) {
			t.Errorf("expected the time of the value, got %q %v", got, ok)
		}
	})

	t.Run("the time of the kept value survives a meter swap reset", func(t *testing.T) {
		info := newInfo(jumpBack)
		run(t, info, "swap", []step{
			{value: 100, at: at(1)},
			{value: 3, at: at(2)},
			{value: 4, at: at(3), anomaly: true},
		})
		if err := info.resetValues("swap", "s"); err != nil {
			t.Fatal(err)
		}
		if got, ok := newest(t, info, "swap"); !ok || got != nanos(at(3)) {
			t.Errorf("expected the time of the kept value, got %q %v", got, ok)
		}
		run(t, info, "swap", []step{
			{value: 2, at: at(3)},
			{value: 5, at: at(4)},
		})
		if got := buffer(t, info, "swap"); !reflect.DeepEqual(got, []string{"5", "4"}) {
			t.Errorf("unexpected buffer, newest first: %v", got)
		}
	})

	t.Run("a time after now is taken as now", func(t *testing.T) {
		info := newInfo(jumpBack)
		start := clock
		info.now = func() time.Time { return start }
		run(t, info, "ahead", []step{{value: 10, at: start.Add(time.Hour)}})
		if got, ok := newest(t, info, "ahead"); !ok || got != nanos(start) {
			t.Errorf("expected now, got %q %v", got, ok)
		}
		info.now = func() time.Time { return start.Add(10 * time.Second) }
		run(t, info, "ahead", []step{{value: 11, at: start.Add(5 * time.Second)}})
		if got := buffer(t, info, "ahead"); !reflect.DeepEqual(got, []string{"11", "10"}) {
			t.Errorf("unexpected buffer, newest first: %v", got)
		}
	})

	t.Run("a value without a usable time is neither checked nor recorded", func(t *testing.T) {
		info := newInfo(jumpBack)
		run(t, info, "notime", []step{
			{value: 1, at: time.Time{}},
			{value: 2, at: time.Unix(0, 0)},
		})
		if got := buffer(t, info, "notime"); !reflect.DeepEqual(got, []string{"2", "1"}) {
			t.Errorf("unexpected buffer, newest first: %v", got)
		}
		if got, ok := newest(t, info, "notime"); ok {
			t.Errorf("expected no stored time, got %q", got)
		}
	})

	t.Run("other handlers take every value", func(t *testing.T) {
		info := newInfo("zero_reading_anom_electricity_consumption_total_kwh")
		run(t, info, "other", []step{
			{value: 7, at: at(2)},
			{value: 6, at: at(2)},
			{value: 5, at: at(1)},
		})
		if got := buffer(t, info, "other"); !reflect.DeepEqual(got, []string{"5", "6", "7"}) {
			t.Errorf("unexpected buffer, newest first: %v", got)
		}
		if got, ok := newest(t, info, "other"); ok {
			t.Errorf("expected no stored time, got %q", got)
		}
	})

	t.Run("a failing read of the time is retried", func(t *testing.T) {
		info := newInfo(jumpBack)
		if err := client.Do(ctx, client.B().Lpush().Key(newestTimeKey(valuesKey(info.handler.Name, "wrongtype", "s"))).Element("x").Build()).Error(); err != nil {
			t.Fatal(err)
		}
		_, _, err := info.detect("wrongtype", "s", 1.0, at(1))
		if !errors.Is(err, model.ErrWithRetry) {
			t.Errorf("expected a retry, got %v", err)
		}
		if got := buffer(t, info, "wrongtype"); len(got) != 0 {
			t.Errorf("expected no stored value, got %v", got)
		}
	})
}
