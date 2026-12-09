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
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/model"
	deviceselectionmodel "github.com/SENERGY-Platform/device-selection/v2/pkg/model"
)

// SilenceDetectorName keys the stored anomalies of the silence check and is the name a device
// lists in its exclude attribute.
const SilenceDetectorName = "silence_anom"

const silenceDisplayName = "No values received"

type silencePair struct {
	DeviceId  string
	ServiceId string
}

// silenceRecord is the stored state of a pair: its last receipt and, once a value of it has been
// consumed, the Kafka partition its values arrive on.
type silenceRecord struct {
	since        time.Time
	partition    int
	hasPartition bool
}

// silenceStore persists, per pair, the last receipt and its partition, and per device the episode
// that has been reported. An episode is identified by the last receipt it started from, so a new
// value ends it without a write: the reported marker simply no longer matches.
type silenceStore interface {
	// Seen raises the last receipt of the pair to t and never lowers it.
	Seen(ctx context.Context, pair silencePair, t time.Time) error
	// SetPartition records the partition the values of the pair arrive on.
	SetPartition(ctx context.Context, pair silencePair, partition int) error
	// Init sets the last receipt of each pair that has none to t.
	Init(ctx context.Context, pairs []silencePair, t time.Time) error
	// LastReceipts returns every stored pair, its last receipt at millisecond precision.
	LastReceipts(ctx context.Context) (map[silencePair]silenceRecord, error)
	// Claim marks the episode since of the device as reported and returns false if it already was.
	Claim(ctx context.Context, deviceId string, since time.Time) (bool, error)
	// Unclaim removes the marker of the episode since, if it is still the stored one.
	Unclaim(ctx context.Context, deviceId string, since time.Time) error
	// Forget removes every pair that is not in keep, and the markers of devices without one.
	Forget(ctx context.Context, keep map[silencePair]bool) error
}

type topicPartition struct {
	topic     string
	partition int
}

// silenceWatch reports devices with a service whose last receipt is older than the device's max
// age. Only devices that carry a valid max age attribute are watched.
type silenceWatch struct {
	store   silenceStore
	report  func(pair silencePair, since time.Time, now time.Time) error
	now     func() time.Time
	logger  *slog.Logger
	started time.Time

	mux     sync.RWMutex
	targets map[silencePair]time.Duration
	// watermarks holds, per partition, the newest receipt consumed since start. It tells a silent
	// device apart from a backlog of its partition this process has not consumed yet.
	watermarks map[topicPartition]time.Time
	// newest is the newest receipt consumed since start on any partition. When it is older than a
	// max age, consumption has stalled and every device would look silent.
	newest time.Time
	// partitions holds the partition last stored per pair, so it is written only when it changes
	partitions map[silencePair]int
	// invalid holds the attribute values already logged as invalid, per device
	invalid map[string]string
}

func newSilenceWatch(store silenceStore, report func(pair silencePair, since time.Time, now time.Time) error, now func() time.Time, logger *slog.Logger) *silenceWatch {
	return &silenceWatch{
		store:      store,
		report:     report,
		now:        now,
		logger:     logger,
		started:    now(),
		targets:    map[silencePair]time.Duration{},
		watermarks: map[topicPartition]time.Time{},
		partitions: map[silencePair]int{},
		invalid:    map[string]string{},
	}
}

// receiptTime caps a receipt at now, so a producer clock running ahead cannot postpone a report.
func (this *silenceWatch) receiptTime(t time.Time) time.Time {
	if now := this.now(); t.After(now) {
		return now
	}
	return t
}

// observe records a consumed message. Only messages that carry a value count as a receipt, but
// every message shows how far the consumption of its partition has progressed.
func (this *silenceWatch) observe(topic string, partition int, pair silencePair, t time.Time, receipt bool) {
	t = this.receiptTime(t)
	this.mux.Lock()
	key := topicPartition{topic: topic, partition: partition}
	if t.After(this.watermarks[key]) {
		this.watermarks[key] = t
	}
	if t.After(this.newest) {
		this.newest = t
	}
	_, watched := this.targets[pair]
	known, hasKnown := this.partitions[pair]
	newPartition := watched && receipt && (!hasKnown || known != partition)
	if newPartition {
		this.partitions[pair] = partition
	}
	this.mux.Unlock()
	if !watched || !receipt {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// a lost update is corrected by the next value of the pair, so it does not fail the message
	if err := this.store.Seen(ctx, pair, t); err != nil {
		this.logger.Error("unable to store last receipt", "device_id", pair.DeviceId, "service_id", pair.ServiceId, "error", err)
	}
	if newPartition {
		if err := this.store.SetPartition(ctx, pair, partition); err != nil {
			this.mux.Lock()
			delete(this.partitions, pair)
			this.mux.Unlock()
			this.logger.Error("unable to store partition", "device_id", pair.DeviceId, "service_id", pair.ServiceId, "error", err)
		}
	}
}

// setTargets replaces the watched pairs. A pair without a stored last receipt starts its clock
// now, so newly watched devices are not reported at once, and pairs no longer watched are
// forgotten, so a device watched again later starts afresh.
func (this *silenceWatch) setTargets(targets map[silencePair]time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pairs := make([]silencePair, 0, len(targets))
	for pair := range targets {
		pairs = append(pairs, pair)
	}
	if err := this.store.Init(ctx, pairs, this.now()); err != nil {
		this.logger.Error("unable to start silence clocks", "error", err)
	}
	keep := make(map[silencePair]bool, len(targets))
	for pair := range targets {
		keep[pair] = true
	}
	if err := this.store.Forget(ctx, keep); err != nil {
		this.logger.Error("unable to forget unwatched silence clocks", "error", err)
	}
	this.mux.Lock()
	this.targets = targets
	for pair := range this.partitions {
		if !keep[pair] {
			delete(this.partitions, pair)
		}
	}
	this.mux.Unlock()
}

// silenceCandidate is the silent pair of a device with the oldest last receipt.
type silenceCandidate struct {
	pair   silencePair
	record silenceRecord
	maxAge time.Duration
}

// sweep reports every watched device with a service that has been silent for longer than the
// max age, once per device and episode. The episode is the oldest last receipt among its silent
// services, so services that stop together raise one report.
func (this *silenceWatch) sweep() {
	now := this.now()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	receipts, err := this.store.LastReceipts(ctx)
	cancel()
	if err != nil {
		this.logger.Error("unable to read last receipts", "error", err)
		return
	}
	this.mux.RLock()
	targets := make(map[silencePair]time.Duration, len(this.targets))
	for pair, maxAge := range this.targets {
		targets[pair] = maxAge
	}
	this.mux.RUnlock()

	missing := []silencePair{}
	oldest := map[string]silenceCandidate{}
	for pair, maxAge := range targets {
		record, ok := receipts[pair]
		if !ok {
			missing = append(missing, pair)
			continue
		}
		if now.Sub(record.since) <= maxAge {
			continue
		}
		known, ok := oldest[pair.DeviceId]
		if !ok || record.since.Before(known.record.since) || (record.since.Equal(known.record.since) && pair.ServiceId < known.pair.ServiceId) {
			oldest[pair.DeviceId] = silenceCandidate{pair: pair, record: record, maxAge: maxAge}
		}
	}

	deviceIds := make([]string, 0, len(oldest))
	for deviceId := range oldest {
		deviceIds = append(deviceIds, deviceId)
	}
	slices.Sort(deviceIds)
	stalled := 0
	for _, deviceId := range deviceIds {
		candidate := oldest[deviceId]
		switch this.judge(candidate, now) {
		case verdictStalled:
			stalled++
		case verdictReport:
			if err = this.reportOnce(candidate.pair, candidate.record.since, now); err != nil {
				this.logger.Error("unable to report silence", "device_id", candidate.pair.DeviceId, "service_id", candidate.pair.ServiceId, "error", err)
			}
		}
	}
	if stalled > 0 {
		this.mux.RLock()
		newest := this.newest
		this.mux.RUnlock()
		this.logger.Warn("consumption has stalled, silence not reported", "devices", stalled, "newest_receipt", newest)
	}
	// a store that lost its data starts the clocks again instead of reporting nothing forever
	if len(missing) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err = this.store.Init(ctx, missing, now); err != nil {
			this.logger.Error("unable to start silence clocks", "error", err)
		}
	}
}

type silenceVerdict int

const (
	verdictWait silenceVerdict = iota
	verdictStalled
	verdictReport
)

// judge decides whether a pair that is silent by its last receipt is reported now.
//
// A stall of the consumer would make every device look silent, so nothing is reported while the
// newest receipt consumed on any partition is older than the max age. After a restart, values
// received during the downtime may still wait in the pair's partition, so the pair is only
// reported once that partition has been consumed past its deadline, or once this process has run
// for the max age, which also covers a partition that carries no other device.
func (this *silenceWatch) judge(candidate silenceCandidate, now time.Time) silenceVerdict {
	this.mux.RLock()
	defer this.mux.RUnlock()
	// re-read, so a device deselected during the sweep is not reported
	if _, watched := this.targets[candidate.pair]; !watched {
		return verdictWait
	}
	if now.Sub(this.newest) > candidate.maxAge {
		return verdictStalled
	}
	deadline := candidate.record.since.Add(candidate.maxAge)
	consumedPast := false
	if candidate.record.hasPartition {
		watermark := this.watermarks[topicPartition{topic: model.ServiceIdToTopic(candidate.pair.ServiceId), partition: candidate.record.partition}]
		consumedPast = !watermark.Before(deadline)
	}
	if !consumedPast && now.Sub(this.started) < candidate.maxAge {
		return verdictWait
	}
	return verdictReport
}

// reportOnce reports the episode unless it already has been. The marker is set first, so two
// sweeps cannot both report, and removed again if the report fails, so the next sweep retries.
// The notifier drops the repeat if the failed report reached it after all.
func (this *silenceWatch) reportOnce(pair silencePair, since time.Time, now time.Time) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	claimed, err := this.store.Claim(ctx, pair.DeviceId, since)
	if err != nil || !claimed {
		return err
	}
	err = this.report(pair, since, now)
	if err != nil {
		unclaimCtx, unclaimCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer unclaimCancel()
		return errors.Join(err, this.store.Unclaim(unclaimCtx, pair.DeviceId, since))
	}
	return nil
}

func (this *silenceWatch) run(ctx context.Context, wg *sync.WaitGroup, interval time.Duration) {
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				this.sweep()
			}
		}
	}()
}

func silenceDescription(since time.Time) string {
	return fmt.Sprintf("No value received since %s.", since.UTC().Format("2006-01-02 15:04:05 UTC"))
}

// silenceTargets returns the watched pairs of the selected devices: the services of each device
// that carries a valid max age and does not exclude the silence check.
func (this *Controller) silenceTargets(selectables []deviceselectionmodel.Selectable) map[silencePair]time.Duration {
	result := map[silencePair]time.Duration{}
	for _, selectable := range selectables {
		if selectable.Device == nil || !this.hasAnomalyDetectorAttribute(selectable.Device) {
			continue
		}
		maxAge, ok := this.silenceMaxAge(selectable.Device)
		if !ok || this.excludesDetector(selectable.Device, SilenceDetectorName) {
			continue
		}
		for _, service := range selectable.Services {
			result[silencePair{DeviceId: selectable.Device.Id, ServiceId: service.Id}] = maxAge
		}
	}
	return result
}

// silenceMaxAge reads the max age attribute of a device. A device without it is not watched,
// and so is one with an empty, unparsable, non-positive or contradicting value, which is logged
// once per device and value.
func (this *Controller) silenceMaxAge(device *deviceselectionmodel.PermSearchDevice) (time.Duration, bool) {
	key := this.silenceMaxAgeAttributeKey()
	values := []string{}
	for _, attr := range device.Attributes {
		if attr.Key == key && !slices.Contains(values, strings.TrimSpace(attr.Value)) {
			values = append(values, strings.TrimSpace(attr.Value))
		}
	}
	if len(values) == 0 {
		return 0, false
	}
	raw := strings.Join(values, ",")
	var maxAge time.Duration
	var err error
	if len(values) > 1 {
		err = fmt.Errorf("%v values", len(values))
	} else if maxAge, err = time.ParseDuration(values[0]); err == nil && maxAge <= 0 {
		err = fmt.Errorf("not positive")
	}
	if err != nil {
		this.logInvalidSilenceMaxAge(device.Id, key, raw, err)
		return 0, false
	}
	if this.silence != nil {
		this.silence.mux.Lock()
		delete(this.silence.invalid, device.Id)
		this.silence.mux.Unlock()
	}
	return maxAge, true
}

func (this *Controller) logInvalidSilenceMaxAge(deviceId string, key string, raw string, err error) {
	if this.silence != nil && !this.silence.firstInvalid(deviceId, raw) {
		return
	}
	this.config.GetLogger().Warn("invalid silence max age, device is not checked for silence", "device_id", deviceId, "attribute", key, "value", raw, "error", err)
}

// firstInvalid records an invalid attribute value and reports whether it is new for the device,
// so a value is logged once and not on every reload.
func (this *silenceWatch) firstInvalid(deviceId string, raw string) bool {
	this.mux.Lock()
	defer this.mux.Unlock()
	logged, ok := this.invalid[deviceId]
	this.invalid[deviceId] = raw
	return !ok || logged != raw
}

// silenceMaxAgeAttributeKey is the device attribute holding the max age as a Go duration.
func (this *Controller) silenceMaxAgeAttributeKey() string {
	return this.config.AnomalyDetectorAttribute + "/silence-max-age"
}
