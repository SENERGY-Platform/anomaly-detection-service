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
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/configuration"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/handler"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/model"
	deviceselectionmodel "github.com/SENERGY-Platform/device-selection/v2/pkg/model"
)

// memorySilenceStore keeps the valkey semantics in memory: receipts at millisecond precision, a
// receipt never lowered, a marker per pair naming the reported episode.
type memorySilenceStore struct {
	mux      sync.Mutex
	receipts map[silencePair]int64
	reported map[silencePair]int64
	err      error
}

func newMemorySilenceStore() *memorySilenceStore {
	return &memorySilenceStore{receipts: map[silencePair]int64{}, reported: map[silencePair]int64{}}
}

func (this *memorySilenceStore) Seen(_ context.Context, pair silencePair, t time.Time) error {
	this.mux.Lock()
	defer this.mux.Unlock()
	if this.err != nil {
		return this.err
	}
	if known, ok := this.receipts[pair]; !ok || t.UnixMilli() > known {
		this.receipts[pair] = t.UnixMilli()
	}
	return nil
}

func (this *memorySilenceStore) Init(_ context.Context, pairs []silencePair, t time.Time) error {
	this.mux.Lock()
	defer this.mux.Unlock()
	if this.err != nil {
		return this.err
	}
	for _, pair := range pairs {
		if _, ok := this.receipts[pair]; !ok {
			this.receipts[pair] = t.UnixMilli()
		}
	}
	return nil
}

func (this *memorySilenceStore) LastReceipts(_ context.Context) (map[silencePair]time.Time, error) {
	this.mux.Lock()
	defer this.mux.Unlock()
	if this.err != nil {
		return nil, this.err
	}
	result := map[silencePair]time.Time{}
	for pair, ms := range this.receipts {
		result[pair] = time.UnixMilli(ms).UTC()
	}
	return result, nil
}

func (this *memorySilenceStore) Claim(_ context.Context, pair silencePair, since time.Time) (bool, error) {
	this.mux.Lock()
	defer this.mux.Unlock()
	if this.err != nil {
		return false, this.err
	}
	if episode, ok := this.reported[pair]; ok && episode == since.UnixMilli() {
		return false, nil
	}
	this.reported[pair] = since.UnixMilli()
	return true, nil
}

func (this *memorySilenceStore) Unclaim(_ context.Context, pair silencePair, since time.Time) error {
	this.mux.Lock()
	defer this.mux.Unlock()
	if episode, ok := this.reported[pair]; ok && episode == since.UnixMilli() {
		delete(this.reported, pair)
	}
	return nil
}

func (this *memorySilenceStore) Forget(_ context.Context, keep map[silencePair]bool) error {
	this.mux.Lock()
	defer this.mux.Unlock()
	for pair := range this.receipts {
		if !keep[pair] {
			delete(this.receipts, pair)
		}
	}
	for pair := range this.reported {
		if !keep[pair] {
			delete(this.reported, pair)
		}
	}
	return nil
}

func (this *memorySilenceStore) receipt(pair silencePair) (time.Time, bool) {
	this.mux.Lock()
	defer this.mux.Unlock()
	ms, ok := this.receipts[pair]
	return time.UnixMilli(ms).UTC(), ok
}

type testClock struct {
	mux sync.Mutex
	now time.Time
}

func (this *testClock) Now() time.Time {
	this.mux.Lock()
	defer this.mux.Unlock()
	return this.now
}

func (this *testClock) Advance(d time.Duration) {
	this.mux.Lock()
	defer this.mux.Unlock()
	this.now = this.now.Add(d)
}

type silenceReport struct {
	pair  silencePair
	since time.Time
}

type reportRecorder struct {
	mux     sync.Mutex
	reports []silenceReport
	err     error
}

func (this *reportRecorder) report(pair silencePair, since time.Time, _ time.Time) error {
	this.mux.Lock()
	defer this.mux.Unlock()
	this.reports = append(this.reports, silenceReport{pair: pair, since: since})
	return this.err
}

func (this *reportRecorder) list() []silenceReport {
	this.mux.Lock()
	defer this.mux.Unlock()
	return append([]silenceReport{}, this.reports...)
}

var (
	silenceStart = time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	pairA        = silencePair{DeviceId: "d1", ServiceId: "urn:infai:ses:service:s1"}
	pairB        = silencePair{DeviceId: "d2", ServiceId: "urn:infai:ses:service:s1"}
	topicS1      = model.ServiceIdToTopic("urn:infai:ses:service:s1")
)

func newTestSilenceWatch(store silenceStore, clock *testClock) (*silenceWatch, *reportRecorder) {
	recorder := &reportRecorder{}
	return newSilenceWatch(store, recorder.report, clock.Now, slog.New(slog.NewTextHandler(io.Discard, nil))), recorder
}

func expectReports(t *testing.T, recorder *reportRecorder, expected ...silenceReport) {
	t.Helper()
	actual := recorder.list()
	if len(actual) == 0 && len(expected) == 0 {
		return
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Errorf("unexpected reports\ne=%v\na=%v", expected, actual)
	}
}

func TestSilenceSweep(t *testing.T) {
	t.Run("a new pair starts its clock when it is watched", func(t *testing.T) {
		clock := &testClock{now: silenceStart}
		watch, recorder := newTestSilenceWatch(newMemorySilenceStore(), clock)
		watch.setTargets(map[silencePair]time.Duration{pairA: time.Hour})
		clock.Advance(time.Hour)
		watch.sweep()
		expectReports(t, recorder)
		clock.Advance(time.Millisecond)
		watch.sweep()
		expectReports(t, recorder, silenceReport{pair: pairA, since: silenceStart})
	})

	t.Run("an episode is reported once", func(t *testing.T) {
		clock := &testClock{now: silenceStart}
		watch, recorder := newTestSilenceWatch(newMemorySilenceStore(), clock)
		watch.setTargets(map[silencePair]time.Duration{pairA: time.Hour})
		for i := 0; i < 5; i++ {
			clock.Advance(time.Hour)
			watch.sweep()
		}
		expectReports(t, recorder, silenceReport{pair: pairA, since: silenceStart})
	})

	t.Run("a value ends the episode and a later silence is reported again", func(t *testing.T) {
		clock := &testClock{now: silenceStart}
		watch, recorder := newTestSilenceWatch(newMemorySilenceStore(), clock)
		watch.setTargets(map[silencePair]time.Duration{pairA: time.Hour})
		clock.Advance(2 * time.Hour)
		watch.sweep()
		second := clock.Now()
		watch.observe(topicS1, pairA, second, true)
		watch.sweep()
		clock.Advance(30 * time.Minute)
		watch.sweep()
		clock.Advance(31 * time.Minute)
		watch.sweep()
		watch.sweep()
		expectReports(t, recorder, silenceReport{pair: pairA, since: silenceStart}, silenceReport{pair: pairA, since: second})
	})

	t.Run("a pair that is no longer watched is not reported and is forgotten", func(t *testing.T) {
		clock := &testClock{now: silenceStart}
		store := newMemorySilenceStore()
		watch, recorder := newTestSilenceWatch(store, clock)
		watch.setTargets(map[silencePair]time.Duration{pairA: time.Hour, pairB: time.Hour})
		clock.Advance(2 * time.Hour)
		watch.setTargets(map[silencePair]time.Duration{pairB: time.Hour})
		watch.sweep()
		expectReports(t, recorder, silenceReport{pair: pairB, since: silenceStart})
		if _, ok := store.receipt(pairA); ok {
			t.Error("expected the unwatched pair to be forgotten")
		}
		// watched again later, it starts afresh rather than reporting the old receipt
		watch.setTargets(map[silencePair]time.Duration{pairA: time.Hour, pairB: time.Hour})
		watch.sweep()
		expectReports(t, recorder, silenceReport{pair: pairB, since: silenceStart})
	})

	t.Run("the max age is per pair", func(t *testing.T) {
		clock := &testClock{now: silenceStart}
		watch, recorder := newTestSilenceWatch(newMemorySilenceStore(), clock)
		watch.setTargets(map[silencePair]time.Duration{pairA: 3 * time.Hour, pairB: time.Hour})
		clock.Advance(2 * time.Hour)
		watch.sweep()
		expectReports(t, recorder, silenceReport{pair: pairB, since: silenceStart})
	})

	t.Run("a value from the future counts as received now", func(t *testing.T) {
		clock := &testClock{now: silenceStart}
		store := newMemorySilenceStore()
		watch, recorder := newTestSilenceWatch(store, clock)
		watch.setTargets(map[silencePair]time.Duration{pairA: time.Hour})
		watch.observe(topicS1, pairA, silenceStart.Add(24*time.Hour), true)
		if receipt, _ := store.receipt(pairA); !receipt.Equal(silenceStart) {
			t.Errorf("expected the receipt capped at now, got %v", receipt)
		}
		clock.Advance(time.Hour + time.Second)
		watch.sweep()
		expectReports(t, recorder, silenceReport{pair: pairA, since: silenceStart})
	})

	t.Run("an older value does not move the receipt back", func(t *testing.T) {
		clock := &testClock{now: silenceStart.Add(time.Hour)}
		store := newMemorySilenceStore()
		watch, _ := newTestSilenceWatch(store, clock)
		watch.setTargets(map[silencePair]time.Duration{pairA: time.Hour})
		watch.observe(topicS1, pairA, silenceStart, true)
		if receipt, _ := store.receipt(pairA); !receipt.Equal(silenceStart.Add(time.Hour)) {
			t.Errorf("expected the receipt to stay, got %v", receipt)
		}
	})

	t.Run("a correction is not a receipt", func(t *testing.T) {
		clock := &testClock{now: silenceStart}
		store := newMemorySilenceStore()
		watch, _ := newTestSilenceWatch(store, clock)
		watch.setTargets(map[silencePair]time.Duration{pairA: time.Hour})
		clock.Advance(time.Minute)
		watch.observe(topicS1, pairA, clock.Now(), false)
		if receipt, _ := store.receipt(pairA); !receipt.Equal(silenceStart) {
			t.Errorf("expected the receipt to stay, got %v", receipt)
		}
	})

	t.Run("an unwatched pair is not stored", func(t *testing.T) {
		clock := &testClock{now: silenceStart}
		store := newMemorySilenceStore()
		watch, _ := newTestSilenceWatch(store, clock)
		watch.setTargets(map[silencePair]time.Duration{pairA: time.Hour})
		watch.observe(topicS1, pairB, silenceStart, true)
		if _, ok := store.receipt(pairB); ok {
			t.Error("expected no receipt for an unwatched pair")
		}
	})

	t.Run("a failed report is retried by the next sweep", func(t *testing.T) {
		clock := &testClock{now: silenceStart}
		watch, recorder := newTestSilenceWatch(newMemorySilenceStore(), clock)
		recorder.err = errors.New("notifier down")
		watch.setTargets(map[silencePair]time.Duration{pairA: time.Hour})
		clock.Advance(2 * time.Hour)
		watch.sweep()
		recorder.err = nil
		watch.sweep()
		watch.sweep()
		expectReports(t, recorder, silenceReport{pair: pairA, since: silenceStart}, silenceReport{pair: pairA, since: silenceStart})
	})

	t.Run("a store error reports nothing", func(t *testing.T) {
		clock := &testClock{now: silenceStart}
		store := newMemorySilenceStore()
		watch, recorder := newTestSilenceWatch(store, clock)
		watch.setTargets(map[silencePair]time.Duration{pairA: time.Hour})
		clock.Advance(2 * time.Hour)
		store.err = errors.New("valkey down")
		watch.sweep()
		expectReports(t, recorder)
	})

	t.Run("a pair the store lost starts its clock again", func(t *testing.T) {
		clock := &testClock{now: silenceStart}
		store := newMemorySilenceStore()
		watch, recorder := newTestSilenceWatch(store, clock)
		watch.setTargets(map[silencePair]time.Duration{pairA: time.Hour})
		clock.Advance(2 * time.Hour)
		_ = store.Forget(context.Background(), nil)
		lost := clock.Now()
		watch.sweep()
		expectReports(t, recorder)
		clock.Advance(time.Hour + time.Second)
		watch.sweep()
		expectReports(t, recorder, silenceReport{pair: pairA, since: lost})
	})
}

// A restart keeps the stored receipts and markers: an ongoing silence is still reported, a
// reported one is not reported again, and a backlog is not mistaken for silence.
func TestSilenceAcrossRestart(t *testing.T) {
	t.Run("a reported episode is not reported again", func(t *testing.T) {
		clock := &testClock{now: silenceStart}
		store := newMemorySilenceStore()
		before, recorder := newTestSilenceWatch(store, clock)
		before.setTargets(map[silencePair]time.Duration{pairA: time.Hour})
		clock.Advance(2 * time.Hour)
		before.sweep()

		after, recorderAfter := newTestSilenceWatch(store, clock)
		after.setTargets(map[silencePair]time.Duration{pairA: time.Hour})
		clock.Advance(2 * time.Hour)
		after.sweep()
		expectReports(t, recorder, silenceReport{pair: pairA, since: silenceStart})
		expectReports(t, recorderAfter)
	})

	t.Run("an ongoing silence is reported after the restart", func(t *testing.T) {
		clock := &testClock{now: silenceStart}
		store := newMemorySilenceStore()
		before, _ := newTestSilenceWatch(store, clock)
		before.setTargets(map[silencePair]time.Duration{pairA: time.Hour})
		clock.Advance(50 * time.Minute)

		after, recorder := newTestSilenceWatch(store, clock)
		after.setTargets(map[silencePair]time.Duration{pairA: time.Hour})
		// another device on the same topic shows the consumer is past the deadline
		clock.Advance(15 * time.Minute)
		after.observe(topicS1, pairB, clock.Now(), true)
		after.sweep()
		expectReports(t, recorder, silenceReport{pair: pairA, since: silenceStart})
	})

	t.Run("without evidence it is reported once the max age has passed since the start", func(t *testing.T) {
		clock := &testClock{now: silenceStart}
		store := newMemorySilenceStore()
		before, _ := newTestSilenceWatch(store, clock)
		before.setTargets(map[silencePair]time.Duration{pairA: time.Hour})
		clock.Advance(50 * time.Minute)

		after, recorder := newTestSilenceWatch(store, clock)
		after.setTargets(map[silencePair]time.Duration{pairA: time.Hour})
		clock.Advance(59 * time.Minute)
		after.sweep()
		expectReports(t, recorder)
		clock.Advance(time.Minute)
		after.sweep()
		expectReports(t, recorder, silenceReport{pair: pairA, since: silenceStart})
	})

	t.Run("a backlog is not reported", func(t *testing.T) {
		clock := &testClock{now: silenceStart}
		store := newMemorySilenceStore()
		before, _ := newTestSilenceWatch(store, clock)
		before.setTargets(map[silencePair]time.Duration{pairA: time.Hour, pairB: time.Hour})
		// the service is down for three hours while both devices keep sending
		clock.Advance(3 * time.Hour)

		after, recorder := newTestSilenceWatch(store, clock)
		after.setTargets(map[silencePair]time.Duration{pairA: time.Hour, pairB: time.Hour})
		clock.Advance(5 * time.Minute)
		// the backlog has reached the first hour of the downtime
		after.observe(topicS1, pairA, silenceStart.Add(40*time.Minute), true)
		after.observe(topicS1, pairB, silenceStart.Add(50*time.Minute), true)
		after.sweep()
		expectReports(t, recorder)
	})
}

func TestSilenceTargets(t *testing.T) {
	maxAgeKey := testDetectorAttribute + "/silence-max-age"
	excludeKey := testDetectorAttribute + "/exclude"
	tests := []struct {
		name       string
		selectable deviceselectionmodel.Selectable
		expected   map[silencePair]time.Duration
	}{
		{
			name:       "no attribute is not watched",
			selectable: attributedSelectable("d", nil, "s1"),
		},
		{
			name:       "valid max age watches every service",
			selectable: attributedSelectable("d", map[string]string{maxAgeKey: "2h"}, "s1", "s2"),
			expected:   map[silencePair]time.Duration{{"d", "s1"}: 2 * time.Hour, {"d", "s2"}: 2 * time.Hour},
		},
		{
			name:       "whitespace is trimmed",
			selectable: attributedSelectable("d", map[string]string{maxAgeKey: " 90m "}, "s1"),
			expected:   map[silencePair]time.Duration{{"d", "s1"}: 90 * time.Minute},
		},
		{name: "empty value", selectable: attributedSelectable("d", map[string]string{maxAgeKey: ""}, "s1")},
		{name: "unparsable value", selectable: attributedSelectable("d", map[string]string{maxAgeKey: "two hours"}, "s1")},
		{name: "number without unit", selectable: attributedSelectable("d", map[string]string{maxAgeKey: "7200"}, "s1")},
		{name: "zero", selectable: attributedSelectable("d", map[string]string{maxAgeKey: "0s"}, "s1")},
		{name: "negative", selectable: attributedSelectable("d", map[string]string{maxAgeKey: "-1h"}, "s1")},
		{
			name:       "excluded silence check",
			selectable: attributedSelectable("d", map[string]string{maxAgeKey: "2h", excludeKey: "jump_back_x, silence_anom"}, "s1"),
		},
		{
			name: "device not selected for the detector",
			selectable: func() deviceselectionmodel.Selectable {
				s := attributedSelectable("d", map[string]string{maxAgeKey: "2h"}, "s1")
				s.Device.Attributes[0].Value = "false"
				return s
			}(),
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			ctrl := &Controller{config: configuration.Config{AnomalyDetectorAttribute: testDetectorAttribute}}
			actual := ctrl.silenceTargets([]deviceselectionmodel.Selectable{test.selectable})
			if len(actual) == 0 && len(test.expected) == 0 {
				return
			}
			if !reflect.DeepEqual(actual, test.expected) {
				t.Errorf("unexpected targets\ne=%#v\na=%#v", test.expected, actual)
			}
		})
	}

	t.Run("two different values are not watched", func(t *testing.T) {
		ctrl := &Controller{config: configuration.Config{AnomalyDetectorAttribute: testDetectorAttribute}}
		s := attributedSelectable("d", map[string]string{maxAgeKey: "2h"}, "s1")
		s.Device.Attributes = append(s.Device.Attributes, s.Device.Attributes[1])
		s.Device.Attributes[2].Value = "3h"
		if actual := ctrl.silenceTargets([]deviceselectionmodel.Selectable{s}); len(actual) != 0 {
			t.Errorf("expected no targets, got %#v", actual)
		}
		s.Device.Attributes[2].Value = " 2h"
		if actual := ctrl.silenceTargets([]deviceselectionmodel.Selectable{s}); len(actual) != 1 {
			t.Errorf("expected the repeated equal value to count, got %#v", actual)
		}
	})
}

func TestSilenceInvalidLoggedOnce(t *testing.T) {
	watch, _ := newTestSilenceWatch(newMemorySilenceStore(), &testClock{now: silenceStart})
	steps := []struct {
		device   string
		raw      string
		expected bool
	}{
		{"d1", "abc", true},
		{"d1", "abc", false},
		{"d2", "abc", true},
		{"d1", "xyz", true},
		{"d1", "xyz", false},
	}
	for i, step := range steps {
		if actual := watch.firstInvalid(step.device, step.raw); actual != step.expected {
			t.Errorf("step %v: expected %v, got %v", i, step.expected, actual)
		}
	}
}

// TestLoadRegisterSilence runs the selection end to end: of two selected devices only the one
// with a max age is ever reported, however long both stay silent.
func TestLoadRegisterSilence(t *testing.T) {
	stub := &selectionClientStub{byAspect: map[string][]deviceselectionmodel.Selectable{
		aspectA: {
			attributedSelectable("watched", map[string]string{testDetectorAttribute + "/silence-max-age": "1h"}, "s1"),
			attributedSelectable("unwatched", nil, "s1"),
			attributedSelectable("excluded", map[string]string{
				testDetectorAttribute + "/silence-max-age": "1h",
				testDetectorAttribute + "/exclude":         SilenceDetectorName,
			}, "s1"),
		},
	}}
	clock := &testClock{now: silenceStart}
	watch, recorder := newTestSilenceWatch(newMemorySilenceStore(), clock)
	ctrl := &Controller{
		config:           configuration.Config{AnomalyDetectorAttribute: testDetectorAttribute},
		selectionClient:  stub,
		deviceRepoClient: protocolRepo{newAspectNodeRepo()},
		silence:          watch,
	}
	register := handler.NewRegister()
	register.RegisterWithAspects("first", "", functionId, []string{aspectA}, "", 1, noopHandler{})
	if _, err := ctrl.LoadRegister(register); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 48; i++ {
		clock.Advance(time.Hour)
		watch.sweep()
	}
	expectReports(t, recorder, silenceReport{pair: silencePair{DeviceId: "watched", ServiceId: "s1"}, since: silenceStart})
}

// A consumed message updates the receipt of its pair, a correction does not.
func TestHandleConsumerMessageUpdatesSilence(t *testing.T) {
	clock := &testClock{now: silenceStart.Add(time.Hour)}
	store := newMemorySilenceStore()
	watch, _ := newTestSilenceWatch(store, clock)
	ctrl := consumerTestController()
	ctrl.silence = watch
	pair := silencePair{DeviceId: "d", ServiceId: "s"}
	watch.setTargets(map[silencePair]time.Duration{pair: time.Hour})
	clock.Advance(2 * time.Hour)

	_ = ctrl.HandleConsumerMessage(model.ConsumerMessage{
		Topic:     "s",
		Message:   []byte(`{"device_id":"d","service_id":"s","value":{"level":2},"correction":{"previous":{"level":1}}}`),
		Timestamp: silenceStart.Add(2 * time.Hour),
	})
	if receipt, _ := store.receipt(pair); !receipt.Equal(silenceStart.Add(time.Hour)) {
		t.Errorf("expected a correction to leave the receipt, got %v", receipt)
	}
	_ = ctrl.HandleConsumerMessage(model.ConsumerMessage{
		Topic:     "s",
		Message:   []byte(`{"device_id":"d","service_id":"s","value":{"level":1}}`),
		Timestamp: silenceStart.Add(150 * time.Minute),
	})
	if receipt, _ := store.receipt(pair); !receipt.Equal(silenceStart.Add(150 * time.Minute)) {
		t.Errorf("expected the message time as receipt, got %v", receipt)
	}
}

func TestSilenceDescription(t *testing.T) {
	since := time.Date(2026, 12, 9, 9, 30, 5, 0, time.FixedZone("CET", 3600))
	expected := "No value received since 2026-12-09 08:30:05 UTC."
	if actual := silenceDescription(since); actual != expected {
		t.Errorf("expected %q, got %q", expected, actual)
	}
}

// TestSilenceConcurrent runs consumers, sweeps and reloads at once, for -race.
func TestSilenceConcurrent(t *testing.T) {
	clock := &testClock{now: silenceStart}
	watch, _ := newTestSilenceWatch(newMemorySilenceStore(), clock)
	pairs := map[silencePair]time.Duration{}
	for i := 0; i < 20; i++ {
		pairs[silencePair{DeviceId: fmt.Sprintf("d%v", i), ServiceId: "s"}] = time.Minute
	}
	watch.setTargets(pairs)
	wg := sync.WaitGroup{}
	for worker := 0; worker < 4; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				clock.Advance(time.Second)
				watch.observe("s", silencePair{DeviceId: fmt.Sprintf("d%v", (worker*7+i)%20), ServiceId: "s"}, clock.Now(), i%3 != 0)
			}
		}(worker)
	}
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			watch.sweep()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			next := map[silencePair]time.Duration{}
			for pair, maxAge := range pairs {
				if !strings.HasSuffix(pair.DeviceId, fmt.Sprint(i%10)) {
					next[pair] = maxAge
				}
			}
			watch.setTargets(next)
		}
	}()
	wg.Wait()
}
