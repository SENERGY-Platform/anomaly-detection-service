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
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/tests/docker"
	"github.com/testcontainers/testcontainers-go"
	"github.com/valkey-io/valkey-go"
)

// TestValkeySilenceStore checks the store against a real valkey, because its guarantees (a
// receipt never lowered, one claim per episode) sit in ZADD flags and Lua scripts.
func TestValkeySilenceStore(t *testing.T) {
	// unlike the tests in pkg/tests, this one sits next to unit tests that run without docker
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
	store := &valkeySilenceStore{client: client}

	a := silencePair{DeviceId: "urn:infai:ses:device:a", ServiceId: "urn:infai:ses:service:s"}
	b := silencePair{DeviceId: "urn:infai:ses:device:b", ServiceId: "urn:infai:ses:service:s"}
	// ids with the separator of the other keys must not collide
	c := silencePair{DeviceId: "x_y", ServiceId: "z"}
	d := silencePair{DeviceId: "x", ServiceId: "y_z"}
	t0 := time.Date(2026, 12, 9, 8, 0, 0, 123456789, time.UTC)
	ms := func(t time.Time) time.Time { return time.UnixMilli(t.UnixMilli()).UTC() }

	expectReceipts := func(expected map[silencePair]time.Time) {
		t.Helper()
		actual, err := store.LastReceipts(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(actual, expected) {
			t.Errorf("unexpected receipts\ne=%v\na=%v", expected, actual)
		}
	}

	if err = store.Init(ctx, []silencePair{a, b, c, d}, t0); err != nil {
		t.Fatal(err)
	}
	expectReceipts(map[silencePair]time.Time{a: ms(t0), b: ms(t0), c: ms(t0), d: ms(t0)})

	// Init keeps what is stored, Seen only ever raises
	if err = store.Init(ctx, []silencePair{a}, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err = store.Seen(ctx, b, t0.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err = store.Seen(ctx, c, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	expectReceipts(map[silencePair]time.Time{a: ms(t0), b: ms(t0), c: ms(t0.Add(time.Minute)), d: ms(t0)})

	claim := func(pair silencePair, since time.Time, expected bool) {
		t.Helper()
		claimed, err := store.Claim(ctx, pair, since)
		if err != nil {
			t.Fatal(err)
		}
		if claimed != expected {
			t.Errorf("claim %v %v: expected %v, got %v", pair, since, expected, claimed)
		}
	}
	claim(a, ms(t0), true)
	claim(a, ms(t0), false)
	claim(b, ms(t0), true)
	claim(a, ms(t0.Add(time.Hour)), true)
	// an unclaim of another episode leaves the marker
	if err = store.Unclaim(ctx, a, ms(t0)); err != nil {
		t.Fatal(err)
	}
	claim(a, ms(t0.Add(time.Hour)), false)
	if err = store.Unclaim(ctx, a, ms(t0.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	claim(a, ms(t0.Add(time.Hour)), true)

	if err = store.Forget(ctx, map[silencePair]bool{a: true, c: true}); err != nil {
		t.Fatal(err)
	}
	expectReceipts(map[silencePair]time.Time{a: ms(t0), c: ms(t0.Add(time.Minute))})
	claim(a, ms(t0.Add(time.Hour)), false)
	claim(b, ms(t0), true)

	// nothing left to forget, and nothing to init, are no errors
	if err = store.Forget(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err = store.Init(ctx, nil, t0); err != nil {
		t.Fatal(err)
	}
	expectReceipts(map[silencePair]time.Time{})
}
