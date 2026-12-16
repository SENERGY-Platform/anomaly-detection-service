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
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
)

type Handler interface {
	// Handle
	//		receives the last n values (oldest first, newest last)
	//		returns
	//			err only for internal errors
	//			anomaly = true if one was found
	//			description with a human-readable description of the anomaly, if one was found
	Handle(context Context, values []interface{}) (anomaly bool, description string, err error)
}

// MeterSwapAware is implemented by handlers whose findings a replaced meter explains: the new
// meter counts from its own level. The controller drops such a finding when a meter swap of the
// device was recorded shortly before it.
type MeterSwapAware interface {
	ExplainedByMeterSwap() bool
}

// NewerValuesOnly is implemented by handlers that only take a value received after the newest one
// in their buffer. A device flushing a backlog delivers values with equal or older times, in any order.
type NewerValuesOnly interface {
	TakesNewerValuesOnly() bool
}

type Context struct {
	// HandlerName is the registered name. Handlers of one kind run for the same device and
	// service under different names, so state they keep belongs under this name.
	HandlerName string
	DeviceId    string
	ServiceId   string
	Store       Store
	// Time is when the platform received the newest value, not when the device measured it
	Time time.Time
	// Attributes are the device's attributes as of the last register load, the last value
	// winning for a repeated key.
	Attributes map[string]string
	Settings   Settings
}

// Settings is the service configuration handlers read device attributes and local time by.
type Settings struct {
	// Location is where quiet hours and the heating season are read. UTC when nil.
	Location      *time.Location
	StuckHoursKey string
	MaxPerHourKey string
	QuietHoursKey string
}

func (this Settings) location() *time.Location {
	if this.Location == nil {
		return time.UTC
	}
	return this.Location
}

// attribute returns the trimmed value of a device attribute, empty values counting as absent.
func (this Context) attribute(key string) (string, bool) {
	value := strings.TrimSpace(this.Attributes[key])
	return value, key != "" && value != ""
}

var invalidLogged sync.Map

// logInvalidAttribute logs an unusable attribute value once per device, key and value, so a
// device sending every minute does not fill the log.
func (this Context) logInvalidAttribute(key string, value string) {
	if _, seen := invalidLogged.LoadOrStore(this.DeviceId+"\x00"+key+"\x00"+value, true); seen {
		return
	}
	slog.Warn("invalid device attribute, detector not applied", "handler", this.HandlerName, "device_id", this.DeviceId, "attribute", key, "value", value)
}

func (this Context) PrepareKey(handlerName string, subKey string) string {
	return fmt.Sprintf("handlerstore_%s_%s_%s_%s", handlerName, this.DeviceId, this.ServiceId, subKey)
}

type Store interface {
	Get(key string, value interface{}) (exists bool, err error)
	Set(key string, value interface{}) error
}
