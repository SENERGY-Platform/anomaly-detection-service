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
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/handler"
	"github.com/SENERGY-Platform/models/go/models"
)

// meterSwapLookup finds the latest meter swap of a device service within [from, until].
type meterSwapLookup interface {
	swapWithin(ctx context.Context, deviceId string, serviceId string, from time.Time, until time.Time) (at time.Time, found bool, err error)
}

// meterSwap is a swap the device took part in. services is nil when the swap applies to every
// service of the device, because the links do not tell which service reads the meter.
type meterSwap struct {
	at       time.Time
	services map[string]bool
}

const (
	// meterSwapCacheTtl bounds how long a swap recorded after a lookup stays unseen
	meterSwapCacheTtl = 5 * time.Minute
	// meterSwapFailureTtl keeps a device-repository that hangs from delaying every finding by
	// the request timeout
	meterSwapFailureTtl = time.Minute
	// meterSwapCachePrune is the cache size from which expired entries are dropped on insert
	meterSwapCachePrune = 1000
	meterSwapPageSize   = 100
	meterSwapMaxPages   = 50
	meterSwapTimeout    = 5 * time.Second
)

// meterSwaps reads the swaps of a device from the device links of meter things in the
// device-repository. Lookups happen only when a detector is about to report, and are cached per
// device.
type meterSwaps struct {
	baseUrl string
	token   string
	client  *http.Client
	ttl     time.Duration
	failTtl time.Duration
	now     func() time.Time
	mux     sync.Mutex
	cache   map[string]meterSwapCacheEntry
}

type meterSwapCacheEntry struct {
	swaps   []meterSwap
	err     error
	fetched time.Time
}

func (this meterSwapCacheEntry) ttl(owner *meterSwaps) time.Duration {
	if this.err != nil {
		return owner.failTtl
	}
	return owner.ttl
}

func newMeterSwaps(baseUrl string, token string) *meterSwaps {
	return &meterSwaps{
		baseUrl: baseUrl,
		token:   token,
		client:  http.DefaultClient,
		ttl:     meterSwapCacheTtl,
		failTtl: meterSwapFailureTtl,
		now:     time.Now,
		cache:   map[string]meterSwapCacheEntry{},
	}
}

func (this *meterSwaps) swapWithin(ctx context.Context, deviceId string, serviceId string, from time.Time, until time.Time) (at time.Time, found bool, err error) {
	swaps, err := this.swaps(ctx, deviceId)
	if err != nil {
		return at, false, err
	}
	for _, swap := range swaps {
		applies := swap.services == nil || swap.services[serviceId]
		if applies && !swap.at.Before(from) && !swap.at.After(until) && (!found || swap.at.After(at)) {
			at, found = swap.at, true
		}
	}
	return at, found, nil
}

// swaps answers from the cache while the entry is younger than its ttl. A failed lookup is cached
// for a shorter time and answered with its error again.
func (this *meterSwaps) swaps(ctx context.Context, deviceId string) ([]meterSwap, error) {
	this.mux.Lock()
	entry, ok := this.cache[deviceId]
	this.mux.Unlock()
	if ok && this.now().Sub(entry.fetched) < entry.ttl(this) {
		if entry.err != nil {
			return nil, fmt.Errorf("cached failure of %v: %w", entry.fetched, entry.err)
		}
		return entry.swaps, nil
	}
	fetched := this.now()
	swaps, err := this.fetch(ctx, deviceId)
	this.mux.Lock()
	defer this.mux.Unlock()
	if len(this.cache) >= meterSwapCachePrune {
		for key, known := range this.cache {
			if this.now().Sub(known.fetched) >= known.ttl(this) {
				delete(this.cache, key)
			}
		}
	}
	this.cache[deviceId] = meterSwapCacheEntry{swaps: swaps, err: err, fetched: fetched}
	return swaps, err
}

func (this *meterSwaps) fetch(ctx context.Context, deviceId string) ([]meterSwap, error) {
	ctx, cancel := context.WithTimeout(ctx, meterSwapTimeout)
	defer cancel()
	things := []models.Thing{}
	for page := 0; ; page++ {
		if page == meterSwapMaxPages {
			return nil, fmt.Errorf("more than %d things linked to device %v", meterSwapMaxPages*meterSwapPageSize, deviceId)
		}
		list, err := this.fetchPage(ctx, deviceId, page*meterSwapPageSize)
		if err != nil {
			return nil, err
		}
		things = append(things, list...)
		// a full page may have a successor, a longer one means the limit was ignored
		if len(list) != meterSwapPageSize {
			return meterSwapsOf(things, deviceId), nil
		}
	}
}

func (this *meterSwaps) fetchPage(ctx context.Context, deviceId string, offset int) (list []models.Thing, err error) {
	query := url.Values{}
	query.Set("device_ids", deviceId)
	query.Set("sort", "id.asc")
	query.Set("limit", strconv.Itoa(meterSwapPageSize))
	query.Set("offset", strconv.Itoa(offset))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, this.baseUrl+"/things?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", this.token)
	resp, err := this.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("unexpected status %v from device-repository /things: %s", resp.StatusCode, body)
	}
	err = json.NewDecoder(resp.Body).Decode(&list)
	return list, err
}

// meterSwapsOf returns the swaps of meter things the device took part in: a link ends and another
// link of the same thing starts at the same instant, the device on either side. Links are
// half-open, so a swap is an end equal to a start. When both links carry readings, the swap
// applies to the services named in the readings of the device's links only, since a device can
// read several meters. Links of consumer things carry no counter and are skipped.
func meterSwapsOf(things []models.Thing, deviceId string) (swaps []meterSwap) {
	for _, thing := range things {
		if thing.Kind != models.ThingKindMeter {
			continue
		}
		for i, ended := range thing.DeviceLinks {
			if ended.Until == nil {
				continue
			}
			for j, started := range thing.DeviceLinks {
				if i == j || !ended.Until.Equal(started.From) || (ended.DeviceId != deviceId && started.DeviceId != deviceId) {
					continue
				}
				swap := meterSwap{at: started.From}
				if len(ended.Readings) > 0 && len(started.Readings) > 0 {
					swap.services = map[string]bool{}
					for _, link := range []models.ThingDeviceLink{ended, started} {
						if link.DeviceId != deviceId {
							continue
						}
						for _, reading := range link.Readings {
							swap.services[reading.ServiceId] = true
						}
					}
				}
				swaps = append(swaps, swap)
			}
		}
	}
	return swaps
}

// explainedByMeterSwap tells whether a finding of this handler at t follows a meter swap of the
// device within the window before t. Such a finding is dropped and the stored values are reset to
// the newest, so the next comparison starts from the new meter's level. A failed lookup explains
// nothing: the finding is reported as before.
func (this *HandlerInfo) explainedByMeterSwap(deviceId string, serviceId string, t time.Time) bool {
	aware, ok := this.handler.Handler.(handler.MeterSwapAware)
	if !ok || !aware.ExplainedByMeterSwap() || this.meterSwaps == nil {
		return false
	}
	logger := this.config.GetLogger()
	at, found, err := this.meterSwaps.swapWithin(context.Background(), deviceId, serviceId, t.Add(-this.meterSwapWindow), t)
	if err != nil {
		logger.Error("unable to look up meter swaps, the anomaly is reported", "handler", this.handler.Name, "device", deviceId, "service", serviceId, "error", err)
		return false
	}
	if !found {
		return false
	}
	logger.Info("anomaly follows a meter swap, not reported", "handler", this.handler.Name, "device", deviceId, "service", serviceId, "swap", at, "value_time", t)
	err = this.resetValues(deviceId, serviceId)
	if err != nil {
		logger.Error("unable to reset the values after a meter swap", "handler", this.handler.Name, "device", deviceId, "service", serviceId, "error", err)
	}
	return true
}
