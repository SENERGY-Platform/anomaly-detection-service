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
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/configuration"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/handler"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/tests/docker"
	"github.com/SENERGY-Platform/models/go/models"
	"github.com/testcontainers/testcontainers-go"
	"github.com/valkey-io/valkey-go"
)

var swapAt = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

func link(deviceId string, from time.Time, until *time.Time) models.ThingDeviceLink {
	return models.ThingDeviceLink{Id: deviceId + from.String(), DeviceId: deviceId, From: from, Until: until}
}

func timePtr(t time.Time) *time.Time {
	return &t
}

func withReadings(link models.ThingDeviceLink, serviceIds ...string) models.ThingDeviceLink {
	for _, serviceId := range serviceIds {
		link.Readings = append(link.Readings, models.ThingDeviceLinkReading{ServiceId: serviceId, Column: "value"})
	}
	return link
}

func meterThing(links ...models.ThingDeviceLink) models.Thing {
	return models.Thing{Id: "thing", Kind: models.ThingKindMeter, DeviceLinks: links}
}

func TestMeterSwapsOf(t *testing.T) {
	before := swapAt.Add(-30 * 24 * time.Hour)
	tests := []struct {
		name     string
		things   []models.Thing
		deviceId string
		expected []meterSwap
	}{
		{
			name:     "a swap that keeps the reader",
			things:   []models.Thing{meterThing(link("d", before, timePtr(swapAt)), link("d", swapAt, nil))},
			deviceId: "d",
			expected: []meterSwap{{at: swapAt}},
		},
		{
			name:     "a swap to another device, seen from the new one",
			things:   []models.Thing{meterThing(link("old", before, timePtr(swapAt)), link("d", swapAt, nil))},
			deviceId: "d",
			expected: []meterSwap{{at: swapAt}},
		},
		{
			name:     "a swap to another device, seen from the old one",
			things:   []models.Thing{meterThing(link("d", before, timePtr(swapAt)), link("new", swapAt, nil))},
			deviceId: "d",
			expected: []meterSwap{{at: swapAt}},
		},
		{
			name:     "a swap of another reader of the same meter",
			things:   []models.Thing{meterThing(link("d", before, nil), link("old", before, timePtr(swapAt)), link("new", swapAt, nil))},
			deviceId: "d",
		},
		{
			name:     "the same instant in another zone",
			things:   []models.Thing{meterThing(link("d", before, timePtr(swapAt.In(time.FixedZone("CET", 3600)))), link("d", swapAt, nil))},
			deviceId: "d",
			expected: []meterSwap{{at: swapAt}},
		},
		{
			name: "readings on both links name the services of the swapped meter",
			things: []models.Thing{meterThing(
				withReadings(link("d", before, timePtr(swapAt)), "gas"), withReadings(link("d", swapAt, nil), "gas", "gas2"),
			)},
			deviceId: "d",
			expected: []meterSwap{{at: swapAt, services: map[string]bool{"gas": true, "gas2": true}}},
		},
		{
			name: "readings of the other device are not the device's services",
			things: []models.Thing{meterThing(
				withReadings(link("old", before, timePtr(swapAt)), "old-service"), withReadings(link("d", swapAt, nil), "gas"),
			)},
			deviceId: "d",
			expected: []meterSwap{{at: swapAt, services: map[string]bool{"gas": true}}},
		},
		{
			name: "readings on one link only apply the swap to the whole device",
			things: []models.Thing{meterThing(
				link("d", before, timePtr(swapAt)), withReadings(link("d", swapAt, nil), "gas"),
			)},
			deviceId: "d",
			expected: []meterSwap{{at: swapAt}},
		},
		{
			name:     "a gap between the links is no swap",
			things:   []models.Thing{meterThing(link("d", before, timePtr(swapAt)), link("d", swapAt.Add(time.Millisecond), nil))},
			deviceId: "d",
		},
		{
			name:     "a first link is no swap",
			things:   []models.Thing{meterThing(link("d", swapAt, nil))},
			deviceId: "d",
		},
		{
			name:     "an ended link without successor is no swap",
			things:   []models.Thing{meterThing(link("d", before, timePtr(swapAt)))},
			deviceId: "d",
		},
		{
			name: "links of a consumer are no swap",
			things: []models.Thing{
				{Kind: "", DeviceLinks: []models.ThingDeviceLink{link("d", before, timePtr(swapAt)), link("d", swapAt, nil)}},
				{Kind: models.ThingKindConsumer, DeviceLinks: []models.ThingDeviceLink{link("d", before, timePtr(swapAt)), link("d", swapAt, nil)}},
			},
			deviceId: "d",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			actual := meterSwapsOf(test.things, test.deviceId)
			if len(actual) != len(test.expected) {
				t.Fatalf("expected %v, got %v", test.expected, actual)
			}
			for i := range actual {
				if !actual[i].at.Equal(test.expected[i].at) || !reflect.DeepEqual(actual[i].services, test.expected[i].services) {
					t.Errorf("expected %v, got %v", test.expected, actual)
				}
			}
		})
	}
}

// thingsServer answers /things with pages cut from things, as the device-repository does.
type thingsServer struct {
	mux      sync.Mutex
	things   []models.Thing
	status   int
	ignore   bool // ignore limit and offset
	requests []*http.Request
}

func (this *thingsServer) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	this.mux.Lock()
	defer this.mux.Unlock()
	this.requests = append(this.requests, request)
	if this.status != 0 {
		// a valid body, so only the status tells the failure apart
		writer.WriteHeader(this.status)
		_, _ = writer.Write([]byte("[]"))
		return
	}
	page := this.things
	if !this.ignore {
		limit, _ := strconv.Atoi(request.URL.Query().Get("limit"))
		offset, _ := strconv.Atoi(request.URL.Query().Get("offset"))
		page = page[min(offset, len(page)):min(offset+limit, len(page))]
	}
	_ = json.NewEncoder(writer).Encode(page)
}

func (this *thingsServer) count() int {
	this.mux.Lock()
	defer this.mux.Unlock()
	return len(this.requests)
}

func newTestMeterSwaps(t *testing.T, server *thingsServer, clock *testClock) *meterSwaps {
	httpServer := httptest.NewServer(server)
	t.Cleanup(httpServer.Close)
	swaps := newMeterSwaps(httpServer.URL, "Bearer test-token")
	swaps.now = clock.Now
	return swaps
}

func TestMeterSwapWithin(t *testing.T) {
	ctx := context.Background()
	swapped := []models.Thing{meterThing(link("d", swapAt.Add(-time.Hour), timePtr(swapAt)), link("d", swapAt, nil))}

	t.Run("the window includes both ends", func(t *testing.T) {
		swaps := newTestMeterSwaps(t, &thingsServer{things: swapped}, &testClock{now: swapAt})
		for _, window := range [][2]time.Time{
			{swapAt, swapAt},
			{swapAt.Add(-2 * time.Hour), swapAt},
			{swapAt, swapAt.Add(2 * time.Hour)},
		} {
			at, found, err := swaps.swapWithin(ctx, "d", "s", window[0], window[1])
			if err != nil || !found || !at.Equal(swapAt) {
				t.Errorf("%v: expected the swap, got %v %v %v", window, at, found, err)
			}
		}
		for _, window := range [][2]time.Time{
			{swapAt.Add(time.Millisecond), swapAt.Add(2 * time.Hour)},
			{swapAt.Add(-2 * time.Hour), swapAt.Add(-time.Millisecond)},
		} {
			_, found, err := swaps.swapWithin(ctx, "d", "s", window[0], window[1])
			if err != nil || found {
				t.Errorf("%v: expected no swap, got %v %v", window, found, err)
			}
		}
	})

	t.Run("the request names the device and carries the token", func(t *testing.T) {
		server := &thingsServer{things: swapped}
		swaps := newTestMeterSwaps(t, server, &testClock{now: swapAt})
		if _, _, err := swaps.swapWithin(ctx, "urn:infai:ses:device:a&b", "s", swapAt, swapAt); err != nil {
			t.Fatal(err)
		}
		request := server.requests[0]
		if request.URL.Path != "/things" || request.URL.Query().Get("device_ids") != "urn:infai:ses:device:a&b" || request.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("unexpected request %v %v", request.URL, request.Header.Get("Authorization") != "")
		}
	})

	t.Run("the latest swap in the window is named", func(t *testing.T) {
		earlier := swapAt.Add(-time.Hour)
		server := &thingsServer{things: []models.Thing{meterThing(
			link("d", swapAt.Add(-2*time.Hour), timePtr(earlier)), link("d", earlier, timePtr(swapAt)), link("d", swapAt, nil),
		)}}
		swaps := newTestMeterSwaps(t, server, &testClock{now: swapAt})
		at, found, err := swaps.swapWithin(ctx, "d", "s", swapAt.Add(-2*time.Hour), swapAt)
		if err != nil || !found || !at.Equal(swapAt) {
			t.Errorf("expected %v, got %v %v %v", swapAt, at, found, err)
		}
	})

	t.Run("answers are cached per device for the ttl", func(t *testing.T) {
		server := &thingsServer{things: swapped}
		clock := &testClock{now: swapAt}
		swaps := newTestMeterSwaps(t, server, clock)
		lookup := func(deviceId string) {
			if _, _, err := swaps.swapWithin(ctx, deviceId, "s", swapAt, swapAt); err != nil {
				t.Fatal(err)
			}
		}
		lookup("d")
		clock.Advance(meterSwapCacheTtl - time.Second)
		lookup("d")
		if server.count() != 1 {
			t.Errorf("expected 1 request, got %v", server.count())
		}
		lookup("other")
		if server.count() != 2 {
			t.Errorf("expected a request for another device, got %v", server.count())
		}
		clock.Advance(time.Second)
		lookup("d")
		if server.count() != 3 {
			t.Errorf("expected a request after the ttl, got %v", server.count())
		}
	})

	t.Run("a failed lookup is an error and is cached for a shorter time", func(t *testing.T) {
		server := &thingsServer{things: swapped, status: http.StatusForbidden}
		clock := &testClock{now: swapAt}
		swaps := newTestMeterSwaps(t, server, clock)
		if _, found, err := swaps.swapWithin(ctx, "d", "s", swapAt, swapAt); err == nil || found {
			t.Errorf("expected an error, got %v %v", found, err)
		}
		server.mux.Lock()
		server.status = 0
		server.mux.Unlock()
		clock.Advance(meterSwapFailureTtl - time.Second)
		if _, found, err := swaps.swapWithin(ctx, "d", "s", swapAt, swapAt); err == nil || found {
			t.Errorf("expected the cached error, got %v %v", found, err)
		}
		if server.count() != 1 {
			t.Errorf("expected 1 request, got %v", server.count())
		}
		clock.Advance(time.Second)
		if _, found, err := swaps.swapWithin(ctx, "d", "s", swapAt, swapAt); err != nil || !found {
			t.Errorf("expected the swap, got %v %v", found, err)
		}
	})

	t.Run("a swap with readings applies to the named services only", func(t *testing.T) {
		server := &thingsServer{things: []models.Thing{meterThing(
			withReadings(link("d", swapAt.Add(-time.Hour), timePtr(swapAt)), "gas"), withReadings(link("d", swapAt, nil), "gas"),
		)}}
		swaps := newTestMeterSwaps(t, server, &testClock{now: swapAt})
		if _, found, err := swaps.swapWithin(ctx, "d", "gas", swapAt, swapAt); err != nil || !found {
			t.Errorf("expected the swap for gas, got %v %v", found, err)
		}
		if _, found, err := swaps.swapWithin(ctx, "d", "water", swapAt, swapAt); err != nil || found {
			t.Errorf("expected no swap for water, got %v %v", found, err)
		}
	})

	filler := func(n int) (things []models.Thing) {
		for i := 0; i < n; i++ {
			things = append(things, models.Thing{Id: strconv.Itoa(i), Kind: models.ThingKindMeter, DeviceLinks: []models.ThingDeviceLink{link("d", swapAt.Add(-time.Hour), timePtr(swapAt))}})
		}
		return things
	}

	t.Run("all pages are read", func(t *testing.T) {
		server := &thingsServer{things: append(filler(meterSwapPageSize), swapped...)}
		swaps := newTestMeterSwaps(t, server, &testClock{now: swapAt})
		if _, found, err := swaps.swapWithin(ctx, "d", "s", swapAt, swapAt); err != nil || !found {
			t.Errorf("expected the swap on the second page, got %v %v", found, err)
		}
		if server.count() != 2 {
			t.Errorf("expected 2 requests, got %v", server.count())
		}
	})

	t.Run("a server that ignores the limit is read once", func(t *testing.T) {
		server := &thingsServer{things: append(filler(meterSwapPageSize+1), swapped...), ignore: true}
		swaps := newTestMeterSwaps(t, server, &testClock{now: swapAt})
		if _, found, err := swaps.swapWithin(ctx, "d", "s", swapAt, swapAt); err != nil || !found {
			t.Errorf("expected the swap, got %v %v", found, err)
		}
		if server.count() != 1 {
			t.Errorf("expected 1 request, got %v", server.count())
		}
	})

	t.Run("a server that never ends its pages is an error", func(t *testing.T) {
		server := &thingsServer{things: filler(meterSwapPageSize), ignore: true}
		swaps := newTestMeterSwaps(t, server, &testClock{now: swapAt})
		if _, _, err := swaps.swapWithin(ctx, "d", "s", swapAt, swapAt); err == nil {
			t.Error("expected an error")
		}
		if server.count() != meterSwapMaxPages {
			t.Errorf("expected %v requests, got %v", meterSwapMaxPages, server.count())
		}
	})
}

type stubSwapLookup struct {
	at        time.Time
	found     bool
	err       error
	from      time.Time
	until     time.Time
	serviceId string
	requests  int
}

func (this *stubSwapLookup) swapWithin(_ context.Context, _ string, serviceId string, from time.Time, until time.Time) (time.Time, bool, error) {
	this.serviceId = serviceId
	this.requests++
	this.from, this.until = from, until
	return this.at, this.found, this.err
}

// TestExplainedByMeterSwap runs against a real valkey, because the reset trims the stored list.
func TestExplainedByMeterSwap(t *testing.T) {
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
	valueTime := swapAt.Add(30 * time.Minute)
	window := 2 * time.Hour

	tests := []struct {
		name      string
		handler   string
		lookup    *stubSwapLookup
		explained bool
		kept      int
	}{
		{name: "a swap in the window", handler: "jump_back_anom_electricity_consumption_total_kwh", lookup: &stubSwapLookup{at: swapAt, found: true}, explained: true, kept: 1},
		{name: "big_jump is explained too", handler: "big_jump_anom_electricity_generation_kwh", lookup: &stubSwapLookup{at: swapAt, found: true}, explained: true, kept: 1},
		{name: "no swap", handler: "jump_back_anom_electricity_consumption_total_kwh", lookup: &stubSwapLookup{}, kept: 3},
		{name: "a failed lookup reports", handler: "jump_back_anom_electricity_consumption_total_kwh", lookup: &stubSwapLookup{at: swapAt, found: true, err: errors.New("down")}, kept: 3},
		{name: "zero_reading is never explained", handler: "zero_reading_anom_electricity_consumption_total_kwh", lookup: &stubSwapLookup{at: swapAt, found: true}, kept: 3},
	}
	for i, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			info := &HandlerInfo{config: configuration.Config{}, handler: entry(test.handler), valKeyClient: client, meterSwaps: test.lookup, meterSwapWindow: window}
			deviceId, serviceId := "d"+strconv.Itoa(i), "s"
			for _, value := range []float64{100, 3, 4} {
				if _, err := info.storeAndListValues(info.handler.Name, deviceId, serviceId, 3, value); err != nil {
					t.Fatal(err)
				}
			}
			if explained := info.explainedByMeterSwap(deviceId, serviceId, valueTime); explained != test.explained {
				t.Errorf("expected explained=%v", test.explained)
			}
			values, err := client.Do(ctx, client.B().Lrange().Key(valuesKey(info.handler.Name, deviceId, serviceId)).Start(0).Stop(-1).Build()).AsStrSlice()
			if err != nil {
				t.Fatal(err)
			}
			if len(values) != test.kept || values[0] != "4" {
				t.Errorf("expected %v values with the newest first, got %v", test.kept, values)
			}
			if test.handler == "zero_reading_anom_electricity_consumption_total_kwh" {
				if test.lookup.requests != 0 {
					t.Error("expected no lookup for a detector a swap does not explain")
				}
				return
			}
			if !test.lookup.from.Equal(valueTime.Add(-window)) || !test.lookup.until.Equal(valueTime) || test.lookup.serviceId != serviceId {
				t.Errorf("unexpected lookup %v %v %v", test.lookup.from, test.lookup.until, test.lookup.serviceId)
			}
		})
	}

	t.Run("without a lookup nothing is explained", func(t *testing.T) {
		info := &HandlerInfo{config: configuration.Config{}, handler: entry("jump_back_anom_electricity_consumption_total_kwh"), valKeyClient: client}
		if info.explainedByMeterSwap("d", "s", valueTime) {
			t.Error("expected no explanation")
		}
	})
}

func TestMeterSwapAwareHandlers(t *testing.T) {
	expected := map[string]bool{}
	for _, entry := range handler.Registry.List() {
		aware, ok := entry.Handler.(handler.MeterSwapAware)
		expected[entry.Name] = ok && aware.ExplainedByMeterSwap()
	}
	want := map[string]bool{}
	for name := range expected {
		want[name] = strings.HasPrefix(name, "jump_back_") || strings.HasPrefix(name, "big_jump_")
	}
	if !reflect.DeepEqual(expected, want) {
		t.Errorf("expected %v, got %v", want, expected)
	}
}
