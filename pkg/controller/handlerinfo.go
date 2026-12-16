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

package controller

import (
	"errors"
	"fmt"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/configuration"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/controller/anomalystore"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/handler"
	"github.com/SENERGY-Platform/anomaly-detection-service/pkg/model"
	"github.com/SENERGY-Platform/device-repository/v2/lib/client"
	deviceselectionmodel "github.com/SENERGY-Platform/device-selection/v2/pkg/model"
	marshaller "github.com/SENERGY-Platform/marshaller/lib/marshaller/v2"
	"github.com/SENERGY-Platform/models/go/models"
	"github.com/valkey-io/valkey-go"
	"time"
)

type HandlerInfo struct {
	config           configuration.Config
	handler          handler.Entry
	match            []deviceselectionmodel.Selectable
	protocols        map[string]models.Protocol
	aspectNodes      []models.AspectNode
	preferNodes      []models.AspectNode
	avoidNodes       []models.AspectNode
	marshaller       *marshaller.Marshaller
	valKeyClient     valkey.Client
	deviceRepoClient client.Interface
	anomalyStore     *anomalystore.Mongo
	meterSwaps       meterSwapLookup
	meterSwapWindow  time.Duration
	// settings is what handlers read device attributes and local time by
	settings handler.Settings
	// now is time.Now when nil
	now func() time.Time
}

func (this *HandlerInfo) Send(msg model.EventMessageWithTimestamp) error {
	for _, e := range this.match {
		if e.Device != nil && e.Device.Id == msg.DeviceId {
			for _, s := range e.Services {
				if s.Id == msg.ServiceId {
					return this.do(msg.DeviceId, s, msg.Value, msg.Timestamp)
				}
			}
			return nil
		}
	}
	return nil
}

func (this *HandlerInfo) do(deviceId string, service models.Service, rawValue map[string]interface{}, timestamp time.Time) error {
	marshalledValue, err := this.marshal(rawValue, service)
	if err != nil {
		return errors.Join(fmt.Errorf("unable to marshal"), err, model.ErrWillBeIgnored)
	}
	anomaly, desc, err := this.detect(deviceId, service.Id, marshalledValue, timestamp)
	if err != nil {
		return err
	}
	if anomaly && !this.explainedByMeterSwap(deviceId, service.Id, timestamp) {
		err = this.reactToAnomaly(this.handler.Name, this.handler.GetDisplayName(), deviceId, service.Id, desc, timestamp.Unix())
		if err != nil {
			return errors.Join(fmt.Errorf("unable to react to anomaly"), err, model.ErrWillBeIgnored)
		}
	}
	return nil
}

// detect stores the value and runs the handler once the buffer is full. A handler that takes newer
// values only does not see a value received at or before the newest one in its buffer.
func (this *HandlerInfo) detect(deviceId string, serviceId string, value interface{}, timestamp time.Time) (anomaly bool, desc string, err error) {
	var receivedAt *time.Time
	if this.takesNewerValuesOnly() && timestamp.Unix() > 0 {
		at := capAtNow(timestamp, this.clock())
		notNewer, err := this.notNewer(this.handler.Name, deviceId, serviceId, at)
		if err != nil {
			return false, "", fmt.Errorf("unable to read the time of the newest value: %w", err)
		}
		if notNewer {
			this.config.GetLogger().Debug("value not newer than the newest buffered one, skipped", "handler", this.handler.Name, "device", deviceId, "service", serviceId, "value_time", timestamp)
			return false, "", nil
		}
		receivedAt = &at
	}
	list, err := this.storeAndListValuesAt(this.handler.Name, deviceId, serviceId, this.handler.BufferSize, value, receivedAt)
	if err != nil {
		return false, "", fmt.Errorf("unable to storeAndListValues: %w", err)
	}
	if len(list) < this.handler.BufferSize {
		return false, "", nil
	}
	anomaly, desc, err = this.callHandler(Context{
		HandlerName: this.handler.Name,
		DeviceId:    deviceId,
		ServiceId:   serviceId,
		Store:       &Store{ValKeyClient: this.valKeyClient},
		Time:        timestamp,
		Attributes:  this.deviceAttributes(deviceId),
		Settings:    this.settings,
	}, list)
	if err != nil {
		return false, "", errors.Join(fmt.Errorf("unable to handle"), err, model.ErrWillBeIgnored)
	}
	return anomaly, desc, nil
}

// deviceAttributes returns the attributes the matched device had when the register was loaded,
// the last value winning for a repeated key.
func (this *HandlerInfo) deviceAttributes(deviceId string) map[string]string {
	result := map[string]string{}
	for _, e := range this.match {
		if e.Device != nil && e.Device.Id == deviceId {
			for _, attr := range e.Device.Attributes {
				result[attr.Key] = attr.Value
			}
			break
		}
	}
	return result
}

func (this *HandlerInfo) takesNewerValuesOnly() bool {
	newerOnly, ok := this.handler.Handler.(handler.NewerValuesOnly)
	return ok && newerOnly.TakesNewerValuesOnly()
}

func (this *HandlerInfo) clock() time.Time {
	if this.now == nil {
		return time.Now()
	}
	return this.now()
}

type Context = handler.Context

func (this *HandlerInfo) callHandler(context Context, values []interface{}) (anomaly bool, description string, err error) {
	defer func() {
		if r := recover(); r != nil {
			anomaly = false
			description = ""
			err = errors.New("panic:" + fmt.Sprint(r))
		}
	}()
	anomaly, description, err = this.handler.Handle(context, values)
	return anomaly, description, err
}
